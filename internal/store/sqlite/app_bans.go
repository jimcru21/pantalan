package sqlite

import (
	"context"

	"github.com/pantalan/pantalan/internal/domain"
)

func (s *Store) ReadAppBans(ctx context.Context) (domain.AppBanState, error) {
	var state domain.AppBanState
	err := s.readBanSnapshot(ctx, "app_bans", &state)
	return state, err
}

func (s *Store) WriteAppBans(ctx context.Context, state domain.AppBanState) error {
	return s.writeBanSnapshot(ctx, "app_bans", state)
}
