#!/bin/sh
# Pantalan installer: installs, repairs or upgrades Pantalan on this Node.
#
#   curl -fL --max-time 120 -o install.sh https://github.com/jimcru21/pantalan/releases/latest/download/install.sh
#   sudo sh install.sh [--admin-user alice --dashboard-port 8443]
#
# or piped: curl -fsSL .../install.sh | sudo sh -s -- [flags]
#
# Running it is the consent: there is no "continue?" prompt. Every check and
# download happens before the first change to the host, and every step
# converges, so re-running after a failure resumes.
#
# Layout of this file: settings, then small helpers, then the probes, then
# one function per step in the order main runs them. Each step is split
# into probe, decide and apply: the probes are the only functions that
# preflight's decisions ask the host with, the decisions read what the
# probes report and change nothing, and only the apply half of a step
# changes the host. All
# logic is in functions and the line that runs main is the last, so a
# download cut off part-way runs nothing.
set -eu

# The release this script installs by default. release.yml replaces the
# placeholder with the release's tag; an unreplaced copy needs --version.
DEFAULT_VERSION=@VERSION@
RELEASE_POLICY='@UPGRADE_PATH@'

REPO_URL=https://github.com/jimcru21/pantalan
INSTALL_URL=$REPO_URL/releases/latest/download/install.sh
# Test-only: where releases are downloaded from (<base>/<tag>/<asset>). The
# installer harness points it at a local fake release.
RELEASE_BASE_URL=${PANTALAN_RELEASE_BASE_URL:-$REPO_URL/releases/download}

BIN=/usr/local/bin/pantalan
RECOVERY_BIN=/usr/local/sbin/pantalan-recover
CONFIG_DIR=/etc/pantalan
ENV_FILE=$CONFIG_DIR/pantalan.env
# Written once an install has run to its end, its firewall step included: the
# env file is there earlier, so it doesn't tell a finished install.
FINISHED_FILE=$CONFIG_DIR/installed
RETAINED_RELEASE=$CONFIG_DIR/uninstalled-release
UPGRADE_SUSPENSION=$CONFIG_DIR/automatic-upgrades-suspended
DEFAULT_DATA_DIR=/var/lib/pantalan
DATA_DIR=$DEFAULT_DATA_DIR
LOCAL_RECOVERY_DIR=/var/lib/pantalan-recovery
BOOTSTRAP_RETRY_FILE=$LOCAL_RECOVERY_DIR/bootstrap-retry
UNIT_FILE=/etc/systemd/system/pantalan.service
DROPIN_DIR=$UNIT_FILE.d
LOCAL_RECOVERY_DROPIN=$DROPIN_DIR/zz-pantalan-local-recovery.conf
# The root runner of Upgrades from the Dashboard (ADR 0013): the path unit
# starts the oneshot when the service writes the request file.
UPGRADE_PATH_UNIT=/etc/systemd/system/pantalan-upgrade.path
UPGRADE_UNIT=/etc/systemd/system/pantalan-upgrade.service
# The Firewall's root helper (ADR 0021): the socket starts the service, once
# per connection, when the service's user connects to it.
FIREWALL_SOCKET_UNIT=/etc/systemd/system/pantalan-firewall.socket
FIREWALL_UNIT=/etc/systemd/system/pantalan-firewall@.service
SSH_PROTECTION_SOCKET_UNIT=/etc/systemd/system/pantalan-ssh-protection.socket
SSH_PROTECTION_UNIT=/etc/systemd/system/pantalan-ssh-protection@.service
SSH_STATUS_SOCKET_UNIT=/etc/systemd/system/pantalan-ssh-status.socket
SSH_STATUS_UNIT=/etc/systemd/system/pantalan-ssh-status@.service
VOLUME_CAPTURE_SOCKET_UNIT=/etc/systemd/system/pantalan-volume-capture.socket
VOLUME_CAPTURE_UNIT=/etc/systemd/system/pantalan-volume-capture@.service
VOLUME_CAPTURE_STATE_DIR=/var/lib/pantalan-volume-staging
# What the root helper locks while it changes the Firewall (firewall.LockFile).
FIREWALL_LOCK=/run/pantalan-firewall.lock
INSTALLER_LOCK=/run/pantalan-installer.lock
LOG_FILE=/var/log/pantalan-install.log
SERVICE_USER=pantalan
DEFAULT_DASHBOARD_PORT=8443
MIN_DOCKER_MAJOR=28

# Railpack builds the Apps that have no Dockerfile. Pinned, with each
# architecture's checksum from its release's checksums.txt. Pantalan
# builds with the Railpack frontend image of the binary's own version
# (internal/build/railpack.go), so this pins the frontend too: a bump
# needs only the version and the two checksums here.
RAILPACK_VERSION=0.46.0
RAILPACK_SHA256_AMD64=d199768bdc5d029189317a382980d78edc99d6f12400e801a0544b60ee0d4857
RAILPACK_SHA256_ARM64=134e5a0268ec7aaa17e60c3eddf37009546f059a63817693cf3909eb98ac29c7
RAILPACK_URL=https://github.com/railwayapp/railpack/releases/download
RAILPACK_BIN=/usr/local/bin/railpack

# Test-only: prefixed to every fixed host path preflight reads, so the
# installer's unit test (deploy/installtest) can source this file and point
# them at a temp dir. The steps that change the host never use it.
HOST_ROOT=

# Flags, as given.
OPT_ADMIN_USER=
OPT_DASHBOARD_PORT=
OPT_VERSION=
OPT_UNINSTALL=
OPT_PURGE=
OPT_YES=
OPT_NO_FIREWALL=
OPT_RESTORE=
OPT_RECOVERY_KIT=
OPT_RECOVERY_KEY=

# What the steps found out or decided.
STEP=checks
TMP_DIR=
TEE_PID=
VERSION=
UPGRADED_FROM=       # the older version installed before, on an upgrade
UPGRADE_RECEIPT_EXEMPT=0 # set only after accepting the source of a bootstrap Upgrade
UPGRADE_DEFERRED=
UPGRADE_ATTEMPT=
UPGRADE_STARTED=
UPGRADE_WORK_GATE=
STATE_LOCK_HELD=
BOOTSTRAP_RETRY=
ARCH=
OS_ID=
OS_CODENAME=
OS_NAME=
DOCKER_STATE=        # missing: install it; ok: an acceptable docker-ce is running
DASHBOARD_PORT=
NEW_BIN=             # the downloaded, verified binary in TMP_DIR
NEW_RAILPACK=        # the downloaded, verified railpack in TMP_DIR
ADMIN_USER=          # empty when an Admin already exists
EXISTING_ADMIN=      # the username of the Admin that already exists, if one does
ADMIN_CREATED=
ADMIN_PASSWORD=
FINGERPRINT=
FIREWALL_MODE=       # ufw or off, as stored in ENV_FILE (PANTALAN_FIREWALL)
FW_ACTION=           # enable, add (ufw already active), leave (off since the install), stage, skip or off
SSH_PORTS=           # the SSH ports found, space-separated
FW_TARGETS=          # Pantalan's proxy, Dashboard and admin tools ports
FW_ADD=              # the ports apply_firewall allows with comment pantalan
FW_ADD_SSH=          # the SSH ports it allows with comment pantalan-ssh
FW_SSH=              # the SSH ports ufw allows once it is done
FW_REMOVE=           # the ports whose pantalan rules it deletes
FW_LINE=             # the summary's Firewall line
FW_WARNINGS=         # lines the summary repeats under it
FW_REASON=           # why ufw is staged rather than enabled, or skipped
FW_KEPT_SSH=         # pantalan-ssh ports a removal left in ufw

# ---------------------------------------------------------------------------
# Helpers

say() { printf '%s\n' "$*"; }

warn() { printf 'pantalan-install: warning: %s\n' "$*" >&2; }

die() {
	if [ -n "$UPGRADED_FROM" ] && [ "$STEP" = "Checking this Node" ]; then
		defer_upgrade 45 "$*"
	fi
	printf 'pantalan-install: %s\n' "$*" >&2
	exit 1
}

# step names what main is doing, for the failure message.
step() {
	STEP=$1
	say "==> $1"
}

usage() {
	cat <<EOF
Install, repair or upgrade Pantalan on this server. Download it, then run it:

  curl -fL --max-time 120 -o install.sh $INSTALL_URL
  sudo sh install.sh [options]

or in one line: curl -fsSL $INSTALL_URL | sudo sh -s -- [options]

Options:
  --admin-user NAME     the Admin's username (asked for when there's a terminal)
  --dashboard-port N    the Dashboard's HTTPS port (default $DEFAULT_DASHBOARD_PORT)
  --version vX.Y.Z      install this release instead of $DEFAULT_VERSION
  --no-firewall         leave the firewall alone, now and on every re-run
  --restore FILE        restore an Installation Backup on a clean Node
  --recovery-kit FILE   independent Recovery Kit for --restore
  --recovery-key FILE   separate private Recovery Key file, if the kit has no key
  --uninstall           remove the service and binary; keep data, config and apps
  --purge               remove everything --uninstall keeps too (asks you to type purge)
  --yes                 with --purge and no terminal: purge without asking
  -h, --help            show this help
EOF
}

# ask PROMPT: prints the line typed at the terminal.
ask() {
	printf '%s' "$1" >/dev/tty
	IFS= read -r ask_answer </dev/tty || ask_answer=
	printf '%s\n' "$ask_answer"
}

is_release_tag() {
	printf '%s\n' "$1" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$'
}

# shell_words ARG...: the arguments quoted for pasting into a shell.
shell_words() {
	for sw_arg in "$@"; do
		case $sw_arg in
		*[!A-Za-z0-9._/:=@+-]* | '') printf " '%s'" "$(printf '%s' "$sw_arg" | sed "s/'/'\\\\''/g")" ;;
		*) printf ' %s' "$sw_arg" ;;
		esac
	done
}

# run_again [WORD...]: the command that runs this installer again with
# WORDs. Run from a downloaded file (sudo sh install.sh), that's the same
# file; piped into sh, $0 is the shell and there's no file, so it's the
# curl pipe.
run_again() {
	case ${0##*/} in
	sh | -sh | dash | bash | ash | ksh | zsh) ra_file= ;;
	*) ra_file=$0 ;;
	esac
	if [ -n "$ra_file" ] && [ -f "$ra_file" ]; then
		printf 'sudo sh%s%s' "$(shell_words "$ra_file")" "$(shell_words "$@")"
	elif [ $# -eq 0 ]; then
		printf 'curl -fsSL %s | sudo sh' "$INSTALL_URL"
	else
		printf 'curl -fsSL %s | sudo sh -s --%s' "$INSTALL_URL" "$(shell_words "$@")"
	fi
}

# quietly CMD...: runs CMD with its (long) output going to the log only. When
# it fails, its last lines are shown on the terminal too.
quietly() {
	q_code=0
	"$@" >"$TMP_DIR/quietly.out" 2>&1 || q_code=$?
	cat "$TMP_DIR/quietly.out" >>"$LOG_FILE"
	if [ "$q_code" -ne 0 ]; then
		tail -n 25 "$TMP_DIR/quietly.out" >&4
		die "$* failed (exit $q_code)"
	fi
}

# ---------------------------------------------------------------------------
# Probes: what the host is like. Each only reports a fact, and changes and
# decides nothing; the files they read (/etc and the installed Pantalan's)
# are read under HOST_ROOT. The decisions in the steps below learn about
# the host only through these, so a test that sources this file can
# replace them.

# have_tty: is there a terminal to prompt on?
have_tty() { (exec 0</dev/tty) 2>/dev/null; }

pkg_installed() {
	dpkg-query -W -f='${db:Status-Abbrev}' "$1" 2>/dev/null | grep -q '^ii'
}

# dpkg_arch: dpkg's architecture name for this host.
dpkg_arch() { dpkg --print-architecture; }

# pkg_version PKG: the installed version of PKG.
pkg_version() { dpkg-query -W -f='${Version}' "$1"; }

# os_field KEY: a value from /etc/os-release, unquoted.
os_field() {
	sed -n "s/^$1=//p" "$HOST_ROOT/etc/os-release" | sed 's/^"\(.*\)"$/\1/' | head -n 1
}

# port_holder PORT: the name of the process listening on TCP PORT, if any.
port_holder() {
	ph_lines=$(ss -Hltnp "sport = :$1" 2>/dev/null) || ph_lines=
	[ -n "$ph_lines" ] || return 0
	ph_name=$(printf '%s\n' "$ph_lines" | sed -n 's/.*users:(("\([^"]*\)".*/\1/p' | head -n 1)
	printf '%s\n' "${ph_name:-an unknown process}"
}

# listening_tcp: every listening TCP socket, as `ss -Hltnp` prints them.
listening_tcp() { ss -Hltnp 2>/dev/null; }

# env_setting KEY: KEY's value in ENV_FILE, empty when it or the file is
# missing.
env_setting() {
	[ -r "$HOST_ROOT$ENV_FILE" ] || return 0
	sed -n "s/^$1=//p" "$HOST_ROOT$ENV_FILE" | tail -n 1
}

# Legacy installers wrote this summary only after configuring the firewall.
# A purge starts a new install history; an uninstall keeps the settings.
install_finished() {
	[ -e "$HOST_ROOT$FINISHED_FILE" ] && return 0
	[ -r "$HOST_ROOT$LOG_FILE" ] || return 1
	awk -v summary="  Install log: $LOG_FILE" '
		$0 == summary { finished = 1 }
		/^Pantalan is purged:/ { finished = 0 }
		END { exit !finished }
	' "$HOST_ROOT$LOG_FILE"
}

# installed_version: what the installed binary says its version is, or
# that it fails to run. It fails when no binary is installed.
installed_version() {
	if [ ! -x "$HOST_ROOT$BIN" ]; then
		if ! path_present "$HOST_ROOT$BIN" && ! path_present "$HOST_ROOT$UNIT_FILE"; then
			if [ -f "$HOST_ROOT$RETAINED_RELEASE" ] && [ ! -L "$HOST_ROOT$RETAINED_RELEASE" ]; then
				cat "$HOST_ROOT$RETAINED_RELEASE"
				return 0
			fi
			if ! path_present "$HOST_ROOT$ENV_FILE" && ! path_present "$HOST_ROOT$DATA_DIR" &&
				! path_present "$HOST_ROOT$FINISHED_FILE" && ! path_present "$HOST_ROOT$RETAINED_RELEASE"; then
				# A preconfigured drop-in is not installation state, but it can hide relocated state.
				path_present "$HOST_ROOT$DROPIN_DIR" || return 1
				if (resolve_installed_layout; [ "$DATA_DIR" = "$DEFAULT_DATA_DIR" ]) 2>/dev/null; then
					return 1
				fi
			fi
			printf '%s\n' "nothing: retained installation state has no verified Release"
			return 0
		fi
		printf '%s\n' "nothing: the binary is missing or not executable"
		return 0
	fi
	iv_version=$("$HOST_ROOT$BIN" version 2>/dev/null) || iv_version="nothing: it fails to run"
	printf '%s\n' "$iv_version"
}

require_release_binary() {
	is_release_tag "$1" ||
		die "the installed $BIN reports $1, not a Release version. The installer cannot verify a Local recovery point from it. Use Local recovery instead of replacing it. Nothing was changed."
}

docker_responds() { docker version --format '{{.Server.Version}}' >/dev/null 2>&1; }

# docker_has_buildx: Railpack builds go through Docker's buildx plugin.
docker_has_buildx() { docker buildx version >/dev/null 2>&1; }

# snap_docker: is there a docker from the snap?
snap_docker() { [ -e "$HOST_ROOT/snap/bin/docker" ]; }

# docker_firewall_backend: the firewall backend the running Docker uses.
docker_firewall_backend() {
	docker info --format '{{with .FirewallBackend}}{{.Driver}}{{end}}' 2>/dev/null
}

# docker_daemon_config: /etc/docker/daemon.json, empty when there is none.
docker_daemon_config() { cat "$HOST_ROOT/etc/docker/daemon.json" 2>/dev/null || :; }

# running_containers: each running container as "NAME (PORTS)", one per
# line.
running_containers() { docker ps --format '{{.Names}} ({{.Ports}})'; }

# unit_active UNIT: is systemd's UNIT active?
unit_active() { systemctl is-active --quiet "$1" 2>/dev/null; }

# unit_enabled UNIT: is systemd's UNIT enabled?
unit_enabled() { systemctl is-enabled --quiet "$1" 2>/dev/null; }

# nftables_conf_is_stock: is /etc/nftables.conf the one the nftables
# package shipped?
nftables_conf_is_stock() {
	ns_shipped=$(dpkg-query -W -f='${Conffiles}\n' nftables 2>/dev/null | awk '$1 == "/etc/nftables.conf" { print $2 }')
	[ -n "$ns_shipped" ] && [ "$(md5sum <"$HOST_ROOT/etc/nftables.conf" 2>/dev/null | cut -d ' ' -f 1)" = "$ns_shipped" ]
}

# ufw_default KEY: KEY's value in /etc/default/ufw (left from an earlier
# ufw, or the operator's), unquoted; empty before ufw is installed.
ufw_default() {
	[ -r "$HOST_ROOT/etc/default/ufw" ] || return 0
	sed -n "s/^$1=//p" "$HOST_ROOT/etc/default/ufw" | tr -d '"' | tail -n 1
}

