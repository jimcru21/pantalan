package volumebackup

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	inventoryName = "volumes.json"
	maxDepth      = 128
	maxPath       = 4095
	// shortcut: directory ordering and hard-link indexes are capped in memory; use an external index if these limits block a real Volume.
	indexLimit      = 16 << 20
	indexEntryBytes = 48
)

func validName(name string) bool {
	return len(name) > 0 && len(name) <= 255 && name != "." && name != ".." &&
		!strings.ContainsAny(name, "/\x00") && utf8.ValidString(name)
}

// Only leading parent steps are safe. After a named component, '..' could
// follow a symlink and climb from somewhere other than the lexical parent.
func safeLink(target string, parentDepth int) bool {
	if target == "" || len(target) > maxPath || strings.HasPrefix(target, "/") || !utf8.ValidString(target) {
		return false
	}
	named := false
	for part := range strings.SplitSeq(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if named || parentDepth == 0 {
				return false
			}
			parentDepth--
		default:
			if !validName(part) {
				return false
			}
			named = true
		}
	}
	return true
}

// Limit how much archive/tar can consume internally while decoding a header,
// including extension records. File bodies are read separately without a cap.
type tarInput struct {
	io.Reader
	remaining int64
}

func (r *tarInput) Read(b []byte) (int, error) {
	if r.remaining == 0 {
		return 0, errors.New("Volume Backup tar header exceeds size limit")
	}
	if int64(len(b)) > r.remaining {
		b = b[:r.remaining]
	}
	n, err := r.Reader.Read(b)
	r.remaining -= int64(n)
	return n, err
}

type archiveSize struct {
	dataBytes       int64
	entries, inodes uint64
}

func scanArchive(ctx context.Context, in io.Reader, volumes []Volume, target *extractor) (archiveSize, error) {
	compressed := bufio.NewReader(contextReader{ctx, in})
	gzipReader, err := gzip.NewReader(compressed)
	if err != nil {
		return archiveSize{}, err
	}
	defer gzipReader.Close()
	gzipReader.Multistream(false)
	const headerLimit = 1 << 20
	wire := &tarInput{Reader: contextReader{ctx, gzipReader}, remaining: headerLimit}
	archive := tar.NewReader(wire)
	h, err := archive.Next()
	if err != nil {
		return archiveSize{}, fmt.Errorf("read Volume Backup archive inventory: %w", err)
	}
	if h.Name != inventoryName || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > maxManifest || len(h.PAXRecords) != 0 {
		return archiveSize{}, errors.New("invalid or missing Volume Backup archive inventory")
	}
	raw := make([]byte, h.Size)
	if _, err := io.ReadFull(archive, raw); err != nil {
		return archiveSize{}, err
	}
	var listed []Volume
	if err := json.Unmarshal(raw, &listed); err != nil || !slices.Equal(volumes, listed) {
		return archiveSize{}, errors.New("Volume Backup archive inventory does not match the manifest")
	}
	tree := archiveTree{volumes: volumes, target: target}
	// In addition to the archive entries, extraction allocates a staging root.
	size := archiveSize{entries: 1, inodes: 1}
	padding := (512 - h.Size%512) % 512
	for {
		wire.remaining = headerLimit
		h, err := archive.Next()
		if err == io.EOF {
			if headerLimit-wire.remaining != padding+1024 {
				return archiveSize{}, errors.New("Volume Backup tar end marker is missing or truncated")
			}
			break
		}
		if err != nil {
			return archiveSize{}, err
		}
		wire.remaining = math.MaxInt64
		if err := tree.entry(h, archive); err != nil {
			return archiveSize{}, fmt.Errorf("%q: %w", h.Name, err)
		}
		size.entries++
		if h.Typeflag != tar.TypeLink {
			size.inodes++
		}
		padding = (512 - h.Size%512) % 512
	}
	var extra [1]byte
	if n, err := io.ReadFull(gzipReader, extra[:]); n != 0 || err != io.EOF {
		return archiveSize{}, errors.New("damaged or extra data after Volume Backup archive")
	}
	if _, err := compressed.ReadByte(); err != io.EOF {
		return archiveSize{}, errors.New("damaged or extra data after compressed Volume Backup")
	}
	if tree.nextVolume != len(volumes) {
		return archiveSize{}, errors.New("Volume Backup is missing a Volume root")
	}
	size.dataBytes = tree.bytes
	return size, tree.closeTo(0)
}

type archiveDir struct {
	name, last, destination string
	meta                    metadata
}

type archiveTree struct {
	volumes    []Volume
	nextVolume int
	dirs       []archiveDir
	links      map[string]struct{}
	linkSize   int
	bytes      int64
	target     *extractor
}

