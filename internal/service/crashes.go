package service

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Crashes (see GLOSSARY.md): an App's live container or a Database's
// container stopping when the Admin didn't stop, restart, deploy, restore
// or resize it, out of memory included, as Docker's event stream reports
// it. Kept for usageKept, as the Usage points are.

// Crash is one Crash of an App or a Database.
type Crash struct {
	Subject string    // the App's or the Database's ID
	At      time.Time // when Docker reported it
	// ExitCode is the container's, nil when Docker reported none (an
	// out-of-memory kill heard before its die).
	ExitCode    *int
	OutOfMemory bool
}

// ContainerEvent is one container event as Docker's event stream
// reports it.
type ContainerEvent struct {
	Action      string // "die", "oom", ...
	ContainerID string
	// Attributes are its name ("name"), its labels and, for a die, its
	// exit code ("exitCode").
	Attributes map[string]string
	At         time.Time
}

// crashMerge is how far apart an oom and the die it causes, either way
// round, may be reported and still be one Crash.
const crashMerge = 10 * time.Second

// ObserveContainer records a Crash for a die or an oom of an App's live
// container or a Database's container, unless the die is a stop
// Pantalan made (ExpectingStops). It is handed each event Docker's
// stream reports, one at a time.
func (u *UsageService) ObserveContainer(ctx context.Context, ev ContainerEvent) {
	if ev.Action != "die" && ev.Action != "oom" {
		return
	}
	subject := u.crashSubject(ctx, ev)
	if subject == "" || ev.Action == "die" && u.stops.expected(ev) {
		return
	}
	u.crashMu.Lock()
	defer u.crashMu.Unlock()
	c := Crash{Subject: subject, At: ev.At}
	// The other half of a Crash heard already: the oom of a die, or the
	// die of an oom.
	if prev, ok := u.crashed[ev.ContainerID]; ok && ev.At.Sub(prev.At).Abs() <= crashMerge &&
		(ev.Action == "oom" && !prev.OutOfMemory || ev.Action == "die" && prev.ExitCode == nil) {
		c = prev
	}
	if ev.Action == "oom" {
		c.OutOfMemory = true
	} else if code, err := strconv.Atoi(ev.Attributes["exitCode"]); err == nil {
		c.ExitCode = &code
	}
	for id, prev := range u.crashed {
		if ev.At.Sub(prev.At) > crashMerge {
			delete(u.crashed, id)
		}
	}
	u.crashed[ev.ContainerID] = c
	if err := u.deps.Points.AddCrash(ctx, c); err != nil {
		u.deps.Log.Error("record a crash", "subject", subject, "err", err)
	}
	// An out-of-memory kill has its own Notification (WatchOutOfMemory).
	if ev.Action == "die" && !c.OutOfMemory {
		u.notifyCrash(ctx, ev, c)
	}
}

// notifyCrash records the Notification of c, a Crash of the App or the
// Database whose container ev is of; an App's sets AppID, so it links
// to the App.
func (u *UsageService) notifyCrash(ctx context.Context, ev ContainerEvent, c Crash) {
	if u.deps.Notifications == nil {
		return
	}
	subject := domain.NotificationSubject{ID: c.Subject}
	if ev.Attributes[domain.AppLabel] != "" {
		app, err := u.deps.Apps.GetApp(ctx, c.Subject)
		if err != nil {
			return
		}
		subject.Name, subject.ProjectID, subject.AppID = app.Name, app.ProjectID, app.ID
	} else {
		db, err := u.deps.Databases.GetDatabase(ctx, c.Subject)
		if err != nil {
			return
		}
		subject.Name, subject.ProjectID = db.Name, db.ProjectID
	}
	subject.ProjectName = projectName(ctx, u.deps.Projects, subject.ProjectID)
	message := subject.Name + " in " + subject.ProjectName + " crashed"
	if c.ExitCode != nil {
		message += " with exit code " + strconv.Itoa(*c.ExitCode)
	}
	if err := u.deps.Notifications.Notify(ctx, domain.NotificationCrashed, subject, message); err != nil {
		u.deps.Log.Error("notify of a crash", "subject", c.Subject, "err", err)
	}
}

// crashSubject is the App whose live container, or the Database whose
// container, ev is of; "" for any other.
func (u *UsageService) crashSubject(ctx context.Context, ev ContainerEvent) string {
	if app := ev.Attributes[domain.AppLabel]; app != "" {
		live, err := u.deps.Deployments.LiveDeployment(ctx, app)
		if err != nil || live.ID != ev.Attributes[domain.DeploymentLabel] {
			return "" // gone, not live yet, or no longer live
		}
		return app
	}
	if db := ev.Attributes[domain.DatabaseLabel]; db != "" {
		if _, err := u.deps.Databases.GetDatabase(ctx, db); err == nil {
			return db
		}
	}
	return ""
}

// stopGrace is how far outside a stop Pantalan made a die may be
// reported and still be that stop's.
const stopGrace = 5 * time.Second

// expectedStops are the stops Pantalan made, while and just after it
// made them.
type expectedStops struct {
	now   func() time.Time
	mu    sync.Mutex
	stops []*expectedStop
}

// expectedStop is a stop of the container with ID or name container, or
// of every container labelled key=value, from from until to (zero while
// it runs).
type expectedStop struct {
	container, key, value string
	from, to              time.Time
}

// expect records stop as starting now, and returns what records it
// ended.
func (e *expectedStops) expect(stop expectedStop) (ended func()) {
	e.mu.Lock()
	defer e.mu.Unlock()
	now := e.now()
	kept := e.stops[:0]
	for _, s := range e.stops {
		if s.to.IsZero() || now.Sub(s.to) <= time.Minute {
			kept = append(kept, s)
		}
	}
	stop.from = now
	e.stops = append(kept, &stop)
	return func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		stop.to = e.now()
	}
}

// expected reports whether ev happened during a stop Pantalan made of
// its container.
func (e *expectedStops) expected(ev ContainerEvent) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, s := range e.stops {
		ours := s.container != "" && (s.container == ev.ContainerID || s.container == ev.Attributes["name"]) ||
			s.key != "" && ev.Attributes[s.key] == s.value
		if ours && !ev.At.Before(s.from.Add(-stopGrace)) && (s.to.IsZero() || !ev.At.After(s.to.Add(stopGrace))) {
			return true
		}
	}
	return false
}

// ExpectVolumeCaptureStop accounts for a stop made by an App Node's capture.
func (u *UsageService) ExpectVolumeCaptureStop(container string) func() {
	return u.stops.expect(expectedStop{container: container})
}

// ExpectingStops is rt, recording each stop or removal of a container it
// makes as expected, so the die it causes is no Crash.
func (u *UsageService) ExpectingStops(rt Runtime) Runtime {
	return expectingRuntime{Runtime: rt, stops: u.stops}
}

type expectingRuntime struct {
	Runtime
	stops *expectedStops
}

func (r expectingRuntime) Stop(ctx context.Context, containerID string) error {
	defer r.stops.expect(expectedStop{container: containerID})()
	return r.Runtime.Stop(ctx, containerID)
}

func (r expectingRuntime) Remove(ctx context.Context, containerID string) error {
	defer r.stops.expect(expectedStop{container: containerID})()
	return r.Runtime.Remove(ctx, containerID)
}

func (r expectingRuntime) RemoveLabelled(ctx context.Context, key, value string) error {
	defer r.stops.expect(expectedStop{key: key, value: value})()
	return r.Runtime.RemoveLabelled(ctx, key, value)
}
