//go:build installtest

package installtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"golang.org/x/crypto/ssh"
)

const sshOperatorConfig = `Include /etc/ssh/sshd_config.d/*.conf
Port %d
UsePAM yes
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitRootLogin prohibit-password
`

func TestSSHRootChangesOnDisposableNodes(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		logSSHFailures(t, n)
		port := 22
		if _, isVM := n.(Rebooter); !isVM && d.Name != "debian-12" {
			port = 2222
		}
		setDisposableSSHConfig(t, n, port)
		operatorBefore := operatorSSHConfig(t, n)
		first := installAs(t, n, "alice")
		if got := operatorSSHConfig(t, n); got != operatorBefore {
			t.Fatal("install changed operator SSH configuration")
		}
		login, _ := freshSSHChecker(t, n, port)
		login(true)
		api := sshChangeAPI(t, n, first.Fingerprint, first.AdminPassword, "node")
		before := api.read()
		if before.Root != domain.SSHKeyOnly || before.Ports == nil || !slices.Equal(*before.Ports, []int{port}) {
			t.Fatalf("initial SSH policy = %+v", before)
		}

		// Use a real conditional operator policy; Pantalan must refuse without changing it.
		sh(t, n, `printf '\nMatch User root\n PermitRootLogin prohibit-password\n' >> /etc/ssh/sshd_config; systemctl restart ssh.service`)
		conditional := operatorSSHConfig(t, n)
		api.want("apply", `{"root":"disable"}`, 409, "conditional")
		if got := operatorSSHConfig(t, n); got != conditional {
			t.Fatal("a refused change rewrote operator SSH files")
		}
		login(true)
		setDisposableSSHConfig(t, n, port)

		// Two Dashboard requests can race, but only one can become pending.
		results := make(chan int, 2)
		for range 2 {
			go func() {
				code, _, _ := api.post("apply", `{"root":"disable"}`)
				results <- code
			}()
		}
		codes := []int{<-results, <-results}
		slices.Sort(codes)
		if !slices.Equal(codes, []int{204, 409}) {
			t.Fatalf("concurrent apply = %v, want [204 409]", codes)
		}
		pending := api.change(domain.SSHChangePending)
		if pending.Deadline == nil || time.Until(*pending.Deadline) < 4*time.Minute || time.Until(*pending.Deadline) > 5*time.Minute {
			t.Fatalf("pending deadline = %v, want five minutes", pending.Deadline)
		}
		login(false)
		api.finish("revert", pending.ID, 204, "")
		api.change(domain.SSHChangeReverted)
		login(true)

		// A reboot must restore before the first new root login, not after a GET.
		api.apply("disable")
		login(false)
		rebootSSHNode(t, n)
		login(true)
		api.reconnect(n)
		api.change(domain.SSHChangeReverted)
		confirmed := api.apply("disable")
		login(false)
		api.finish("confirm", pending.ID, 409, "no longer pending")
		api.finish("confirm", confirmed.ID, 204, "")
		api.change(domain.SSHChangeConfirmed)
		rebootSSHNode(t, n)
		login(false)
		api.reconnect(n)
		api.change(domain.SSHChangeConfirmed)
		if newerTag != "" {
			prepareVerifiedUpgrade(t, n)
			if r := (installer{release: newerTag}).run(t, n); r.Code != 0 {
				t.Fatalf("Upgrade exited %d: %s", r.Code, r.Output())
			}
			login(false)
			api.change(domain.SSHChangeConfirmed)
		}
		if got := operatorSSHConfig(t, n); got != operatorBefore {
			t.Fatal("changing or upgrading SSH settings rewrote operator SSH files")
		}

		remove := api.apply("remove_restriction")
		login(true)
		api.finish("confirm", remove.ID, 204, "")
		if got := api.read(); got.Root != domain.SSHKeyOnly || got.RootManaged == nil || *got.RootManaged {
			t.Fatalf("after removing only Pantalan's restriction: %+v", got)
		}
		login(true)
	})
}

