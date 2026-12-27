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
	wantRetained := func(node string, want []string) {
		t.Helper()
		got, err := s.RetainedLocalImages(ctx, node)
		must(err)
		if len(got) != len(want) || slices.ContainsFunc(want, func(id string) bool { return !got[id] }) {
			t.Fatalf("retained images = %v, want %v", got, want)
		}
	}
	wantRetained(node, ids[1:])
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
	ranked := append([]string{ids[0]}, ids[2:]...)
	wantRetained(node, ranked)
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
	wantRetained(node, nil)
	wantRetained(other, ranked)

	checkHistory := func(id string, want bool) {
		t.Helper()
		d, err := s.GetDeployment(ctx, id)
		must(err)
		if d.ImageRetained != want || !d.RollbackAvailable {
			t.Fatalf("history for %s on new Node: retained=%t, rollback available=%t; want retained=%t, rollback available=true",
				id, d.ImageRetained, d.RollbackAvailable, want)
		}
	}
	checkHistory("5", true)  // Same-App successful Deployment exists on the new Node.
	checkHistory("3", false) // The image was observed only on the previous Node.
	checkHistory("2", false) // An unranked image.

	failedAt := rolledAt.Add(time.Hour)
	for _, original := range []struct{ deployment, image string }{{"3", ids[2]}, {"2", ids[1]}} {
		must(s.SaveDeployment(ctx, domain.Deployment{
			ID: "failed-" + original.deployment, AppID: app, NodeID: other, BuildType: domain.BuildDockerfile,
			ImageID: original.image, Status: domain.DeploymentFailed, RollbackOf: original.deployment,
			CreatedAt: failedAt, FinishedAt: &failedAt,
		}))
		checkHistory(original.deployment, false)
		must(s.RecordManagedLocalImage(ctx, other, original.image, ""))
	}
	wantRetained(other, ranked)
	checkHistory("3", true)  // Exact image observed by ID during a failed rollback.
	checkHistory("2", false) // A failed rollback cannot promote an unranked image.

	protected, err := s.LocalImageRetained(ctx, other, ids[2])
	must(err)
	if !protected {
		t.Fatal("manual removal policy did not protect the verified ranked image")
	}
	eligible, err := s.ObserveUnusedLocalImages(ctx, other, ids[1:3], failedAt, failedAt)
	must(err)
	if !slices.Equal(eligible, ids[1:2]) {
		t.Fatalf("eligible on new Node = %v, want only unranked image %s", eligible, ids[1])
	}
	must(s.MarkLocalImageRemoved(ctx, other, ids[2]))
	checkHistory("3", false)
}

func TestRememberDeploymentImagePreservesLegacyHistory(t *testing.T) {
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

	const node = domain.FirstNodeID
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	must(s.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}))
	must(s.CreateApp(ctx, domain.App{ID: "web", ProjectID: "p", NodeID: node, Name: "web", CreatedAt: at}))
	for i := 1; i <= 5; i++ {
		created := at.Add(time.Duration(i) * time.Hour)
		must(s.SaveDeployment(ctx, domain.Deployment{ID: fmt.Sprint(i), AppID: "web", NodeID: node,
			BuildType: domain.BuildRailpack, Status: domain.DeploymentSuperseded,
			ImageID: fmt.Sprintf("sha256:%064x", i), CreatedAt: created}))
	}
	legacy := domain.Deployment{
		ID: "legacy", AppID: "web", NodeID: node, ContainerID: "original-container", Commit: "original-commit",
		BuildType: domain.BuildRailpack, Status: domain.DeploymentLive, CreatedAt: at.Add(6 * time.Hour),
	}
	must(s.SaveDeployment(ctx, legacy))
	legacy.Status = domain.DeploymentSuperseded
	must(s.SaveDeployment(ctx, legacy))

	discovered := at.Add(48 * time.Hour)
	imageID := fmt.Sprintf("sha256:%064x", 6)
	must(s.RememberDeploymentImage(ctx, legacy.ID, imageID, discovered))
	must(s.RememberDeploymentImage(ctx, legacy.ID, fmt.Sprintf("sha256:%064x", 7), discovered.Add(time.Hour)))
	got, err := s.GetDeployment(ctx, legacy.ID)
	must(err)
	if got.ImageID != imageID || !got.ImageRetained || got.Status != legacy.Status ||
		got.Commit != legacy.Commit || got.ContainerID != legacy.ContainerID {
		t.Fatalf("remembered legacy Deployment = %+v", got)
	}
	must(s.SaveDeployment(ctx, legacy)) // A stale snapshot must not clear the discovered identity.
	got, err = s.GetDeployment(ctx, legacy.ID)
	must(err)
	if got.ImageID != imageID {
		t.Fatalf("legacy image after stale save = %q, want %q", got.ImageID, imageID)
	}

	evictedID := fmt.Sprintf("sha256:%064x", 1)
	for _, cutoff := range []time.Time{discovered.Add(-time.Nanosecond), discovered} {
		eligible, err := s.ObserveUnusedLocalImages(ctx, node, []string{evictedID}, discovered, cutoff)
		must(err)
		if (len(eligible) != 0) != cutoff.Equal(discovered) {
			t.Fatalf("eligible at %v = %v, want %s eligible only from discovery", cutoff, eligible, evictedID)
		}
	}
}

func TestGitImageRegistryRefsReturnsNewestDistinctSuccessfulSameAppTags(t *testing.T) {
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
	const node = domain.FirstNodeID
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	must(s.CreateProject(ctx, domain.Project{ID: "p", Name: "Project", CreatedAt: at}))
	for _, app := range []string{"web", "other"} {
		must(s.CreateApp(ctx, domain.App{ID: app, ProjectID: "p", NodeID: node, Name: app, CreatedAt: at}))
	}
	imageID, otherID := fmt.Sprintf("sha256:%064x", 1), fmt.Sprintf("sha256:%064x", 2)
	for i, row := range []struct {
		app, image, ref string
		build           domain.BuildType
		status          domain.DeploymentStatus
	}{
		{"web", imageID, "registry/web:z-repeated", domain.BuildDockerfile, domain.DeploymentSuperseded},
		{"web", imageID, "registry/web:a-older", domain.BuildDockerfile, domain.DeploymentSuperseded},
		{"web", imageID, "registry/web:z-repeated", domain.BuildRailpack, domain.DeploymentLive},
		{"web", imageID, "", domain.BuildRailpack, domain.DeploymentSuperseded},
		{"web", imageID, "registry/web:failed", domain.BuildDockerfile, domain.DeploymentFailed},
		{"web", otherID, "registry/web:other-image", domain.BuildDockerfile, domain.DeploymentSuperseded},
		{"other", imageID, "registry/other:other-app", domain.BuildDockerfile, domain.DeploymentSuperseded},
		{"web", imageID, "registry/web:non-git", domain.BuildImage, domain.DeploymentSuperseded},
	} {
		finished := at.Add(time.Duration(i+1) * time.Hour)
		must(s.SaveDeployment(ctx, domain.Deployment{ID: fmt.Sprint(i), AppID: row.app, NodeID: node,
			BuildType: row.build, Status: row.status, ImageID: row.image, RegistryImage: row.ref,
			CreatedAt: at, FinishedAt: &finished}))
	}
	refs, err := s.GitImageRegistryRefs(ctx, "web", imageID)
	must(err)
	if want := []string{"registry/web:z-repeated", "registry/web:a-older"}; !slices.Equal(refs, want) {
		t.Fatalf("registry refs = %v, want %v", refs, want)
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
