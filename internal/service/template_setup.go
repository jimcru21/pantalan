package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sync"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

var ErrTemplateReviewStale = domain.ConflictingField("identity", "The reviewed Template is no longer available. Review the current Template before confirming.")

// TemplateSetupPlan is the resolved configuration and reserved resource IDs;
// it is stored at acceptance and never resolved from the Catalog on replay.
type TemplateSetupPlan struct {
	Identity     domain.TemplateReviewIdentity
	TemplateName string
	App          domain.App
	Volume       domain.Volume
	DeploymentID string
}

type TemplateSetupRecord struct {
	ID, ProjectID string
	CreatedAt     time.Time
	Status        domain.TemplateSetupStatus
	Blocker       string
	Step          int
	Plan          TemplateSetupPlan
}

const (
	setupApp = iota + 1
	setupVolume
	setupDeployment
)

func (r TemplateSetupRecord) view() domain.TemplateSetup {
	v := domain.TemplateSetup{
		ID: r.ID, ProjectID: r.ProjectID, Identity: r.Plan.Identity, TemplateName: r.Plan.TemplateName,
		AppName: r.Plan.App.Name, VolumePath: r.Plan.Volume.Path, Status: r.Status, Blocker: r.Blocker, CreatedAt: r.CreatedAt,
	}
	if r.Step >= setupApp {
		v.AppID = r.Plan.App.ID
	}
	if r.Step >= setupVolume {
		v.VolumeID = r.Plan.Volume.ID
	}
	if r.Step >= setupDeployment {
		v.DeploymentID = r.Plan.DeploymentID
	}
	return v
}

type TemplateSetupService struct {
	store    TemplateSetupStore
	catalog  *CatalogService
	apps     *AppService
	deployer *Deployer
	log      *slog.Logger
	wake     chan struct{}
	confirm  sync.Mutex
}

func NewTemplateSetupService(store TemplateSetupStore, catalog *CatalogService, apps *AppService, deployer *Deployer, log *slog.Logger) *TemplateSetupService {
	return &TemplateSetupService{store: store, catalog: catalog, apps: apps, deployer: deployer, log: log, wake: make(chan struct{}, 1)}
}

var setupID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

func (s *TemplateSetupService) Confirm(ctx context.Context, project, id string, identity domain.TemplateReviewIdentity, name string, inputs map[string]string) (domain.TemplateSetup, error) {
	if !setupID.MatchString(id) {
		return domain.TemplateSetup{}, domain.InvalidField("id", "Use a UUID for the Setup attempt.")
	}
	// The replay check precedes validation of current Catalog and workload state.
	s.confirm.Lock()
	defer s.confirm.Unlock()
	existing, err := s.store.GetTemplateSetup(ctx, project, id)
	if err == nil {
		if existing.Plan.Identity != identity {
			return domain.TemplateSetup{}, domain.ConflictingField("id", "This Setup attempt already belongs to a different Template review.")
		}
		return existing.view(), nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return domain.TemplateSetup{}, err
	}
	if _, err := s.apps.projects.GetProject(ctx, project); err != nil {
		return domain.TemplateSetup{}, err
	}
	snapshot, err := s.catalog.Read(ctx)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && (snapshot.Repository != identity.Repository || snapshot.Tag != identity.Tag || snapshot.SHA256 != identity.SHA256)) {
		return domain.TemplateSetup{}, ErrTemplateReviewStale
	}
	if err != nil {
		return domain.TemplateSetup{}, err
	}
	raw, err := snapshot.TemplateDefinition(identity.Slug)
	if errors.Is(err, domain.ErrNotFound) {
		return domain.TemplateSetup{}, ErrTemplateReviewStale
	}
	if err != nil {
		return domain.TemplateSetup{}, err
	}
	var version struct{ Revision int64 }
	if err := json.Unmarshal(raw, &version); err != nil {
		return domain.TemplateSetup{}, err
	}
	if version.Revision != identity.Revision {
		return domain.TemplateSetup{}, ErrTemplateReviewStale
	}
	d, reason := templateSetupDeclaration(raw)
	if reason != "" {
		return domain.TemplateSetup{}, domain.InvalidField("identity", reason)
	}
	app, err := d.resolve(project, name, inputs)
	if err != nil {
		return domain.TemplateSetup{}, err
	}
	app, err = s.apps.prepareNewApp(ctx, app)
	if err != nil {
		return domain.TemplateSetup{}, err
	}
	if err := s.store.CheckTemplateAppName(ctx, project, app.Name); err != nil {
		return domain.TemplateSetup{}, err
	}
	volume := d.volume
	volume.ID, volume.CreatedAt = domain.NewID(), app.CreatedAt
	r := TemplateSetupRecord{
		ID: id, ProjectID: project, Status: domain.TemplateSetupPending, CreatedAt: app.CreatedAt,
		Plan: TemplateSetupPlan{Identity: identity, TemplateName: d.name, App: app, Volume: volume, DeploymentID: domain.NewID()},
	}
	defer s.signal() // The request may be cancelled as SQLite commits.
	if err := s.store.CreateTemplateSetup(ctx, r); err != nil {
		return domain.TemplateSetup{}, err
	}
	return r.view(), nil
}

