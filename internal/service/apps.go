package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// LiveMover moves what an App has live along with an edit: its routes
// when its Domains change, and its container when its network or
// Internal name does. Deployer provides it, since go-live routes the
// Domains and starts the container.
type LiveMover interface {
	// ChangeDomains stores a change to the App's Domains (change), then
	// serves its live Deployment at the Domains it has now.
	ChangeDomains(ctx context.Context, appID string, change func() error) error
	// Reconnect moves the App's live container from before's Project or
	// Internal name to after's, then saves the edit (save).
	Reconnect(ctx context.Context, before, after domain.App, save func() error) error
}

type AppService struct {
	apps     AppRepository
	projects ProjectRepository
	live     LiveMover
	now      func() time.Time
}

func NewAppService(apps AppRepository, projects ProjectRepository, live LiveMover) *AppService {
	return &AppService{apps: apps, projects: projects, live: live, now: time.Now}
}

func (s *AppService) Create(ctx context.Context, app domain.App) (domain.App, error) {
	withDefaults(&app)
	if err := app.Validate(); err != nil {
		return domain.App{}, err
	}
	app.ID = domain.NewID()
	app.CreatedAt = s.now().UTC()
	app.Domains = []domain.Domain{} // added one at a time, once the App exists
	if err := s.apps.CreateApp(ctx, app); err != nil {
		return domain.App{}, fmt.Errorf("create app: %w", err)
	}
	return app, nil
}

// Update replaces the settings of the App with ID id (name, Source,
// build type, port, Dockerfile settings, registry login; the same
// defaults as Create apply; a blank registry password keeps the saved
// one, and a blank username removes both) and returns the App. Its ID,
// creation time, env vars and Domains stay as they are, and no
// Deployment starts: the settings take effect on the next one, but for
// the Project and the Internal name. A new Project or Internal name
// moves the live container at once (see Deployer.Reconnect).
func (s *AppService) Update(ctx context.Context, id string, settings domain.App) (domain.App, error) {
	withDefaults(&settings)
	settings.ID, settings.Env = id, nil
	before, err := s.apps.GetApp(ctx, id)
	if err != nil {
		return domain.App{}, err
	}
	// The password is write-only: a blank one keeps the saved one. A blank
	// username removes both, whatever password is sent.
	if settings.RegistryUsername == "" {
		settings.RegistryPassword = ""
	} else if settings.RegistryPassword == "" {
		settings.RegistryPassword = before.RegistryPassword
	}
	if err := settings.Validate(); err != nil {
		return domain.App{}, err
	}
	if before.ProjectID != settings.ProjectID {
		// Checked before Reconnect, which would make the unknown Project a network.
		if _, err := s.projects.GetProject(ctx, settings.ProjectID); errors.Is(err, domain.ErrNotFound) {
			return domain.App{}, domain.InvalidField("project_id", fmt.Sprintf("no Project has ID %s", settings.ProjectID))
		} else if err != nil {
			return domain.App{}, err
		}
	}
	save := func() error { return s.apps.UpdateApp(ctx, settings) }
	if before.ProjectID != settings.ProjectID || domain.InternalName(before.Name) != domain.InternalName(settings.Name) {
		err = s.live.Reconnect(ctx, before, settings, save)
	} else {
		err = save()
	}
	if err != nil {
		return domain.App{}, fmt.Errorf("update app: %w", err)
	}
	return s.apps.GetApp(ctx, id)
}

// AddDomain adds hostname, lowercased, to the Domains of the App with ID
// appID and returns the App. The App's live Deployment is served there
// at once; with nothing live, its next go-live serves it.
func (s *AppService) AddDomain(ctx context.Context, appID, hostname string) (domain.App, error) {
	d := domain.Domain{Hostname: strings.ToLower(hostname), CreatedAt: s.now().UTC()}
	if err := domain.ValidateHostname(d.Hostname); err != nil {
		return domain.App{}, err
	}
	err := s.live.ChangeDomains(ctx, appID, func() error { return s.apps.AddDomain(ctx, appID, d) })
	if err != nil {
		return domain.App{}, fmt.Errorf("add domain: %w", err)
	}
	return s.apps.GetApp(ctx, appID)
}

// RemoveDomain removes hostname, whatever its case, from the Domains of
// the App with ID appID and returns the App. The hostname stops serving
// at once, and another App may then add it.
func (s *AppService) RemoveDomain(ctx context.Context, appID, hostname string) (domain.App, error) {
	err := s.live.ChangeDomains(ctx, appID, func() error { return s.apps.RemoveDomain(ctx, appID, hostname) })
	if err != nil {
		return domain.App{}, fmt.Errorf("remove domain: %w", err)
	}
	return s.apps.GetApp(ctx, appID)
}

// SetEnv replaces the env vars of the App with ID id. Like an Update, it
// starts no Deployment: the env vars take effect on the next one.
func (s *AppService) SetEnv(ctx context.Context, id string, env map[string]string) error {
	if err := domain.ValidateEnv(env); err != nil {
		return err
	}
	if err := s.apps.SetAppEnv(ctx, id, env); err != nil {
		return fmt.Errorf("set env of app: %w", err)
	}
	return nil
}

// withDefaults fills in what app leaves out, and empties the settings of
// the Source it doesn't have: an Image App keeps no repository, branch or
// Dockerfile settings, and a git App no Image.
func withDefaults(app *domain.App) {
	if app.BuildType == "" {
		app.BuildType = domain.BuildDockerfile
	}
	if app.BuildType == domain.BuildImage {
		app.RepoURL, app.Branch, app.DockerfilePath, app.DockerContext, app.BuildStage = "", "", "", "", ""
		return
	}
	app.Image, app.RegistryUsername, app.RegistryPassword = "", "", ""
	if app.Branch == "" {
		app.Branch = "main"
	}
}

func (s *AppService) Get(ctx context.Context, id string) (domain.App, error) {
	return s.apps.GetApp(ctx, id)
}

func (s *AppService) List(ctx context.Context) ([]domain.App, error) {
	return s.apps.ListApps(ctx)
}

// FindByRepo returns the apps that track branch of repoURL; webhooks use it
// to decide what a push should deploy.
func (s *AppService) FindByRepo(ctx context.Context, repoURL, branch string) ([]domain.App, error) {
	return s.apps.FindAppsByRepo(ctx, repoURL, branch)
}
