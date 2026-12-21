package publishedports

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"strings"
)

// ForwardException pairs the original published endpoint with the translated
// endpoint and the current host-side veth of the approved container.
type ForwardException struct {
	Address       netip.Addr
	Port          int
	Protocol      string
	ContainerPort int
	Destination   netip.Addr
	LinkIndex     int
}

type ProxyException struct {
	Address  netip.Addr
	Port     int
	Protocol string
	Mark     uint32
}

// Policy contains verified kernel identities, not just Docker publish metadata.
type Policy struct {
	Group   string
	Bridges []string
	Forward []ForwardException
	Proxy   []ProxyException
}

const (
	nftTable    = "pantalan_docker"
	ownerMarker = "pantalan-docker-v1"
	anchor      = "DOCKER-USER"
	ownedChain  = "PANTALAN-DOCKER"
	ownerMatch  = "-m comment --comment " + ownerMarker
	jumpRule    = ownerMatch + " -j " + ownedChain
	returnRule  = ownerMatch + " -j RETURN"
	dropRule    = "-m mark --mark 0x51000000/0xffffff00 -m conntrack --ctstate DNAT --ctdir ORIGINAL " + ownerMatch + " -j DROP"
)

var (
	nftFamilies = [...]string{"inet", "bridge"}
	xtFamilies  = [...]string{"iptables", "ip6tables"}
	groupName   = regexp.MustCompile(`^[a-zA-Z0-9_.@:-]+(/[a-zA-Z0-9_.@:-]+)*$`)
	bridgeName  = regexp.MustCompile(`^[a-zA-Z0-9_.+:-]{1,15}$`)
	printedOIF  = regexp.MustCompile(`(?m)^(\s*meta mark [^\n]+ oif )"([^"\n]+)"( meta mark set )`)
)

// Apply requires an owned first jump in each reachable Docker anchor before
// atomically installing the rules that can grant any exceptions.
func Apply(ctx context.Context, p Policy) (string, error) {
	rules, err := renderPolicy(p)
	if err != nil {
		return "", err
	}
	tables, err := readNFT(ctx)
	if err != nil {
		return "", err
	}
	states, err := readAnchors(ctx)
	if err != nil {
		return "", err
	}
	for i, state := range states {
		if err := writeAnchor(ctx, xtFamilies[i], state, true); err != nil {
			return "", err
		}
	}
	if err := verifyAnchors(ctx); err != nil {
		return "", err
	}
	if err := writeNFT(ctx, tables, rules); err != nil {
		return "", err
	}
	return liveDigest(ctx)
}

// Prepare installs drop-only guards before Docker starts or recreates its chains.
func Prepare(ctx context.Context, p Policy) error {
	p.Forward, p.Proxy = nil, nil
	rules, err := renderPolicy(p)
	if err != nil {
		return err
	}
	tables, err := readNFT(ctx)
	if err != nil {
		return err
	}
	return writeNFT(ctx, tables, rules)
}

// Revoke removes exceptions in one transaction without resolving a Docker
// cgroup that may have disappeared during a restart.
func Revoke(ctx context.Context) error {
	tables, err := readNFT(ctx)
	var b strings.Builder
	for i, chains := range [2][]string{{"forward_exceptions", "proxy_exceptions"}, {"veth_exceptions"}} {
		for _, chain := range chains {
			if strings.Contains(tables[i], "\n\tchain "+chain+" {\n") {
				fmt.Fprintf(&b, "flush chain %s %s %s\n", nftFamilies[i], nftTable, chain)
			}
		}
	}
	if b.Len() == 0 {
		return err
	}
	_, flushErr := firewallCommand(ctx, b.String(), "nft", "-f", "-")
	return errors.Join(err, flushErr)
}

// Verify checks the live policy without changing rules or counter state.
func Verify(ctx context.Context, digest string) error {
	live, err := liveDigest(ctx)
	if err != nil {
		return err
	}
	if live != digest {
		return errors.New("Docker publish enforcement rules changed")
	}
	return verifyAnchors(ctx)
}

// Clear removes only owned rules, including an orphaned chain after Docker stops.
func Clear(ctx context.Context) error {
	var errs []error
	for _, binary := range xtFamilies {
		state, err := readAnchor(ctx, binary)
		if err == nil {
			err = writeAnchor(ctx, binary, state, false)
		}
		if err != nil {
			errs = append(errs, err)
		}
	}
	tables, err := readNFT(ctx)
	// The reader omits any table whose ownership it could not verify.
	return errors.Join(errors.Join(errs...), err, writeNFT(ctx, tables, ""))
}

