package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/poll"
)

// Usage (see GLOSSARY.md): once a minute, a point for each App and
// Database from one stats read of its running container, for each App
// the proxy counted Traffic for, and for the Node and each of its disks
// from the host's samples of the minute, kept for
// usageKept in the SQLite file (ADR 0011). Points are an App's or a
// Database's, never a container's, so the history goes on across
// Deployments, renames and Project moves.

const (
	usageKept       = 7 * 24 * time.Hour
	usagePruneEvery = time.Hour
	// NodeSubject is the first Node's points' subject, its ID; each of its
	// disks' is NodeSubject:path, a part of it. An added Node's is its ID.
	NodeSubject = domain.FirstNodeID
)

// UsagePoint is one subject's Usage in one minute.
type UsagePoint struct {
	Subject string    // the App's or the Database's ID, or the Node's (NodeSubject) or a disk's
	At      time.Time // the minute
	// CPU is the CPUs used on average over the minute (1 is one whole
	// CPU); nil on the first read of a container.
	CPU *float64
	// MemoryUsed is what was used at the read; MemoryLimit is the
	// container's limit, or the Node's memory without one. Both nil
	// without a read: a point of Traffic only.
	MemoryUsed, MemoryLimit *uint64
	// Load is the Node's 1-minute load at the minute's end.
	Load *float64
	// DiskUsed and DiskTotal are a Node disk's, in bytes.
	DiskUsed, DiskTotal *uint64
	// Traffic is the App's, nil for a Database, an App the proxy has no
	// route for, or one with no request and no container read.
	Traffic *Traffic
	// Connections are a Database's open connections and DataBytes the
	// size of its data, nil for an App or when its query failed.
	Connections, DataBytes *uint64
}

// Traffic (see GLOSSARY.md) is the requests the proxy passed to one App
// in a minute: how many, how many were answered 5xx (the proxy's own
// 502 too), and the p95 of the time until the App started answering, 0
// with no requests.
type Traffic struct {
	Requests, Errors uint64
	P95              time.Duration
}

// UsageRepository keeps the Usage points. Deleting an App or a Database
// (AppRepository.DeleteApp, DatabaseRepository.DeleteDatabase) deletes
// its points too.
type UsageRepository interface {
	// AddUsagePoints stores points, each replacing any of its subject
	// and minute.
	AddUsagePoints(ctx context.Context, points []UsagePoint) error
	// ListUsagePoints returns the points of subject and of its parts
	// (subject:part) from from up to, not including, to, oldest first.
	ListUsagePoints(ctx context.Context, subject string, from, to time.Time) ([]UsagePoint, error)
	// DeleteUsagePointsBefore deletes every point older than t.
	DeleteUsagePointsBefore(ctx context.Context, t time.Time) error
	// AddCrash stores c, replacing any of its subject and time. Deleting
	// an App or a Database deletes its Crashes too.
	AddCrash(ctx context.Context, c Crash) error
	// ListCrashes returns subject's Crashes from from up to, not
	// including, to, oldest first.
	ListCrashes(ctx context.Context, subject string, from, to time.Time) ([]Crash, error)
	// DeleteCrashesBefore deletes every Crash older than t.
	DeleteCrashesBefore(ctx context.Context, t time.Time) error
}

// ContainerUsage is one running container's read: its labels, its CPU
// counters and its memory.
type ContainerUsage struct {
	ID string
	// App and Deployment, or Database, are its labels' values.
	App, Deployment, Database string
	// CPUTotal is the CPU time it has used and SystemCPUTotal the
	// Node's, both cumulative, in ns, spread over CPUs.
	CPUTotal, SystemCPUTotal, CPUs uint64
	// MemoryUsed is now; MemoryLimit is its limit, or the Node's memory
	// without one.
	MemoryUsed, MemoryLimit uint64
	// CPU is its CPU since Docker's previous read of it (1 is one CPU);
	// nil on the first.
	CPU *float64
}