func TestSSHPasswordChangesOnDisposableNodes(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		logSSHFailures(t, n)
		port := 22
		if _, isVM := n.(Rebooter); !isVM && d.Name != "debian-12" {
			port = 2222
		}
		setDisposableSSHConfig(t, n, port)
		sh(t, n, `sed -i 's/^PasswordAuthentication no$/PasswordAuthentication yes/' /etc/ssh/sshd_config
			systemctl restart ssh.service`)
		first := installAs(t, n, "alice")
		login, signer := freshSSHChecker(t, n, port)
		const password = "disposable-fixture-password"
		sh(t, n, "printf 'sshcheck:"+password+"\\n' | chpasswd")
		if port == 22 {
			sh(t, n, `systemctl disable --now ssh.service; systemctl enable --now ssh.socket`)
		}

		operatorDropIn := func(config string) {
			t.Helper()
			if r := n.Run(t, Cmd{Env: []string{"CONFIG=" + config}, Script: `set -e
				path=/etc/ssh/sshd_config.d/91-operator.conf
				if [ -n "$CONFIG" ]; then printf '%s\n' "$CONFIG" > "$path"; else rm "$path"; fi
				systemctl reset-failed ssh.service
				systemctl restart ssh.service`}); r.Code != 0 {
				t.Fatalf("reload the disposable Node's operator policy: %s", r.Output())
			}
		}
		checkPassword := func(allowed bool) {
			t.Helper()
			err := freshAuthLogin(n, port, "sshcheck", ssh.Password(password))
			if allowed && err != nil || !allowed && (err == nil || !strings.Contains(err.Error(), "unable to authenticate")) {
				t.Fatalf("fresh password login allowed=%t: %v", allowed, err)
			}
		}
		api := sshChangeAPI(t, n, first.Fingerprint, first.AdminPassword, "node")
		checkPassword(true)
		root := api.apply("disable")
		login(false)
		api.want("apply", `{"password":"disable"}`, 409, "current SSH sign-in change")
		api.finish("confirm", root.ID, 204, "")

		operator := operatorSSHConfig(t, n)
		api.want("apply", `{"password":"disable"}`, 204, "")
		pending := api.change(domain.SSHChangePending)
		if got := api.read(); got.Password != domain.SSHDisabled || got.Root != domain.SSHDisabled ||
			got.PasswordManaged == nil || !*got.PasswordManaged {
			t.Fatalf("pending SSH policy = %+v, want both restrictions", got)
		}
		login(false)
		checkPassword(false)
		api.want("apply", `{"root":"remove_restriction"}`, 409, "current SSH sign-in change")
		api.finish("revert", pending.ID, 204, "")
		api.change(domain.SSHChangeReverted)
		checkPassword(true)
		login(false)

		api.want("apply", `{"password":"disable"}`, 204, "")
		checkPassword(false)
		rebootSSHNode(t, n)
		checkPassword(true)
		login(false)
		api.reconnect(n)
		api.change(domain.SSHChangeReverted)

		api.want("apply", `{"password":"disable"}`, 204, "")
		pending = api.change(domain.SSHChangePending)
		login(false)
		checkPassword(false)
		api.finish("confirm", pending.ID, 204, "")
		rebootSSHNode(t, n)
		login(false)
		checkPassword(false)
		api.reconnect(n)
		api.change(domain.SSHChangeConfirmed)
		// If the operator tightens their policy while Pantalan's restriction
		// is active, removing Pantalan's file must keep the new policy.
		operatorDropIn("PasswordAuthentication no")
		tightened := operatorSSHConfig(t, n)
		api.want("apply", `{"password":"remove_restriction"}`, 204, "")
		pending = api.change(domain.SSHChangePending)
		login(false)
		checkPassword(false)
		api.finish("confirm", pending.ID, 204, "")
		if got := api.read(); got.Password != domain.SSHDisabled || got.Root != domain.SSHDisabled ||
			got.PasswordManaged == nil || *got.PasswordManaged {
			t.Fatalf("SSH policy after removing only Pantalan's password restriction = %+v", got)
		}
		if got := operatorSSHConfig(t, n); got != tightened {
			t.Fatal("removing Pantalan's restriction changed operator files")
		}
		operatorDropIn("")
		checkPassword(true)
		login(false)
		if got := operatorSSHConfig(t, n); got != operator {
			t.Fatal("changing password sign-in rewrote operator files")
		}

		operatorDropIn("Match User sshcheck\n PasswordAuthentication yes")
		conditional := operatorSSHConfig(t, n)
		api.want("apply", `{"password":"disable"}`, 409, "conditional")
		checkPassword(true)
		if got := operatorSSHConfig(t, n); got != conditional {
			t.Fatal("a refused change rewrote the conditional operator policy")
		}

		operatorDropIn("KbdInteractiveAuthentication yes\nAuthenticationMethods publickey,keyboard-interactive:pam")
		mfa := func() {
			t.Helper()
			interactive := ssh.KeyboardInteractive(func(_, _ string, prompts []string, _ []bool) ([]string, error) {
				if len(prompts) == 0 { // PAM can send an informational message.
					return nil, nil
				}
				if len(prompts) != 1 || !strings.Contains(strings.ToLower(prompts[0]), "password") {
					return nil, fmt.Errorf("unexpected PAM prompts: %v", prompts)
				}
				return []string{password}, nil
			})
			if err := freshAuthLogin(n, port, "sshcheck", ssh.PublicKeys(signer), interactive); err != nil {
				t.Fatalf("fresh key plus PAM login: %v", err)
			}
		}
		mfa()
		mfaConfig := operatorSSHConfig(t, n)
		api.want("apply", `{"password":"disable"}`, 409, "keyboard-interactive")
		mfa()
		if got := operatorSSHConfig(t, n); got != mfaConfig {
			t.Fatal("a refused change rewrote operator MFA")
		}

		operatorDropIn("AuthenticationMethods publickey,password publickey")
		api.want("apply", `{"password":"disable"}`, 409, "explicitly require or list a password")
		login(false)

		operatorDropIn("PubkeyAuthentication no\nHostbasedAuthentication no\nGSSAPIAuthentication no")
		api.want("apply", `{"password":"disable"}`, 409, "no non-password sign-in method")
		checkPassword(true)

		// Keyboard-interactive enabled but not in an allowed chain is not a
		// password path. Leave both the directive and the key method intact.
		operatorDropIn("KbdInteractiveAuthentication yes\nAuthenticationMethods publickey")
		keyOnly := operatorSSHConfig(t, n)
		api.want("apply", `{"password":"disable"}`, 204, "")
		pending = api.change(domain.SSHChangePending)
		login(false)
		checkPassword(false)
		api.finish("revert", pending.ID, 204, "")
		if got := operatorSSHConfig(t, n); got != keyOnly {
			t.Fatal("changing password sign-in rewrote the allowed methods")
		}
	})
}

