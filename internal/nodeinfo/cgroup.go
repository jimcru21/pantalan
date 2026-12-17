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
	data, err := os.ReadFile(filepath.Join(h.ProcRoot, "self/cgroup"))
	if err != nil {
		return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: %w", err)
	}
	path, found := "", false
	for line := range strings.Lines(string(data)) {
		if path, found = strings.CutPrefix(strings.TrimSpace(line), "0::"); found {
			break
		}
	}
	if !found {
		return Cgroup{}, errors.New("read Pantalan's cgroup: no cgroup v2 entry in /proc/self/cgroup")
	}
	dir := filepath.Join(h.CgroupRoot, path)
	current, err := os.ReadFile(filepath.Join(dir, "memory.current"))
	if err != nil {
		return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: %w", err)
	}
	used, err := strconv.ParseUint(strings.TrimSpace(string(current)), 10, 64)
	if err != nil {
		return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: memory.current: %w", err)
	}
	stat, err := os.ReadFile(filepath.Join(dir, "memory.stat"))
	if err != nil {
		return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: %w", err)
	}
	for line := range strings.Lines(string(stat)) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "inactive_file ")
		if !ok {
			continue
		}
		inactive, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: memory.stat inactive_file: %w", err)
		}
		if inactive < used {
			used -= inactive
		}
		break
	}
	cpu, err := os.ReadFile(filepath.Join(dir, "cpu.stat"))
	if err != nil {
		return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: %w", err)
	}
	for line := range strings.Lines(string(cpu)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "usage_usec "); ok {
			usec, err := strconv.ParseUint(v, 10, 64)
			if err != nil {
				return Cgroup{}, fmt.Errorf("read Pantalan's cgroup: cpu.stat usage_usec: %w", err)
			}
			return Cgroup{MemoryUsed: used, CPUUsec: usec}, nil
		}
	}
	return Cgroup{}, errors.New("read Pantalan's cgroup: no usage_usec in cpu.stat")
}
