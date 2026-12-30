package installtest

// Unit tests of the installer's decisions: deploy/install.sh is sourced
// with its guard set, the probes it asks the host with are replaced by
// stubs, and a decision is called on its own. No container, root or ufw
// needed, so they carry no build tag and run in `make check`.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// hostCommands fail loudly in the decisions' PATH, so a probe a case
// forgot to stub can't reach the real host.
var hostCommands = []string{
	"apt-get", "curl", "docker", "dpkg", "dpkg-query", "id", "install", "ip",
	"journalctl", "mktemp", "ss", "sshd", "systemctl", "ufw", "unshare", "useradd", "usermod",
}

// decisionHost is the host a decision runs against: every probe reports a
// bare Node (nothing installed, listening or running, no terminal) unless
// the case stubs it. The installer's file probes read under HOST_ROOT,
// which the case fills with files.
const decisionHost = `
dpkg_arch() { echo amd64; }
have_tty() { return 1; }
ask() { echo "not stubbed: ask $*" >&2; exit 97; }
pkg_installed() { return 1; }
pkg_version() { echo "not stubbed: pkg_version $*" >&2; exit 97; }
port_holder() { :; }
listening_tcp() { :; }
docker_responds() { return 1; }
docker_has_buildx() { return 1; }
docker_firewall_backend() { :; }
systemctl() {
	case "$*" in
	show-environment) :;;
	"show -p MainPID --value pantalan.service") echo 0;;
	"show pantalan.service "*)
		path_present "$HOST_ROOT$UNIT_FILE" || path_present "$HOST_ROOT$BIN" || return 0
		printf '%s\n' "FragmentPath=$UNIT_FILE" "NeedDaemonReload=no" \
			"EnvironmentFiles=$ENV_FILE (ignore_errors=no)" "ExecStart={ path=$BIN ; argv[]=$BIN serve ; }";;
	*) echo "not stubbed: systemctl $*" >&2; exit 97;;
	esac
}
running_containers() { :; }
unit_active() { return 1; }
unit_enabled() { return 1; }
nftables_conf_is_stock() { return 1; }
ufw_active() { return 1; }
ufw_incoming_policy() { echo deny; }
ufw_show_added() { :; }
global_ipv6() { :; }
ssh_socket_listens() { :; }
sshd_test_config() { :; }
session_ssh_port() { :; }
`

// decisionResult is what a sourced script printed, and its exit status.
type decisionResult struct {
	Stdout, Stderr string
	Code           int
}

func (r decisionResult) Output() string { return r.Stdout + r.Stderr }

