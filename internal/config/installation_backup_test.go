package config_test

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/config"
)

func TestInstalledSettingsPreservePortableValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pantalan.env")
	text := `# installed settings
PANTALAN_DATA_DIR="` + dir + `"
PANTALAN_ADMIN_TOKEN="contains $literal \"quotes\" and spaces "
PANTALAN_WEBHOOK_SECRET='literal\pair
multi line'
PANTALAN_DASHBOARD_ADDR=:9988
PANTALAN_WORKERS=\
3
PANTALAN_FIREWALL=ufw
EXTRA='not portable
PANTALAN_ADMIN_TOKEN=not a setting'
`
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := config.InstalledSettings(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"PANTALAN_ADMIN_TOKEN":    `contains $literal "quotes" and spaces `,
		"PANTALAN_WEBHOOK_SECRET": "literal\\pair\nmulti line",
		"PANTALAN_DASHBOARD_ADDR": ":9988",
		"PANTALAN_WORKERS":        "3",
	}
	if !maps.Equal(settings, want) {
		t.Fatal("portable settings changed value or included host-specific fields")
	}
	if err := config.CheckInstallationSettings(settings); err != nil {
		t.Fatal(err)
	}
	settings["PANTALAN_DASHBOARD_ADDR"] = ":65536"
	if err := config.CheckInstallationSettings(settings); err == nil || !strings.Contains(err.Error(), "PANTALAN_DASHBOARD_ADDR") {
		t.Fatalf("out-of-range Dashboard port was not rejected: %v", err)
	}
	if _, err := config.InstalledSettings(path, filepath.Join(dir, "other")); err == nil {
		t.Fatal("accepted settings for a different installation directory")
	}
}
