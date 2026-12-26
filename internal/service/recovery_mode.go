package service

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/pantalan/pantalan/internal/domain"
)

type RecoveryMode struct {
	store     RecoveryStore
	nodes     *AppNodes
	serving   *Serving
	databases *DatabaseService
	mu        sync.Mutex // serializes decisions, explicit effects and recovery route publication
}

func NewRecoveryMode(store RecoveryStore, nodes *AppNodes, serving *Serving, databases *DatabaseService) *RecoveryMode {
	return &RecoveryMode{store: store, nodes: nodes, serving: serving, databases: databases}
}

func recoveryBlocked(reason string) error {
	return fmt.Errorf("%w: Recovery Mode: %s", domain.ErrConflict, reason)
}

func (r *RecoveryMode) Checklist(ctx context.Context) (RecoveryChecklist, error) {
	state, err := r.store.RecoveryState(ctx)
	if err != nil {
		return RecoveryChecklist{}, err
	}
	inventory, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return RecoveryChecklist{}, err
	}
	domains, err := r.domains(ctx)
	if state.Resolutions == nil {
		state.Resolutions = map[string]string{}
	}
	return RecoveryChecklist{
		State: state, Inventory: inventory, Domains: domains,
		AccessWarning: "Credentials revoked after the Installation Backup was created may work again. Review Admin access, Node trust and external connections.",
	}, err
}

func (r *RecoveryMode) domains(ctx context.Context) ([]RecoveryDomain, error) {
	apps, err := r.store.ListApps(ctx)
	if err != nil {
		return nil, err
	}
	out := []RecoveryDomain{}
	for _, app := range apps {
		for _, d := range app.Domains {
			if d.Enabled {
				node := cmp.Or(app.NodeID, domain.FirstNodeID)
				out = append(out, RecoveryDomain{d.Hostname, app.ID, node, d.CertificateAuthority, false})
			}
		}
	}
	hostname, err := r.store.DashboardDomain(ctx)
	if hostname != "" {
		out = append(out, RecoveryDomain{Hostname: hostname, NodeID: domain.FirstNodeID, Authority: domain.AuthorityLetsEncrypt, Dashboard: true})
	}
	return out, err
}

func (r *RecoveryMode) Decide(ctx context.Context, d RecoveryDecision) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	state, err := r.store.RecoveryState(ctx)
	if err != nil {
		return err
	}
	if state.Complete {
		return recoveryBlocked("recovery is complete; restart Pantalan to resume normal operation")
	}
	var republish bool
	switch d.Action {
	case RecoveryReviewAccess:
		state.AccessReviewed = true
	case RecoveryFenceOriginal:
		state.OriginalFenced = true
	case RecoveryConfirmPublicIP:
		ip, err := netip.ParseAddr(d.PublicIP)
		if err != nil || !ip.Is4() || !ip.IsGlobalUnicast() {
			return domain.InvalidField("public_ip", "give the replacement Node's Public IPv4 address")
		}
		if state.PublicIP != ip.String() {
			state.ClearDomainApprovals()
		}
		state.PublicIP = ip.String()
	case RecoveryActivate:
		if !state.AccessReviewed || !state.OriginalFenced {
			return recoveryBlocked("review restored access and acknowledge that the original Node is fenced first")
		}
		state.Activated, republish = true, true
	case RecoveryAcknowledgeNode, RecoveryAcknowledgeApp, RecoveryAcknowledgeDatabase, RecoveryAcknowledgeDomain:
		if err := r.acknowledge(ctx, &state, d); err != nil {
			return err
		}
		republish = state.Activated && d.Action == RecoveryAcknowledgeApp
	case RecoveryAdoptApp, RecoveryDeployStateless, RecoveryRestoreAppData, RecoveryAcceptEmptyVolumes:
		if err := r.resolveApp(ctx, &state, d); err != nil {
			return err
		}
		republish = state.Activated && d.Action == RecoveryAdoptApp
	case RecoveryAdoptDatabase, RecoveryRecreateEphemeral, RecoveryRestoreDatabaseData, RecoveryAcceptEmptyDatabase:
		if err := r.resolveDatabase(ctx, &state, d); err != nil {
			return err
		}
	case RecoveryApplyDNS, RecoveryUseCertificate, RecoveryReissueCertificate:
		if err := r.resolveDomain(ctx, &state, d); err != nil {
			return err
		}
	case RecoveryPublishNodeRoutes:
		if !state.Activated || domain.IsFirstNode(d.ID) {
			return recoveryBlocked("activate first and choose an added App Node")
		}
		if err := r.publishAdded(ctx, state, d.ID); err != nil {
			return err
		}
		state.SetResolution(domain.RecoveryRoutesPrefix, d.ID, RecoveryRoutesReviewed)
	case RecoveryComplete:
		partial, err := r.checkComplete(ctx, state)
		if err != nil {
			return err
		}
		state.Complete, state.PartiallyComplete = !partial, partial
	default:
		return domain.InvalidField("action", "unknown recovery action")
	}
	if err := r.store.SaveRecoveryState(context.WithoutCancel(ctx), state); err != nil {
		return err
	}
	if republish {
		return r.refreshLocal(ctx, state)
	}
	return nil
}

