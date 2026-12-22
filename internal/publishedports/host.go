package publishedports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const unitDir = "/etc/systemd/system/"
const unitOwner = "# Owned by Pantalan Docker published port protection.\n"
const timer = "pantalan-docker-protection.timer"

var protectionUnits = []struct{ file, config string }{
	{"pantalan-docker-protection.service", `[Unit]
Description=Verify Pantalan Docker published port protection

[Service]
Type=oneshot
ExecStart=/usr/local/bin/pantalan firewall docker-reconcile
TimeoutStartSec=45
`},
	{timer, `[Unit]
Description=Reconcile Pantalan Docker published port protection

[Timer]
OnBootSec=2s
OnUnitInactiveSec=5s
AccuracySec=1s

[Install]
WantedBy=timers.target
`},
	{"docker.service.d/90-pantalan-docker-protection.conf", `[Service]
ExecStartPre=+/usr/local/bin/pantalan firewall docker-prepare
`},
}

func installUnits(ctx context.Context) error {
	for _, unit := range protectionUnits {
		path := unitDir + unit.file
		owned, err := ownedUnit(path)
		if err != nil {
			return err
		}
		if owned {
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if string(b) == unitOwner+unit.config {
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			return err
		}
		if err := atomicWrite(path, []byte(unitOwner+unit.config), 0644); err != nil {
			return err
		}
	}
	if _, err := command(ctx, "systemctl", "daemon-reload"); err != nil {
		return err
	}
	_, err := command(ctx, "systemctl", "enable", "--now", timer)
	return err
}

func removeUnits(ctx context.Context) error {
	var result error
	changed := false
	for _, unit := range protectionUnits {
		path := unitDir + unit.file
		owned, err := ownedUnit(path)
		if err != nil || !owned {
			result = errors.Join(result, err)
			continue
		}
		if unit.file == timer {
			if _, err := command(ctx, "systemctl", "disable", "--now", timer); err != nil {
				result = errors.Join(result, err)
				continue
			}
		}
		result = errors.Join(result, os.Remove(path))
		changed = true
	}
	if changed {
		_, err := command(ctx, "systemctl", "daemon-reload")
		result = errors.Join(result, err)
	}
	return result
}

func ownedUnit(path string) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !strings.HasPrefix(string(b), unitOwner) {
		return false, fmt.Errorf("%s is not owned by Docker published port protection", path)
	}
	return true, nil
}

