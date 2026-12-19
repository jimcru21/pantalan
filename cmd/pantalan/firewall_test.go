package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/firewall"
)

func TestRequiredPortsRefuseUnverifiableUfwProfiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, c := range []struct{ name, response, want string }{
		{"missing", `echo "ERROR: Could not find profile 'WebProfile'" >&2; exit 1`, `cannot verify ufw profile "WebProfile"`},
		{"unreadable", `echo "Permission denied" >&2; exit 1`, "Permission denied"},
		{"empty", `echo 'Profile: WebProfile'`, `cannot verify ufw profile "WebProfile"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			stub := `#!/bin/sh
case "$*" in
"show added") printf '%s\n' 'ufw deny WebProfile' 'ufw allow 443/tcp' ;;
"app info WebProfile") ` + c.response + ` ;;
*) exit 97 ;;
esac
`
			if err := os.WriteFile(filepath.Join(dir, "ufw"), []byte(stub), 0o700); err != nil {
				t.Fatal(err)
			}
			if c.name == "missing" {
				ports, err := (firewall.System{}).ProfilePorts(t.Context(), "WebProfile")
				if err != nil || len(ports) != 0 {
					t.Errorf("missing profile = %v, %v; want no ports and no error", ports, err)
				}
			}
			got := runCLI(t, t.Context(), nil, "firewall", "required-ports", "443")
			if got.code != 1 || got.stdout != "" || !strings.Contains(got.stderr, c.want) {
				t.Errorf("required-ports = %+v, want a failure naming %q", got, c.want)
			}
		})
	}
}