func renderPolicy(p Policy) (string, error) {
	if !groupName.MatchString(p.Group) {
		return "", fmt.Errorf("invalid Docker socket cgroup %q", p.Group)
	}
	for part := range strings.SplitSeq(p.Group, "/") {
		if part == "." || part == ".." {
			return "", fmt.Errorf("invalid Docker socket cgroup %q", p.Group)
		}
	}
	var exempt strings.Builder
	exempt.WriteString(`iifname != { "lo"`)
	for _, bridge := range p.Bridges {
		if !bridgeName.MatchString(bridge) {
			return "", fmt.Errorf("unsupported Docker bridge name %q", bridge)
		}
		fmt.Fprintf(&exempt, ", %q", bridge)
	}
	exempt.WriteString(" }")

	var b strings.Builder
	for _, family := range nftFamilies {
		fmt.Fprintf(&b, "create table %s %s { comment %q; }\n", family, nftTable, ownerMarker)
	}
	fmt.Fprintf(&b, "add chain inet %[1]s classify\n"+
		"add chain inet %[1]s forward_exceptions\n"+
		"add chain inet %[1]s proxy_guard\n"+
		"add chain inet %[1]s proxy_exceptions\n"+
		"add chain bridge %[1]s veth_exceptions\n"+
		"add chain inet %[1]s forward { type filter hook forward priority -1; policy accept; }\n"+
		"add chain inet %[1]s fallback { type filter hook forward priority 1; policy accept; }\n"+
		"add chain inet %[1]s input { type filter hook input priority -1; policy accept; }\n"+
		"add chain bridge %[1]s postrouting { type filter hook postrouting priority filter; policy accept; }\n", nftTable)
	// Recognize new Docker bridges before Docker's event reaches the reconciler.
	scope := exempt.String() + ` meta oifkind "bridge" ct direction original ct status dnat`
	fmt.Fprintf(&b, "add rule inet %s forward %s jump classify\n", nftTable, scope)
	fmt.Fprintf(&b, "add rule inet %s fallback %s meta mark & 0xff000000 != 0x51000000 drop\n", nftTable, scope)
	fmt.Fprintf(&b, "add rule inet %s fallback %s meta mark & 0xffffff00 == 0x51000000 drop\n", nftTable, scope)

	if len(p.Forward) > 0xffff {
		return "", errors.New("too many Docker forwarding exceptions")
	}
	for i, e := range p.Forward {
		addr, dest := e.Address.Unmap(), e.Destination.Unmap()
		if !addr.IsValid() || addr.Zone() != "" || !dest.IsValid() || dest.Zone() != "" || dest.IsUnspecified() || addr.Is4() != dest.Is4() ||
			e.Port < 1 || e.Port > 65535 || e.ContainerPort < 1 || e.ContainerPort > 65535 ||
			e.LinkIndex < 1 || e.LinkIndex > 0x7fffffff || (e.Protocol != "tcp" && e.Protocol != "udp") {
			return "", fmt.Errorf("invalid Docker forwarding exception for %s:%d/%s", e.Address, e.Port, e.Protocol)
		}
		family := "ip"
		if dest.Is6() {
			family = "ip6"
		}
		// Use a distinct mark for each tuple so another exception's veth can't approve it.
		mark := 0x51000000 | ((i + 1) << 8)
		fmt.Fprintf(&b, "add rule inet %s forward_exceptions %s daddr %s %s dport %d ", nftTable, family, dest, e.Protocol, e.ContainerPort)
		// Docker's host-local DNAT anchor scopes wildcard original addresses;
		// the translated address match above still selects the correct family.
		if !addr.IsUnspecified() {
			fmt.Fprintf(&b, "ct original %s daddr %s ", family, addr)
		}
		fmt.Fprintf(&b, "ct original proto-dst %d meta mark set meta mark & 0x000000ff | %#08x return\n", e.Port, mark)
		fmt.Fprintf(&b, "add rule bridge %s veth_exceptions meta mark & 0xffffff00 == %#08x meta oif %d meta mark set meta mark & 0x000000ff accept\n", nftTable, mark, e.LinkIndex)
	}
	fmt.Fprintf(&b, "add rule inet %[1]s classify meta mark set meta mark & 0x000000ff | 0x51000000\n"+
		"add rule inet %[1]s classify jump forward_exceptions\n"+
		"add rule bridge %[1]s postrouting meta mark & 0xff000000 == 0x51000000 jump veth_exceptions\n"+
		"add rule bridge %[1]s postrouting meta mark & 0xff000000 == 0x51000000 drop\n"+
		"add rule inet %[1]s proxy_guard jump proxy_exceptions\n"+
		"add rule inet %[1]s proxy_guard drop\n", nftTable)
	fmt.Fprintf(&b, "add rule inet %s input %s ct direction original meta l4proto { tcp, udp } socket cgroupv2 level %d %q jump proxy_guard\n",
		nftTable, exempt.String(), strings.Count(p.Group, "/")+1, p.Group)
	for _, e := range p.Proxy {
		addr := e.Address.Unmap()
		if !addr.IsValid() || addr.Zone() != "" || e.Port < 1 || e.Port > 65535 ||
			(e.Protocol != "tcp" && e.Protocol != "udp") || e.Mark&proxyMarkMask != proxyMarkPrefix {
			return "", fmt.Errorf("invalid Docker proxy exception for %s:%d/%s", addr, e.Port, e.Protocol)
		}
		fmt.Fprintf(&b, "add rule inet %s proxy_exceptions ", nftTable)
		if addr.IsUnspecified() {
			family := "ipv4"
			if addr.Is6() {
				family = "ipv6"
			}
			fmt.Fprintf(&b, "meta nfproto %s ", family)
		} else {
			family := "ip"
			if addr.Is6() {
				family = "ip6"
			}
			fmt.Fprintf(&b, "%s daddr %s ", family, addr)
		}
		fmt.Fprintf(&b, "%s dport %d socket mark %#08x accept\n", e.Protocol, e.Port, e.Mark)
	}
	return b.String(), nil
}

