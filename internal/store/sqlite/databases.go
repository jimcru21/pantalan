package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const databaseColumns = `id, project_id, name, engine, version, size, username, database_name, password, root_password, state, error, created_at, ran, restore_error, daily_backups, keep_backups, persistence, node_id, first_start_pending`

// selectDatabases reads databaseColumns, out_of_memory_at and whether the last scheduled
// Backup that ended failed.
const selectDatabases = `SELECT ` + databaseColumns + `, restore_operation, restore_container, restore_generation, restore_before, out_of_memory_at, COALESCE((SELECT b.state = 'failed' FROM backups b
	WHERE b.database_id = databases.id AND b.kind = 'scheduled' AND b.state != 'running'
	ORDER BY b.created_at DESC, b.rowid DESC LIMIT 1), 0) FROM databases`

func (s *Store) CreateDatabase(ctx context.Context, db domain.Database) error {
	return s.databaseCreateError(ctx, db, insertDatabase(ctx, s.db, db))
}

func (s *Store) databaseCreateError(ctx context.Context, db domain.Database, err error) error {
	if isUniqueViolation(err) {
		return s.internalNameTaken(ctx, db.ProjectID, domain.InternalName(db.Name))
	}
	if isForeignKeyViolation(err) {
		return noSuchProject(db.ProjectID)
	}
	return err
}

func insertDatabase(ctx context.Context, tx interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, db domain.Database) error {
	// A Node may have been removed while creation was checking its capacity.
	res, err := tx.ExecContext(ctx, `INSERT INTO databases (`+databaseColumns+`, internal_name)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?19, ?, ?
		WHERE EXISTS (SELECT 1 FROM nodes WHERE id = ?19 AND role = 'app')`,
		db.ID, db.ProjectID, db.Name, string(db.Engine), db.Version, string(db.Size), db.Username, db.DatabaseName, db.Password, db.RootPassword,
		string(db.State), db.Error, formatTime(db.CreatedAt), db.Ran, db.RestoreError, db.DailyBackups, db.KeepBackups, db.Persistence, db.NodeID, db.FirstStartPending, domain.InternalName(db.Name))
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return domain.InvalidField("node_id", fmt.Sprintf("no Node has ID %s", db.NodeID))
	}
	return nil
}

func (s *Store) SetDatabaseState(ctx context.Context, id string, state domain.DatabaseState, reason string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE databases SET state = ?1, error = ?2, ran = ran OR ?1 = 'running', first_start_pending = 0 WHERE id = ?3`, string(state), reason, id)
	if err != nil {
		return err
	}
	return touchedRow(res, databaseNotFound(id))
}

func (s *Store) SetDatabaseSize(ctx context.Context, id string, size domain.Size) error {
	res, err := s.db.ExecContext(ctx, `UPDATE databases SET size = ? WHERE id = ?`, size, id)
	if err != nil {
		return err
	}
	return touchedRow(res, databaseNotFound(id))
}

func (s *Store) SetDatabasePassword(ctx context.Context, id, password string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE databases SET password = ? WHERE id = ?`, password, id)
	if err != nil {
		return err
	}
	return touchedRow(res, databaseNotFound(id))
}

func (s *Store) SetDatabaseRestoreError(ctx context.Context, id, reason string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE databases SET restore_error = ? WHERE id = ? AND restore_operation = ''`, reason, id)
	if err != nil {
		return err
	}
	return touchedRow(res, databaseNotFound(id))
}

func (s *Store) BeginDatabaseRestore(ctx context.Context, id string, f domain.DatabaseRestoreFence, reason string) error {
	res, err := s.execDurableBackup(ctx, `UPDATE databases SET restore_operation = ?, restore_container = ?, restore_generation = ?, restore_before = ?, restore_error = ? WHERE id = ? AND restore_operation = ''`,
		f.Operation, f.Container, f.Generation, f.Before, reason, id)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("database %s: %w", id, domain.ErrConflict))
}

func (s *Store) FinishDatabaseRestore(ctx context.Context, id, operation, reason string) error {
	res, err := s.execDurableBackup(ctx, `UPDATE databases SET restore_operation = '', restore_container = '', restore_generation = '', restore_before = '', restore_error = ? WHERE id = ? AND restore_operation = ?`,
		reason, id, operation)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("database %s: %w", id, domain.ErrConflict))
}

func (s *Store) SetDatabaseOutOfMemory(ctx context.Context, id string, at *time.Time) error {
	value := ""
	if at != nil {
		value = formatTime(*at)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE databases SET out_of_memory_at = ? WHERE id = ?`, value, id)
	if err != nil {
		return err
	}
	return touchedRow(res, databaseNotFound(id))
}

