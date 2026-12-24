package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const templateHostnameAvailable = `NOT EXISTS (SELECT 1 FROM domains WHERE hostname = ?1)
	AND NOT EXISTS (SELECT 1 FROM dashboard_domain WHERE hostname = ?1)
	AND NOT EXISTS (SELECT 1 FROM template_domain_reservations WHERE hostname = ?1)`

func (s *Store) CheckTemplateHostname(ctx context.Context, hostname string) error {
	var available bool
	if err := s.db.QueryRowContext(ctx, `SELECT `+templateHostnameAvailable, hostname).Scan(&available); err != nil {
		return err
	}
	if !available {
		return s.domainTaken(ctx, hostname)
	}
	return nil
}

func (s *Store) CreateTemplateDomain(ctx context.Context, project, setup, app string, d domain.Domain) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		// The trigger only admits the reserved App during this transaction.
		res, err := tx.ExecContext(ctx, `UPDATE template_domain_reservations SET installing = 1
			WHERE hostname = ? AND project_id = ? AND setup_id = ? AND app_id = ?`, d.Hostname, project, setup, app)
		if err != nil {
			return err
		}
		if err := touchedRow(res, domain.ConflictingField("hostname", fmt.Sprintf("%s is no longer reserved by this Setup.", d.Hostname))); err != nil {
			return err
		}
		if err := insertDomain(ctx, tx, app, d); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE template_domain_reservations SET installing = 0 WHERE hostname = ?`, d.Hostname)
		return err
	})
}

func reserveTemplateDomains(ctx context.Context, tx *sql.Tx, setup service.TemplateSetupRecord) error {
	for _, app := range setup.Plan.Apps {
		for _, d := range app.Domains {
			res, err := tx.ExecContext(ctx, `INSERT INTO template_domain_reservations (hostname, app_id, project_id, setup_id, resource_step)
				SELECT ?1, ?, ?, ?, ? WHERE `+templateHostnameAvailable, d.Hostname, app.App.ID, setup.ProjectID, setup.ID, d.Step)
			if err != nil {
				return err
			}
			if err := touchedRow(res, domain.ErrConflict); errors.Is(err, domain.ErrConflict) {
				return domain.ConflictingField("inputs."+d.Input, fmt.Sprintf("%s is already in use.", d.Hostname))
			} else if err != nil {
				return err
			}
		}
	}
	return nil
}