ufw_active() {
	command -v ufw >/dev/null 2>&1 && ufw status 2>/dev/null | grep -q '^Status: active$'
}

# ufw_incoming_policy: an active ufw's default incoming policy (deny,
# reject or allow).
ufw_incoming_policy() {
	ufw status verbose | sed -n 's/^Default: \([a-z]*\) (incoming).*/\1/p'
}

# ufw_show_added: ufw's rules, as `ufw show added` prints them.
ufw_show_added() { ufw show added; }

# global_ipv6: this host's global IPv6 addresses, as `ip -6 addr` prints
# them; empty when it has none.
global_ipv6() { ip -6 addr show scope global 2>/dev/null; }

# ssh_socket_listens: what an active ssh.socket listens on, as systemd's
# Listen property says it ("ADDR (Stream)" lines).
ssh_socket_listens() {
	unit_active ssh.socket || return 0
	systemctl show --property Listen --value ssh.socket
}

# sshd_test_config: sshd's effective config, as `sshd -T` prints it; empty
# with no sshd installed.
sshd_test_config() {
	st_sshd=$(command -v sshd 2>/dev/null) || st_sshd=/usr/sbin/sshd
	[ -x "$st_sshd" ] || return 0
	# sshd -T refuses to run without /run/sshd, which only exists while
	# ssh.service runs: socket-activated SSH has none until the first login.
	# A private mount namespace provides one without touching the host.
	# shellcheck disable=SC2016 # $0 expands in the inner shell
	"$st_sshd" -T 2>/dev/null ||
		[ -d /run/sshd ] ||
		unshare --mount --propagation private \
			sh -c 'mount -t tmpfs tmpfs /run && mkdir /run/sshd && exec "$0" -T' "$st_sshd" 2>/dev/null
}

# session_ssh_port: the local port of the SSH connection this script runs
# under, if any.
session_ssh_port() {
	if [ -n "${SSH_CONNECTION:-}" ]; then
		# shellcheck disable=SC2086 # client-ip client-port server-ip server-port
		set -- $SSH_CONNECTION
		[ $# -lt 4 ] || {
			printf '%s\n' "$4"
			return 0
		}
	fi
	ss_pid=$$
	while [ "${ss_pid:-0}" -gt 1 ]; do
		case $(cat "/proc/$ss_pid/comm" 2>/dev/null) in
		sshd | sshd-session)
			ss_addr=$(ss -Htnp 2>/dev/null | awk -v p="pid=$ss_pid," '$1 == "ESTAB" && index($0, p) { print $4; exit }')
			if [ -n "$ss_addr" ]; then
				port_of "$ss_addr"
				return 0
			fi
			;;
		esac
		ss_pid=$(sed -n 's/^PPid:[[:space:]]*//p' "/proc/$ss_pid/status" 2>/dev/null)
	done
}

# ---------------------------------------------------------------------------
# Output: everything goes to the terminal and to LOG_FILE, except the Admin
# password, which is printed to the terminal only.

start_log() {
	[ -n "$TMP_DIR" ] || TMP_DIR=$(mktemp -d /tmp/pantalan-install.XXXXXX)
	(umask 077 && : >>"$LOG_FILE")
	chown root:root "$LOG_FILE"
	chmod 0600 "$LOG_FILE"
	mkfifo "$TMP_DIR/log"
	tee -a "$LOG_FILE" <"$TMP_DIR/log" 8<&- &
	TEE_PID=$!
	# fd 3 and 4 keep the terminal for stop_log.
	exec 3>&1 4>&2 >"$TMP_DIR/log" 2>&1
	say "=== pantalan install $(date -u '+%Y-%m-%dT%H:%M:%SZ'): install.sh$(shell_words "$@")"
}

stop_log() {
	[ -n "$TEE_PID" ] || return 0
	exec 1>&3 2>&4
	wait "$TEE_PID" || :
	TEE_PID=
}

on_exit() {
	oe_code=$?
	if [ -n "$UPGRADE_STARTED" ]; then
		if [ "$oe_code" -eq 0 ] || [ -n "$UPGRADE_DEFERRED" ] ||
			suspend_automatic_upgrades "The Upgrade from $UPGRADED_FROM to $VERSION failed during $STEP. See $LOG_FILE or the installer's output."; then
			if [ -n "$UPGRADE_ATTEMPT" ]; then
				rm -f "$HOST_ROOT$UPGRADE_SUSPENSION.attempt"
				sync -f "$HOST_ROOT$CONFIG_DIR"
			fi
		else
			warn "Could not write the automatic Upgrade suspension to $UPGRADE_SUSPENSION."
		fi
	fi
	if [ "$oe_code" -ne 0 ] && [ -z "$UPGRADE_DEFERRED" ]; then
		printf '\npantalan-install: failed during "%s".\n' "$STEP" >&2
		[ -z "$TEE_PID" ] || printf 'The full log is %s.\n' "$LOG_FILE" >&2
		printf 'Fix the problem above and run the same command again: it picks up where it stopped.\n' >&2
	fi
	stop_log
	[ -z "$TMP_DIR" ] || rm -rf "$TMP_DIR"
	[ -z "${RESTORE_WORK:-}" ] || rmdir "$RESTORE_WORK" 2>/dev/null || :
	exit "$oe_code"
}

# ---------------------------------------------------------------------------
# Arguments and root

parse_args() {
	while [ $# -gt 0 ]; do
		case $1 in
		--admin-user | --dashboard-port | --version | --restore | --recovery-kit | --recovery-key)
			if [ $# -lt 2 ] || [ -z "$2" ]; then
				die "$1 needs a value"
			fi
			pa_value=$2
			pa_flag=$1
			shift 2
			;;
		--admin-user=* | --dashboard-port=* | --version=* | --restore=* | --recovery-kit=* | --recovery-key=*)
			pa_value=${1#*=}
			pa_flag=${1%%=*}
			[ -n "$pa_value" ] || die "$pa_flag needs a value"
			shift
			;;
		--uninstall | --purge | --yes | --no-firewall)
			pa_flag=$1
			shift
			;;
		-h | --help)
			usage
			exit 0
			;;
		*) die "unknown option $1 (see --help)" ;;
		esac
		case $pa_flag in
		--admin-user) OPT_ADMIN_USER=$pa_value ;;
		--dashboard-port) OPT_DASHBOARD_PORT=$pa_value ;;
		--version) OPT_VERSION=$pa_value ;;
		--uninstall) OPT_UNINSTALL=1 ;;
		--purge) OPT_PURGE=1 ;;
		--yes) OPT_YES=1 ;;
		--no-firewall) OPT_NO_FIREWALL=1 ;;
		--restore) OPT_RESTORE=$pa_value ;;
		--recovery-kit) OPT_RECOVERY_KIT=$pa_value ;;
		--recovery-key) OPT_RECOVERY_KEY=$pa_value ;;
		esac
	done
	check_flag_combinations
}

# check_flag_combinations: --yes only answers --purge's question, and the
# install flags mean nothing to a removal.
check_flag_combinations() {
	if [ -n "$OPT_RESTORE" ]; then
		[ -n "$OPT_RECOVERY_KIT" ] || die "--restore requires --recovery-kit"
		[ -z "$OPT_UNINSTALL$OPT_PURGE$OPT_YES$OPT_ADMIN_USER$OPT_DASHBOARD_PORT$OPT_NO_FIREWALL" ] ||
			die "--restore accepts only the Recovery Kit, optional Recovery Key file, and --version options"
	elif [ -n "$OPT_RECOVERY_KIT$OPT_RECOVERY_KEY" ]; then
		die "--recovery-kit and --recovery-key require --restore"
	fi
	if [ -n "$OPT_YES" ] && [ -z "$OPT_PURGE" ]; then
		die "--yes is only valid with --purge (it confirms the purge when there's no terminal to type purge on)"
	fi
	[ -n "$OPT_UNINSTALL$OPT_PURGE" ] || return 0
	for cf_pair in "--admin-user=$OPT_ADMIN_USER" "--dashboard-port=$OPT_DASHBOARD_PORT" "--version=$OPT_VERSION" "--no-firewall=$OPT_NO_FIREWALL"; do
		[ -z "${cf_pair#*=}" ] || die "${cf_pair%%=*} is for installing, and can't be used with --uninstall or --purge"
	done
}

require_root() {
	[ "$(id -u)" -eq 0 ] && return 0
	{
		say "pantalan-install: this installer must run as root. Nothing was changed."
		say "Run it with sudo:"
		say ""
		say "  $(run_again "$@")"
	} >&2
	exit 1
}

# ---------------------------------------------------------------------------
# Step 1: preflight. Reads the host and changes nothing.

preflight() {
	check_os
	check_arch
	check_systemd
	check_tools
	classify_docker
	check_port "$(proxy_port)" "the app proxy needs it"
	check_port "$(proxy_tls_port)" "Pantalan keeps it for app HTTPS"
	detect_ssh_ports
	# After the refusals, so a Node that can't be used at all is refused
	# before anything is asked.
	resolve_dashboard_port
	classify_firewall
}

check_os() {
	[ -r "$HOST_ROOT/etc/os-release" ] || die "can't read /etc/os-release, so this isn't a supported distro (Debian 12 or 13, Ubuntu 24.04 or 26.04 LTS)"
	OS_ID=$(os_field ID)
	OS_NAME=$(os_field PRETTY_NAME)
	OS_CODENAME=$(os_field UBUNTU_CODENAME)
	[ -n "$OS_CODENAME" ] || OS_CODENAME=$(os_field VERSION_CODENAME)
	case "$OS_ID $(os_field VERSION_ID)" in
	"debian 12" | "debian 13" | "ubuntu 24.04" | "ubuntu 26.04") ;;
	*) die "${OS_NAME:-this distro} isn't supported. Pantalan supports Debian 12, Debian 13, Ubuntu 24.04 LTS and Ubuntu 26.04 LTS." ;;
	esac
}

check_arch() {
	ARCH=$(dpkg_arch)
	case $ARCH in
	amd64 | arm64) ;;
	*) die "the $ARCH architecture isn't supported. Pantalan supports amd64 and arm64." ;;
	esac
}

check_systemd() {
	[ -d "$HOST_ROOT/run/systemd/system" ] || die "systemd isn't running as PID 1. Pantalan runs as a systemd service."
}

check_tools() {
	for ct_tool in curl sha256sum ss tar; do
		command -v "$ct_tool" >/dev/null 2>&1 || die "$ct_tool is missing; install it (apt-get install curl coreutils iproute2 tar) and run this again"
	done
}

resolve_version() {
	VERSION=${OPT_VERSION:-$DEFAULT_VERSION}
	if is_release_tag "$VERSION"; then
		case $VERSION in
		v1.*)
			if [ "${ARCH:-$(dpkg_arch)}" = arm64 ]; then
				defer_upgrade 42 "$VERSION is available for amd64 only. Use the v0.22.0 installer on arm64."
			fi
			;;
		esac
		return 0
	fi
	if [ -z "$OPT_VERSION" ]; then
		die "this copy of install.sh has no release version built in; pass --version vX.Y.Z (see $REPO_URL/releases)"
	fi
	die "--version must be a release tag like v1.2.3, not $OPT_VERSION"
}

# compare_installed_version: a newer VERSION than the installed binary's is
# an upgrade, the same one a repair; an older one is refused, since the
# newer binary may have migrated the database to a schema the older one
# doesn't know. Retained state without the active binary can only be repaired
# with the exact Release recorded when it was uninstalled.
compare_installed_version() {
	cv_installed=$(installed_version) || return 0
	require_release_binary "$cv_installed"
	if [ "$cv_installed" = "$VERSION" ]; then
		resolve_installed_layout
		say "Pantalan $VERSION is installed: repairing anything missing."
		return 0
	fi
	cv_newest=$(printf '%s\n%s\n' "$cv_installed" "$VERSION" | LC_ALL=C sort -V | tail -n 1)
	if [ "$cv_newest" = "$VERSION" ]; then
		check_upgrade_path "$cv_installed"
		[ -x "$HOST_ROOT$BIN" ] ||
			defer_upgrade 42 "Reinstall $cv_installed before Upgrading retained state."
		resolve_installed_layout upgrade
		if [ "$UPGRADE_RECEIPT_EXEMPT" -eq 1 ]; then
			say "This is a supported Upgrade into the bootstrap Release."
		else
			check_upgrade_receipt
		fi
		UPGRADED_FROM=$cv_installed
		say "Pantalan $cv_installed is installed: upgrading to $VERSION."
		return 0
	fi
	refuse_downgrade "$cv_installed"
}

# The policy is baked into the target installer and is never supplied by
# the caller, including the root runner or an older Pantalan binary.
check_upgrade_path() {
	cup_from=$1
	# Release preparation validates these literal words; do not evaluate them.
	# shellcheck disable=SC2086
	set -- $RELEASE_POLICY
	if [ "${1:-}" != "$VERSION" ] || [ -z "${2:-}" ]; then
		defer_upgrade 42 "$VERSION has no declared Upgrade policy."
	fi
	cup_bootstrap=$2
	shift 2
	for cup_source in "$@"; do
		if [ "$cup_source" = "$cup_from" ]; then
			if [ "$VERSION" = "$cup_bootstrap" ]; then
				UPGRADE_RECEIPT_EXEMPT=1
			fi
			return 0
		fi
	done
	if [ "$#" -eq 0 ]; then
		defer_upgrade 42 "No supported Upgrade path from $cup_from to $VERSION: $VERSION accepts no starting Releases."
	fi
	defer_upgrade 42 "Cannot Upgrade directly from $cup_from to $VERSION. First reach a supported starting Release ($*); see $REPO_URL/releases/tag/$VERSION for the required steps."
}

