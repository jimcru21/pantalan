//go:build installtest

package installtest

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/httpapi"
)

const lossSampleCadence = 500 * time.Millisecond

type lossHTTPSStats struct {
	good, failures            int
	first, last               time.Time
	firstFailure, lastFailure time.Time
	resumed                   time.Time
	longestGap                time.Duration
	firstError                error
}

type lossHTTPSMonitor struct {
	cancel context.CancelFunc
	done   chan struct{}
	start  time.Time
	mu     sync.Mutex
	stats  lossHTTPSStats
}

func watchLossHTTPS(t *testing.T, route lossRoute) *lossHTTPSMonitor {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	m := &lossHTTPSMonitor{cancel: cancel, done: make(chan struct{}), start: time.Now()}
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(lossSampleCadence)
		defer ticker.Stop()
		for {
			err := route.check(ctx, volumeRevision)
			if ctx.Err() != nil {
				return
			}
			now := time.Now()
			m.mu.Lock()
			s := &m.stats
			if s.first.IsZero() {
				s.first = now
				s.longestGap = now.Sub(m.start)
			} else {
				s.longestGap = max(s.longestGap, now.Sub(s.last))
			}
			s.last = now
			if err == nil {
				s.good++
				if !s.firstFailure.IsZero() && s.resumed.IsZero() {
					s.resumed = now
				}
			} else {
				s.failures++
				if s.firstError == nil {
					s.firstError, s.firstFailure = err, now
				}
				s.lastFailure, s.resumed = now, time.Time{}
			}
			m.mu.Unlock()
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	t.Cleanup(m.stop)
	return m
}

func (m *lossHTTPSMonitor) snapshot() lossHTTPSStats {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.stats
}

func (m *lossHTTPSMonitor) stop() {
	m.cancel()
	<-m.done
}

func (m *lossHTTPSMonitor) awaitSamples(t *testing.T, phase string, before int) {
	t.Helper()
	awaitRecovery(t, "three HTTPS samples in "+phase, func() bool {
		s := m.snapshot()
		if s.failures != 0 {
			t.Fatalf("%s: public HTTPS failed: %v", phase, s.firstError)
		}
		return s.good >= before+3
	})
}

func (m *lossHTTPSMonitor) assertContinuous(t *testing.T, phase string) {
	t.Helper()
	end := time.Now()
	m.stop()
	s := m.snapshot()
	gap := max(s.longestGap, end.Sub(s.last))
	t.Logf("%s HTTPS: first=%s last=%s duration=%s good=%d failed=%d max gap=%s",
		phase, lossStamp(s.first), lossStamp(s.last), end.Sub(m.start).Round(time.Millisecond), s.good, s.failures, gap.Round(time.Millisecond))
	if s.good < 3 || s.failures != 0 || gap > 3*time.Second {
		t.Fatalf("%s: HTTPS did not stay continuously verified (first error: %v)", phase, s.firstError)
	}
}

func lossStamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

const lossSQLDir = "/tmp/pantalan-loss-probes"

// The writer feeds one pipe until asked to stop. A noninteractive psql exits
// rather than replacing a lost session. No URI or stderr goes into the logs.
const lossHeldSQL = `
cd /tmp/pantalan-loss-probes || exit 1
{
  while [ ! -e stop ]; do
    printf 'SELECT pg_backend_pid(),v FROM kept;\n' || break
    sleep 1
  done
} | {
  PGCONNECT_TIMEOUT=2 /busybox timeout -k 1 240 psql -XAtq -w -v ON_ERROR_STOP=1 "$DATABASE_URL" 2>/dev/null
  rc=$?
  printf '%s %s\n' "$(date +%s)" "$rc" >"$1.exit"
} | while IFS= read -r row; do
  printf '%s %s\n' "$(date +%s)" "$row" >>"$1.rows" || exit 1
done`

const lossFreshSQL = `
cd /tmp/pantalan-loss-probes || exit 1
while [ ! -e stop ]; do
  row=$(PGCONNECT_TIMEOUT=2 /busybox timeout -k 1 4 psql -XAtq -w -v ON_ERROR_STOP=1 "$DATABASE_URL" -c 'SELECT v FROM kept;' 2>/dev/null)
  case "$?" in
    0) state=wrong; [ "$row" != before-loss ] || state=ok ;;
    2) state=failed ;;
    *) state=helper-error ;;
  esac
  printf '%s %s\n' "$(date +%s)" "$state" >>fresh.rows || exit 1
  sleep 1
done
: >fresh.exit`

func (p lossProbe) startSQL(t *testing.T) func() {
	t.Helper()
	sh(t, p.node, "docker exec "+shellQuote(p.ctr)+" mkdir -m 700 "+lossSQLDir)
	p.detach(t, lossHeldSQL, "held")
	p.detach(t, lossFreshSQL, "fresh")
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		sh(t, p.node, "docker exec "+shellQuote(p.ctr)+" touch "+lossSQLDir+"/stop")
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			r := p.node.Run(t, Cmd{Timeout: 5 * time.Second, Script: "docker exec " + shellQuote(p.ctr) + ` sh -ec 'cd ` + lossSQLDir + `; test -s held.exit && test -e fresh.exit && { test ! -e again.rows || test -s again.exit; }'`})
			if r.Code == 0 {
				return
			}
			time.Sleep(250 * time.Millisecond)
		}
		t.Errorf("%s: SQL probes did not stop in time", p.name)
	}
	t.Cleanup(stop)
	return stop
}