// installScript is deploy/install.sh's absolute path.
func installScript(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", "install.sh"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// runSourced runs script in dash after sourcing install.sh on
// decisionHost, with HOST_ROOT a temp dir holding files (path under the
// root → content; content starting with #! is made executable).
func runSourced(t *testing.T, files map[string]string, script string) decisionResult {
	t.Helper()
	dash, err := exec.LookPath("dash")
	if err != nil {
		t.Fatalf("the installer's unit tests need dash, the shell the installer runs under on Debian and Ubuntu: %v", err)
	}
	stubs := t.TempDir()
	for _, name := range hostCommands {
		stub := "#!/bin/sh\necho \"not stubbed: " + name + " $*\" >&2\nexit 97\n"
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	for path, content := range files {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		mode := os.FileMode(0o644)
		if strings.HasPrefix(content, "#!") {
			mode = 0o755
		}
		if err := os.WriteFile(full, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(dash, "-c", `. "$0"
HOST_ROOT=$1
`+decisionHost+script, installScript(t), root)
	cmd.Env = []string{"PATH=" + stubs + ":" + os.Getenv("PATH"), "LC_ALL=C", "PANTALAN_INSTALL_NO_MAIN=1"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	r := decisionResult{}
	if err := cmd.Run(); err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) {
			t.Fatalf("running dash: %v", err)
		}
		r.Code = exit.ExitCode()
	}
	r.Stdout, r.Stderr = stdout.String(), stderr.String()
	if strings.Contains(r.Stderr, "not stubbed: ") {
		t.Fatalf("the decision reached the host:\n%s", r.Stderr)
	}
	return r
}

// assertDecision fails unless r exited with code and its output contains
// every one of want.
func assertDecision(t *testing.T, r decisionResult, code int, want ...string) {
	t.Helper()
	if r.Code != code {
		t.Errorf("exited %d, want %d; output:\n%s", r.Code, code, r.Output())
	}
	for _, w := range want {
		if !strings.Contains(r.Output(), w) {
			t.Errorf("output doesn't mention %q:\n%s", w, r.Output())
		}
	}
}

// assertPrints fails unless r exited 0 having printed exactly want (and a
// newline, when want isn't empty) on stdout.
func assertPrints(t *testing.T, r decisionResult, call, want string) {
	t.Helper()
	if got := strings.TrimSuffix(r.Stdout, "\n"); r.Code != 0 || got != want {
		t.Errorf("%s printed %q and exited %d, want %q; stderr:\n%s", call, got, r.Code, want, r.Stderr)
	}
}

func TestInstallerLocksConfigurationAndBinaryWritesButNotAdminStartup(t *testing.T) {
	r := runSourced(t, map[string]string{
		"in/pantalan": "new binary", "in/railpack": "new railpack",
	}, `
DATA_DIR=$HOST_ROOT/data
CONFIG_DIR=$HOST_ROOT/etc
ENV_FILE=$CONFIG_DIR/pantalan.env
RETAINED_RELEASE=$CONFIG_DIR/uninstalled-release
RECOVERY_BIN=$HOST_ROOT/pantalan-recover
BIN=$HOST_ROOT/pantalan
RAILPACK_BIN=$HOST_ROOT/railpack
NEW_BIN=$HOST_ROOT/in/pantalan
NEW_RAILPACK=$HOST_ROOT/in/railpack
FIREWALL_MODE=off
getent() { :; }
usermod() { :; }
chown() { :; }
install() {
	if [ "$1" = -d ]; then mkdir -p "$8"; return; fi
	if flock -n "$DATA_DIR" true; then die "binary write lacked the installation lock"; fi
	cp "$7" "$8"
}
write_env_file() {
	if flock -n "$DATA_DIR" true; then die "configuration write lacked the installation lock"; fi
	echo "PANTALAN_FIREWALL=off" >"$ENV_FILE"
}
setup_files
flock -n "$DATA_DIR" true || die "installation lock held before Admin startup"
test "$(cat "$BIN")" = "new binary"
`)
	assertDecision(t, r, 0)
}

func TestInstallerRefusesReplacedInstallationDirectory(t *testing.T) {
	r := runSourced(t, map[string]string{
		"data/original": "original installation",
	}, `
DATA_DIR=$HOST_ROOT/data
flock() {
	mv "$DATA_DIR" "$DATA_DIR.old"
	mkdir "$DATA_DIR"
}
lock_installation_state
`)
	assertDecision(t, r, 1, "changed while waiting for its lock")
}

func TestOrdinaryInstallerRefusesRecoveryBeforeSelectingARelease(t *testing.T) {
	r := runSourced(t, map[string]string{
		"data/recovery-mode": "pantalan-recovery-v1\n",
	}, `
DATA_DIR=$HOST_ROOT/data
require_root() { :; }
resolve_version() { echo "not stubbed: resolve_version" >&2; exit 97; }
main --version v99.0.0
`)
	assertDecision(t, r, 1, "Recovery Mode")
}

func TestRestoreInstallerRefusesRetainedStateBeforeDownloading(t *testing.T) {
	for _, path := range []string{"data/pantalan.db", "config/pantalan.env", "bin/pantalan", "unit/pantalan.service"} {
		t.Run(path, func(t *testing.T) {
			r := runSourced(t, map[string]string{path: "existing installation"}, `
DATA_DIR=/data
CONFIG_DIR=/config
FINISHED_FILE=$CONFIG_DIR/installed
BIN=/bin/pantalan
UNIT_FILE=/unit/pantalan.service
DROPIN_DIR=$UNIT_FILE.d
require_root() { :; }
lock_installer() { :; }
check_os() { :; }
check_arch() { :; }
check_systemd() { :; }
check_tools() { :; }
systemctl() { :; }
resolve_version() { echo "not stubbed: resolve_version" >&2; exit 97; }
main --restore missing --recovery-kit missing
`)
			assertDecision(t, r, 1, "requires a clean Node", filepath.Dir(path))
		})
	}
}

func TestRestoreInstallerRejectsOrdinaryInstallAndRemovalFlags(t *testing.T) {
	for _, flags := range []string{"--admin-user admin", "--dashboard-port 1234", "--uninstall", "--purge --yes"} {
		t.Run(flags, func(t *testing.T) {
			r := runSourced(t, nil, "main --restore backup --recovery-kit kit "+flags)
			assertDecision(t, r, 1, "--restore")
		})
	}
	assertDecision(t, runSourced(t, nil, "main --restore backup --recovery-kit kit --force"), 1, "unknown option --force")
}

func TestInstallerDefersV1OnARM64BeforePreparation(t *testing.T) {
	for _, invocation := range []string{
		`main`,
		`main --version v1.1.0`,
		`PANTALAN_AUTOMATIC_UPGRADE=1 main --version v1.0.0`,
		`main --restore backup --recovery-kit kit`,
	} {
		t.Run(invocation, func(t *testing.T) {
			r := runSourced(t, nil, `
DEFAULT_VERSION=v1.0.0
dpkg_arch() { echo arm64; }
require_root() { :; }
lock_installer() { :; }
check_os() { :; }
check_systemd() { :; }
check_tools() { :; }
restore_check_destination() { :; }
compare_installed_version() { exit 97; }
run_release_installer() { exit 97; }
classify_docker() { exit 97; }
`+invocation)
			assertDecision(t, r, 42, "available for amd64 only", "Use the v0.22.0 installer on arm64", "Nothing was changed")
		})
	}
	for _, tag := range []string{"v0.22.0", "v2.0.0"} {
		r := runSourced(t, nil, "dpkg_arch() { echo arm64; }\nOPT_VERSION="+tag+"\nresolve_version")
		assertDecision(t, r, 0)
	}
}

func TestInstallerChecksTheUpgradePathBeforeChangingTheInstallation(t *testing.T) {
	for _, c := range []struct {
		name, from, policy string
		code               int
		bootstrap, receipt bool
		want               []string
	}{
		{
			"unsupported jump", "v0.8.0", "v1.0.0 v0.9.4 v0.9.4", 42, false, false,
			[]string{"v0.8.0", "v1.0.0", "v0.9.4", "Nothing was changed"},
		},
		{
			"no policy", "v0.9.4", "@UPGRADE_PATH@", 42, false, false,
			[]string{"no declared Upgrade policy", "Nothing was changed"},
		},
		{
			"supported direct entry", "v0.9.4", "v1.0.0 v0.9.4 v0.9.4", 0, false, true,
			[]string{"upgrading to v1.0.0"},
		},
		{
			"supported entry with expired receipt", "v0.9.4", "v1.0.0 v0.9.4 v0.9.4", 43, false, false,
			[]string{"more than 24 hours old", "replace the Recovery Kit", "Nothing was changed"},
		},
		{
			"supported bootstrap entry", "v0.8.0", "v0.9.4 v0.9.4 v0.8.0", 0, true, false,
			[]string{"upgrading to v0.9.4"},
		},
		{
			"unsupported bootstrap entry", "v0.7.0", "v0.9.4 v0.9.4 v0.8.0", 42, false, false,
			[]string{"v0.8.0", "Nothing was changed"},
		},
		{
			"same Release repair", "v1.0.0", "v1.0.0 v0.9.4 v0.9.4", 0, false, false,
			[]string{"repairing"},
		},
		{
			"downgrade", "v1.1.0", "v1.0.0 v0.9.4 v0.9.4", 1, false, false,
			[]string{"v1.0.0 is older", "Nothing was changed"},
		},
		{"fresh install", "", "v1.0.0 v0.9.4 v0.9.4", 0, false, false, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			if c.from != "" {
				check := `echo "The capture or verification is more than 24 hours old." >&2; exit 1`
				if c.receipt {
					check = "exit 0"
				}
				files["/usr/local/bin/pantalan"] = "#!/bin/sh\n" +
					`case "$*" in
version) echo ` + c.from + `;;
'installation-backup require-receipt') [ "$PANTALAN_DATA_DIR" = "${0%/usr/local/bin/pantalan}/var/lib/pantalan" ] || exit 99; ` + check + `;;
*) exit 99;;
esac
`
			}
			target, _, _ := strings.Cut(c.policy, " ")
			if target == "@UPGRADE_PATH@" {
				target = "v1.0.0"
			}
			r := runSourced(t, files, `
DEFAULT_VERSION=`+target+`
RELEASE_POLICY='`+c.policy+`'
require_root() { :; }
lock_installer() { :; }
refuse_ordinary_restore() { :; }
mktemp() { echo "$HOST_ROOT"; }
preflight() { echo "installation preflight passed"; TMP_DIR=; exit 0; }
main
`)
			assertDecision(t, r, c.code, c.want...)
			if strings.Contains(r.Output(), "installation preflight passed") != (c.code == 0) {
				t.Error("the installer reached the mutation boundary only for an accepted request")
			}
			if strings.Contains(r.Output(), "supported Upgrade into the bootstrap Release") != c.bootstrap {
				t.Errorf("bootstrap declaration = %q; want %t", r.Output(), c.bootstrap)
			}
		})
	}
}

func TestInstallerRechecksReceiptAfterPreparationBeforeLocalRecoveryCapture(t *testing.T) {
	r := runSourced(t, map[string]string{
		"/etc/pantalan/pantalan.env": "PANTALAN_DASHBOARD_ADDR=:8443\n",
		"/usr/local/bin/pantalan": `#!/bin/sh
case "$*" in
version) echo v0.9.4;;
'local-recovery work-lock') echo pantalan-upgrade-lock-v1;;
'installation-backup require-receipt')
	if [ -e "$0.revoked" ]; then
		echo "The verifier was revoked." >&2
		exit 1
	fi;;
*) exit 99;;
esac
`,
	}, `
DEFAULT_VERSION=v1.0.0
RELEASE_POLICY='v1.0.0 v0.9.4 v0.9.4'
require_root() { :; }
lock_installer() { :; }
refuse_ordinary_restore() { :; }
mktemp() { /usr/bin/mktemp "$@"; }
preflight() { DOCKER_STATE=ok; echo "read-only preflight completed"; }
pkg_installed() { :; }
download_release() { echo "target binary verified"; }
download_railpack() { echo "Railpack verified"; }
collect_inputs() { echo "Admin checked"; }
fetch_prior_checksum() { echo "previous checksum obtained"; }
lock_upgrade_work() { echo "builds, Backups and restores drained"; }
lock_installation_state() { touch "$HOST_ROOT$BIN.revoked"; echo "state lock acquired"; }
capture_recovery_point() { echo "passed the verified download boundary"; }
restore_clean_work() { echo "passed the verified download boundary"; }
start_log() { echo "passed the verified download boundary"; exit 0; }
main
`)
	assertDecision(t, r, 43, "read-only preflight completed", "target binary verified", "Railpack verified", "state lock acquired", "The verifier was revoked", "Nothing was changed")
	if strings.Contains(r.Output(), "passed the verified download boundary") || strings.Contains(r.Output(), "failed during") {
		t.Fatalf("the installer did not defer before capture and mutation:\n%s", r.Output())
	}
}

func TestInstallerLeavesDurableAttemptWhenKilledDuringDownload(t *testing.T) {
	for _, tc := range []struct{ name, version string }{
		{"target binary", "v1.0.0"},
		{"delegated installer", "v1.1.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const policy = "v1.0.0 v0.9.4 v0.9.4\n"
			r := runSourced(t, map[string]string{
				"/upgrade-path":              policy,
				"/SHA256SUMS":                fmt.Sprintf("%x  upgrade-path\n", sha256.Sum256([]byte(policy))),
				"/etc/pantalan/pantalan.env": "PANTALAN_DASHBOARD_ADDR=:8443\n",
				"/usr/local/bin/pantalan": `#!/bin/sh
case "$*" in
version) echo v0.9.4;;
'installation-backup require-receipt') exit 0;;
'local-recovery work-lock') echo pantalan-upgrade-lock-v1;;
*) exit 99;;
esac
`,
			}, `
DEFAULT_VERSION=`+tc.version+`
RELEASE_POLICY='v1.0.0 v0.9.4 v0.9.4'
require_root() { :; }
INSTALLER_LOCK=$HOST_ROOT/installer.lock
refuse_ordinary_restore() { :; }
check_tools() { :; }
mktemp() {
	if [ "$1" = -d ]; then /usr/bin/mktemp -d "$HOST_ROOT/work.XXXXXX"; else /usr/bin/mktemp "$@"; fi
}
preflight() { DOCKER_STATE=ok; }
pkg_installed() { :; }
blocked_download() {
	printf 'marker: %s\n' "$HOST_ROOT$UPGRADE_SUSPENSION.attempt"
	kill -KILL "$$"
}
download_release() { blocked_download; }
fetch() {
	case "$1" in
	*/install.sh) blocked_download;;
	*) cp "$HOST_ROOT/${1##*/}" "$2";;
	esac
}
main --version v1.0.0
`)
			assertDecision(t, r, -1, "v1.0.0")
			_, marker, ok := strings.Cut(strings.TrimSpace(r.Stdout), "marker: ")
			if !ok {
				t.Fatal("installer never reached the download")
			}
			state, err := os.ReadFile(marker)
			if err != nil || !strings.Contains(string(state), "v0.9.4 to v1.0.0 was interrupted") {
				t.Fatalf("durable attempt after SIGKILL: %q, %v", state, err)
			}
			if err := exec.Command("flock", "-n", marker, "true").Run(); err != nil {
				t.Fatalf("interrupted attempt is not available to the next service: %v", err)
			}
		})
	}
}

func TestInstallerRefusesUnverifiedEffectiveDataDirectory(t *testing.T) {
	for _, c := range []struct {
		name, unit, file, problem string
	}{
		{"mount override", "BindPaths=/srv/pantalan:/var/lib/pantalan", "", "mount override"},
		{"extra environment file", "EnvironmentFiles=/srv/other.env (ignore_errors=no)", "", "cannot verify pantalan.service"},
		{"conflicting locations", "Environment=PANTALAN_DATA_DIR=/srv/other", " PANTALAN_DATA_DIR = '/srv/pantalan'\n", "disagree on PANTALAN_DATA_DIR"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSourced(t, map[string]string{
				"bin/systemd-run":               "#!/bin/sh\nprintf '%s\\n' /srv/pantalan\n",
				"etc/pantalan/pantalan.env":     c.file,
				"var/lib/pantalan/pantalan.db":  "old complete tree with otherwise usable evidence",
				"var/lib/pantalan/tls/key.pem":  "previous key",
				"var/lib/pantalan/tls/cert.pem": "previous certificate",
				"srv/pantalan/pantalan.db":      "active installation",
				"usr/local/bin/pantalan": `#!/bin/sh
if [ "$1" = version ]; then echo v0.9.4; else echo "checked the stale tree"; fi
`,
			}, `
VERSION=v1.0.0
RELEASE_POLICY='v1.0.0 v0.9.4 v0.9.4'
PATH="$HOST_ROOT/bin:$PATH"
systemctl() {
	case "$*" in
	show-environment) :;;
	"show pantalan.service "*) printf '%s\n' "FragmentPath=$UNIT_FILE" "NeedDaemonReload=no" \
		"EnvironmentFiles=$ENV_FILE (ignore_errors=no)" "ExecStart={ path=$BIN ; argv[]=$BIN serve ; }" \
		`+fmt.Sprintf("%q", c.unit)+`;;
	*) echo "not stubbed: systemctl $*" >&2; exit 97;;
	esac
}
compare_installed_version
`)
			assertDecision(t, r, 42, c.problem, "Nothing was changed")
			if strings.Contains(r.Output(), "checked the stale tree") {
				t.Fatal("the stale default state was consulted")
			}
		})
	}
}