# Never prefer an old default tree to the single directory selected by the unit.
resolve_installed_layout() {
	[ ! -L "$HOST_ROOT$ENV_FILE" ] ||
		defer_upgrade 42 "The Pantalan EnvironmentFile is a symbolic link."
	vl_unit=$(systemctl show pantalan.service -p FragmentPath -p NeedDaemonReload -p EnvironmentFiles \
		-p Environment -p PassEnvironment -p UnsetEnvironment -p RootDirectory -p RootImage -p BindPaths \
		-p BindReadOnlyPaths -p TemporaryFileSystem -p ExecStart) ||
		defer_upgrade 42 "The installer could not inspect the installed pantalan.service."
	vl_environment=$(systemctl show-environment) ||
		defer_upgrade 42 "The installer could not inspect the systemd manager environment."
	vl_env_files=$(printf '%s\n' "$vl_unit" | sed -n 's/^EnvironmentFiles=//p')
	vl_fragment=$(printf '%s\n' "$vl_unit" | sed -n 's/^FragmentPath=//p')
	case "$vl_fragment" in
	"$UNIT_FILE" | '') ;;
	*) defer_upgrade 42 "The Pantalan unit is not in its installed location." ;;
	esac
	if [ "$vl_env_files" != "$ENV_FILE (ignore_errors=no)" ] &&
		{ [ -n "$vl_fragment" ] || [ -n "$vl_env_files" ]; }; then
		defer_upgrade 42 "The installer cannot verify pantalan.service: use the installed EnvironmentFile only."
	fi
	if [ "${1:-}" = upgrade ] &&
		{ [ -z "$vl_fragment" ] || ! printf '%s\n' "$vl_unit" | grep -Fxq 'NeedDaemonReload=no' ||
			{ ! printf '%s\n' "$vl_unit" | grep -Fq "ExecStart={ path=$BIN ; argv[]=$BIN serve ;" &&
				! printf '%s\n' "$vl_unit" | grep -Fq "ExecStart={ path=$BIN ; argv[]=$BIN recovery-boot ;" &&
				{ [ -z "$BOOTSTRAP_RETRY" ] || ! printf '%s\n' "$vl_unit" | grep -Fq 'ExecStart={ path=/bin/false ; argv[]=/bin/false ;'; }; }; }; then
		defer_upgrade 42 "The installer cannot verify pantalan.service. Reload systemd and check the unit and its drop-ins."
	fi
	if printf '%s\n%s\n' "$vl_unit" "$vl_environment" |
		grep -Eq '^PANTALAN_DATA_DIR=|^PassEnvironment=.*PANTALAN_DATA_DIR|^(RootDirectory|RootImage|BindPaths|BindReadOnlyPaths|TemporaryFileSystem)=.+'; then
		defer_upgrade 42 "The installer cannot verify inherited data settings or a systemd mount override."
	fi
	vl_assignments=$(printf '%s\n' "$vl_unit" | sed -n 's/^Environment=//p')
	if [ -z "$vl_fragment" ] && [ -z "$vl_assignments" ]; then
		# A missing main unit may be what repair or Local recovery must fix.
		# Do not infer the default directory from unparsed logical lines.
		vl_assignments=$(for vl_dropin in "$HOST_ROOT$DROPIN_DIR"/*.conf; do
			path_present "$vl_dropin" || continue
			[ -f "$vl_dropin" ] && [ ! -L "$vl_dropin" ] || exit 1
			awk '
				/^[[:space:]]*[#;]/ { next }
				/\\[[:space:]]*$/ { exit 1 }
				/^[[:space:]]*\[/ { service = $0 ~ /^[[:space:]]*\[Service\][[:space:]]*$/ }
				service && /^[[:space:]]*(EnvironmentFile|PassEnvironment|RootDirectory|RootImage|BindPaths|BindReadOnlyPaths|TemporaryFileSystem)[[:space:]]*=/ { exit 1 }
				service && sub(/^[[:space:]]*Environment[[:space:]]*=[[:space:]]*/, "") { print }
			' "$vl_dropin" || exit 1
		done) || defer_upgrade 42 "Cannot verify the persistent Pantalan drop-ins."
	fi
	vl_inline=$(printf '%s\n' "$vl_assignments" | awk '
		{
			while (match($0, /"([^"\\]|\\.)*"|[^[:space:]"]+/)) {
				word = substr($0, RSTART, RLENGTH)
				$0 = substr($0, RSTART + RLENGTH)
				gsub(/^"|"$/, "", word)
				if (sub(/^PANTALAN_DATA_DIR=/, "", word)) {
					if (word == "" || word ~ /\\/ || selected && dir != word) exit 1
					selected = 1
					dir = word
				}
			}
		}
		END { if (selected) print dir }') || defer_upgrade 42 "Cannot verify the inline Pantalan data directory."
	vl_file=
	if [ -e "$HOST_ROOT$ENV_FILE" ] && grep -Eq '^[[:space:]]*PANTALAN_DATA_DIR[[:space:]]*=' "$HOST_ROOT$ENV_FILE"; then
		# Let systemd parse its EnvironmentFile syntax; never source it as shell.
		vl_file=$(systemd-run --wait --pipe --collect --quiet -p "User=$SERVICE_USER" \
			-p NoNewPrivileges=yes -p "EnvironmentFile=$HOST_ROOT$ENV_FILE" \
			/usr/bin/printenv PANTALAN_DATA_DIR && printf '.') ||
			defer_upgrade 42 "Cannot read the Pantalan data directory from the EnvironmentFile."
		vl_file=${vl_file%'
.'}
		[ -n "$vl_file" ] || defer_upgrade 42 "PANTALAN_DATA_DIR is explicitly empty in the EnvironmentFile."
	fi
	if [ -n "$vl_file" ] && [ -n "$vl_inline" ] && [ "$vl_file" != "$vl_inline" ]; then
		defer_upgrade 42 "The Pantalan EnvironmentFile and unit disagree on PANTALAN_DATA_DIR."
	fi
	vl_selected=${vl_file:-${vl_inline:-$DEFAULT_DATA_DIR}}
	if [ "$vl_selected" != "$DEFAULT_DATA_DIR" ] &&
		printf '%s\n' "$vl_unit" | grep -q '^UnsetEnvironment=.*PANTALAN_DATA_DIR'; then
		defer_upgrade 42 "pantalan.service unsets its configured data directory."
	fi
	case "$vl_selected" in
	/*) ;;
	*) defer_upgrade 42 "PANTALAN_DATA_DIR must be an absolute path." ;;
	esac
	for vl_reserved in /etc /run /usr /proc /sys /dev "$LOCAL_RECOVERY_DIR" /var/lib/docker /var/lib/containerd; do
		case "$vl_selected/" in "$vl_reserved/"*) defer_upgrade 42 "PANTALAN_DATA_DIR overlaps a system or workload directory." ;; esac
		case "$vl_reserved/" in "$vl_selected/"*) defer_upgrade 42 "PANTALAN_DATA_DIR overlaps a system or workload directory." ;; esac
	done
	if [ "$vl_selected" = / ] ||
		[ "$(printf '%s' "$vl_selected" | LC_ALL=C tr -d '\000-\037\042\047\134\177%')" != "$vl_selected" ] ||
		[ "$(realpath -ms -- "$vl_selected")" != "$vl_selected" ] ||
		[ "$(realpath -m -- "$HOST_ROOT$vl_selected")" != "$HOST_ROOT$vl_selected" ]; then
		defer_upgrade 42 "PANTALAN_DATA_DIR is not a single canonical directory without symbolic links."
	fi
	vl_pid=$(systemctl show -p MainPID --value pantalan.service) ||
		defer_upgrade 42 "The installer could not inspect the running Pantalan service."
	case "$vl_pid" in
	'') [ -z "$vl_fragment" ] || defer_upgrade 42 "Cannot verify the running Pantalan service." ;;
	*[!0-9]*) defer_upgrade 42 "Cannot verify the running Pantalan service." ;;
	esac
	if [ -n "$vl_pid" ] && [ "$vl_pid" != 0 ]; then
		vl_result=0
		vl_live=$(grep -az '^PANTALAN_DATA_DIR=' "$HOST_ROOT/proc/$vl_pid/environ" 2>/dev/null && printf '.') || vl_result=$?
		if [ "$vl_result" -eq 2 ]; then
			vl_result=0
			vl_live=$(runuser -u "$SERVICE_USER" -- grep -az '^PANTALAN_DATA_DIR=' "$HOST_ROOT/proc/$vl_pid/environ" && printf '.') || vl_result=$?
		fi
		case "$vl_result" in
		0) vl_live=${vl_live#PANTALAN_DATA_DIR=}; vl_live=${vl_live%.} ;;
		1) vl_live= ;;
		*) defer_upgrade 42 "The installer could not verify the running Pantalan environment; retry when the service is stable." ;;
		esac
		[ "${vl_live:-$DEFAULT_DATA_DIR}" = "$vl_selected" ] ||
			defer_upgrade 42 "The running service and installed configuration use different data directories. Restart the configured service before retrying."
	fi
	DATA_DIR=$vl_selected
}

# This must run using the originating Release's state, before preflight or capture.
check_upgrade_receipt() {
	if cur_error=$(PANTALAN_DATA_DIR="$HOST_ROOT$DATA_DIR" "$HOST_ROOT$BIN" installation-backup require-receipt 2>&1); then
		return 0
	fi
	say "If you lost the Recovery Kit, replace the Recovery Kit before capturing and verifying a new Installation Backup." >&2
	say "Verify a copy off the Node and import its Verification receipt; S3 is not required." >&2
	defer_upgrade 43 "${cur_error:-The installed Release could not confirm a fresh Verification receipt.}"
}

# Publish only complete, root-owned reasons. Retain the first unresolved one.
suspend_automatic_upgrades() (
	path_present "$UPGRADE_SUSPENSION" && return 0
	su_tmp=$(mktemp "$CONFIG_DIR/.upgrade-suspended.XXXXXX") || return
	trap 'rm -f "$su_tmp"' EXIT
	printf '%s\n' "$1" >"$su_tmp" &&
		chmod 0644 "$su_tmp" && sync -f "$su_tmp" &&
		{ ln "$su_tmp" "$UPGRADE_SUSPENSION" || path_present "$UPGRADE_SUSPENSION"; } &&
		sync -f "$CONFIG_DIR"
)

# A catchable failure records its step in on_exit. A power loss or SIGKILL
# instead leaves this locked marker, which becomes readable as a failure.
begin_upgrade_attempt() {
	bu_config=$HOST_ROOT$CONFIG_DIR
	[ -d "$bu_config" ] || defer_upgrade 42 "The installed configuration directory is missing."
	path_present "$HOST_ROOT$UPGRADE_SUSPENSION" || path_present "$HOST_ROOT$UPGRADE_SUSPENSION.attempt" || {
		bu_tmp=$(mktemp "$bu_config/.upgrade-attempt.XXXXXX")
		exec 6<>"$bu_tmp"
		flock -x 6
		printf '%s\n' "The Upgrade from $UPGRADED_FROM to $VERSION was interrupted. Check the service and installer logs before resuming." >&6
		chmod 0644 "$bu_tmp"
		sync -f "$bu_tmp"
		mv -f "$bu_tmp" "$HOST_ROOT$UPGRADE_SUSPENSION.attempt"
		sync -f "$bu_config"
		UPGRADE_ATTEMPT=1
	}
	UPGRADE_STARTED=1
}

# The root runner recognizes these preflight exits as deferrals, not failures.
defer_upgrade() {
	UPGRADE_DEFERRED=1
	say "pantalan-install: Upgrade deferred: $2 Nothing was changed." >&2
	exit "$1"
}

# An older binary alone is not a rollback; explain the explicit recovery path.
refuse_downgrade() {
	{
		say "pantalan-install: Pantalan $1 is installed, and $VERSION is older. Nothing was changed."
		say "To restore a Local recovery point, run sudo $RECOVERY_BIN list and see $REPO_URL/blob/main/docs/installation.md#rolling-back"
		say "If no point is usable, fence the original Node and restore an Installation Backup on a clean Node."
	} >&2
	exit 1
}

# resolve_dashboard_port: --dashboard-port, which must be usable, else the
# port the env file says, else the default. A default that can't be used
# is never swapped for another port silently: at a terminal the operator is
# asked, with the next usable port suggested; with no terminal the run
# stops and names the flag.
resolve_dashboard_port() {
	# An installed Node's port is the one its env file says; a flag that
	# disagrees stops the run instead of silently losing to it.
	rd_stored=$(env_setting PANTALAN_DASHBOARD_ADDR)
	rd_stored_port=${rd_stored##*:}
	if [ -n "$OPT_DASHBOARD_PORT" ] && [ -n "$rd_stored" ] && [ "$OPT_DASHBOARD_PORT" != "$rd_stored_port" ]; then
		die "--dashboard-port $OPT_DASHBOARD_PORT disagrees with PANTALAN_DASHBOARD_ADDR=$rd_stored in $ENV_FILE, and a re-run never overwrites your settings. Nothing was changed. To change it, edit $ENV_FILE, then systemctl restart pantalan (or run this again without --dashboard-port, which restarts it and moves the firewall rule too)."
	fi
	DASHBOARD_PORT=${OPT_DASHBOARD_PORT:-${rd_stored_port:-$DEFAULT_DASHBOARD_PORT}}
	rd_problem=$(dashboard_port_problem "$DASHBOARD_PORT")
	[ -n "$rd_problem" ] || return 0
	[ -z "$OPT_DASHBOARD_PORT" ] || die "--dashboard-port $DASHBOARD_PORT: $rd_problem. Choose another port."
	if [ -n "$rd_stored" ]; then
		die "PANTALAN_DASHBOARD_ADDR=$rd_stored in $ENV_FILE: $rd_problem. Free the port, or edit $ENV_FILE, then run this again."
	fi
	rd_free=$(next_dashboard_port "$DASHBOARD_PORT")
	if ! have_tty; then
		die "$rd_problem, and it's the Dashboard's default port. Choose another with --dashboard-port N, e.g. --dashboard-port $rd_free"
	fi
	say "The Dashboard's default port can't be used: $rd_problem." >/dev/tty
	while :; do
		rd_answer=$(ask "Dashboard port [$rd_free]: ")
		DASHBOARD_PORT=${rd_answer:-$rd_free}
		rd_answer_problem=$(dashboard_port_problem "$DASHBOARD_PORT")
		[ -n "$rd_answer_problem" ] || break
		say "$rd_answer_problem." >/dev/tty
	done
	say "Dashboard: port $DASHBOARD_PORT, chosen at the terminal ($rd_problem)."
}

# dashboard_port_problem PORT: why PORT can't be the Dashboard's port, or
# nothing when it can. A port Pantalan already holds is its own, from an
# earlier run.
dashboard_port_problem() {
	case $1 in
	'' | 0* | *[!0-9]* | ??????*)
		say "$1 isn't a port number"
		return 0
		;;
	esac
	if [ "$1" -gt 65535 ]; then
		say "$1 isn't a port number: they go up to 65535"
	elif [ "$1" -eq "$(proxy_port)" ]; then
		say "port $1 is the app proxy's"
	elif [ "$1" -eq "$(admin_tools_port)" ]; then
		say "port $1 is the Databases' admin tools'"
	elif [ "$1" -eq "$(proxy_tls_port)" ]; then
		say "port $1 is kept for app HTTPS"
	elif in_list "$1" "$SSH_PORTS"; then
		say "SSH listens on port $1, and the Dashboard can't share it"
	elif [ "$1" -lt 1024 ]; then
		say "port $1 is below 1024, where system services live"
	else
		dp_holder=$(port_holder "$1")
		case $dp_holder in
		'' | pantalan) ;;
		*) say "port $1 is in use by $dp_holder" ;;
		esac
	fi
}

# proxy_port: the app proxy's port, from PANTALAN_PROXY_ADDR in the env
# file when it's set there, else the service's default, 80.
proxy_port() {
	pp_addr=$(env_setting PANTALAN_PROXY_ADDR)
	pp_port=${pp_addr##*:}
	case $pp_port in
	'' | *[!0-9]*) say 80 ;;
	*) say "$pp_port" ;;
	esac
}

# proxy_tls_port: the app proxy's HTTPS port, or the service's default.
proxy_tls_port() {
	pt_addr=$(env_setting PANTALAN_PROXY_TLS_ADDR)
	pt_port=${pt_addr##*:}
	case $pt_port in
	'' | *[!0-9]*) say 443 ;;
	*) say "$pt_port" ;;
	esac
}

# admin_tools_port: the port of the Databases' admin tools (pgAdmin, phpMyAdmin), the
# Dashboard's second port, from PANTALAN_ADMIN_TOOLS_ADDR in the env file
# when it's set there, else the service's default, 8444.
admin_tools_port() {
	at_addr=$(env_setting PANTALAN_ADMIN_TOOLS_ADDR)
	at_port=${at_addr##*:}
	case $at_port in
	'' | *[!0-9]*) say 8444 ;;
	*) say "$at_port" ;;
	esac
}

# next_dashboard_port PORT: the first port after PORT the Dashboard can use.
next_dashboard_port() {
	nd_port=$(($1 + 1))
	while [ "$nd_port" -le 65535 ]; do
		if [ -z "$(dashboard_port_problem "$nd_port")" ]; then
			say "$nd_port"
			return 0
		fi
		nd_port=$((nd_port + 1))
	done
}

# classify_docker: no Docker at all is installed later; Docker CE 28 or
# newer from Docker's repo with a daemon that answers is used as it is;
# anything else is the operator's to sort out, and nothing is removed.
classify_docker() {
	if pkg_installed docker-ce; then
		cd_version=$(pkg_version docker-ce)
		cd_major=${cd_version#*:}
		cd_major=${cd_major%%.*}
		case $cd_major in
		'' | *[!0-9]*) die "can't tell which docker-ce $cd_version is" ;;
		esac
		if [ "$cd_major" -lt "$MIN_DOCKER_MAJOR" ]; then
			die "docker-ce $cd_version is installed, and Pantalan needs $MIN_DOCKER_MAJOR or newer. Pantalan never upgrades an existing Docker: upgrade it yourself (https://docs.docker.com/engine/install/$OS_ID/), then run this again."
		fi
		docker_responds || die "docker-ce $cd_version is installed but the Docker daemon doesn't answer. Check \`systemctl status docker\`, then run this again."
		docker_has_buildx || die "Docker's buildx plugin is missing: install docker-buildx-plugin, then run this again"
		DOCKER_STATE=ok
		say "Docker: docker-ce $cd_version is installed and running; using it as it is."
		return 0
	fi
	for cd_pkg in docker.io podman-docker docker-engine; do
		if pkg_installed "$cd_pkg"; then
			die "$cd_pkg is installed. Pantalan needs Docker CE from Docker's apt repository ($MIN_DOCKER_MAJOR or newer) and never removes a Docker for you. Migrate off $cd_pkg (https://docs.docker.com/engine/install/$OS_ID/), then run this again."
		fi
	done
	if snap_docker || docker_responds; then
		die "a Docker that isn't Docker CE from Docker's apt repository is installed (snap, or installed by hand). Pantalan never removes a Docker for you. Replace it with Docker CE $MIN_DOCKER_MAJOR or newer (https://docs.docker.com/engine/install/$OS_ID/), then run this again."
	fi
	DOCKER_STATE=missing
	say "Docker: not installed; Docker CE will be installed from Docker's apt repository."
}

# check_port PORT WHY: PORT must be free, or held by Pantalan itself.
check_port() {
	cp_holder=$(port_holder "$1")
	case $cp_holder in
	'' | pantalan) ;;
	*) die "port $1 is in use by $cp_holder, and $2" ;;
	esac
}

# ---------------------------------------------------------------------------
# Step 2: download and verify release assets.

# A different Release may not speak this installer's helper protocol.
# Run its own verified installer before touching the host (even the log).
run_release_installer() {
	lock_installer
	refuse_ordinary_restore pending
	check_tools
	TMP_DIR=$(mktemp -d /tmp/pantalan-install.XXXXXX)
	trap on_exit EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	ri_base=$RELEASE_BASE_URL/$VERSION
	ri_installed=$(installed_version || :)
	ri_upgrade=
	if [ -n "$ri_installed" ]; then
		require_release_binary "$ri_installed"
		if [ "$ri_installed" != "$VERSION" ]; then
			[ "$(printf '%s\n%s\n' "$ri_installed" "$VERSION" | LC_ALL=C sort -V | tail -n 1)" = "$VERSION" ] ||
				refuse_downgrade "$ri_installed"
			ri_upgrade=1
		fi
	fi
	step "Checking the Release policy"
	fetch "$ri_base/SHA256SUMS" "$TMP_DIR/SHA256SUMS"
	if [ -n "$ri_upgrade" ]; then
		grep -Eq '^[0-9a-f]{64}  upgrade-path$' "$TMP_DIR/SHA256SUMS" ||
			defer_upgrade 42 "$VERSION has no declared Upgrade policy."
		fetch "$ri_base/upgrade-path" "$TMP_DIR/upgrade-path"
		ri_sum=$(cd "$TMP_DIR" && sha256sum upgrade-path)
		grep -Fxq "$ri_sum" "$TMP_DIR/SHA256SUMS" ||
			defer_upgrade 42 "Could not verify the Upgrade policy for $VERSION."
		RELEASE_POLICY=$(cat "$TMP_DIR/upgrade-path")
		compare_installed_version
		refuse_ordinary_restore
		check_upgrade_work_source
		begin_upgrade_attempt
	fi
	step "Downloading the installer for $VERSION"
	fetch "$ri_base/install.sh" "$TMP_DIR/install.sh"
	ri_sum=$(cd "$TMP_DIR" && sha256sum install.sh)
	grep -Fxq "$ri_sum" "$TMP_DIR/SHA256SUMS" ||
		die "checksum mismatch for install.sh in $VERSION. Nothing was installed."
	grep -Fxq "DEFAULT_VERSION=$VERSION" "$TMP_DIR/install.sh" ||
		die "install.sh from $VERSION doesn't declare that release. Nothing was installed."
	if [ -n "$ri_upgrade" ]; then
		grep -Fxq "RELEASE_POLICY='$RELEASE_POLICY'" "$TMP_DIR/install.sh" ||
			defer_upgrade 42 "The installer and published policy for $VERSION do not match."
	fi
	# The checked installer inherits the lock and still applies its own checks.
	ri_status=0
	sh -s -- "$@" <"$TMP_DIR/install.sh" || ri_status=$?
	case "$ri_status" in
	42 | 43 | 44 | 45) UPGRADE_DEFERRED=1 ;;
	esac
	return "$ri_status"
}

download_release() {
	dr_asset=pantalan_${VERSION}_linux_${ARCH}
	say "Downloading Pantalan $VERSION for linux/$ARCH from $RELEASE_BASE_URL/$VERSION/"
	fetch "$RELEASE_BASE_URL/$VERSION/$dr_asset" "$TMP_DIR/$dr_asset"
	fetch "$RELEASE_BASE_URL/$VERSION/SHA256SUMS" "$TMP_DIR/SHA256SUMS"
	# --ignore-missing skips the other arch's binary, so check that ours was
	# listed at all.
	awk -v f="$dr_asset" '$2 == f || $2 == "*" f { found = 1 } END { exit !found }' "$TMP_DIR/SHA256SUMS" ||
		die "SHA256SUMS for $VERSION doesn't list $dr_asset. Nothing was installed."
	(cd "$TMP_DIR" && sha256sum -c --ignore-missing --quiet SHA256SUMS) ||
		die "checksum mismatch for $dr_asset: the download is corrupt or was tampered with. Nothing was installed."
	chmod 0755 "$TMP_DIR/$dr_asset"
	NEW_BIN=$TMP_DIR/$dr_asset
	dr_reports=$("$NEW_BIN" version) || die "the downloaded $dr_asset doesn't run on this Node"
	[ "$dr_reports" = "$VERSION" ] || die "the downloaded $dr_asset says it is $dr_reports, not $VERSION"
	say "Verified $dr_asset against SHA256SUMS."
}

# download_railpack downloads the pinned railpack into TMP_DIR and checks
# it against its pinned checksum.
download_railpack() {
	case $ARCH in
	amd64) dp_target=x86_64 dp_sum=$RAILPACK_SHA256_AMD64 ;;
	arm64) dp_target=arm64 dp_sum=$RAILPACK_SHA256_ARM64 ;;
	esac
	dp_asset=railpack-v$RAILPACK_VERSION-$dp_target-unknown-linux-musl.tar.gz
	say "Downloading Railpack $RAILPACK_VERSION for linux/$ARCH"
	fetch "$RAILPACK_URL/v$RAILPACK_VERSION/$dp_asset" "$TMP_DIR/$dp_asset"
	printf '%s  %s\n' "$dp_sum" "$TMP_DIR/$dp_asset" | sha256sum -c --quiet >/dev/null 2>&1 ||
		die "checksum mismatch for $dp_asset: the download is corrupt or was tampered with. Nothing was installed."
	tar -xzf "$TMP_DIR/$dp_asset" -C "$TMP_DIR" railpack || die "couldn't unpack railpack from $dp_asset"
	NEW_RAILPACK=$TMP_DIR/railpack
	say "Verified $dp_asset against its pinned checksum."
}

# A server that accepts the connection and then sends nothing would hang
# curl forever: --speed-limit/--speed-time give up on a download that moves
# under 1 KiB/s for 60 s, and --retry tries a stalled one again.
fetch() {
	curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1024 --speed-time 60 \
		-o "$2" "$1" || die "couldn't download $1 (no answer, or too slow, after 4 tries)"
}

# ---------------------------------------------------------------------------
# Step 3: collect what's missing, and check it with the downloaded binary.

collect_inputs() {
	if admin_exists; then
		say "An Admin ($EXISTING_ADMIN) already exists; keeping it."
		ci_wanted=$(printf '%s' "$OPT_ADMIN_USER" | tr '[:upper:]' '[:lower:]')
		if [ -n "$ci_wanted" ] && [ "$ci_wanted" != "$EXISTING_ADMIN" ]; then
			warn "--admin-user $OPT_ADMIN_USER is ignored: the Admin $EXISTING_ADMIN already exists and is kept, since a Node has one Admin and a re-run never replaces it"
		fi
		return 0
	fi
	ADMIN_USER=$OPT_ADMIN_USER
	if [ -z "$ADMIN_USER" ]; then
		have_tty || die "--admin-user is required: there's no terminal to ask on. Pass it, e.g. $(run_again --admin-user alice)"
		ADMIN_USER=$(ask "Admin username: ")
	fi
	while ! ci_problem=$("$NEW_BIN" admin create --username "$ADMIN_USER" --check 2>&1); do
		ci_problem=${ci_problem#pantalan: }
		have_tty || die "--admin-user $ADMIN_USER: $ci_problem"
		say "$ci_problem" >/dev/tty
		ADMIN_USER=$(ask "Admin username: ")
	done
}

# admin_exists: is there an Admin in the database already? If so, its
# username goes in EXISTING_ADMIN. Asks the downloaded binary, whose
# `admin show` only reads: it opens the database read-only, never migrates
# or snapshots it, and refuses a schema newer than it knows. So this, like
# every check, changes nothing on disk.
admin_exists() {
	[ -f "$DATA_DIR/pantalan.db" ] || return 1
	ae_code=0
	EXISTING_ADMIN=$(PANTALAN_DATA_DIR="$DATA_DIR" "$NEW_BIN" admin show 2>"$TMP_DIR/admin-show.err") || ae_code=$?
	case $ae_code in
	0) return 0 ;;
	3) return 1 ;;
	*)
		cat "$TMP_DIR/admin-show.err" >&2
		die "couldn't check whether an Admin exists"
		;;
	esac
}

# Capture the originating Release after the target downloads and every
# eligibility/refusal check, but before changing the installed service.
fetch_prior_checksum() {
	cr_asset=pantalan_${UPGRADED_FROM}_linux_${ARCH}
	fetch "$RELEASE_BASE_URL/$UPGRADED_FROM/SHA256SUMS" "$TMP_DIR/prior-sums"
	PRIOR_CHECKSUM=$(awk -v asset="$cr_asset" '
		$2 == asset || $2 == "*" asset { sum = $1; matches++ }
		END { if (matches == 1) print sum; else exit 1 }
	' "$TMP_DIR/prior-sums") || die "could not verify the installed $UPGRADED_FROM binary: SHA256SUMS must list $cr_asset exactly once"
}

capture_recovery_point() {
	set -- local-recovery capture "$UPGRADED_FROM" "$PRIOR_CHECKSUM"
	[ "$UPGRADE_RECEIPT_EXEMPT" -eq 0 ] || set -- "$@" "$VERSION"
	PANTALAN_DATA_DIR="$DATA_DIR" "$NEW_BIN" "$@" ||
		die "could not capture and validate a Local recovery point. The installed Release was not changed; check the error above and retry."
}

# ---------------------------------------------------------------------------
# Step 4: packages.

install_packages() {
	ip_missing=
	for ip_pkg in git ca-certificates; do
		pkg_installed "$ip_pkg" || ip_missing="$ip_missing $ip_pkg"
	done
	if [ -n "$ip_missing" ]; then
		say "Installing$ip_missing"
		quietly apt-get update
		# shellcheck disable=SC2086 # one word per package
		quietly apt_install $ip_missing
	fi
	ensure_docker
}

# ensure_docker installs Docker CE when classify_docker found none, and has
# it running.
ensure_docker() {
	[ "$DOCKER_STATE" = ok ] || install_docker
	quietly systemctl enable --now docker.service
	wait_for_docker
}

apt_install() {
	DEBIAN_FRONTEND=noninteractive apt-get install -y -q --no-install-recommends "$@"
}

# install_docker follows https://docs.docker.com/engine/install/debian/ (and
# /ubuntu/): Docker's key and deb822 source, then its packages.
install_docker() {
	say "Installing Docker CE from Docker's apt repository"
	install -m 0755 -d /etc/apt/keyrings
	fetch "https://download.docker.com/linux/$OS_ID/gpg" /etc/apt/keyrings/docker.asc
	chmod a+r /etc/apt/keyrings/docker.asc
	cat >/etc/apt/sources.list.d/docker.sources <<EOF
Types: deb
URIs: https://download.docker.com/linux/$OS_ID
Suites: $OS_CODENAME
Components: stable
Architectures: $ARCH
Signed-By: /etc/apt/keyrings/docker.asc
EOF
	# Only a Docker installed here gets live-restore, so app containers keep
	# running through Docker upgrades. An existing daemon.json is the
	# operator's.
	if [ ! -e /etc/docker/daemon.json ]; then
		install -m 0755 -d /etc/docker
		printf '{\n  "live-restore": true\n}\n' >/etc/docker/daemon.json
	fi
	quietly apt-get update
	quietly apt_install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
}

wait_for_docker() {
	wd_i=0
	until docker_responds; do
		wd_i=$((wd_i + 1))
		[ "$wd_i" -lt 30 ] || die "Docker doesn't answer. Check \`systemctl status docker\`."
		sleep 1
	done
	say "Docker $(docker version --format '{{.Server.Version}}') is running."
}

# ---------------------------------------------------------------------------
# Step 5: the service user, directories, env file and binary.

check_upgrade_work_source() {
	if [ "$("$HOST_ROOT$BIN" local-recovery work-lock 2>/dev/null || :)" = pantalan-upgrade-lock-v1 ]; then
		UPGRADE_WORK_GATE=1
	else
		check_legacy_upgrade_work
	fi
}

check_legacy_upgrade_work() {
	[ "$UPGRADE_RECEIPT_EXEMPT" -eq 1 ] ||
		defer_upgrade 45 "This source lacks the installer work lock."
	# The older managed runner was already admitted by its service's
	# work exclusion. Direct SSH needs a stopped controller.
	if [ -n "${INVOCATION_ID:-}" ] &&
		[ "$INVOCATION_ID" = "$(systemctl show -p InvocationID --value pantalan-upgrade.service)" ] &&
		[ "$(cat "$DATA_DIR/upgrade-request" 2>/dev/null || :)" = "$VERSION" ]; then
		return 0
	fi
	[ "$(systemctl show -p ActiveState --value pantalan.service)" = inactive ] ||
		defer_upgrade 45 "This source cannot drain work for a live SSH Upgrade. Finish builds, Backups and restores and stop pantalan.service before entering the bootstrap Release."
	case "$(systemctl show -p ActiveState --value pantalan-upgrade.service)" in
	inactive | failed) ;;
	*) defer_upgrade 45 "The older Upgrade runner is still busy. Wait for it before entering the bootstrap Release." ;;
	esac
	! path_present "$DATA_DIR/upgrade-request" ||
		defer_upgrade 45 "An older Upgrade request still exists. Let the older Upgrade runner finish before retrying."
}

# Builds, Backups and restores in the service hold shared locks here.
lock_upgrade_work() {
	if [ -z "$UPGRADE_WORK_GATE" ]; then
		check_legacy_upgrade_work
		return
	fi
	exec 9<"$CONFIG_DIR"
	flock -w 900 9 ||
		defer_upgrade 45 "Builds, Backups or restores are still running. Let them finish and try again."
}

lock_installation_state() {
	exec 8<"$DATA_DIR"
	if ! flock -w 900 8; then
		[ -z "$UPGRADED_FROM" ] || defer_upgrade 45 "Another operation on $DATA_DIR has not finished; try again."
		die "another operation on $DATA_DIR has not finished; try again"
	fi
	lis_locked=$(stat -Lc '%d:%i' /proc/self/fd/8) || die "could not identify the locked data directory"
	lis_current=$(stat -Lc '%d:%i' "$DATA_DIR" 2>/dev/null) || lis_current=
	[ "$lis_current" = "$lis_locked" ] || die "$DATA_DIR changed while waiting for its lock; try again"
	STATE_LOCK_HELD=1
}

refuse_recovery_install() {
	if [ -e "$DATA_DIR/recovery-mode" ] || [ -L "$DATA_DIR/recovery-mode" ]; then
		[ -z "$BOOTSTRAP_RETRY" ] || return 0
		[ -z "$UPGRADED_FROM" ] || defer_upgrade 42 "Finish Recovery Mode before Upgrading."
		die "this installation is in Recovery Mode; the regular installer cannot change it"
	fi
}

ensure_service_user() {
	if ! getent passwd "$SERVICE_USER" >/dev/null; then
		useradd --system --user-group --home-dir "$DATA_DIR" --no-create-home \
			--shell /usr/sbin/nologin --comment "${1:-Pantalan service}" "$SERVICE_USER"
	fi
	[ $# -eq 0 ] || restore_check_account "$1" required
	# The docker group is effectively root: the unit's hardening is defence
	# in depth, not a boundary.
	usermod --append --groups docker "$SERVICE_USER"
}

# Release the directory flock before running commands that migrate the database
# or restarting the service, which also takes it during startup.
setup_files() (
	ensure_service_user
	install -d -m 0750 -o "$SERVICE_USER" -g "$SERVICE_USER" "$DATA_DIR"
	[ -n "$STATE_LOCK_HELD" ] || lock_installation_state
	refuse_recovery_install
	# Keep a separate verified copy before changing the active installation.
	install -m 0700 -o root -g root "$NEW_BIN" "$RECOVERY_BIN.new"
	sync "$RECOVERY_BIN.new"
	mv -f "$RECOVERY_BIN.new" "$RECOVERY_BIN"
	sync "${RECOVERY_BIN%/*}"
	install -d -m 0750 -o root -g "$SERVICE_USER" "$CONFIG_DIR"
	write_env_file
	add_env_setting PANTALAN_FIREWALL "$FIREWALL_MODE"
	chown "root:$SERVICE_USER" "$ENV_FILE"
	chmod 0640 "$ENV_FILE"
	# Replaced atomically: a rename within /usr/local/bin.
	install -m 0755 -o root -g root "$NEW_BIN" "$BIN.new"
	mv -f "$BIN.new" "$BIN"
	rm -f "$RETAINED_RELEASE"
	install -m 0755 -o root -g root "$NEW_RAILPACK" "$RAILPACK_BIN.new"
	mv -f "$RAILPACK_BIN.new" "$RAILPACK_BIN"
)

# write_env_file writes the service's settings once, with a new Admin Token
# that is never printed.
write_env_file() {
	[ ! -e "$ENV_FILE" ] || return 0
	we_token=$(od -An -N32 -tx1 /dev/urandom | tr -d ' \n')
	[ ${#we_token} -eq 64 ] || die "couldn't generate an Admin Token"
	(
		umask 027
		cat >"$ENV_FILE.new" <<EOF
# Pantalan's settings, read by pantalan.service. After editing:
#   sudo systemctl restart pantalan
PANTALAN_ADMIN_TOKEN=$we_token
PANTALAN_DASHBOARD_ADDR=:$DASHBOARD_PORT
# Installer only (the service ignores it): ufw, or off to leave the firewall
# alone. Once installed, a run keeps the rules of Pantalan's ports matched
# to these settings, and leaves ufw on or off and SSH's rules as they are.
PANTALAN_FIREWALL=$FIREWALL_MODE
EOF
	)
	chown "root:$SERVICE_USER" "$ENV_FILE.new"
	mv -f "$ENV_FILE.new" "$ENV_FILE"
	say "Wrote $ENV_FILE with a new Admin Token."
}

# add_env_setting KEY VALUE appends KEY to an env file written before KEY
# existed (by an older installer); one that has it is left as it is.
add_env_setting() {
	grep -q "^$1=" "$ENV_FILE" && return 0
	printf '%s=%s\n' "$1" "$2" >>"$ENV_FILE"
	say "Added $1=$2 to $ENV_FILE."
}

# ---------------------------------------------------------------------------
# Step 6: the Admin, when there is none.

ensure_admin() {
	ea_code=0
	PANTALAN_DATA_DIR="$DATA_DIR" "$BIN" admin show >/dev/null 2>"$TMP_DIR/admin.err" || ea_code=$?
	case $ea_code in
	0) return 0 ;;
	3) ;;
	*)
		cat "$TMP_DIR/admin.err" >&2
		die "couldn't check whether an Admin exists"
		;;
	esac
	# stdout is the password alone; it stays out of the log.
	ADMIN_PASSWORD=$(PANTALAN_DATA_DIR="$DATA_DIR" "$BIN" admin create --username "$ADMIN_USER" 2>"$TMP_DIR/admin.err") || {
		cat "$TMP_DIR/admin.err" >&2
		die "couldn't create the Admin $ADMIN_USER"
	}
	ADMIN_USER=$(PANTALAN_DATA_DIR="$DATA_DIR" "$BIN" admin show)
	ADMIN_CREATED=1
	say "Created the Admin $ADMIN_USER."
}

# ---------------------------------------------------------------------------
# Step 7: the unit, and the service answering on HTTPS.

start_service() {
	write_unit
	write_upgrade_units
	write_firewall_units
	write_ssh_protection_units
	write_ssh_status_units
	write_volume_capture_units
	systemctl daemon-reload
	systemctl enable --quiet pantalan.service
	# Without it an Upgrade from the Dashboard would wait for nothing.
	systemctl enable --quiet --now pantalan-upgrade.path ||
		die "pantalan-upgrade.path didn't start: see systemctl status pantalan-upgrade.path"
	systemctl enable --quiet pantalan-firewall.socket
	# Restarted, so that a unit this run changed takes effect.
	systemctl restart pantalan-firewall.socket ||
		die "pantalan-firewall.socket didn't start: see systemctl status pantalan-firewall.socket"
	systemctl enable --quiet pantalan-ssh-protection.socket
	systemctl restart pantalan-ssh-protection.socket ||
		die "pantalan-ssh-protection.socket didn't start: see systemctl status pantalan-ssh-protection.socket"
	systemctl enable --quiet pantalan-ssh-status.socket
	systemctl restart pantalan-ssh-status.socket ||
		die "pantalan-ssh-status.socket didn't start: see systemctl status pantalan-ssh-status.socket"
	systemctl enable --quiet pantalan-volume-capture.socket
	systemctl restart pantalan-volume-capture.socket ||
		die "pantalan-volume-capture.socket didn't start: see systemctl status pantalan-volume-capture.socket"
	systemctl restart pantalan.service
	wait_for_dashboard
	FINGERPRINT=$(PANTALAN_DATA_DIR="$DATA_DIR" "$BIN" tls fingerprint)
}

# write_unit overwrites the unit on every run; local changes belong in
# pantalan.service.d/ drop-ins.
write_unit() {
	if [ -n "$BOOTSTRAP_RETRY" ]; then
		print_unit notify recovery-boot >"$UNIT_FILE.new"
	else
		print_unit simple serve >"$UNIT_FILE.new"
	fi
	chmod 0644 "$UNIT_FILE.new"
	mv -f "$UNIT_FILE.new" "$UNIT_FILE"
	rm -f "$LOCAL_RECOVERY_DROPIN"
}

print_unit() {
	pu_data_environment=
	if [ "$DATA_DIR" != "$DEFAULT_DATA_DIR" ]; then
		pu_data_environment="Environment=\"PANTALAN_DATA_DIR=$DATA_DIR\"
"
	fi
	cat <<EOF
# Written by the Pantalan installer and replaced on every run. Put your own
# changes in /etc/systemd/system/pantalan.service.d/*.conf.
[Unit]
Description=Pantalan
Documentation=$REPO_URL
Wants=network-online.target docker.service
After=network-online.target docker.service

[Service]
Type=$1
User=$SERVICE_USER
Group=$SERVICE_USER
EnvironmentFile=$ENV_FILE
${pu_data_environment}ExecStart=$BIN $2
Restart=on-failure
RestartSec=2s
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE
NoNewPrivileges=yes
ProtectSystem=strict
ReadWritePaths="$DATA_DIR"
PrivateTmp=yes

[Install]
WantedBy=multi-user.target
EOF
}

# write_upgrade_units overwrites, on every run like the service's unit, the
# units that run `pantalan upgrade` as root when the service writes
# $DATA_DIR/upgrade-request. That runs the requested Release's installer:
# what is run comes from the release URL, checked against SHA256SUMS.
write_upgrade_units() {
	cat >"$UPGRADE_PATH_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Pantalan Upgrade requests from the Dashboard
Documentation=$REPO_URL

[Path]
PathExists=$DATA_DIR/upgrade-request
PathExists=$DATA_DIR/upgrade-resume-request

[Install]
WantedBy=multi-user.target
EOF
	cat >"$UPGRADE_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Pantalan Upgrade, as the Dashboard requested
Documentation=$REPO_URL

[Service]
Type=oneshot
Environment="PANTALAN_DATA_DIR=$DATA_DIR"
ExecStart=$BIN upgrade
TimeoutStartSec=30min
EOF
	chmod 0644 "$UPGRADE_PATH_UNIT.new" "$UPGRADE_UNIT.new"
	mv -f "$UPGRADE_PATH_UNIT.new" "$UPGRADE_PATH_UNIT"
	mv -f "$UPGRADE_UNIT.new" "$UPGRADE_UNIT"
	rm -f "$UPGRADE_PATH_UNIT.d/zz-pantalan-local-recovery.conf" "$UPGRADE_UNIT.d/zz-pantalan-local-recovery.conf"
}

# write_firewall_units overwrites, on every run like the service's unit, the
# units of the Firewall's root helper. Only $SERVICE_USER may connect; each
# connection is one request, answered by a `pantalan firewall` of its own,
# which reads the Required ports from $ENV_FILE as it is then.
write_firewall_units() {
	cat >"$FIREWALL_SOCKET_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Pantalan's root helper for the Firewall
Documentation=$REPO_URL

[Socket]
ListenStream=/run/pantalan-firewall.sock
SocketUser=$SERVICE_USER
SocketGroup=$SERVICE_USER
SocketMode=0600
Accept=yes
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF
	cat >"$FIREWALL_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Pantalan's root helper for the Firewall, answering the service
Documentation=$REPO_URL
CollectMode=inactive-or-failed

[Service]
EnvironmentFile=$ENV_FILE
ExecStart=$BIN firewall
StandardInput=socket
StandardOutput=socket
StandardError=journal
EOF
	chmod 0644 "$FIREWALL_SOCKET_UNIT.new" "$FIREWALL_UNIT.new"
	mv -f "$FIREWALL_SOCKET_UNIT.new" "$FIREWALL_SOCKET_UNIT"
	mv -f "$FIREWALL_UNIT.new" "$FIREWALL_UNIT"
}

# Listening grants no protection until the Admin explicitly enables the jail.
write_ssh_protection_units() {
	cat >"$SSH_PROTECTION_SOCKET_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Pantalan SSH brute-force protection socket

[Socket]
ListenStream=/run/pantalan-ssh-protection.sock
SocketUser=$SERVICE_USER
SocketGroup=$SERVICE_USER
SocketMode=0600
Accept=yes
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF
	cat >"$SSH_PROTECTION_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Manage Pantalan's SSH brute-force protection
CollectMode=inactive-or-failed

[Service]
Type=oneshot
ExecStart=$BIN ssh-protection
StandardInput=socket
StandardOutput=socket
StandardError=journal
TimeoutStartSec=150s
EOF
	chmod 0644 "$SSH_PROTECTION_SOCKET_UNIT.new" "$SSH_PROTECTION_UNIT.new"
	mv -f "$SSH_PROTECTION_SOCKET_UNIT.new" "$SSH_PROTECTION_SOCKET_UNIT"
	mv -f "$SSH_PROTECTION_UNIT.new" "$SSH_PROTECTION_UNIT"
}

# The socket grants the Dashboard one typed, Node-local SSH operation.
write_ssh_status_units() {
	cat >"$SSH_STATUS_SOCKET_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Pantalan SSH sign-in status socket

[Socket]
ListenStream=/run/pantalan-ssh-status.sock
SocketUser=$SERVICE_USER
SocketGroup=$SERVICE_USER
SocketMode=0600
Accept=yes
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF
	cat >"$SSH_STATUS_UNIT.new" <<EOF
# Written by the Pantalan installer and replaced on every run.
[Unit]
Description=Read or change OpenSSH sign-in settings for Pantalan
CollectMode=inactive-or-failed

[Service]
Type=oneshot
ExecStart=$BIN ssh-status
StandardInput=socket
StandardOutput=socket
StandardError=journal
NoNewPrivileges=yes
ProtectSystem=strict
StateDirectory=pantalan-ssh
StateDirectoryMode=0700
ReadWritePaths=-/etc/ssh/sshd_config.d /etc/systemd/system /run
TimeoutStartSec=45s
EOF
	chmod 0644 "$SSH_STATUS_SOCKET_UNIT.new" "$SSH_STATUS_UNIT.new"
	mv -f "$SSH_STATUS_SOCKET_UNIT.new" "$SSH_STATUS_SOCKET_UNIT"
	mv -f "$SSH_STATUS_UNIT.new" "$SSH_STATUS_UNIT"
}

# Docker's data directory isn't readable by the service user. This
# owner-only socket runs one Volume Backup or Restore step per connection.
# Capture ciphertext and ownership records remain separate from $DATA_DIR.
write_volume_capture_units() {
	print_volume_capture_socket >"$VOLUME_CAPTURE_SOCKET_UNIT.new"
	print_volume_capture_unit >"$VOLUME_CAPTURE_UNIT.new"
	chmod 0644 "$VOLUME_CAPTURE_SOCKET_UNIT.new" "$VOLUME_CAPTURE_UNIT.new"
	mv -f "$VOLUME_CAPTURE_SOCKET_UNIT.new" "$VOLUME_CAPTURE_SOCKET_UNIT"
	mv -f "$VOLUME_CAPTURE_UNIT.new" "$VOLUME_CAPTURE_UNIT"
}

print_volume_capture_socket() {
	cat <<EOF
[Unit]
Description=Pantalan App Volume operation socket

[Socket]
ListenStream=/run/pantalan-volume-capture.sock
SocketUser=$SERVICE_USER
SocketGroup=$SERVICE_USER
SocketMode=0600
Accept=yes
RemoveOnStop=yes

[Install]
WantedBy=sockets.target
EOF
}

print_volume_capture_unit() {
	cat <<EOF
[Unit]
Description=Operate on Pantalan App Volumes
CollectMode=inactive-or-failed

[Service]
ExecStart=$BIN volume-capture
StandardInput=socket
StandardOutput=socket
StandardError=journal
NoNewPrivileges=yes
# Docker's data-root may be on a non-default, writable filesystem.
ProtectSystem=full
StateDirectory=pantalan-volume-staging
StateDirectoryMode=0700
CapabilityBoundingSet=CAP_DAC_OVERRIDE CAP_SYS_ADMIN CAP_CHOWN CAP_FOWNER CAP_FSETID
EOF
}

wait_for_dashboard() {
	wd_deadline=$(($(date +%s) + 30))
	until curl -ksf -o /dev/null --max-time 2 "https://127.0.0.1:$DASHBOARD_PORT/healthz"; do
		if [ "$(date +%s)" -ge "$wd_deadline" ]; then
			journalctl -u pantalan.service -n 50 --no-pager >&2 || :
			die "the service didn't answer on https://127.0.0.1:$DASHBOARD_PORT within 30 s; its last 50 log lines are above"
		fi
		sleep 1
	done
	say "The service answers on https://127.0.0.1:$DASHBOARD_PORT."
}

# ---------------------------------------------------------------------------
# Step 8: the firewall, last, once the service is up. Only SSH and the
# Required ports are let in, and enabling it must never lock the operator
# out. Pantalan's rules carry the comment `pantalan` (the proxy, Dashboard
# and admin tools ports, matched to the settings on every run) or `pantalan-ssh`
# (added until the first install finishes, never removed). After that the
# Firewall is the Admin's (ADR 0021): ufw stays off if it is, and no SSH rule
# is added. The installer never runs `ufw disable`
# or `ufw reset`, never edits /etc/default/ufw and adds no DOCKER-USER rules.
# Its read-only half (classify_firewall) runs in preflight; here,
# plan_firewall works out the changes and apply_firewall makes them.

# classify_firewall works out the mode and what to do with this host's
# firewall (FW_ACTION). The SSH ports are already found: the Dashboard port
# check needs them too.
classify_firewall() {
	resolve_firewall_mode
	FW_REASON=
	if [ "$FIREWALL_MODE" = off ]; then
		FW_ACTION=off
		return 0
	fi
	FW_REASON=$(other_firewall_manager)
	if [ -n "$FW_REASON" ]; then
		FW_ACTION=skip
	elif ufw_active; then
		FW_ACTION=add
	elif install_finished; then
		FW_ACTION=leave
	else
		FW_REASON=$(stage_reason)
		FW_ACTION=enable
		[ -z "$FW_REASON" ] || FW_ACTION=stage
	fi
}

describe_firewall() {
	case $FW_ACTION in
	off) say "Firewall: off (PANTALAN_FIREWALL=off): left alone." ;;
	skip) warn "$FW_REASON, so Pantalan leaves ufw alone: open $(comma_list "$(required_firewall_ports)") in it" ;;
	add) check_ufw_policy ;;
	leave) say "Firewall: ufw is off: leaving it off." ;;
	stage) warn "ufw won't be enabled ($FW_REASON): its rules will be staged for you to enable after checking SSH" ;;
	esac
	case $FW_ACTION in
	off | skip) check_published_containers "which Docker forwards ahead of any firewall on this Node" ;;
	*) check_published_containers "which bypass ufw" ;;
	esac
}

required_firewall_ports() {
	port_set "$(proxy_port) $(proxy_tls_port) $DASHBOARD_PORT $(admin_tools_port)"
}

# stage_reason: why enabling ufw here could cut off SSH or break Docker,
# if it could.
stage_reason() {
	if [ "$(ufw_default MANAGE_BUILTINS)" = yes ]; then
		# Enabling would flush the built-in chains, Docker's rules with them.
		printf '%s\n' "MANAGE_BUILTINS=yes in /etc/default/ufw"
	elif [ "$(ufw_default IPV6)" = no ] && [ -n "$(global_ipv6)" ]; then
		# An SSH session over IPv6 would drop as soon as ufw came up.
		printf '%s\n' "IPV6=no in /etc/default/ufw on a Node with a global IPv6 address"
	elif docker_nftables; then
		printf '%s\n' "Docker uses its nftables firewall backend"
	elif [ -z "$SSH_PORTS" ]; then
		printf '%s\n' "no SSH server found"
	fi
}

# docker_nftables: is Docker set up for its own nftables backend, which
# has no DOCKER-USER chain and isn't tested alongside ufw?
docker_nftables() {
	docker_daemon_config | grep -Eq '"firewall-backend"[[:space:]]*:[[:space:]]*"nftables"' && return 0
	docker_responds || return 1
	[ "$(docker_firewall_backend)" = nftables ]
}

# other_firewall_manager: what other than ufw manages this host's firewall,
# if anything. nftables.service counts only with a ruleset of the
# operator's: Docker CE pulls in the nftables package, which on Debian and
# Ubuntu enables the service with its stock accept-everything ruleset.
other_firewall_manager() {
	if unit_active firewalld.service; then
		printf '%s\n' "firewalld is active"
	elif unit_enabled nftables.service && ! nftables_conf_is_stock; then
		printf '%s\n' "nftables.service is enabled with its own ruleset"
	elif unit_active nftables.service && ! nftables_conf_is_stock; then
		printf '%s\n' "nftables.service is active with its own ruleset"
	fi
}

# check_published_containers WHY warns about running containers that
# publish ports on every address: Docker forwards those itself, ahead of
# ufw or any other firewall, so they are reachable whatever it says. WHY
# says so for the firewall at hand. Pantalan's own apps publish on
# 127.0.0.1.
check_published_containers() {
	docker_responds || return 0
	cp_published=$(running_containers | grep -E '(^|[ (,])(0\.0\.0\.0|\[::\]|::):[0-9]' | paste -s -d ';' - | sed 's/;/; /g') || :
	[ -n "$cp_published" ] || return 0
	FW_WARNINGS="${FW_WARNINGS}these running containers publish ports on all addresses, $1: $cp_published
"
	warn "these running containers publish ports on all addresses, $1: $cp_published"
}

# check_ufw_policy warns when an active ufw lets in what no rule allows.
check_ufw_policy() {
	cu_policy=$(ufw_incoming_policy)
	case $cu_policy in
	deny | reject) ;;
	*)
		FW_WARNINGS="${FW_WARNINGS}ufw's default incoming policy is ${cu_policy:-unknown}, so ports with no rule are open too. Pantalan leaves your policy as it is; \`sudo ufw default deny incoming\` changes it.
"
		warn "ufw's default incoming policy is ${cu_policy:-unknown}: ports with no rule are open too"
		;;
	esac
}

# resolve_firewall_mode: the stored PANTALAN_FIREWALL wins, and
# --no-firewall sets it on the first install. A flag that disagrees with the
# env file stops the install, as for the other settings.
resolve_firewall_mode() {
	rf_stored=$(env_setting PANTALAN_FIREWALL)
	case $rf_stored in
	'' | ufw | off) ;;
	*) die "PANTALAN_FIREWALL=$rf_stored in $ENV_FILE must be ufw or off. Edit pantalan.env, then run this again." ;;
	esac
	if [ -n "$OPT_NO_FIREWALL" ] && [ "$rf_stored" = ufw ]; then
		die "--no-firewall disagrees with PANTALAN_FIREWALL=ufw in $ENV_FILE. Nothing was changed. To leave the firewall alone from now on, edit pantalan.env: set PANTALAN_FIREWALL=off, then run this again without --no-firewall."
	fi
	FIREWALL_MODE=$rf_stored
	if [ -z "$FIREWALL_MODE" ]; then
		FIREWALL_MODE=ufw
		[ -z "$OPT_NO_FIREWALL" ] || FIREWALL_MODE=off
	fi
}


# detect_ssh_ports sets SSH_PORTS to the union of every source that knows
# an SSH port, since any one of them can be wrong: what sshd and ssh.socket
# listen on (an ssh.socket.d override can differ from sshd's config), the
# port lines of `sshd -T`, and the port this session came in on (sudo drops
# SSH_CONNECTION, so the session's sshd is found among the ancestors).
detect_ssh_ports() {
	ds_listening=$(port_set "$(sshd_listening_ports)")
	ds_config=$(port_set "$(sshd_config_ports)")
	ds_session=$(port_set "$(session_ssh_port)")
	SSH_PORTS=$(port_set "$ds_listening $ds_config $ds_session")
	SSH_PORT_DIAGNOSTIC="SSH: ports ${SSH_PORTS:-none found} (listening: ${ds_listening:-none}; sshd -T: ${ds_config:-none}; this session: ${ds_session:-not over SSH})."
}

# port_of ADDR: the port of ss's or systemd's ADDR:PORT (or a bare PORT).
port_of() {
	printf '%s\n' "${1##*:}"
}

# port_set PORTS...: the ports (separated by spaces or newlines), sorted,
# each once, on one line.
port_set() {
	printf '%s\n' "$*" | tr ' ' '\n' | grep -E '^[0-9]+$' | sort -n -u | tr '\n' ' ' | sed 's/ $//'
}

# sshd_listening_ports: the ports sshd, or ssh.socket for it, listens on.
sshd_listening_ports() {
	{
		listening_tcp | awk '/\("sshd",/ { print $4 }'
		ssh_socket_listens | awk '$2 == "(Stream)" { print $1 }'
	} | while read -r sl_addr; do port_of "$sl_addr"; done
}

# sshd_config_ports: the ports sshd's config says it listens on.
sshd_config_ports() {
	sshd_test_config | awk '$1 == "port" { print $2 }'
}

# comma_list PORTS...: "a, b, c", sorted.
comma_list() {
	port_set "$*" | sed 's/ /, /g'
}

# rule_ports COMMENT: of the rules on stdin, as `ufw show added` prints
# them, the ports `ufw allow PORT/tcp comment COMMENT` rules exist for, one
# per line.
rule_ports() {
	sed -n "s|^ufw allow \([0-9]*\)/tcp comment '$1'\$|\1|p"
}

# ufw_rules COMMENT: rule_ports COMMENT of ufw's rules.
ufw_rules() {
	ufw_show_added | rule_ports "$1"
}

# has_rule PORT RULES: is there among RULES (as `ufw show added` prints
# them) a rule for exactly PORT/tcp, whatever its comment? Adding ours on
# top of an operator's would only rewrite their comment (ufw treats the
# comment as part of no rule's identity).
has_rule() {
	printf '%s\n' "$2" | grep -Eq "^ufw allow $1/tcp( comment '.*')?\$"
}

# configure_firewall makes this host's firewall what FW_ACTION says. It is
# the install's last change, so the install is marked finished here.
configure_firewall() {
	# The Admin may be changing the same rules from the Dashboard.
	exec 9>"$HOST_ROOT$FIREWALL_LOCK"
	# Longer than it waits for apt itself while it installs ufw (aptWait).
	flock -w 900 9 || die "a change to the Firewall made from the Dashboard hasn't ended: see systemctl status 'pantalan-firewall@*', then run this again"
	classify_firewall
	case $FW_ACTION in
	enable | stage)
		if ! pkg_installed ufw; then
			say "Installing ufw"
			quietly apt-get update
			quietly apt_install ufw
			classify_firewall
		fi
		;;
	esac
	describe_firewall
	plan_firewall
	apply_firewall
	say "Written by the Pantalan installer: the install finished, so its re-runs leave ufw off if it is, and SSH's rules alone." >"$HOST_ROOT$FINISHED_FILE"
	exec 9>&-
	say "Firewall: $FW_LINE"
}

# The installed binary shares the Dashboard's ordered rule decision.
required_ports_to_open() { "$HOST_ROOT$BIN" firewall required-ports "$@"; }

checked_ufw_rules() {
	ufw_show_added || die "could not read ufw rules; see the error above, then run the installer again."
}

missing_required_ports() {
	# shellcheck disable=SC2086 # one word per Required port
	required_ports_to_open $FW_TARGETS || die "could not verify Required ports; see the error above, then run the installer again."
}

# plan_firewall works out, from ufw's rules, the changes apply_firewall
# makes (FW_TARGETS, FW_ADD, FW_ADD_SSH, FW_REMOVE), the SSH ports then
# allowed (FW_SSH) and the summary's FW_LINE. It changes nothing.
plan_firewall() {
	FW_TARGETS=
	FW_ADD=
	FW_ADD_SSH=
	FW_SSH=
	FW_REMOVE=
	case $FW_ACTION in
	off | skip)
		FW_LINE="off (PANTALAN_FIREWALL=off)"
		[ "$FW_ACTION" = off ] || FW_LINE="skipped: $FW_REASON; open $(comma_list "$(required_firewall_ports)") in it"
		return 0
		;;
	leave)
		if ! pkg_installed ufw; then
			FW_LINE="off, and left so (ufw isn't installed)"
			return 0
		fi
		;;
	esac
	FW_TARGETS=$(required_firewall_ports)
	FW_ADD=$(missing_required_ports)
	FW_ADD=$(port_set "$FW_ADD")
	pf_rules=$(checked_ufw_rules)
	# Rules from an earlier run make this an upgrade or repair, whose
	# summary says what changed.
	pf_ours=$(port_set "$(printf '%s\n' "$pf_rules" | rule_ports pantalan)")
	pf_had=$(port_set "$pf_ours $(printf '%s\n' "$pf_rules" | rule_ports pantalan-ssh)")
	pf_taken=
	for pf_port in $FW_TARGETS; do
		if ! in_list "$pf_port" "$FW_ADD" && ! in_list "$pf_port" "$pf_ours"; then
			pf_taken="$pf_taken $pf_port"
		fi
	done
	for pf_port in $SSH_PORTS; do
		# A Required port has already been checked and is only managed once.
		in_list "$pf_port" "$FW_TARGETS" && continue
		if ! has_rule "$pf_port" "$pf_rules"; then
			! install_finished || continue
			FW_ADD_SSH="$FW_ADD_SSH $pf_port"
		fi
		FW_SSH="$FW_SSH $pf_port"
	done
	for pf_port in $pf_ours; do
		# An old Dashboard port may now be carrying SSH.
		in_list "$pf_port" "$FW_TARGETS $SSH_PORTS" && continue
		FW_REMOVE="$FW_REMOVE $pf_port"
	done

	pf_allows="${FW_SSH:+SSH $(comma_list "$FW_SSH"), }$(comma_list "$FW_TARGETS")"
	pf_added_text=$(comma_list "$FW_ADD")
	if [ -n "$FW_ADD_SSH" ]; then
		pf_added_text="${pf_added_text:+$pf_added_text and }SSH $(comma_list "$FW_ADD_SSH")"
	fi
	pf_change="${pf_added_text:+added $pf_added_text}"
	if [ -n "$FW_REMOVE" ]; then
		pf_change="${pf_change:+$pf_change, }removed $(comma_list "$FW_REMOVE")"
	fi
	case $FW_ACTION:${pf_had:+had} in
	enable:) FW_LINE="ufw enabled: allows $pf_allows" ;;
	enable:had) FW_LINE="ufw enabled: allows $pf_allows; ${pf_change:-unchanged}" ;;
	add:had) FW_LINE="ufw active: allows $pf_allows; ${pf_change:-unchanged}" ;;
	leave:*) FW_LINE="off, and left so (ufw is inactive); ${pf_change:-rules unchanged}" ;;
	stage:*) FW_LINE="ufw NOT enabled ($FW_REASON): rules are staged${pf_had:+ (${pf_change:-unchanged})}; check SSH, then run: ufw --force enable" ;;
	add:)
		if [ -z "$pf_added_text" ]; then
			FW_LINE="ufw already active: your rules already allow $pf_allows, and are unchanged"
		else
			case $(port_set "$pf_taken") in
			*" "*) pf_set=were ;;
			*) pf_set=was ;;
			esac
			FW_LINE="ufw already active: added $pf_added_text${pf_taken:+ ($(comma_list "$pf_taken") $pf_set already allowed)}; your existing rules are unchanged"
		fi
		;;
	esac
}

# apply_firewall makes and verifies the changes before the install is marked finished.
apply_firewall() {
	[ -n "$FW_TARGETS" ] || return 0
	for af_port in $FW_ADD; do
		quietly ufw allow "$af_port/tcp" comment pantalan
	done
	for af_port in $FW_ADD_SSH; do
		quietly ufw allow "$af_port/tcp" comment pantalan-ssh
	done

	# A successful ufw command isn't proof that its rule was applied.
	if [ -n "$FW_REMOVE" ] || [ "$FW_ACTION" = enable ]; then
		verify_required_ports
	fi
	if [ -n "$FW_ADD_SSH" ] || { [ "$FW_ACTION" = enable ] && [ -n "$FW_SSH" ]; }; then
		af_rules=$(checked_ufw_rules)
		verify_ssh_allows "$af_rules"
	fi
	for af_port in $FW_REMOVE; do
		quietly ufw --force delete allow "$af_port/tcp" comment pantalan
	done
	if [ "$FW_ACTION" = enable ]; then
		# --force: without it ufw asks y/n on stdin, which under curl | sh
		# is the script.
		quietly ufw --force enable
	fi

	verify_required_ports
	if [ -n "$FW_REMOVE$FW_SSH" ]; then
		af_rules=$(checked_ufw_rules)
		verify_ssh_allows "$af_rules"
	fi
	if [ -n "$FW_REMOVE" ]; then
		af_managed=$(port_set "$(printf '%s\n' "$af_rules" | rule_ports pantalan)")
		for af_port in $FW_REMOVE; do
			if in_list "$af_port" "$af_managed"; then
				die "ufw did not remove the old managed allow for $af_port/tcp; check ufw's rules, then run the installer again."
			fi
		done
	fi
	case $FW_ACTION in
	enable | add) confirm_ufw_state active ;;
	leave | stage) confirm_ufw_state inactive ;;
	esac
}

verify_required_ports() {
	vr_missing=$(missing_required_ports)
	[ -z "$vr_missing" ] || die "ufw still lacks a public allow for Required port(s) $(comma_list "$vr_missing") (TCP); check ufw's rules, then run the installer again."
}

verify_ssh_allows() {
	for vs_port in $FW_SSH; do
		has_rule "$vs_port" "$1" || die "ufw is missing the SSH allow for $vs_port/tcp; check ufw's rules, then run the installer again."
	done
}

# in_list WORD LIST: is WORD one of LIST's space-separated words?
in_list() {
	case " $2 " in
	*" $1 "*) return 0 ;;
	esac
	return 1
}

# confirm_ufw_state checks activation, not policy or port access.
confirm_ufw_state() {
	cu_status=$(ufw status) || die "could not read ufw status; see the error above, then run the installer again."
	cu_status=$(printf '%s\n' "$cu_status" | head -n 1)
	[ "$cu_status" = "Status: $1" ] || die "expected ufw to be $1, but \`ufw status\` says: ${cu_status:-no status}; check ufw, then run the installer again."
}

# ---------------------------------------------------------------------------
# Step 9: the summary.

# default_ip: the IPv4 address of the interface the default route uses.
default_ip() {
	ip -4 route get 1.1.1.1 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p' | head -n 1
}

is_private_ip() {
	case $1 in
	10.* | 192.168.* | 172.1[6-9].* | 172.2[0-9].* | 172.3[01].*) return 0 ;;
	100.6[4-9].* | 100.[7-9][0-9].* | 100.1[01][0-9].* | 100.12[0-7].*) return 0 ;; # 100.64/10
	esac
	return 1
}

# print_summary PASSWORD: PASSWORD stands in for the Admin password, so the
# same text serves the terminal and the log.
print_summary() {
	ps_ip=$(default_ip)
	say ""
	if [ -n "$UPGRADED_FROM" ]; then
		say "Upgraded $UPGRADED_FROM → $VERSION"
	else
		say "Pantalan $VERSION is running on this Node."
	fi
	say ""
	say "  Dashboard       https://${ps_ip:-<this server>}:$DASHBOARD_PORT"
	if [ -n "$ps_ip" ] && is_private_ip "$ps_ip"; then
		say "                  Behind NAT? $ps_ip is a private address: use this server's public IP instead."
	fi
	say "  Fingerprint     $FINGERPRINT  (compare this with what your browser shows when it warns)"
	if [ -n "$ADMIN_CREATED" ]; then
		say "  Admin           $ADMIN_USER"
		say "  Admin password$1"
	fi
	say "  Admin Token     in $ENV_FILE (PANTALAN_ADMIN_TOKEN)"
	say "  Two-factor sign-in  Off by default; change it in Settings > Account."
	say "  Dashboard setup If prompted, run sudo pantalan admin enrollment-code on this Node."
	if [ "$DATA_DIR" != "$DEFAULT_DATA_DIR" ]; then
		say "                  Set PANTALAN_DATA_DIR to $DATA_DIR when running Admin commands with sudo."
	fi
	if [ -n "$UPGRADED_FROM" ]; then
		say "                  Upgrades keep a working authenticator."
	fi
	say "  Lost password   sudo pantalan admin reset-password"
	say "  Lost authenticator  sudo pantalan admin reset-mfa"
	say "  Firewall        $FW_LINE"
	case $FW_ACTION in
	enable | add | stage) say "                  Docker-published container ports bypass ufw; Pantalan's apps publish on 127.0.0.1 only." ;;
	esac
	printf '%s' "$FW_WARNINGS" | while IFS= read -r ps_warning; do
		say "                  Warning: $ps_warning"
	done
	say ""
	say "  Cloud security groups are outside this server's firewall: open $(comma_list "$FW_TARGETS") there too."
	say "  Install log: $LOG_FILE"
}

# ---------------------------------------------------------------------------
# --uninstall and --purge. --uninstall removes what installing again puts
# back (service, unit, binary) and keeps everything else, so a reinstall
# brings it all back as it was. --purge removes the rest too. Docker, ufw
# and git are never removed: other things on the server may use them.

remove_pantalan() {
	step "Checking this Node"
	check_systemd
	[ -z "$OPT_PURGE" ] || purge_preflight
	step "Removing the service"
	if [ -z "$OPT_PURGE" ] && [ -x "$BIN" ]; then
		rp_version=$(installed_version)
		require_release_binary "$rp_version"
		rp_release=$(mktemp "$CONFIG_DIR/.uninstalled-release.XXXXXX")
		printf '%s\n' "$rp_version" >"$rp_release"
		sync -f "$rp_release"
		mv -f "$rp_release" "$RETAINED_RELEASE"
		sync -f "$CONFIG_DIR"
	fi
	remove_service
	step "Removing Pantalan's firewall rules"
	remove_firewall_rules
	if [ -n "$OPT_PURGE" ]; then
		step "Removing app containers and images"
		remove_apps
		step "Removing config, data and the service user"
		remove_files
		remove_service_user
		STEP="Printing the summary"
		print_purged
	else
		STEP="Printing the summary"
		print_uninstalled
	fi
}

# remove_service stops and disables the service and removes its units and
# the binary. With nothing installed it does nothing, so it can re-run.
remove_service() {
	if [ -e "$SSH_STATUS_SOCKET_UNIT" ] || [ -e "$SSH_STATUS_UNIT" ]; then
		# Quiesce writes before checking the journal or taking away its recovery binary.
		rs_ssh_active=
		if systemctl is-active --quiet pantalan-ssh-status.socket; then rs_ssh_active=1; fi
		if [ -n "$rs_ssh_active" ] || [ -e "$SSH_STATUS_SOCKET_UNIT" ]; then
			systemctl stop pantalan-ssh-status.socket
		fi
		systemctl stop 'pantalan-ssh-status@*.service'
	fi
	if [ -e "$BIN" ] && [ -e /var/lib/pantalan-ssh/change.json ]; then
		if ! "$BIN" ssh-recover remove; then
			if [ -n "${rs_ssh_active:-}" ]; then systemctl start pantalan-ssh-status.socket || :; fi
			die "Pending SSH sign-in settings could not be restored; kept the recovery binary. Resolve the rollback failure before retrying removal."
		fi
	fi
	if [ -e "$UPGRADE_PATH_UNIT" ] || [ -e "$UPGRADE_UNIT" ]; then
		systemctl disable --now --quiet pantalan-upgrade.path 2>/dev/null || :
		rm -f "$UPGRADE_PATH_UNIT" "$UPGRADE_UNIT"
		systemctl daemon-reload
		say "Removed the Upgrade units $UPGRADE_PATH_UNIT and $UPGRADE_UNIT."
	fi
	if [ -e "$FIREWALL_SOCKET_UNIT" ] || [ -e "$FIREWALL_UNIT" ]; then
		systemctl disable --now --quiet pantalan-firewall.socket 2>/dev/null || :
		rm -f "$FIREWALL_SOCKET_UNIT" "$FIREWALL_UNIT"
		systemctl daemon-reload
		say "Removed the Firewall's root helper $FIREWALL_SOCKET_UNIT and $FIREWALL_UNIT."
	fi
	if [ -e "$BIN" ] && [ -e /var/lib/pantalan-docker-protection/state.json ]; then
		"$BIN" firewall docker-disable || die "Docker published port protection could not be removed; kept the recovery binary."
		if [ -n "$OPT_PURGE" ]; then
			rm -f /var/lib/pantalan-docker-protection/state.json /var/lib/pantalan-docker-protection/lock
			rmdir /var/lib/pantalan-docker-protection
		fi
	fi
	if [ -e "$SSH_PROTECTION_SOCKET_UNIT" ] || [ -e "$SSH_PROTECTION_UNIT" ]; then
		systemctl disable --now --quiet pantalan-ssh-protection.socket 2>/dev/null || :
		rm -f "$SSH_PROTECTION_SOCKET_UNIT" "$SSH_PROTECTION_UNIT"
		systemctl daemon-reload
	fi
	if [ -e "$SSH_STATUS_SOCKET_UNIT" ] || [ -e "$SSH_STATUS_UNIT" ]; then
		systemctl disable --now --quiet pantalan-ssh-status.socket 2>/dev/null || :
		rm -f "$SSH_STATUS_SOCKET_UNIT" "$SSH_STATUS_UNIT"
		systemctl daemon-reload
	fi
	if [ -e "$VOLUME_CAPTURE_SOCKET_UNIT" ] || [ -e "$VOLUME_CAPTURE_UNIT" ]; then
		systemctl disable --now --quiet pantalan-volume-capture.socket 2>/dev/null || :
		systemctl stop 'pantalan-volume-capture@*.service'
		rm -f "$VOLUME_CAPTURE_SOCKET_UNIT" "$VOLUME_CAPTURE_UNIT"
		systemctl daemon-reload
	fi
	if [ -e "$UNIT_FILE" ]; then
		systemctl disable --now --quiet pantalan.service
		rm -f "$UNIT_FILE"
		systemctl daemon-reload
		systemctl reset-failed pantalan.service 2>/dev/null || :
		say "Stopped and disabled pantalan.service and removed $UNIT_FILE."
	fi
	if [ -e "$BIN" ] || [ -e "$BIN.new" ]; then
		(
			[ ! -d "$DATA_DIR" ] || lock_installation_state
			rm -f "$BIN" "$BIN.new"
			say "Removed $BIN."
		)
	fi
}

# remove_firewall_rules deletes every ufw rule with the `pantalan` comment.
# The `pantalan-ssh` rules stay, and so does ufw, as active as it was:
# removing an SSH rule from an active ufw would lock out the next login.
remove_firewall_rules() {
	command -v ufw >/dev/null 2>&1 || return 0
	rr_ports=$(port_set "$(ufw_rules pantalan)")
	# Each rule as `ufw show added` prints it, minus the comment, is what
	# `ufw delete` takes.
	while IFS= read -r rr_rule; do
		[ -n "$rr_rule" ] || continue
		# shellcheck disable=SC2086 # the rule's words, as ufw printed them
		quietly ufw --force delete $rr_rule
	done <<EOF
$(ufw_show_added | sed -n "s/^ufw \(.*\) comment 'pantalan'\$/\1/p")
EOF
	[ -z "$rr_ports" ] || say "Removed ufw's pantalan rules for $(comma_list "$rr_ports")."
	FW_KEPT_SSH=$(port_set "$(ufw_rules pantalan-ssh)")
}

# print_kept_ssh_rules: what the removal left in ufw on purpose.
print_kept_ssh_rules() {
	[ -n "$FW_KEPT_SSH" ] || return 0
	say "  ufw rules allowing SSH $(comma_list "$FW_KEPT_SSH") (comment pantalan-ssh), kept so your next login still gets in."
	say "  To remove them: sudo ufw status numbered, then sudo ufw delete N for each pantalan-ssh line"
}

# app_containers: the IDs of Pantalan's app containers, running or not.
app_containers() { docker ps -aq --filter label=pantalan.app; }

# project_networks: the IDs of the Projects' Docker networks.
project_networks() { docker network ls -q --filter label=pantalan.project; }

print_uninstalled() {
	say ""
	say "Pantalan is uninstalled: its service, unit and $BIN are gone."
	say ""
	say "Kept, so installing again brings everything back as it was:"
	[ ! -d "$CONFIG_DIR" ] || say "  $CONFIG_DIR/  settings and the Admin Token"
	[ ! -d "$DATA_DIR" ] || say "  $DATA_DIR/  the database, TLS certificate and builds"
	[ ! -d "$DROPIN_DIR" ] || say "  $DROPIN_DIR/  your unit drop-ins"
	if docker_responds; then
		pu_count=$(app_containers | wc -l)
		say "  App containers (label pantalan.app, $pu_count now) and pantalan/* images, in Docker"
		say "  Project networks (label pantalan.project, $(project_networks | wc -l) now), in Docker"
	fi
	! getent passwd "$SERVICE_USER" >/dev/null || say "  The $SERVICE_USER user"
	say "  Docker, ufw and git: the installer never removes them"
	print_kept_ssh_rules
	say ""
	say "  Install again    $(run_again)"
	say "  Remove the rest  $(run_again --purge)"
	say "  Install log      $LOG_FILE"
}

# purge_preflight: a purge can't be undone, so it is typed out at the
# terminal, or given as --yes when there is none. Docker must answer, to
# remove the app containers; with no Docker there are none.
purge_preflight() {
	if command -v docker >/dev/null 2>&1 && ! docker_responds; then
		die "the Docker daemon doesn't answer, so the app containers and images can't be removed. Check \`systemctl status docker\`, then run this again. Nothing was changed."
	fi
	[ -z "$OPT_YES" ] || return 0
	have_tty || die "--purge deletes Pantalan's data, config, app containers and images and the $SERVICE_USER user, and there's no terminal to confirm it on. Nothing was changed. To purge without asking: $(run_again --purge --yes)"
	{
		say "--purge deletes, for good: $CONFIG_DIR (with the Admin Token), $DATA_DIR (the"
		say "database, the TLS certificate and builds), $DROPIN_DIR, Pantalan's app"
		say "containers, Project networks and pantalan/* images, all Local recovery points, and the $SERVICE_USER user."
	} >/dev/tty
	pp_answer=$(ask "Type purge to delete all of it: ")
	[ "$pp_answer" = purge ] || die "the purge wasn't confirmed (typed \"$pp_answer\", not purge). Nothing was changed."
}

remove_apps() {
	command -v docker >/dev/null 2>&1 || return 0
	ra_ids=$(app_containers)
	if [ -n "$ra_ids" ]; then
		# shellcheck disable=SC2086 # one word per ID
		quietly docker rm --force --volumes $ra_ids
		say "Removed $(printf '%s\n' "$ra_ids" | wc -l) app container(s)."
	fi
	# After the containers: Docker won't remove a network one is on.
	ra_networks=$(project_networks)
	if [ -n "$ra_networks" ]; then
		# shellcheck disable=SC2086 # one word per ID
		quietly docker network rm $ra_networks
		say "Removed $(printf '%s\n' "$ra_networks" | wc -l) Project network(s)."
	fi
	# By name, so an image that is also tagged as something else keeps
	# that tag.
	ra_images=$(docker images --filter 'reference=pantalan/*' --format '{{.Repository}}:{{.Tag}}')
	if [ -n "$ra_images" ]; then
		# shellcheck disable=SC2086 # one word per image
		quietly docker rmi $ra_images
		say "Removed $(printf '%s\n' "$ra_images" | wc -l) pantalan/* image(s)."
	fi
}

remove_files() (
	[ ! -d "$DATA_DIR" ] || lock_installation_state
	for rf_path in "$DROPIN_DIR" "$CONFIG_DIR" "$DATA_DIR" "$VOLUME_CAPTURE_STATE_DIR" "$LOCAL_RECOVERY_DIR" "$RECOVERY_BIN" "$RECOVERY_BIN.new"; do
		[ -e "$rf_path" ] || continue
		rm -rf "$rf_path"
		say "Removed $rf_path."
	done
	exec 8<&-
	systemctl daemon-reload
)

remove_service_user() {
	if getent passwd "$SERVICE_USER" >/dev/null; then
		userdel "$SERVICE_USER"
		say "Removed the $SERVICE_USER user."
	fi
	if getent group "$SERVICE_USER" >/dev/null; then
		groupdel "$SERVICE_USER"
	fi
}

print_purged() {
	say ""
	say "Pantalan is purged: its service, binary, config, data, unit drop-ins, app"
	say "containers, Project networks, pantalan/* images, Local recovery points and the $SERVICE_USER user are gone."
	say "Docker, ufw and git are left as they are: the installer never removes them."
	print_kept_ssh_rules
	say "  Install log      $LOG_FILE"
}

# ---------------------------------------------------------------------------
# A Node Pantalan adds. Node setup runs this file, from the copy embedded in
# the pantalan binary (deploy.PrepareNode), on that server instead of main:
# the same rules and messages as preflight's, and the same Docker install.

# prepare_node [ARCH] [ROLE]: refuses the server as preflight would (and
# unless it is ARCH, when given), then installs Docker CE if it has none,
# and starts it. An App Node (ROLE app) is also refused while ports 80 or
# 443 are in use or its daemon.json turns live-restore off, and its
# Docker gets live-restore. Its output goes to the caller only: nothing is
# logged on the server.
prepare_node() {
	exec </dev/null
	check_os
	check_arch
	if [ -n "${1:-}" ] && [ "$ARCH" != "$1" ]; then
		die "this server is $ARCH, and Pantalan's Node is $1: a Node Pantalan adds must have the same architecture."
	fi
	check_systemd
	if [ "${2:-}" = app ]; then
		check_port 80 "an App Node's proxy needs it"
		check_port 443 "an App Node's proxy needs it"
		check_live_restore
	fi
	classify_docker
	TMP_DIR=$(mktemp -d /tmp/pantalan-install.XXXXXX)
	trap 'rm -rf "$TMP_DIR"' EXIT
	LOG_FILE=/dev/null
	exec 4>&2
	if [ "$DOCKER_STATE" = missing ] && ! { pkg_installed curl && pkg_installed ca-certificates; }; then
		quietly apt-get update
		quietly apt_install curl ca-certificates
	fi
	ensure_docker
	[ "${2:-}" != app ] || turn_on_live_restore
}

# check_live_restore: an App Node's Apps must keep running while Docker is
# upgraded. A daemon.json whose operator turned live-restore off is
# refused, never overruled.
check_live_restore() {
	! docker_daemon_config | grep -Eq '"live-restore"[[:space:]]*:[[:space:]]*false' ||
		die "/etc/docker/daemon.json turns live-restore off, which an App Node needs so its Apps keep running while Docker is upgraded. Set \"live-restore\": true in it, then set the Node up again."
}

# turn_on_live_restore turns live-restore on in Docker's daemon.json, made
# when it has none or an empty one, and has Docker reload it; one that
# names live-restore already is left as it is (check_live_restore).
turn_on_live_restore() {
	tolr_file="$HOST_ROOT/etc/docker/daemon.json"
	case $(docker_daemon_config | tr -d ' \t\r\n') in
	'' | '{}')
		mkdir -p "$HOST_ROOT/etc/docker"
		printf '{\n  "live-restore": true\n}\n' >"$tolr_file"
		;;
	*'"live-restore"'*) return 0 ;;
	*)
		# The key goes first in the object, so the comma after it is right.
		sed -i '0,/{/s//{\n  "live-restore": true,/' "$tolr_file"
		;;
	esac
	quietly systemctl reload docker.service
}

# Serialize restore with this installer's ordinary install and removal paths.
lock_installer() {
	(umask 077; : >>"$INSTALLER_LOCK")
	if [ "$(stat -Lc '%d:%i' /proc/self/fd/7 2>/dev/null || :)" != "$(stat -Lc '%d:%i' "$INSTALLER_LOCK")" ]; then
		exec 7<"$INSTALLER_LOCK"
	fi
	if ! flock -n 7; then
		if [ -n "${PANTALAN_UPGRADE_FROM:-}" ]; then
			defer_upgrade 45 "Another Pantalan installer or recovery is running; try again."
		fi
		die "another Pantalan installer is running; try again"
	fi
}

path_present() { [ -e "$1" ] || [ -L "$1" ]; }

restore_occupied() {
	die "restore requires a clean Node; found existing Pantalan installation state ($1). Nothing was replaced."
}

restore_same_file() {
	if [ -L "$2" ] || [ ! -f "$2" ] || ! cmp -s "$1" "$2"; then
		restore_occupied "$2"
	fi
}

restore_private_dir() {
	[ ! -L "$1" ] && [ -d "$1" ] && [ "$(stat -c '%u:%a' "$1")" = '0:700' ]
}

restore_check_account() {
	ra_user=$(getent passwd "$SERVICE_USER") || ra_user=
	ra_group=$(getent group "$SERVICE_USER") || ra_group=
	if [ -z "$ra_user" ] && [ -z "$ra_group" ]; then
		[ "${2:-}" != required ] || die "could not create the restore service account"
		return 0
	fi
	[ $# -ge 1 ] || restore_occupied "the Pantalan service account"
	IFS=: read -r ra_name _ ra_uid ra_gid ra_comment ra_home ra_shell <<EOF
$ra_user
EOF
	IFS=: read -r ra_group_name _ ra_group_id ra_members <<EOF
$ra_group
EOF
	if [ "$ra_name" != "$SERVICE_USER" ] || [ "$ra_comment" != "$1" ] || [ "$ra_uid" = 0 ] ||
		[ "$ra_group_name" != "$SERVICE_USER" ] || [ "$ra_gid" != "$ra_group_id" ] || [ -n "$ra_members" ] ||
		[ "$ra_home" != "$DATA_DIR" ] || [ "$ra_shell" != /usr/sbin/nologin ]; then
		restore_occupied "the Pantalan service account"
	fi
}

restore_probe_service() {
	rc_fragment=$(systemctl show --property FragmentPath --value pantalan.service) ||
		die "cannot check for an existing pantalan.service"
	rc_dropins=$(systemctl show --property DropInPaths --value pantalan.service) ||
		die "cannot check for existing pantalan.service overrides"
}

restore_extra_config_entries() {
	find "$1" -mindepth 1 -maxdepth 1 ! -name pantalan.env -print -quit
}

restore_check_config_stage() {
	if [ -L "$1" ] || [ ! -d "$1" ]; then
		restore_occupied "$1"
	fi
	rp_owner=$(stat -c '%u:%a' "$1") || restore_occupied "$1"
	case "$rp_owner" in
	0:700 | 0:750) ;;
	*) restore_occupied "$1" ;;
	esac
	rp_extra=$(restore_extra_config_entries "$1") || die "cannot inspect the restore configuration stage"
	[ -z "$rp_extra" ] || restore_occupied "$1"
}

restore_check_destination() {
	! path_present "$HOST_ROOT$FINISHED_FILE" || restore_occupied "$FINISHED_FILE"
	for rc_path in "$DROPIN_DIR" "$BIN.new" "$UNIT_FILE.new" "$UPGRADE_PATH_UNIT" "$UPGRADE_UNIT" \
		"$FIREWALL_SOCKET_UNIT" "$FIREWALL_UNIT" "$SSH_PROTECTION_SOCKET_UNIT" "$SSH_PROTECTION_UNIT" \
		"$SSH_STATUS_SOCKET_UNIT" "$SSH_STATUS_UNIT" "$VOLUME_CAPTURE_SOCKET_UNIT.d" "$VOLUME_CAPTURE_UNIT.d"; do
		! path_present "$HOST_ROOT$rc_path" || restore_occupied "$rc_path"
	done
	restore_probe_service
	[ -z "$rc_dropins" ] || restore_occupied "pantalan.service overrides"
	rc_receipt=$HOST_ROOT$RESTORE_DIR
	if ! path_present "$rc_receipt"; then
		for rc_path in "$DATA_DIR" "$CONFIG_DIR" "$CONFIG_DIR.restore" "$BIN" "$RECOVERY_BIN" "$UNIT_FILE" "$LOCAL_RECOVERY_DIR" \
			"$VOLUME_CAPTURE_SOCKET_UNIT" "$VOLUME_CAPTURE_UNIT"; do
			! path_present "$HOST_ROOT$rc_path" || restore_occupied "$rc_path"
		done
		if [ -n "$rc_fragment" ] || unit_active pantalan.service || unit_enabled pantalan.service; then
			restore_occupied "pantalan.service"
		fi
		restore_check_account
		return 0
	fi

	# A private receipt is the only evidence that existing paths could
	# belong to this restore. The files and directory inode must also match.
	if ! restore_private_dir "$rc_receipt" || [ ! -f "$rc_receipt/receipt" ]; then
		restore_occupied "$RESTORE_DIR"
	fi
	rc_account=$(cat "$rc_receipt/account") || restore_occupied "$RESTORE_DIR"
	[ -n "$rc_account" ] || restore_occupied "$RESTORE_DIR"
	restore_check_account "$rc_account"
	[ -z "$rc_fragment" ] || [ "$rc_fragment" = "$UNIT_FILE" ] || restore_occupied "pantalan.service"
	rc_data=$HOST_ROOT$DATA_DIR
	if path_present "$rc_data"; then
		rc_inode=$(stat -c '%d:%i' "$rc_data") || restore_occupied "$DATA_DIR"
		if [ -L "$rc_data" ] || [ "$rc_inode" != "$(cat "$rc_receipt/data-inode")" ]; then
			restore_occupied "$DATA_DIR"
		fi
	fi
	rc_config=$HOST_ROOT$CONFIG_DIR
	! path_present "$rc_config.restore" || restore_check_config_stage "$rc_config.restore"
	if path_present "$rc_config"; then
		if [ -L "$rc_config" ] || [ ! -d "$rc_config" ]; then
			restore_occupied "$CONFIG_DIR"
		fi
		rc_extra=$(restore_extra_config_entries "$rc_config") || die "cannot inspect the existing configuration directory"
		[ -z "$rc_extra" ] || restore_occupied "$CONFIG_DIR"
		restore_same_file "$rc_receipt/pantalan.env" "$HOST_ROOT$ENV_FILE"
	fi
	! path_present "$HOST_ROOT$BIN" || restore_same_file "$rc_receipt/pantalan" "$HOST_ROOT$BIN"
	! path_present "$HOST_ROOT$RECOVERY_BIN" || restore_same_file "$rc_receipt/pantalan" "$HOST_ROOT$RECOVERY_BIN"
	! path_present "$HOST_ROOT$UNIT_FILE" || restore_same_file "$rc_receipt/pantalan.service" "$HOST_ROOT$UNIT_FILE"
	for rc_path in "$VOLUME_CAPTURE_SOCKET_UNIT" "$VOLUME_CAPTURE_UNIT"; do
		! path_present "$HOST_ROOT$rc_path" || restore_same_file "$rc_receipt/${rc_path##*/}" "$HOST_ROOT$rc_path"
	done
}

