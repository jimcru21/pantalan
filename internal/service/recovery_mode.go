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
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type RecoveryMode struct {
	store      RecoveryStore
	nodes      *AppNodes
	serving    *Serving
	databases  *DatabaseService
	localPoint string
	mu         sync.Mutex // serializes decisions, explicit effects and recovery route publication
}

func NewRecoveryMode(store RecoveryStore, nodes *AppNodes, serving *Serving, databases *DatabaseService, localPoint string) *RecoveryMode {
	return &RecoveryMode{store: store, nodes: nodes, serving: serving, databases: databases, localPoint: localPoint}
}

func recoveryBlocked(reason string) error {
	return fmt.Errorf("%w: Recovery Mode: %s", domain.ErrConflict, reason)
}

func (r *RecoveryMode) Checklist(ctx context.Context) (RecoveryChecklist, error) {
	state, err := r.store.RecoveryState(ctx)
	if err != nil {
		return RecoveryChecklist{}, err
	}
	inventory, err := r.inspect(ctx)
	if err != nil {
		return RecoveryChecklist{}, err
	}
	domains, err := r.domains(ctx)
	if state.Resolutions == nil {
		state.Resolutions = map[string]string{}
	}
	for n := range inventory.Apps {
		a := &inventory.Apps[n]
		a.BlockedNodeID = r.blockedAppNode(state, inventory, *a)
	}
	probe, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for n := range inventory.Databases {
		d := &inventory.Databases[n]
		if r.protectedNode(state, inventory, d.NodeID) {
			d.BlockedNodeID = d.NodeID
		}
		if r.localPoint != "" && len(d.Observed) != 0 {
			d.CredentialStatus = "unverified"
			if d.BlockedNodeID == "" && adoptableDatabase(*d) && !d.SavedStopped && probe.Err() == nil {
				d.CredentialStatus = r.inspectDatabaseCredentials(probe, *d)
			}
		}
	}
	check := RecoveryChecklist{
		State: state, Inventory: inventory, Domains: domains,
		AccessWarning: "Credentials revoked after the Installation Backup was created may work again. Review Admin access, Node trust and external connections.",
	}
	if r.localPoint != "" {
		check.LocalPoint, check.RestoredRelease = r.localPoint, r.nodes.nodes.agents.Version
		check.AccessWarning = "Rollback can revive old credentials and lose later rotations. Review and rotate restored Admin access, Node trust, workload credentials, and external connections. Compare live credentials with the restored settings before authorizing changes."
	}
	return check, err
}

func (r *RecoveryMode) inspect(ctx context.Context) (RecoveryInspection, error) {
	i, err := InspectRecovery(ctx, r.store, r.nodes)
	if err != nil {
		return i, err
	}
	for n := range i.Nodes {
		node := &i.Nodes[n]
		node.AgentRelease, node.AgentUpdate = r.nodes.nodes.recoveryAgent(node.NodeID)
	}
	if r.localPoint != "" {
		for n := range i.Apps {
			a := &i.Apps[n]
			a.Idle = a.Status == RecoveryMissing && a.SavedDeploymentID == "" && len(a.MissingVolumeIDs) == 0
		}
	}
	return i, nil
}

func (r *RecoveryMode) nodeReady(n RecoveryNodeInspection) bool {
	return n.Status == RecoveryAvailable && n.State == domain.NodeReady &&
		(r.localPoint == "" || domain.IsFirstNode(n.NodeID) || n.AgentRelease == r.nodes.nodes.agents.Version)
}

func heldNode(s domain.RecoveryState, id string) bool {
	return id != "" && s.Resolution(domain.RecoveryNodePrefix, id) == RecoveryAcknowledged
}

func (r *RecoveryMode) protectedNode(s domain.RecoveryState, i RecoveryInspection, id string) bool {
	return heldNode(s, id) || !slices.ContainsFunc(i.Nodes, func(n RecoveryNodeInspection) bool {
		return n.NodeID == id && r.nodeReady(n)
	})
}

func (r *RecoveryMode) blockedAppNode(s domain.RecoveryState, i RecoveryInspection, a RecoveryAppInspection) string {
	switch {
	case r.protectedNode(s, i, a.NodeID):
		return a.NodeID
	case heldNode(s, a.SavedNodeID):
		return a.SavedNodeID
	default:
		return ""
	}
}

