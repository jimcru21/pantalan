package sshprotection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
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

// Journald can lose the sender's unit and command name if an SSH session exits before it reads the message. The kernel-supplied UID survives.
const journalMatch = "_SYSTEMD_UNIT=ssh.service _COMM=sshd + _SYSTEMD_UNIT=ssh.service _COMM=sshd-session" +
	" + _TRANSPORT=syslog _UID=0 SYSLOG_IDENTIFIER=sshd + _TRANSPORT=syslog _UID=0 SYSLOG_IDENTIFIER=sshd-session"

const (
	findTime = "600"
	banTime  = "600"
	maxRetry = "5"
)

const jailConfig = `[pantalan-sshd]
enabled = true
backend = systemd
filter = pantalan-sshd
findtime = ` + findTime + `
bantime = ` + banTime + `
maxretry = ` + maxRetry + `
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

func prepareJail(ctx context.Context, ports []int, listeners []string) error {
	config, _, err := captureConfig(ports, listeners)
	if err != nil {
		return err
	}
	existing, err := os.ReadFile(unitFile)
	newUnit := errors.Is(err, os.ErrNotExist)
	if !newUnit && (err != nil || string(existing) != unitConfig) {
		return errors.New("the Pantalan Fail2Ban unit isn't owned by Pantalan")
	}
	for _, dir := range []string{configDir, configDir + "/filter.d", configDir + "/action.d", detectionDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	for _, file := range []struct{ path, data string }{
		{configDir + "/fail2ban.conf", "[Definition]\nlogtarget = STDOUT\ndbfile = None\nallowipv6 = yes\n"},
		{configDir + "/jail.conf", "[DEFAULT]\n"},
		{configDir + "/filter.d/pantalan-sshd.conf", "[INCLUDES]\nbefore = /etc/fail2ban/filter.d/sshd.conf\n\n[Definition]\njournalmatch = " + journalMatch + "\n"},
		{actionFile, config},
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

func ownsJail() bool {
	for path, want := range map[string]string{jailFile: jailConfig, unitFile: unitConfig} {
		config, err := os.ReadFile(path)
		if err != nil || string(config) != want {
			return false
		}
	}
	return true
}

func coverageProblem(ctx context.Context, ports []int, listeners []string) string {
	if len(ports) == 0 {
		return "Pantalan couldn't verify the Node's active OpenSSH listeners."
	}
	for _, setting := range [...]struct{ name, want string }{
		{"findtime", findTime}, {"bantime", banTime}, {"maxretry", maxRetry},
	} {
		got, err := ownClient(ctx, "get", jail, setting.name)
		if err != nil || strings.TrimSpace(got) != setting.want {
			return "Pantalan couldn't verify that its running SSH jail uses the fixed ban policy. Disable protection and enable it again after checking Fail2Ban settings."
		}
	}
	match, err := ownClient(ctx, "get", jail, "journalmatch")
	if err != nil || !strings.Contains(match, "_SYSTEMD_UNIT=ssh.service") || !strings.Contains(match, "_COMM=sshd-session") || !journalAvailable(ctx) {
		return "Pantalan couldn't verify that its SSH jail can read OpenSSH's system journal."
	}
	chain, err := command(ctx, "/usr/sbin/nft", "--numeric", "list", "chain", "inet", table, "input")
	rules, ruleErr := listenerRules(listeners)
	prefix := "table inet " + table + " { chain input { type filter hook input priority -1; policy accept; "
	got := strings.Join(strings.Fields(chain), " ")
	port := nftPorts(ports)
	legacy := prefix + "tcp dport " + port + " ip saddr @v4 drop tcp dport " + port + " ip6 saddr @v6 drop } }"
	if err != nil || ruleErr != nil || (got != legacy && got != prefix+strings.Join(rules, " ")+" } }") {
		return "Pantalan couldn't verify that bans cover all active SSH ports. Disable protection and enable it again after checking the Node's listeners and nftables support."
	}
	return ""
}

func activeBans(ctx context.Context) ([]string, error) {
	out, err := ownClient(ctx, "get", jail, "banip")
	if err != nil {
		return nil, err
	}
	bans := strings.Fields(out)
	for i, value := range bans {
		addr, err := netip.ParseAddr(value)
		if err != nil || addr.Zone() != "" {
			return nil, fmt.Errorf("invalid address in Fail2Ban's ban list: %q", value)
		}
		bans[i] = addr.String()
	}
	slices.Sort(bans)
	return bans, nil
}

func (s System) unban(ctx context.Context, ip netip.Addr) domain.SSHProtection {
	current := s.status(ctx)
	if current.ActiveBans == nil {
		if current.Problem == "" {
			current.Problem = "Pantalan's SSH jail isn't running."
		}
		return current
	}
	addr := ip.String()
	if !slices.Contains(current.ActiveBans, addr) {
		current.Problem = "This address no longer has an active ban in Pantalan's SSH jail."
		return current
	}
	count, err := ownClient(ctx, "set", jail, "unbanip", addr)
	if err != nil || strings.TrimSpace(count) != "1" {
		return failure(true, "Pantalan couldn't verify that it lifted the SSH ban. Check the current bans before trying again.", err)
	}
	bans, err := activeBans(ctx)
	if err != nil || slices.Contains(bans, addr) {
		return failure(true, "Pantalan couldn't verify that the address is no longer banned.", err)
	}
	if err := verifyBanRemoved(ctx, ip, command); err != nil {
		return failure(true, "Pantalan couldn't verify that the SSH block was removed from the Node.", err)
	}
	// The mutation's Problem describes the unban, not unrelated coverage drift.
	current.ActiveBans, current.Problem = bans, ""
	return current
}

var errSSHBanStillEnforced = errors.New("the address is still in the nftables ban set")

func sshBanSet(ip netip.Addr) string {
	if ip.Is4() {
		return "v4"
	}
	return "v6"
}

func verifyBanRemoved(ctx context.Context, ip netip.Addr, run func(context.Context, string, ...string) (string, error)) error {
	// Fail2Ban can report an unban even if its nftables action failed.
	set := sshBanSet(ip)
	out, err := run(ctx, nft, "--json", "--numeric", "list", "set", "inet", table, set)
	if err != nil {
		return err
	}
	var reply struct {
		Nftables []struct {
			Set struct {
				Name string   `json:"name"`
				Elem []string `json:"elem"`
			} `json:"set"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal([]byte(out), &reply); err != nil {
		return err
	}
	for _, entry := range reply.Nftables {
		if entry.Set.Name == set {
			for _, addr := range entry.Set.Elem {
				elem, err := netip.ParseAddr(addr)
				if err != nil {
					return err
				}
				if elem == ip {
					return errSSHBanStillEnforced
				}
			}
			return nil
		}
	}
	return errors.New("nftables did not report the ban set")
}