# The scratch and destination for each rename are on the same filesystem.
# GNU mv -n must be checked: it can return success when it skipped a target.
restore_publish_dir() {
	if ! mv -nT "$1" "$2" || path_present "$1"; then
		restore_occupied "$2"
	fi
	sync -f "$2"
}

restore_publish_file() (
	rp_src=$1 rp_dest=$2 rp_mode=$3
	if path_present "$rp_dest"; then
		restore_same_file "$rp_src" "$rp_dest"
		return 0
	fi
	rp_tmp=$(mktemp "$rp_dest.restore.XXXXXX")
	trap 'rm -f "$rp_tmp"' EXIT
	install -m "$rp_mode" -o root -g root "$rp_src" "$rp_tmp"
	sync -f "$rp_tmp"
	ln -T "$rp_tmp" "$rp_dest" || restore_occupied "$rp_dest"
	sync -f "$rp_dest"
)

restore_publish_config() (
	path_present "$CONFIG_DIR" && return 0
	rp_config=$CONFIG_DIR.restore
	if path_present "$rp_config"; then
		restore_check_config_stage "$rp_config"
		rm -f "$rp_config/pantalan.env"
	else
		mkdir -m 0700 "$rp_config"
	fi
	install -m 0640 -o root -g "$SERVICE_USER" "$RESTORE_DIR/pantalan.env" "$rp_config/pantalan.env"
	chown "root:$SERVICE_USER" "$rp_config"
	chmod 0750 "$rp_config"
	sync -f "$rp_config"
	restore_publish_dir "$rp_config" "$CONFIG_DIR"
)

