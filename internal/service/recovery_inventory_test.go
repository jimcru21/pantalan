package service

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

type recoveryInventoryFixture struct {
	nodes []domain.Node
	apps  []domain.App
	deps  map[string][]domain.Deployment
	dbs   []domain.Database
}

func (f recoveryInventoryFixture) ListNodes(context.Context) ([]domain.Node, error) {
	return f.nodes, nil
}

func (f recoveryInventoryFixture) ListApps(context.Context) ([]domain.App, error) {
	return f.apps, nil
}

func (f recoveryInventoryFixture) ListDeployments(_ context.Context, id string) ([]domain.Deployment, error) {
	return f.deps[id], nil
}

func (f recoveryInventoryFixture) ListDatabases(context.Context) ([]domain.Database, error) {
	return f.dbs, nil
}

func TestRecoveryInventorySeparatesSavedHistoryFromObservedWorkloads(t *testing.T) {
	first := domain.FirstNodeID
	store := recoveryInventoryFixture{
		nodes: []domain.Node{{ID: first, Role: domain.NodeRoleApp}, {ID: "away", Role: domain.NodeRoleApp}, {ID: "survivor", Role: domain.NodeRoleApp}},
		apps: []domain.App{
			{ID: "exact", Volumes: []domain.Volume{{ID: "gone"}, {ID: "exists"}, {ID: "pending", Removed: true}}},
			{ID: "newer"},
			{ID: "offline", NodeID: "away", Volumes: []domain.Volume{{ID: "unknown"}}},
			{ID: "absent", NodeID: "deleted"},
			{ID: "missing"},
		},
		deps: map[string][]domain.Deployment{
			"exact": {{ID: "saved", AppID: "exact", ContainerID: "full-exact", Status: domain.DeploymentLive}},
			"newer": {{ID: "before", AppID: "newer", ContainerID: "full-before", Status: domain.DeploymentLive}},
		},
		dbs: []domain.Database{{ID: "recognizable"}, {ID: "nameonly"}, {ID: "volumeonly"}},
	}
	observed := map[string]domain.RecoveryInventory{
		first: {
			Containers: []domain.RecoveryContainer{
				{ID: "full-exact", Name: containerName("exact", "saved"), AppID: "exact", DeploymentID: "saved", State: "exited"},
				{ID: "full-before", Name: containerName("newer", "before"), AppID: "newer", DeploymentID: "before", State: "running"},
				{ID: "db-container", Name: databaseContainerName("recognizable"), DatabaseID: "recognizable", State: "running"},
				{ID: "name-only", Name: databaseContainerName("nameonly"), State: "running"},
				{ID: "orphan", Name: databaseContainerName("unsaved"), DatabaseID: "unsaved", State: "running"},
			},
			Volumes: []string{volumeName("exact", "exists"), databaseContainerName("volumeonly")},
		},
		"survivor": {Containers: []domain.RecoveryContainer{
			{ID: "after-capture", Name: containerName("newer", "after"), AppID: "newer", DeploymentID: "after", State: "running"},
		}},
	}
	result, err := inspectRecovery(t.Context(), store, func(_ context.Context, id string) (domain.RecoveryInventory, error) {
		if id == "away" {
			return domain.RecoveryInventory{}, errors.New("link unavailable")
		}
		return observed[id], nil
	}, func(string) bool { return false })
	if err != nil {
		t.Fatal(err)
	}
	exact, newer, offline, absent, missing := result.Apps[0], result.Apps[1], result.Apps[2], result.Apps[3], result.Apps[4]
	if exact.Status != RecoveryExact || len(exact.Observed) != 1 || !exact.Observed[0].Saved || exact.Observed[0].State != "exited" ||
		!slices.Equal(exact.MissingVolumeIDs, []string{"gone"}) || !slices.Equal(exact.RemovedVolumeIDs, []string{"pending"}) {
		t.Fatalf("exact App evidence: %+v", exact)
	}
	if newer.Status != RecoveryConflict || len(newer.Observed) != 2 || !newer.Observed[0].Saved || newer.Observed[1].Saved || newer.Observed[1].NodeID != "survivor" || newer.NodeID != first {
		t.Fatalf("newer App evidence: %+v", newer)
	}
	if offline.Status != RecoveryUnreachable || len(offline.MissingVolumeIDs) != 0 || offline.NodeID != "away" || absent.Status != RecoveryNodeMissing || missing.Status != RecoveryMissing {
		t.Fatalf("unavailable Apps: %+v %+v %+v", offline, absent, missing)
	}
	recognizable, nameOnly, volumeOnly := result.Databases[0], result.Databases[1], result.Databases[2]
	if recognizable.Status != RecoveryUnverified || nameOnly.Status != RecoveryConflict || volumeOnly.Status != RecoveryMissing || !volumeOnly.VolumePresent {
		t.Fatalf("Database evidence: %+v %+v %+v", recognizable, nameOnly, volumeOnly)
	}
	if len(result.Orphans) != 1 || result.Orphans[0].ID != "orphan" {
		t.Fatalf("orphan evidence: %+v", result.Orphans)
	}
}
