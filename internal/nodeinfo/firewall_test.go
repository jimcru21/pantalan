package nodeinfo

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestFirewallDockerBackendSurvivesAContainerListFailure(t *testing.T) {
	d := fakeDockerd(t, "1.52", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/info"):
			fmt.Fprint(w, `{"FirewallBackend":{"Driver":"nftables"}}`)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			http.Error(w, "can't list containers", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	})
	if backend, containers, err := d.FirewallInfo(t.Context()); backend != "nftables" || len(containers) != 0 || err == nil || !strings.Contains(err.Error(), "/containers/json") {
		t.Errorf("the Firewall got backend %q, containers %+v and error %v; want nftables and the list error", backend, containers, err)
	}
}