# Only this lock holder may remove the private, reserved work area. A killed
# restore (including SIGKILL) can leave a partially decrypted scratch tree.
restore_clean_work() {
	rw_path=$DATA_DIR.restore-work
	if path_present "$rw_path"; then
		restore_private_dir "$rw_path" || restore_occupied "$rw_path"
		rw_extra=$(find "$rw_path" -mindepth 1 -maxdepth 1 ! -name pantalan-restore-v1 -print -quit) ||
			die "cannot inspect the restore work directory"
		[ -z "$rw_extra" ] || restore_occupied "$rw_path"
		rm -rf "$rw_path/pantalan-restore-v1"
		rmdir "$rw_path"
	fi
}

refuse_ordinary_restore() {
	if path_present "$LOCAL_RECOVERY_DIR/restore-in-progress"; then
		die "a Local recovery is incomplete; retry the same point with sudo $RECOVERY_BIN restore"
	fi
	if path_present "$DATA_DIR.restore" ||
		{ path_present "$DATA_DIR.restore-work" && ! path_present "$DATA_DIR/recovery-mode"; }; then
		die "an Installation Backup restore is incomplete; retry it with the original inputs"
	fi
	if [ -z "$OPT_UNINSTALL$OPT_PURGE" ]; then
		if [ -z "$BOOTSTRAP_RETRY" ] && path_present "$BOOTSTRAP_RETRY_FILE"; then
			[ -n "$VERSION" ] || resolve_version
			"$RECOVERY_BIN" check-bootstrap-retry "$VERSION" ||
				die "the older controller is fenced. Retry the designated Release installer, or restore the same Local recovery point and retry."
			BOOTSTRAP_RETRY=1
		fi
		[ "${1:-}" = pending ] || refuse_recovery_install
	fi
}

