// Package sshstatus reads OpenSSH and manages Pantalan's SSH sign-in restrictions.
package sshstatus

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

type System struct{}

func (System) ReadSSHStatus(ctx context.Context) domain.SSHStatus {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	status := domain.SSHStatus{State: domain.SSHAvailable, Password: domain.SSHUnverified, Root: domain.SSHUnverified}
	j, err := readJournal()
	if err != nil {
		status.Change = &domain.SSHChange{State: domain.SSHChangeRollbackFailed, Reason: "Pantalan could not read the Node's SSH recovery state."}
	} else if j.State != "" {
		status.Change = &j.SSHChange
	}
	ports, owners := listeners(ctx)
	status.Ports = ports
	if ports == nil || len(*ports) == 0 || !standardLaunch(ctx, owners) {
		return status
	}

	config, debug, err := effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-T", "-ddd"))
	if len(owners) == 0 && err != nil && bytes.Contains(debug, []byte("Missing privilege separation directory: /run/sshd")) {
		config, debug, err = effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-G", "-ddd"))
		if err != nil && bytes.Contains(debug, []byte("unknown option -- G")) {
			// OpenSSH 9.2 checks the directory only as root; keep only the
			// capability needed to read the same config and host keys.
			config, debug, err = effective(exec.CommandContext(ctx, "/usr/bin/setpriv",
				"--no-new-privs", "--reuid=nobody", "--regid=nogroup", "--clear-groups",
				"--bounding-set=-all,+dac_read_search", "--inh-caps=-all,+dac_read_search",
				"--ambient-caps=-all,+dac_read_search", "/usr/sbin/sshd", "-T", "-ddd"))
		}
	}
	if err == nil && (len(owners) == 0 || currentConfig(ctx, debug)) {
		status.Password, status.Root = policy(config, debug)
		if managed, err := rootRestriction.present(); err == nil && !hasMatch(debug) && status.Root != domain.SSHUnverified {
			status.RootManaged = &managed
		}
		if managed, err := passwordRestriction.present(); err == nil && status.Password != domain.SSHUnverified {
			status.PasswordManaged = &managed
		}
	}
	return status
}

func properties(ctx context.Context, unit string, names ...string) (map[string]string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property="+strings.Join(names, ","), unit).Output()
	p := make(map[string]string, len(names))
	for line := range strings.Lines(string(out)) {
		if key, val, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
			if prior := p[key]; prior != "" {
				val = prior + " " + val // systemctl may print a Listen= line for each address
			}
			p[key] = val
		}
	}
	return p, err
}

func endpoint(addr string) (string, int) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		// systemd may print a bare port for a wildcard ListenStream.
		host, port = "*", addr
	}
	if host == "::" {
		host = "*" // ss prints a dual-stack IPv6 wildcard as *:port
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return "", 0
	}
	return net.JoinHostPort(host, port), n
}

func listeners(ctx context.Context) (*[]int, map[string]bool) {
	ports, owners, _ := listenerDetails(ctx, false)
	return ports, owners
}

func listenerDetails(ctx context.Context, includeAddresses bool) (*[]int, map[string]bool, []string) {
	out, err := exec.CommandContext(ctx, "/usr/bin/ss", "-Hltnp").Output()
	if err != nil {
		return nil, nil, nil
	}
	socket, err := properties(ctx, "ssh.socket", "ActiveState", "Listen", "Triggers")
	if err != nil {
		return nil, nil, nil
	}
	var systemdEndpoints []string
	if socket["ActiveState"] == "active" && socket["Triggers"] == "ssh.service" {
		fields := strings.Fields(socket["Listen"])
		for i := 1; i < len(fields); i++ {
			if fields[i] == "(Stream)" {
				if addr, port := endpoint(fields[i-1]); port != 0 {
					systemdEndpoints = append(systemdEndpoints, addr)
				}
			}
		}
	}
	ports := []int{}
	var addresses []string
	owners := map[string]bool{}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) < 6 {
			continue
		}
		addr, port := endpoint(fields[3])
		if port == 0 {
			continue
		}
		ssh := false
		for rest := fields[5]; ; {
			_, owner, ok := strings.Cut(rest, `("sshd",pid=`)
			if !ok {
				break
			}
			pid, next, _ := strings.Cut(owner, ",")
			owners[pid] = true
			ssh = true
			rest = next
		}
		ssh = ssh || strings.Contains(fields[5], `("systemd",pid=1,`) && slices.Contains(systemdEndpoints, addr)
		if ssh {
			if includeAddresses {
				addresses = append(addresses, fields[3])
			}
			if !slices.Contains(ports, port) {
				ports = append(ports, port)
			}
		}
	}
	slices.Sort(ports)
	return &ports, owners, addresses
}

