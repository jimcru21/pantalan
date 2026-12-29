// Command pantalan is the control plane: dashboard, REST API, deploy workers
// and the reverse proxy, all in one process, plus the CLI that operates it.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/build"
	"github.com/pantalan/pantalan/internal/config"
)

// Stdio is the standard streams a command reads from and writes to.
type Stdio struct {
	In       io.Reader
	Out, Err io.Writer
}

// World is the process's outside world: where pantalan reads the Node
// from, and the clocks and timers it runs on. main passes the
// Node's real paths and the real clock; tests point the paths at fixtures
// in a temp dir and take over the timers.
type World struct {
	ProcRoot string // usually /proc
	// CgroupRoot is the cgroup v2 filesystem, usually /sys/fs/cgroup, where
	// the Node sampler reads Pantalan's own cgroup.
	CgroupRoot   string
	DockerSocket string // the Docker Engine API unix socket
	// Statfs reports the Node's disk space; nil means syscall.Statfs.
	Statfs func(path string, buf *syscall.Statfs_t) error
	// SampleTicks makes the Node sampler read /proc; nil means every
	// nodeinfo.SampleInterval. Tests send on it to take a sample now.
	SampleTicks <-chan time.Time
	// EventsBackoff waits out the delay before Docker's event stream
	// reconnects; nil means time.After. Tests see each delay and fire it.
	EventsBackoff func(time.Duration) <-chan time.Time
	// MaintenanceTicks runs the daily maintenance (TLS renewal check,
	// Domains' Certificate expiry check and session pruning); nil means
	// once a day. Tests send on it.
	MaintenanceTicks <-chan time.Time
	// Clock is the time Dashboard sessions and the Docker tab's shared
	// system/df are timed by; nil means time.Now. Tests move it forward
	// instead of waiting.
	Clock func() time.Time
	// WhatsMyIPURL is the outside "what's my IP" service the Public IP
	// falls back to; "" means never ask, so tests stay off the internet.
	WhatsMyIPURL string
	// CloudflareRangesURL is the base URL for the published proxy IP lists;
	// "" disables the fetch so tests stay off the internet.
	CloudflareRangesURL string
	// BuildNodeRegistry is where Pantalan relays the Build Node's registry
	// on this Node's loopback, build.Registry; "" relays none, so tests
	// listen on no fixed port.
	BuildNodeRegistry string
	// installedEnv is the systemd installation's settings; development
	// and custom services without that file use their startup environment.
	installedEnv      string
	lockTokenRotation func() (func(), error)
	checkTokenAccess  func(context.Context, string) error
}

// now is the process's clock.
func (w World) now() time.Time {
	if w.Clock == nil {
		return time.Now()
	}
	return w.Clock()
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	stdio := Stdio{In: os.Stdin, Out: os.Stdout, Err: os.Stderr}
	if filepath.Base(os.Args[0]) == "pantalan-recover" {
		code := offlineRestore(ctx, os.Args[1:], stdio)
		stop()
		os.Exit(code)
	}
	code := run(ctx, os.Args[1:], os.Environ(), stdio, World{
		ProcRoot:            "/proc",
		CgroupRoot:          "/sys/fs/cgroup",
		DockerSocket:        "/var/run/docker.sock",
		Statfs:              syscall.Statfs,
		Clock:               time.Now,
		WhatsMyIPURL:        "https://api.ipify.org",
		CloudflareRangesURL: "https://www.cloudflare.com",
		BuildNodeRegistry:   build.Registry,
		installedEnv:        envFile,
		lockTokenRotation:   lockInstalledTokenRotation,
		checkTokenAccess:    checkInstalledTokenAccess,
	})
	stop()
	os.Exit(code)
}