// UsageReader reads the containers the Usage points come from.
type UsageReader interface {
	// ReadContainers reads each running container of an App or a
	// Database once, leaving out one whose read failed. Its error is
	// Docker being unreachable.
	ReadContainers(ctx context.Context) ([]ContainerUsage, error)
	// ReadContainer reads the running container labelled label=value
	// alone; false when none runs. Its error is Docker being unreachable.
	ReadContainer(ctx context.Context, label, value string) (ContainerUsage, bool, error)
	// ReadNode reads the Node's Usage from its host's samples from from
	// up to, not including, to; false when there is none.
	ReadNode(ctx context.Context, from, to time.Time) (NodeUsage, bool)
}

// NodeUsage is the Node's Usage over a minute.
type NodeUsage struct {
	// CPU is the busy share of all its CPUs (1 is all of them), on
	// average; nil when no sample has it.
	CPU *float64
	// MemoryUsed is the highest of the minute's samples.
	MemoryUsed, MemoryTotal uint64
	Load                    float64 // the 1-minute load at the last sample
	// Disks are those the Node health panel shows, at the last sample.
	Disks []NodeDisk
}

// TrafficCounter is the proxy, counting each App's Traffic.
type TrafficCounter interface {
	// TakeTraffic returns the Traffic of each App with a route, or with
	// a request since the last take, and starts counting again.
	TakeTraffic() map[string]Traffic
}

// UsageNodes are the Nodes and their Node agents (NodeService).
type UsageNodes interface {
	List(ctx context.Context) ([]domain.Node, error)
	// Get returns domain.ErrNotFound when there is no Node with ID id.
	Get(ctx context.Context, id string) (domain.Node, error)
	Connected(id string) bool
	// Read is what Node id's Node agent reads of its Node now.
	Read(ctx context.Context, id string) (NodeAgentReading, error)
}

type UsageDeps struct {
	Points      UsageRepository
	Reader      UsageReader
	Nodes       UsageNodes
	Apps        AppRepository
	Deployments DeploymentRepository
	Databases   DatabaseRepository
	// Projects names a Crash's Project in its Notification, which
	// Notifications records; nil records none.
	Projects      ProjectRepository
	Notifications *NotificationService
	Log           *slog.Logger
	Now           func() time.Time
}

// UsageService records the Usage of Apps and Databases (Run) and answers
// it per range.
type UsageService struct {
	deps UsageDeps
	// Run's own: each container's read at the minute before, which the
	// next one's CPU is worked out against, the last minute recorded,
	// and when old points were last deleted.
	before           map[string]ContainerUsage
	recorded, pruned time.Time

	// appNodes read the containers on each App Node, take its Traffic,
	// and run each Database's usage query in its container there
	// (ADR 0008).
	appNodes *AppNodes
	stops    *expectedStops
	// crashed is ObserveContainer's: the last Crash of each container,
	// while the other half of it may still come.
	crashMu sync.Mutex
	crashed map[string]Crash
}

func NewUsageService(deps UsageDeps) *UsageService {
	return &UsageService{deps: deps, stops: &expectedStops{now: deps.Now}, crashed: map[string]Crash{}}
}

// UseAppNodes has Run read the containers and take the Traffic on the
// App Nodes of appNodes, which are made after u, as they expect its stops
// (ExpectingStops). Call it before Run.
func (u *UsageService) UseAppNodes(appNodes *AppNodes) { u.appNodes = appNodes }

// Run records the minute of each tick, until ctx ends. A tick for a
// minute already recorded, or an earlier one, records nothing.
func (u *UsageService) Run(ctx context.Context, ticks <-chan time.Time) {
	for {
		select {
		case t := <-ticks:
			if at := t.Truncate(time.Minute); at.After(u.recorded) {
				u.recorded = at
				u.record(ctx, at)
			}
		case <-ctx.Done():
			return
		}
	}
}

