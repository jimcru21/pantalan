package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

const githubConnectionColumns = `id, account_name, account_type, app_id, app_url, installation_id,
	installation_url, webhook_url, private_key, webhook_secret, created_at`

// SaveGitHubConnection inserts c; REPLACE first deletes the Connection
// with the same account name (the column is UNIQUE COLLATE NOCASE).
func (s *Store) SaveGitHubConnection(ctx context.Context, c domain.GitHubConnection) error {
	_, err := s.db.ExecContext(ctx, `INSERT OR REPLACE INTO github_connections (`+githubConnectionColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.AccountName, c.AccountType, c.AppID, c.AppURL, c.InstallationID,
		c.InstallationURL, c.WebhookURL, c.PrivateKey, c.WebhookSecret, formatTime(c.CreatedAt))
	return err
}

func (s *Store) ListGitHubConnections(ctx context.Context) ([]domain.GitHubConnection, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+githubConnectionColumns+` FROM github_connections ORDER BY account_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	conns := []domain.GitHubConnection{}
	for rows.Next() {
		c, err := scanGitHubConnection(rows)
		if err != nil {
			return nil, err
		}
		conns = append(conns, c)
	}
	return conns, rows.Err()
}

func (s *Store) GetGitHubConnection(ctx context.Context, id string) (domain.GitHubConnection, error) {
	c, err := scanGitHubConnection(s.db.QueryRowContext(ctx, `SELECT `+githubConnectionColumns+` FROM github_connections WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("github connection %s: %w", id, domain.ErrNotFound)
	}
	return c, err
}

func (s *Store) GitHubConnectionOfApp(ctx context.Context, appID int64) (domain.GitHubConnection, error) {
	c, err := scanGitHubConnection(s.db.QueryRowContext(ctx, `SELECT `+githubConnectionColumns+` FROM github_connections WHERE app_id = ?`, appID))
	if errors.Is(err, sql.ErrNoRows) {
		return c, fmt.Errorf("github connection of App %d: %w", appID, domain.ErrNotFound)
	}
	return c, err
}

func scanGitHubConnection(row scanner) (domain.GitHubConnection, error) {
	var c domain.GitHubConnection
	var created string
	if err := row.Scan(&c.ID, &c.AccountName, &c.AccountType, &c.AppID, &c.AppURL, &c.InstallationID,
		&c.InstallationURL, &c.WebhookURL, &c.PrivateKey, &c.WebhookSecret, &created); err != nil {
		return domain.GitHubConnection{}, err
	}
	var err error
	c.CreatedAt, err = parseTime(created)
	return c, err
}

func (s *Store) SetGitHubInstallation(ctx context.Context, id string, inst service.GitHubInstallation) error {
	res, err := s.db.ExecContext(ctx, `UPDATE github_connections SET installation_id = ?, installation_url = ? WHERE id = ?`,
		inst.ID, inst.URL, id)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("github connection %s: %w", id, domain.ErrNotFound))
}

func (s *Store) SetGitHubWebhookURL(ctx context.Context, id, url string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE github_connections SET webhook_url = ? WHERE id = ?`, url, id)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("github connection %s: %w", id, domain.ErrNotFound))
}

func (s *Store) DeleteGitHubConnection(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM github_connections WHERE id = ?`, id)
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("github connection %s: %w", id, domain.ErrNotFound))
}
