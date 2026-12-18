package firewall

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// rule is one of ufw's, with what it takes to tell which ports it is
// about.
type rule struct {
	domain.FirewallRule
	// letsIn is an allow or a limit, which allows until the rate is hit.
	letsIn     bool
	fromAnyone bool
	// incoming is a rule on what comes in to the Node itself, at any of
	// its addresses and interfaces. Only such a rule is about a port.
	incoming bool
	protocol string // "tcp", "udp", ...; "" for any
	// ports are the ones it is about, as ufw prints them: "80,443" or
	// "6000:6010", and in an app profile's "80,443/tcp". A rule with none
	// and no profile is about all of them.
	ports   []string
	profile string // the app profile its ports come from
}

var (
	// line is a rule as `ufw show added` prints it. ufw takes no ' in a
	// comment.
	line = regexp.MustCompile(`^(?:ufw )?(.*?)(?: comment '([^']*)')?$`)
	// word is one of a rule's; an app profile's name with a space in it
	// is quoted.
	word = regexp.MustCompile(`'[^']*'|\S+`)
	// portSpec is a port, a range or a list of them, with or without a
	// protocol.
	portSpec = regexp.MustCompile(`^([0-9][0-9:,]*)(?:/([a-z]+))?$`)
	onePort  = regexp.MustCompile(`^[0-9]+(:[0-9]+)?$`)
)

// parse reads a rule as `ufw show added` prints it, in either of ufw's two
// forms (UFWCommandRule.get_command):
//
//	ufw ACTION [out] [log] PORT[/PROTOCOL]|PROFILE
//	ufw ACTION [in on IFACE|out [on IFACE]] [log] [from ADDR [port P|app A]] [to ADDR [port P|app A]] [proto P]
//
// One it can't read keeps its text and note, and is about no port.
func parse(printed string) rule {
	m := line.FindStringSubmatch(printed)
	r := rule{FirewallRule: domain.FirewallRule{ID: ruleID(m[1]), Text: m[1], Note: m[2]}}
	words := words(m[1])
	next := func() string {
		if len(words) == 0 {
			return ""
		}
		w := words[0]
		words = words[1:]
		return w
	}
	action := next()
	switch action {
	case "allow", "limit":
		r.letsIn = true
	case "deny", "reject":
	default:
		return r // a route, or what this doesn't know
	}
	plain := action == "allow" // a simple rule, as far as it is read
	if len(words) > 0 && words[0] == "out" {
		return r
	}
	onAnyInterface := true
	if len(words) > 2 && words[0] == "in" { // in on IFACE
		words = words[3:]
		onAnyInterface, plain = false, false
	}
	if len(words) > 0 && (words[0] == "log" || words[0] == "log-all") {
		next()
		plain = false
	}
	from, to := "any", "any"
	var port string
	if len(words) == 1 {
		w := next()
		if p := portSpec.FindStringSubmatch(w); p != nil {
			port, r.protocol = p[1], p[2]
		} else {
			r.profile = w
		}
	}
	for len(words) > 0 {
		switch next() {
		case "from":
			from = next()
			if len(words) > 0 && (words[0] == "port" || words[0] == "app") {
				return r // about where it comes from, not a port here
			}
		case "to":
			to = next()
			if len(words) > 0 && words[0] == "port" {
				next()
				port = next()
			} else if len(words) > 0 && words[0] == "app" {
				next()
				r.profile = next()
			}
		case "proto":
			r.protocol = next()
		default:
			return r
		}
	}
	r.fromAnyone, r.incoming = from == "any", to == "any" && onAnyInterface
	if port != "" {
		r.ports = []string{port}
	}
	protocols := map[string]string{"": "both", "tcp": "tcp", "udp": "udp"}
	if plain && r.incoming && onePort.MatchString(port) && protocols[r.protocol] != "" {
		r.Port, r.Protocol = port, protocols[r.protocol]
		if !r.fromAnyone {
			r.Source = from
		}
	}
	return r
}

// words are those of a rule as ufw prints it, as arguments to ufw.
func words(text string) []string {
	words := word.FindAllString(text, -1)
	for i, w := range words {
		words[i] = strings.Trim(w, "'")
	}
	return words
}

// ruleID is made from what a rule is, text, and not its note: ufw changes
// the note of a rule it is given again rather than add another.
func ruleID(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:6])
}

// about is whether the rule decides on what comes in on TCP port p.
func (r rule) about(p int) bool {
	if !r.incoming {
		return false
	}
	if len(r.ports) == 0 {
		return r.profile == "" && (r.protocol == "" || r.protocol == "tcp")
	}
	return r.names(p)
}

// decidesSSH is whether the rule settles who SSH on TCP port p lets in, so
// that turning the Firewall on leaves it at that: one about p for everyone,
// or one that lets some in on p by its number. One that lets some in on
// every port isn't about SSH, and the Admin may not be among them.
func (r rule) decidesSSH(p int) bool {
	return r.fromAnyone && r.about(p) || r.letsIn && r.names(p)
}

// names is whether TCP port p is among the ports the rule gives, whatever
// address or interface it is about.
func (r rule) names(p int) bool {
	if r.protocol != "" && r.protocol != "tcp" {
		return false
	}
	for _, spec := range r.ports {
		ports, protocol, _ := strings.Cut(spec, "/")
		if protocol != "" && protocol != "tcp" {
			continue
		}
		for one := range strings.SplitSeq(ports, ",") {
			first, last, isRange := strings.Cut(one, ":")
			if !isRange {
				last = first
			}
			lo, err := strconv.Atoi(first)
			hi, err2 := strconv.Atoi(last)
			if err == nil && err2 == nil && lo <= p && p <= hi {
				return true
			}
		}
	}
	return false
}