func (t *archiveTree) closeTo(n int) error {
	for len(t.dirs) > n {
		i := len(t.dirs) - 1
		dir := t.dirs[i]
		if t.target != nil {
			if err := t.target.restore(dir.destination, dir.meta, false); err != nil {
				return fmt.Errorf("restore directory metadata at %q: %w", dir.name, err)
			}
		}
		t.dirs[i] = archiveDir{}
		t.dirs = t.dirs[:i]
	}
	return nil
}

func (t *archiveTree) entry(h *tar.Header, body io.Reader) error {
	parent, name := path.Split(h.Name)
	parent = strings.TrimSuffix(parent, "/")
	depth := strings.Count(h.Name, "/")
	if !validName(name) || len(h.Name) > maxPath || depth > maxDepth || (depth > 0 && parent == "") {
		return errors.New("unsafe or unrepresentable Volume Backup path")
	}
	if err := t.closeTo(depth); err != nil {
		return err
	}
	var destination string
	if depth == 0 {
		if h.Typeflag != tar.TypeDir || t.nextVolume == len(t.volumes) || name != strconv.Itoa(t.nextVolume) {
			return errors.New("unexpected or out-of-order Volume Backup root directory")
		}
		destination = t.volumes[t.nextVolume].ID
		t.nextVolume++
		clear(t.links)
		t.linkSize = 0
	} else {
		if len(t.dirs) != depth || t.dirs[depth-1].name != parent || name <= t.dirs[depth-1].last {
			return errors.New("unsafe Volume Backup path, duplicate entry or missing parent directory")
		}
		t.dirs[depth-1].last = name
		destination = t.dirs[depth-1].destination + "/" + name
	}
	if h.Size < 0 || (h.Typeflag != tar.TypeReg && h.Size != 0) {
		return errors.New("invalid Volume Backup entry size")
	}
	if h.Typeflag == tar.TypeLink {
		if _, ok := t.links[h.Linkname]; !ok {
			return errors.New("unsafe hard link: target is not an earlier regular file within the same Volume")
		}
		if h.Mode != 0 || h.Uid != 0 || h.Gid != 0 || h.Uname != "" || h.Gname != "" ||
			h.Devmajor != 0 || h.Devminor != 0 || !h.AccessTime.IsZero() || !h.ChangeTime.IsZero() ||
			h.ModTime.Unix() != 0 || h.ModTime.Nanosecond() != 0 {
			return errors.New("unrepresentable Volume Backup hard-link metadata; links share the target's metadata")
		}
		for key := range h.PAXRecords {
			if key != "path" && key != "linkpath" {
				return fmt.Errorf("unsupported Volume Backup hard-link extended header %q", key)
			}
		}
		if t.target != nil {
			_, suffix, _ := strings.Cut(h.Linkname, "/")
			return t.target.root.Link(t.dirs[0].destination+"/"+suffix, destination)
		}
		return nil
	}
	if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeSymlink {
		return errors.New("unsupported Volume Backup archive entry type")
	}
	if (h.Typeflag == tar.TypeSymlink && (h.Mode != 0o777 || !safeLink(h.Linkname, depth-1))) || (h.Typeflag != tar.TypeSymlink && h.Linkname != "") {
		return errors.New("unsafe or unrepresentable Volume Backup link target")
	}
	meta, linkable, err := archiveMetadata(h)
	if err != nil {
		return err
	}
	switch h.Typeflag {
	case tar.TypeDir:
		dir := archiveDir{name: h.Name, destination: destination}
		if t.target != nil {
			if err := t.target.root.Mkdir(destination, 0o700); err != nil {
				return err
			}
			dir.meta = meta
		}
		t.dirs = append(t.dirs, dir)
	case tar.TypeReg:
		if t.bytes > math.MaxInt64-h.Size {
			return errors.New("Volume Backup data size overflows")
		}
		t.bytes += h.Size
		if linkable {
			t.linkSize += len(h.Name) + indexEntryBytes
			if t.linkSize > indexLimit {
				return errors.New("Volume Backup exceeds the hard-link index limit")
			}
			if t.links == nil {
				t.links = make(map[string]struct{})
			}
			t.links[h.Name] = struct{}{}
		}
		if t.target == nil {
			_, err := io.Copy(io.Discard, body)
			return err
		}
		return t.target.file(destination, body, meta)
	case tar.TypeSymlink:
		if t.target != nil {
			if err := t.target.root.Symlink(h.Linkname, destination); err != nil {
				return err
			}
			return t.target.restore(destination, meta, true)
		}
	}
	return nil
}