func (p lossProbe) detach(t *testing.T, script, name string) {
	t.Helper()
	sh(t, p.node, "docker exec -d "+shellQuote(p.ctr)+" sh -c "+shellQuote(script)+" sh "+shellQuote(name))
}

type lossSQLSample struct {
	at    int64
	value string
}

type lossSQLStats struct {
	held, fresh, again  []lossSQLSample
	heldExit, againExit lossSQLSample
}

func (p lossProbe) samples(t *testing.T) lossSQLStats {
	t.Helper()
	out := sh(t, p.node, "docker exec "+shellQuote(p.ctr)+` sh -ec 'cd `+lossSQLDir+`; for f in held.rows fresh.rows again.rows held.exit again.exit; do
		if [ -e "$f" ]; then sed "s/^/$f /" "$f"; fi
	done'`)
	var s lossSQLStats
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			t.Fatalf("%s: malformed SQL probe record", p.name)
		}
		at, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil {
			t.Fatalf("%s: missing SQL probe timestamp", p.name)
		}
		sample := lossSQLSample{at, fields[2]}
		switch fields[0] {
		case "held.rows":
			s.held = append(s.held, sample)
		case "again.rows":
			s.again = append(s.again, sample)
		case "held.exit":
			s.heldExit = sample
		case "again.exit":
			s.againExit = sample
		case "fresh.rows":
			if sample.value != "ok" && sample.value != "failed" {
				t.Fatalf("%s: fresh SQL probe got wrong data or its helper failed", p.name)
			}
			if i := len(s.fresh); i > 0 && (sample.at < s.fresh[i-1].at || sample.at-s.fresh[i-1].at > 6) {
				t.Fatalf("%s: fresh SQL probe stopped advancing", p.name)
			}
			s.fresh = append(s.fresh, sample)
		default:
			t.Fatalf("%s: unknown SQL probe record", p.name)
		}
	}
	return s
}

func assertLossHeld(t *testing.T, name string, rows []lossSQLSample) string {
	t.Helper()
	if len(rows) < 3 {
		t.Fatalf("%s: fewer than three held SQL samples", name)
	}
	pid, _, _ := strings.Cut(rows[0].value, "|")
	n, err := strconv.Atoi(pid)
	if err != nil || n <= 0 {
		t.Fatalf("%s: invalid PostgreSQL backend PID", name)
	}
	for i, row := range rows {
		if row.value != pid+"|before-loss" || i > 0 && (row.at < rows[i-1].at || row.at-rows[i-1].at > 3) {
			t.Fatalf("%s: held SQL data, backend PID or sampling continuity changed", name)
		}
	}
	return pid
}

func countLossSQL(rows []lossSQLSample, value string) int {
	count := 0
	for _, row := range rows {
		if row.value == value {
			count++
		}
	}
	return count
}

