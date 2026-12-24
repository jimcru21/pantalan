package service

import (
	"context"
	"errors"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

type CatalogService struct {
	store    CatalogStore
	releases CatalogReleases
	refresh  sync.Mutex
}

func NewCatalogService(store CatalogStore, releases CatalogReleases) *CatalogService {
	return &CatalogService{store: store, releases: releases}
}

func (s *CatalogService) Read(ctx context.Context) (domain.CatalogSnapshot, error) {
	return s.store.ReadCatalog(ctx)
}

func (s *CatalogService) Refresh(ctx context.Context) (domain.CatalogSnapshot, error) {
	s.refresh.Lock()
	defer s.refresh.Unlock()
	current, err := s.Read(ctx)
	if err != nil && !errors.Is(err, domain.ErrNotFound) {
		return domain.CatalogSnapshot{}, err
	}
	if s.releases == nil {
		return domain.CatalogSnapshot{}, domain.ErrCatalogDiscovery
	}
	candidate, err := s.releases.FetchCatalog(ctx, current.Tag)
	if err != nil {
		return domain.CatalogSnapshot{}, err
	}
	if candidate.Bytes == nil && current.Tag != "" && current.Tag == candidate.Tag {
		return current, nil
	}
	if err := domain.ValidateCatalog(candidate.Bytes); err != nil {
		return domain.CatalogSnapshot{}, err
	}
	if err := s.store.SaveCatalog(ctx, candidate); err != nil {
		return domain.CatalogSnapshot{}, err
	}
	return candidate, nil
}