func (r *RecoveryMode) acknowledge(ctx context.Context, state *domain.RecoveryState, d RecoveryDecision) error {
	var prefix domain.RecoveryResolutionPrefix
	var err error
	switch d.Action {
	case RecoveryAcknowledgeNode:
		prefix = domain.RecoveryNodePrefix
		_, err = r.store.GetNode(ctx, d.ID)
	case RecoveryAcknowledgeApp:
		prefix = domain.RecoveryAppPrefix
		_, err = r.store.GetApp(ctx, d.ID)
	case RecoveryAcknowledgeDatabase:
		prefix = domain.RecoveryDatabasePrefix
		_, err = r.store.GetDatabase(ctx, d.ID)
	case RecoveryAcknowledgeDomain:
		prefix = domain.RecoveryDomainPrefix
		_, _, err = r.recoveryDomain(ctx, d.ID)
	}
	if err != nil {
		return err
	}
	state.SetResolution(prefix, d.ID, RecoveryAcknowledged)
	return nil
}

func (r *RecoveryMode) resolveApp(ctx context.Context, state *domain.RecoveryState, d RecoveryDecision) error {
	if _, err := r.store.GetApp(ctx, d.ID); err != nil {
		return err
	}
	if set, err := r.store.GetVolumeSet(ctx, d.ID); err != nil && !errors.Is(err, domain.ErrNotFound) {
		return err
	} else if set.Pending() {
		return ErrVolumeSetReconcile
	}
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return err
	}
	a := inspectedApp(i, d.ID)
	var grant string
	switch {
	case d.Action == RecoveryAdoptApp && usableApp(a) && d.Token == a.SavedContainerID:
		grant = RecoveryAdoptedPrefix + a.SavedContainerID
	case d.Action == RecoveryRestoreAppData && a.RestoredStopped && state.Activated:
		grant = d.Action
	case a.Status != RecoveryMissing || a.SavedNodeID != "" && a.SavedNodeID != a.NodeID:
		return recoveryBlocked("the App must be absent on its assigned Node, with no different workload observed")
	case d.Action == RecoveryDeployStateless && len(a.ExpectedVolumeNames) == 0,
		d.Action == RecoveryRestoreAppData && len(a.ExpectedVolumeNames) != 0 && len(a.MissingVolumeIDs) == 0:
		grant = d.Action
	case d.Action == RecoveryAcceptEmptyVolumes && len(a.MissingVolumeIDs) != 0 && d.Token == volumeConsent(a):
		grant = RecoveryEmptyPrefix + d.Token
	default:
		return recoveryBlocked("review the observed workload and explicitly restore or accept each missing Volume")
	}
	state.SetResolution(domain.RecoveryAppPrefix, d.ID, grant)
	return nil
}

func usableApp(a RecoveryAppInspection) bool {
	return a.Status == RecoveryExact && len(a.MissingVolumeIDs) == 0 && len(a.Observed) == 1 && a.Observed[0].State == RecoveryContainerRunning
}

func reviewedApp(s domain.RecoveryState, a RecoveryAppInspection) bool {
	return usableApp(a) && s.Resolution(domain.RecoveryAppPrefix, a.AppID) == RecoveryAdoptedPrefix+a.SavedContainerID
}

