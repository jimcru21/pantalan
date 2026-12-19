package firewall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"syscall"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// TurnOff turns ufw off and keeps its rules.
func (f *Firewall) TurnOff(ctx context.Context) error {
	return f.change(ctx, func(ctx context.Context, fw domain.Firewall) error {
		if fw.State != domain.FirewallOn {
			return nil
		}
		if err := f.UFW.Disable(ctx); err != nil {
			return err
		}
		return f.confirm(ctx, false)
	})
}

// TurnOn waits for ufw, but a dropped request or link cannot stop it after
// it has the lock. Other requests can read the progress and last failure.
func (f *Firewall) TurnOn(ctx context.Context) error {
	return f.change(ctx, func(ctx context.Context, fw domain.Firewall) error {
		if fw.State == domain.FirewallOn {
			return nil
		}
		if err := f.refuse(ctx); err != nil {
			return err
		}
		if err := os.WriteFile(f.turningOnFile(), nil, 0o600); err != nil {
			return err
		}
		if err := f.turnOn(ctx, fw); err != nil {
			return errors.Join(err, f.saveTurnOnError(service.FirewallFailure(err).Error))
		}
		return os.Remove(f.turningOnFile())
	})
}

// turnOn turns ufw on last, once the Required ports and SSH are open: when
// a step before that fails, it stays off.
func (f *Firewall) turnOn(ctx context.Context, fw domain.Firewall) error {
	if fw.State == domain.FirewallNotInstalled {
		if err := f.UFW.Install(ctx); err != nil {
			return fmt.Errorf("install ufw: %w", err)
		}
		var err error
		if fw, err = f.read(ctx); err != nil {
			return err
		}
		if err := f.refuse(ctx); err != nil { // by the settings it came with
			return err
		}
	}
	rules, err := f.rules(ctx)
	if err != nil {
		return err
	}
	for _, p := range fw.RequiredPorts {
		if _, blocker := requiredAccess(rules, p.Port); blocker != "" {
			return blockedRequired(p.Port, blocker)
		}
	}
	for i, p := range fw.RequiredPorts {
		if p.ByRule || slices.ContainsFunc(fw.RequiredPorts[:i], func(earlier domain.RequiredPort) bool { return earlier.Port == p.Port }) {
			continue
		}
		if err := f.UFW.Add(ctx, "allow "+strconv.Itoa(p.Port)+"/tcp", domain.PantalanNote); err != nil {
			return err
		}
	}
	rules, err = f.rules(ctx)
	if err != nil {
		return err
	}
	for _, p := range fw.RequiredPorts {
		if open, blocker := requiredAccess(rules, p.Port); !open {
			if blocker != "" {
				return blockedRequired(p.Port, blocker)
			}
			return fmt.Errorf("%w: ufw didn't open Required port %d/tcp", domain.ErrConflict, p.Port)
		}
	}
	for _, p := range sshToOpen(rules, fw.SSHPorts) {
		if err := f.UFW.Add(ctx, fmt.Sprintf("allow %d/tcp", p), domain.PantalanSSHNote); err != nil {
			return err
		}
	}
	if f.EnvFile != "" {
		if err := manageFirewall(f.EnvFile); err != nil {
			return err
		}
	}
	if err = f.UFW.Enable(ctx); err == nil {
		err = f.confirm(ctx, true)
	}
	if err != nil {
		return errors.Join(err, f.UFW.Disable(ctx)) // it may be on in part
	}
	return nil
}

// confirm fails unless ufw itself says it is on, or off.
func (f *Firewall) confirm(ctx context.Context, on bool) error {
	_, is, err := f.UFW.Status(ctx)
	if err == nil && is != on {
		err = fmt.Errorf("ufw didn't turn %s", map[bool]string{true: "on", false: "off"}[on])
	}
	return err
}

// sshToOpen are those of the SSH ports that none of rules decides on.
func sshToOpen(rules []rule, ports []int) []int {
	return slices.DeleteFunc(slices.Clone(ports), func(p int) bool {
		return slices.ContainsFunc(rules, func(r rule) bool { return r.decidesSSH(p) })
	})
}

