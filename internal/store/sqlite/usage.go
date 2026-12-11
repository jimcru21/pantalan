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
			if _, err := tx.ExecContext(ctx, `INSERT OR REPLACE INTO usage_points (subject, at, cpu, memory_used, memory_limit, requests, errors, p95_ms, connections, data_bytes) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				p.Subject, p.At.Unix(), p.CPU, nullable(p.MemoryUsed), nullable(p.MemoryLimit), requests, errors, p95, nullable(p.Connections), nullable(p.DataBytes)); err != nil {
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

// ListUsagePoints returns subject's points from from up to, not
// including, to, oldest first.
func (s *Store) ListUsagePoints(ctx context.Context, subject string, from, to time.Time) ([]service.UsagePoint, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, cpu, memory_used, memory_limit, requests, errors, p95_ms, connections, data_bytes FROM usage_points WHERE subject = ? AND at >= ? AND at < ? ORDER BY at`,
		subject, from.Unix(), to.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var points []service.UsagePoint
	for rows.Next() {
		var at int64
		var cpu sql.NullFloat64
		var used, limit, requests, errors, p95, connections, data sql.NullInt64
		if err := rows.Scan(&at, &cpu, &used, &limit, &requests, &errors, &p95, &connections, &data); err != nil {
			return nil, err
		}
		p := service.UsagePoint{Subject: subject, At: time.Unix(at, 0).UTC()}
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

// DeleteUsagePointsBefore deletes every point older than t.
func (s *Store) DeleteUsagePointsBefore(ctx context.Context, t time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM usage_points WHERE at < ?`, t.Unix())
	return err
}