func inspectedApp(i RecoveryInspection, id string) RecoveryAppInspection {
	for _, a := range i.Apps {
		if a.AppID == id {
			return a
		}
	}
	return RecoveryAppInspection{}
}

// volumeConsent binds an empty-storage decision to exactly the missing Volumes.
func volumeConsent(a RecoveryAppInspection) string {
	ids := slices.Clone(a.MissingVolumeIDs)
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

// CheckVolumeRestore gates explicit storage changes without approving a Deployment.
func (r *RecoveryMode) CheckVolumeRestore(ctx context.Context) error {
	s, err := r.store.RecoveryState(ctx)
	if err != nil {
		return err
	}
	if !s.Activated || s.Complete {
		return recoveryBlocked("activate the installation before changing App Volume data")
	}
	return nil
}

// CheckDeployment is used both at admission and just before Docker receives a
// start. A saved decision alone never permits creating newly missing storage.
func (r *RecoveryMode) CheckDeployment(ctx context.Context, app domain.App) (replaceID string, err error) {
	s, err := r.store.RecoveryState(ctx)
	if err != nil {
		return "", err
	}
	if !s.Activated || s.Complete {
		return "", recoveryBlocked("activate the installation and resolve this App first")
	}
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return "", err
	}
	a := inspectedApp(i, app.ID)
	grant := s.Resolution(domain.RecoveryAppPrefix, app.ID)
	if app.BuildType != domain.BuildImage && slices.ContainsFunc(i.Nodes, func(n RecoveryNodeInspection) bool {
		return n.Role == domain.NodeRoleBuild && (n.State != domain.NodeReady || n.Status != RecoveryAvailable)
	}) {
		return "", recoveryBlocked("the configured Build Node is unavailable; Pantalan will not switch the build to another Node")
	}
	if usableApp(a) && grant == RecoveryAdoptedPrefix+a.SavedContainerID {
		if !domain.IsFirstNode(a.NodeID) {
			return "", recoveryBlocked("a surviving App on an added Node keeps serving until normal activation; its whole route table cannot be safely replaced by a Deployment")
		}
		return a.SavedContainerID, nil
	}
	if a.RestoredStopped && grant == RecoveryRestoreAppData {
		return a.SavedContainerID, nil
	}
	if a.Status == RecoveryMissing && (a.SavedNodeID == "" || a.SavedNodeID == a.NodeID) &&
		(grant == RecoveryDeployStateless && len(a.ExpectedVolumeNames) == 0 ||
			grant == RecoveryRestoreAppData && len(a.ExpectedVolumeNames) != 0 && len(a.MissingVolumeIDs) == 0 ||
			len(a.MissingVolumeIDs) != 0 && grant == RecoveryEmptyPrefix+volumeConsent(a)) {
		return "", nil
	}
	return "", recoveryBlocked("the live inventory does not match an approved manual Deployment")
}

// DeploymentLive records the identity produced by a new manual Deployment.
// A crash before this write leaves the new workload protected for inspection.
func (r *RecoveryMode) DeploymentLive(ctx context.Context, dep domain.Deployment) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, err := r.store.RecoveryState(ctx)
	if err != nil {
		return err
	}
	s.SetResolution(domain.RecoveryAppPrefix, dep.AppID, RecoveryAdoptedPrefix+dep.ContainerID)
	return r.store.SaveRecoveryState(ctx, s)
}

func (r *RecoveryMode) resolveDatabase(ctx context.Context, s *domain.RecoveryState, d RecoveryDecision) error {
	if !s.Activated {
		return recoveryBlocked("activate before changing a Database")
	}
	db, err := r.store.GetDatabase(ctx, d.ID)
	if err != nil {
		return err
	}
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return err
	}
	for _, check := range i.Databases {
		if check.DatabaseID != d.ID {
			continue
		}
		persistent := check.VolumeName != ""
		if d.Action == RecoveryAdoptDatabase && check.Status == RecoveryUnverified && len(check.Observed) == 1 &&
			check.Observed[0].State == RecoveryContainerRunning && (!persistent || check.VolumePresent) && d.Token == check.Observed[0].ID {
			if err := r.databases.adoptRecoveryDatabase(ctx, db, check.Observed[0].ID); err != nil {
				return err
			}
			s.SetResolution(domain.RecoveryDatabasePrefix, d.ID, RecoveryAdoptedPrefix+check.Observed[0].ID)
			return nil
		}
		if check.Status != RecoveryMissing || len(check.Observed) != 0 {
			return recoveryBlocked("this Database is unavailable or still has a container; it will not be replaced")
		}
		if !(d.Action == RecoveryRecreateEphemeral && !persistent || d.Action == RecoveryRestoreDatabaseData && persistent && check.VolumePresent ||
			d.Action == RecoveryAcceptEmptyDatabase && persistent && !check.VolumePresent) {
			return recoveryBlocked("restore the Database data or explicitly accept empty storage")
		}
		// The action itself is the authorization; it never replaces or wipes a container/volume.
		if err := r.databases.startRecoveryDatabase(ctx, db); err != nil {
			return err
		}
		s.SetResolution(domain.RecoveryDatabasePrefix, d.ID, d.Action)
		return nil
	}
	return domain.ErrNotFound
}