func standardLaunch(ctx context.Context, owners map[string]bool) bool {
	p, err := properties(ctx, "ssh.service", "ExecStart", "MainPID", "Environment", "EnvironmentFiles", "PassEnvironment")
	if err != nil || !strings.HasPrefix(p["ExecStart"], `{ path=/usr/sbin/sshd ; argv[]=/usr/sbin/sshd -D $SSHD_OPTS ;`) ||
		p["Environment"] != "" || p["PassEnvironment"] != "" || p["EnvironmentFiles"] != "/etc/default/ssh (ignore_errors=yes)" {
		return false
	}
	// sshd's listener title preserves startup flags. Do not describe the
	// default config as effective for a manually launched or customized sshd.
	for pid := range owners {
		if pid != p["MainPID"] || pid == "0" {
			return false
		}
		cmd, err := os.ReadFile("/proc/" + pid + "/cmdline")
		if err != nil || !bytes.HasPrefix(cmd, []byte("sshd: /usr/sbin/sshd -D [listener]")) {
			return false
		}
	}
	env, err := os.ReadFile("/etc/default/ssh")
	if err != nil {
		return errors.Is(err, os.ErrNotExist)
	}
	for line := range strings.Lines(string(env)) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") && line != "SSHD_OPTS=" && line != `SSHD_OPTS=""` && line != "SSHD_OPTS=''" {
			return false
		}
	}
	return true
}

// sshd -T reads the files on disk. A serving daemon may still be using an
// earlier policy if a file or Include directory changed after it started.
func currentConfig(ctx context.Context, debug []byte) bool {
	out, err := exec.CommandContext(ctx, "/usr/bin/busctl", "get-property", "org.freedesktop.systemd1",
		"/org/freedesktop/systemd1/unit/ssh_2eservice", "org.freedesktop.systemd1.Service", "ExecMainStartTimestamp").Output()
	if err != nil {
		return false
	}
	started, err := strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(string(out), "t ")), 10, 64)
	if err != nil || started <= 0 {
		return false
	}
	for line := range strings.Lines(string(debug)) {
		var path string
		switch {
		case strings.HasPrefix(line, "debug2: load_server_config: filename "):
			path = strings.TrimPrefix(line, "debug2: load_server_config: filename ")
		case strings.HasPrefix(line, "debug2: ") && strings.Contains(line, ": new include "):
			_, path, _ = strings.Cut(line, ": new include ")
			path = filepath.Dir(strings.TrimSpace(path))
		default:
			continue
		}
		info, err := os.Stat(strings.TrimSpace(path))
		if err != nil || info.Sys().(*syscall.Stat_t).Ctim.Nano()/1_000 > started {
			return false
		}
	}
	return true
}

func effective(cmd *exec.Cmd) (config, debug []byte, err error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	config, err = cmd.Output()
	return config, stderr.Bytes(), err
}

// A global dump cannot tell which policy a conditional connection gets.
func hasMatch(debug []byte) bool {
	return bytes.Contains(debug, []byte("debug3: checking match for ")) ||
		bytes.Contains(debug, []byte("debug3: checking syntax for 'Match "))
}

func policy(config, debug []byte) (password, root domain.SSHPolicy) {
	if hasMatch(debug) {
		return domain.SSHConditional, domain.SSHConditional
	}
	options := map[string]string{}
	for line := range strings.Lines(string(config)) {
		if key, val, ok := strings.Cut(strings.TrimSuffix(line, "\n"), " "); ok {
			options[key] = val
		}
	}
	methods := options["authenticationmethods"]
	pass, interactive := options["passwordauthentication"], options["kbdinteractiveauthentication"]
	password, root = domain.SSHUnverified, domain.SSHUnverified
	if methods != "" && (pass == "yes" || pass == "no") && (interactive == "yes" || interactive == "no") {
		password = domain.SSHDisabled
		for _, chain := range strings.Fields(methods) {
			for _, method := range strings.Split(chain, ",") {
				if pass == "yes" && (method == "any" || method == "password") {
					password = domain.SSHAllowed
					if strings.Contains(chain, ",") {
						password = domain.SSHConditional
					}
					break
				}
				if interactive == "yes" && (method == "any" || strings.SplitN(method, ":", 2)[0] == "keyboard-interactive") {
					password = domain.SSHConditional // a PAM conversation may ask for a password
				}
			}
			if password == domain.SSHAllowed {
				break
			}
		}
	}
	restrictedAccounts := options["allowusers"] != "" || options["denyusers"] != "" ||
		options["allowgroups"] != "" || options["denygroups"] != ""
	if password == domain.SSHAllowed && restrictedAccounts {
		password = domain.SSHConditional
	}
	keys := options["pubkeyauthentication"] == "yes" && options["hostbasedauthentication"] == "no" &&
		options["gssapiauthentication"] == "no"
	switch options["permitrootlogin"] {
	case "no":
		return password, domain.SSHDisabled
	case "yes":
		root = domain.SSHAllowed
		if keys && pass == "no" && interactive == "no" {
			root = domain.SSHKeyOnly
		}
	case "prohibit-password", "without-password":
		root = domain.SSHConditional
		if keys {
			root = domain.SSHKeyOnly
		}
	case "forced-commands-only":
		root = domain.SSHConditional
	}
	if root != domain.SSHUnverified && (methods != "any" || restrictedAccounts) {
		root = domain.SSHConditional
	}
	return password, root
}
