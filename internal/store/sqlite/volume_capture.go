package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func (s *Store) SaveVolumeCapture(ctx context.Context, status service.VolumeCaptureStatus) error {
	data, err := json.Marshal(status)
	if err != nil {
		return err
	}
	_, err = s.execDurableBackup(ctx, `INSERT INTO volume_capture (app_id, node_id, pending, status) VALUES (?, ?, ?, ?)
		ON CONFLICT(app_id) DO UPDATE SET node_id = excluded.node_id, pending = excluded.pending, status = excluded.status`,
		status.AppID, status.NodeID, status.Pending(), data)
	return err
}

func (s *Store) GetVolumeCapture(ctx context.Context, id string) (service.VolumeCaptureStatus, error) {
	return scanVolumeCapture(s.db.QueryRowContext(ctx, `SELECT status FROM volume_capture WHERE app_id = ?`, id))
}

func (s *Store) VolumeCapturePending(ctx context.Context, id string) (bool, error) {
	var pending bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM volume_capture WHERE app_id = ? AND pending = 1)`, id).Scan(&pending)
	return pending, err
}

func (s *Store) PendingVolumeCaptures(ctx context.Context, node string) ([]service.VolumeCaptureStatus, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT status FROM volume_capture WHERE pending = 1 AND (? = '' OR node_id = ?)`, node, node)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pending []service.VolumeCaptureStatus
	for rows.Next() {
		status, err := scanVolumeCapture(rows)
		if err != nil {
			return nil, err
		}
		pending = append(pending, status)
	}
	return pending, rows.Err()
}

func scanVolumeCapture(row scanner) (status service.VolumeCaptureStatus, err error) {
	var data []byte
	if err = row.Scan(&data); errors.Is(err, sql.ErrNoRows) {
		err = domain.ErrNotFound
	} else if err == nil {
		err = json.Unmarshal(data, &status)
	}
	return status, err
}
