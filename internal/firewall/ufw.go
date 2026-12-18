package firewall

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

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
	if _, err := run(ctx, "systemctl", "is-enabled", "--quiet", "nftables.service"); err == nil && !stockNftables(ctx) {
		return "nftables", nil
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

// DefaultPolicy is read where ufw itself reads it: `ufw status verbose`
// prints it only while ufw is on.
func (System) DefaultPolicy(context.Context) (string, error) {
	const path = "/etc/default/ufw"
	conf, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	policy := ""
	for l := range strings.Lines(string(conf)) {
		if v, ok := strings.CutPrefix(l, "DEFAULT_INPUT_POLICY="); ok {
			policy = strings.ToUpper(strings.Trim(strings.TrimSpace(v), `"'`))
		}
	}
	if policy == "" {
		return "", fmt.Errorf("%s has no DEFAULT_INPUT_POLICY", path)
	}
	return policy, nil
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
// app info`, which fails for a profile that isn't there.
func (System) ProfilePorts(ctx context.Context, name string) ([]string, error) {
	out, err := run(ctx, "ufw", "app", "info", name)
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nil, ctx.Err()
	}
	if err != nil {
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
