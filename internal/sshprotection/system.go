// Package sshprotection owns one Fail2Ban jail, independent of the Node's Firewall.
package sshprotection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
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

type System struct {
	// Listeners reads the live ports and addresses of standard OpenSSH listeners.
	Listeners func(context.Context) (ports []int, addresses []string)
}

func (s System) SSHProtection(ctx context.Context, action domain.SSHProtectionAction, ip netip.Addr) domain.SSHProtection {
	if action != domain.SSHProtectionRead {
		// A lost Dashboard or Node link must not interrupt apt or jail cleanup.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), domain.SSHProtectionTimeout*time.Second)
		defer cancel()
	}
	lock, err := protectionLock(ctx)
	if err != nil {
		return failure(false, "Pantalan couldn't acquire the SSH protection lock.", err)
	}
	defer lock.Close()
	var status domain.SSHProtection
	switch action {
	case domain.SSHProtectionEnable:
		status = s.enable(ctx)
	case domain.SSHProtectionDisable:
		status = s.disable(ctx)
	case domain.SSHProtectionUnban:
		status = s.unbanLegacy(ctx, ip)
	default:
		status = s.status(ctx)
	}
	status.BanSync = true
	if status.ActiveBans != nil {
		detected, err := detections(time.Now(), nil, false)
		if err == nil {
			status.LegacyBans, status.CapturedBans = classifyBans(status.ActiveBans, detected)
		}
	}
	return status
}

func (s System) unbanLegacy(ctx context.Context, ip netip.Addr) domain.SSHProtection {
	detected, err := detections(time.Now(), nil, false)
	if err != nil {
		return failure(false, "Pantalan couldn't read its SSH ban decisions.", err)
	}
	for _, d := range detected {
		if d.IP == ip.Unmap().String() {
			status := s.status(ctx)
			status.Problem = "Lift this shared SSH ban from Bans."
			return status
		}
	}
	return s.unban(ctx, ip)
}

func protectionLock(ctx context.Context) (*os.File, error) {
	lock, err := os.OpenFile("/run/pantalan-ssh-protection.lock", os.O_CREATE|os.O_RDONLY, 0600)
	if err != nil {
		return nil, err
	}
	for ctx.Err() == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) {
			lock.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(25 * time.Millisecond):
		}
	}
	lock.Close()
	return nil, ctx.Err()
}

func (s System) status(ctx context.Context) domain.SSHProtection {
	_, err := os.Stat(jailFile)
	managed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return failure(false, "Pantalan couldn't read its SSH jail configuration.", err)
	}
	if managed && !ownsJail() {
		return problem(false, "Pantalan couldn't verify ownership of its SSH jail.")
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
	bans, err := activeBans(ctx)
	if err != nil {
		return failure(true, "Pantalan couldn't read active SSH bans from its Fail2Ban jail.", err)
	}
	ports, listeners := s.Listeners(ctx)
	if reason := coverageProblem(ctx, ports, listeners); reason != "" {
		current := problem(true, reason)
		current.ActiveBans = bans
		return current
	}
	return domain.SSHProtection{State: domain.SSHProtectionOn, Managed: true, Ports: ports, ActiveBans: bans}
}

func (s System) enable(ctx context.Context) domain.SSHProtection {
	current := s.status(ctx)
	if current.State != domain.SSHProtectionOff {
		return current
	}
	ports, addresses := s.Listeners(ctx)
	if len(ports) == 0 {
		return problem(false, "Pantalan couldn't verify the Node's active OpenSSH listeners.")
	}
	if err := probeJournal(ctx, addresses); err != nil {
		return failure(false, "Pantalan couldn't verify that OpenSSH is writing to the system journal.", err)
	}
	if err := installPackages(ctx); err != nil {
		return failure(false, "Pantalan couldn't install Fail2Ban and its journal and ban tools.", err)
	}
	if current = s.status(ctx); current.State != domain.SSHProtectionOff {
		return current
	}
	if exists, err := hasTable(ctx); err != nil || exists {
		return failure(false, "Pantalan couldn't reserve a separate SSH ban table. Check nftables support and existing rules.", err)
	}
	if err := prepareJail(ctx, ports, addresses); err != nil {
		return failedEnable("Pantalan couldn't start its SSH jail and verify ban enforcement. Check Fail2Ban and nftables on the Node.", err)
	}
	// Recheck live ports and ownership after package installation and jail startup.
	current = s.status(ctx)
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

func (s System) disable(ctx context.Context) domain.SSHProtection {
	if _, err := os.Stat(jailFile); errors.Is(err, os.ErrNotExist) {
		return s.status(ctx)
	}
	if !ownsJail() {
		return problem(false, "Pantalan couldn't verify ownership of its SSH jail.")
	}
	if err := writeSharedRules(ctx, nil, nil); err != nil {
		return failure(true, "Pantalan couldn't remove its shared SSH bans. Try disabling again or check the Node.", err)
	}
	if err := removeJail(ctx); err != nil {
		return failure(true, "Pantalan couldn't completely remove its SSH jail or bans. Try disabling again or check the Node.", err)
	}
	return s.status(ctx)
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
	return commandInput(ctx, nil, path, args...)
}

func commandInput(ctx context.Context, input io.Reader, path string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdin = input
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
