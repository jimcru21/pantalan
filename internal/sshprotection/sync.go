package sshprotection

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const (
	detectionDir = configDir + "/detections"
	policyFile   = configDir + "/shared-bans.json"
	actionFile   = configDir + "/action.d/pantalan-nft.conf"
	nft          = "/usr/sbin/nft"
	sharedTable  = "pantalan_ssh_shared"
	sharedOwner  = `comment "Pantalan managed SSH ban replicas"`
	captureBan   = ` && (umask 077; printf '%s %s %s\n' '<ip>' '<time>' '<bantime>' >` + detectionDir + `/.<ip>_<time> && /usr/bin/mv -f ` + detectionDir + `/.<ip>_<time> ` + detectionDir + `/<ip>_<time>)`
)

func (s System) SyncSSHBans(ctx context.Context, policy domain.SSHBanPolicy) (domain.SSHBanReport, error) {
	return s.sync(ctx, &policy)
}

// RestoreSSHBans keeps the Node's last policy and local detections while its
// Node agent can't reach Pantalan. The kernel expires installed copies on its own.
func (s System) RestoreSSHBans(ctx context.Context) {
	for ctx.Err() == nil {
		call, cancel := context.WithTimeout(ctx, 4*time.Second)
		report, err := s.sync(call, nil)
		cancel()
		if err == nil && report.State == domain.SSHProtectionOff {
			return
		}
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func (s System) sync(ctx context.Context, desired *domain.SSHBanPolicy) (domain.SSHBanReport, error) {
	lock, err := protectionLock(ctx)
	if err != nil {
		return domain.SSHBanReport{}, err
	}
	defer lock.Close()
	status := s.status(ctx)
	report := domain.SSHBanReport{State: status.State}
	if status.State != domain.SSHProtectionOn {
		if err := writeSharedRules(ctx, nil, nil); err != nil {
			return report, err
		}
		if !status.Managed && status.State != domain.SSHProtectionOff {
			report.RemovalsVerified = status.State == domain.SSHProtectionOperator
			return report, nil
		}
	}

	var listeners []string
	if status.State == domain.SSHProtectionOn {
		_, listeners = s.Listeners(ctx)
		if !slices.Equal(listenerPorts(listeners), status.Ports) {
			return report, errors.New("SSH listeners changed during ban reconciliation")
		}
		// Existing tickets stay local; migrate the action, not the jail.
		if err := enableCapture(ctx, status.Ports, listeners); err != nil {
			return report, err
		}
	}
	policy, err := readPolicy()
	if err != nil {
		return report, err
	}
	now := time.Now()
	if desired != nil {
		if err := mergePolicy(&policy, *desired, now); err != nil {
			return report, err
		}
	}
	report.Detected, err = detections(now, policy.Removed, true)
	if err != nil {
		return report, err
	}
	if status.ActiveBans != nil {
		for _, d := range report.Detected {
			if d.StartedAt.After(policy.Removed[d.IP]) {
				continue
			}
			ip, _ := domain.SSHBanAddress(d.IP)
			if slices.Contains(status.ActiveBans, d.IP) {
				if status := s.unban(ctx, ip); status.Problem != "" {
					return report, errors.New(status.Problem)
				}
			} else if err := removeStaleBan(ctx, ip, command); err != nil {
				return report, err
			}
		}
	}
	if status.State != domain.SSHProtectionOn {
		report.RemovalsVerified = status.ActiveBans != nil || status.State == domain.SSHProtectionOff
		return report, nil
	}

	// Local detection continues while disconnected. If Fail2Ban has restarted,
	// its volatile tickets are gone; the durable detections retain the remainder.
	enforce := maps.Clone(policy.Active)
	if enforce == nil {
		enforce = make(map[string]time.Time)
	}
	for _, d := range report.Detected {
		if d.StartedAt.After(policy.Removed[d.IP]) && d.ExpiresAt.After(enforce[d.IP]) {
			enforce[d.IP] = d.ExpiresAt
		}
	}
	rules, err := listenerRules(listeners)
	if err != nil {
		return report, err
	}
	for _, family := range [...]int{4, 6} {
		suffix := fmt.Sprintf(" saddr @v%d drop", family)
		if slices.ContainsFunc(rules, func(r string) bool { return strings.HasSuffix(r, suffix) }) {
			report.Families = append(report.Families, family)
		}
	}
	for address := range enforce {
		if !slices.Contains(report.Families, domain.SSHBanFamily(address)) {
			delete(enforce, address)
		}
	}
	if err := writeSharedRules(ctx, rules, enforce); err != nil {
		return report, err
	}
	report.Enforced = enforce
	report.RemovalsVerified = true
	return report, nil
}

// Fail2Ban can forget its ticket before its unban action removes the element.
func removeStaleBan(ctx context.Context, ip netip.Addr, run func(context.Context, string, ...string) (string, error)) error {
	err := verifyBanRemoved(ctx, ip, run)
	if !errors.Is(err, errSSHBanStillEnforced) {
		return err
	}
	if _, err := run(ctx, nft, "delete", "element", "inet", table, sshBanSet(ip), "{", ip.String(), "}"); err != nil {
		return err
	}
	return verifyBanRemoved(ctx, ip, run)
}

func readPolicy() (domain.SSHBanPolicy, error) {
	var policy domain.SSHBanPolicy
	data, err := os.ReadFile(policyFile)
	if errors.Is(err, os.ErrNotExist) {
		return policy, nil
	}
	if err == nil {
		err = json.Unmarshal(data, &policy)
	}
	return policy, err
}

func mergePolicy(policy *domain.SSHBanPolicy, desired domain.SSHBanPolicy, now time.Time) error {
	desired.Active = maps.Clone(desired.Active)
	desired.Removed = maps.Clone(desired.Removed)
	for ip, expires := range desired.Active {
		if addr, ok := domain.SSHBanAddress(ip); !ok || addr.String() != ip || expires.Sub(now) > domain.SSHBanDuration+5*time.Second {
			return errors.New("invalid shared SSH ban")
		}
	}
	if desired.Removed == nil {
		desired.Removed = make(map[string]time.Time)
	}
	for ip, cutoff := range desired.Removed {
		if addr, ok := domain.SSHBanAddress(ip); !ok || addr.String() != ip || cutoff.After(now.Add(5*time.Second)) {
			return errors.New("invalid shared SSH ban removal")
		}
	}
	for ip, cutoff := range policy.Removed {
		if now.Sub(cutoff) < domain.SSHBanDuration && cutoff.After(desired.Removed[ip]) {
			desired.Removed[ip] = cutoff
		}
	}
	for ip, expires := range desired.Active {
		if !expires.After(now) || !expires.Add(-domain.SSHBanDuration).After(desired.Removed[ip]) {
			delete(desired.Active, ip)
		}
	}
	if !maps.EqualFunc(desired.Active, policy.Active, time.Time.Equal) || !maps.EqualFunc(desired.Removed, policy.Removed, time.Time.Equal) {
		data, err := json.Marshal(desired)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(configDir, 0700); err != nil {
			return err
		}
		if err := replaceFile(policyFile, data); err != nil {
			return err
		}
	}
	*policy = desired
	return nil
}

func enableCapture(ctx context.Context, ports []int, listeners []string) error {
	current, err := os.ReadFile(actionFile)
	if err != nil {
		return err
	}
	port := nftPorts(ports)
	old := fmt.Sprintf(actionConfig, port, port)
	updated, rules, err := captureConfig(ports, listeners)
	if err != nil {
		return err
	}
	if string(current) == updated {
		return nil
	}
	if string(current) != old {
		return errors.New("Pantalan couldn't verify ownership of its SSH ban action")
	}
	if err := os.MkdirAll(detectionDir, 0700); err != nil {
		return err
	}
	start, _, _ := strings.Cut(strings.TrimPrefix(updated, "[Definition]\nactionstart = "), "\n")
	if _, err := ownClient(ctx, "set", jail, "action", "pantalan-nft", "actionstart", start); err != nil {
		return err
	}
	if _, err := ownClient(ctx, "set", jail, "action", "pantalan-nft", "actionban", captureCommand()); err != nil {
		return err
	}
	var update strings.Builder
	fmt.Fprintf(&update, "flush chain inet %s input\n", table)
	writeRules(&update, table, rules)
	if err := nftBatch(ctx, &update); err != nil {
		return err
	}
	return replaceFile(actionFile, []byte(updated))
}

const localBanCommand = `/usr/sbin/nft 'add element inet pantalan_ssh <set> { <ip> }'`

func captureCommand() string { return localBanCommand + captureBan }

func captureConfig(ports []int, listeners []string) (string, []string, error) {
	rules, err := listenerRules(listeners)
	if err != nil {
		return "", nil, err
	}
	p := nftPorts(ports)
	config := fmt.Sprintf(actionConfig, p, p)
	begin, rest, _ := strings.Cut(config, "; add rule inet "+table)
	_, rest, _ = strings.Cut(rest, "'\n")
	var update strings.Builder
	writeRules(&update, table, rules)
	start := strings.ReplaceAll(strings.TrimSuffix(update.String(), "\n"), "\n", "; ")
	// The Fail2Ban config parser interpolates %, unlike a live action update.
	return strings.Replace(begin+"; "+start+"'\n"+rest, localBanCommand, strings.ReplaceAll(captureCommand(), "%", "%%"), 1), rules, nil
}

func replaceFile(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ssh-ban-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func detections(now time.Time, removals map[string]time.Time, prune bool) ([]domain.SSHBan, error) {
	files, err := os.ReadDir(detectionDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	latest := make(map[string]domain.SSHBan)
	for _, file := range files {
		if strings.HasPrefix(file.Name(), ".") {
			continue
		}
		path := filepath.Join(detectionDir, file.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		parts := strings.Fields(string(data))
		if len(parts) != 3 {
			return nil, errors.New("invalid SSH ban detection")
		}
		ip, ok := domain.SSHBanAddress(parts[0])
		seconds, err := strconv.ParseFloat(parts[1], 64)
		if !ok || err != nil {
			return nil, errors.New("invalid SSH ban detection")
		}
		started := time.Unix(0, int64(seconds*1e9)).UTC()
		expires := started.Add(domain.SSHBanDuration)
		cutoff := removals[ip.String()]
		// Keep the evidence needed to retry a lift after its ticket expires.
		removing := !started.After(cutoff) && now.Sub(cutoff) < domain.SSHBanDuration
		if (!expires.After(now) && !removing) || parts[2] != banTime {
			if prune {
				if err := os.Remove(path); err != nil {
					return nil, err
				}
			}
			continue
		}
		if id := ip.String(); started.After(latest[id].StartedAt) {
			latest[id] = domain.SSHBan{IP: id, StartedAt: started, ExpiresAt: expires}
		}
	}
	return slices.Collect(maps.Values(latest)), nil
}

func classifyBans(active []string, detected []domain.SSHBan) (legacy []string, captured map[string]time.Time) {
	legacy = make([]string, 0, len(active))
	for _, ip := range active {
		addr, ok := domain.SSHBanAddress(ip)
		if !ok {
			continue
		}
		normalized := addr.String()
		if i := slices.IndexFunc(detected, func(d domain.SSHBan) bool { return d.IP == normalized }); i >= 0 {
			if captured == nil {
				captured = make(map[string]time.Time)
			}
			captured[normalized] = detected[i].StartedAt
		} else {
			legacy = append(legacy, ip)
		}
	}
	return legacy, captured
}

func listenerPorts(listeners []string) []int {
	ports := make([]int, 0, len(listeners))
	for _, l := range listeners {
		_, p, _ := net.SplitHostPort(l)
		if port, err := strconv.Atoi(p); err == nil {
			ports = append(ports, port)
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

func writeSharedRules(ctx context.Context, rules []string, active map[string]time.Time) error {
	return reconcileSharedRules(ctx, rules, active, time.Now,
		func(ctx context.Context, args ...string) (string, error) { return command(ctx, nft, args...) }, nftBatch)
}

func reconcileSharedRules(ctx context.Context, rules []string, active map[string]time.Time, clock func() time.Time,
	list func(context.Context, ...string) (string, error), submit func(context.Context, *strings.Builder) error,
) error {
	tables, err := list(ctx, "list", "tables")
	if err != nil {
		// Fail2Ban/nftables are installed on demand, not on Nodes without protection.
		if len(active) == 0 {
			if _, statErr := os.Stat(nft); errors.Is(statErr, os.ErrNotExist) {
				return nil
			}
		}
		return err
	}
	var batch strings.Builder
	if slices.Contains(strings.Split(tables, "\n"), "table inet "+sharedTable) {
		current, err := list(ctx, "--terse", "list", "table", "inet", sharedTable)
		if err != nil {
			return err
		}
		if !strings.Contains(current, sharedOwner) {
			return errors.New("Pantalan couldn't verify ownership of its shared SSH ban table")
		}
		fmt.Fprintf(&batch, "delete table inet %s\n", sharedTable)
	}
	now := clock()
	for ip, expiry := range active {
		if expiry.Sub(now).Milliseconds() < 1 {
			delete(active, ip)
		}
	}
	if len(active) == 0 && batch.Len() == 0 {
		return nil
	}
	if len(active) != 0 {
		fmt.Fprintf(&batch, "add table inet %s { %s; }\n", sharedTable, sharedOwner)
		fmt.Fprintf(&batch, "add chain inet %s input { type filter hook input priority -1; policy accept; }\n", sharedTable)
		for _, family := range []int{4, 6} {
			set := fmt.Sprintf("v%d", family)
			fmt.Fprintf(&batch, "add set inet %s %s { type ipv%d_addr; flags timeout; }\n", sharedTable, set, family)
			for ip, expires := range active {
				addr, ok := domain.SSHBanAddress(ip)
				if ok && addr.Is4() == (family == 4) {
					fmt.Fprintf(&batch, "add element inet %s %s { %s timeout %dms }\n", sharedTable, set, addr, expires.Sub(now).Milliseconds())
				}
			}
		}
		writeRules(&batch, sharedTable, rules)
	}
	return submit(ctx, &batch)
}

func nftBatch(ctx context.Context, batch *strings.Builder) error {
	_, err := commandInput(ctx, strings.NewReader(batch.String()), nft, "-f", "-")
	return err
}

func listenerRules(listeners []string) ([]string, error) {
	if len(listeners) == 0 {
		return nil, errors.New("no verified SSH listeners")
	}
	rules := make([]string, 0, len(listeners)*2)
	for _, listener := range listeners {
		host, port, err := net.SplitHostPort(listener)
		if err != nil {
			return nil, err
		}
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return nil, fmt.Errorf("invalid SSH listener port %q", port)
		}
		var local netip.Addr
		if host != "*" {
			local, err = netip.ParseAddr(host)
			if err != nil {
				return nil, err
			}
			local = local.Unmap()
		}
		for i, proto := range [...]string{"ip", "ip6"} {
			family := 4 + 2*i
			if local.IsValid() && local.Is4() != (family == 4) {
				continue
			}
			destination := ""
			if zone := local.Zone(); zone != "" {
				if strings.ContainsAny(zone, "'\"\\\r\n") {
					return nil, errors.New("invalid SSH listener interface")
				}
				destination += "iifname " + strconv.Quote(zone) + " "
			}
			if local.IsValid() && !local.IsUnspecified() {
				destination += proto + " daddr " + local.WithZone("").String() + " "
			}
			rules = append(rules, fmt.Sprintf("%stcp dport %d %s saddr @v%d drop", destination, n, proto, family))
		}
	}
	slices.Sort(rules)
	return slices.Compact(rules), nil
}

func writeRules(batch *strings.Builder, table string, rules []string) {
	for _, rule := range rules {
		fmt.Fprintf(batch, "add rule inet %s input %s\n", table, rule)
	}
}