// run is the whole pantalan command: it takes the arguments after the
// program name, the environment as os.Environ formats it, the standard
// streams and its outside world, and returns the process exit code.
// Cancelling ctx stops a running service.
func run(ctx context.Context, args, env []string, stdio Stdio, world World) int {
	if len(args) == 0 {
		return usage(stdio.Err)
	}
	cmd, ok := commands[args[0]]
	if !ok {
		return usage(stdio.Err)
	}
	inv := invocation{args: args[1:], getenv: lookupIn(env), stdio: stdio, world: world}
	if cmd.opensDataDir {
		if err := becomeDataDirOwner(config.DataDir(inv.getenv)); err != nil {
			fmt.Fprintln(stdio.Err, "pantalan:", err)
			return 1
		}
	}
	return cmd.run(ctx, inv)
}

// commands are the subcommands, by name.
var commands = map[string]command{
	"admin":                    {run: adminCmd},         // opens the data dir itself, except for `create --check`
	"agent":                    {run: agentCmd},         // on an added Node, which has no data dir
	"private-relay":            {run: privateRelayCmd},  // only inside a Project's relay container
	"firewall":                 {run: firewallCmd},      // stays root: it runs ufw (ADR 0021)
	"ssh-protection":           {run: sshProtectionCmd}, // stays root: manages Pantalan's Fail2Ban jail
	"ssh-status":               {run: sshStatusCmd},     // stays root: reads and changes OpenSSH
	"ssh-recover":              {run: sshRecoverCmd},
	"volume-capture":           {run: volumeCaptureCmd}, // the local App Node's root helper
	"serve":                    {opensDataDir: true, run: serveCmd},
	"recovery-boot":            {opensDataDir: true, run: recoveryBootCmd}, // only for systemd restore handoffs
	"tls":                      {opensDataDir: true, run: tlsCmd},
	"installation-backup-keys": {opensDataDir: true, run: installationBackupKeysCmd},
	"installation-backup":      {run: installationBackupCmd},
	"local-recovery":           {run: localRecoveryCmd}, // the installer's root-only Local recovery inventory
	// Stays root: it runs the installer (ADR 0013).
	"upgrade": {run: upgradeCmd},
	"version": {run: versionCmd},
}

type command struct {
	// opensDataDir makes run switch to the data directory owner first when
	// running as root (ADR 0001). Set it on every command that touches
	// $PANTALAN_DATA_DIR. A command that opens it only sometimes calls
	// becomeDataDirOwner itself, just before it does.
	opensDataDir bool
	run          func(context.Context, invocation) int
}

// invocation is what a subcommand gets to work with.
type invocation struct {
	args   []string // after the subcommand's name
	getenv func(string) string
	stdio  Stdio
	world  World
}

// lookupIn turns an os.Environ-style list into an os.Getenv-style lookup.
// A later entry for the same key wins, as it does for a process.
func lookupIn(env []string) func(string) string {
	vars := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			vars[k] = v
		}
	}
	return func(key string) string { return vars[key] }
}

const usageText = `Usage: pantalan <command>

Commands:
  admin     manage the Admin account or rotate the Admin Token
  agent     run the Node agent (what an added Node's systemd unit runs)
  firewall  answer one request about the Firewall (what pantalan-firewall@.service runs)
  ssh-protection  answer one request about SSH brute-force protection
  ssh-status  answer one request about SSH sign-in settings (from systemd)
  ssh-recover restore unconfirmed SSH sign-in settings (from systemd)
  serve     run the Pantalan service (what the systemd unit runs)
  tls       show or replace the Dashboard's TLS certificate
  installation-backup-keys  manage the public recipient for Installation Backups
  installation-backup       create or verify an Installation Backup; manage Verification receipts
  upgrade   run the requested Upgrade (what pantalan-upgrade.service runs)
  version   print the version
  local-recovery            list or validate Local recovery points as root
`

// usage refuses to guess: a bare or mistyped command must never start a
// second control plane, least of all from a stray `sudo pantalan`.
func usage(w io.Writer) int {
	io.WriteString(w, usageText)
	return 2
}