func readNFT(ctx context.Context) ([2]string, error) {
	var tables [2]string
	listing, err := firewallCommand(ctx, "", "nft", "list", "tables")
	if err != nil {
		return tables, err
	}
	var errs []error
	for i, family := range nftFamilies {
		name := "table " + family + " " + nftTable
		present := false
		for line := range strings.SplitSeq(listing, "\n") {
			if strings.TrimSpace(line) == name {
				present = true
				break
			}
		}
		if !present {
			continue
		}
		body, err := firewallCommand(ctx, "", "nft", "-s", "-n", "list", "table", family, nftTable)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		_, rest, _ := strings.Cut(body, "\n")
		first, _, _ := strings.Cut(rest, "\n")
		if strings.TrimSpace(first) != fmt.Sprintf("comment %q", ownerMarker) {
			errs = append(errs, fmt.Errorf("ownership conflict: nft %s", name))
			continue
		}
		tables[i] = body
	}
	return tables, errors.Join(errs...)
}

func writeNFT(ctx context.Context, tables [2]string, rules string) error {
	var b strings.Builder
	for i, body := range tables {
		if body != "" {
			fmt.Fprintf(&b, "delete table %s %s\n", nftFamilies[i], nftTable)
		}
	}
	b.WriteString(rules)
	if b.Len() == 0 {
		return nil
	}
	_, err := firewallCommand(ctx, b.String(), "nft", "-f", "-")
	return err
}

