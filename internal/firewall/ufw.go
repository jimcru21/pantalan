package firewall

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// System is the ufw of the Node this runs on, as root.
type System struct{}

// run runs a command, never through a shell, and returns its stdout. Its
// environment is its own: the root helper's has Pantalan's secrets.
func run(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// C: ufw's answers are read, so they mustn't be translated.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C.UTF-8"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("%s: %w: %s", strings.Join(cmd.Args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// Manager names firewalld, or an nftables ruleset of the operator's, as
// the installer's other_firewall_manager finds them.
func (System) Manager(ctx context.Context) (string, error) {
	if _, err := run(ctx, "systemctl", "is-active", "--quiet", "firewalld.service"); err == nil {
		return "firewalld", nil
	}
	for _, action := range []string{"is-active", "is-enabled"} {
		if _, err := run(ctx, "systemctl", action, "--quiet", "nftables.service"); err == nil {
			if !stockNftables(ctx) {
				return domain.FirewallNftables, nil
			}
			break
		}
	}
	return "", ctx.Err()
}

// stockNftables is whether /etc/nftables.conf is the one the nftables
// package shipped, which accepts everything: Docker CE pulls the package
// in, and it enables the service.
func stockNftables(ctx context.Context) bool {
	conf, err := os.ReadFile("/etc/nftables.conf")
	if err != nil {
		return false
	}
	shipped, _ := run(ctx, "dpkg-query", "-W", "-f=${Conffiles}\n", "nftables")
	sum := md5.Sum(conf) // what dpkg keeps
	return strings.Contains(shipped, " /etc/nftables.conf "+hex.EncodeToString(sum[:]))
}

func (System) Status(ctx context.Context) (installed, on bool, err error) {
	if _, err := exec.LookPath("ufw"); err != nil {
		return false, false, nil
	}
	out, err := run(ctx, "ufw", "status")
	if err != nil {
		return true, false, err
	}
	return true, strings.HasPrefix(out, "Status: active\n"), nil
}

// Default is read where ufw itself reads it: `ufw status verbose` prints
// the default policy only while ufw is on.
func (System) Default(_ context.Context, name string) (string, error) {
	conf, err := os.ReadFile("/etc/default/ufw")
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	value := ""
	for l := range strings.Lines(string(conf)) {
		if v, ok := strings.CutPrefix(l, name+"="); ok {
			value = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	return value, nil
}

// aptWait is how long installing ufw waits for whatever else uses apt, such
// as a Node refresh or the system's own upgrades. The installer waits longer
// than this for the Firewall's lock.
const aptWait = 10 * time.Minute

// Install installs ufw with apt. A package list that can't be updated,
// maybe for another repository's sake, doesn't stop it.
func (System) Install(ctx context.Context) error {
	if err := stayOff("/etc/ufw/ufw.conf"); err != nil {
		return err
	}
	giveUp := time.Now().Add(aptWait)
	update := aptGet(ctx, giveUp, "update", "-q")
	if err := aptGet(ctx, giveUp, "install", "-q", "-y", "--no-install-recommends", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold", "ufw"); err != nil {
		return errors.Join(err, update)
	}
	return nil
}

// stayOff has a ufw that was removed while it was on, and left its settings
// at path, not come back on as it is installed again: SSH isn't open yet.
func stayOff(path string) error {
	conf, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.ReplaceAll(string(conf), "ENABLED=yes", "ENABLED=no")), 0o644)
}

// aptGet runs apt-get, again and again until giveUp while something else
// holds one of apt's locks: its own option to wait doesn't cover update's.
// Its error ends with the last lines apt wrote.
func aptGet(ctx context.Context, giveUp time.Time, args ...string) error {
	for {
		cmd := exec.CommandContext(ctx, "apt-get", args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C.UTF-8", "DEBIAN_FRONTEND=noninteractive"}
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		if !strings.Contains(string(out), "Could not get lock") || time.Now().After(giveUp) {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			return fmt.Errorf("apt-get %s: %w: %s", args[0], err, strings.Join(lines[max(0, len(lines)-3):], " "))
		}
		time.Sleep(2 * time.Second)
	}
}

// Enable forces it, as ufw would ask first.
func (System) Enable(ctx context.Context) error {
	_, err := run(ctx, "ufw", "--force", "enable")
	return err
}

func (System) Disable(ctx context.Context) error {
	_, err := run(ctx, "ufw", "disable")
	return err
}

func (System) GlobalIPv6() bool {
	addrs, _ := net.InterfaceAddrs()
	return slices.ContainsFunc(addrs, func(a net.Addr) bool {
		n, ok := a.(*net.IPNet)
		return ok && n.IP.To4() == nil && n.IP.IsGlobalUnicast()
	})
}

var nftablesBackend = regexp.MustCompile(`"firewall-backend"\s*:\s*"nftables"`)

func (System) DockerNftables() bool {
	conf, _ := os.ReadFile("/etc/docker/daemon.json")
	return nftablesBackend.Match(conf)
}

// Rules are `ufw show added`'s, which prints them while ufw is off too;
// `ufw status` doesn't.
func (System) Rules(ctx context.Context) ([]string, error) {
	out, err := run(ctx, "ufw", "show", "added")
	if err != nil {
		return nil, err
	}
	var rules []string
	for l := range strings.Lines(out) {
		if strings.HasPrefix(l, "ufw ") {
			rules = append(rules, strings.TrimRight(l, "\n"))
		}
	}
	return rules, nil
}

func (s System) Add(ctx context.Context, rule, note string) error {
	return s.Insert(ctx, 0, rule, note)
}

func (System) Insert(ctx context.Context, place int, rule, note string) error {
	args := words(rule)
	if place > 0 {
		args = append([]string{"insert", strconv.Itoa(place)}, args...)
	}
	if note != "" {
		args = append(args, "comment", note)
	}
	_, err := run(ctx, "ufw", args...)
	if err != nil && strings.Contains(err.Error(), "IPv6 support not enabled") {
		return domain.InvalidField("source", "ufw has IPv6 off on this Node (IPV6=no in /etc/default/ufw), so source can't be an IPv6 address")
	}
	return err
}

func (System) Delete(ctx context.Context, rule string) error {
	args := words(rule)
	if args[0] == "route" { // ufw route delete ..., not ufw delete route ...
		args = append([]string{"route", "delete"}, args[1:]...)
	} else {
		args = append([]string{"delete"}, args...)
	}
	_, err := run(ctx, "ufw", args...)
	return err
}

// ProfilePorts are the indented lines under "Port:" or "Ports:" in `ufw
// app info`, or none for a profile ufw no longer has.
func (System) ProfilePorts(ctx context.Context, name string) ([]string, error) {
	out, err := run(ctx, "ufw", "app", "info", name)
	if err != nil {
		if strings.HasSuffix(err.Error(), ": ERROR: Could not find profile '"+name+"'") {
			return nil, nil
		}
		return nil, err
	}
	_, list, _ := strings.Cut(strings.Replace(out, "\nPort:\n", "\nPorts:\n", 1), "\nPorts:\n")
	return strings.Fields(list), nil
}

// SSHPorts are found as the installer finds them (detect_ssh_ports): what
// sshd and ssh.socket listen on, and what sshd's own configuration says. A
// source that can't be asked adds none. sshd -T refuses to run while
// nothing has made /run/sshd; then no sshd runs, and ssh.socket says what
// it listens on for it.
func (System) SSHPorts(ctx context.Context) []int {
	ports := []int{}
	add := func(port string) {
		if n, err := strconv.Atoi(port); err == nil && !slices.Contains(ports, n) {
			ports = append(ports, n)
		}
	}
	addAddr := func(addr string) { add(addr[strings.LastIndex(addr, ":")+1:]) }

	listening, _ := run(ctx, "ss", "-Hltnp")
	for l := range strings.Lines(listening) {
		if f := strings.Fields(l); len(f) > 3 && strings.Contains(l, `("sshd",`) {
			addAddr(f[3])
		}
	}
	if _, err := run(ctx, "systemctl", "is-active", "--quiet", "ssh.socket"); err == nil {
		listens, _ := run(ctx, "systemctl", "show", "--property", "Listen", "--value", "ssh.socket")
		for l := range strings.Lines(listens) {
			if addr, ok := strings.CutSuffix(strings.TrimSpace(l), " (Stream)"); ok {
				addAddr(addr)
			}
		}
	}
	config, _ := run(ctx, "sshd", "-T")
	for l := range strings.Lines(config) {
		if port, ok := strings.CutPrefix(l, "port "); ok {
			add(strings.TrimSpace(port))
		}
	}
	slices.Sort(ports)
	return ports
}