func TestAddedNodeSSHRecoveryWhileDisconnected(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		dashboard := substrate.Boot(t, d, DockerOK)
		install := installAs(t, dashboard, "alice")
		a := appNode{Node: dashboard, token: adminTokenLine.FindStringSubmatch(sh(t, dashboard, "cat /etc/pantalan/pantalan.env"))[1]}
		n := substrate.Boot(t, d, DockerOK)
		logSSHFailures(t, n)
		setDisposableSSHConfig(t, n, 22)
		sh(t, n, `systemctl disable --now ssh.service; systemctl enable --now ssh.socket; test "$(systemctl show -p MainPID --value ssh.service)" = 0`)
		operator := operatorSSHConfig(t, n)
		trustPantalan(t, n, "builder", a.publicKey(t), true)
		if _, done := a.addBuildNode(t, n, "builder"); done != "ready" {
			t.Fatalf("added Node ended %s, want ready", done)
		}
		if got := operatorSSHConfig(t, n); got != operator {
			t.Fatal("added Node setup changed operator SSH configuration")
		}
		id := a.addedNodes(t)[0]["id"].(string)
		login, signer := freshSSHChecker(t, n, 22)
		login(true)
		sh(t, n, `systemctl stop ssh.service; systemctl start ssh.socket`)
		api := sshChangeAPI(t, dashboard, install.Fingerprint, install.AdminPassword, id)
		pending := api.apply("disable")
		login(false)
		if got := readSSHReport(t, dashboard, "node"); got.Root == "disabled" {
			t.Fatal("changing the added Node changed the first Node's root policy")
		}
		sh(t, n, "systemctl stop pantalan-agent.service")
		api.waitState(domain.SSHUnavailable)
		api.finish("confirm", pending.ID, 503, "")
		sh(t, dashboard, "systemctl stop pantalan.service")
		// Shorten the actual transaction timer in this disposable Node; do
		// not invoke recovery via the API or wait five minutes per distro.
		expireSSHChange(t, n, pending.ID)
		waitForSSH(t, "Node-local expiry restores a new root SSH login", func() bool {
			return freshLogin(n, 22, "root", signer) == nil
		})
		sh(t, dashboard, `systemctl start pantalan.service &&
			timeout 15 sh -c 'until curl -ksf -o /dev/null https://127.0.0.1:8443/healthz; do sleep .1; done'`)
		sh(t, n, "systemctl start pantalan-agent.service")
		api.waitState(domain.SSHAvailable)
		api.waitForRevert(n, pending.ID)
		login(true)

		pending = api.apply("disable")
		login(false)
		sh(t, n, `printf 'InvalidOperatorSetting yes\n' > /etc/ssh/sshd_config.d/92-operator.conf`)
		api.finish("revert", pending.ID, 409, "rollback failed")
		api.change(domain.SSHChangeRollbackFailed)
		if got := sh(t, n, "cat /etc/ssh/sshd_config.d/92-operator.conf"); got != "InvalidOperatorSetting yes" {
			t.Fatalf("rollback overwrote the operator's edit: %q", got)
		}
		sh(t, n, `rm /etc/ssh/sshd_config.d/92-operator.conf`)
		expireSSHChange(t, n, pending.ID)
		waitForSSH(t, "expiry retries a failed rollback", func() bool {
			return freshLogin(n, 22, "root", signer) == nil
		})
		api.waitForRevert(n, pending.ID)

		pending = api.apply("disable")
		login(false)
		// A temporary filesystem problem must not be mistaken for permission
		// to overwrite an unrecognized file.
		collision := `p=/etc/ssh/sshd_config.d/00-pantalan-root-login.conf; `
		sh(t, n, collision+`mv "$p" "$p.saved"; mkdir "$p"`)
		api.finish("revert", pending.ID, 409, "rollback failed")
		api.change(domain.SSHChangeRollbackFailed)
		sh(t, n, collision+`rmdir "$p"; mv "$p.saved" "$p"`)
		rebootSSHNode(t, n)
		login(true)
		api.reconnect(n)
		api.waitState(domain.SSHAvailable)
		api.change(domain.SSHChangeReverted)

		const password = "disposable-fixture-password"
		sh(t, n, "printf 'sshcheck:"+password+"\\n' | chpasswd")
		sh(t, n, `sed -i 's/^PasswordAuthentication no$/PasswordAuthentication yes/' /etc/ssh/sshd_config
			systemctl restart ssh.service`)
		passwordLogin := func() error { return freshAuthLogin(n, 22, "sshcheck", ssh.Password(password)) }
		if err := passwordLogin(); err != nil {
			t.Fatalf("fresh password login before the change: %v", err)
		}
		api.want("apply", `{"password":"disable"}`, 204, "")
		pending = api.change(domain.SSHChangePending)
		login(true)
		if err := passwordLogin(); err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
			t.Fatalf("fresh password login after the change: %v", err)
		}
		if got := readSSHReport(t, dashboard, "node"); got.PasswordManaged != nil && *got.PasswordManaged {
			t.Fatal("changing the added Node installed a restriction on the first Node")
		}
		sh(t, n, "systemctl stop pantalan-agent.service")
		api.waitState(domain.SSHUnavailable)
		expireSSHChange(t, n, pending.ID)
		waitForSSH(t, "Node-local expiry restores a new password login", func() bool {
			return passwordLogin() == nil
		})
		sh(t, n, "systemctl start pantalan-agent.service")
		api.waitState(domain.SSHAvailable)
		api.waitForRevert(n, pending.ID)

		api.apply("disable")
		login(false)
		a.api(t, http.MethodDelete, "/api/v1/nodes/"+id, "")
		assertNodeAgentGone(t, n)
		login(true)
	})
}