restore_installation() {
	RESTORE_DIR=$DATA_DIR.restore
	step "Checking the replacement Node"
	check_os
	check_arch
 	check_systemd
 	check_tools
 	# If power failed after retiring the receipt, remove only the private
 	# scratch. The completed installation is still occupied and is refused.
 	if ! path_present "$RESTORE_DIR" && path_present "$DATA_DIR/recovery-mode"; then
		resolve_version
 		restore_clean_work
 	fi
 	restore_check_destination
	[ -n "$VERSION" ] || resolve_version
	classify_docker

	# Use the selected Release's binary, not another Release's installer:
	# an older script cannot be trusted to recognize the restore flags.
	restore_clean_work
	RESTORE_WORK=$DATA_DIR.restore-work
	mkdir -m 0700 "$RESTORE_WORK"
	TMP_DIR=$RESTORE_WORK/pantalan-restore-v1
	mkdir -m 0700 "$TMP_DIR"
	trap on_exit EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	step "Verifying the Installation Backup"
	download_release
	ri_stage=$TMP_DIR/prepared
	set -- installation-backup restore-stage "$ri_stage" "$OPT_RESTORE" "$OPT_RECOVERY_KIT"
	[ -z "$OPT_RECOVERY_KEY" ] || set -- "$@" "$OPT_RECOVERY_KEY"
	"$NEW_BIN" "$@" || die "could not verify and stage the Installation Backup; use a compatible Release and the matching Recovery Kit"
	ri_protocol=$(PANTALAN_DATA_DIR="$ri_stage/data" "$NEW_BIN" recovery-boot --check-mfa) ||
		die "select a Release that supports two-factor sign-in in Recovery Mode"
	[ "$ri_protocol" = pantalan-recovery-mfa-v1 ] || die "the selected Release does not support this Recovery Mode handoff"

	if ! path_present "$RAILPACK_BIN"; then
		download_railpack
	fi
	restore_check_destination
	print_unit notify recovery-boot >"$ri_stage/pantalan.service"
	print_volume_capture_socket >"$ri_stage/${VOLUME_CAPTURE_SOCKET_UNIT##*/}"
	print_volume_capture_unit >"$ri_stage/${VOLUME_CAPTURE_UNIT##*/}"
	if path_present "$RESTORE_DIR"; then
		cmp -s "$ri_stage/receipt" "$RESTORE_DIR/receipt" ||
			die "an incomplete restore exists; retry with the same Installation Backup and Release"
		ri_data=$RESTORE_DIR/data
		if path_present "$DATA_DIR"; then
			ri_data=$DATA_DIR
		fi
		if path_present "$RESTORE_DIR/runtime-start"; then
			# The verified directory inode is still the published one.
			# Recovery may have migrated SQLite and recorded progress.
			[ "$ri_data" = "$DATA_DIR" ] || restore_occupied "$RESTORE_DIR"
			restore_same_file "$ri_stage/data/recovery-mode" "$ri_data/recovery-mode"
		elif ! diff -qr --no-dereference "$ri_stage/data" "$ri_data" >/dev/null 2>&1; then
			die "the staged installation state changed; refusing to start it"
		fi
		for ri_file in pantalan.env pantalan.service "${VOLUME_CAPTURE_SOCKET_UNIT##*/}" "${VOLUME_CAPTURE_UNIT##*/}"; do
			cmp -s "$ri_stage/$ri_file" "$RESTORE_DIR/$ri_file" ||
				die "the staged installation state changed; refusing to start it"
		done
		if ! cmp -s "$NEW_BIN" "$RESTORE_DIR/pantalan"; then
			die "the staged installation state changed; refusing to start it"
		fi
		rm -rf "$ri_stage"
	else
		install -m 0755 "$NEW_BIN" "$ri_stage/pantalan"
		stat -c '%d:%i' "$ri_stage/data" >"$ri_stage/data-inode"
		ri_nonce=$(od -An -N16 -tx1 /dev/urandom | tr -d ' \n')
		[ "${#ri_nonce}" -eq 32 ] || die "could not identify this restore's service account"
		printf 'Pantalan restore %s\n' "$ri_nonce" >"$ri_stage/account"
		sync -f "$ri_stage"
		restore_publish_dir "$ri_stage" "$RESTORE_DIR"
	fi

	# Don't log paths to the Recovery Kit or Key.
	start_log --restore
	step "Installing packages"
	if [ -n "$NEW_RAILPACK" ]; then
		restore_publish_file "$NEW_RAILPACK" "$RAILPACK_BIN" 0755
	fi
	install_packages
	ri_account=$(cat "$RESTORE_DIR/account")
	restore_check_account "$ri_account"
	ensure_service_user "$ri_account"

	step "Publishing the restored installation"
	restore_check_destination
	if ! path_present "$DATA_DIR"; then
		chown -R "$SERVICE_USER:$SERVICE_USER" "$RESTORE_DIR/data"
		chmod 0750 "$RESTORE_DIR/data"
		sync -f "$RESTORE_DIR/data"
		restore_publish_dir "$RESTORE_DIR/data" "$DATA_DIR"
	fi
	restore_publish_config
	restore_publish_file "$RESTORE_DIR/pantalan" "$RECOVERY_BIN" 0700
	restore_publish_file "$RESTORE_DIR/pantalan" "$BIN" 0755
	restore_publish_file "$RESTORE_DIR/pantalan.service" "$UNIT_FILE" 0644
	for ri_unit in "$VOLUME_CAPTURE_SOCKET_UNIT" "$VOLUME_CAPTURE_UNIT"; do
		restore_publish_file "$RESTORE_DIR/${ri_unit##*/}" "$ri_unit" 0644
	done

	step "Starting in Recovery Mode"
	systemctl daemon-reload
	restore_check_destination
	# Recovery Mode needs explicit Volume operations, not ordinary startup jobs.
	systemctl enable --quiet --now pantalan-volume-capture.socket ||
		die "pantalan-volume-capture.socket didn't start: see systemctl status pantalan-volume-capture.socket"
	# Persist the boundary before the service can migrate or write state.
	(umask 077; : >"$RESTORE_DIR/runtime-start")
	sync -f "$RESTORE_DIR"
	systemctl enable --quiet --now pantalan.service
	unit_active pantalan.service || die "the service did not enter Recovery Mode; see systemctl status pantalan.service"
	sync -f "$UNIT_FILE"
	# Retire the receipt atomically. Before this rename any interruption can
	# retry; afterwards all installed files and service readiness are durable.
	restore_publish_dir "$RESTORE_DIR" "$TMP_DIR/complete"
	say "Pantalan is in Recovery Mode. No workloads or ordinary startup recovery were started."
	say "Sign in with the restored Admin password. If prompted for enrollment, run sudo pantalan admin enrollment-code on this Node."
}

