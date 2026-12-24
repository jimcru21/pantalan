package sqlite

import (
	"context"
	"database/sql"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) ReadCatalog(ctx context.Context) (domain.CatalogSnapshot, error) {
	var snapshot domain.CatalogSnapshot
	err := s.db.QueryRowContext(ctx, `SELECT repository, tag, sha256, content FROM catalog WHERE id = 1`).Scan(
		&snapshot.Repository, &snapshot.Tag, &snapshot.SHA256, &snapshot.Bytes,
	)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	}
	return snapshot, err
}

func (s *Store) SaveCatalog(ctx context.Context, snapshot domain.CatalogSnapshot) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO catalog (id, repository, tag, sha256, content) VALUES (1, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET repository = excluded.repository, tag = excluded.tag,
		sha256 = excluded.sha256, content = excluded.content`, snapshot.Repository, snapshot.Tag, snapshot.SHA256, snapshot.Bytes)
	return err
}