func TestRemovalSettlesPendingSSHChanges(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		setDisposableSSHConfig(t, n, 22)
		operator := operatorSSHConfig(t, n)
		first := installAs(t, n, "alice")
		login, _ := freshSSHChecker(t, n, 22)
		api := sshChangeAPI(t, n, first.Fingerprint, first.AdminPassword, "node")
		api.apply("disable")
		login(false)
		sh(t, n, `printf 'InvalidOperatorSetting yes\n' > /etc/ssh/sshd_config.d/92-operator.conf`)
		if r := (installer{}).run(t, n, "--uninstall"); r.Code == 0 || !strings.Contains(r.Output(), "SSH rollback failed") {
			t.Fatalf("uninstall should stop on failed rollback: %s", r.Output())
		}
		sh(t, n, `test -x /usr/local/bin/pantalan &&
			systemctl is-enabled --quiet pantalan-ssh-recover.service &&
			grep -Fx 'InvalidOperatorSetting yes' /etc/ssh/sshd_config.d/92-operator.conf &&
			rm /etc/ssh/sshd_config.d/92-operator.conf`)
		if r := (installer{}).run(t, n, "--uninstall"); r.Code != 0 {
			t.Fatalf("uninstall could not retry the rollback: %s", r.Output())
		}
		login(true)
		sh(t, n, "test ! -e /usr/local/bin/pantalan")
		if r := (installer{}).run(t, n); r.Code != 0 {
			t.Fatalf("reinstall after removal: %s", r.Output())
		}
		api = sshChangeAPI(t, n, first.Fingerprint, first.AdminPassword, "node")
		pending := api.apply("disable")
		api.finish("confirm", pending.ID, 204, "")
		api.apply("remove_restriction")
		login(true)
		if r := (installer{}).run(t, n, "--purge", "--yes"); r.Code != 0 {
			t.Fatalf("purge did not settle the pending removal of the confirmed restriction: %s", r.Output())
		}
		login(false)
		if got := operatorSSHConfig(t, n); got != operator {
			t.Fatal("removal rewrote operator SSH files")
		}
	})
}

