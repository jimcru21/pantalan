package firewall

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// rule is one of ufw's, with what it takes to tell which ports it is
// about.
type rule struct {
	domain.FirewallRule
	// letsIn is an allow or a limit, which allows until the rate is hit.
	letsIn bool
	// denies is a deny or reject of what comes in, on whatever interface
	// or address.
	denies, limited bool
	inbound         bool
	from, to, iface string // "any" for every address; empty interface for any
	sourcePort      bool
	protocol        string // "tcp", "udp", ...; "" for any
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
		r.letsIn, r.limited = true, action == "limit"
	case "deny", "reject":
		r.denies = true
	default:
		return r // a route, or what this doesn't know
	}
	plain := action == "allow" // a simple rule, as far as it is read
	if len(words) > 0 && words[0] == "out" {
		r.denies = false
		return r
	}
	if len(words) > 2 && words[0] == "in" && words[1] == "on" {
		r.iface = words[2]
		words = words[3:]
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
				next()
				next()
				r.sourcePort = true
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
			r.denies = false
			return r
		}
	}
	r.from, r.to, r.inbound = from, to, true
	if port != "" {
		r.ports = []string{port}
	}
	if plain && r.anyDestination() && !r.sourcePort && onePort.MatchString(port) {
		protocol := r.protocol
		if protocol == "" {
			protocol = domain.FirewallBoth
		}
		if protocol == domain.FirewallTCP || protocol == domain.FirewallUDP || protocol == domain.FirewallBoth {
			r.Port, r.Protocol = port, protocol
			if from != "any" {
				r.Source = from
			}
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

// sameMatch is ufw's rule identity apart from action, logging and comment.
func (r rule) sameMatch(other rule) bool {
	return r.inbound && other.inbound && !r.sourcePort && !other.sourcePort &&
		r.iface == other.iface && r.from == other.from && r.to == other.to &&
		r.protocol == other.protocol && r.profile == other.profile && slices.Equal(r.ports, other.ports)
}

func (r rule) anyDestination() bool { return r.to == "any" && r.iface == "" }

func (r rule) anyTraffic() bool {
	return r.anyDestination() && r.from == "any" && !r.sourcePort
}

// decidesSSH includes source-only access, but not a rule for every port
// on an unrelated interface or destination.
func (r rule) decidesSSH(p int) bool {
	return r.inbound && !r.sourcePort && r.coversTCP(p) &&
		(r.anyDestination() || len(r.ports) > 0)
}

func (r rule) coversTCP(p int) bool {
	return slices.ContainsFunc(r.spans(), func(s span) bool {
		return (s.protocol == "" || s.protocol == domain.FirewallTCP) && s.first <= p && p <= s.last
	})
}

// span is a range of ports a rule is about, and their protocol, "" for any.
type span struct {
	protocol    string
	first, last int
}

func (r rule) spans() []span {
	if len(r.ports) == 0 && r.profile == "" {
		return []span{{r.protocol, 0, 65535}}
	}
	var spans []span
	for _, spec := range r.ports {
		ports, protocol, _ := strings.Cut(spec, "/")
		for one := range strings.SplitSeq(ports, ",") {
			first, last, isRange := strings.Cut(one, ":")
			if !isRange {
				last = first
			}
			lo, err := strconv.Atoi(first)
			hi, err2 := strconv.Atoi(last)
			if err == nil && err2 == nil {
				spans = append(spans, span{cmp.Or(protocol, r.protocol), lo, hi})
			}
		}
	}
	return spans
}
