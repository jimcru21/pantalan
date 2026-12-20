//go:build installtest

package installtest

import (
	"encoding/json"
	"slices"
	"testing"
)

type sshReport struct {
	State, Password, Root string
	Ports                 []int
	PasswordManaged       *bool `json:"password_managed"`
}

func readSSHReport(t *testing.T, n Node, id string) sshReport {
	t.Helper()
	var got sshReport
	if err := json.Unmarshal([]byte(apiGet(t, n, "/api/v1/nodes/"+id+"/ssh")), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSSHSignInStatusOnDisposableNodes(t *testing.T) {
	t.Parallel()
	forEachDistro(t, func(t *testing.T, d Distro) {
		n := substrate.Boot(t, d, DockerOK)
		installAs(t, n, "alice")
		firewallBefore := sh(t, n, "ufw show added")
		check := func(ports []int, password, root string) {
			t.Helper()
			got := readSSHReport(t, n, "node")
			if got.State != "available" || got.Ports == nil || !slices.Equal(got.Ports, ports) || got.Password != password || got.Root != root {
				t.Fatalf("SSH status = %+v, want available, ports %v, password %s, root %s", got, ports, password, root)
			}
		}

		if d.Name == "debian-12" {
			sh(t, n, `systemctl stop ssh.service &&
				systemctl start ssh.socket &&
				test "$(systemctl show --property=MainPID --value ssh.service)" = 0 &&
				test ! -e /run/sshd`)
			check([]int{22}, "allowed", "key_only")
			sh(t, n, `systemctl is-active --quiet ssh.socket &&
				test "$(systemctl show --property=MainPID --value ssh.service)" = 0 &&
				test ! -e /run/sshd`)
		}

		// Check live listeners, not all ports in the config, and use distinct
		// ports for the service and for an idle socket (before any SSH login).
		sh(t, n, `systemctl disable --now ssh.socket
			systemctl stop ssh.service
			systemctl daemon-reload
			printf 'Port 2222\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin prohibit-password\n' >/etc/ssh/sshd_config
			systemctl start ssh.service
			ss -Hltnp 'sport = :2222' | grep -q '"sshd"'`)
		check([]int{2222}, "disabled", "key_only")

		sh(t, n, `printf 'Port 2222\nPasswordAuthentication yes\nKbdInteractiveAuthentication no\nPermitRootLogin no\n' >/etc/ssh/sshd_config`)
		check([]int{2222}, "unverified", "unverified")
		sh(t, n, "systemctl restart ssh.service")
		check([]int{2222}, "allowed", "disabled")

		sh(t, n, `printf 'Port 2222\nPasswordAuthentication no\nKbdInteractiveAuthentication yes\nUsePAM yes\nPermitRootLogin no\n' >/etc/ssh/sshd_config
			systemctl restart ssh.service`)
		check([]int{2222}, "conditional", "disabled")

		sh(t, n, `printf 'Port 2222\nPasswordAuthentication yes\nKbdInteractiveAuthentication no\nAuthenticationMethods publickey,password\nPermitRootLogin no\n' >/etc/ssh/sshd_config
			systemctl restart ssh.service`)
		check([]int{2222}, "conditional", "disabled")

		sh(t, n, `install -d /etc/ssh/sshd_config.d
			printf 'Match User root\n PermitRootLogin yes\n' >/etc/ssh/sshd_config.d/91-test.conf
			printf 'Include /etc/ssh/sshd_config.d/91-test.conf\n' >>/etc/ssh/sshd_config
			systemctl restart ssh.service`)
		check([]int{2222}, "conditional", "conditional")

		sh(t, n, `systemctl stop ssh.service
			printf 'Port 2222\nPasswordAuthentication yes\nKbdInteractiveAuthentication no\nPermitRootLogin no\n' >/etc/ssh/sshd_config
			install -d /etc/systemd/system/ssh.socket.d
			printf '[Socket]\nListenStream=\nListenStream=0.0.0.0:2224\nListenStream=[::]:2224\nListenStream=[::]:2223\nBindIPv6Only=ipv6-only\n' >/etc/systemd/system/ssh.socket.d/zz-listen.conf
			systemctl daemon-reload && systemctl start ssh.socket
			ss -Hltnp 'sport = :2223' | grep -q '"systemd"'`)
		check([]int{2223, 2224}, "allowed", "disabled")
		sh(t, n, `printf 'Include /etc/ssh/sshd_config.d/91-test.conf\n' >>/etc/ssh/sshd_config`)
		check([]int{2223, 2224}, "conditional", "conditional")
		sh(t, n, `test "$(systemctl show --property=MainPID --value ssh.service)" = 0 &&
			test ! -e /run/sshd &&
			systemctl stop ssh.socket`)
		check([]int{}, "unverified", "unverified")
		if after := sh(t, n, "ufw show added"); after != firewallBefore {
			t.Errorf("reading SSH status changed the Firewall: %s", after)
		}
	})
}