func liveDigest(ctx context.Context) (string, error) {
	tables, err := readNFT(ctx)
	if err != nil {
		return "", err
	}
	for i, table := range tables {
		if table == "" {
			return "", fmt.Errorf("nft table %s %s is missing", nftFamilies[i], nftTable)
		}
	}
	// Even in numeric mode nft prints the current interface name for an oif
	// index. Hash the identity the kernel matches, not its mutable name.
	if printedOIF.MatchString(tables[1]) {
		ifaces, err := net.Interfaces()
		if err != nil {
			return "", fmt.Errorf("list interfaces for Docker veth indices: %w", err)
		}
		indices := make(map[string]int, len(ifaces))
		for _, iface := range ifaces {
			indices[iface.Name] = iface.Index
		}
		var missing string
		tables[1] = printedOIF.ReplaceAllStringFunc(tables[1], func(line string) string {
			parts := printedOIF.FindStringSubmatch(line)
			index, ok := indices[parts[2]]
			if !ok {
				missing = parts[2]
				return line
			}
			return fmt.Sprintf("%s%d%s", parts[1], index, parts[3])
		})
		if missing != "" {
			return "", fmt.Errorf("resolve Docker veth index: interface %q disappeared", missing)
		}
	}
	h := sha256.New()
	for _, table := range tables {
		_, _ = h.Write([]byte(table))
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

type anchorState struct {
	exists    bool
	reachable bool
	owned     bool
	top       bool
	drop      bool
	marker    bool
	jumps     int
}

func readAnchor(ctx context.Context, binary string) (anchorState, error) {
	out, err := firewallCommand(ctx, "", binary, "-w", "2", "-t", "filter", "-S")
	if err != nil {
		return anchorState{}, err
	}
	return parseAnchor(binary, out)
}

func parseAnchor(binary, listing string) (anchorState, error) {
	var state anchorState
	var seenAnchorRule, blocked, reordered bool
	conflict := fmt.Errorf("ownership conflict: %s %s", binary, ownedChain)
	for line := range strings.SplitSeq(listing, "\n") {
		line = strings.ReplaceAll(line, `--comment "`+ownerMarker+`"`, "--comment "+ownerMarker)
		switch {
		case line == "-N "+anchor:
			state.exists = true
		case line == "-N "+ownedChain:
			state.owned = true
		case strings.HasPrefix(line, "-A FORWARD "):
			if line == "-A FORWARD -j "+anchor && !blocked {
				state.reachable = true
			}
			switch strings.TrimPrefix(line, "-A FORWARD -j ") {
			case "ACCEPT", "DROP", "REJECT", "RETURN", "DOCKER-FORWARD", "DOCKER", "DOCKER-ISOLATION-STAGE-1":
				blocked = true
			}
		case strings.HasPrefix(line, "-A "+ownedChain+" "):
			switch strings.TrimPrefix(line, "-A "+ownedChain+" ") {
			case dropRule:
				if state.drop {
					return state, conflict
				}
				reordered, state.drop = state.marker, true
			case returnRule:
				if state.marker {
					return state, conflict
				}
				state.marker = true
			default:
				return state, conflict
			}
		case line == "-A "+anchor+" "+jumpRule:
			state.jumps++
			state.top = state.top || !seenAnchorRule
		}
		if strings.HasPrefix(line, "-A "+anchor+" ") {
			seenAnchorRule = true
		}
		// Never remove a reserved chain that an unowned rule references.
		if (strings.HasSuffix(line, "-j "+ownedChain) || strings.HasSuffix(line, "-g "+ownedChain)) && line != "-A "+anchor+" "+jumpRule {
			return state, conflict
		}
	}
	if state.owned && !state.marker || reordered {
		return state, conflict
	}
	return state, nil
}

func readAnchors(ctx context.Context) ([2]anchorState, error) {
	var states [2]anchorState
	for i, binary := range xtFamilies {
		state, err := readAnchor(ctx, binary)
		if err != nil {
			return states, err
		}
		if !state.exists {
			return states, fmt.Errorf("%s filter chain %s is missing", binary, anchor)
		}
		if !state.reachable {
			return states, fmt.Errorf("%s filter chain %s is unreachable before Docker forwarding", binary, anchor)
		}
		states[i] = state
	}
	return states, nil
}

func verifyAnchors(ctx context.Context) error {
	states, err := readAnchors(ctx)
	if err != nil {
		return err
	}
	for i, state := range states {
		if !state.ready() {
			return fmt.Errorf("%s %s must have exactly one first Pantalan jump to the owned drop rule", xtFamilies[i], anchor)
		}
	}
	return nil
}

func (s anchorState) ready() bool { return s.owned && s.drop && s.top && s.jumps == 1 }

func writeAnchor(ctx context.Context, binary string, state anchorState, enable bool) error {
	if enable && state.ready() || !enable && !state.owned && state.jumps == 0 {
		return nil
	}
	var b strings.Builder
	b.WriteString("*filter\n")
	for range state.jumps {
		fmt.Fprintf(&b, "-D %s %s\n", anchor, jumpRule)
	}
	if enable {
		if !state.owned {
			fmt.Fprintf(&b, "-N %[1]s\n-A %[1]s %[2]s\n", ownedChain, returnRule)
		}
		if !state.drop {
			fmt.Fprintf(&b, "-I %s 1 %s\n", ownedChain, dropRule)
		}
		fmt.Fprintf(&b, "-I %s 1 %s\n", anchor, jumpRule)
	} else if state.owned {
		if state.drop {
			fmt.Fprintf(&b, "-D %s %s\n", ownedChain, dropRule)
		}
		fmt.Fprintf(&b, "-D %[1]s %[2]s\n-X %[1]s\n", ownedChain, returnRule)
	}
	b.WriteString("COMMIT\n")
	_, err := firewallCommand(ctx, b.String(), binary+"-restore", "-w", "2", "--noflush")
	return err
}

func firewallCommand(ctx context.Context, input, binary string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binary, args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	out, err := cmd.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return "", fmt.Errorf("%s %s: %w: %s", binary, strings.Join(args, " "), err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", fmt.Errorf("%s %s: %w", binary, strings.Join(args, " "), err)
	}
	return string(out), nil
}
