package sqlite

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestLatestDeploymentsPicksOneNewestDeploymentPerApp(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := s.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", NodeID: "node", CreatedAt: at}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"web", "api", "idle"} {
		if err := s.CreateApp(ctx, domain.App{ID: id, ProjectID: "p", NodeID: "node", Name: id, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	for _, dep := range []domain.Deployment{
		{ID: "z-older", AppID: "web", CreatedAt: at, Status: domain.DeploymentLive},
		{ID: "b-winner", AppID: "web", CreatedAt: at.Add(time.Second), Status: domain.DeploymentFailed},
		{ID: "only-api", AppID: "api", CreatedAt: at, Status: domain.DeploymentQueued},
	} {
		if err := s.SaveDeployment(ctx, dep); err != nil {
			t.Fatal(err)
		}
	}

	for i := range 499 {
		dep := domain.Deployment{ID: fmt.Sprintf("a-%03d", i), AppID: "web", CreatedAt: at.Add(time.Second), Status: domain.DeploymentQueued}
		if err := s.SaveDeployment(ctx, dep); err != nil {
			t.Fatal(err)
		}
	}

	latest, err := s.LatestDeployments(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for appID, facts := range latest {
		got[appID] = facts.Newest.ID
	}
	want := map[string]string{"web": "b-winner", "api": "only-api"}
	if len(latest) != len(want) || !maps.Equal(got, want) {
		t.Errorf("latest Deployments = %+v, want %v", latest, want)
	}
	if !latest["web"].HasLive || latest["api"].HasLive {
		t.Errorf("live presence: web = %v, api = %v; want live only for web", latest["web"].HasLive, latest["api"].HasLive)
	}
}
