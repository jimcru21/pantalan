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
	Apps         []TemplateSetupAppPlan
	Databases    []TemplateSetupDatabasePlan `json:",omitempty"`
}

type TemplateSetupAppPlan struct {
	Key          string
	App          domain.App
	Volumes      []domain.Volume
	DeploymentID string
	Domains      []templateDomainPlan `json:",omitempty"`
	Env          map[string]string    `json:"DomainEnv,omitempty"` // Keep the key used by existing Setup plans.
	DatabaseEnv  map[string]string    `json:",omitempty"`          // Read connections from older pending Database Setups.
}

type TemplateSetupRecord struct {
	ID, ProjectID   string
	CreatedAt       time.Time
	Status          domain.TemplateSetupStatus
	Blocker         string
	DatabaseBlocker string
	Step            int
	Plan            TemplateSetupPlan
}

// The workload batch commits first, then each App's resources in declaration
// order, then one admission per App. No Deployment precedes Database readiness.
const setupWorkloads = 1

func (p TemplateSetupPlan) provisionedStep() int {
	step := setupWorkloads
	for _, app := range p.Apps {
		step += len(app.Volumes) + len(app.Domains)
	}
	return step
}

func (r TemplateSetupRecord) view() domain.TemplateSetup {
	v := domain.TemplateSetup{
		ID: r.ID, ProjectID: r.ProjectID, Identity: r.Plan.Identity, TemplateName: r.Plan.TemplateName,
		Status: r.Status, Blocker: r.Blocker, CreatedAt: r.CreatedAt,
		Apps: make([]domain.TemplateSetupApp, 0, len(r.Plan.Apps)),
	}
	provisioned, step := r.Plan.provisionedStep(), setupWorkloads
	for _, d := range r.Plan.Databases {
		db := domain.TemplateSetupDatabase{Key: d.Key, Name: d.Database.Name, NodeID: d.Database.NodeID}
		if r.Step >= setupWorkloads {
			db.ID = d.Database.ID
		}
		v.Databases = append(v.Databases, db)
	}
	for i, a := range r.Plan.Apps {
		app := domain.TemplateSetupApp{Key: a.Key, Name: a.App.Name, NodeID: a.App.NodeID, Volumes: make([]domain.TemplateSetupVolume, 0, len(a.Volumes))}
		if r.Step >= setupWorkloads {
			app.ID = a.App.ID
		}
		for _, volume := range a.Volumes {
			step++
			resource := domain.TemplateSetupVolume{Path: volume.Path}
			if r.Step >= step {
				resource.ID = volume.ID
			}
			app.Volumes = append(app.Volumes, resource)
		}
		for _, d := range a.Domains {
			app.DomainHostnames = append(app.DomainHostnames, d.Hostname)
		}
		step += len(a.Domains)
		if r.Step >= provisioned+i+1 {
			app.DeploymentID = a.DeploymentID
		}
		v.Apps = append(v.Apps, app)
	}
	return v
}

type TemplateSetupService struct {
	store     TemplateSetupStore
	catalog   *CatalogService
	apps      *AppService
	databases *DatabaseService
	deployer  *Deployer
	log       *slog.Logger
	wake      chan struct{}
	confirm   sync.Mutex
}

func NewTemplateSetupService(store TemplateSetupStore, catalog *CatalogService, apps *AppService, databases *DatabaseService, deployer *Deployer, log *slog.Logger) *TemplateSetupService {
	return &TemplateSetupService{store: store, catalog: catalog, apps: apps, databases: databases, deployer: deployer, log: log, wake: make(chan struct{}, 1)}
}

var setupID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// TemplateSetupConfirmation is the only reply that can carry one-time recovery values.
type TemplateSetupConfirmation struct {
	domain.TemplateSetup
	Recovery []domain.TemplateSetupRecovery `json:"recovery,omitempty"`
}

