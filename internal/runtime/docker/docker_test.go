package docker

import (
	"errors"
	"os/exec"
	"slices"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestExposedPortsAreTheImagesTCPPortsSorted(t *testing.T) {
	for config, want := range map[string][]int{
		"null":                                   {},
		"{}":                                     {},
		`{"8080/tcp":{}}`:                        {8080},
		`{"443/tcp":{},"80/tcp":{},"53/udp":{}}`: {80, 443},
		`{"3000":{}}`:                            {3000},
	} {
		got, err := exposedPorts(config)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("exposedPorts(%s) = %v, %v; want %v", config, got, err, want)
		}
	}
}

func TestRecoveryInventoryDoesNotTreatPrivateRelaysAsWorkloads(t *testing.T) {
	const project = "project"
	relay := domain.RecoveryContainer{Name: "pantalan-relay-v2-project-endpoint-3000-web"}
	if recoveryWorkload(relay, project, privateRelayLabel+"=") {
		t.Fatal("a Pantalan private relay would block recovery as an unknown workload")
	}
	if !recoveryWorkload(relay, "other-project", privateRelayLabel+"=") {
		t.Fatal("a mismatched relay identity would be silently ignored")
	}
	relay.AppID = "app"
	if !recoveryWorkload(relay, project, privateRelayLabel+"=") {
		t.Fatal("a relay name would hide a conflicting App claim")
	}
}

func TestANetworkDockerHasNoRoomForGetsTheAdviceThenDockersError(t *testing.T) {
	for _, docker := range []string{
		"Error response from daemon: could not find an available, non-overlapping IPv4 address pool among the defaults to assign to the network",
		"Error response from daemon: all predefined address pools have been fully subnetted",
	} {
		got := networkCreateError(errors.New(docker))
		want := "Docker has no room for another network on this Node. Delete a Project you don't use, or widen `default-address-pools` in Docker's settings. " + docker
		if got == nil || got.Error() != want {
			t.Errorf("networkCreateError(%q) = %v, want %q", docker, got, want)
		}
	}
	if got := networkCreateError(errors.New("Error response from daemon: network with name pantalan-x already exists")); got != nil {
		t.Errorf("a network that exists already = %v, want nil", got)
	}
}

// Against the Docker on this machine, when there is one.
func TestANetworkIsEnsuredTwiceAndRemovedTwice(t *testing.T) {
	if exec.Command("docker", "version").Run() != nil {
		t.Skip("no Docker to talk to")
	}
	r, name := New(), "pantalan-test-"+domain.NewID()
	labels := map[string]string{domain.ProjectLabel: "test"}
	for range 2 {
		if err := r.EnsureNetwork(t.Context(), name, labels); err != nil {
			t.Fatalf("EnsureNetwork: %v", err)
		}
	}
	for range 2 {
		if err := r.RemoveNetwork(t.Context(), name); err != nil {
			t.Fatalf("RemoveNetwork: %v", err)
		}
	}
}
