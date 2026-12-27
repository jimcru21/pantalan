package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const restoreUnconfirmed = "Restore completion on the App Node is unconfirmed. Keep the Database fenced until Pantalan verifies it. If it stays unconfirmed, manually restart the target Database container on its App Node."

var errRestoreUnconfirmed = fmt.Errorf("%w: %s", domain.ErrConflict, restoreUnconfirmed)

const (
	restoreMarkerPath = `p=/dev/shm/pantalan-restore-"$1"`
	restoreArm        = restoreMarkerPath + `
umask 077
mkdir "$p" && : >"$p/armed"`
	restoreRun = restoreMarkerPath + `
shift
mv "$p/armed" "$p/running" || exit 125
"$@"
code=$?
printf '%s\n' "$code" >"$p/running" && mv "$p/running" "$p/finished" || exit 125
exit "$code"`
	restoreProbe = restoreMarkerPath + `
if mv "$p/armed" "$p/cancelled" 2>/dev/null || [ -f "$p/cancelled" ]; then
    echo cancelled
elif [ -f "$p/finished" ]; then
    printf 'finished:'
    cat "$p/finished"
elif [ -f "$p/running" ]; then
    echo running
elif [ ! -d "$p" ]; then
    echo missing
else
    echo unknown
fi`
	restoreClean = restoreMarkerPath + `
rm -f "$p/finished" "$p/cancelled"
rmdir "$p"`
)

func restoreMarkerCommand(script, name, operation string) []string {
	return []string{"sh", "-c", script, "pantalan-restore-" + name, operation}
}

type restoreResult struct {
	reason      string
	fence       domain.DatabaseRestoreFence
	confirmed   bool
	beginFailed bool
}

func (s *DatabaseService) setRestorePending(id string, pending bool) {
	s.runs.actMu.Lock()
	defer s.runs.actMu.Unlock()
	if pending {
		s.runs.restorePending[id] = true
	} else {
		delete(s.runs.restorePending, id)
	}
}

func (s *DatabaseService) restorePending(id string) bool {
	s.runs.actMu.Lock()
	defer s.runs.actMu.Unlock()
	return s.runs.restorePending[id]
}

// RecoverRestoreFences installs durable busy guards before workers or API
// requests can start. Probing a disconnected App Node never delays startup.
func (s *DatabaseService) RecoverRestoreFences(ctx context.Context) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	if s.restoreRecovered {
		return nil
	}
	dbs, err := s.deps.Databases.ListDatabases(ctx)
	if err != nil {
		return err
	}
	s.restoreContext = ctx
	for _, db := range dbs {
		if db.RestoreFence.Operation == "" {
			continue
		}
		s.setRestorePending(db.ID, true)
		node, err := s.deps.Nodes.Get(ctx, db.NodeID)
		if err != nil {
			return err
		}
		release, err := s.deps.Turns.Restore(node)
		if err != nil {
			return err
		}
		go func() {
			defer release()
			s.reconcileRestore(ctx, db, restoreResult{fence: db.RestoreFence})
		}()
	}
	s.restoreRecovered = true
	return nil
}

// probeRestore resolves the App Node anew; a Docker client exit status is
// not proof that the server-side exec ended.
func (s *DatabaseService) probeRestore(ctx context.Context, db domain.Database, f domain.DatabaseRestoreFence) (string, Runtime) {
	rt, err := s.runtimeOf(ctx, db)
	if err != nil {
		return "", nil
	}
	id, generation, err := rt.ContainerGeneration(ctx, f.Container)
	if errors.Is(err, domain.ErrNotFound) {
		return "ended", nil
	}
	if err != nil || id != f.Container || generation == "" {
		return "", nil
	}
	code, out, err := rt.Exec(ctx, id, restoreMarkerCommand(restoreProbe, "probe", f.Operation))
	if err != nil || code != 0 || ctx.Err() != nil {
		return "", nil
	}
	status := strings.TrimSpace(out)
	if status == "missing" && generation != f.Generation {
		return "ended", nil
	}
	return status, rt
}

const restoreProbeTimeout = 5 * time.Second

func terminalRestoreCode(status string) (int, bool) {
	value, ok := strings.CutPrefix(status, "finished:")
	if !ok {
		return 0, false
	}
	code, err := strconv.Atoi(value)
	// A signalled client may have left children or engine work running.
	return code, err == nil && code >= 0 && code < 128
}

func recoveredRestoreResult(engine domain.Engine, status string) (string, bool) {
	code, finished := terminalRestoreCode(status)
	if !finished || engine != domain.EnginePostgreSQL {
		// MariaDB can exit zero after a disconnected stdin ends at a statement boundary.
		return "", false
	}
	switch code {
	case 0:
		return "", true
	case s3PostgresCleanupExitCode:
		return "The replacement succeeded, but PostgreSQL could not remove the previous Database. Check PostgreSQL before removing it manually.", true
	default:
		return "", false
	}
}

func (s *DatabaseService) finishRestore(ctx context.Context, id string, result restoreResult) error {
	err := s.deps.Databases.FinishDatabaseRestore(ctx, id, result.fence.Operation, result.reason)
	if errors.Is(err, domain.ErrConflict) {
		if result.beginFailed {
			// A failed write may not have committed; this update only touches an unfenced row.
			err = s.deps.Databases.SetDatabaseRestoreError(ctx, id, result.reason)
		} else if db, readErr := s.deps.Databases.GetDatabase(ctx, id); readErr == nil && db.RestoreFence.Operation == "" {
			// The prior finish may have committed even if its caller lost the response.
			err = nil
		}
	}
	if err == nil {
		s.setRestorePending(id, false)
	}
	return err
}

func cleanupRestoreMarker(ctx context.Context, rt Runtime, f domain.DatabaseRestoreFence) {
	_, _, _ = rt.Exec(ctx, f.Container, restoreMarkerCommand(restoreClean, "clean", f.Operation))
}

func (s *DatabaseService) reconcileRestore(ctx context.Context, db domain.Database, result restoreResult) {
	f := result.fence
	for ctx.Err() == nil {
		check, cancel := context.WithTimeout(ctx, restoreProbeTimeout)
		status, rt := s.probeRestore(check, db, f)
		reason, confirmed := result.reason, result.confirmed
		if !confirmed {
			backup := fmt.Sprintf(` Check the Database and use its "Before restore" Backup (%s) if needed.`, f.Before)
			switch {
			case status == "cancelled":
				reason, confirmed = "The restore was interrupted before the App Node began replacing data.", true
			case status == "ended":
				reason, confirmed = "The original Database container generation ended before Pantalan verified the restore."+backup, true
			default:
				reason, confirmed = recoveredRestoreResult(db.Engine, status)
			}
		}
		if confirmed {
			result.reason, result.confirmed = reason, true
			if err := s.finishRestore(ctx, db.ID, result); err == nil {
				if rt != nil && (status == "cancelled" || strings.HasPrefix(status, "finished:")) {
					cleanupRestoreMarker(check, rt, f)
				}
				cancel()
				return
			} else {
				s.deps.Log.Error("record fenced restore", "database", db.ID, "err", err)
			}
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}
