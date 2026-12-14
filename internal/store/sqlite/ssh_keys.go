package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

const sshKeyColumns = `id, name, public_key, private_key, created_at`

// SavedSSHKeys lists the SSH keys the Admin saved, by name.
func (s *Store) SavedSSHKeys(ctx context.Context) ([]domain.SSHKey, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+sshKeyColumns+` FROM ssh_keys ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []domain.SSHKey{}
	for rows.Next() {
		k, err := scanSSHKey(rows)
		if err != nil {
			return nil, err
		}
		keys = append(keys, k)
	}
	return keys, rows.Err()
}

// SavedSSHKey is saved key id, with its private key.
func (s *Store) SavedSSHKey(ctx context.Context, id string) (domain.SSHKey, error) {
	k, err := scanSSHKey(s.db.QueryRowContext(ctx, `SELECT `+sshKeyColumns+` FROM ssh_keys WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.SSHKey{}, sshKeyNotFound(id)
	}
	return k, err
}

// SaveSSHKey keeps k; its name must be one no other saved key has.
func (s *Store) SaveSSHKey(ctx context.Context, k domain.SSHKey) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ssh_keys (`+sshKeyColumns+`) VALUES (?, ?, ?, ?, ?)`,
		k.ID, k.Name, k.PublicKey, k.PrivateKey, formatTime(*k.CreatedAt))
	if isUniqueViolation(err) {
		return domain.ConflictingField("name", fmt.Sprintf("an SSH key named %s already exists", k.Name))
	}
	return err
}

// DeleteSavedSSHKey deletes saved key id.
func (s *Store) DeleteSavedSSHKey(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM ssh_keys WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return touchedRow(res, sshKeyNotFound(id))
}

func scanSSHKey(row scanner) (domain.SSHKey, error) {
	var (
		k         domain.SSHKey
		createdAt string
	)
	if err := row.Scan(&k.ID, &k.Name, &k.PublicKey, &k.PrivateKey, &createdAt); err != nil {
		return domain.SSHKey{}, err
	}
	at, err := parseTime(createdAt)
	if err != nil {
		return domain.SSHKey{}, fmt.Errorf("ssh key %s created_at: %w", k.ID, err)
	}
	k.CreatedAt = &at
	return k, nil
}

func sshKeyNotFound(id string) error { return fmt.Errorf("ssh key %s: %w", id, domain.ErrNotFound) }