func expireSSHChange(t *testing.T, n Node, id string) {
	t.Helper()
	unit := "pantalan-ssh-revert-" + id + ".timer"
	sh(t, n, fmt.Sprintf(`set -e; d=/run/systemd/system/%s.d; mkdir -p "$d"
		printf '[Timer]\nOnActiveSec=\nOnActiveSec=1s\n' > "$d/short.conf"
		systemctl daemon-reload; systemctl restart %s`, unit, unit))
}

func rebootSSHNode(t *testing.T, n Node) {
	t.Helper()
	if reboot, ok := n.(Rebooter); ok {
		reboot.Reboot(t)
		return
	}
	// A cold container start replaces systemd, clears /run and drops
	// transient timers. The kernel reboot itself is covered on VMs.
	c := n.(*container)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	if out, err := docker(ctx, nil, "restart", c.name); err != nil {
		t.Fatalf("restart disposable Node: %v: %s", err, out)
	}
	out, err := docker(ctx, nil, "inspect", "--format", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", c.name)
	if err != nil {
		t.Fatalf("address of restarted Node: %v: %s", err, out)
	}
	c.addr = strings.TrimSpace(out)
	sh(t, c, `for i in $(seq 100); do
		state=$(systemctl is-system-running --wait 2>/dev/null) && break
		case $state in degraded) break ;; esac
		sleep 0.2
	done
	case $state in running|degraded) ;; *) echo "systemd is $state" >&2; exit 1 ;; esac`)
}

func logSSHFailures(t *testing.T, n Node) {
	t.Helper()
	t.Cleanup(func() {
		if t.Failed() {
			r := n.Run(t, Cmd{Script: `journalctl -u 'pantalan-ssh-*' -u pantalan-agent -n 100 --no-pager`})
			t.Log(r.Output())
		}
	})
}

func setDisposableSSHConfig(t *testing.T, n Node, port int) {
	t.Helper()
	script := `set -e; systemctl disable --now ssh.socket; mkdir -p /etc/ssh/sshd_config.d
		cat > /etc/ssh/sshd_config; systemctl enable ssh.service; systemctl restart ssh.service`
	if r := n.Run(t, Cmd{Script: script, Stdin: fmt.Sprintf(sshOperatorConfig, port)}); r.Code != 0 {
		t.Fatalf("set disposable SSH fixture: %s", r.Output())
	}
}

func operatorSSHConfig(t *testing.T, n Node) string {
	t.Helper()
	return sh(t, n, `cat /etc/ssh/sshd_config; for f in /etc/ssh/sshd_config.d/*.conf; do
		case "$f" in */00-pantalan-root-login.conf|*/00-pantalan-password.conf) ;; *) if [ -f "$f" ]; then cat "$f"; fi ;; esac; done`)
}

func freshSSHChecker(t *testing.T, n Node, port int) (func(bool), ssh.Signer) {
	t.Helper()
	private, public := adminKey(t, "")
	signer, err := ssh.ParsePrivateKey([]byte(private))
	if err != nil {
		t.Fatal(err)
	}
	trustPantalan(t, n, "root", public, false)
	trustPantalan(t, n, "sshcheck", public, false)
	return func(rootAllowed bool) {
		t.Helper()
		root := freshLogin(n, port, "root", signer)
		if rootAllowed && root != nil || !rootAllowed && (root == nil || !strings.Contains(root.Error(), "unable to authenticate")) {
			t.Fatalf("fresh root login allowed=%t: %v", rootAllowed, root)
		}
		if err := freshLogin(n, port, "sshcheck", signer); err != nil {
			t.Fatalf("fresh non-root login: %v", err)
		}
	}, signer
}

func freshLogin(n Node, port int, user string, signer ssh.Signer) error {
	return freshAuthLogin(n, port, user, ssh.PublicKeys(signer))
}

func freshAuthLogin(n Node, port int, user string, auth ...ssh.AuthMethod) error {
	c, err := ssh.Dial("tcp", net.JoinHostPort(n.Addr(), strconv.Itoa(port)), &ssh.ClientConfig{
		User: user, Auth: auth,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), // ephemeral disposable fixture
		Timeout:         3 * time.Second,
	})
	if err != nil {
		return err
	}
	defer c.Close()
	s, err := c.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()
	return s.Run("true")
}