func (s *TemplateSetupService) Get(ctx context.Context, project, id string) (domain.TemplateSetup, error) {
	r, err := s.store.GetTemplateSetup(ctx, project, id)
	return r.view(), err
}

func (s *TemplateSetupService) List(ctx context.Context, project string) ([]domain.TemplateSetup, error) {
	if _, err := s.apps.projects.GetProject(ctx, project); err != nil {
		return nil, err
	}
	records, err := s.store.ListTemplateSetups(ctx, project)
	out := make([]domain.TemplateSetup, 0, len(records))
	for _, r := range records {
		out = append(out, r.view())
	}
	return out, err
}

func (s *TemplateSetupService) Resume(ctx context.Context, project, id string) (domain.TemplateSetup, error) {
	return s.changeBlocked(ctx, project, id, domain.TemplateSetupPending)
}

func (s *TemplateSetupService) Abandon(ctx context.Context, project, id string) (domain.TemplateSetup, error) {
	return s.changeBlocked(ctx, project, id, domain.TemplateSetupAbandoned)
}

func (s *TemplateSetupService) changeBlocked(ctx context.Context, project, id string, to domain.TemplateSetupStatus) (domain.TemplateSetup, error) {
	r, err := s.store.GetTemplateSetup(ctx, project, id)
	if err != nil {
		return domain.TemplateSetup{}, err
	}
	if r.Status == to {
		return r.view(), nil
	}
	if r.Status != domain.TemplateSetupBlocked {
		return domain.TemplateSetup{}, domain.ConflictingField("status", "Only a blocked Template Setup can be resumed or abandoned.")
	}
	r.Status, r.Blocker = to, ""
	if to == domain.TemplateSetupPending {
		defer s.signal()
	}
	if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupBlocked); err != nil {
		return domain.TemplateSetup{}, err
	}
	return r.view(), nil
}

func (s *TemplateSetupService) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run picks up pending work on startup as well as after confirmation and resume.
// A storage failure writing a checkpoint leaves the row pending for another pass.
func (s *TemplateSetupService) Run(ctx context.Context) {
	for ctx.Err() == nil {
		err := s.runPending(ctx)
		var retry <-chan time.Time
		if err != nil && ctx.Err() == nil {
			s.log.Error("run Template Setups", "err", err)
			retry = time.After(time.Second)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
		}
	}
}

func (s *TemplateSetupService) runPending(ctx context.Context) error {
	records, err := s.store.PendingTemplateSetups(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, r := range records {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := s.apply(ctx, r); err != nil {
			failed = errors.Join(failed, fmt.Errorf("Template Setup %s: %w", r.ID, err))
		}
	}
	return failed
}

func (s *TemplateSetupService) apply(ctx context.Context, r TemplateSetupRecord) error {
	if r.Step >= setupVolume {
		_, err := s.deployer.Get(ctx, r.Plan.App.ID, r.Plan.DeploymentID)
		if err == nil {
			return s.complete(ctx, r)
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	app, err := s.apps.apps.GetApp(ctx, r.Plan.App.ID)
	if errors.Is(err, domain.ErrNotFound) && r.Step < setupApp {
		if _, err = s.apps.nodes.SelectAppNode(ctx, r.Plan.App.NodeID); err == nil {
			app, err = s.apps.createPreparedApp(ctx, r.Plan.App)
		}
	}
	if errors.Is(err, domain.ErrNotFound) && r.Step >= setupApp {
		return s.block(ctx, r, nil, "The Setup's App was deleted. Abandon this Setup and start a fresh review.")
	}
	if err != nil {
		return s.block(ctx, r, err, "Couldn't create the App. Check the App Node and name, then resume.")
	}
	if r.Step < setupApp {
		r.Step = setupApp
		if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending); err != nil {
			return err
		}
	}
	if app.ProjectID != r.ProjectID || app.NodeID != r.Plan.App.NodeID {
		return s.block(ctx, r, nil, "The App was moved. Return it to the accepted Project and App Node before resuming.")
	}
	if err := s.apps.addVolume(ctx, app.ID, r.Plan.Volume, r.Step >= setupVolume); err != nil {
		return s.block(ctx, r, err, "Couldn't create the Volume. Check the App's Volumes, then resume.")
	}
	if r.Step < setupVolume {
		r.Step = setupVolume
		if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending); err != nil {
			return err
		}
	}
	if err := s.deployer.startTemplateDeployment(ctx, r.Plan.App, r.Plan.DeploymentID); err != nil {
		return s.block(ctx, r, err, "Couldn't queue the first Deployment. Check the App and try resuming.")
	}
	return s.complete(ctx, r)
}

func (s *TemplateSetupService) complete(ctx context.Context, r TemplateSetupRecord) error {
	r.Step, r.Status = setupDeployment, domain.TemplateSetupComplete
	return s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending)
}

func (s *TemplateSetupService) block(ctx context.Context, r TemplateSetupRecord, err error, message string) error {
	if ctx.Err() != nil {
		return ctx.Err() // Interrupted work remains pending for startup recovery.
	}
	var field *domain.FieldError
	if errors.As(err, &field) {
		message = field.Msg
	} else if err != nil {
		s.log.Warn("Template Setup blocked", "setup", r.ID, "err", err)
	}
	r.Status, r.Blocker = domain.TemplateSetupBlocked, message
	return s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending)
}
