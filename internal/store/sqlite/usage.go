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
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO usage_points (subject, at, cpu, memory_used, memory_limit, requests, errors, p95_ms, load1, disk_used, disk_total) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.Subject, p.At.Unix(), p.CPU, nullable(p.MemoryUsed), nullable(p.MemoryLimit), requests, errors, p95, p.Load, nullable(p.DiskUsed), nullable(p.DiskTotal)); err != nil {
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
	rows, err := s.db.QueryContext(ctx, `SELECT subject, at, cpu, memory_used, memory_limit, requests, errors, p95_ms, load1, disk_used, disk_total FROM usage_points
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
		var used, limit, requests, errors, p95, diskUsed, diskTotal sql.NullInt64
		if err := rows.Scan(&p.Subject, &at, &cpu, &used, &limit, &requests, &errors, &p95, &load, &diskUsed, &diskTotal); err != nil {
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
		points = append(points, p)
	}
	return points, rows.Err()
}

// DeleteUsagePointsBefore deletes every point older than t.
func (s *Store) DeleteUsagePointsBefore(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM usage_points WHERE at < ?`, t.Unix())
	return err
}
