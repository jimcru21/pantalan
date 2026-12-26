package volumebackup

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	xattrPrefix = "PANTALAN.xattr."
	linkableKey = "PANTALAN.linkable"
	maxXattrs   = 512 << 10 // Encoded per entry, below archive/tar's PAX limit.
	linuxXattr  = 64 << 10
)

type xattr struct {
	name  string
	value []byte
}

type metadata struct {
	uid, gid int
	mode     uint32
	at, mt   time.Time
	attrs    []xattr
}

func captureXattrs(list func([]byte) (int, error), get func(string, []byte) (int, error)) (map[string]string, error) {
	size, err := list(nil)
	if errors.Is(err, unix.ENOTSUP) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list extended attributes: %w", err)
	}
	if size == 0 {
		return nil, nil
	}
	if size > linuxXattr {
		return nil, errors.New("extended attribute name list exceeds Linux size limit")
	}
	listBuf := make([]byte, size)
	n, err := list(listBuf)
	if err != nil {
		return nil, fmt.Errorf("read extended attribute names: %w", err)
	}
	records := make(map[string]string)
	total := 0
	for name := range strings.SplitSeq(strings.TrimSuffix(string(listBuf[:n]), "\x00"), "\x00") {
		size, err := get(name, nil)
		if err != nil {
			return nil, fmt.Errorf("size of extended attribute %q: %w", name, err)
		}
		key := xattrPrefix + base64.RawURLEncoding.EncodeToString([]byte(name))
		total += len(key) + base64.StdEncoding.EncodedLen(size) + 32
		if size > linuxXattr || total > maxXattrs {
			return nil, errors.New("extended attributes cannot be represented in a Volume Backup entry")
		}
		value := make([]byte, size)
		n, err := get(name, value)
		if err != nil {
			return nil, fmt.Errorf("read extended attribute %q: %w", name, err)
		}
		if n != size {
			return nil, fmt.Errorf("extended attribute %q changed during capture", name)
		}
		records[key] = base64.StdEncoding.EncodeToString(value)
	}
	return records, nil
}

func archiveMetadata(h *tar.Header) (metadata, bool, error) {
	if h.Uid < 0 || uint64(h.Uid) >= math.MaxUint32 || h.Gid < 0 || uint64(h.Gid) >= math.MaxUint32 ||
		h.Mode < 0 || h.Mode > 0o7777 || h.ModTime.IsZero() || h.AccessTime.IsZero() ||
		h.Uname != "" || h.Gname != "" || h.Devmajor != 0 || h.Devminor != 0 || !h.ChangeTime.IsZero() || len(h.Xattrs) != 0 {
		return metadata{}, false, errors.New("unrepresentable Volume Backup ownership, mode or timestamps")
	}
	m := metadata{uid: h.Uid, gid: h.Gid, mode: uint32(h.Mode), at: h.AccessTime, mt: h.ModTime}
	linkable, err := readMetadataRecords(h, &m)
	return m, linkable, err
}

func readMetadataRecords(h *tar.Header, m *metadata) (bool, error) {
	var linkable bool
	total := 0
	for key, value := range h.PAXRecords {
		switch key {
		case "path", "linkpath", "size", "atime", "mtime", "uid", "gid":
		case linkableKey:
			if h.Typeflag != tar.TypeReg || value != "1" {
				return false, errors.New("invalid Volume Backup hard-link metadata")
			}
			linkable = true
		default:
			if !strings.HasPrefix(key, xattrPrefix) {
				return false, fmt.Errorf("unsupported Volume Backup extended header %q", key)
			}
			total += len(key) + len(value) + 32
			if total > maxXattrs {
				return false, errors.New("Volume Backup extended attributes exceed size limit")
			}
			nameBytes, err := base64.RawURLEncoding.Strict().DecodeString(strings.TrimPrefix(key, xattrPrefix))
			name := string(nameBytes)
			if err != nil || len(name) == 0 || len(name) > 255 || strings.ContainsRune(name, 0) {
				return false, errors.New("invalid Volume Backup extended attribute name")
			}
			attr, err := base64.StdEncoding.Strict().DecodeString(value)
			if err != nil || len(attr) > linuxXattr {
				return false, fmt.Errorf("invalid Volume Backup extended attribute %q", name)
			}
			m.attrs = append(m.attrs, xattr{name, attr})
		}
	}
	return linkable, nil
}

func fdPath(dir int, name string) string {
	return "/proc/self/fd/" + strconv.Itoa(dir) + "/" + name
}

func (m metadata) restore(root *os.Root, local, name string, symlink bool) error {
	if err := root.Lchown(name, m.uid, m.gid); err != nil {
		return err
	}
	if !symlink {
		if err := unix.Chmod(local, m.mode); err != nil {
			return err
		}
	}
	for _, attr := range m.attrs {
		if err := unix.Lsetxattr(local, attr.name, attr.value, 0); err != nil {
			return fmt.Errorf("restore extended attribute %q: %w", attr.name, err)
		}
		got := make([]byte, len(attr.value))
		n, err := unix.Lgetxattr(local, attr.name, got)
		if err != nil {
			return fmt.Errorf("check restored extended attribute %q: %w", attr.name, err)
		}
		if n != len(got) || !bytes.Equal(got, attr.value) {
			return fmt.Errorf("staging filesystem cannot preserve extended attribute %q", attr.name)
		}
	}
	at := unix.Timespec{Sec: m.at.Unix(), Nsec: int64(m.at.Nanosecond())}
	mt := unix.Timespec{Sec: m.mt.Unix(), Nsec: int64(m.mt.Nanosecond())}
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, local, []unix.Timespec{at, mt}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return err
	}
	var st unix.Stat_t
	if err := unix.Lstat(local, &st); err != nil {
		return err
	}
	if st.Uid != uint32(m.uid) || st.Gid != uint32(m.gid) || st.Mode&0o7777 != m.mode || st.Atim != at || st.Mtim != mt {
		return errors.New("staging filesystem cannot preserve Volume entry ownership, mode or timestamps")
	}
	return nil
}