// record writes the points of the minute at, and once an hour deletes
// the points older than usageKept. A container that couldn't be read
// gets no point: a gap. An App's Traffic of no request is written only
// with its container's point, so a stopped App, or one with no live
// Deployment, charts no zeros that never happened; any request it had is
// written regardless, so an App that is down shows its 502s.
func (u *UsageService) record(ctx context.Context, at time.Time) {
	if at.Sub(u.pruned) >= usagePruneEvery {
		if err := errors.Join(u.deps.Points.DeleteUsagePointsBefore(ctx, at.Add(-usageKept)), u.deps.Points.DeleteCrashesBefore(ctx, at.Add(-usageKept))); err != nil {
			u.deps.Log.Error("delete old usage points", "err", err)
		} else {
			u.pruned = at
		}
	}
	nodes, err := u.deps.Nodes.List(ctx)
	if err != nil {
		u.deps.Log.Error("read usage: list nodes", "err", err)
	}
	traffic := u.takeTraffic(ctx, nodes)
	points := u.read(ctx, at, nodes)
	if n, ok := u.deps.Reader.ReadNode(ctx, at.Add(-time.Minute), at); ok {
		points = append(points, nodePoints(NodeSubject, at, n)...)
	}
	points = append(points, u.readAddedNodes(ctx, at, nodes)...)
	for i := range points {
		if t, ok := traffic[points[i].Subject]; ok {
			points[i].Traffic = &t
		}
	}
	for app, t := range traffic {
		if t.Requests > 0 && !slices.ContainsFunc(points, func(p UsagePoint) bool { return p.Subject == app }) {
			points = append(points, UsagePoint{Subject: app, At: at, Traffic: &t})
		}
	}
	if err := u.deps.Points.AddUsagePoints(ctx, points); err != nil {
		u.deps.Log.Error("record usage", "err", err)
	}
}

// nodePoints are the points of the Node with ID id, and of its disks, in
// the minute at.
func nodePoints(id string, at time.Time, n NodeUsage) []UsagePoint {
	points := []UsagePoint{{Subject: id, At: at, CPU: n.CPU, MemoryUsed: &n.MemoryUsed, MemoryLimit: &n.MemoryTotal, Load: &n.Load}}
	for _, d := range n.Disks {
		used := d.Total - min(d.Free, d.Total)
		points = append(points, UsagePoint{Subject: id + ":" + d.Path, At: at, DiskUsed: &used, DiskTotal: &d.Total})
	}
	return points
}

// readAddedNodes are the points of the minute at of each added Node whose
// Node agent is connected and read its Usage; the others get none: a gap.
// An added Node's points have its ID as their subject, as the first
// Node's have NodeSubject, its ID.
func (u *UsageService) readAddedNodes(ctx context.Context, at time.Time, nodes []domain.Node) []UsagePoint {
	reads := make([]*NodeUsage, len(nodes))
	poll.For(ctx, len(nodes), func(i int) {
		n := nodes[i]
		if !n.Added() || !u.deps.Nodes.Connected(n.ID) {
			return
		}
		rctx, cancel := context.WithTimeout(ctx, nodeReadTimeout)
		r, err := u.deps.Nodes.Read(rctx, n.ID)
		cancel()
		if err != nil {
			u.deps.Log.Warn("read a Node's usage", "node", n.ID, "err", err)
			return
		}
		reads[i] = r.Usage
	})
	var points []UsagePoint
	for i, r := range reads {
		if r != nil {
			points = append(points, nodePoints(nodes[i].ID, at, *r)...)
		}
	}
	return points
}

// nodeReadTimeout bounds one added Node's read, so a slow link can't hold
// up the minute's points.
const nodeReadTimeout = 10 * time.Second

// readsOn are the IDs of the App Nodes to read Usage on: each of nodes
// that can be reached, and the first Node even when they couldn't be
// listed.
func (u *UsageService) readsOn(nodes []domain.Node) []string {
	ids := []string{domain.FirstNodeID}
	for _, n := range nodes {
		if n.Role != domain.NodeRoleApp || slices.Contains(ids, n.ID) {
			continue
		}
		if _, err := u.appNodes.Reach(n.ID); err == nil {
			ids = append(ids, n.ID)
		}
	}
	return ids
}

