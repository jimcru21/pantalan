package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const unusedImageGrace = 7 * 24 * time.Hour

var (
	errImageCleanupPolicyChanged = errors.New("the cleanup setting changed during the run")
	errImageOwnershipChanged     = errors.New("the Local image's ownership could no longer be verified")
	errImageUseObserved          = fmt.Errorf("%w: the Local image was used after it was observed unused", ErrLocalImageInUse)
)

type ImageCleanupStore interface {
	ImageCleanupEnabled(context.Context) (bool, error)
	SetImageCleanup(context.Context, bool) (changed bool, err error)
	ObserveUnusedLocalImages(ctx context.Context, node string, unused []string, now, eligibleBefore time.Time) ([]string, error)
	ForgetUnusedLocalImage(ctx context.Context, node, id string) error
	RetainedLocalImages(ctx context.Context, node string) (map[string]bool, error)
	LocalImageRetained(ctx context.Context, node, id string) (bool, error)
	MarkLocalImageRemoved(ctx context.Context, node, id string) error
	LocalImageUnusedSince(ctx context.Context, node, id string, before time.Time) (bool, error)
	RecordManagedLocalImage(ctx context.Context, node, id, tag string) error
	ManagedLocalImageTags(ctx context.Context, node, id string) ([]string, error)
	LocalImageDeployments(context.Context, string) ([]domain.Deployment, error)
	GetDeployment(context.Context, string) (domain.Deployment, error)
	ImageCleanupOutcomes(context.Context) (map[string]domain.ImageCleanupOutcome, error)
	SaveImageCleanupOutcome(context.Context, string, domain.ImageCleanupOutcome) error
}

type ImageCleanupService struct {
	store         ImageCleanupStore
	nodes         *NodeService
	apps          *AppNodes
	linked        LinkedImageDocker
	notifications *NotificationService
	log           *slog.Logger
	now           func() time.Time

	// A scan must not write observations or delete in a different enabled interval.
	policy     sync.RWMutex
	generation uint64
}

func NewImageCleanupService(store ImageCleanupStore, nodes *NodeService, apps *AppNodes, linked LinkedImageDocker, notifications *NotificationService, log *slog.Logger, now func() time.Time) *ImageCleanupService {
	return &ImageCleanupService{store: store, nodes: nodes, apps: apps, linked: linked, notifications: notifications, log: log, now: now}
}

func (s *ImageCleanupService) State(ctx context.Context) (domain.ImageCleanup, error) {
	s.policy.RLock()
	defer s.policy.RUnlock()
	enabled, err := s.store.ImageCleanupEnabled(ctx)
	if err != nil {
		return domain.ImageCleanup{}, err
	}
	outcomes, err := s.store.ImageCleanupOutcomes(ctx)
	return domain.ImageCleanup{Enabled: enabled, Outcomes: outcomes}, err
}

func (s *ImageCleanupService) SetEnabled(ctx context.Context, enabled bool) error {
	s.policy.Lock()
	defer s.policy.Unlock()
	changed, err := s.store.SetImageCleanup(ctx, enabled)
	if err == nil && changed {
		s.generation++
	}
	return err
}

func (s *ImageCleanupService) LocalImages(ctx context.Context, node string) (domain.LocalImageInventory, error) {
	out, err := s.nodes.LocalImages(ctx, s.apps, s.linked, node)
	if err != nil {
		return domain.LocalImageInventory{}, err
	}
	retained, err := s.store.RetainedLocalImages(ctx, node)
	if err != nil {
		return domain.LocalImageInventory{}, err
	}
	for i := range out.Images {
		out.Images[i].ImageRetained = retained[out.Images[i].ID]
	}
	return out, nil
}

func (s *ImageCleanupService) DeleteLocalImage(ctx context.Context, node, image string, tags []string, allowRollbackLoss bool) error {
	return s.nodes.deleteLocalImage(ctx, s.apps, s.linked, node, image, tags, func(domain.LocalImage, DockerInventory) error {
		if allowRollbackLoss {
			return nil
		}
		retained, err := s.store.LocalImageRetained(ctx, node, image)
		if retained {
			return ErrLocalImageRetained
		}
		return err
	}, func() error {
		return s.store.MarkLocalImageRemoved(context.WithoutCancel(ctx), node, image)
	})
}

