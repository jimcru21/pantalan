package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/pantalan/pantalan/internal/domain"
)

// ListNodes lists the Nodes in the order they were added, so the Node
// Pantalan is installed on comes first.
func (s *Store) ListNodes(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, role, hostname FROM nodes ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := []domain.Node{}
	for rows.Next() {
		var n domain.Node
		if err := rows.Scan(&n.ID, &n.Role, &n.Hostname); err != nil {
			return nil, err
		}
		nodes = append(nodes, n)
	}
	return nodes, rows.Err()
}

func (s *Store) GetNode(ctx context.Context, id string) (domain.Node, error) {
	return s.node(ctx, `id = ?`, id)
}

// AddNode stores n with the SHA-256 of its Node agent's secret.
func (s *Store) AddNode(ctx context.Context, n domain.Node, secretSHA256 string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO nodes (id, role, hostname, secret_sha256) VALUES (?, ?, ?, ?)`, n.ID, n.Role, n.Hostname, secretSHA256)
	return err
}

// NodeBySecret is the Node whose secret has the SHA-256 secretSHA256.
func (s *Store) NodeBySecret(ctx context.Context, secretSHA256 string) (domain.Node, error) {
	return s.node(ctx, `secret_sha256 = ?`, secretSHA256)
}

// SetNodeHostname records the hostname the Node reports.
func (s *Store) SetNodeHostname(ctx context.Context, id, hostname string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET hostname = ? WHERE id = ?`, hostname, id)
	return err
}

func (s *Store) node(ctx context.Context, where string, arg string) (domain.Node, error) {
	var n domain.Node
	err := s.db.QueryRowContext(ctx, `SELECT id, role, hostname FROM nodes WHERE `+where, arg).Scan(&n.ID, &n.Role, &n.Hostname)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Node{}, fmt.Errorf("node: %w", domain.ErrNotFound)
	}
	return n, err
}
