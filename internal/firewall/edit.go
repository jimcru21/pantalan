package firewall

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// EditRule makes the rule with ID id into p's, in its place: the new one is
// there before the old one goes. p is checked here too, as this runs as root.
func (f *Firewall) EditRule(ctx context.Context, id string, p domain.PortRule) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return f.change(ctx, func(ctx context.Context, fw domain.Firewall) error {
		i, err := find(fw, id)
		if err != nil {
			return err
		}
		return f.edit(ctx, fw, i, p)
	})
}

// edit makes fw's rule i into p's: wholly, or, unless ufw fails to delete
// the old one, not at all.
func (f *Firewall) edit(ctx context.Context, fw domain.Firewall, i int, p domain.PortRule) error {
	old := fw.Rules[i]
	if old.Port == "" {
		return fmt.Errorf("%w: the rule %q can't be edited, only removed: it isn't a simple one", domain.ErrConflict, old.Text)
	}
	texts := ruleTexts(p)
	for _, r := range f.Required {
		opens := func(text string) bool { p := parse(text); return p.letsIn && p.fromAnyone && p.about(r.Port) }
		if opens(old.Text) && !slices.ContainsFunc(texts, opens) {
			return fmt.Errorf("%w: this rule opens port %d, a Required port, which Pantalan needs open to anyone over TCP", domain.ErrConflict, r.Port)
		}
	}

	noteOnly := func(text string) bool { return text == old.Text }
	keep := slices.ContainsFunc(texts, noteOnly)
	texts = slices.DeleteFunc(texts, noteOnly)
	// ufw wouldn't add one that differs from another only in its action.
	for _, text := range texts {
		if letsInAlready(fw.Rules, text) {
			return domain.ConflictingField("port", "another rule opens port "+p.Port+" that way already")
		}
		for _, r := range fw.Rules {
			if _, about, _ := strings.Cut(r.Text, " "); "allow "+about == text {
				return staysClosed(r.Text, p.Port)
			}
		}
	}

	place := 0
	if keepsPlace(old.Source, p.Source) {
		place = i + 1
	}
	var added []string
	takeBack := func(err error) error {
		for _, text := range added {
			err = errors.Join(err, f.UFW.Delete(ctx, text))
		}
		return err
	}
	for _, text := range texts {
		if err := f.UFW.Insert(ctx, place, text, p.Note); err != nil {
			return takeBack(err)
		}
		added = append(added, text)
	}
	if err := f.checkOpen(ctx, old, added, p.Port); err != nil {
		return takeBack(err)
	}
	if keep {
		if err := f.UFW.Add(ctx, old.Text, p.Note); err != nil {
			return takeBack(err)
		}
		return nil
	}
	if err := f.close(ctx, old); err != nil {
		return fmt.Errorf("%w: the edited rule was added, but the old one, %q, couldn't be removed, so both are there: %v", domain.ErrConflict, old.Text, err)
	}
	return nil
}

// keepsPlace is whether a rule for source can go where one for old is: ufw
// has the rules for IPv4 and for IPv6 apart, numbers IPv4's first, and
// shows no order between the two. Any other rule goes last.
func keepsPlace(old, source string) bool {
	return !strings.Contains(old+source, ":") && (old == "" || source != "")
}

// checkOpen checks that ufw has the rules texts, edited from old, and that
// none before them keeps port closed. One on a single interface or address
// that came before old, and was about its port, is let be: nothing changes.
func (f *Firewall) checkOpen(ctx context.Context, old domain.FirewallRule, texts []string, port string) error {
	if len(texts) == 0 {
		return nil
	}
	rules, err := f.rules(ctx)
	if err != nil {
		return err
	}
	for _, text := range texts {
		i := slices.IndexFunc(rules, func(r rule) bool { return r.Text == text })
		if i < 0 {
			return fmt.Errorf("ufw didn't add the rule %q", text)
		}
		was := slices.IndexFunc(rules, func(r rule) bool { return r.ID == old.ID })
		for j, r := range rules[:i] {
			if j < was && !r.incoming && r.shuts(rules[was]) {
				continue
			}
			if r.shuts(rules[i]) {
				return staysClosed(r.Text, port)
			}
		}
	}
	return nil
}

func staysClosed(by, port string) error {
	return fmt.Errorf("%w: the rule %q comes first, so port %s would stay closed: close that rule, then edit this one", domain.ErrConflict, by, port)
}

// shuts is whether r, coming before allow, keeps a port of allow's closed
// to all of its source, if only on one interface or address.
func (r rule) shuts(allow rule) bool {
	if !r.denies || !covers(r.from, allow.from) {
		return false
	}
	for _, a := range r.spans() {
		for _, b := range allow.spans() {
			sameProtocol := a.protocol == "" || a.protocol == b.protocol || b.protocol == "" && (a.protocol == "tcp" || a.protocol == "udp")
			if sameProtocol && a.first <= b.last && b.first <= a.last {
				return true
			}
		}
	}
	return false
}

// covers is whether the source a, as a rule has it, has all of b in it.
func covers(a, b string) bool {
	if a == "any" || a == b {
		return true
	}
	outer, err := netip.ParsePrefix(a)
	if err != nil {
		return false
	}
	if inner, err := netip.ParsePrefix(b); err == nil {
		return outer.Bits() <= inner.Bits() && outer.Contains(inner.Addr())
	}
	inner, err := netip.ParseAddr(b)
	return err == nil && outer.Contains(inner)
}
