package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/service"
)

func (s *Store) InstallationBackupVerification(ctx context.Context) (service.InstallationBackupVerificationRecord, error) {
	var r service.InstallationBackupVerificationRecord
	var receipt string
	err := s.db.QueryRowContext(ctx, `SELECT v.verifier_public_key, v.verifier_revision, v.receipt,
		coalesce(k.installation_id, ''), coalesce(k.recipient, ''), coalesce(k.revision, ''), k.signing_seed
		FROM installation_backup_verification v LEFT JOIN installation_backup_keys k ON k.id = 1
		WHERE v.id = 1`).Scan(&r.PublicKey, &r.Revision, &receipt,
		&r.Keys.InstallationID, &r.Keys.Recipient, &r.Keys.Revision, &r.Keys.SigningSeed)
	if err == nil && receipt != "" {
		var parsed domain.VerificationReceipt
		err = json.Unmarshal([]byte(receipt), &parsed)
		r.Receipt = &parsed
	}
	return r, err
}

func (s *Store) ReplaceInstallationBackupVerifier(ctx context.Context, previous int, keyRevision string, public []byte) error {
	release, err := installationstate.Lock(ctx, s.dir)
	if err != nil {
		return err
	}
	defer release()
	return changedInstallationBackupVerification(s.db.ExecContext(ctx, `UPDATE installation_backup_verification
		SET verifier_public_key = coalesce(?, X''), verifier_revision = verifier_revision + 1, receipt = ''
		WHERE id = 1 AND verifier_revision = ?
		AND coalesce((SELECT revision FROM installation_backup_keys WHERE id = 1), '') = ?`, public, previous, keyRevision))
}

func (s *Store) SaveInstallationBackupReceipt(ctx context.Context, verifierRevision int, keyRevision string, receipt domain.VerificationReceipt) error {
	data, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	release, err := installationstate.Lock(ctx, s.dir)
	if err != nil {
		return err
	}
	defer release()
	return changedInstallationBackupVerification(s.db.ExecContext(ctx, `UPDATE installation_backup_verification SET receipt = ?
		WHERE id = 1 AND verifier_revision = ?
		AND (SELECT revision FROM installation_backup_keys WHERE id = 1) = ?`, string(data), verifierRevision, keyRevision))
}

func changedInstallationBackupVerification(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err == nil && count == 0 {
		return service.ErrInstallationBackupVerificationChanged
	}
	return err
}