// RecordStarted uses the container just started by Pantalan, not the current
// target of its mutable tag. It runs while the Deployment holds the Node turn.
func (s *ImageCleanupService) RecordStarted(ctx context.Context, dep domain.Deployment) error {
	id := dep.ImageID
	if id == "" {
		n, err := s.nodes.Get(ctx, dep.NodeID)
		if err != nil {
			return err
		}
		engine, err := s.nodes.imageDocker(s.apps, s.linked, n)
		if err != nil {
			return err
		}
		id, err = engine.ContainerImageID(ctx, dep.ContainerID)
		if err != nil {
			return err
		}
	}
	if !fullLocalImageID.MatchString(id) {
		return fmt.Errorf("Docker did not return a full image ID for container %s", dep.ContainerID)
	}
	var tag string
	if dep.Image != id {
		tag = imageReference(dep.Image)
	}
	return s.store.RecordManagedLocalImage(ctx, dep.NodeID, id, tag)
}

func (s *ImageCleanupService) Run(ctx context.Context) {
	s.policy.RLock()
	enabled, err := s.store.ImageCleanupEnabled(ctx)
	generation := s.generation
	s.policy.RUnlock()
	if err != nil {
		s.log.Error("read automatic Local image cleanup setting", "err", err)
		return
	}
	if !enabled {
		return
	}
	nodes, err := s.nodes.List(ctx)
	if err != nil {
		s.log.Error("list Nodes for Local image cleanup", "err", err)
		return
	}
	var work sync.WaitGroup
	for _, n := range nodes {
		work.Go(func() { s.runNode(ctx, n, generation) })
	}
	work.Wait()
}

func (s *ImageCleanupService) runNode(ctx context.Context, n domain.Node, generation uint64) {
	removed, err := s.cleanNode(ctx, n, generation)
	if ctx.Err() != nil {
		return
	}
	outcome := domain.ImageCleanupOutcome{At: s.now().UTC(), Status: domain.ImageCleanupCompleted, Removed: removed}
	switch {
	case err == nil:
	case errors.Is(err, domain.ErrNotFound) && !errors.Is(err, ErrLocalImageDocker):
		return // the Node was removed during its run
	case errors.Is(err, ErrNotConnected):
		outcome.Status, outcome.Reason = domain.ImageCleanupSkipped, "The Node can't be reached: its Node agent isn't connected."
	case errors.Is(err, ErrLocalImageBusy):
		outcome.Status, outcome.Reason = domain.ImageCleanupSkipped, "The Node is busy."
	case skipChangedImage(err), errors.Is(err, errImageCleanupPolicyChanged):
		outcome.Status, outcome.Reason = domain.ImageCleanupSkipped, err.Error()
	default:
		outcome.Status, outcome.Reason = domain.ImageCleanupFailed, err.Error()
	}
	if err := s.store.SaveImageCleanupOutcome(ctx, n.ID, outcome); err != nil {
		s.log.Error("save Local image cleanup outcome", "node", n.ID, "err", err)
	}
	if outcome.Status == domain.ImageCleanupFailed {
		s.log.Error("automatic Local image cleanup failed", "node", n.ID, "err", err)
		subject := domain.NotificationSubject{ID: n.ID, Name: n.Name}
		if err := s.notifications.Notify(ctx, domain.NotificationImageCleanupFailed, subject, outcome.Reason); err != nil {
			s.log.Error("notify about Local image cleanup failure", "node", n.ID, "err", err)
		}
	}
}

func (s *ImageCleanupService) cleanNode(ctx context.Context, n domain.Node, generation uint64) (int, error) {
	candidates, err := s.cleanupCandidates(ctx, n, generation)
	if err != nil {
		return 0, err
	}
	var removed int
	var skipped, failure error
	for _, image := range candidates {
		err := s.remove(ctx, n.ID, image, generation)
		switch {
		case err == nil:
			removed++
		case skipChangedImage(err):
			skipped = err
		case errors.Is(err, ErrLocalImageDocker) && errors.Is(err, domain.ErrConflict):
			if failure == nil {
				failure = err
			}
		default:
			if failure != nil {
				return removed, failure
			}
			return removed, err
		}
	}
	if failure != nil {
		return removed, failure
	}
	return removed, skipped
}

func skipChangedImage(err error) bool {
	return errors.Is(err, ErrLocalImageChanged) || errors.Is(err, ErrLocalImageInUse) || errors.Is(err, errImageOwnershipChanged)
}