// takeTraffic is each App's Traffic, as the proxies of the App Nodes
// among nodes (readsOn) counted it: an App moved mid-minute has some on
// each Node. A Node whose take fails adds none: a gap.
func (u *UsageService) takeTraffic(ctx context.Context, nodes []domain.Node) map[string]Traffic {
	ids := u.readsOn(nodes)
	taken := make([]map[string]Traffic, len(ids))
	poll.For(ctx, len(ids), func(i int) {
		id := ids[i]
		node, err := u.appNodes.Reach(id)
		if err == nil {
			taken[i], err = node.TakeTraffic(ctx)
		}
		if err != nil {
			u.deps.Log.Warn("take an App Node's traffic", "node", id, "err", err)
			taken[i] = nil
		}
	})
	traffic := map[string]Traffic{}
	for _, readings := range taken {
		for app, t := range readings {
			had := traffic[app]
			traffic[app] = Traffic{Requests: had.Requests + t.Requests, Errors: had.Errors + t.Errors, P95: max(had.P95, t.P95)}
		}
	}
	return traffic
}

// nodeContainer is a container's read and the Runtime of the App Node
// it runs on.
type nodeContainer struct {
	ContainerUsage
	rt Runtime
}

// readContainers reads the containers on the App Nodes among nodes
// (readsOn). A Node whose read fails is left out: a gap.
func (u *UsageService) readContainers(ctx context.Context, nodes []domain.Node) []nodeContainer {
	ids := u.readsOn(nodes)
	type reading struct {
		containers []ContainerUsage
		rt         Runtime
	}
	reads := make([]reading, len(ids))
	poll.For(ctx, len(ids), func(i int) {
		id := ids[i]
		_, d, err := u.appNodes.Docker(ctx, id)
		if err != nil {
			u.deps.Log.Warn("read usage", "node", id, "err", err)
			return
		}
		cs, err := d.Usage.ReadContainers(ctx)
		if err != nil {
			u.deps.Log.Warn("read usage", "node", id, "err", err)
			return
		}
		reads[i] = reading{cs, d.Runtime}
	})
	var read []nodeContainer
	for _, r := range reads {
		for _, c := range r.containers {
			read = append(read, nodeContainer{c, r.rt})
		}
	}
	return read
}

// read is a point of the minute at for each App's and Database's
// running container, on the first Node or on one of nodes, that could
// be read.
func (u *UsageService) read(ctx context.Context, at time.Time, nodes []domain.Node) []UsagePoint {
	read := u.readContainers(ctx, nodes)
	live, err := u.deps.Deployments.LiveDeployments(ctx)
	if err != nil {
		u.deps.Log.Error("read usage: list live deployments", "err", err)
		return nil
	}
	liveOf := make(map[string]string, len(live))
	for _, d := range live {
		liveOf[d.AppID] = d.ID
	}
	dbs, err := u.deps.Databases.ListDatabases(ctx)
	if err != nil {
		u.deps.Log.Error("read usage: list databases", "err", err)
		return nil
	}
	before := u.before
	u.before = make(map[string]ContainerUsage, len(read))
	type query struct {
		point, db int
		rt        Runtime
	}
	var queries []query
	points := make([]UsagePoint, 0, len(read))
	for _, c := range read {
		subject := c.Database
		if c.App != "" {
			if liveOf[c.App] != c.Deployment {
				continue // a Deployment no longer live, on its way out
			}
			subject = c.App
		}
		if subject == "" {
			continue
		}
		u.before[c.ID] = c.ContainerUsage
		p := UsagePoint{Subject: subject, At: at, MemoryUsed: &c.MemoryUsed, MemoryLimit: &c.MemoryLimit}
		if b, ok := before[c.ID]; ok && c.SystemCPUTotal > b.SystemCPUTotal && c.CPUTotal >= b.CPUTotal {
			cpu := float64(c.CPUTotal-b.CPUTotal) / float64(c.SystemCPUTotal-b.SystemCPUTotal) * float64(max(c.CPUs, 1))
			p.CPU = &cpu
		}
		if i := slices.IndexFunc(dbs, func(db domain.Database) bool { return db.ID == c.Database }); i >= 0 {
			queries = append(queries, query{point: len(points), db: i, rt: c.rt})
		}
		points = append(points, p)
	}
	poll.For(ctx, len(queries), func(i int) {
		q := queries[i]
		p := &points[q.point]
		p.Connections, p.DataBytes = u.queryDatabase(ctx, q.rt, dbs[q.db])
	})
	return points
}

