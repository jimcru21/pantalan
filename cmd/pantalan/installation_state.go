package main

import (
	"context"
	"errors"
	"os"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// openNormalStore serializes startup migrations with installation capture. The
// guard and migration share the lock, not the service or later CLI operations.
func openNormalStore(ctx context.Context, dataDir string) (*sqlite.Store, error) {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, err
	}
	release, err := installationstate.Lock(ctx, dataDir)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := installationstate.CheckNormalStartup(dataDir); err != nil {
		return nil, err
	}
	store, err := sqlite.Open(ctx, dataDir)
	if err != nil {
		return nil, err
	}
	if err := checkNormalStore(ctx, store); err != nil {
		store.Close()
		return nil, err
	}
	return store, nil
}

func checkNormalStore(ctx context.Context, store *sqlite.Store) error {
	s, err := store.RecoveryState(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) || err == nil && !s.Complete {
		return errors.New("Recovery Mode is not complete; refusing normal startup")
	}
	return nil
}
