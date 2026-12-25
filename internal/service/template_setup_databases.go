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
		return domain.Database{}, domain.InvalidField(domain.TemplateFieldInputs+d.node, "Choose an App Node.")
	}
	prepared, err := s.databases.prepareNewDatabase(ctx, db)
	var field *domain.FieldError
	if errors.As(err, &field) {
		key := field.Field
		switch key {
		case domain.TemplateFieldName:
			key = domain.TemplateFieldNames + d.database.Name
		case domain.TemplateFieldNode:
			key = domain.TemplateFieldInputs + d.node
		case "password":
			key = domain.TemplateFieldInputs + d.passwordInput
		}
		err = &domain.FieldError{Field: key, Kind: field.Kind, Msg: field.Msg}
	}
	return prepared, err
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
				err = s.startTemplateContainer(ctx, rt, db)
				if err == nil {
					s.watch(ctx, db)
					return
				}
			}
			s.setState(ctx, db, domain.DatabaseFailed, fmt.Sprintf("prepare the first start: %v", err))
			return
		}
	})
}

func (s *DatabaseService) startTemplateContainer(ctx context.Context, rt Runtime, db domain.Database) error {
	name := databaseContainerName(db.ID)
	state, err := rt.ContainerStatus(ctx, name)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		if err := s.prepareDatabaseStart(ctx, rt, db); err != nil {
			return err
		}
		s.deps.AdminTools.Changed(ctx, db.ProjectID, db.Engine)
		if err := ensureDatabaseNetworks(ctx, rt, db.ProjectID); err != nil {
			return err
		}
		spec := DatabaseContainer(db)
		// Join separately: a failed join must not remove the recorded container.
		spec.AlsoNetwork = ""
		if _, err := rt.Start(ctx, spec); err != nil {
			return err
		}
	case err != nil:
		return err
	case state == "created":
		if err := rt.Resume(ctx, name); err != nil {
			return err
		}
	case state != "running":
		return nil // Let the health watcher report a stopped container's failure and log.
	}
	return rt.SetNetworkAlias(ctx, databasesNetworkName(db.ProjectID), name, domain.InternalName(db.Name))
}
