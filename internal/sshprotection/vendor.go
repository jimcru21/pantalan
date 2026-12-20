package sshprotection

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

const vendorUnit = "fail2ban.service"

var jailAdd = regexp.MustCompile(`^\['add', '([\w.-]+)',`)
var jailSet = regexp.MustCompile(`^\['(?:multi-)?set', '([\w.-]+)',`)

func operatorJail(ctx context.Context) (string, error) {
	if _, err := os.Stat("/usr/bin/fail2ban-client"); errors.Is(err, os.ErrNotExist) {
		files, err := os.ReadDir("/etc/fail2ban")
		if len(files) != 0 {
			return "", errors.New("Fail2Ban has existing configuration but no client")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		return "", nil
	} else if err != nil {
		return "", err
	}
	dump, err := command(ctx, "/usr/bin/fail2ban-client", "-d")
	if err != nil {
		return "", err
	}
	props, err := systemctl(ctx, "show", "--property=ActiveState,UnitFileState", vendorUnit)
	if err != nil {
		return "", err
	}
	_, socketErr := os.Stat("/run/fail2ban/fail2ban.sock")
	if socketErr != nil && !errors.Is(socketErr, os.ErrNotExist) {
		return "", socketErr
	}
	stopped := errors.Is(socketErr, os.ErrNotExist) && strings.Contains(props, "ActiveState=inactive\n")
	if stopped {
		sockets, err := command(ctx, "/usr/bin/ss", "-Hlxnp")
		if err != nil {
			return "", err
		}
		for line := range strings.Lines(sockets) {
			if strings.Contains(line, `"fail2ban-server"`) && !strings.Contains(line, socket) {
				return "", errors.New("a Fail2Ban server is listening on an unmanaged socket")
			}
		}
	}
	if stopped && strings.Contains(props, "UnitFileState=disabled\n") {
		// Only ignore the unchanged, stopped vendor default if Pantalan installed it.
		if stock, err := os.ReadFile(vendorFile); err == nil && string(stock) == dump {
			return "", nil
		}
	}
	configured := map[string]bool{}
	for line := range strings.Lines(dump) {
		lower := strings.ToLower(line)
		if m := jailAdd.FindStringSubmatch(line); m != nil {
			configured[m[1]] = true
			if strings.Contains(strings.ToLower(m[1]), "ssh") {
				return m[1], nil
			}
		}
		if m := jailSet.FindStringSubmatch(line); m != nil && strings.Contains(lower, "sshd") {
			return m[1], nil
		}
	}
	if errors.Is(socketErr, os.ErrNotExist) && (stopped || strings.Contains(props, "ActiveState=failed\n")) {
		return "", nil
	}
	live, err := command(ctx, "/usr/bin/fail2ban-client", "status")
	if err != nil {
		return "", err
	}
	_, list, ok := strings.Cut(live, "Jail list:")
	if !ok {
		return "", errors.New("Fail2Ban didn't report its live jails")
	}
	for name := range strings.SplitSeq(list, ",") {
		name = strings.TrimSpace(name)
		if strings.Contains(strings.ToLower(name), "ssh") {
			return name, nil
		}
		if name != "" && !configured[name] {
			return "", errors.New("a live operator jail isn't in the Fail2Ban configuration")
		}
	}
	return "", nil
}

func installPackages(ctx context.Context) error {
	var packages, freshUnits []string
	freshVendor := false
	for _, p := range []struct{ name, path, unit string }{
		{"fail2ban", "/usr/bin/fail2ban-client", vendorUnit},
		{"python3-systemd", "/usr/lib/python3/dist-packages/systemd/journal.py", ""},
		{"nftables", "/usr/sbin/nft", "nftables.service"},
	} {
		if _, err := os.Stat(p.path); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		packages = append(packages, p.name)
		if p.unit == "" {
			continue
		}
		state, err := systemctl(ctx, "show", "--property=LoadState", "--value", p.unit)
		if err != nil || strings.TrimSpace(state) != "not-found" {
			return fmt.Errorf("%s is already managed on this Node", p.unit)
		}
		freshUnits = append(freshUnits, p.unit)
		freshVendor = freshVendor || p.unit == vendorUnit
	}
	if len(packages) == 0 {
		return nil
	}
	if _, err := command(ctx, "/usr/bin/apt-get", "-qq", "update"); err != nil {
		return err
	}
	// Fresh distro packages may start a default SSH jail or load an entire nftables ruleset.
	// A runtime mask prevents either action during packaging without changing existing units.
	var masked []string
	for _, u := range freshUnits {
		if _, err := systemctl(ctx, "mask", "--runtime", u); err != nil {
			return errors.Join(err, restorePackageUnits(masked))
		}
		masked = append(masked, u)
	}
	_, err := command(ctx, "/usr/bin/apt-get", append([]string{
		"-o", "DPkg::Lock::Timeout=15", "-o", "DPkg::Use-Pty=0", "-y", "--no-install-recommends", "install",
	}, packages...)...)
	if err := errors.Join(err, restorePackageUnits(masked)); err != nil {
		return err
	}
	if !freshVendor {
		return nil
	}
	dump, err := command(ctx, "/usr/bin/fail2ban-client", "-d")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(configDir, 0700); err != nil {
		return err
	}
	return os.WriteFile(vendorFile, []byte(dump), 0600)
}

func restorePackageUnits(units []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	var result error
	for _, u := range units {
		// Packages may enable a unit even though they cannot start it while masked.
		// If disable fails, retain the runtime mask and report the failure.
		if _, err := systemctl(ctx, "disable", u); err != nil {
			result = errors.Join(result, err)
			continue
		}
		if _, err := systemctl(ctx, "unmask", "--runtime", u); err != nil {
			result = errors.Join(result, err)
		}
	}
	return result
}