type sshRequests struct {
	t            *testing.T
	client       *http.Client
	cookie       *http.Cookie
	origin, path string
}

func sshChangeAPI(t *testing.T, dashboard Node, fingerprint, password, id string) sshRequests {
	t.Helper()
	addr := net.JoinHostPort(dashboard.Addr(), "8443")
	return sshRequests{
		t, pinned(fingerprint), signIn(t, dashboard, addr, fingerprint, "alice", password),
		"https://" + addr, "/api/v1/nodes/" + id + "/ssh",
	}
}

func (a sshRequests) call(method, suffix, body string) (int, []byte, error) {
	req, err := http.NewRequest(method, a.origin+a.path+suffix, strings.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.AddCookie(a.cookie)
	req.Header.Set("Origin", a.origin)
	req.Header.Set("Content-Type", "application/json")
	res, err := a.client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	return res.StatusCode, b, err
}

func (a sshRequests) read() domain.SSHStatus {
	a.t.Helper()
	code, b, err := a.call("GET", "", "")
	var status domain.SSHStatus
	if err != nil || code != 200 || json.Unmarshal(b, &status) != nil {
		a.t.Fatalf("GET SSH status = %d %s: %v", code, b, err)
	}
	return status
}

// reconnect waits for the Dashboard of a rebooted Node, which can answer
// later than SSH. Call it after the sign-in checks: they must hold before
// any request reaches Pantalan.
func (a *sshRequests) reconnect(n Node) {
	a.t.Helper()
	a.origin = "https://" + net.JoinHostPort(n.Addr(), "8443")
	waitForSSH(a.t, "the Dashboard after a reboot", func() bool {
		code, _, err := a.call("GET", "", "")
		return err == nil && code == 200
	})
}

func (a sshRequests) waitState(state domain.SSHState) {
	a.t.Helper()
	waitForSSH(a.t, "SSH status "+string(state), func() bool { return a.read().State == state })
}

func (a sshRequests) waitForRevert(n Node, id string) {
	a.t.Helper()
	// A fresh login can succeed before recovery saves the final state.
	waitForSSH(a.t, "SSH change "+id+" to revert", func() bool {
		change := a.read().Change
		return change != nil && change.ID == id && change.State == domain.SSHChangeReverted
	})
	// Recovery publishes the reverted state before releasing the change lock.
	sh(a.t, n, "flock -w 15 /var/lib/pantalan-ssh/lock true")
}

func waitForSSH(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func (a sshRequests) change(state domain.SSHChangeState) domain.SSHChange {
	a.t.Helper()
	if got := a.read().Change; got != nil && got.State == state {
		return *got
	} else {
		a.t.Fatalf("SSH change = %+v, want %s", got, state)
		return domain.SSHChange{}
	}
}

func (a sshRequests) post(action, body string) (int, []byte, error) {
	return a.call("POST", "/"+action, body)
}

func (a sshRequests) want(action, body string, status int, message string) {
	a.t.Helper()
	if code, b, err := a.post(action, body); err != nil || code != status || !strings.Contains(string(b), message) {
		a.t.Fatalf("POST SSH %s = %d %s (%v), want %d %q", action, code, b, err, status, message)
	}
}

func (a sshRequests) apply(root string) domain.SSHChange {
	a.t.Helper()
	a.want("apply", fmt.Sprintf(`{"root":%q}`, root), 204, "")
	return a.change(domain.SSHChangePending)
}

func (a sshRequests) finish(action, id string, status int, msg string) {
	a.t.Helper()
	a.want(action, fmt.Sprintf(`{"id":%q}`, id), status, msg)
}