func (r *RecoveryMode) Refresh(ctx context.Context, node string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !domain.IsFirstNode(node) {
		if err := r.serving.withdrawFencedVolumeRoutes(ctx, node); err != nil {
			return err
		}
	}
	s, err := r.store.RecoveryState(ctx)
	if err != nil || !s.Activated {
		return err
	}
	if domain.IsFirstNode(node) {
		if err := r.refreshLocal(ctx, s); err != nil {
			return err
		}
		if err := r.loadRecoveryCertificates(ctx, s, domain.FirstNodeID); err != nil {
			return err
		}
		return r.refreshLocal(ctx, s)
	}
	if err := r.loadRecoveryCertificates(ctx, s, node); err != nil {
		return err
	}
	if s.Resolution(domain.RecoveryRoutesPrefix, node) == RecoveryRoutesReviewed {
		return r.publishAdded(ctx, s, node)
	}
	return nil
}

func (r *RecoveryMode) verifiedRoutes(ctx context.Context, state domain.RecoveryState, i RecoveryInspection, node string, strict bool) (map[string]domain.Deployment, error) {
	routes := make(map[string]domain.Deployment)
	for _, a := range i.Apps {
		if a.NodeID != node && a.SavedNodeID != node {
			continue
		}
		if !reviewedApp(state, a) {
			if strict {
				return nil, recoveryBlocked("resolve all workloads on this App Node before replacing its route table")
			}
			continue
		}
		app, err := r.store.GetApp(ctx, a.AppID)
		if err != nil {
			return nil, err
		}
		if app.RunState == domain.AppStopped || app.VolumeStartRequired {
			continue
		}
		dep, err := r.store.LiveDeployment(ctx, a.AppID)
		if err != nil {
			return nil, err
		}
		if dep.ID != a.SavedDeploymentID || dep.ContainerID != a.SavedContainerID {
			continue
		}
		_, docker, err := r.nodes.Docker(ctx, node)
		if err == nil {
			dep.Upstream, err = docker.Runtime.Upstream(ctx, dep.ContainerID, dep.Port)
		}
		addr, parseErr := netip.ParseAddrPort(dep.Upstream)
		if err != nil || parseErr != nil || !addr.Addr().IsLoopback() || addr.Port() == 0 {
			if strict {
				return nil, recoveryBlocked("cannot verify the live upstream")
			}
			continue
		}
		routes[a.AppID] = dep
	}
	return routes, nil
}

func (r *RecoveryMode) refreshLocal(ctx context.Context, state domain.RecoveryState) error {
	version := r.serving.recoveryRouteVersion()
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return err
	}
	routes, err := r.verifiedRoutes(ctx, state, i, domain.FirstNodeID, false)
	if err != nil {
		return err
	}
	return r.serving.setRecoveryRoutes(ctx, domain.FirstNodeID, version, routes)
}

func (r *RecoveryMode) publishAdded(ctx context.Context, state domain.RecoveryState, node string) error {
	version := r.serving.recoveryRouteVersion()
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return err
	}
	for _, workload := range i.Orphans {
		if workload.NodeID == node {
			return recoveryBlocked("unrecognized workloads still exist on this App Node")
		}
	}
	routes, err := r.verifiedRoutes(ctx, state, i, node, true)
	if err != nil {
		return err
	}
	return r.serving.setRecoveryRoutes(ctx, node, version, routes)
}