func (s *ImageCleanupService) cleanupCandidates(ctx context.Context, n domain.Node, generation uint64) ([]domain.LocalImage, error) {
	release, ok := s.nodes.turns.tryAlone(n.ID)
	if !ok {
		return nil, ErrLocalImageBusy
	}
	defer release()
	engine, err := s.nodes.imageDocker(s.apps, s.linked, n)
	if err != nil {
		return nil, imageEngineError(n, err)
	}
	images, snapshot, err := s.nodes.localImages(ctx, engine, n.ID)
	if err != nil {
		return nil, imageEngineError(n, err)
	}
	if len(snapshot.ContainerImages) != 0 {
		deps, err := s.store.LocalImageDeployments(ctx, n.ID)
		if err != nil {
			return nil, err
		}
		for _, dep := range deps {
			id := snapshot.ContainerImages[dep.ContainerID]
			if fullLocalImageID.MatchString(id) && dep.Image == localImage(dep.AppID, dep.ID) {
				// Store the immutable link while the legacy container still exists.
				if err := s.store.RecordManagedLocalImage(ctx, n.ID, id, imageReference(dep.Image)); err != nil {
					return nil, err
				}
			}
		}
	}
	unused := make([]string, 0, len(images))
	for _, image := range images {
		if image.BlockedBy == "" && fullLocalImageID.MatchString(image.ID) {
			unused = append(unused, image.ID)
		}
	}
	ids, err := s.observeUnused(ctx, n.ID, unused, generation)
	if err != nil {
		return nil, err
	}
	candidates := images[:0]
	for _, image := range images {
		if _, ok := slices.BinarySearch(ids, image.ID); !ok {
			continue
		}
		managed, err := s.owns(ctx, n.ID, image, snapshot)
		if err != nil {
			return nil, err
		}
		if managed {
			candidates = append(candidates, image)
		}
	}
	return candidates, nil
}

func (s *ImageCleanupService) observeUnused(ctx context.Context, node string, unused []string, generation uint64) ([]string, error) {
	s.policy.RLock()
	defer s.policy.RUnlock()
	if generation != s.generation {
		return nil, errImageCleanupPolicyChanged
	}
	now := s.now().UTC()
	return s.store.ObserveUnusedLocalImages(ctx, node, unused, now, now.Add(-unusedImageGrace))
}

func (s *ImageCleanupService) remove(ctx context.Context, node string, image domain.LocalImage, generation uint64) error {
	locked := false
	defer func() {
		if locked {
			s.policy.RUnlock()
		}
	}()
	err := s.nodes.deleteLocalImage(ctx, s.apps, s.linked, node, image.ID, image.Tags, func(fresh domain.LocalImage, snapshot DockerInventory) error {
		// A setting change can proceed throughout inspection, but cannot take
		// effect between the final permission check and Docker's removal.
		s.policy.RLock()
		locked = true
		if generation != s.generation {
			return errImageCleanupPolicyChanged
		}
		unused, err := s.store.LocalImageUnusedSince(ctx, node, image.ID, s.now().UTC().Add(-unusedImageGrace))
		if err != nil {
			return err
		}
		if !unused {
			return errImageUseObserved
		}
		managed, err := s.owns(ctx, node, fresh, snapshot)
		if err == nil && !managed {
			return errImageOwnershipChanged
		}
		return err
	}, func() error {
		return s.store.MarkLocalImageRemoved(context.WithoutCancel(ctx), node, image.ID)
	})
	if errors.Is(err, ErrLocalImageInUse) || errors.Is(err, ErrLocalImageChanged) {
		if !locked {
			s.policy.RLock()
			locked = true
		}
		if generation == s.generation {
			if forget := s.store.ForgetUnusedLocalImage(ctx, node, image.ID); forget != nil {
				return forget
			}
		}
	}
	return err
}

func (s *ImageCleanupService) owns(ctx context.Context, node string, image domain.LocalImage, snapshot DockerInventory) (bool, error) {
	known, err := s.store.ManagedLocalImageTags(ctx, node, image.ID)
	if err != nil {
		return false, err
	}
	for _, tag := range image.Tags {
		ref := imageReference(tag)
		if slices.Contains(known, ref) {
			continue
		}
		verified, err := s.legacyPulledImage(ctx, node, ref, image.ID, snapshot)
		if err != nil || !verified {
			return false, err
		}
	}
	return len(known) != 0 || len(image.Tags) != 0, nil
}

func (s *ImageCleanupService) legacyPulledImage(ctx context.Context, node, tag, image string, snapshot DockerInventory) (bool, error) {
	local, ok := strings.CutPrefix(tag, "docker.io/pantalan/")
	if !ok {
		return false, nil
	}
	_, deployment, ok := strings.Cut(local, ":")
	if !ok {
		return false, nil
	}
	dep, err := s.store.GetDeployment(ctx, deployment)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if dep.NodeID != node || dep.BuildType != domain.BuildImage || !fullLocalImageID.MatchString(dep.Commit) ||
		dep.Image != localImage(dep.AppID, dep.ID) || imageReference(dep.Image) != tag {
		return false, nil
	}
	digest := imageReference(domain.ImageName(dep.Ref) + "@" + dep.Commit)
	for _, row := range snapshot.Images {
		if row.ID == image && slices.ContainsFunc(row.RepoDigests, func(ref string) bool { return imageReference(ref) == digest }) {
			return true, nil
		}
	}
	return false, nil
}