func (s *Store) SetDatabaseBackupSchedule(ctx context.Context, id string, daily bool, keep int) error {
	res, err := s.db.ExecContext(ctx, `UPDATE databases SET daily_backups = ?, keep_backups = ? WHERE id = ?`, daily, keep, id)
	if err != nil {
		return err
	}
	return touchedRow(res, databaseNotFound(id))
}

// DeleteDatabase deletes the Database's row.
func (s *Store) DeleteDatabase(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		if err := deleteUsage(ctx, tx, id); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM databases WHERE id = ?`, id)
		if err != nil {
			return err
		}
		return touchedRow(res, databaseNotFound(id))
	})
}

func (s *Store) GetDatabase(ctx context.Context, id string) (domain.Database, error) {
	db, err := scanDatabase(s.db.QueryRowContext(ctx, selectDatabases+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Database{}, databaseNotFound(id)
	}
	return db, err
}

func (s *Store) ListDatabases(ctx context.Context) ([]domain.Database, error) {
	rows, err := s.db.QueryContext(ctx, selectDatabases+` ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	dbs := []domain.Database{}
	for rows.Next() {
		db, err := scanDatabase(rows)
		if err != nil {
			return nil, err
		}
		dbs = append(dbs, db)
	}
	return dbs, rows.Err()
}

func scanDatabase(row scanner) (domain.Database, error) {
	var (
		db                      domain.Database
		engine, size, state, at string
		outOfMemoryAt           string
	)
	f := &db.RestoreFence
	if err := row.Scan(&db.ID, &db.ProjectID, &db.Name, &engine, &db.Version, &size, &db.Username, &db.DatabaseName, &db.Password, &db.RootPassword, &state, &db.Error, &at, &db.Ran, &db.RestoreError, &db.DailyBackups, &db.KeepBackups, &db.Persistence, &db.NodeID, &db.FirstStartPending, &f.Operation, &f.Container, &f.Generation, &f.Before, &outOfMemoryAt, &db.ScheduledBackupFailed); err != nil {
		return domain.Database{}, err
	}
	db.Engine, db.Size, db.State = domain.Engine(engine), domain.Size(size), domain.DatabaseState(state)
	var err error
	if db.CreatedAt, err = parseTime(at); err != nil {
		return domain.Database{}, fmt.Errorf("database %s created_at: %w", db.ID, err)
	}
	if outOfMemoryAt != "" {
		t, err := parseTime(outOfMemoryAt)
		if err != nil {
			return domain.Database{}, fmt.Errorf("database %s out_of_memory_at: %w", db.ID, err)
		}
		db.OutOfMemoryAt = &t
	}
	return db, nil
}

func databaseNotFound(id string) error { return fmt.Errorf("database %s: %w", id, domain.ErrNotFound) }

// internalNameTaken is the conflict about name for an Internal name an
// App or a Database of the Project has.
func (s *Store) internalNameTaken(ctx context.Context, projectID, internalName string) error {
	if err := s.checkInternalName(ctx, projectID, internalName); errors.Is(err, domain.ErrConflict) {
		return err
	}
	return domain.ConflictingField("name", fmt.Sprintf("another App or Database in this Project has the Internal name %s", internalName))
}

func (s *Store) checkInternalName(ctx context.Context, projectID, internalName string) error {
	var kind, holder string
	err := s.db.QueryRowContext(ctx, `SELECT 'app', name FROM apps WHERE project_id = ?1 AND internal_name = ?2
		UNION ALL SELECT 'database', name FROM databases WHERE project_id = ?1 AND internal_name = ?2`, projectID, internalName).Scan(&kind, &holder)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return domain.ConflictingField("name", fmt.Sprintf("%s %s in this Project has the Internal name %s", kind, holder, internalName))
}
