package sqlite

import (
	"context"
	"database/sql"
	"errors"
)

func (s *Store) DashboardDomain(ctx context.Context) (string, error) {
	var hostname string
	err := s.db.QueryRowContext(ctx, `SELECT hostname FROM dashboard_domain`).Scan(&hostname)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return hostname, err
}

func (s *Store) SetDashboardDomain(ctx context.Context, hostname string) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO former_dashboard_domains (hostname) SELECT hostname FROM dashboard_domain WHERE hostname != ?`, hostname); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM former_dashboard_domains WHERE hostname = ?`, hostname); err != nil {
			return err
		}
		if hostname == "" {
			_, err := tx.ExecContext(ctx, `DELETE FROM dashboard_domain`)
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO dashboard_domain (id, hostname) VALUES (1, ?) ON CONFLICT (id) DO UPDATE SET hostname = excluded.hostname`, hostname)
		return err
	})
	if isUniqueViolation(err) {
		return s.domainTaken(ctx, hostname)
	}
	return err
}

func (s *Store) FormerDashboardDomains(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT hostname FROM former_dashboard_domains`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var hostnames []string
	for rows.Next() {
		var h string
		if err := rows.Scan(&h); err != nil {
			return nil, err
		}
		hostnames = append(hostnames, h)
	}
	return hostnames, rows.Err()
}