func (r *RecoveryMode) inspectDatabaseCredentials(ctx context.Context, d RecoveryDatabaseInspection) string {
	db, err := r.store.GetDatabase(ctx, d.DatabaseID)
	if err != nil || db.Engine != domain.EngineRedis || db.Password == "" {
		return "unverified"
	}
	rt, err := r.databases.runtimeOf(ctx, db)
	if err != nil {
		return "unverified"
	}
	var reply strings.Builder
	_, stderr, err := rt.ExecStream(ctx, d.Observed[0].ID, []string{"redis-cli", "--raw", "-x", "AUTH"}, strings.NewReader(db.Password), &reply)
	if err != nil {
		return "unverified"
	}
	switch out := strings.TrimSpace(reply.String() + stderr); {
	case out == "OK":
		return "accepted"
	case strings.Contains(out, "WRONGPASS"), strings.Contains(out, "without any password configured"):
		return "rejected"
	default:
		return "unverified"
	}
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
		if !state.AccessReviewed {
			return recoveryBlocked("review and acknowledge the risk of revived credentials first")
		}
		if r.localPoint == "" && !state.OriginalFenced {
			return recoveryBlocked("acknowledge that the original Node is fenced first")
		}
		state.Activated, republish = true, true
	case RecoveryReconcileNodeAgent:
		if err := r.reconcileNodeAgent(ctx, &state, d); err != nil {
			return err
		}
	case RecoveryAcknowledgeNode, RecoveryAcknowledgeApp, RecoveryAcknowledgeDatabase, RecoveryAcknowledgeDomain:
		if err := r.acknowledge(ctx, &state, d); err != nil {
			return err
		}
		republish = state.Activated && (d.Action == RecoveryAcknowledgeApp ||
			d.Action == RecoveryAcknowledgeNode && domain.IsFirstNode(d.ID))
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
	if d.Action == RecoveryAcknowledgeNode {
		delete(state.Resolutions, string(domain.RecoveryRoutesPrefix)+d.ID)
	}
	return nil
}

