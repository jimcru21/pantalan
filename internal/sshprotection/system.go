// Package sshprotection owns one Fail2Ban jail, independent of the Node's Firewall.
package sshprotection

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

const (
	configDir  = "/etc/pantalan-ssh-protection"
	jailFile   = configDir + "/jail.local"
	vendorFile = configDir + "/vendor-defaults"
	unit       = "pantalan-fail2ban.service"
	unitFile   = "/etc/systemd/system/" + unit
	jail       = "pantalan-sshd"
	socket     = "/run/pantalan-fail2ban/fail2ban.sock"
	table      = "pantalan_ssh"
)

type System struct{}

func (System) SSHProtection(ctx context.Context, action domain.SSHProtectionAction, ip netip.Addr) domain.SSHProtection {
	if action != domain.SSHProtectionRead {
		// A lost Dashboard or Node link must not interrupt apt or jail cleanup.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), domain.SSHProtectionTimeout*time.Second)
		defer cancel()
	}
	lock, err := os.OpenFile("/run/pantalan-ssh-protection.lock", os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return problem(false, "Pantalan couldn't read the SSH protection lock.")
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return problem(false, "Another SSH protection request is running. Check this Node again in a moment.")
	}
	switch action {
	case domain.SSHProtectionEnable:
		return enable(ctx)
	case domain.SSHProtectionDisable:
		return disable(ctx)
	case domain.SSHProtectionUnban:
		return unban(ctx, ip)
	default:
		return status(ctx)
	}
}

func status(ctx context.Context) domain.SSHProtection {
	_, err := os.Stat(jailFile)
	managed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return failure(false, "Pantalan couldn't read its SSH jail configuration.", err)
	}
	operator, err := operatorJail(ctx)
	if err != nil {
		return problem(managed, "Pantalan couldn't verify whether another Fail2Ban SSH jail is configured.")
	}
	if operator != "" {
		return domain.SSHProtection{State: domain.SSHProtectionOperator, Managed: managed, Problem: "Fail2Ban jail " + operator + " is managed outside Pantalan."}
	}
	if !managed {
		return domain.SSHProtection{State: domain.SSHProtectionOff}
	}
	ports, _ := sshstatus.StandardListeners(ctx)
	if len(ports) == 0 {
		return problem(true, "Pantalan couldn't verify the Node's active OpenSSH listeners.")
	}
	return verify(ctx, ports)
}

func enable(ctx context.Context) domain.SSHProtection {
	current := status(ctx)
	if current.State != domain.SSHProtectionOff {
		return current
	}
	ports, addresses := sshstatus.StandardListeners(ctx)
	if len(ports) == 0 {
		return problem(false, "Pantalan couldn't verify the Node's active OpenSSH listeners.")
	}
	if err := probeJournal(ctx, addresses); err != nil {
		return failure(false, "Pantalan couldn't verify that OpenSSH is writing to the system journal.", err)
	}
	if err := installPackages(ctx); err != nil {
		return failure(false, "Pantalan couldn't install Fail2Ban and its journal and ban tools.", err)
	}
	if current = status(ctx); current.State != domain.SSHProtectionOff {
		return current
	}
	if exists, err := hasTable(ctx); err != nil || exists {
		return failure(false, "Pantalan couldn't reserve a separate SSH ban table. Check nftables support and existing rules.", err)
	}
	if err := prepareJail(ctx, ports); err != nil {
		return failedEnable("Pantalan couldn't start its SSH jail and verify ban enforcement. Check Fail2Ban and nftables on the Node.", err)
	}
	// Recheck live ports and ownership after package installation and jail startup.
	current = status(ctx)
	if current.State != domain.SSHProtectionOn {
		return failedEnable(current.Problem, nil)
	}
	if _, err := systemctl(ctx, "enable", unit); err != nil {
		return failedEnable("Pantalan couldn't keep its SSH protection enabled after reboot.", err)
	}
	return current
}

func failedEnable(message string, cause error) domain.SSHProtection {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := removeJail(ctx); err != nil {
		return failure(true, message+" Pantalan couldn't completely remove its jail or bans. Disable protection again or check the Node.", errors.Join(cause, err))
	}
	return failure(false, message, cause)
}

func disable(ctx context.Context) domain.SSHProtection {
	if _, err := os.Stat(jailFile); errors.Is(err, os.ErrNotExist) {
		return status(ctx)
	}
	if err := removeJail(ctx); err != nil {
		return failure(true, "Pantalan couldn't completely remove its SSH jail or bans. Try disabling again or check the Node.", err)
	}
	return status(ctx)
}

func problem(managed bool, message string) domain.SSHProtection {
	return domain.SSHProtection{State: domain.SSHProtectionUnverified, Managed: managed, Problem: message}
}

func failure(managed bool, message string, err error) domain.SSHProtection {
	if err != nil {
		slog.Error("SSH brute-force protection", "err", err)
	}
	return problem(managed, message)
}

func command(ctx context.Context, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "DEBIAN_FRONTEND=noninteractive"}
	if path == "/usr/bin/apt-get" {
		// Kill a timed-out apt transaction's children before undoing the temporary unit masks.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("%s %v: %w: %s", path, args, err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

func systemctl(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "/usr/bin/systemctl", args...)
}

func ownClient(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "/usr/bin/fail2ban-client", append([]string{"-c", configDir, "-s", socket}, args...)...)
}