main() {
	# The script itself may be arriving on stdin (curl | sh); nothing below
	# reads stdin, and prompts use /dev/tty.
	exec </dev/null
	parse_args "$@"
	require_root "$@"
	if [ -n "$OPT_RESTORE" ]; then
		lock_installer
		restore_installation
		return
	fi
	if ! path_present "$BOOTSTRAP_RETRY_FILE"; then
		if path_present "$HOST_ROOT$ENV_FILE" || path_present "$HOST_ROOT$UNIT_FILE"; then
			refuse_ordinary_restore pending
		else
			refuse_ordinary_restore
		fi
	fi
	if [ -n "$OPT_VERSION" ] && [ "$OPT_VERSION" != "$DEFAULT_VERSION" ]; then
		resolve_version
		run_release_installer "$@"
		return
	fi
	lock_installer
	refuse_ordinary_restore pending
	if [ -z "$OPT_UNINSTALL$OPT_PURGE" ]; then
		resolve_version
		if [ -n "${PANTALAN_AUTOMATIC_UPGRADE:-}" ] &&
			{ path_present "$UPGRADE_SUSPENSION" || path_present "$UPGRADE_SUSPENSION.attempt"; }; then
			defer_upgrade 44 "Automatic Upgrades are suspended. Review the reason and explicitly resume them."
		fi
		if [ -n "${PANTALAN_UPGRADE_FROM:-}" ] && [ "$(installed_version || :)" != "$PANTALAN_UPGRADE_FROM" ]; then
			defer_upgrade 42 "The installed Release changed while this Upgrade was waiting. Check Releases and request the supported step again."
		fi
		compare_installed_version
	else
		if path_present "$ENV_FILE" || path_present "$UNIT_FILE"; then
			resolve_installed_layout
		fi
		if [ -n "$OPT_PURGE" ] && [ "$DATA_DIR" != "$DEFAULT_DATA_DIR" ]; then
			die "--purge cannot recursively remove a relocated data directory. Uninstall first and review that directory separately."
		fi
	fi
	refuse_ordinary_restore
	trap on_exit EXIT
	trap 'exit 130' INT
	trap 'exit 143' TERM
	if [ -n "$OPT_UNINSTALL$OPT_PURGE" ]; then
		restore_clean_work
		start_log "$@"
		remove_pantalan
		return 0
	fi

	TMP_DIR=$(mktemp -d /tmp/pantalan-install.XXXXXX)
	step "Checking this Node"
	preflight
	step "Downloading Pantalan $VERSION"
	if [ -n "$UPGRADED_FROM" ]; then
		if [ "$DOCKER_STATE" != ok ] || ! pkg_installed git || ! pkg_installed ca-certificates; then
			defer_upgrade 45 "The installed dependencies are not ready. Repair the originating Release before taking this Upgrade step."
		fi
		check_upgrade_work_source
		begin_upgrade_attempt
	fi
	download_release
	download_railpack
	step "Checking the Admin username"
	collect_inputs
	if [ -n "$UPGRADED_FROM" ]; then
		step "Checking the originating Release"
		fetch_prior_checksum
		lock_upgrade_work
		lock_installation_state
		locked_data_dir=$DATA_DIR
		resolve_installed_layout upgrade
		[ "$DATA_DIR" = "$locked_data_dir" ] ||
			defer_upgrade 42 "The configured data directory changed while the Upgrade was preparing."
		refuse_recovery_install
		if [ "$UPGRADE_RECEIPT_EXEMPT" -eq 0 ]; then
			check_upgrade_receipt
		fi
		if [ -n "$BOOTSTRAP_RETRY" ]; then
			say "Using the validated Local recovery point for this fenced legacy installation."
		else
			step "Capturing a Local recovery point"
			capture_recovery_point
			if [ "$UPGRADE_RECEIPT_EXEMPT" -eq 0 ]; then
				check_upgrade_receipt
			fi
		fi
	fi
	restore_clean_work
	start_log "$@"
	say "$SSH_PORT_DIAGNOSTIC"
	if [ -z "$UPGRADED_FROM" ]; then
		step "Installing packages"
		install_packages
	fi
	step "Setting up files"
	setup_files
	exec 8<&-
	STATE_LOCK_HELD=
	step "Creating the Admin"
	ensure_admin
	step "Starting the service"
	start_service
	step "Configuring the firewall"
	configure_firewall
	if [ -n "$BOOTSTRAP_RETRY" ]; then
		rm -f "$BOOTSTRAP_RETRY_FILE"
		sync -f "$LOCAL_RECOVERY_DIR"
		say "Pantalan is in Recovery Mode. Review surviving workloads before completing recovery."
	fi

	STEP="Printing the summary"
	stop_log
	print_summary "  $ADMIN_PASSWORD  (shown only now: sign in and keep it safe)"
	print_summary ": shown on screen only" >>"$LOG_FILE"
}

# Test-only: the unit test sources this file with PANTALAN_INSTALL_NO_MAIN set,
# to call its functions without running it.
[ -n "${PANTALAN_INSTALL_NO_MAIN:-}" ] || main "$@"