func (r *RecoveryMode) checkComplete(ctx context.Context, state domain.RecoveryState) (partial bool, err error) {
	if !state.Activated || state.PublicIP == "" {
		return false, recoveryBlocked("activate and confirm the replacement Public IP first")
	}
	if r.nodes.PublicIP(ctx, domain.FirstNodeID) != state.PublicIP {
		return false, recoveryBlocked("the replacement Node's configured or detected Public IP must match the confirmed address")
	}
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return false, err
	}
	held := func(prefix domain.RecoveryResolutionPrefix, id, node string) bool {
		if state.Resolution(prefix, id) != RecoveryAcknowledged && state.Resolution(domain.RecoveryNodePrefix, node) != RecoveryAcknowledged {
			return false
		}
		partial = true
		return true
	}
	for _, n := range i.Nodes {
		if n.Status != RecoveryAvailable || n.State != domain.NodeReady {
			if !held(domain.RecoveryNodePrefix, n.NodeID, n.NodeID) {
				return false, recoveryBlocked("acknowledge the unavailable Nodes or reconnect them")
			}
		}
	}
	for _, workload := range i.Orphans {
		if !held(domain.RecoveryNodePrefix, workload.NodeID, workload.NodeID) {
			return false, recoveryBlocked("review Nodes with unrecognized workloads")
		}
	}
	for _, volume := range i.OrphanVolumes {
		if !held(domain.RecoveryNodePrefix, volume.NodeID, volume.NodeID) {
			return false, recoveryBlocked("review Nodes with unrecognized storage")
		}
	}
	heldApps := make(map[string]bool)
	for _, a := range i.Apps {
		if !reviewedApp(state, a) {
			if !held(domain.RecoveryAppPrefix, a.AppID, a.NodeID) && !held(domain.RecoveryNodePrefix, a.SavedNodeID, a.SavedNodeID) {
				return false, recoveryBlocked("resolve or acknowledge the remaining Apps")
			}
			heldApps[a.AppID] = true
		}
	}
	for _, d := range i.Databases {
		if !reviewedDatabase(state, d) && !held(domain.RecoveryDatabasePrefix, d.DatabaseID, d.NodeID) {
			return false, recoveryBlocked("resolve or acknowledge the remaining Databases")
		}
	}
	domains, err := r.domains(ctx)
	if err != nil {
		return false, err
	}
	for _, ref := range domains {
		if heldApps[ref.AppID] {
			continue
		}
		if err := r.checkCompleteDomain(ctx, state, ref); err != nil && !held(domain.RecoveryDomainPrefix, ref.Hostname, ref.NodeID) {
			return false, err
		}
	}
	if !partial {
		for _, n := range i.Nodes {
			if n.Role == domain.NodeRoleApp {
				if _, err := r.verifiedRoutes(ctx, state, i, n.NodeID, true); err != nil {
					return false, err
				}
			}
		}
	}
	return partial, nil
}

func reviewedDatabase(s domain.RecoveryState, d RecoveryDatabaseInspection) bool {
	return d.Status == RecoveryUnverified && len(d.Observed) == 1 && d.Observed[0].State == RecoveryContainerRunning &&
		(d.VolumeName == "" || d.VolumePresent) && s.Resolution(domain.RecoveryDatabasePrefix, d.DatabaseID) == RecoveryAdoptedPrefix+d.Observed[0].ID
}

func (r *RecoveryMode) CheckBackup(ctx context.Context, databaseID string, kind domain.BackupKind) error {
	s, err := r.store.RecoveryState(ctx)
	if err != nil {
		return err
	}
	if !s.Activated || s.Complete || kind == domain.BackupScheduled && !s.PartiallyComplete ||
		!strings.HasPrefix(s.Resolution(domain.RecoveryDatabasePrefix, databaseID), RecoveryAdoptedPrefix) {
		return ErrRecoveryConflict
	}
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return err
	}
	for _, d := range i.Databases {
		if d.DatabaseID == databaseID && reviewedDatabase(s, d) {
			return nil
		}
	}
	return ErrRecoveryConflict
}

// RecoveryConflict is the refusal used by ordinary entry points in recovery.
var ErrRecoveryConflict = recoveryBlocked("use the recovery checklist for this operation")
