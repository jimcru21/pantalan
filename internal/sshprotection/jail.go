package sshprotection

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const unitConfig = `[Unit]
Description=Fail2Ban for Pantalan SSH brute-force protection
After=network.target nftables.service ufw.service systemd-journald.service

[Service]
Environment=PYTHONNOUSERSITE=1
RuntimeDirectory=pantalan-fail2ban
ExecStart=/usr/bin/fail2ban-server -f -x -c /etc/pantalan-ssh-protection -s /run/pantalan-fail2ban/fail2ban.sock -p /run/pantalan-fail2ban/fail2ban.pid start
ExecStop=/usr/bin/fail2ban-client -s /run/pantalan-fail2ban/fail2ban.sock stop
NoNewPrivileges=yes
CapabilityBoundingSet=CAP_NET_ADMIN
Restart=on-failure

[Install]
WantedBy=multi-user.target
`

const journalMatch = "_SYSTEMD_UNIT=ssh.service _COMM=sshd + _SYSTEMD_UNIT=ssh.service _COMM=sshd-session"

const jailConfig = `[pantalan-sshd]
enabled = true
backend = systemd
filter = pantalan-sshd
findtime = 600
bantime = 600
maxretry = 5
usedns = no
ignoreself = true
action = pantalan-nft
`

const actionConfig = `[Definition]
actionstart = /usr/sbin/nft 'create table inet pantalan_ssh; add chain inet pantalan_ssh input { type filter hook input priority -1; policy accept; }; add set inet pantalan_ssh v4 { type ipv4_addr; }; add set inet pantalan_ssh v6 { type ipv6_addr; }; add rule inet pantalan_ssh input tcp dport %s ip saddr @v4 drop; add rule inet pantalan_ssh input tcp dport %s ip6 saddr @v6 drop'
actioncheck = /usr/sbin/nft list chain inet pantalan_ssh input
              /usr/sbin/nft list set inet pantalan_ssh <set>
actionstop = /usr/sbin/nft delete table inet pantalan_ssh
actionban = /usr/sbin/nft 'add element inet pantalan_ssh <set> { <ip> }'
actionunban = /usr/sbin/nft 'delete element inet pantalan_ssh <set> { <ip> }'

[Init]
actionstart_on_demand = false
set = v4

[Init?family=inet6]
set = v6
`

func nftPorts(ports []int) string {
	values := make([]string, len(ports))
	for i, port := range ports {
		values[i] = strconv.Itoa(port)
	}
	if len(values) == 1 {
		return values[0]
	}
	return "{ " + strings.Join(values, ", ") + " }"
}

func prepareJail(ctx context.Context, ports []int) error {
	existing, err := os.ReadFile(unitFile)
	newUnit := errors.Is(err, os.ErrNotExist)
	if !newUnit && (err != nil || string(existing) != unitConfig) {
		return errors.New("the Pantalan Fail2Ban unit isn't owned by Pantalan")
	}
	for _, dir := range []string{configDir, configDir + "/filter.d", configDir + "/action.d"} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	portsText := nftPorts(ports)
	for _, file := range []struct{ path, data string }{
		{configDir + "/fail2ban.conf", "[Definition]\nlogtarget = STDOUT\ndbfile = None\nallowipv6 = yes\n"},
		{configDir + "/jail.conf", "[DEFAULT]\n"},
		{configDir + "/filter.d/pantalan-sshd.conf", "[INCLUDES]\nbefore = /etc/fail2ban/filter.d/sshd.conf\n\n[Definition]\njournalmatch = " + journalMatch + "\n"},
		{configDir + "/action.d/pantalan-nft.conf", fmt.Sprintf(actionConfig, portsText, portsText)},
		{jailFile, jailConfig},
	} {
		if err := os.WriteFile(file.path, []byte(file.data), 0600); err != nil {
			return err
		}
	}
	if newUnit {
		if err := os.WriteFile(unitFile, []byte(unitConfig), 0644); err != nil {
			return err
		}
		if _, err := systemctl(ctx, "daemon-reload"); err != nil {
			return err
		}
	}
	if _, err := ownClient(ctx, "-t"); err != nil {
		return err
	}
	if _, err := ownClient(ctx, "ping"); err == nil {
		if _, err := ownClient(ctx, "reload"); err != nil {
			return err
		}
	} else if _, err := systemctl(ctx, "start", unit); err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	for {
		if _, err := ownClient(wait, "status", jail); err == nil {
			if exists, _ := hasTable(wait); exists {
				return nil
			}
		}
		select {
		case <-wait.Done():
			return errors.New("the SSH jail or its nftables table didn't start")
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func removeJail(ctx context.Context) error {
	if _, err := os.Stat(jailFile); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if _, err := ownClient(ctx, "status", jail); err == nil {
		if _, err := ownClient(ctx, "stop", jail); err != nil {
			return err
		}
	} else if _, err := ownClient(ctx, "ping"); err != nil {
		// If the service is alive but unreachable, it could still be applying bans.
		state, stateErr := systemctl(ctx, "show", "--property=ActiveState", "--value", unit)
		if stateErr != nil || !slices.Contains([]string{"inactive", "failed"}, strings.TrimSpace(state)) {
			return errors.Join(err, stateErr)
		}
	}
	if exists, err := hasTable(ctx); err != nil {
		return err
	} else if exists {
		if _, err := command(ctx, "/usr/sbin/nft", "delete", "table", "inet", table); err != nil {
			return err
		}
	}
	return os.Remove(jailFile)
}

func hasTable(ctx context.Context) (bool, error) {
	out, err := command(ctx, "/usr/sbin/nft", "list", "tables")
	return slices.Contains(strings.Split(out, "\n"), "table inet "+table), err
}

func verify(ctx context.Context, ports []int) domain.SSHProtection {
	if _, err := ownClient(ctx, "status", jail); err != nil {
		return problem(true, "Pantalan's Fail2Ban jail isn't running.")
	}
	match, err := ownClient(ctx, "get", jail, "journalmatch")
	if err != nil || !strings.Contains(match, "_SYSTEMD_UNIT=ssh.service") || !strings.Contains(match, "_COMM=sshd-session") || !journalAvailable(ctx) {
		return problem(true, "Pantalan couldn't verify that its SSH jail can read OpenSSH's system journal.")
	}
	chain, err := command(ctx, "/usr/sbin/nft", "--numeric", "list", "chain", "inet", table, "input")
	portMatch := "tcp dport " + nftPorts(ports)
	want := "table inet " + table + " { chain input { type filter hook input priority -1; policy accept; " +
		portMatch + " ip saddr @v4 drop " + portMatch + " ip6 saddr @v6 drop } }"
	if err != nil || strings.Join(strings.Fields(chain), " ") != want {
		return problem(true, "Pantalan couldn't verify that bans cover all active SSH ports. Disable protection and enable it again after checking the Node's listeners and nftables support.")
	}
	return domain.SSHProtection{State: domain.SSHProtectionOn, Managed: true, Ports: ports}
}
