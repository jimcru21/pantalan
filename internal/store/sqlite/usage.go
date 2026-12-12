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
			var requests, errors, p95 any
			if t := p.Traffic; t != nil {
				requests, errors = int64(t.Requests), int64(t.Errors)
				if t.Requests > 0 {
					p95 = t.P95.Milliseconds()
				}
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO usage_points (subject, at, cpu, memory_used, memory_limit, requests, errors, p95_ms, load1, disk_used, disk_total, connections, data_bytes) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.Subject, p.At.Unix(), p.CPU, nullable(p.MemoryUsed), nullable(p.MemoryLimit), requests, errors, p95, p.Load, nullable(p.DiskUsed), nullable(p.DiskTotal), nullable(p.Connections), nullable(p.DataBytes)); err != nil {
				return err
			}
		}
		return nil
	})
}

// nullable is *v, or NULL when v is nil.
func nullable(v *uint64) any {
	if v == nil {
		return nil
	}
	return int64(*v)
}

// ListUsagePoints returns the points of subject and of its parts
// (subject:part) from from up to, not including, to, oldest first.
func (s *Store) ListUsagePoints(ctx context.Context, subject string, from, to time.Time) ([]service.UsagePoint, error) {
	// subject:… sorts between subject: and subject; (';' is ':' + 1).
	rows, err := s.db.QueryContext(ctx, `SELECT subject, at, cpu, memory_used, memory_limit, requests, errors, p95_ms, load1, disk_used, disk_total, connections, data_bytes FROM usage_points
		WHERE (subject = ? OR subject > ? AND subject < ?) AND at >= ? AND at < ? ORDER BY at, subject`,
		subject, subject+":", subject+";", from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []service.UsagePoint
	for rows.Next() {
		var p service.UsagePoint
		var at int64
		var cpu, load sql.NullFloat64
		var used, limit, requests, errors, p95, diskUsed, diskTotal, connections, data sql.NullInt64
		if err := rows.Scan(&p.Subject, &at, &cpu, &used, &limit, &requests, &errors, &p95, &load, &diskUsed, &diskTotal, &connections, &data); err != nil {
			return nil, err
		}
		p.At = time.Unix(at, 0).UTC()
		if load.Valid {
			p.Load = &load.Float64
		}
		if diskUsed.Valid {
			p.DiskUsed, p.DiskTotal = new(uint64(diskUsed.Int64)), new(uint64(diskTotal.Int64))
		}
		if cpu.Valid {
			p.CPU = &cpu.Float64
		}
		if used.Valid {
			u, l := uint64(used.Int64), uint64(limit.Int64)
			p.MemoryUsed, p.MemoryLimit = &u, &l
		}
		if requests.Valid {
			p.Traffic = &service.Traffic{Requests: uint64(requests.Int64), Errors: uint64(errors.Int64), P95: time.Duration(p95.Int64) * time.Millisecond}
		}
		if connections.Valid {
			c, d := uint64(connections.Int64), uint64(data.Int64)
			p.Connections, p.DataBytes = &c, &d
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

// deleteUsage deletes, in tx, the Usage points and Crashes of the App or
// Database with ID id, as it is deleted.
func deleteUsage(ctx context.Context, tx *sql.Tx, id string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_points WHERE subject = ?`, id); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `DELETE FROM crashes WHERE subject = ?`, id)
	return err
}