// queryDatabase runs db's usage query, answering its open connections and
// data size, or nil for both, logged, when it fails: a gap, not a
// Notification.
func (u *UsageService) queryDatabase(ctx context.Context, rt Runtime, db domain.Database) (connections, dataBytes *uint64) {
	ctx, cancel := context.WithTimeout(ctx, databaseQueryTimeout)
	defer cancel()
	code, out, err := rt.Exec(ctx, databaseContainerName(db.ID), DatabaseUsageCommand(db))
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(out))
	}
	var c, d uint64
	if err == nil {
		c, d, err = ParseDatabaseUsage(out)
	}
	if err != nil {
		u.deps.Log.Warn("read database usage", "database", db.ID, "err", err)
		return nil, nil
	}
	return &c, &d
}

// databaseQueryTimeout bounds one Database's usage query, so a stuck one
// can't hold up the minute's points.
const databaseQueryTimeout = 10 * time.Second

// UsageRange is a range the Usage is answered over, in groups of Step.
type UsageRange struct {
	Name       domain.UsageRangeName
	Span, Step time.Duration
}

// UsageRanges are the ranges, each at most a few hundred groups.
var UsageRanges = []UsageRange{
	{domain.UsageHour, time.Hour, time.Minute},
	{domain.UsageDay, 24 * time.Hour, 5 * time.Minute},
	{domain.UsageWeek, 7 * 24 * time.Hour, 30 * time.Minute},
}

// UsageBucket is one group of points. A measure is nil when the group
// has no point with it: a gap.
type UsageBucket struct {
	At time.Time // when the group starts
	// CPU and Load are averaged over the group's points; memory and
	// disks are the highest.
	CPU, Load               *float64
	MemoryUsed, MemoryLimit *uint64
	// Disks are the Node's, by path; none for a gap.
	Disks []UsageDisk
	// Requests and Errors are summed; P95 is the highest of the minutes
	// with a request.
	Requests, Errors *uint64
	P95              *time.Duration
	// Connections is the highest; DataBytes the last.
	Connections, DataBytes *uint64
}

// UsageDisk is a Node disk's used and total bytes.
type UsageDisk struct {
	Path        string
	Used, Total uint64
}

// Usage is a subject's Usage over a range: every group, oldest first,
// the last one holding now, and its Crashes in the range, oldest first.
type Usage struct {
	Range   UsageRange
	Buckets []UsageBucket
	Crashes []Crash
}

// AppUsage is an App's Usage, whether it has no memory Limit (its
// memory limit is then the Node's memory), and the Deployments that went
// live in the range, newest first.
type AppUsage struct {
	Usage
	NoLimit     bool
	Deployments []domain.Deployment
}

// App answers the Usage of the App with ID id over the range named
// rangeName. It is domain.ErrNotFound when there is no such App, and
// domain.ErrInvalid for an unknown range.
func (u *UsageService) App(ctx context.Context, id, rangeName string) (AppUsage, error) {
	app, err := u.deps.Apps.GetApp(ctx, id)
	if err != nil {
		return AppUsage{}, err
	}
	usage, err := u.usage(ctx, id, rangeName)
	if err != nil {
		return AppUsage{}, err
	}
	deps, err := u.deps.Deployments.ListDeployments(ctx, id)
	if err != nil {
		return AppUsage{}, err
	}
	out := AppUsage{Usage: usage, NoLimit: app.MemoryLimitMB == nil, Deployments: []domain.Deployment{}}
	from := usage.Buckets[0].At
	for _, d := range deps {
		// Superseded means it was live; it went live when it finished.
		wentLive := d.Status == domain.DeploymentLive || d.Status == domain.DeploymentSuperseded
		if wentLive && d.FinishedAt != nil && !d.FinishedAt.Before(from) {
			out.Deployments = append(out.Deployments, d)
		}
	}
	return out, nil
}

// DatabaseUsage is a Database's Usage and the most connections its Size
// accepts.
type DatabaseUsage struct {
	Usage
	MaxConnections int
}