func (s *TemplateSetupService) Confirm(ctx context.Context, project, id string, identity domain.TemplateReviewIdentity, name string, names, inputs map[string]string, options map[string]domain.TemplateDomainOptions, extra map[string][]domain.TemplateEnvEntry) (TemplateSetupConfirmation, error) {
	if !setupID.MatchString(id) {
		return TemplateSetupConfirmation{}, domain.InvalidField("id", "Use a UUID for the Setup attempt.")
	}
	// The replay check precedes validation of current Catalog and workload state.
	s.confirm.Lock()
	defer s.confirm.Unlock()
	existing, err := s.store.GetTemplateSetup(ctx, project, id)
	if err == nil {
		if existing.Plan.Identity != identity {
			return TemplateSetupConfirmation{}, domain.ConflictingField("id", "This Setup attempt already belongs to a different Template review.")
		}
		return TemplateSetupConfirmation{TemplateSetup: existing.view()}, nil
	}
	if !errors.Is(err, domain.ErrNotFound) {
		return TemplateSetupConfirmation{}, err
	}
	if _, err := s.apps.projects.GetProject(ctx, project); err != nil {
		return TemplateSetupConfirmation{}, err
	}
	snapshot, err := s.catalog.Read(ctx)
	if errors.Is(err, domain.ErrNotFound) || (err == nil && (snapshot.Repository != identity.Repository || snapshot.Tag != identity.Tag || snapshot.SHA256 != identity.SHA256)) {
		return TemplateSetupConfirmation{}, ErrTemplateReviewStale
	}
	if err != nil {
		return TemplateSetupConfirmation{}, err
	}
	raw, err := snapshot.TemplateDefinition(identity.Slug)
	if errors.Is(err, domain.ErrNotFound) {
		return TemplateSetupConfirmation{}, ErrTemplateReviewStale
	}
	if err != nil {
		return TemplateSetupConfirmation{}, err
	}
	var version struct{ Revision int64 }
	if err := json.Unmarshal(raw, &version); err != nil {
		return TemplateSetupConfirmation{}, err
	}
	if version.Revision != identity.Revision {
		return TemplateSetupConfirmation{}, ErrTemplateReviewStale
	}
	d, reason := templateSetupDeclaration(raw)
	if reason != "" {
		return TemplateSetupConfirmation{}, domain.InvalidField("identity", reason)
	}
	if err := d.validateNames(name, names); err != nil {
		return TemplateSetupConfirmation{}, err
	}
	inputs, err = d.resolveInputs(inputs)
	if err != nil {
		return TemplateSetupConfirmation{}, err
	}
	domainInputs, appKeys := map[string]bool{}, map[string]bool{}
	for _, a := range d.apps {
		appKeys[a.app.Name] = true
		for _, declared := range a.domains {
			domainInputs[declared.Hostname] = true
		}
	}
	for input := range options {
		if !domainInputs[input] {
			return TemplateSetupConfirmation{}, domain.InvalidField("domain_options", "Configure only Domains declared by this Template.")
		}
	}
	for key := range extra {
		if !appKeys[key] {
			return TemplateSetupConfirmation{}, domain.InvalidField("extra_env", "Add Env vars only to Apps declared by this Template.")
		}
	}
	plan := TemplateSetupPlan{Identity: identity, TemplateName: d.name, Apps: make([]TemplateSetupAppPlan, 0, len(d.apps))}
	internalNames := make(map[string]bool, len(d.apps)+len(d.databases))
	checkName := func(name string) error {
		internal := domain.InternalName(name)
		if internalNames[internal] {
			return domain.ConflictingField("name", fmt.Sprintf("Another resource in this Setup has the Internal name %s.", internal))
		}
		internalNames[internal] = true
		return s.store.CheckTemplateInternalName(ctx, project, name)
	}
	for _, decl := range d.databases {
		db, err := s.prepareTemplateDatabase(ctx, decl, project, names, inputs)
		if err != nil {
			return TemplateSetupConfirmation{}, err
		}
		if err := checkName(db.Name); err != nil {
			return TemplateSetupConfirmation{}, setupDomainField("names."+decl.database.Name, err)
		}
		plan.Databases = append(plan.Databases, TemplateSetupDatabasePlan{
			Key: decl.database.Name, Database: db, Password: db.Password, RootPassword: db.RootPassword,
		})
	}
	hostnames := make(map[string]bool)
	step := setupWorkloads
	for _, a := range d.apps {
		override := name
		if candidate, ok := names[a.app.Name]; ok {
			if candidate == "" {
				return TemplateSetupConfirmation{}, domain.InvalidField(d.appField(a, "name"), "Enter an App name.")
			}
			override = candidate
		}
		app, err := d.resolveApp(a, project, override, inputs)
		if err == nil {
			app, err = s.apps.prepareNewApp(ctx, app)
		}
		if err == nil {
			err = checkName(app.Name)
		}
		if err != nil {
			var field *domain.FieldError
			if errors.As(err, &field) {
				err = &domain.FieldError{Field: d.appField(a, field.Field), Kind: field.Kind, Msg: field.Msg}
			}
			return TemplateSetupConfirmation{}, err
		}
		for i := range a.volumes {
			a.volumes[i].ID, a.volumes[i].CreatedAt = domain.NewID(), app.CreatedAt
		}
		domains, err := s.planDomains(ctx, a, app, inputs, options, hostnames)
		if err != nil {
			return TemplateSetupConfirmation{}, err
		}
		env, err := a.resolveEnv(inputs, extra[a.app.Name])
		if err != nil {
			return TemplateSetupConfirmation{}, err
		}
		step += len(a.volumes)
		for i := range domains {
			step++
			domains[i].Step = step
		}
		plan.Apps = append(plan.Apps, TemplateSetupAppPlan{Key: a.app.Name, App: app, Volumes: a.volumes,
			DeploymentID: domain.NewID(), Domains: domains, Env: env})
	}
	var recovery []domain.TemplateSetupRecovery
	for i, a := range d.apps {
		for _, setting := range a.settings {
			if setting.Source == "local-random-argon2id-phc" {
				value, hash := generateSetupCredential()
				plan.Apps[i].Env[setting.Name] = hash
				recovery = append(recovery, domain.TemplateSetupRecovery{App: a.app.Name, Name: setting.Name, Value: value})
			}
		}
	}
	r := TemplateSetupRecord{
		ID: id, ProjectID: project, Status: domain.TemplateSetupPending, CreatedAt: plan.Apps[0].App.CreatedAt, Plan: plan,
	}
	defer s.signal() // The request may be cancelled as SQLite commits.
	if err := s.store.CreateTemplateSetup(ctx, r); err != nil {
		return TemplateSetupConfirmation{}, err
	}
	return TemplateSetupConfirmation{TemplateSetup: r.view(), Recovery: recovery}, nil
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
	r.Status, r.Blocker, r.DatabaseBlocker = to, "", ""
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
	defer s.databases.templateStarts.Wait()
	recoverBlocked := true
	for ctx.Err() == nil {
		var err error
		if recoverBlocked {
			err = s.store.ResumeFixedTemplateDatabases(ctx)
			recoverBlocked = err != nil
		}
		var waiting bool
		if err == nil {
			waiting, err = s.runPending(ctx)
		}
		var retry <-chan time.Time
		if waiting {
			retry = time.After(250 * time.Millisecond)
		} else if err != nil {
			retry = time.After(time.Second)
		}
		if err != nil && ctx.Err() == nil {
			s.log.Error("run Template Setups", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-retry:
		}
	}
}

var errTemplateDatabaseStarting = errors.New("waiting for a Template Database to start")

func (s *TemplateSetupService) runPending(ctx context.Context) (waiting bool, failed error) {
	records, err := s.store.PendingTemplateSetups(ctx)
	if err != nil {
		return false, err
	}
	for _, r := range records {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if err := s.apply(ctx, r); errors.Is(err, errTemplateDatabaseStarting) {
			waiting = true
		} else if err != nil {
			failed = errors.Join(failed, fmt.Errorf("Template Setup %s: %w", r.ID, err))
		}
	}
	return waiting, failed
}

func (s *TemplateSetupService) apply(ctx context.Context, r TemplateSetupRecord) error {
	if r.Step < setupWorkloads {
		if err := s.createWorkloads(ctx, r); err != nil {
			return s.block(ctx, r, err, "Couldn't create the resources. Check their App Nodes and names, then resume.")
		}
		r.Step = setupWorkloads
		if len(r.Plan.Databases) == 0 {
			if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending); err != nil {
				return err
			}
		}
	}
	for _, d := range r.Plan.Databases {
		if err := s.databases.ensureTemplateDatabaseStarted(ctx, d.Database.ID); err != nil && !errors.Is(err, domain.ErrNotFound) {
			return s.block(ctx, r, err, fmt.Sprintf("Couldn't start Database %s. Check its App Node, then resume.", d.Database.Name))
		}
	}

	provisioned := r.Plan.provisionedStep()
	if r.Step < provisioned {
		step := setupWorkloads
		for _, a := range r.Plan.Apps {
			app, err := s.apps.apps.GetApp(ctx, a.App.ID)
			if errors.Is(err, domain.ErrNotFound) {
				return s.block(ctx, r, nil, fmt.Sprintf("%s was deleted. Abandon this Setup and start a fresh review.", a.App.Name))
			}
			if err != nil {
				return err
			}
			if app.ProjectID != r.ProjectID || app.NodeID != a.App.NodeID {
				return s.block(ctx, r, nil, fmt.Sprintf("%s was moved. Return it to the accepted Project and App Node before resuming.", a.App.Name))
			}
			for _, volume := range a.Volumes {
				step++
				if err := s.apps.addVolume(ctx, app.ID, volume, r.Step >= step); err != nil {
					return s.block(ctx, r, err, fmt.Sprintf("Couldn't create the Volume for %s. Check its Volumes, then resume.", a.App.Name))
				}
				if r.Step < step {
					r.Step = step
					if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending); err != nil {
						return err
					}
				}
			}
			for _, d := range a.Domains {
				step = d.Step
				if r.Step >= step {
					continue
				}
				if err := s.applyDomain(ctx, app, r, d); err != nil {
					return s.block(ctx, r, err, fmt.Sprintf("Couldn't create %s for %s. Check its Domains, then resume.", d.Hostname, a.App.Name))
				}
				r.Step = step
				if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending); err != nil {
					return err
				}
			}
		}
	}

	for i, a := range r.Plan.Apps {
		step := provisioned + i + 1
		if r.Step >= step {
			continue
		}
		_, err := s.deployer.Get(ctx, a.App.ID, a.DeploymentID)
		if errors.Is(err, domain.ErrNotFound) {
			if ready, err := s.checkTemplateDatabases(ctx, r); !ready || err != nil {
				return err
			}
			if i == 0 {
				// A paused Setup may have lost a provisioned resource before
				// admission. Check the siblings before queueing anything.
				for _, sibling := range r.Plan.Apps[1:] {
					if err := s.deployer.checkTemplateApp(ctx, sibling); err != nil {
						return s.block(ctx, r, err, fmt.Sprintf("Check the resources for %s before resuming.", sibling.App.Name))
					}
				}
			}
			if err := s.deployer.startTemplateDeployment(ctx, a); err != nil {
				return s.block(ctx, r, err, fmt.Sprintf("Couldn't queue the first Deployment for %s. Check the App and try resuming.", a.App.Name))
			}
		} else if err != nil {
			return err
		}
		r.Step = step
		if i == len(r.Plan.Apps)-1 {
			r.Status = domain.TemplateSetupComplete
		}
		if err := s.store.UpdateTemplateSetup(ctx, r, domain.TemplateSetupPending); err != nil {
			return err
		}
	}
	return nil
}

func (s *TemplateSetupService) createWorkloads(ctx context.Context, r TemplateSetupRecord) error {
	if len(r.Plan.Databases) == 0 {
		// App-only batches have a separate checkpoint; the reserved ID survives a restart.
		_, err := s.apps.apps.GetApp(ctx, r.Plan.Apps[0].App.ID)
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	for _, a := range r.Plan.Apps {
		if _, err := s.apps.nodes.SelectAppNode(ctx, a.App.NodeID); err != nil {
			return err
		}
	}
	for _, d := range r.Plan.Databases {
		if _, err := s.apps.nodes.SelectAppNode(ctx, d.Database.NodeID); err != nil {
			return err
		}
	}
	r.Step = setupWorkloads
	return s.store.CreateTemplateWorkloads(ctx, r)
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
