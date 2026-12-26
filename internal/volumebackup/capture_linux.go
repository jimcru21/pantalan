package volumebackup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"filippo.io/age"
	"golang.org/x/sys/unix"

	"github.com/pantalan/pantalan/internal/domain"
)

// Source identifies an active Volume and its local Docker data directory.
type Source struct {
	Volume
	Directory string
}

// Capture runs on the source App Node after all Volume writers stop. It writes
// only age-encrypted output, using the public recipient. The caller owns the
// output and must discard it on any error. Source directories must be stable,
// trusted paths to the Docker Volumes; members are never opened through links.
func Capture(ctx context.Context, out io.Writer, recipient string, sources []Source) error {
	key, err := age.ParseX25519Recipient(recipient)
	if err != nil {
		return errors.New("Volume Backup needs a valid public age recipient")
	}
	sources = slices.Clone(sources)
	slices.SortFunc(sources, func(a, b Source) int { return strings.Compare(a.ID, b.ID) })
	volumes := make([]Volume, len(sources))
	for i, s := range sources {
		volumes[i] = s.Volume
	}
	if err := validateVolumes(volumes); err != nil {
		return err
	}
	inventory, err := json.Marshal(volumes)
	if err != nil || len(inventory) > maxManifest {
		return errors.New("Volume Backup inventory exceeds size limit")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	encrypted, err := age.Encrypt(out, key)
	if err != nil {
		return err
	}
	compressed := gzip.NewWriter(encrypted)
	archive := tar.NewWriter(compressed)
	if err := archive.WriteHeader(&tar.Header{Name: inventoryName, Typeflag: tar.TypeReg, Size: int64(len(inventory))}); err != nil {
		return err
	}
	if _, err := archive.Write(inventory); err != nil {
		return err
	}
	buf := make([]byte, 32<<10)
	for i, s := range sources {
		c := capturer{ctx: ctx, archive: archive, links: make(map[inode]string), buf: buf}
		if err := c.entry(unix.AT_FDCWD, s.Directory, strconv.Itoa(i), 0); err != nil {
			return fmt.Errorf("capture Volume %s: %w", s.ID, err)
		}
	}
	if err := archive.Close(); err != nil {
		return err
	}
	if err := compressed.Close(); err != nil {
		return err
	}
	return encrypted.Close()
}

// Estimate checks source metadata without reading file contents and returns a
// conservative staging-space estimate for tar, gzip and age. Recheck on the
// Node under App ownership: a live writer can change the required space.
func Estimate(ctx context.Context, recipient string, sources []Source) (uint64, error) {
	if _, err := domain.InstallationBackupRecipient(recipient); err != nil {
		return 0, err
	}
	volumes := make([]Volume, len(sources))
	for i, source := range sources {
		volumes[i] = source.Volume
	}
	sortVolumes(volumes)
	if err := validateVolumes(volumes); err != nil {
		return 0, err
	}
	inventory, err := json.Marshal(volumes)
	if err != nil || len(inventory) > maxManifest {
		return 0, errors.New("Volume Backup inventory exceeds size limit")
	}
	bytes := uint64(len(inventory)) + 4096
	for i, source := range sources {
		c := capturer{ctx: ctx, estimate: &bytes, links: make(map[inode]string)}
		if err := c.entry(unix.AT_FDCWD, source.Directory, strconv.Itoa(i), 0); err != nil {
			return 0, fmt.Errorf("check Volume %s: %w", source.ID, err)
		}
	}
	// Gzip can expand and age adds overhead to each chunk.
	return bytes + bytes/16 + 4096, nil
}

type inode struct{ dev, ino uint64 }

type capturer struct {
	ctx       context.Context
	archive   *tar.Writer
	estimate  *uint64
	buf       []byte
	links     map[inode]string
	linkSize  int
	namesSize int
}

func (c *capturer) entry(parent int, name, member string, depth int) (err error) {
	defer func() {
		if err != nil {
			err = fmt.Errorf("%q: %w", member, err)
		}
	}()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	if len(member) > maxPath || depth > maxDepth {
		return errors.New("Volume Backup path exceeds length or depth limit")
	}
	var st unix.Stat_t
	if err := unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	typ := st.Mode & unix.S_IFMT
	if depth == 0 && typ != unix.S_IFDIR {
		return errors.New("Volume source must be a directory, not a link")
	}
	h := tar.Header{
		Name: member, Mode: int64(st.Mode & 0o7777), Uid: int(st.Uid), Gid: int(st.Gid), Format: tar.FormatPAX,
		AccessTime: time.Unix(st.Atim.Sec, st.Atim.Nsec), ModTime: time.Unix(st.Mtim.Sec, st.Mtim.Nsec),
	}
	switch typ {
	case unix.S_IFDIR, unix.S_IFREG:
		flags := unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_CLOEXEC | unix.O_NONBLOCK
		if typ == unix.S_IFDIR {
			flags |= unix.O_DIRECTORY
		}
		fd, err := unix.Openat(parent, name, flags, 0)
		if err != nil {
			return err
		}
		f := os.NewFile(uintptr(fd), name)
		defer f.Close()
		var opened unix.Stat_t
		if err := unix.Fstat(fd, &opened); err != nil {
			return err
		}
		if opened.Ino != st.Ino || opened.Dev != st.Dev || opened.Mode != st.Mode || opened.Size != st.Size {
			return errors.New("Volume entry changed during capture")
		}
		if typ == unix.S_IFDIR {
			h.Typeflag = tar.TypeDir
		} else {
			h.Typeflag, h.Size = tar.TypeReg, st.Size
		}
		id := inode{st.Dev, st.Ino}
		if typ == unix.S_IFREG && st.Nlink > 1 {
			if prior, ok := c.links[id]; ok {
				return c.header(&tar.Header{Name: member, Typeflag: tar.TypeLink, Linkname: prior, Format: tar.FormatPAX})
			}
			c.linkSize += len(member) + indexEntryBytes
			if c.linkSize > indexLimit {
				return errors.New("Volume Backup exceeds the hard-link index limit")
			}
			c.links[id] = member
		}
		h.PAXRecords, err = captureXattrs(func(b []byte) (int, error) { return unix.Flistxattr(fd, b) }, func(key string, b []byte) (int, error) { return unix.Fgetxattr(fd, key, b) })
		if err != nil {
			return err
		}
		if typ == unix.S_IFREG && st.Nlink > 1 {
			if h.PAXRecords == nil {
				h.PAXRecords = make(map[string]string, 1)
			}
			h.PAXRecords[linkableKey] = "1"
		}
		if err := c.header(&h); err != nil {
			return err
		}
		if typ == unix.S_IFDIR {
			return c.children(f, member, depth)
		}
		if c.estimate != nil {
			return nil
		}
		body := &io.LimitedReader{R: contextReader{c.ctx, f}, N: h.Size}
		if _, err := io.CopyBuffer(c.archive, body, c.buf); err != nil {
			return err
		}
		if body.N != 0 {
			return errors.New("Volume file was truncated during capture")
		}
		return nil
	case unix.S_IFLNK:
		var target [maxPath + 1]byte
		n, err := unix.Readlinkat(parent, name, target[:])
		if err != nil {
			return err
		}
		h.Typeflag, h.Linkname = tar.TypeSymlink, string(target[:n])
		if !safeLink(h.Linkname, depth-1) {
			return fmt.Errorf("unsafe or unrepresentable symlink target %q", h.Linkname)
		}
		local := fdPath(parent, name)
		h.PAXRecords, err = captureXattrs(func(b []byte) (int, error) { return unix.Llistxattr(local, b) }, func(key string, b []byte) (int, error) { return unix.Lgetxattr(local, key, b) })
		if err != nil {
			return err
		}
		return c.header(&h)
	default:
		return errors.New("unsupported Volume entry type (only directories, regular files and links are supported)")
	}
}

// Account for file padding, the fixed header and auxiliary PAX records.
func (c *capturer) header(h *tar.Header) error {
	if c.estimate == nil {
		return c.archive.WriteHeader(h)
	}
	size := uint64(h.Size) + uint64(4096+2*len(h.Name)+2*len(h.Linkname))
	for key, value := range h.PAXRecords {
		size += uint64(len(key) + len(value) + 32)
	}
	if size > math.MaxInt64-*c.estimate {
		return errors.New("Volume Backup exceeds the staging size limit")
	}
	*c.estimate += size
	return nil
}

func (c *capturer) children(dir *os.File, member string, depth int) error {
	var names []string
	start := c.namesSize
	defer func() { c.namesSize = start }()
	for {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		batch, err := dir.Readdirnames(256)
		for _, name := range batch {
			if !validName(name) {
				return fmt.Errorf("unrepresentable Volume entry name %q", name)
			}
			c.namesSize += len(name) + indexEntryBytes
			if c.namesSize > indexLimit {
				return errors.New("Volume Backup exceeds the directory order index limit")
			}
		}
		names = append(names, batch...)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if err := c.entry(int(dir.Fd()), name, member+"/"+name, depth+1); err != nil {
			return err
		}
	}
	return nil
}
