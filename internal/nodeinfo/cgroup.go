package nodeinfo

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Cgroup is one read of the cgroup Pantalan runs in: normally
// pantalan.service's, so the programs it starts count too.
type Cgroup struct {
	// MemoryUsed is memory.current less memory.stat's inactive_file, in
	// bytes: the rule docker stats, and so the Containers tab, uses.
	MemoryUsed uint64
	// CPUUsec is cpu.stat's usage_usec: the CPU time it has used, in
	// microseconds. A share needs two of them (see Sample).
	CPUUsec uint64
}

// ReadCgroup reads this process's own cgroup: its cgroup v2 entry in
// self/cgroup under ProcRoot, read under CgroupRoot. A cgroup v1 host
// has no such entry, which is an error.
func (h Host) ReadCgroup() (Cgroup, error) {
	cg, err := h.readCgroup()
	if err != nil {
		return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: %w", err)
	}
	return cg, nil
}

func (h Host) readCgroup() (Cgroup, error) {
	path, err := readParsed(filepath.Join(h.ProcRoot, "self/cgroup"), parseSelfCgroup)
	if err != nil {
		return Cgroup{}, err
	}
	dir := filepath.Join(h.CgroupRoot, path)
	current, err := readParsed(filepath.Join(dir, "memory.current"), parseUint)
	if err != nil {
		return Cgroup{}, err
	}
	inactive, err := readParsed(filepath.Join(dir, "memory.stat"), statValue("inactive_file"))
	if err != nil {
		return Cgroup{}, err
	}
	usec, err := readParsed(filepath.Join(dir, "cpu.stat"), statValue("usage_usec"))
	if err != nil {
		return Cgroup{}, err
	}
	return Cgroup{MemoryUsed: current - min(inactive, current), CPUUsec: usec}, nil
}

// readParsed is parse of the file at path; a parse error names the file.
func readParsed[T any](path string, parse func([]byte) (T, error)) (T, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		var zero T
		return zero, err // it names the path
	}
	v, err := parse(data)
	if err != nil {
		return v, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return v, nil
}

// parseSelfCgroup is the cgroup v2 path in /proc/self/cgroup: its "0::"
// entry.
func parseSelfCgroup(b []byte) (string, error) {
	for line := range strings.Lines(string(b)) {
		if path, ok := strings.CutPrefix(strings.TrimSpace(line), "0::"); ok {
			return path, nil
		}
	}
	return "", errors.New("no cgroup v2 entry")
}

func parseUint(b []byte) (uint64, error) {
	return strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
}

// statValue parses key's value out of a cgroup file of "key value" lines,
// such as memory.stat and cpu.stat.
func statValue(key string) func([]byte) (uint64, error) {
	return func(b []byte) (uint64, error) {
		for line := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(strings.TrimSpace(line), key+" "); ok {
				n, err := strconv.ParseUint(v, 10, 64)
				if err != nil {
					return 0, fmt.Errorf("%s: %w", key, err)
				}
				return n, nil
			}
		}
		return 0, fmt.Errorf("no %s", key)
	}
}
