package publicip_test

import (
	"testing"

	"github.com/pantalan/pantalan/internal/publicip"
)

func TestTheOverrideIsThePublicIP(t *testing.T) {
	if got := publicip.New(publicip.Deps{Override: "203.0.113.10"}).IP(); got != "203.0.113.10" {
		t.Errorf("IP() = %q, want the override 203.0.113.10", got)
	}
}

func TestWithNoOverrideThePublicIPIsUnknown(t *testing.T) {
	if got := publicip.New(publicip.Deps{}).IP(); got != "" {
		t.Errorf("IP() = %q, want \"\" (unknown)", got)
	}
}