func TestRetainedInstallationCannotBeUpgradedAsFresh(t *testing.T) {
	for _, c := range []struct {
		version, retained, want string
		code                    int
	}{
		{"v1.0.0", "", "retained installation state has no verified Release", 1},
		{"v1.0.0", "v0.9.4", "Reinstall v0.9.4", 42},
		{"v0.9.4", "v0.9.4", "repairing", 0},
	} {
		files := map[string]string{"var/lib/pantalan/pantalan.db": "retained"}
		if c.retained != "" {
			files["etc/pantalan/uninstalled-release"] = c.retained + "\n"
		}
		r := runSourced(t, files, `
VERSION=`+c.version+`
RELEASE_POLICY='v1.0.0 v0.9.4 v0.9.4'
compare_installed_version`)
		assertDecision(t, r, c.code, c.want)
	}
}

func TestInstallerChecksOrphanedDropInsBeforeFreshFirewallSetup(t *testing.T) {
	for _, c := range []struct {
		name, directive string
		retained        bool
		extraEnv        bool
	}{
		{"fresh Node with a benign drop-in", "RestartSec=10s\n", false, false},
		{"continued Environment with relocated state", "Environment=\\\n  \"PANTALAN_DATA_DIR=/srv/pantalan\"\n", true, false},
		{"alternate EnvironmentFile with relocated state", "EnvironmentFile=/srv/pantalan.env\n", true, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{
				"etc/systemd/system/pantalan.service.d/override.conf": "[Service]\n" + c.directive,
			}
			if c.retained {
				files["srv/pantalan/pantalan.db"] = "retained state"
			}
			if c.extraEnv {
				files["srv/pantalan.env"] = "PANTALAN_DATA_DIR=/srv/pantalan\n"
			}
			r := runSourced(t, files, `
DEFAULT_VERSION=v1.0.0
require_root() { :; }
lock_installer() { :; }
refuse_ordinary_restore() { :; }
mktemp() { mkdir "$HOST_ROOT/tmp"; echo "$HOST_ROOT/tmp"; }
preflight() {
	SSH_PORTS=22
	classify_firewall
	echo "firewall action=$FW_ACTION"
	exit 0
}
main`)
			if c.retained {
				assertDecision(t, r, 1, "retained installation state has no verified Release", "Nothing was changed")
				if strings.Contains(r.Stdout, "firewall action=") {
					t.Fatal("retained installation reached fresh firewall setup")
				}
			} else {
				assertDecision(t, r, 0, "firewall action=enable")
			}
		})
	}
}

func TestInstallerDoesNotRepairWhenAnUpgradeRequestOutlivesItsSource(t *testing.T) {
	r := runSourced(t, map[string]string{
		"/usr/local/bin/pantalan": "#!/bin/sh\necho v1.3.0\n",
	}, `
DEFAULT_VERSION=v1.3.0
RELEASE_POLICY='v1.3.0 v0.9.4 v1.2.0'
PANTALAN_UPGRADE_FROM=v1.2.0
require_root() { :; }
lock_installer() { :; }
refuse_ordinary_restore() { :; }
restore_clean_work() { echo "reached installer mutation"; exit 0; }
main
`)
	assertDecision(t, r, 42, "installed Release changed", "Nothing was changed")
	if strings.Contains(r.Output(), "reached installer mutation") {
		t.Fatal("a stale Upgrade request reached the repair path")
	}
}

