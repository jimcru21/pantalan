package sqlite

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestGitImageRetentionRefreshesOnRollbackAndStartsGraceAtEviction(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const node, app, grace = domain.FirstNodeID, "web", 7 * 24 * time.Hour
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	must(s.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}))
	must(s.CreateApp(ctx, domain.App{ID: app, ProjectID: "p", NodeID: node, Name: app, CreatedAt: at}))

	var ids []string
	for i := 1; i <= 6; i++ {
		id := fmt.Sprintf("sha256:%064x", i)
		ids = append(ids, id)
		finished := at.Add(time.Duration(i) * time.Hour)
		status := domain.DeploymentSuperseded
		if i == 6 {
			status = domain.DeploymentLive
		}
		must(s.SaveDeployment(ctx, domain.Deployment{ID: fmt.Sprint(i), AppID: app, NodeID: node,
			BuildType: domain.BuildDockerfile, Status: status, ImageID: id, CreatedAt: finished, FinishedAt: &finished}))
	}
	eviction := at.Add(6 * time.Hour)
	for i, status := range []domain.DeploymentStatus{domain.DeploymentFailed, domain.DeploymentCancelled} {
		finished := eviction.Add(time.Duration(i+1) * time.Hour)
		must(s.SaveDeployment(ctx, domain.Deployment{ID: string(status), AppID: app, NodeID: node,
			BuildType: domain.BuildDockerfile, Status: status, ImageID: fmt.Sprintf("sha256:%064x", i+7),
			CreatedAt: finished, FinishedAt: &finished}))
	}
	wantRetained := func(want []string) {
		t.Helper()
		got, err := s.RetainedLocalImages(ctx, node)
		must(err)
		if len(got) != len(want) || slices.ContainsFunc(want, func(id string) bool { return !got[id] }) {
			t.Fatalf("retained images = %v, want %v", got, want)
		}
	}
	wantRetained(ids[1:])
	for _, offset := range []time.Duration{-time.Nanosecond, 0} {
		now := eviction.Add(grace + offset)
		got, err := s.ObserveUnusedLocalImages(ctx, node, ids, now, now.Add(-grace))
		must(err)
		var want []string
		if offset == 0 {
			want = ids[:1]
		}
		if !slices.Equal(got, want) {
			t.Fatalf("eligible at %v after eviction + grace: %v, want %v", offset, got, want)
		}
	}
	first, err := s.GetDeployment(ctx, "1")
	must(err)
	if first.ImageRetained || !first.RollbackAvailable {
		t.Fatalf("evicted deployment = %+v, want eligible to try without retention", first)
	}

	live, err := s.GetDeployment(ctx, "6")
	must(err)
	live.Status = domain.DeploymentSuperseded
	must(s.SaveDeployment(ctx, live))
	rolledAt := eviction.Add(8 * 24 * time.Hour)
	rollback := domain.Deployment{ID: "rollback", AppID: app, NodeID: node, BuildType: domain.BuildDockerfile,
		Status: domain.DeploymentQueued, RollbackOf: first.ID, CreatedAt: rolledAt}
	must(s.SaveDeployment(ctx, rollback))
	rollback.ImageID, rollback.RegistryImage = first.ImageID, "pantalan/web:1"
	rollback.Status, rollback.FinishedAt = domain.DeploymentLive, &rolledAt
	must(s.SaveDeployment(ctx, rollback))
	wantRetained(append([]string{ids[0]}, ids[2:]...))
	got, err := s.ObserveUnusedLocalImages(ctx, node, ids, rolledAt.Add(grace), rolledAt)
	must(err)
	if !slices.Equal(got, ids[1:2]) {
		t.Fatalf("eligible one grace period after rollback = %v, want newly evicted %s", got, ids[1])
	}

	current, err := s.CurrentDeployments(ctx, app)
	must(err)
	if d := current.Live; d == nil || d.RollbackOf != first.ID || d.ImageID != first.ImageID ||
		d.RegistryImage != rollback.RegistryImage || !d.ImageRetained || !d.RollbackAvailable {
		t.Fatalf("current rollback = %+v", d)
	}

	must(s.MarkLocalImageRemoved(ctx, node, ids[2]))
	history, err := s.ListDeployments(ctx, app)
	must(err)
	for _, d := range history {
		switch d.ID {
		case "1":
			if !d.ImageRetained {
				t.Fatal("original deployment did not regain retention on rollback")
			}
		case "3":
			if d.ImageRetained || !d.RollbackAvailable || d.ImageID != ids[2] {
				t.Fatalf("after known removal: %+v, want retained=false but immutable identity preserved", d)
			}
		}
	}
	must(s.RecordManagedLocalImage(ctx, node, ids[2], ""))
	d, err := s.GetDeployment(ctx, "3")
	must(err)
	if !d.ImageRetained {
		t.Fatal("observing the original image by ID did not restore its retained status")
	}
	tags, err := s.ManagedLocalImageTags(ctx, node, ids[2])
	must(err)
	if len(tags) != 0 {
		t.Fatalf("running by immutable image ID added managed tags: %v", tags)
	}

	const other = "other-node"
	must(s.AddNode(ctx, domain.Node{ID: other, Role: domain.NodeRoleApp, State: domain.NodeReady}, "secret"))
	for _, id := range []string{fmt.Sprintf("sha256:%064x", 0), ids[4]} {
		must(s.SaveDeployment(ctx, domain.Deployment{
			ID: "other-" + id, AppID: app, NodeID: other, BuildType: domain.BuildDockerfile, ImageID: id,
			Status: domain.DeploymentSuperseded, CreatedAt: at, FinishedAt: &at,
		}))
	}
	must(s.SetAppNode(ctx, app, other))
	wantRetained(nil)
	retained, err := s.RetainedLocalImages(ctx, other)
	must(err)
	if len(retained) != 1 || !retained[ids[4]] {
		t.Fatalf("retention on new Node = %v, want only %s, which is in the App's five newest and observed there", retained, ids[4])
	}
}

func TestLatestDeploymentsPicksOneNewestDeploymentPerApp(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	if err := s.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}); err != nil {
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
