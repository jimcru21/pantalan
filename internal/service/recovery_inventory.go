package service

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

type RecoveryInventoryStatus string

const (
	RecoveryAvailable   RecoveryInventoryStatus = "available"
	RecoveryExact       RecoveryInventoryStatus = "exact"
	RecoveryMissing     RecoveryInventoryStatus = "missing"
	RecoveryConflict    RecoveryInventoryStatus = "conflict"
	RecoveryUnreachable RecoveryInventoryStatus = "unreachable"
	RecoveryNodeMissing RecoveryInventoryStatus = "node_missing"
	RecoveryUnverified  RecoveryInventoryStatus = "unverified"
)

type RecoveryInspection struct {
	Nodes         []RecoveryNodeInspection     `json:"nodes"`
	Apps          []RecoveryAppInspection      `json:"apps"`
	Databases     []RecoveryDatabaseInspection `json:"databases"`
	Orphans       []RecoveryObservedContainer  `json:"orphans"`
	OrphanVolumes []RecoveryObservedVolume     `json:"orphan_volumes"`
}

type RecoveryNodeInspection struct {
	NodeID       string                   `json:"node_id"`
	Role         domain.NodeRole          `json:"role"`
	State        domain.NodeState         `json:"state"`
	Status       RecoveryInventoryStatus  `json:"status"`
	Inventory    domain.RecoveryInventory `json:"inventory"`
	AgentRelease string                   `json:"agent_release,omitempty"`
	AgentUpdate  string                   `json:"agent_update,omitempty"`
}

type RecoveryObservedContainer struct {
	NodeID                   string `json:"node_id"`
	domain.RecoveryContainer `json:"container"`
	// Saved is an exact match to history, not necessarily the live Deployment.
	Saved bool `json:"saved"`
}

type RecoveryObservedVolume struct {
	NodeID string `json:"node_id"`
	Name   string `json:"name"`
}

type RecoveryAppInspection struct {
	AppID               string                      `json:"app_id"`
	NodeID              string                      `json:"node_id"`
	Status              RecoveryInventoryStatus     `json:"status"`
	SavedNodeID         string                      `json:"saved_node_id,omitempty"`
	SavedDeploymentID   string                      `json:"saved_deployment_id,omitempty"`
	SavedContainerID    string                      `json:"saved_container_id,omitempty"`
	Observed            []RecoveryObservedContainer `json:"observed"`
	FencedObserved      []RecoveryObservedContainer `json:"fenced_observed,omitempty"`
	FencedSourceNodeIDs []string                    `json:"fenced_source_node_ids,omitempty"`
	ExpectedVolumeNames []string                    `json:"expected_volume_names"`
	MissingVolumeIDs    []string                    `json:"missing_volume_ids"`
	RemovedVolumeIDs    []string                    `json:"removed_volume_ids"`
	RestoredStopped     bool                        `json:"restored_stopped,omitempty"`
	SavedStopped        bool                        `json:"saved_stopped,omitempty"`
	Idle                bool                        `json:"idle,omitempty"`
	BlockedNodeID       string                      `json:"blocked_node_id,omitempty"`
}

type RecoveryDatabaseInspection struct {
	DatabaseID       string                      `json:"database_id"`
	NodeID           string                      `json:"node_id"`
	Status           RecoveryInventoryStatus     `json:"status"`
	Observed         []RecoveryObservedContainer `json:"observed"`
	VolumeName       string                      `json:"volume_name,omitempty"`
	VolumePresent    bool                        `json:"volume_present"`
	SavedStopped     bool                        `json:"saved_stopped,omitempty"`
	BlockedNodeID    string                      `json:"blocked_node_id,omitempty"`
	CredentialStatus string                      `json:"credential_status,omitempty"`
}

// InspectRecovery compares saved placement and identities to read-only
// observations. A failed Docker read is never treated as an empty inventory.
func InspectRecovery(ctx context.Context, store RecoveryInventoryStore, nodes *AppNodes) (RecoveryInspection, error) {
	return inspectRecovery(ctx, store, func(ctx context.Context, id string) (domain.RecoveryInventory, error) {
		_, docker, err := nodes.Docker(ctx, id)
		if err != nil {
			return domain.RecoveryInventory{}, err
		}
		return docker.readRecoveryInventory(ctx)
	}, nodes.nodes.Connected)
}

