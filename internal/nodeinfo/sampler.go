package nodeinfo

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

const (
	// SampleInterval is how often the sampler reads the host.
	SampleInterval = 5 * time.Second
	// HistoryLen is how many samples the ring keeps: 10 minutes' worth.
	HistoryLen = 120
)

// Sample is one reading of the host as the sampler stored it.
type Sample struct {
	Reading
	At time.Time // when it was read
	// CPU is the busy share of all CPUs since the previous sample, 0–100.
	// HasCPU is false for the first sample, which has nothing to compare
	// with, and when the counters didn't move.
	CPUPercent float64
	HasCPU     bool
	// Pantalan is Pantalan's own cgroup; HasPantalan is false when it
	// wasn't read.
	Pantalan    Cgroup
	HasPantalan bool
	// PantalanCPUPercent is Pantalan's cgroup's share of all CPUs since
	// the previous sample, 0–100, the same unit as CPUPercent.
	// HasPantalanCPU is false without two cgroup reads to compare.
	PantalanCPUPercent float64
	HasPantalanCPU     bool
}

// userHZ is the clock ticks a second /proc/stat counts in: USER_HZ,
// which Linux fixes at 100 for userspace.
const userHZ = 100

// Snapshot is the sampler's state: the newest sample and the ring.
type Snapshot struct {
	// History is the ring, oldest first; its last entry is the latest
	// sample. It is empty until a read succeeds.
	History []Sample
	// Err is why the latest read failed, if it did. History then still
	// holds the earlier samples.
	Err error
	// PantalanErr is why Pantalan's own cgroup couldn't be read in the
	// latest sample, if it couldn't. It doesn't make Err.
	PantalanErr error
}

// Latest is the newest sample, if any.
func (s Snapshot) Latest() (Sample, bool) {
	if len(s.History) == 0 {
		return Sample{}, false
	}
	return s.History[len(s.History)-1], true
}

// Sampler reads the host in the background into a ring of HistoryLen
// samples, which feeds the sparklines and the CPU delta.
type Sampler struct {
	host Host
	log  *slog.Logger
	now  func() time.Time

	mu      sync.Mutex
	ring    []Sample // oldest first, at most HistoryLen
	prevCPU CPUTimes
	prevCg  *Cgroup // the previous sample's, nil when it had none
	err     error
	cgErr   error // Pantalan's cgroup's, apart from the host's
}

func NewSampler(host Host, log *slog.Logger, now func() time.Time) *Sampler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Sampler{host: host, log: log, now: now}
}

// Run samples once at once and then on every tick until ctx is done.
// ticks is nil in production, which means every SampleInterval.
func (s *Sampler) Run(ctx context.Context, ticks <-chan time.Time) {
	if ticks == nil {
		t := time.NewTicker(SampleInterval)
		defer t.Stop()
		ticks = t.C
	}
	s.sample()
	for {
		select {
		case <-ticks:
			s.sample()
		case <-ctx.Done():
			return
		}
	}
}

func (s *Sampler) sample() {
	r, err := s.host.Read()
	var cg Cgroup
	var cgErr error
	readCgroup := s.host.CgroupRoot != ""
	if readCgroup {
		cg, cgErr = s.host.ReadCgroup()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// Logged once per failure, as the host's are.
	if cgErr != nil && (s.cgErr == nil || s.cgErr.Error() != cgErr.Error()) {
		s.log.Warn("read Pantalan's cgroup", "err", cgErr)
	} else if cgErr == nil && s.cgErr != nil {
		s.log.Info("read Pantalan's cgroup recovered")
	}
	s.cgErr = cgErr
	if err != nil {
		// Logged once per failure, not on every tick of a lasting one.
		if s.err == nil || s.err.Error() != err.Error() {
			s.log.Warn("read host", "err", err)
		}
		s.err = err
		return
	}
	if s.err != nil {
		s.log.Info("read host recovered")
		s.err = nil
	}
	smp := Sample{Reading: r, At: s.now(), Pantalan: cg, HasPantalan: readCgroup && cgErr == nil}
	if len(s.ring) > 0 && r.CPU.Total > s.prevCPU.Total && r.CPU.Busy >= s.prevCPU.Busy {
		smp.CPUPercent = 100 * float64(r.CPU.Busy-s.prevCPU.Busy) / float64(r.CPU.Total-s.prevCPU.Total)
		smp.HasCPU = true
	}
	if smp.HasPantalan && s.prevCg != nil && r.CPU.Total > s.prevCPU.Total && cg.CPUUsec >= s.prevCg.CPUUsec {
		usec := float64(r.CPU.Total-s.prevCPU.Total) * 1e6 / userHZ
		smp.PantalanCPUPercent = 100 * float64(cg.CPUUsec-s.prevCg.CPUUsec) / usec
		smp.HasPantalanCPU = true
	}
	s.prevCPU, s.prevCg = r.CPU, nil
	if smp.HasPantalan {
		s.prevCg = &cg
	}
	if len(s.ring) == HistoryLen {
		s.ring = append(s.ring[:0], s.ring[1:]...)
	}
	s.ring = append(s.ring, smp)
}

// Snapshot returns a copy of the sampler's state.
func (s *Sampler) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return Snapshot{History: append([]Sample(nil), s.ring...), Err: s.err, PantalanErr: s.cgErr}
}