func TestExplicitReleaseUsesItsInstallerBeforeChangingTheNode(t *testing.T) {
	source, err := os.ReadFile(installScript(t))
	if err != nil {
		t.Fatal(err)
	}
	const selected = "v1.2.0"
	const olderInstaller = `#!/bin/sh
DEFAULT_VERSION=v1.2.0
printf 'Selected release installer: <%s>\n' "$@"
`
	sum := sha256.Sum256([]byte(olderInstaller))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + selected + "/install.sh":
			fmt.Fprintf(w, "%s", olderInstaller)
		case "/" + selected + "/SHA256SUMS":
			fmt.Fprintf(w, "%x  install.sh\n", sum)
		case "/bad/" + selected + "/install.sh":
			fmt.Fprintf(w, "%s\necho corrupt installer ran\n", olderInstaller)
		case "/bad/" + selected + "/SHA256SUMS":
			fmt.Fprintf(w, "%x  install.sh\n", sum)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stubs := t.TempDir()
	for name, stub := range map[string]string{
		"dpkg":   "#!/bin/sh\necho amd64\n",
		"id":     "#!/bin/sh\necho 0\n",
		"mktemp": "#!/bin/sh\nexec /usr/bin/mktemp -d \"$TEST_ROOT/pantalan-install.XXXXXX\"\n",
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(stub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, builtIn, origin, installed string
		piped                            bool
		want                             string
		code                             int
	}{
		{name: "piped newer installer", builtIn: "v1.3.0", piped: true, want: "Selected release installer: <--admin-user>\nSelected release installer: <Alice>\nSelected release installer: <--version=v1.2.0>\nSelected release installer: <--no-firewall>"},
		{name: "downloaded newer installer", builtIn: "v1.3.0", want: "Selected release installer: <--version=v1.2.0>"},
		{name: "downloaded older installer", builtIn: "v1.1.0", want: "Selected release installer: <--version=v1.2.0>"},
		{name: "matching release doesn't delegate", builtIn: selected, want: "local installer reached preflight", code: 97},
		{name: "unverified installer doesn't run", builtIn: "v1.3.0", origin: "/bad", want: "checksum mismatch for install.sh", code: 1},
		{name: "legacy installer cannot receive a newer-version request", builtIn: "v1.3.0", installed: "v1.0.0", want: "no declared Upgrade policy. Nothing was changed.", code: 42},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			script := strings.Replace(string(source), "@VERSION@", c.builtIn, 1)
			bin := filepath.Join(dir, "pantalan")
			script = strings.Replace(script, "BIN=/usr/local/bin/pantalan\n", "BIN="+bin+"\n", 1)
			if c.installed != "" {
				if err := os.WriteFile(bin, []byte("#!/bin/sh\necho "+c.installed+"\n"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			script = strings.Replace(script, "INSTALLER_LOCK=/run/pantalan-installer.lock", "INSTALLER_LOCK="+filepath.Join(dir, "installer.lock"), 1)
			script = strings.Replace(script, "preflight() {\n", "preflight() {\necho 'local installer reached preflight'; exit 97\n", 1)
			flags := []string{"--admin-user", "Alice", "--version=" + selected, "--no-firewall"}
			args := []string{"-s", "--"}
			if !c.piped {
				path := filepath.Join(dir, "install.sh")
				if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
					t.Fatal(err)
				}
				args = []string{path}
			}
			cmd := exec.Command("dash", append(args, flags...)...)
			cmd.Env = append(os.Environ(), "PATH="+stubs+":"+os.Getenv("PATH"), "TEST_ROOT="+dir, "PANTALAN_RELEASE_BASE_URL="+server.URL+c.origin)
			if c.piped {
				cmd.Stdin = strings.NewReader(script)
			}
			out, err := cmd.CombinedOutput()
			code := 0
			if err != nil {
				var exit *exec.ExitError
				if !errors.As(err, &exit) {
					t.Fatal(err)
				}
				code = exit.ExitCode()
			}
			assertDecision(t, decisionResult{Stdout: string(out), Code: code}, c.code, c.want)
			if c.builtIn != selected && (strings.Contains(string(out), "Selected release installer:") != (c.code == 0) ||
				strings.Contains(string(out), "local installer reached preflight")) {
				t.Errorf("the wrong installer reached execution:\n%s", out)
			}
		})
	}
}

func TestSourcingTheInstallerWithTheGuardSetRunsNothing(t *testing.T) {
	dash, err := exec.LookPath("dash")
	if err != nil {
		t.Fatalf("needs dash: %v", err)
	}
	// With a PATH that has no commands at all, anything sourcing ran
	// besides assignments (the root check's id, the log's mktemp, a
	// download's curl) would fail with "not found".
	cmd := exec.Command(dash, "-c", `. "$0" --admin-user alice && command -v main && command -v parse_args`, installScript(t))
	cmd.Env = []string{"PATH=" + t.TempDir(), "PANTALAN_INSTALL_NO_MAIN=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("sourcing install.sh failed: %v\n%s", err, out)
	}
	if got := string(out); got != "main\nparse_args\n" {
		t.Errorf("sourcing install.sh printed %q, want only the functions it defined", got)
	}
}

// envFile is ENV_FILE under HOST_ROOT.
const envFile = "etc/pantalan/pantalan.env"

// finishedFile marks, under HOST_ROOT, an install that ran to its end.
const finishedFile = "etc/pantalan/installed"

// The stubbed host for the Dashboard port cases: SSH on 22 and 2222, perl
// on 9000, nginx on 8444, and Pantalan itself (an earlier run) on 8443.
const portHolders = `
SSH_PORTS="22 2222"
port_holder() {
	case $1 in
	8443) echo pantalan ;;
	8444) echo nginx ;;
	9000) echo perl ;;
	esac
}
`

func TestEachRefusedDashboardPortSaysWhy(t *testing.T) {
	for _, c := range []struct {
		port, proxy, want string
	}{
		{"1023", "", "port 1023 is below 1024, where system services live"},
		{"80", "", "port 80 is the app proxy's"},
		{"443", "", "port 443 is kept for app HTTPS"},
		{"22", "", "SSH listens on port 22, and the Dashboard can't share it"},
		{"2222", "", "SSH listens on port 2222, and the Dashboard can't share it"},
		{"8081", ":8081", "port 8081 is the app proxy's"},
		{"8444", "", "port 8444 is the Databases' admin tools'"},
		{"80", "0.0.0.0:8081", "port 80 is below 1024, where system services live"},
		{"9000", "", "port 9000 is in use by perl"},
		{"8x443", "", "8x443 isn't a port number"},
		{"0443", "", "0443 isn't a port number"},
		{"123456", "", "123456 isn't a port number"},
		{"", "", " isn't a port number"},
		{"65536", "", "65536 isn't a port number: they go up to 65535"},
		// Usable: free, or Pantalan's own from an earlier run.
		{"65535", "", ""},
		{"9443", "", ""},
		{"8443", "", ""},
	} {
		files := map[string]string{}
		if c.proxy != "" {
			files[envFile] = "PANTALAN_PROXY_ADDR=" + c.proxy + "\n"
		}
		r := runSourced(t, files, portHolders+`dashboard_port_problem "`+c.port+`"`)
		assertPrints(t, r, "dashboard_port_problem "+c.port+" with the proxy on "+c.proxy, c.want)
	}
}

func TestNextDashboardPortSkipsEveryRefusedPort(t *testing.T) {
	for _, c := range []struct{ after, want string }{
		{"8443", "8446"}, // 8444 is nginx's, 8445 SSH's
		{"2221", "2223"},
		{"65535", ""},
	} {
		r := runSourced(t, nil, portHolders+`SSH_PORTS="$SSH_PORTS 8445"; next_dashboard_port `+c.after)
		assertPrints(t, r, "next_dashboard_port "+c.after, c.want)
	}
}

func TestTheDashboardPortComesFromTheFlagTheEnvFileOrTheDefault(t *testing.T) {
	for _, c := range []struct {
		name  string
		flag  string
		env   string // PANTALAN_DASHBOARD_ADDR
		taken string // a port perl holds
		code  int
		want  []string
	}{
		{name: "default", code: 0, want: []string{"DASHBOARD_PORT=8443"}},
		{name: "flag", flag: "9443", code: 0, want: []string{"DASHBOARD_PORT=9443"}},
		{name: "env file", env: ":9443", code: 0, want: []string{"DASHBOARD_PORT=9443"}},
		{name: "flag agreeing with the env file", flag: "9443", env: ":9443", code: 0, want: []string{"DASHBOARD_PORT=9443"}},
		{name: "refused flag", flag: "443", code: 1, want: []string{
			"--dashboard-port 443: port 443 is kept for app HTTPS. Choose another port.",
		}},
		{name: "flag disagreeing with the env file", flag: "8443", env: ":9443", code: 1, want: []string{
			"--dashboard-port 8443 disagrees with PANTALAN_DASHBOARD_ADDR=:9443 in /etc/pantalan/pantalan.env",
			"Nothing was changed.",
		}},
		{name: "env file port taken", env: ":9000", taken: "9000", code: 1, want: []string{
			"PANTALAN_DASHBOARD_ADDR=:9000 in /etc/pantalan/pantalan.env: port 9000 is in use by perl. Free the port, or edit /etc/pantalan/pantalan.env",
		}},
		{name: "default taken with no terminal", taken: "8443", code: 1, want: []string{
			"port 8443 is in use by perl, and it's the Dashboard's default port. Choose another with --dashboard-port N, e.g. --dashboard-port 8445",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			if c.env != "" {
				files[envFile] = "PANTALAN_DASHBOARD_ADDR=" + c.env + "\n"
			}
			r := runSourced(t, files, `
				SSH_PORTS=22
				port_holder() { [ "$1" != "`+c.taken+`" ] || echo perl; }
				OPT_DASHBOARD_PORT=`+c.flag+`
				resolve_dashboard_port
				echo "DASHBOARD_PORT=$DASHBOARD_PORT"`)
			assertDecision(t, r, c.code, c.want...)
		})
	}
}

func TestTheInstalledVersionMakesARunAnUpgradeARepairOrARefusal(t *testing.T) {
	const bin = "usr/local/bin/pantalan"
	reports := func(v string) map[string]string {
		return map[string]string{bin: "#!/bin/sh\nif [ \"$1\" = version ]; then echo " + v + "; fi\n"}
	}
	for _, c := range []struct {
		name     string
		files    map[string]string
		code     int
		want     []string
		upgraded string
	}{
		{name: "nothing installed", code: 0},
		{name: "a drop-in prepared before first install", files: map[string]string{
			"etc/systemd/system/pantalan.service.d/override.conf": "[Service]\nRestartSec=10s\n",
		}, code: 0},
		{name: "a drop-in pointing to retained relocated state", files: map[string]string{
			"etc/systemd/system/pantalan.service.d/override.conf": "[Service]\nEnvironment=PANTALAN_DATA_DIR=/srv/pantalan\n",
			"srv/pantalan/pantalan.db":                            "retained",
		}, code: 1, want: []string{"retained installation state has no verified Release"}},
		{name: "same version", files: reports("v1.2.0"), code: 0, want: []string{
			"Pantalan v1.2.0 is installed: repairing anything missing.",
		}},
		{name: "upgrade", files: reports("v1.1.9"), code: 0, upgraded: "v1.1.9", want: []string{
			"Pantalan v1.1.9 is installed: upgrading to v1.2.0.",
		}},
		{name: "upgrade by version, not by string", files: reports("v0.10.3"), code: 0, upgraded: "v0.10.3", want: []string{
			"upgrading to v1.2.0",
		}},
		{name: "a development build", files: reports("dev"), code: 1, want: []string{
			"the installed /usr/local/bin/pantalan reports dev, not a Release version",
		}},
		{name: "a pre-release", files: reports("v1.3.0-rc.1"), code: 1, want: []string{
			"reports v1.3.0-rc.1, not a Release version",
		}},
		{name: "a binary that fails to run", files: map[string]string{bin: "#!/bin/sh\nexit 2\n"}, code: 1, want: []string{
			"reports nothing: it fails to run, not a Release version",
		}},
		{name: "a missing binary with the service still installed", files: map[string]string{"etc/systemd/system/pantalan.service": "[Service]"}, code: 1, want: []string{
			"the binary is missing or not executable", "Nothing was changed",
		}},
		{name: "downgrade", files: reports("v1.10.0"), code: 1, want: []string{
			"Pantalan v1.10.0 is installed, and v1.2.0 is older. Nothing was changed.",
			"pantalan-recover list",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSourced(t, c.files, `
				VERSION=v1.2.0
				RELEASE_POLICY='v1.2.0 v0.10.3 v1.1.9 v0.10.3'
				check_upgrade_receipt() { :; }
				compare_installed_version
				echo "UPGRADED_FROM=$UPGRADED_FROM"`)
			assertDecision(t, r, c.code, c.want...)
			if c.code == 0 && !strings.Contains(r.Stdout, "UPGRADED_FROM="+c.upgraded+"\n") {
				t.Errorf("UPGRADED_FROM isn't %q:\n%s", c.upgraded, r.Stdout)
			}
		})
	}
}

func TestOnlyAnAnsweringDockerCE28OrNewerIsUsedAsItIs(t *testing.T) {
	const (
		ce28 = "5:28.1.1-1~debian.12~bookworm"
		ce27 = "5:27.5.1-1~debian.12~bookworm"
	)
	for _, c := range []struct {
		name     string
		pkg      string // the one Docker package installed, at version
		version  string
		responds bool
		noBuildx bool // Docker's buildx plugin is missing
		files    map[string]string
		code     int
		want     []string
	}{
		{name: "no Docker", code: 0, want: []string{
			"Docker: not installed; Docker CE will be installed from Docker's apt repository.", "DOCKER_STATE=missing",
		}},
		{name: "acceptable docker-ce", pkg: "docker-ce", version: ce28, responds: true, code: 0, want: []string{
			"Docker: docker-ce " + ce28 + " is installed and running; using it as it is.", "DOCKER_STATE=ok",
		}},
		{name: "docker-ce without an epoch", pkg: "docker-ce", version: "29.0.0-1~ubuntu.24.04~noble", responds: true, code: 0, want: []string{
			"DOCKER_STATE=ok",
		}},
		{name: "docker-ce without buildx", pkg: "docker-ce", version: ce28, responds: true, noBuildx: true, code: 1, want: []string{
			"Docker's buildx plugin is missing: install docker-buildx-plugin, then run this again",
		}},
		{name: "docker-ce too old", pkg: "docker-ce", version: ce27, responds: true, code: 1, want: []string{
			"docker-ce " + ce27 + " is installed, and Pantalan needs 28 or newer. Pantalan never upgrades an existing Docker",
			"https://docs.docker.com/engine/install/debian/",
		}},
		{name: "docker-ce whose daemon doesn't answer", pkg: "docker-ce", version: ce28, code: 1, want: []string{
			"docker-ce " + ce28 + " is installed but the Docker daemon doesn't answer. Check `systemctl status docker`",
		}},
		{name: "docker-ce of no version", pkg: "docker-ce", version: "", code: 1, want: []string{
			"can't tell which docker-ce  is",
		}},
		{name: "docker.io", pkg: "docker.io", responds: true, code: 1, want: []string{
			"docker.io is installed. Pantalan needs Docker CE from Docker's apt repository (28 or newer) and never removes a Docker for you.",
		}},
		{name: "podman-docker", pkg: "podman-docker", code: 1, want: []string{"podman-docker is installed."}},
		{name: "docker-engine", pkg: "docker-engine", code: 1, want: []string{"docker-engine is installed."}},
		{name: "snap", files: map[string]string{"snap/bin/docker": "#!/bin/sh\n"}, code: 1, want: []string{
			"a Docker that isn't Docker CE from Docker's apt repository is installed (snap, or installed by hand)",
		}},
		{name: "installed by hand", responds: true, code: 1, want: []string{
			"a Docker that isn't Docker CE from Docker's apt repository is installed",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			responds, buildx := "return 1", "return 0"
			if c.responds {
				responds = "return 0"
			}
			if c.noBuildx {
				buildx = "return 1"
			}
			r := runSourced(t, c.files, `
				OS_ID=debian
				pkg_installed() { [ "$1" = "`+c.pkg+`" ]; }
				pkg_version() { printf '%s\n' "`+c.version+`"; }
				docker_responds() { `+responds+`; }
				docker_has_buildx() { `+buildx+`; }
				classify_docker
				echo "DOCKER_STATE=$DOCKER_STATE"`)
			assertDecision(t, r, c.code, c.want...)
		})
	}
}

// A Node Pantalan adds must have its Node's architecture, which is checked
// before its Docker is looked at, let alone installed.
func TestANodeOfAnotherArchitectureIsRefusedBeforeItsDocker(t *testing.T) {
	r := runSourced(t, map[string]string{"etc/os-release": "ID=debian\nVERSION_ID=\"12\"\n"}, `
		dpkg_arch() { echo amd64; }
		pkg_installed() { echo "not stubbed: pkg_installed $*" >&2; exit 97; }
		prepare_node arm64`)
	assertDecision(t, r, 1, "pantalan-install: this server is amd64, and Pantalan's Node is arm64: a Node Pantalan adds must have the same architecture.")
}

// An App Node's proxy needs ports 80 and 443, and its Apps must keep
// running through Docker's upgrades: its setup stops, before its Docker is
// looked at, while either port is in use or its own daemon.json turns
// live-restore off. A Build Node needs neither.
func TestAnAppNodeIsRefusedBeforeItsDockerWhileItsPortsAreInUseOrLiveRestoreIsOff(t *testing.T) {
	const docker = "Docker looked at"
	for _, c := range []struct {
		name, role, stubs, daemonJSON string
		code                          int
		want                          string
	}{
		{name: "free", role: "app", want: docker},
		{
			name: "port 80 in use", role: "app", stubs: `port_holder() { [ "$1" != 80 ] || echo nginx; }`, code: 1,
			want: "pantalan-install: port 80 is in use by nginx, and an App Node's proxy needs it",
		},
		{
			name: "port 443 in use", role: "app", stubs: `port_holder() { [ "$1" != 443 ] || echo caddy; }`, code: 1,
			want: "pantalan-install: port 443 is in use by caddy, and an App Node's proxy needs it",
		},
		{name: "port 80 held by Pantalan's Node agent", role: "app", stubs: `port_holder() { [ "$1" != 80 ] || echo pantalan; }`, want: docker},
		{name: "a daemon.json without live-restore", role: "app", daemonJSON: "{\"log-driver\": \"local\"}\n", want: docker},
		{
			name: "a daemon.json turning live-restore off", role: "app", daemonJSON: "{\"live-restore\":false}\n", code: 1,
			want: "pantalan-install: /etc/docker/daemon.json turns live-restore off",
		},
		{name: "a daemon.json with live-restore", role: "app", daemonJSON: "{\n  \"live-restore\" : true\n}\n", want: docker},
		{name: "a Build Node", role: "build", stubs: `port_holder() { echo nginx; }`, daemonJSON: "{}\n", want: docker},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"etc/os-release": "ID=debian\nVERSION_ID=\"12\"\n", "run/systemd/system/.keep": ""}
			if c.daemonJSON != "" {
				files["etc/docker/daemon.json"] = c.daemonJSON
			}
			r := runSourced(t, files, `
				dpkg_arch() { echo amd64; }
				classify_docker() { echo "`+docker+`"; exit 0; }
				`+c.stubs+`
				prepare_node amd64 `+c.role)
			assertDecision(t, r, c.code, c.want)
			if c.code != 0 && strings.Contains(r.Output(), docker) {
				t.Errorf("the refused App Node's Docker was looked at:\n%s", r.Output())
			}
		})
	}
}

