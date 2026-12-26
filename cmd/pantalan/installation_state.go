package main

import (
	"context"
	"os"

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
	return sqlite.Open(ctx, dataDir)
}
