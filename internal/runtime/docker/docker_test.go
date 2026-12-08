package docker

import (
	"slices"
	"testing"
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