// An App Node's Docker gets live-restore turned on in its daemon.json,
// made when it has none, and Docker reloads it; one that turns it on
// already is left as it is.
func TestAnAppNodesDockerGetsLiveRestoreTurnedOn(t *testing.T) {
	const stubs = `
		TMP_DIR=$HOST_ROOT LOG_FILE=/dev/null
		systemctl() { echo "systemctl $*" >>"$HOST_ROOT/ran"; }
		turn_on_live_restore
		cat "$HOST_ROOT/etc/docker/daemon.json"
		cat "$HOST_ROOT/ran" 2>/dev/null || :`
	r := runSourced(t, nil, stubs)
	assertDecision(t, r, 0, "\"live-restore\": true", "systemctl reload docker.service")

	r = runSourced(t, map[string]string{"etc/docker/daemon.json": "{\"live-restore\": true, \"log-driver\": \"local\"}\n"}, stubs)
	if r.Code != 0 || r.Stdout != "{\"live-restore\": true, \"log-driver\": \"local\"}\n" {
		t.Errorf("with a daemon.json of its own: exit %d, printed %q; want it left as it was and Docker not reloaded", r.Code, r.Output())
	}

	for _, own := range []string{"{\n  \"log-driver\": \"local\"\n}\n", "{ }\n", ""} {
		r = runSourced(t, map[string]string{"etc/docker/daemon.json": own}, stubs)
		config, ran, _ := strings.Cut(r.Stdout, "systemctl")
		var got map[string]any
		if err := json.Unmarshal([]byte(config), &got); err != nil || got["live-restore"] != true ||
			strings.Contains(own, "log-driver") && got["log-driver"] != "local" || ran != " reload docker.service\n" {
			t.Errorf("with the daemon.json %q: exit %d, printed %q; want it kept, with live-restore on, and Docker reloaded", own, r.Code, r.Output())
		}
	}
}

