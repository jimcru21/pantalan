package sqlite

import (
	"context"
	"database/sql"
	"time"

	"github.com/pantalan/pantalan/internal/service"
)

// AddUsagePoints stores points, each replacing any of its subject and
// minute.
func (s *Store) AddUsagePoints(ctx context.Context, points []service.UsagePoint) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, p := range points {
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO usage_points (subject, at, cpu, memory_used, memory_limit) VALUES (?, ?, ?, ?, ?)`,
				p.Subject, p.At.Unix(), p.CPU, int64(p.MemoryUsed), int64(p.MemoryLimit)); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListUsagePoints returns subject's points from from up to, not
// including, to, oldest first.
func (s *Store) ListUsagePoints(ctx context.Context, subject string, from, to time.Time) ([]service.UsagePoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, cpu, memory_used, memory_limit FROM usage_points WHERE subject = ? AND at >= ? AND at < ? ORDER BY at`,
		subject, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []service.UsagePoint
	for rows.Next() {
		var at, used, limit int64
		var cpu sql.NullFloat64
		if err := rows.Scan(&at, &cpu, &used, &limit); err != nil {
			return nil, err
		}
		p := service.UsagePoint{Subject: subject, At: time.Unix(at, 0).UTC(), MemoryUsed: uint64(used), MemoryLimit: uint64(limit)}
		if cpu.Valid {
			p.CPU = &cpu.Float64
		}
		points = append(points, p)
	}
	return points, rows.Err()
}

// AddCrash stores c, replacing any of its subject and time.
func (s *Store) AddCrash(ctx context.Context, c service.Crash) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO crashes (subject, at, exit_code, out_of_memory) VALUES (?, ?, ?, ?)`,
		c.Subject, c.At.UnixNano(), c.ExitCode, c.OutOfMemory)
	return err
}

// ListCrashes returns subject's Crashes from from up to, not including,
// to, oldest first.
func (s *Store) ListCrashes(ctx context.Context, subject string, from, to time.Time) ([]service.Crash, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, exit_code, out_of_memory FROM crashes WHERE subject = ? AND at >= ? AND at < ? ORDER BY at`,
		subject, from.UnixNano(), to.UnixNano())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	crashes := []service.Crash{}
	for rows.Next() {
		var at int64
		var code sql.NullInt64
		c := service.Crash{Subject: subject}
		if err := rows.Scan(&at, &code, &c.OutOfMemory); err != nil {
			return nil, err
		}
		c.At = time.Unix(0, at).UTC()
		if code.Valid {
			n := int(code.Int64)
			c.ExitCode = &n
		}
		crashes = append(crashes, c)
	}
	return crashes, rows.Err()
}

// DeleteCrashesBefore deletes every Crash older than t.
func (s *Store) DeleteCrashesBefore(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM crashes WHERE at < ?`, t.UnixNano())
	return err
}

// DeleteUsagePointsBefore deletes every point older than t.
func (s *Store) DeleteUsagePointsBefore(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM usage_points WHERE at < ?`, t.Unix())
	return err
}