func (d nodeLossDrill) nodeStatus(t *testing.T, id string) httpapi.NodeListItem {
	t.Helper()
	var n httpapi.NodeListItem
	lossDecode(t, d.api.request(t, "GET", "/api/v1/nodes/"+id, nil, nil, 200), &n)
	return n
}

func lossIdentity(t *testing.T, n Node, ctrs ...string) string {
	t.Helper()
	const format = `{{.Id}} {{.State.Running}} {{.State.StartedAt}}`
	got := sh(t, n, "docker inspect -f "+shellQuote(format)+quoteAll(ctrs))
	lines := strings.Split(got, "\n")
	if len(lines) != len(ctrs) {
		t.Fatal("could not read all live workload identities")
	}
	for _, line := range lines {
		if !strings.Contains(line, " true ") {
			t.Fatal("a continuity workload stopped running")
		}
	}
	return got
}

func (d nodeLossDrill) managementOutage(t *testing.T, source lossNode, files volumeDrillApp, db httpapi.Database, near, far lossProbe) {
	t.Helper()
	identity := func() string {
		return lossIdentity(t, source, files.container(t), near.ctr, domain.DatabaseContainerPrefix+db.ID) + "\n" + lossIdentity(t, d.control, far.ctr)
	}
	beforeContainers := identity()
	monitor := watchLossHTTPS(t, d.cert.route(source))
	stopNear, stopFar := near.startSQL(t), far.startSQL(t)
	var n0, f0 lossSQLStats
	awaitRecovery(t, "both PostgreSQL probes working before the cut", func() bool {
		n0, f0 = near.samples(t), far.samples(t)
		if n0.heldExit.at != 0 || f0.heldExit.at != 0 || countLossSQL(n0.fresh, "failed")+countLossSQL(f0.fresh, "failed") != 0 {
			t.Fatal("SQL probe failed before the management cut")
		}
		return len(n0.held) >= 3 && len(f0.held) >= 3 && len(n0.fresh) >= 3 && len(f0.fresh) >= 3
	})
	nearPID, farPID := assertLossHeld(t, near.name, n0.held), assertLossHeld(t, far.name, f0.held)
	monitor.awaitSamples(t, "pre-cut baseline", 0)

	filter := " OUTPUT -p tcp -d " + d.control.Addr() + " --dport 8443 -j REJECT --reject-with tcp-reset"
	cut := time.Now()
	sh(t, source, "iptables -I"+filter)
	blocked := true
	defer func() {
		if blocked {
			r, err := source.run(Cmd{Script: "iptables -D" + filter}, 10*time.Second)
			if err != nil || r.Code != 0 {
				t.Error("could not remove the injected management rule")
			}
		}
	}()
	awaitRecovery(t, "source App Node reports unreachable", func() bool {
		return d.nodeStatus(t, source.id).Status.Level == httpapi.StatusUnreachable
	})
	unreachable := time.Now()
	outageGood := monitor.snapshot().good
	var n1, f1 lossSQLStats
	awaitRecovery(t, "ten confirmed seconds without management and with the expected SQL behavior", func() bool {
		n1, f1 = near.samples(t), far.samples(t)
		if n1.heldExit.at != 0 || countLossSQL(n1.fresh, "failed") != 0 || f1.heldExit.at != 0 && f1.heldExit.value != "2" {
			t.Fatal("unexpected held or fresh SQL result during the outage")
		}
		return time.Since(unreachable) >= 10*time.Second && len(n1.held)-len(n0.held) >= 3 && len(n1.fresh)-len(n0.fresh) >= 3 &&
			f1.heldExit.at != 0 && len(f1.fresh) >= 3 && countLossSQL(f1.fresh[len(f1.fresh)-3:], "failed") == 3
	})
	if assertLossHeld(t, near.name, n1.held) != nearPID || assertLossHeld(t, far.name, f1.held) != farPID {
		t.Fatal("a held session unexpectedly changed backends")
	}
	monitor.awaitSamples(t, "confirmed management outage", outageGood)
	if d.nodeStatus(t, source.id).Status.Level != httpapi.StatusUnreachable || identity() != beforeContainers {
		t.Fatal("management isolation did not persist or a workload restarted")
	}

	unblock := time.Now()
	sh(t, source, "iptables -D"+filter)
	blocked = false
	awaitRecovery(t, "source App Node reconnects", func() bool {
		level := d.nodeStatus(t, source.id).Status.Level
		return level == httpapi.StatusOK || level == httpapi.StatusWarn
	})
	reachable := time.Now()
	reconnectedGood := monitor.snapshot().good
	var freshRecovered int64
	awaitRecovery(t, "a fresh cross-Node query after reconnect", func() bool {
		f := far.samples(t)
		for _, row := range f.fresh[len(f1.fresh):] {
			if row.value == "ok" {
				freshRecovered = row.at
				return true
			}
		}
		return false
	})
	far.detach(t, lossHeldSQL, "again")
	f2 := far.samples(t)
	var n3, f3 lossSQLStats
	awaitRecovery(t, "SQL and relay stable after reconnect", func() bool {
		n3, f3 = near.samples(t), far.samples(t)
		if n3.heldExit.at != 0 || f3.againExit.at != 0 || countLossSQL(n3.fresh, "failed") != 0 ||
			countLossSQL(f3.fresh[len(f2.fresh):], "failed") != 0 {
			t.Fatal("SQL failed during the stable reconnect phase")
		}
		return len(n3.held)-len(n1.held) >= 3 && len(n3.fresh)-len(n1.fresh) >= 3 && len(f3.again) >= 3 && len(f3.fresh)-len(f2.fresh) >= 3
	})
	if assertLossHeld(t, near.name, n3.held) != nearPID || len(f3.held) != len(f1.held) || assertLossHeld(t, far.name, f3.again) == farPID {
		t.Fatal("local session did not persist or cross-Node session was not replaced")
	}
	far.awaitHTTP(t, "files:8080/cgi-bin/data", volumeRevision)
	near.awaitHTTP(t, "files:8080/cgi-bin/data", volumeRevision)
	if identity() != beforeContainers {
		t.Fatal("a workload's container identity or start time changed across the management outage")
	}
	monitor.awaitSamples(t, "stable reconnect", reconnectedGood)
	stopFar()
	stopNear()
	n3, f3 = near.samples(t), far.samples(t)
	if n3.heldExit.value != "0" || f3.againExit.value != "0" ||
		countLossSQL(n3.fresh, "failed")+countLossSQL(f3.fresh[len(f2.fresh):], "failed") != 0 {
		t.Fatal("SQL probes failed instead of stopping cleanly after reconnect")
	}
	assertLossHeld(t, near.name, n3.held)
	assertLossHeld(t, far.name, f3.again)
	monitor.assertContinuous(t, "management-only outage and reconnect")
	firstFailed := int64(0)
	for _, row := range f3.fresh {
		if row.value == "failed" {
			firstFailed = row.at
			break
		}
	}
	t.Logf("management cut=%s unreachable=%s (+%s), rule removed=%s (confirmed outage %s), reachable=%s (+%s)",
		lossStamp(cut), lossStamp(unreachable), unreachable.Sub(cut).Round(time.Millisecond), lossStamp(unblock),
		unblock.Sub(unreachable).Round(time.Millisecond), lossStamp(reachable), reachable.Sub(unblock).Round(time.Millisecond))
	t.Logf("SQL: near held rows=%d/%d/%d (one backend), fresh success=%d/%d/%d and zero failures; far held ended=%s (~%ds from cut), first fresh failure=%s (~%ds from cut), failures=%d, first resumed=%s (~%ds from rule removal), new held rows=%d",
		len(n0.held), len(n1.held), len(n3.held), len(n0.fresh), len(n1.fresh), len(n3.fresh), lossStamp(time.Unix(f3.heldExit.at, 0)), f3.heldExit.at-cut.Unix(),
		lossStamp(time.Unix(firstFailed, 0)), firstFailed-cut.Unix(), countLossSQL(f3.fresh, "failed"),
		lossStamp(time.Unix(freshRecovered, 0)), freshRecovered-unblock.Unix(), len(f3.again))
}
