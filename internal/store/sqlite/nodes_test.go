package sqlite

import (
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

func TestDeletingANodeDeletesItsUsageAndNoOtherNodes(t *testing.T) {
	s, err := Open(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, id := range []string{"b1", "b2"} {
		if err := s.AddNode(t.Context(), domain.Node{ID: id, Role: domain.NodeRoleBuild, State: domain.NodeReady}, id+"-secret"); err != nil {
			t.Fatal(err)
		}
	}
	var points []service.UsagePoint
	for _, subject := range []string{"b1", "b1:/", "b2", "b2:/", "node", "node:/"} {
		points = append(points, service.UsagePoint{Subject: subject, At: at})
	}
	if err := s.AddUsagePoints(t.Context(), points); err != nil {
		t.Fatal(err)
	}

	if err := s.DeleteNode(t.Context(), "b1"); err != nil {
		t.Fatal(err)
	}

	for subject, want := range map[string]int{"b1": 0, "b2": 2, "node": 2} {
		got, err := s.ListUsagePoints(t.Context(), subject, at, at.Add(time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != want {
			t.Errorf("Usage points of %s and its disks = %d, want %d", subject, len(got), want)
		}
	}
	if _, err := s.GetNode(t.Context(), "b1"); err == nil {
		t.Error("the deleted Node is still there")
	}
}