func TestTheStoredFirewallModeWinsAndNoFirewallSetsItOnce(t *testing.T) {
	for _, c := range []struct {
		name, stored, flag string
		code               int
		want               string
	}{
		{name: "first install", code: 0, want: "FIREWALL_MODE=ufw"},
		{name: "first install with --no-firewall", flag: "1", code: 0, want: "FIREWALL_MODE=off"},
		{name: "stored ufw", stored: "ufw", code: 0, want: "FIREWALL_MODE=ufw"},
		{name: "stored off", stored: "off", code: 0, want: "FIREWALL_MODE=off"},
		{name: "stored off with --no-firewall", stored: "off", flag: "1", code: 0, want: "FIREWALL_MODE=off"},
		{
			name: "stored ufw with --no-firewall", stored: "ufw", flag: "1", code: 1,
			want: "--no-firewall disagrees with PANTALAN_FIREWALL=ufw in /etc/pantalan/pantalan.env. Nothing was changed.",
		},
		{
			name: "stored nonsense", stored: "iptables", code: 1,
			want: "PANTALAN_FIREWALL=iptables in /etc/pantalan/pantalan.env must be ufw or off.",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			if c.stored != "" {
				files[envFile] = "PANTALAN_ADMIN_TOKEN=x\nPANTALAN_FIREWALL=" + c.stored + "\n"
			}
			r := runSourced(t, files, `
				OPT_NO_FIREWALL=`+c.flag+`
				resolve_firewall_mode
				echo "FIREWALL_MODE=$FIREWALL_MODE"`)
			assertDecision(t, r, c.code, c.want)
		})
	}
}

func TestRiskyHostsHaveAReasonToStageUfw(t *testing.T) {
	const ipv6 = "2: eth0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500\n    inet6 2001:db8::5/64 scope global\n"
	for _, c := range []struct {
		name  string
		files map[string]string
		stubs string
		want  string
	}{
		{name: "nothing risky", want: ""},
		{name: "no ufw config yet", files: map[string]string{}, want: ""},
		{
			name: "MANAGE_BUILTINS", files: map[string]string{"etc/default/ufw": "IPV6=yes\nMANAGE_BUILTINS=yes\n"},
			want: "MANAGE_BUILTINS=yes in /etc/default/ufw",
		},
		{
			name: "IPV6=no with a global IPv6 address", files: map[string]string{"etc/default/ufw": "IPV6=\"no\"\nMANAGE_BUILTINS=no\n"},
			stubs: "global_ipv6() { printf '" + ipv6 + "'; }",
			want:  "IPV6=no in /etc/default/ufw on a Node with a global IPv6 address",
		},
		{name: "IPV6=no with no global IPv6 address", files: map[string]string{"etc/default/ufw": "IPV6=no\n"}, want: ""},
		{
			name: "Docker's nftables backend in daemon.json", files: map[string]string{"etc/docker/daemon.json": "{\n  \"firewall-backend\" : \"nftables\"\n}\n"},
			want: "Docker uses its nftables firewall backend",
		},
		{
			name: "Docker's iptables backend in daemon.json", files: map[string]string{"etc/docker/daemon.json": "{\"firewall-backend\": \"iptables\"}\n"},
			stubs: "docker_responds() { return 0; }; docker_firewall_backend() { echo iptables; }",
			want:  "",
		},
		{
			name: "Docker reporting its nftables backend", stubs: "docker_responds() { return 0; }; docker_firewall_backend() { echo nftables; }",
			want: "Docker uses its nftables firewall backend",
		},
		{name: "no SSH", stubs: "SSH_PORTS=", want: "no SSH server found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSourced(t, c.files, "SSH_PORTS=22\n"+c.stubs+"\nstage_reason")
			assertPrints(t, r, "stage_reason", c.want)
		})
	}
}

func TestTheFirewallActionFollowsTheModeAndTheHostsFirewall(t *testing.T) {
	const published = `docker_responds() { return 0; }
running_containers() { printf '%s\n' 'web (0.0.0.0:8080->80/tcp, [::]:8080->80/tcp)' 'db (127.0.0.1:5432->5432/tcp)' 'specific (10.0.0.0:8000->80/tcp)' 'idle ()'; }`
	for _, c := range []struct {
		name     string
		stored   string // PANTALAN_FIREWALL
		finished bool   // an earlier install ran to its end
		stubs    string
		action   string
		reason   string
		want     []string // in the output
		warns    []string // in FW_WARNINGS
		quiet    []string // nowhere in the output
	}{
		{name: "off", stored: "off", action: "off", want: []string{"Firewall: off (PANTALAN_FIREWALL=off): left alone."}},
		{
			name: "off with a published container", stored: "off", stubs: published, action: "off",
			warns: []string{"these running containers publish ports on all addresses, which Docker forwards ahead of any firewall on this Node: web (0.0.0.0:8080->80/tcp, [::]:8080->80/tcp)"},
			quiet: []string{"db (", "specific (", "idle ("},
		},
		{
			name: "firewalld", stubs: `unit_active() { [ "$1" = firewalld.service ]; }`, action: "skip", reason: "firewalld is active",
			want: []string{"warning: firewalld is active, so Pantalan leaves ufw alone: open 80, 443, 8443, 8444 in it"},
		},
		{
			name: "nftables with the operator's ruleset", stubs: `unit_enabled() { [ "$1" = nftables.service ]; }`, action: "skip",
			reason: "nftables.service is enabled with its own ruleset",
		},
		{
			name: "nftables active but disabled with the operator's ruleset", stubs: `unit_active() { [ "$1" = nftables.service ]; }`, action: "skip",
			reason: "nftables.service is active with its own ruleset",
		},
		{
			name: "nftables with the stock ruleset", stubs: `unit_enabled() { [ "$1" = nftables.service ]; }; nftables_conf_is_stock() { return 0; }`,
			action: "enable",
		},
		{
			name: "another manager with a published container", stubs: `unit_active() { [ "$1" = firewalld.service ]; }` + "\n" + published,
			action: "skip", reason: "firewalld is active", warns: []string{"which Docker forwards ahead of any firewall on this Node: web"},
		},
		{name: "inactive ufw", action: "enable"},
		{
			name: "inactive ufw with a published container", stubs: published, action: "enable",
			warns: []string{"these running containers publish ports on all addresses, which bypass ufw: web"},
		},
		{name: "active ufw denying", stubs: "ufw_active() { return 0; }", action: "add", quiet: []string{"incoming policy"}},
		{
			name: "active ufw rejecting", stubs: "ufw_active() { return 0; }; ufw_incoming_policy() { echo reject; }", action: "add",
			quiet: []string{"incoming policy"},
		},
		{
			name: "active ufw allowing", stubs: "ufw_active() { return 0; }; ufw_incoming_policy() { echo allow; }", action: "add",
			want:  []string{"warning: ufw's default incoming policy is allow: ports with no rule are open too"},
			warns: []string{"ufw's default incoming policy is allow, so ports with no rule are open too. Pantalan leaves your policy as it is; `sudo ufw default deny incoming` changes it."},
		},
		{
			name: "risky host", stubs: "SSH_PORTS=", action: "stage", reason: "no SSH server found",
			want: []string{"warning: ufw won't be enabled (no SSH server found): its rules will be staged for you to enable after checking SSH"},
		},
		{name: "failed install run again", stored: "ufw", action: "enable"},
		{name: "re-run with ufw off", stored: "ufw", finished: true, action: "leave", want: []string{"Firewall: ufw is off: leaving it off."}},
		{name: "re-run with ufw off on a risky host", stored: "ufw", finished: true, stubs: "SSH_PORTS=", action: "leave", quiet: []string{"staged"}},
		{name: "re-run with ufw on", stored: "ufw", finished: true, stubs: "ufw_active() { return 0; }", action: "add"},
		{name: "re-run with the firewall off", stored: "off", finished: true, action: "off"},
		{name: "re-run with firewalld", stored: "ufw", finished: true, stubs: `unit_active() { [ "$1" = firewalld.service ]; }`, action: "skip", reason: "firewalld is active"},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			if c.stored != "" {
				files[envFile] = "PANTALAN_FIREWALL=" + c.stored + "\n"
			}
			if c.finished {
				files[finishedFile] = ""
			}
			r := runSourced(t, files, `
				DASHBOARD_PORT=8443
				SSH_PORTS=22
				`+c.stubs+`
				classify_firewall
				describe_firewall
				echo "FW_ACTION=$FW_ACTION"
				echo "FW_REASON=$FW_REASON"
				printf 'FW_WARNINGS=%s' "$FW_WARNINGS"`)
			assertDecision(t, r, 0, append(c.want, "FW_ACTION="+c.action+"\n", "FW_REASON="+c.reason+"\n")...)
			_, warnings, _ := strings.Cut(r.Stdout, "FW_WARNINGS=")
			for _, w := range c.warns {
				if !strings.Contains(warnings, w) {
					t.Errorf("FW_WARNINGS doesn't mention %q:\n%s", w, warnings)
				}
			}
			if len(c.warns) == 0 && warnings != "" {
				t.Errorf("FW_WARNINGS = %q, want none", warnings)
			}
			for _, q := range c.quiet {
				if strings.Contains(r.Output(), q) {
					t.Errorf("output mentions %q:\n%s", q, r.Output())
				}
			}
		})
	}
}