func (r *RecoveryMode) reconcileNodeAgent(ctx context.Context, state *domain.RecoveryState, d RecoveryDecision) error {
	if !state.Activated {
		return recoveryBlocked("activate and choose a connected Node")
	}
	n, err := r.store.GetNode(ctx, d.ID)
	if err != nil {
		return err
	}
	if n.State != domain.NodeReady {
		return recoveryBlocked("the Node registration is not ready")
	}
	if !domain.IsFirstNode(d.ID) && r.localPoint != "" {
		same, err := r.nodes.nodes.reconcileRecoveryAgent(d.ID, d.Token)
		if err != nil || !same {
			return err // review the link again after the replacement has connected
		}
	}
	if heldNode(*state, d.ID) {
		i, err := r.inspect(ctx)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(i.Nodes, func(n RecoveryNodeInspection) bool { return n.NodeID == d.ID && r.nodeReady(n) }) {
			return recoveryBlocked("the Node is not available for workload inspection")
		}
		delete(state.Resolutions, string(domain.RecoveryNodePrefix)+d.ID)
	}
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
	i, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	a := inspectedApp(i, d.ID)
	if r.blockedAppNode(*state, i, a) != "" {
		return recoveryBlocked("reconcile this App's Nodes first")
	}
	if r.localPoint != "" && d.Action == RecoveryAdoptApp && !a.Idle && !d.CredentialsReviewed {
		return recoveryBlocked("review this App's live credentials and acknowledge discrepancies before adopting")
	}
	var grant string
	switch {
	case d.Action == RecoveryAdoptApp && adoptableApp(a) && d.Token == a.SavedContainerID:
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

func adoptableApp(a RecoveryAppInspection) bool {
	return a.Idle || !a.RestoredStopped && a.Status == RecoveryExact && len(a.MissingVolumeIDs) == 0 && len(a.Observed) == 1 &&
		(a.SavedStopped && a.Observed[0].State == RecoveryContainerExited ||
			!a.SavedStopped && a.Observed[0].State == RecoveryContainerRunning)
}

func reviewedApp(s domain.RecoveryState, a RecoveryAppInspection) bool {
	return !heldNode(s, a.NodeID) && !heldNode(s, a.SavedNodeID) && adoptableApp(a) &&
		s.Resolution(domain.RecoveryAppPrefix, a.AppID) == RecoveryAdoptedPrefix+a.SavedContainerID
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
func (r *RecoveryMode) CheckVolumeRestore(ctx context.Context, appID string) error {
	s, err := r.store.RecoveryState(ctx)
	if err != nil {
		return err
	}
	if !s.Activated || s.Complete {
		return recoveryBlocked("activate the installation before changing App Volume data")
	}
	if r.localPoint != "" {
		i, err := r.inspect(ctx)
		if err != nil {
			return err
		}
		a := inspectedApp(i, appID)
		if r.protectedNode(s, i, a.NodeID) || heldNode(s, a.SavedNodeID) ||
			s.Resolution(domain.RecoveryAppPrefix, appID) == RecoveryAcknowledged || a.Status == RecoveryConflict {
			return recoveryBlocked("review this App and reconcile its Nodes before changing Volume data")
		}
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
	i, err := r.inspect(ctx)
	if err != nil {
		return "", err
	}
	a := inspectedApp(i, app.ID)
	if r.protectedNode(s, i, a.NodeID) || heldNode(s, a.SavedNodeID) {
		return "", recoveryBlocked("reconcile the App's Nodes before deploying")
	}
	grant := s.Resolution(domain.RecoveryAppPrefix, app.ID)
	if app.BuildType != domain.BuildImage && slices.ContainsFunc(i.Nodes, func(n RecoveryNodeInspection) bool {
		return n.Role == domain.NodeRoleBuild && (!r.nodeReady(n) || heldNode(s, n.NodeID))
	}) {
		return "", recoveryBlocked("the configured Build Node is unavailable; Pantalan will not switch the build to another Node")
	}
	if reviewedApp(s, a) {
		if a.Idle {
			return "", nil
		}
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
	i, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	for _, check := range i.Databases {
		if check.DatabaseID != d.ID {
			continue
		}
		if r.protectedNode(*s, i, check.NodeID) {
			return recoveryBlocked("reconcile the Database's Node first")
		}
		persistent := check.VolumeName != ""
		if d.Action == RecoveryAdoptDatabase && adoptableDatabase(check) && d.Token == check.Observed[0].ID {
			if r.localPoint != "" && !d.CredentialsReviewed {
				return recoveryBlocked("review this Database's live credentials and acknowledge discrepancies before adopting")
			}
			if !check.SavedStopped {
				if err := r.databases.adoptRecoveryDatabase(ctx, db, check.Observed[0].ID); err != nil {
					return err
				}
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
	s, err := r.store.RecoveryState(ctx)
	if err != nil || heldNode(s, node) {
		return err
	}
	if !domain.IsFirstNode(node) {
		if r.localPoint != "" {
			version, _ := r.nodes.nodes.recoveryAgent(node)
			if version != r.nodes.nodes.agents.Version {
				return nil
			}
		}
		if err := r.serving.withdrawFencedVolumeRoutes(ctx, node); err != nil {
			return err
		}
	}
	if !s.Activated {
		return nil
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
	if r.protectedNode(state, i, node) {
		if strict {
			return nil, recoveryBlocked("reconcile the App Node before publishing its routes")
		}
		return routes, nil
	}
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
		if a.Idle || a.SavedStopped {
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
	i, err := r.inspect(ctx)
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
	i, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	for _, workload := range i.Orphans {
		if workload.NodeID == node {
			return recoveryBlocked("unrecognized workloads still exist on this App Node")
		}
	}
	for _, volume := range i.OrphanVolumes {
		if volume.NodeID == node {
			return recoveryBlocked("unrecognized storage still exists on this App Node")
		}
	}
	routes, err := r.verifiedRoutes(ctx, state, i, node, true)
	if err != nil {
		return err
	}
	return r.serving.setRecoveryRoutes(ctx, node, version, routes)
}

func (r *RecoveryMode) checkComplete(ctx context.Context, state domain.RecoveryState) (partial bool, err error) {
	if !state.Activated || r.localPoint == "" && state.PublicIP == "" {
		return false, recoveryBlocked("activate and confirm the replacement Public IP first")
	}
	if state.PublicIP != "" && r.nodes.PublicIP(ctx, domain.FirstNodeID) != state.PublicIP {
		return false, recoveryBlocked("the Node's configured or detected Public IP must match the confirmed address")
	}
	i, err := r.inspect(ctx)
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
		if !r.nodeReady(n) || heldNode(state, n.NodeID) {
			if !held(domain.RecoveryNodePrefix, n.NodeID, n.NodeID) {
				return false, recoveryBlocked("reconcile the Node agents with the restored Release or acknowledge the unavailable Nodes")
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
		if !reviewedApp(state, a) || r.protectedNode(state, i, a.NodeID) {
			if !held(domain.RecoveryAppPrefix, a.AppID, a.NodeID) && !held(domain.RecoveryNodePrefix, a.SavedNodeID, a.SavedNodeID) {
				return false, recoveryBlocked("resolve or acknowledge the remaining Apps")
			}
			heldApps[a.AppID] = true
		}
	}
	for _, d := range i.Databases {
		if (!reviewedDatabase(state, d) || r.protectedNode(state, i, d.NodeID)) && !held(domain.RecoveryDatabasePrefix, d.DatabaseID, d.NodeID) {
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

func adoptableDatabase(d RecoveryDatabaseInspection) bool {
	return d.Status == RecoveryUnverified && len(d.Observed) == 1 && (d.VolumeName == "" || d.VolumePresent) &&
		(d.SavedStopped && d.Observed[0].State == RecoveryContainerExited ||
			!d.SavedStopped && d.Observed[0].State == RecoveryContainerRunning)
}

func reviewedDatabase(s domain.RecoveryState, d RecoveryDatabaseInspection) bool {
	return !heldNode(s, d.NodeID) && adoptableDatabase(d) &&
		s.Resolution(domain.RecoveryDatabasePrefix, d.DatabaseID) == RecoveryAdoptedPrefix+d.Observed[0].ID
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
	i, err := r.inspect(ctx)
	if err != nil {
		return err
	}
	for _, d := range i.Databases {
		if d.DatabaseID == databaseID && !d.SavedStopped && reviewedDatabase(s, d) && !r.protectedNode(s, i, d.NodeID) {
			return nil
		}
	}
	return ErrRecoveryConflict
}

// RecoveryConflict is the refusal used by ordinary entry points in recovery.
var ErrRecoveryConflict = recoveryBlocked("use the recovery checklist for this operation")
