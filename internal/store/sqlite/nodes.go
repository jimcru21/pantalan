package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const nodeColumns = `id, role, name, hostname, state, address, agent_address, ssh_port, ssh_user, docker_version, refreshed_at, refresh_error, public_ip_override`

func scanNode(row interface{ Scan(...any) error }) (domain.Node, error) {
	var n domain.Node
	var refreshedAt string
	if err := row.Scan(&n.ID, &n.Role, &n.Name, &n.Hostname, &n.State, &n.Address, &n.AgentAddress, &n.SSHPort, &n.SSHUser, &n.DockerVersion, &refreshedAt, &n.RefreshError, &n.PublicIPOverride); err != nil {
		return n, err
	}
	if refreshedAt != "" {
		at, err := parseTime(refreshedAt)
		if err != nil {
			return n, fmt.Errorf("node %s refreshed_at: %w", n.ID, err)
		}
		n.RefreshedAt = &at
	}
	return n, nil
}

// ListNodes lists the Nodes in the order they were added, so the Node
// Pantalan is installed on comes first.
func (s *Store) ListNodes(ctx context.Context) ([]domain.Node, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeColumns+` FROM nodes ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	nodes := []domain.Node{}
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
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
	_, err := s.db.ExecContext(ctx, `INSERT INTO nodes (id, role, name, hostname, state, address, agent_address, ssh_port, ssh_user, secret_sha256) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		n.ID, n.Role, n.Name, n.Hostname, n.State, n.Address, n.AgentAddress, n.SSHPort, n.SSHUser, secretSHA256)
	if isUniqueViolation(err) {
		return nodeNameTaken(n.Name)
	}
	return err
}

// NameFirstNode names the Node Pantalan is installed on hostname, unless
// it has a name already. When another Node has that name, its name is
// hostname followed by " (Pantalan)".
func (s *Store) NameFirstNode(ctx context.Context, hostname string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET name = CASE WHEN EXISTS (SELECT 1 FROM nodes WHERE name = ?1) THEN ?1 || ' (Pantalan)' ELSE ?1 END WHERE id = ?2 AND name = ''`,
		hostname, domain.FirstNodeID)
	return err
}

// RenameNode changes Node id's name and nothing else.
func (s *Store) RenameNode(ctx context.Context, id, name string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE nodes SET name = ? WHERE id = ?`, name, id)
	if isUniqueViolation(err) {
		return nodeNameTaken(name)
	}
	if err != nil {
		return err
	}
	return touchedRow(res, fmt.Errorf("node %s: %w", id, domain.ErrNotFound))
}

func nodeNameTaken(name string) error {
	return domain.ConflictingField("name", fmt.Sprintf("a Node named %s already exists", name))
}

// NodeBySecret is the Node whose secret has the SHA-256 secretSHA256.
func (s *Store) NodeBySecret(ctx context.Context, secretSHA256 string) (domain.Node, error) {
	return s.node(ctx, `secret_sha256 = ?`, secretSHA256)
}

// SetNodeHostname records the hostname the Node reports. The first one
// it reports becomes its name, unless the Admin renamed it from its
// address first or another Node has that name.
func (s *Store) SetNodeHostname(ctx context.Context, id, hostname string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET hostname = ?2,
		name = CASE WHEN hostname = '' AND name = address AND ?2 != '' AND NOT EXISTS (SELECT 1 FROM nodes WHERE name = ?2 AND id != ?1) THEN ?2 ELSE name END
		WHERE id = ?1`, id, hostname)
	return err
}

// SetNodePublicIP records the Public IP the Admin set for added Node id,
// "" for none.
func (s *Store) SetNodePublicIP(ctx context.Context, id, ip string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET public_ip_override = ? WHERE id = ? AND id != 'node'`, ip, id)
	return err
}

