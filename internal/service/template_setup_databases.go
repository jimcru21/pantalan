package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// TemplateSetupDatabasePlan keeps credentials until the workload transaction
// puts them in the ordinary Database and App records. It is not an API type.
type TemplateSetupDatabasePlan struct {
	Key          string
	Database     domain.Database
	Password     string `json:",omitempty"`
	RootPassword string `json:",omitempty"`
}

func (s *TemplateSetupService) prepareTemplateDatabase(ctx context.Context, d setupDatabaseDeclaration, project string, names, inputs map[string]string) (domain.Database, error) {
	db := d.database
	db.ProjectID, db.NodeID, db.Password = project, inputs[d.node], inputs[d.passwordInput]
	if name, ok := names[db.Name]; ok {
		db.Name = strings.TrimSpace(name)
	}
	if db.NodeID == "" {
		return domain.Database{}, domain.InvalidField("inputs."+d.node, "Choose an App Node.")
	}
	prepared, err := s.databases.prepareNewDatabase(ctx, db)
	var field *domain.FieldError
	if errors.As(err, &field) {
		key := field.Field
		switch key {
		case "name":
			key = "names." + d.database.Name
		case "node_id":
			key = "inputs." + d.node
		case "password":
			key = "inputs." + d.passwordInput
		}
		err = &domain.FieldError{Field: key, Kind: field.Kind, Msg: field.Msg}
	}
	return prepared, err
}

func (d setupDeclaration) databaseTemplateEnv(settings []setupDatabaseSetting, inputs map[string]string) (map[string]string, error) {
	if len(settings) == 0 {
		return nil, nil
	}
	env := make(map[string]string, len(settings))
	for _, setting := range settings {
		input, value := d.inputs[setting.Input], inputs[setting.Input]
		if value == "" {
			if input.Required || inputs[input.RequiredWith] != "" {
				return nil, domain.InvalidField("inputs."+setting.Input, "Enter the declared secret.")
			}
			continue
		}
		if strings.ContainsAny(value, "\r\n") {
			return nil, domain.InvalidField("inputs."+setting.Input, "The secret must be on one line.")
		}
		env[setting.Name] = value
	}
	return env, nil
}

func (s *TemplateSetupService) checkTemplateDatabases(ctx context.Context, r TemplateSetupRecord) (bool, error) {
	waiting := false
	for _, d := range r.Plan.Databases {
		db, err := s.databases.Get(ctx, d.Database.ID)
		if errors.Is(err, domain.ErrNotFound) {
			return false, s.block(ctx, r, nil, fmt.Sprintf("Database %s was deleted. Abandon this Setup and start a fresh review.", d.Database.Name))
		}
		if err != nil {
			return false, err
		}
		switch db.State {
		case domain.DatabaseRunning:
		case domain.DatabaseStarting:
			waiting = true
		default:
			r.DatabaseBlocker = db.ID
			return false, s.block(ctx, r, nil, fmt.Sprintf("Database %s is %s. Get it running, then resume this Setup.", db.Name, db.State))
		}
	}
	if waiting {
		return false, errTemplateDatabaseStarting
	}
	return true, nil
}

func (s *DatabaseService) ensureTemplateDatabaseStarted(ctx context.Context, id string) error {
	s.runs.mu.Lock()
	defer s.runs.mu.Unlock()
	db, err := s.deps.Databases.GetDatabase(ctx, id)
	if err != nil || !db.FirstStartPending {
		return err
	}
	if run, ok := s.runs.m[id]; ok {
		select {
		case <-run.done:
		default:
			return nil
		}
	}
	node, err := s.deps.Nodes.Get(ctx, db.NodeID)
	if err != nil {
		return err
	}
	release, err := s.deps.Turns.DatabaseWork(node)
	if err != nil {
		return err
	}
	s.launchTemplateDatabase(ctx, db, release)
	return nil
}

// Both the Setup worker and startup recovery can reach the durable insert
// before a container exists. Neither replaces a container or erases a volume.
func (s *DatabaseService) launchTemplateDatabase(ctx context.Context, db domain.Database, release func()) {
	s.templateStarts.Add(1)
	s.launch(ctx, db, func() {
		defer s.templateStarts.Done()
		release()
	}, func(ctx context.Context) {
		deadline := s.deps.Now().Add(startTimeout)
		for {
			rt, err := s.runtimeOf(ctx, db)
			if errors.Is(err, ErrNotConnected) && s.deps.Now().Before(deadline) {
				select {
				case <-ctx.Done():
					return
				case <-s.deps.After(healthPoll):
					continue
				}
			}
			if err == nil {
				name := databaseContainerName(db.ID)
				var running bool
				running, err = rt.Running(ctx, name)
				switch {
				case errors.Is(err, domain.ErrNotFound):
					if err = s.prepareDatabaseStart(ctx, rt, db); err == nil {
						s.deps.AdminTools.Changed(ctx, db.ProjectID, db.Engine)
						s.start(ctx, rt, db)
						return
					}
				case err == nil:
					// Docker can start the container just before Pantalan stops, without joining the admin tools bridge yet.
					if running {
						err = rt.SetNetworkAlias(ctx, databasesNetworkName(db.ProjectID), name, domain.InternalName(db.Name))
					}
					if err == nil {
						s.watch(ctx, db)
						return
					}
				}
			}
			s.setState(ctx, db, domain.DatabaseFailed, fmt.Sprintf("prepare the first start: %v", err))
			return
		}
	})
}