func TestTheFirewallPlanAndItsSummaryLine(t *testing.T) {
	// ufw's rules, as `ufw show added` prints them.
	const (
		withoutSSH = "ufw allow 80/tcp comment 'pantalan'\nufw allow 443/tcp comment 'pantalan'\nufw allow 8443/tcp comment 'pantalan'\nufw allow 8444/tcp comment 'pantalan'\n"
		earlierRun = "ufw allow 80/tcp comment 'pantalan'\nufw allow 443/tcp comment 'pantalan'\nufw allow 8443/tcp comment 'pantalan'\nufw allow 8444/tcp comment 'pantalan'\nufw allow 22/tcp comment 'pantalan-ssh'\n"
		operators  = "ufw allow OpenSSH\nufw allow 443/tcp comment 'web'\nufw deny 3306/tcp\nufw allow from 10.0.0.0/8 to any port 9000 proto tcp\n"
	)
	for _, c := range []struct {
		name      string
		action    string
		reason    string
		dashboard string // default 8443
		ssh       string // SSH_PORTS; default 22
		noSSH     bool   // SSH_PORTS empty
		finished  bool   // an earlier install ran to its end
		noUfw     bool   // the ufw package isn't installed
		rules     string
		line      string
		// "FW_ADD|FW_ADD_SSH|FW_REMOVE", each as a port set; "||" changes
		// nothing, and an empty plan isn't checked (off and skip).
		plan string
	}{
		{name: "off", action: "off", line: "off (PANTALAN_FIREWALL=off)"},
		{
			name: "skipped", action: "skip", reason: "firewalld is active",
			line: "skipped: firewalld is active; open 80, 443, 8443, 8444 in it",
		},
		{
			name: "enabled fresh", action: "enable",
			line: "ufw enabled: allows SSH 22, 80, 443, 8443, 8444", plan: "80 443 8443 8444|22|",
		},
		{
			name: "enabled again unchanged", action: "enable", rules: earlierRun,
			line: "ufw enabled: allows SSH 22, 80, 443, 8443, 8444; unchanged", plan: "||",
		},
		{
			name: "enabled again on a new Dashboard port", action: "enable", dashboard: "9443", rules: earlierRun,
			line: "ufw enabled: allows SSH 22, 80, 443, 8444, 9443; added 9443, removed 8443", plan: "9443||8443",
		},
		{
			name: "enabled again with a new SSH port", action: "enable", ssh: "22 2222", rules: earlierRun,
			line: "ufw enabled: allows SSH 22, 2222, 80, 443, 8443, 8444; added SSH 2222", plan: "|2222|",
		},
		{
			name: "active again", action: "add", rules: operators + earlierRun,
			line: "ufw active: allows SSH 22, 80, 443, 8443, 8444; unchanged", plan: "||",
		},
		{
			name: "active again with changes", action: "add", dashboard: "9443", ssh: "22 2222", rules: earlierRun,
			line: "ufw active: allows SSH 22, 2222, 80, 443, 8444, 9443; added 9443 and SSH 2222, removed 8443", plan: "9443|2222|8443",
		},
		{
			name: "already active, one port taken", action: "add", rules: operators,
			line: "ufw already active: added 80, 8443, 8444 and SSH 22 (443 was already allowed); your existing rules are unchanged", plan: "80 8443 8444|22|",
		},
		{
			name: "already active, ports taken", action: "add", rules: "ufw allow 22/tcp\nufw allow 80/tcp comment 'web'\nufw allow 443/tcp\n",
			line: "ufw already active: added 8443, 8444 (80, 443 were already allowed); your existing rules are unchanged", plan: "8443 8444||",
		},
		{
			name: "already active, nothing taken", action: "add", rules: "ufw allow 22/tcp\n",
			line: "ufw already active: added 80, 443, 8443, 8444; your existing rules are unchanged", plan: "80 443 8443 8444||",
		},
		{
			name: "already active, all allowed", action: "add", rules: "ufw allow 22/tcp\nufw allow 80/tcp\nufw allow 443/tcp\nufw allow 8443/tcp\nufw allow 8444/tcp\n",
			line: "ufw already active: your rules already allow SSH 22, 80, 443, 8443, 8444, and are unchanged", plan: "||",
		},
		{
			name: "staged fresh", action: "stage", reason: "no SSH server found", noSSH: true,
			line: "ufw NOT enabled (no SSH server found): rules are staged; check SSH, then run: ufw --force enable", plan: "80 443 8443 8444||",
		},
		{
			name: "staged again unchanged", action: "stage", reason: "MANAGE_BUILTINS=yes in /etc/default/ufw", rules: earlierRun,
			line: "ufw NOT enabled (MANAGE_BUILTINS=yes in /etc/default/ufw): rules are staged (unchanged); check SSH, then run: ufw --force enable", plan: "||",
		},
		{
			name: "staged again with changes", action: "stage", reason: "Docker uses its nftables firewall backend", dashboard: "9443", rules: earlierRun,
			line: "ufw NOT enabled (Docker uses its nftables firewall backend): rules are staged (added 9443, removed 8443); check SSH, then run: ufw --force enable", plan: "9443||8443",
		},
		{
			name: "re-run unchanged", action: "add", finished: true, rules: earlierRun,
			line: "ufw active: allows SSH 22, 80, 443, 8443, 8444; unchanged", plan: "||",
		},
		{
			name: "re-run with SSH closed", action: "add", finished: true, rules: withoutSSH,
			line: "ufw active: allows 80, 443, 8443, 8444; unchanged", plan: "||",
		},
		{
			name: "re-run with SSH limited, on a new Dashboard port", action: "add", finished: true, dashboard: "9443",
			rules: withoutSSH + "ufw allow from 192.0.2.1 to any port 22 proto tcp comment 'pantalan-ssh'\n",
			line:  "ufw active: allows 80, 443, 8444, 9443; added 9443, removed 8443", plan: "9443||8443",
		},
		{
			name: "re-run with SSH moved", action: "add", finished: true, ssh: "22 2222", rules: earlierRun,
			line: "ufw active: allows SSH 22, 80, 443, 8443, 8444; unchanged", plan: "||",
		},
		{
			name: "re-run with SSH on the old Dashboard port", action: "add", finished: true, dashboard: "9443", ssh: "8443", rules: earlierRun,
			line: "ufw active: allows SSH 8443, 80, 443, 8444, 9443; added 9443", plan: "9443||",
		},
		{
			name: "re-run with ufw off", action: "leave", finished: true, rules: earlierRun,
			line: "off, and left so (ufw is inactive); rules unchanged", plan: "||",
		},
		{
			name: "re-run with ufw off and SSH closed, on a new Dashboard port", action: "leave", finished: true, dashboard: "9443", rules: withoutSSH,
			line: "off, and left so (ufw is inactive); added 9443, removed 8443", plan: "9443||8443",
		},
		{
			name: "re-run without ufw", action: "leave", finished: true, noUfw: true,
			line: "off, and left so (ufw isn't installed)", plan: "||",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			dashboard, ssh := c.dashboard, c.ssh
			if dashboard == "" {
				dashboard = "8443"
			}
			if ssh == "" && !c.noSSH {
				ssh = "22"
			}
			files := map[string]string{}
			if c.finished {
				files[finishedFile] = ""
			}
			ufw := "0"
			if c.noUfw {
				ufw = "1"
			}
			missing, _, _ := strings.Cut(c.plan, "|")
			r := runSourced(t, files, `
				pkg_installed() { return `+ufw+`; }
				required_ports_to_open() { printf '%s\n' "`+missing+`"; }
				FW_ACTION=`+c.action+`
				FW_REASON="`+c.reason+`"
				DASHBOARD_PORT=`+dashboard+`
				SSH_PORTS="`+ssh+`"
				ufw_show_added() { printf '%s' "`+c.rules+`"; }
				plan_firewall
				echo "FW_LINE=$FW_LINE"
				echo "PLAN=$(port_set "$FW_ADD")|$(port_set "$FW_ADD_SSH")|$(port_set "$FW_REMOVE")"`)
			assertDecision(t, r, 0, "FW_LINE="+c.line+"\n")
			if c.plan != "" {
				assertDecision(t, r, 0, "PLAN="+c.plan+"\n")
			}
		})
	}
}

func TestInstallerRefusesToFinishIfAnSSHAllowDisappearsDuringActivation(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing allow=%v", existing), func(t *testing.T) {
			initial := ""
			if existing {
				initial = "ufw allow 22/tcp comment 'admin'"
			}
			r := runSourced(t, map[string]string{"/run/.keep": ""}, `
				DASHBOARD_PORT=8443 SSH_PORTS=22
				ssh_allow="`+initial+`"
				flock() { :; }
				ufw_active() { return 1; }
				pkg_installed() { return 0; }
				required_ports_to_open() { :; }
				ufw_show_added() { printf '%s\n' "$ssh_allow"; }
				quietly() {
					case "$*" in
					"ufw allow 22/tcp comment pantalan-ssh")
						ssh_allow="ufw allow 22/tcp comment 'pantalan-ssh'" ;;
					"ufw --force enable")
						ssh_allow=
						echo 'ufw is now active' ;;
					esac
				}
				ufw() { echo 'Status: active'; }
				if (configure_firewall); then
					echo 'installer reported success'
				fi
				test ! -e "$HOST_ROOT$FINISHED_FILE"`)
			assertDecision(t, r, 0, "ufw is now active", "SSH allow for 22/tcp", "run the installer again")
			if strings.Contains(r.Stdout, "installer reported success") {
				t.Error("installer accepted the lost SSH rule")
			}
		})
	}
}