// Database answers the Usage of the Database with ID id, as App does.
func (u *UsageService) Database(ctx context.Context, id, rangeName string) (DatabaseUsage, error) {
	db, err := u.deps.Databases.GetDatabase(ctx, id)
	if err != nil {
		return DatabaseUsage{}, err
	}
	usage, err := u.usage(ctx, id, rangeName)
	if err != nil {
		return DatabaseUsage{}, err
	}
	return DatabaseUsage{Usage: usage, MaxConnections: domain.DatabaseSizes[db.Size].Connections}, nil
}

// Node answers the Usage of the Node with ID id over the range named
// rangeName, its memory limit being its memory, as App does.
func (u *UsageService) Node(ctx context.Context, id, rangeName string) (Usage, error) {
	if _, err := u.deps.Nodes.Get(ctx, id); err != nil {
		return Usage{}, err
	}
	return u.usage(ctx, id, rangeName)
}

func (u *UsageService) usage(ctx context.Context, subject, rangeName string) (Usage, error) {
	var r UsageRange
	for _, known := range UsageRanges {
		if string(known.Name) == rangeName {
			r = known
		}
	}
	if r.Name == "" {
		return Usage{}, domain.InvalidField("range", fmt.Sprintf("range must be %s, %s or %s, not %q", domain.UsageHour, domain.UsageDay, domain.UsageWeek, rangeName))
	}
	n := int(r.Span / r.Step)
	from := u.deps.Now().Truncate(r.Step).Add(-time.Duration(n-1) * r.Step)
	points, err := u.deps.Points.ListUsagePoints(ctx, subject, from, from.Add(time.Duration(n)*r.Step))
	if err != nil {
		return Usage{}, err
	}
	buckets := make([]UsageBucket, n)
	cpu, load := make([]mean, n), make([]mean, n)
	for i := range buckets {
		buckets[i].At = from.Add(time.Duration(i) * r.Step)
	}
	for _, p := range points {
		i := int(p.At.Sub(from) / r.Step)
		b := &buckets[i]
		if p.Subject != subject { // a disk of the Node
			path := strings.TrimPrefix(p.Subject, subject+":")
			j := slices.IndexFunc(b.Disks, func(d UsageDisk) bool { return d.Path == path })
			if j < 0 {
				b.Disks, j = append(b.Disks, UsageDisk{Path: path}), len(b.Disks)
			}
			b.Disks[j].Used, b.Disks[j].Total = max(b.Disks[j].Used, *p.DiskUsed), max(b.Disks[j].Total, *p.DiskTotal)
			continue
		}
		cpu[i].add(p.CPU)
		load[i].add(p.Load)
		if p.MemoryUsed != nil {
			b.MemoryUsed = highest(b.MemoryUsed, *p.MemoryUsed)
			b.MemoryLimit = highest(b.MemoryLimit, *p.MemoryLimit)
		}
		if t := p.Traffic; t != nil {
			b.Requests, b.Errors = sum(b.Requests, t.Requests), sum(b.Errors, t.Errors)
			if t.Requests > 0 {
				b.P95 = highest(b.P95, t.P95)
			}
		}
		if p.Connections != nil {
			b.Connections, b.DataBytes = highest(b.Connections, *p.Connections), p.DataBytes // points come oldest first
		}
	}
	for i := range buckets {
		buckets[i].CPU, buckets[i].Load = cpu[i].value(), load[i].value()
	}
	crashes, err := u.deps.Points.ListCrashes(ctx, subject, from, from.Add(time.Duration(n)*r.Step))
	if err != nil {
		return Usage{}, err
	}
	return Usage{Range: r, Buckets: buckets, Crashes: crashes}, nil
}

// mean is an average of values, some of them missing.
type mean struct {
	sum float64
	n   int
}

func (m *mean) add(v *float64) {
	if v != nil {
		m.sum += *v
		m.n++
	}
}

// value is the average, nil with no value.
func (m mean) value() *float64 {
	if m.n == 0 {
		return nil
	}
	return new(m.sum / float64(m.n))
}

// highest is the higher of *cur and v, v when cur is nil.
func highest[T cmp.Ordered](cur *T, v T) *T {
	if cur != nil && *cur >= v {
		return cur
	}
	return &v
}

// sum is *cur plus v, v when cur is nil.
func sum(cur *uint64, v uint64) *uint64 {
	if cur != nil {
		v += *cur
	}
	return &v
}
