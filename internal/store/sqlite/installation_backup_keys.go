package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
)

func (s *Store) InstallationBackupKeyRecord(ctx context.Context) (domain.InstallationBackupKeyRecord, error) {
	var keys domain.InstallationBackupKeyRecord
	err := s.db.QueryRowContext(ctx, `SELECT installation_id, signing_seed, recipient, revision, confirmed FROM installation_backup_keys WHERE id = 1`).Scan(&keys.InstallationID, &keys.SigningSeed, &keys.Recipient, &keys.Revision, &keys.Confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return keys, err
}

func (s *Store) ReplaceInstallationBackupRecipient(ctx context.Context, previous string, keys domain.InstallationBackupKeyRecord) error {
	release, err := installationstate.Lock(ctx, s.dir)
	if err != nil {
		return err
	}
	defer release()
	if previous == "" {
		return changedInstallationBackupKeys(s.db.ExecContext(ctx, `INSERT INTO installation_backup_keys (id, installation_id, signing_seed, recipient, revision, confirmed) VALUES (1, ?, ?, ?, ?, 0) ON CONFLICT(id) DO NOTHING`, keys.InstallationID, keys.SigningSeed, keys.Recipient, keys.Revision))
	}
	return changedInstallationBackupKeys(s.db.ExecContext(ctx, `UPDATE installation_backup_keys SET recipient = ?, revision = ?, confirmed = 0 WHERE id = 1 AND revision = ?`, keys.Recipient, keys.Revision, previous))
}

func (s *Store) ConfirmInstallationBackupRecipient(ctx context.Context, revision string) error {
	release, err := installationstate.Lock(ctx, s.dir)
	if err != nil {
		return err
	}
	defer release()
	return changedInstallationBackupKeys(s.db.ExecContext(ctx, `UPDATE installation_backup_keys SET confirmed = 1 WHERE id = 1 AND revision = ?`, revision))
}

func changedInstallationBackupKeys(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return domain.ErrInstallationBackupRecipientChanged
	}
	return err
}