func TestInstallerUsesLegacyCompletionAndClassifiesAgainUnderTheFirewallLock(t *testing.T) {
	const complete = "  Install log: /var/log/pantalan-install.log\n"
	const uninstall = "  Install log      /var/log/pantalan-install.log\n"
	for _, c := range []struct {
		name, log, ssh, want string
	}{
		{"legacy without SSH", complete + uninstall, "", "leave"},
		{"legacy with restricted SSH", complete, "ufw allow from 192.0.2.1 to any port 22 proto tcp", "leave"},
		{"failed first install", "pantalan-install: failed during \"Starting the service\"\n" + uninstall, "", "enable"},
		{"failed first install after purge", complete + "Pantalan is purged: its service, binary, config, data, unit drop-ins, app\n" + uninstall, "", "enable"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSourced(t, map[string]string{
				envFile:                         "PANTALAN_FIREWALL=ufw\nPANTALAN_PROXY_ADDR=:8080\nPANTALAN_PROXY_TLS_ADDR=:4443\n",
				"/var/log/pantalan-install.log": c.log,
				"/run/.keep":                    "",
			}, `
				DASHBOARD_PORT=8443 SSH_PORTS=22
				ufw_active() { return 0; }
				classify_firewall
				echo "preflight=$FW_ACTION"
				flock() { echo "locked"; }
				ufw_active() { return 1; }
				pkg_installed() { return 0; }
				required_ports_to_open() { :; }
				ufw_show_added() {
					printf '%s\n' "$ssh_allow" "`+c.ssh+`"
				}
				ssh_allow=
				quietly() {
					echo "$*"
					if [ "$*" = "ufw allow 22/tcp comment pantalan-ssh" ]; then
						ssh_allow="ufw allow 22/tcp comment 'pantalan-ssh'"
					fi
				}
				confirm_ufw_state() { :; }
				configure_firewall
				echo "locked action=$FW_ACTION"
				test -s "$HOST_ROOT$FINISHED_FILE"`)
			assertDecision(t, r, 0, "preflight=add\nlocked\n", "locked action="+c.want+"\n")
			for _, change := range []string{"ufw allow 22/tcp", "ufw --force enable"} {
				if strings.Contains(r.Stdout, change) != (c.want == "enable") {
					t.Errorf("%s unexpectedly present or absent:\n%s", change, r.Output())
				}
			}
			if strings.Count(r.Stdout, "leaving it off") > 1 {
				t.Errorf("duplicated firewall decision:\n%s", r.Output())
			}
		})
	}
}

func TestInstallerPersistsSSHPortDiagnosticsAfterPreflight(t *testing.T) {
	for _, c := range []struct{ name, session, want string }{
		{"SSH session", "22", "ports 22 (listening: none; sshd -T: none; this session: 22)."},
		{"invalid session port", "not-a-port", "ports none found (listening: none; sshd -T: none; this session: not over SSH)."},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSourced(t, nil, `
DEFAULT_VERSION=v1.0.0
LOG_FILE="$HOST_ROOT/pantalan-install.log"
require_root() { :; }
lock_installer() { :; }
refuse_ordinary_restore() { :; }
mktemp() { mkdir "$HOST_ROOT/tmp"; echo "$HOST_ROOT/tmp"; }
check_os() { :; }
check_arch() { :; }
check_systemd() { :; }
classify_docker() { :; }
session_ssh_port() { echo '`+c.session+`'; }
download_release() { :; }
download_railpack() { :; }
collect_inputs() { :; }
restore_clean_work() { [ ! -e "$LOG_FILE" ] || die "the install log was opened before preparation completed"; }
chown() { :; }
install_packages() { :; }
setup_files() { :; }
ensure_admin() { ADMIN_PASSWORD=; }
start_service() { :; }
configure_firewall() { :; }
print_summary() { :; }
main --no-firewall
sed -n 's/^SSH: /persisted SSH: /p' "$LOG_FILE"
`)
			assertDecision(t, r, 0, "persisted SSH: "+c.want)
			if strings.Contains(r.Output(), "not-a-port") {
				t.Fatalf("the installer exposed a non-port session value:\n%s", r.Output())
			}
		})
	}
}

func TestDetectSSHPortsUnitesEverySource(t *testing.T) {
	r := runSourced(t, nil, `
		listening_tcp() {
			cat <<'EOF'
LISTEN 0      128          0.0.0.0:22        0.0.0.0:*    users:(("sshd",pid=812,fd=3))
LISTEN 0      128             [::]:22           [::]:*    users:(("sshd",pid=812,fd=4))
LISTEN 0      4096       127.0.0.1:5432      0.0.0.0:*    users:(("postgres",pid=901,fd=5))
LISTEN 0      4096         0.0.0.0:2022      0.0.0.0:*    users:(("systemd",pid=1,fd=50))
EOF
		}
		ssh_socket_listens() { printf '%s\n' '0.0.0.0:2022 (Stream)' '[::]:22 (Stream)' '/run/ssh-unix-local/socket (Stream)' '0.0.0.0:2023 (Datagram)'; }
		sshd_test_config() { printf '%s\n' 'port 22' 'port 2200' 'addressfamily any' 'permitrootlogin no' 'passwordauthentication no'; }
		session_ssh_port() { echo 2201; }
		detect_ssh_ports
		echo "SSH_PORTS=$SSH_PORTS"`)
	assertDecision(t, r, 0, "SSH_PORTS=22 2022 2200 2201\n")

	r = runSourced(t, nil, `detect_ssh_ports; echo "SSH_PORTS=$SSH_PORTS"`)
	assertDecision(t, r, 0, "SSH_PORTS=\n")
}

func TestRailpackIsUsedOnlyWhenItMatchesItsPinnedChecksum(t *testing.T) {
	// A release archive holding a railpack that says which it is.
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	railpack := "#!/bin/sh\necho railpack version 9.9.9\n"
	if err := tw.WriteHeader(&tar.Header{Name: "railpack", Mode: 0o755, Size: int64(len(railpack))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(railpack)); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(tw.Close(), gz.Close()); err != nil {
		t.Fatal(err)
	}
	served := filepath.Join(t.TempDir(), "served.tar.gz")
	if err := os.WriteFile(served, archive.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(archive.Bytes())
	good := hex.EncodeToString(sum[:])

	for _, c := range []struct {
		name, arch, amd64, arm64 string
		code                     int
		want                     []string
	}{
		{name: "amd64", arch: "amd64", amd64: good, code: 0, want: []string{
			"fetch https://github.com/railwayapp/railpack/releases/download/v9.9.9/railpack-v9.9.9-x86_64-unknown-linux-musl.tar.gz",
			"Verified railpack-v9.9.9-x86_64-unknown-linux-musl.tar.gz against its pinned checksum.",
			"railpack version 9.9.9",
		}},
		{name: "arm64", arch: "arm64", arm64: good, code: 0, want: []string{
			"fetch https://github.com/railwayapp/railpack/releases/download/v9.9.9/railpack-v9.9.9-arm64-unknown-linux-musl.tar.gz",
			"railpack version 9.9.9",
		}},
		{name: "tampered", arch: "amd64", amd64: strings.Repeat("0", 64), arm64: good, code: 1, want: []string{
			"checksum mismatch for railpack-v9.9.9-x86_64-unknown-linux-musl.tar.gz: the download is corrupt or was tampered with. Nothing was installed.",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := runSourced(t, nil, `
				ARCH=`+c.arch+`
				TMP_DIR=`+t.TempDir()+`
				RAILPACK_VERSION=9.9.9
				RAILPACK_SHA256_AMD64=`+c.amd64+`
				RAILPACK_SHA256_ARM64=`+c.arm64+`
				fetch() { echo "fetch $1"; cp "`+served+`" "$2"; }
				download_railpack
				"$NEW_RAILPACK"`)
			assertDecision(t, r, c.code, c.want...)
		})
	}
}

// The dev setup builds with the Railpack the installer pins, so a bump
// can't leave one behind.
func TestTheDevSetupPinsTheRailpackTheInstallerPins(t *testing.T) {
	read := func(path string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", path))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	pin := func(name, text string) string {
		m := regexp.MustCompile(`(?m)^` + name + `=(\S+)$`).FindStringSubmatch(text)
		if m == nil {
			t.Fatalf("no %s= line", name)
		}
		return m[1]
	}
	installer, setup := read("deploy/install.sh"), read("dev/setup-vps.sh")
	for _, name := range []string{"RAILPACK_VERSION", "RAILPACK_SHA256_AMD64", "RAILPACK_SHA256_ARM64"} {
		if got, want := pin(name, setup), pin(name, installer); got != want {
			t.Errorf("dev/setup-vps.sh has %s=%s, want deploy/install.sh's %s", name, got, want)
		}
	}
	if want := "FROM ghcr.io/railwayapp/railpack-frontend:v" + pin("RAILPACK_VERSION", installer) + " AS railpack"; !strings.Contains(read("dev/Dockerfile"), want) {
		t.Errorf("dev/Dockerfile has no %q", want)
	}
}