// refuse fails with why the Firewall can't be turned on, if it can't.
func (f *Firewall) refuse(ctx context.Context) error {
	backend, _, _ := f.docker(ctx)
	why, err := f.cantTurnOn(ctx, backend)
	if err == nil && why != "" {
		err = fmt.Errorf("%w: the Firewall can't be turned on: %s", domain.ErrConflict, why)
	}
	return err
}

// cantTurnOn is why turning ufw on could break Docker or cut the Node off,
// "" when it couldn't: what the installer leaves ufw off for (stage_reason).
func (f *Firewall) cantTurnOn(ctx context.Context, backend string) (string, error) {
	builtins, err := f.UFW.Default(ctx, "MANAGE_BUILTINS")
	if err != nil {
		return "", err
	}
	ipv6, err := f.UFW.Default(ctx, "IPV6")
	if err != nil {
		return "", err
	}
	switch {
	case builtins == "yes":
		return "MANAGE_BUILTINS=yes in /etc/default/ufw has ufw delete Docker's own firewall rules", nil
	case ipv6 == "no" && f.UFW.GlobalIPv6():
		return "IPV6=no in /etc/default/ufw has ufw block all IPv6, and this Node has a global IPv6 address", nil
	case backend == domain.FirewallNftables || f.UFW.DockerNftables():
		return "Docker uses its nftables firewall backend, which Pantalan doesn't support beside ufw", nil
	}
	return "", nil
}

// turningOnFile is there from when turning on begins until the Firewall is
// on. It is empty until that fails, and then says why.
func (f *Firewall) turningOnFile() string { return f.Lock + ".turning-on" }

// turningOn is whether the Firewall is being turned on now, by any process,
// and otherwise why it failed last, "" if it didn't. What was turning it on
// holds the lock, so when nothing does it died.
func (f *Firewall) turningOn() (now bool, failed string) {
	for range 2 { // it may have ended between the two looks
		why, err := os.ReadFile(f.turningOnFile())
		if err != nil || len(why) > 0 {
			return false, string(why)
		}
		if f.locked() {
			return true, ""
		}
	}
	return false, cutOff
}

const cutOff = "turning it on was cut off before it ended: turn it on again"

// diedTurningOn is whether what was turning the Firewall on last died, asked
// by whoever holds the lock now: its own change must not pass for that.
func (f *Firewall) diedTurningOn() bool {
	why, err := os.ReadFile(f.turningOnFile())
	return err == nil && len(why) == 0
}

func (f *Firewall) saveTurnOnError(why string) error {
	return os.WriteFile(f.turningOnFile(), []byte(why), 0o600)
}

// locked is whether a change is under way.
func (f *Firewall) locked() bool {
	file, err := os.Open(f.Lock)
	if err != nil {
		return false
	}
	defer file.Close()
	return errors.Is(syscall.Flock(int(file.Fd()), syscall.LOCK_SH|syscall.LOCK_NB), syscall.EWOULDBLOCK)
}

var firewallSetting = regexp.MustCompile(`(?m)^PANTALAN_FIREWALL=.*$`)

// manageFirewall has the installer keep the Firewall's rules: it sets
// PANTALAN_FIREWALL to ufw in pantalan.env at path, whatever --no-firewall
// left there. The file is replaced in one go, its owner, mode and other
// lines kept. One without the setting stays as it is: ufw is the default.
func manageFirewall(path string) error {
	before, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	after := firewallSetting.ReplaceAll(before, []byte("PANTALAN_FIREWALL=ufw"))
	if string(after) == string(before) {
		return nil
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	next, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*") // readable by root only until it has its owner
	if err != nil {
		return err
	}
	defer os.Remove(next.Name()) // once renamed, nothing
	owner := fi.Sys().(*syscall.Stat_t)
	_, err = next.Write(after)
	err = errors.Join(err, next.Chown(int(owner.Uid), int(owner.Gid)), next.Chmod(fi.Mode().Perm()), next.Sync(), next.Close())
	if err != nil {
		return err
	}
	return os.Rename(next.Name(), path)
}