func inspectRecovery(ctx context.Context, store RecoveryInventoryStore, inventory func(context.Context, string) (domain.RecoveryInventory, error), connected func(string) bool) (RecoveryInspection, error) {
	registered, err := store.ListNodes(ctx)
	if err != nil {
		return RecoveryInspection{}, err
	}
	apps, err := store.ListApps(ctx)
	if err != nil {
		return RecoveryInspection{}, err
	}
	dbs, err := store.ListDatabases(ctx)
	if err != nil {
		return RecoveryInspection{}, err
	}
	result := RecoveryInspection{
		Nodes: []RecoveryNodeInspection{}, Apps: []RecoveryAppInspection{}, Databases: []RecoveryDatabaseInspection{},
		Orphans: []RecoveryObservedContainer{}, OrphanVolumes: []RecoveryObservedVolume{},
	}
	result.Nodes = make([]RecoveryNodeInspection, len(registered))
	var reads sync.WaitGroup
	for i, n := range registered {
		reads.Go(func() {
			status := RecoveryNodeInspection{
				NodeID: n.ID, Role: n.Role, State: n.State, Status: RecoveryAvailable,
				Inventory: domain.RecoveryInventory{Containers: []domain.RecoveryContainer{}, Volumes: []string{}},
			}
			if n.Role == domain.NodeRoleApp {
				observed, err := inventory(ctx, n.ID)
				switch {
				case errors.Is(err, domain.ErrNotFound):
					status.Status = RecoveryNodeMissing
				case err != nil:
					status.Status = RecoveryUnreachable
				default:
					if observed.Containers != nil {
						status.Inventory.Containers = observed.Containers
					}
					if observed.Volumes != nil {
						status.Inventory.Volumes = observed.Volumes
					}
				}
			} else if !connected(n.ID) {
				status.Status = RecoveryUnreachable
			}
			result.Nodes[i] = status
		})
	}
	reads.Wait()
	if err := ctx.Err(); err != nil {
		return RecoveryInspection{}, err
	}
	byNode := make(map[string]RecoveryNodeInspection, len(registered))
	for _, n := range result.Nodes {
		if n.Role == domain.NodeRoleApp {
			byNode[n.NodeID] = n
		}
	}
	placement := func(id string) RecoveryNodeInspection {
		if n, ok := byNode[id]; ok {
			return n
		}
		return RecoveryNodeInspection{NodeID: id, Status: RecoveryNodeMissing}
	}

	// Index claims independently: mismatched labels and names must block
	// every resource they could represent, rather than disappear into orphans.
	type claims struct{ app, deployment, database, name, id string }
	claimed := make(map[RecoveryObservedContainer]bool)
	byClaim := make(map[claims][]RecoveryObservedContainer)
	for _, n := range result.Nodes {
		for _, c := range n.Inventory.Containers {
			o := RecoveryObservedContainer{NodeID: n.NodeID, RecoveryContainer: c}
			for _, key := range [...]claims{{app: c.AppID}, {deployment: c.DeploymentID}, {database: c.DatabaseID}, {name: c.Name}, {id: c.ID}} {
				if key != (claims{}) {
					byClaim[key] = append(byClaim[key], o)
				}
			}
			if prefix, ok := strings.CutPrefix(c.Name, "pantalan-"); ok {
				if app, _, ok := strings.Cut(prefix, "-"); ok && app != "" && app != c.AppID {
					byClaim[claims{app: app}] = append(byClaim[claims{app: app}], o)
				}
			}
		}
	}
	knownVolumes := make(map[RecoveryObservedVolume]bool)
	for _, app := range apps {
		a := RecoveryAppInspection{
			AppID: app.ID, NodeID: recoveryNodeID(app.NodeID), Observed: []RecoveryObservedContainer{}, FencedSourceNodeIDs: app.FencedVolumeNodes,
			SavedStopped:        app.RunState == domain.AppStopped,
			ExpectedVolumeNames: []string{}, MissingVolumeIDs: []string{}, RemovedVolumeIDs: []string{},
		}
		deps, err := store.ListDeployments(ctx, app.ID)
		if err != nil {
			return RecoveryInspection{}, err
		}
		byDeployment := make(map[string]domain.Deployment, len(deps))
		observed := append([]RecoveryObservedContainer(nil), byClaim[claims{app: app.ID}]...)
		for _, dep := range deps {
			byDeployment[dep.ID] = dep
			if dep.Status == domain.DeploymentLive && a.SavedDeploymentID == "" {
				a.SavedDeploymentID, a.SavedContainerID = dep.ID, dep.ContainerID
				a.SavedNodeID = recoveryNodeID(dep.NodeID)
			}
			observed = append(observed, byClaim[claims{deployment: dep.ID}]...)
			observed = append(observed, byClaim[claims{id: dep.ContainerID}]...)
		}
		n := placement(a.NodeID)
		a.Status = n.Status
		if a.Status == RecoveryAvailable {
			a.Status = RecoveryMissing
			if a.SavedNodeID != "" && placement(a.SavedNodeID).Status != RecoveryAvailable {
				a.Status = placement(a.SavedNodeID).Status
			}
		}
		for _, o := range recoveryUnique(observed) {
			claimed[o] = true
			dep := byDeployment[o.DeploymentID]
			o.Saved = dep.ContainerID != "" && dep.ContainerID == o.ID && app.ID == o.AppID && o.DatabaseID == "" &&
				o.Name == containerName(app.ID, dep.ID) && o.NodeID == recoveryNodeID(dep.NodeID)
			if slices.Contains(app.FencedVolumeNodes, o.NodeID) {
				a.FencedObserved = append(a.FencedObserved, o)
				continue
			}
			a.Observed = append(a.Observed, o)
			if o.Saved && dep.ID == a.SavedDeploymentID && o.NodeID == a.NodeID && a.Status != RecoveryConflict {
				a.Status = RecoveryExact
			} else {
				a.Status = RecoveryConflict
			}
		}
		if slices.Contains(app.FencedVolumeNodes, a.NodeID) {
			a.Status = RecoveryConflict // placement hasn't committed to a replacement
		}
		for _, v := range app.Volumes {
			name := volumeName(app.ID, v.ID)
			knownVolumes[RecoveryObservedVolume{a.NodeID, name}] = true
			for _, source := range app.FencedVolumeNodes {
				knownVolumes[RecoveryObservedVolume{source, name}] = true
			}
			if a.SavedNodeID != "" && a.SavedNodeID != a.NodeID {
				knownVolumes[RecoveryObservedVolume{a.SavedNodeID, name}] = true
			}
			if v.Removed {
				a.RemovedVolumeIDs = append(a.RemovedVolumeIDs, v.ID)
				continue
			}
			a.ExpectedVolumeNames = append(a.ExpectedVolumeNames, name)
			if n.Status == RecoveryAvailable && !slices.Contains(n.Inventory.Volumes, name) {
				a.MissingVolumeIDs = append(a.MissingVolumeIDs, v.ID)
			}
		}
		a.RestoredStopped = a.Status == RecoveryExact && a.SavedNodeID == a.NodeID &&
			len(a.Observed) == 1 && a.Observed[0].State == "exited" &&
			app.RunState == domain.AppStopped && app.VolumeStartRequired &&
			len(a.ExpectedVolumeNames) > 0 && len(a.MissingVolumeIDs) == 0 &&
			!slices.ContainsFunc(app.Volumes, func(v domain.Volume) bool { return !v.Removed && !v.Restored })
		result.Apps = append(result.Apps, a)
	}
	for _, db := range dbs {
		d := RecoveryDatabaseInspection{DatabaseID: db.ID, NodeID: recoveryNodeID(db.NodeID), Observed: []RecoveryObservedContainer{}, SavedStopped: db.State == domain.DatabaseStopped}
		n := placement(d.NodeID)
		d.Status = n.Status
		if d.Status == RecoveryAvailable {
			d.Status = RecoveryMissing
		}
		name := databaseContainerName(db.ID)
		observed := append([]RecoveryObservedContainer(nil), byClaim[claims{database: db.ID}]...)
		observed = append(observed, byClaim[claims{name: name}]...)
		for _, o := range recoveryUnique(observed) {
			claimed[o] = true
			d.Observed = append(d.Observed, o)
			if d.Status == RecoveryMissing && o.NodeID == d.NodeID && o.Name == name && o.DatabaseID == db.ID && o.AppID == "" && o.DeploymentID == "" {
				d.Status = RecoveryUnverified
			} else {
				d.Status = RecoveryConflict
			}
		}
		if db.Engine != domain.EngineRedis || db.Persistence == nil || *db.Persistence {
			d.VolumeName = name
			d.VolumePresent = slices.Contains(n.Inventory.Volumes, name)
			knownVolumes[RecoveryObservedVolume{d.NodeID, name}] = true
		}
		result.Databases = append(result.Databases, d)
	}
	for _, n := range result.Nodes {
		for _, c := range n.Inventory.Containers {
			o := RecoveryObservedContainer{NodeID: n.NodeID, RecoveryContainer: c}
			if !claimed[o] {
				result.Orphans = append(result.Orphans, o)
			}
		}
		for _, name := range n.Inventory.Volumes {
			v := RecoveryObservedVolume{NodeID: n.NodeID, Name: name}
			if !knownVolumes[v] {
				result.OrphanVolumes = append(result.OrphanVolumes, v)
			}
		}
	}
	return result, nil
}

func recoveryNodeID(id string) string {
	if domain.IsFirstNode(id) {
		return domain.FirstNodeID
	}
	return id
}

func recoveryUnique(observed []RecoveryObservedContainer) []RecoveryObservedContainer {
	seen := make(map[RecoveryObservedContainer]bool, len(observed))
	return slices.DeleteFunc(observed, func(o RecoveryObservedContainer) bool {
		duplicate := seen[o]
		seen[o] = true
		return duplicate
	})
}
