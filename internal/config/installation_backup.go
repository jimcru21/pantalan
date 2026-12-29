package config

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Only portable Pantalan settings belong in an Installation Backup. Host
// security, arbitrary systemd variables, and local paths do not travel.
var installationSettings = []string{
	"PANTALAN_ADMIN_TOKEN", "PANTALAN_WEBHOOK_SECRET", "PANTALAN_WORKERS", "PANTALAN_PUBLIC_IP",
	"PANTALAN_DASHBOARD_ADDR", "PANTALAN_ADMIN_TOOLS_ADDR", "PANTALAN_PROXY_ADDR", "PANTALAN_PROXY_TLS_ADDR",
}

func InstallationSettings(getenv func(string) string) map[string]string {
	settings := make(map[string]string, len(installationSettings))
	for _, key := range installationSettings {
		if value := getenv(key); value != "" {
			settings[key] = value
		}
	}
	return settings
}

func CheckInstallationSettings(settings map[string]string) error {
	if settings["PANTALAN_ADMIN_TOKEN"] == "" {
		return errors.New("Installation Backup is missing PANTALAN_ADMIN_TOKEN")
	}
	for _, v := range settings {
		if strings.ContainsRune(v, 0) {
			return errors.New("Installation Backup contains an invalid configuration value")
		}
	}
	getenv := func(key string) string { return settings[key] }
	if len(InstallationSettings(getenv)) != len(settings) {
		return errors.New("Installation Backup contains unsupported or empty configuration fields")
	}
	cfg, err := Load(getenv)
	if err != nil {
		// Load's errors may contain the original (operator-supplied) value.
		return errors.New("invalid Installation Backup configuration; check PANTALAN_WORKERS and PANTALAN_PUBLIC_IP")
	}
	for _, item := range []struct{ field, address string }{
		{"PANTALAN_DASHBOARD_ADDR", cfg.DashboardAddr},
		{"PANTALAN_ADMIN_TOOLS_ADDR", cfg.AdminToolsAddr},
		{"PANTALAN_PROXY_ADDR", cfg.ProxyAddr},
		{"PANTALAN_PROXY_TLS_ADDR", cfg.ProxyTLSAddr},
	} {
		_, port, err := net.SplitHostPort(item.address)
		if _, portErr := strconv.ParseUint(port, 10, 16); err != nil || portErr != nil {
			return fmt.Errorf("invalid Installation Backup listener address: %s must include a numeric TCP port from 0 to 65535", item.field)
		}
	}
	return nil
}

// InstalledSettings reads the installer's systemd EnvironmentFile without
// executing shell or expanding variables. It is called under the capture lock.
func InstalledSettings(filename, dataDir string) (map[string]string, error) {
	values, err := ReadInstalledEnvironment(filename)
	if err != nil {
		return nil, err
	}
	getenv := func(key string) string { return values[key] }
	if filepath.Clean(DataDir(getenv)) != filepath.Clean(dataDir) {
		return nil, errors.New("PANTALAN_DATA_DIR must match the installed configuration before taking an Installation Backup")
	}
	return InstallationSettings(getenv), nil
}

// ReadInstalledEnvironment reads the installer's systemd EnvironmentFile.
func ReadInstalledEnvironment(filename string) (map[string]string, error) {
	f, err := os.Open(filename)
	if err != nil {
		return nil, fmt.Errorf("read installed configuration (or use --from-env for a custom service): %w", err)
	}
	defer f.Close()
	data, err := readEnvironmentFile(f)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string)
	err = walkEnvironmentFile(data, func(key, value, _ string) {
		if key != "" {
			values[key] = value
		}
	})
	if err != nil {
		return nil, err
	}
	return values, nil
}

const environmentFileLimit = 64 << 10

func readEnvironmentFile(r io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(r, environmentFileLimit+1))
	if err != nil || len(data) > environmentFileLimit {
		return "", errors.New("cannot read installed configuration or it exceeds the supported size")
	}
	return string(data), nil
}

// walkEnvironmentFile reads both the interpreted assignment and its exact
// bytes, including any continuation lines. It never evaluates expansions.
func walkEnvironmentFile(input string, visit func(key, value, record string)) error {
	for input != "" {
		record := input
		line, rest, _ := strings.Cut(input, "\n")
		trimmed := strings.TrimSpace(line)
		key, _, assignment := strings.Cut(line, "=")
		if !assignment || trimmed == "" || trimmed[0] == '#' || trimmed[0] == ';' {
			input = rest
			visit("", "", record[:len(record)-len(input)])
			continue
		}
		key = strings.TrimSpace(key)
		input = strings.TrimLeft(input[strings.IndexByte(line, '=')+1:], " \t\r")
		var quote byte
		if len(input) > 0 && (input[0] == '\'' || input[0] == '"') {
			quote, input = input[0], input[1:]
		}
		var value strings.Builder
		keep := 0
		i := 0
		for ; i < len(input); i++ {
			ch := input[i]
			switch {
			case ch == '\n' && quote == 0:
				goto endValue
			case quote != 0 && ch == quote:
				quote = 0
			case ch == '\\' && quote != '\'' && i+1 < len(input):
				next := input[i+1]
				if next == '\n' {
					i++
					continue
				}
				if quote == 0 || strings.ContainsRune("\"\\`$", rune(next)) {
					ch = next
					i++
				}
				value.WriteByte(ch)
				keep = value.Len()
			default:
				value.WriteByte(ch)
				if quote != 0 || !strings.ContainsRune(" \t\r", rune(ch)) {
					keep = value.Len()
				}
			}
		}
	endValue:
		if quote != 0 {
			return errors.New("installed configuration contains an unterminated quoted value")
		}
		input = input[min(i+1, len(input)):]
		visit(key, value.String()[:keep], record[:len(record)-len(input)])
	}
	return nil
}