func externalFirewall(ctx context.Context) (string, error) {
	for _, tool := range []string{"nft", "iptables", "ip6tables", "ip", "nsenter"} {
		if _, err := exec.LookPath(tool); err != nil {
			return "This Node needs " + tool + " to verify Docker published port protection", nil
		}
	}
	if b, err := os.ReadFile("/etc/docker/daemon.json"); err == nil {
		var config map[string]json.RawMessage
		if err := json.Unmarshal(b, &config); err != nil {
			return "The Docker daemon configuration could not be verified", nil
		}
		if string(config["allow-direct-routing"]) == "true" {
			return "Docker uses allow-direct-routing, which is not covered", nil
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	if reason, err := nftablesFirewall(ctx); reason != "" || err != nil {
		return reason, err
	}
	for i, tool := range []string{"iptables", "ip6tables"} {
		for _, table := range []string{"nat", "mangle"} {
			rules, err := command(ctx, tool, "-w", "3", "-t", table, "-S")
			if err != nil {
				return "", err
			}
			for line := range strings.SplitSeq(string(rules), "\n") {
				if strings.Contains(line, "-j MARK") || strings.Contains(line, "-j CONNMARK") ||
					(!strings.HasPrefix(line, "-A DOCKER ") && (strings.Contains(line, "-j DNAT") || strings.Contains(line, "-j REDIRECT"))) {
					return "The Node has custom NAT or packet-marking rules", nil
				}
			}
		}
		verified, err := verifyDirectRouteDrops(ctx, tool)
		if err != nil {
			return "", err
		}
		if !verified {
			return "Docker's forwarding rules do not block direct routing", nil
		}
		raw, err := command(ctx, "ip", []string{"-4", "-6"}[i], "-j", "rule", "show")
		if err != nil {
			return "", err
		}
		if strings.Contains(string(raw), `"fwmark"`) {
			return "The Node routes by firewall marks", nil
		}
	}
	return "", nil
}

func nftablesFirewall(ctx context.Context) (string, error) {
	tables, err := command(ctx, "nft", "list", "tables")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(tables), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 3 || fields[0] != "table" {
			return "The Node's nftables tables could not be verified", nil
		}
		family, name := fields[1], fields[2]
		if (family == "inet" || family == "bridge") && name == "pantalan_docker" {
			continue
		}
		if family == "inet" && name == "filter" {
			stock, err := emptyAcceptTable(ctx)
			if err != nil {
				return "", err
			}
			if stock {
				continue
			}
		}
		if family == "inet" && (name == "pantalan_ssh" || name == "pantalan_ssh_shared") {
			dropOnly, err := sshDropOnlyTable(ctx, name)
			if err != nil {
				return "", err
			}
			if dropOnly {
				continue
			}
		}
		if (family != "ip" && family != "ip6") || !iptablesTable(name) {
			return "The Node has a custom nftables table: " + name, nil
		}
	}
	return "", nil
}

// Check installed rules too: the daemon can still be using an older on-disk configuration.
func verifyDirectRouteDrops(ctx context.Context, tool string) (bool, error) {
	filter, err := command(ctx, tool, "-w", "3", "-t", "filter", "-S", "DOCKER")
	if err != nil {
		return false, err
	}
	if !strings.Contains(string(filter), " -j ACCEPT") {
		return true, nil
	}
	raw, err := command(ctx, tool, "-w", "3", "-t", "raw", "-S", "PREROUTING")
	if err != nil {
		return false, err
	}
	drops := make(map[string]bool)
	for line := range strings.SplitSeq(string(raw), "\n") {
		if strings.HasPrefix(line, "-A PREROUTING ") {
			if !strings.HasSuffix(line, " -j DROP") {
				return false, nil
			}
			drops[line] = true
		}
	}
	for line := range strings.SplitSeq(string(filter), "\n") {
		if !strings.HasSuffix(line, " -j ACCEPT") {
			continue
		}
		var dest, bridge string
		fields := strings.Fields(line)
		for i, field := range fields[:len(fields)-1] {
			switch field {
			case "-d":
				dest = fields[i+1]
			case "-o":
				bridge = fields[i+1]
			}
		}
		if dest == "" || bridge == "" || !drops["-A PREROUTING -d "+dest+" ! -i "+bridge+" -j DROP"] {
			return false, nil
		}
	}
	return true, nil
}

// Debian's stock nftables service loads empty, accepting base chains.
func emptyAcceptTable(ctx context.Context) (bool, error) {
	var table struct {
		Nftables []map[string]json.RawMessage
	}
	if err := jsonCommand(ctx, &table, "nft", "-j", "list", "table", "inet", "filter"); err != nil {
		return false, err
	}
	for _, entry := range table.Nftables {
		for kind, raw := range entry {
			switch kind {
			case "metainfo", "table":
			case "chain":
				var chain struct{ Policy string }
				if err := json.Unmarshal(raw, &chain); err != nil || chain.Policy != "accept" {
					return false, err
				}
			default:
				return false, nil
			}
		}
	}
	return true, nil
}

// Both SSH ban tables can only drop local input; a name alone doesn't prove that.
func sshDropOnlyTable(ctx context.Context, name string) (bool, error) {
	var table struct {
		Nftables []map[string]json.RawMessage
	}
	if err := jsonCommand(ctx, &table, "nft", "-j", "-t", "list", "table", "inet", name); err != nil {
		return false, err
	}
	input := false
	for _, entry := range table.Nftables {
		for kind, raw := range entry {
			switch kind {
			case "metainfo", "table", "set":
			case "chain":
				var chain struct{ Name, Type, Hook, Policy string }
				if err := json.Unmarshal(raw, &chain); err != nil {
					return false, err
				}
				if input || chain.Name != "input" || chain.Type != "filter" || chain.Hook != "input" || chain.Policy != "accept" {
					return false, nil
				}
				input = true
			case "rule":
				var rule struct {
					Chain string
					Expr  []map[string]json.RawMessage
				}
				if err := json.Unmarshal(raw, &rule); err != nil {
					return false, err
				}
				if rule.Chain != "input" || len(rule.Expr) == 0 {
					return false, nil
				}
				matches, drop := rule.Expr[:len(rule.Expr)-1], rule.Expr[len(rule.Expr)-1]
				for _, expr := range matches {
					if len(expr) != 1 || expr["match"] == nil {
						return false, nil
					}
				}
				if len(drop) != 1 || string(drop["drop"]) != "null" {
					return false, nil
				}
			default:
				return false, nil
			}
		}
	}
	return input, nil
}

func iptablesTable(name string) bool {
	switch name {
	case "filter", "nat", "mangle", "raw", "security":
		return true
	default:
		return false
	}
}