// SetNodeState records how far Node id's setup has got.
func (s *Store) SetNodeState(ctx context.Context, id string, state domain.NodeState) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET state = ? WHERE id = ?`, state, id)
	return err
}

// SetUpNode records that added Node n was set up again, ready, at its
// addresses, with the secret whose SHA-256 is secretSHA256: the old
// secret no longer opens anything.
func (s *Store) SetUpNode(ctx context.Context, n domain.Node, secretSHA256 string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET state = 'ready', address = ?, agent_address = ?, ssh_port = ?, ssh_user = ?, secret_sha256 = ? WHERE id = ? AND id != 'node'`,
		n.Address, n.AgentAddress, n.SSHPort, n.SSHUser, secretSHA256, n.ID)
	return err
}

// SetNodeRefresh records the Node refresh of Node id that ran at at: the
// version Docker then reported, kept only when it worked, and why it
// failed, "" when it didn't.
func (s *Store) SetNodeRefresh(ctx context.Context, id string, at time.Time, version, refreshErr string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE nodes SET refreshed_at = ?, refresh_error = ?, docker_version = CASE WHEN ? = '' THEN docker_version ELSE ? END WHERE id = ? AND id != 'node'`,
		formatTime(at), refreshErr, refreshErr, version, id)
	return err
}

// DeleteNode deletes an added Node, and with it its secret and its
// Usage points (subject id, and id:<path> for its disks). The Node
// Pantalan is installed on is never deleted.
func (s *Store) DeleteNode(ctx context.Context, id string) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var app string
		if err := tx.QueryRowContext(ctx, `SELECT apps.name FROM deployments JOIN apps ON apps.id = deployments.app_id
			WHERE (deployments.move_node_id = ?1 OR deployments.node_id = ?1)
			AND deployments.status IN ('queued', 'building', 'starting') LIMIT 1`, id).Scan(&app); err == nil {
			return fmt.Errorf("%w: this App Node is the pending destination of App %s", domain.ErrConflict, app)
		} else if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT name FROM apps WHERE node_id = ?1
			UNION ALL SELECT apps.name FROM apps JOIN deployments ON apps.id = deployments.app_id
			WHERE COALESCE(NULLIF(deployments.node_id, ''), 'node') = ?1 AND (deployments.status = 'live'
				OR EXISTS (SELECT 1 FROM app_move_retirements WHERE deployment_id = deployments.id)) LIMIT 1`, id).Scan(&app)
		if err == nil {
			return fmt.Errorf("%w: this App Node still runs or is assigned to App %s", domain.ErrConflict, app)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var db string
		err = tx.QueryRowContext(ctx, `SELECT name FROM databases WHERE node_id = ? LIMIT 1`, id).Scan(&db)
		if err == nil {
			return fmt.Errorf("%w: this App Node is assigned to Database %s", domain.ErrConflict, db)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM nodes WHERE id = ? AND id != 'node'`, id)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM usage_points WHERE subject = ?1 OR substr(subject, 1, length(?1) + 1) = ?1 || ':'`, id)
		return err
	})
}

func (s *Store) node(ctx context.Context, where string, arg string) (domain.Node, error) {
	n, err := scanNode(s.db.QueryRowContext(ctx, `SELECT `+nodeColumns+` FROM nodes WHERE `+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Node{}, fmt.Errorf("node: %w", domain.ErrNotFound)
	}
	return n, err
}

// SSHKey is Pantalan's SSH private key, or domain.ErrNotFound before it
// is made.
func (s *Store) SSHKey(ctx context.Context) ([]byte, error) {
	var key []byte
	err := s.db.QueryRowContext(ctx, `SELECT private_key FROM ssh_key WHERE id = 1`).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("ssh key: %w", domain.ErrNotFound)
	}
	return key, err
}

// AddSSHKey keeps key as Pantalan's SSH private key, unless it has one
// already: the first is kept.
func (s *Store) AddSSHKey(ctx context.Context, key []byte) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO ssh_key (id, private_key) VALUES (1, ?) ON CONFLICT (id) DO NOTHING`, key)
	return err
}
