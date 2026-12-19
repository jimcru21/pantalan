package firewall

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// LockFile is Firewall's Lock on a real Node. The installer takes it too
// (configure_firewall), as it changes the same rules.
const LockFile = "/run/pantalan-firewall.lock"

// lockWait is how long a change waits for the one before it.
const lockWait = 30 * time.Second

// change runs do on the Firewall as it is now, with no other change to it
// under way. ctx ends the wait for that only: once do has begun it runs to
// its end, so a request or link that drops leaves nothing half done.
func (f *Firewall) change(ctx context.Context, do func(ctx context.Context, fw domain.Firewall) error) error {
	fw, unlock, err := f.begin(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return do(context.WithoutCancel(ctx), fw)
}

// begin waits its turn to change the Firewall, and reads it as it then is.
// The turn lasts until unlock.
func (f *Firewall) begin(ctx context.Context) (fw domain.Firewall, unlock func(), err error) {
	unlock, err = f.lock(ctx)
	if err != nil {
		return fw, nil, err
	}
	if f.diedTurningOn() {
		err = f.saveTurnOnError(cutOff)
	}
	if err == nil {
		fw, err = f.read(context.WithoutCancel(ctx))
	}
	if err == nil && fw.State == domain.FirewallManagedElsewhere {
		err = fmt.Errorf("%w: %s manages this Node's firewall, so change it there", domain.ErrConflict, fw.Manager)
	}
	if err != nil {
		unlock()
		return fw, nil, err
	}
	return fw, unlock, nil
}

// lock takes f.Lock. The system lets go of it if this process dies.
func (f *Firewall) lock(ctx context.Context) (unlock func(), err error) {
	file, err := os.OpenFile(f.Lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("lock the Firewall: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, lockWait)
	defer cancel()
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return func() { file.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EINTR) {
			file.Close()
			return nil, fmt.Errorf("lock the Firewall: %w", err)
		}
		if turningOn, _ := f.turningOn(); turningOn { // for minutes, maybe
			file.Close()
			return nil, fmt.Errorf("%w: this Node's Firewall is being turned on; try again once it is", domain.ErrConflict)
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			file.Close()
			return nil, fmt.Errorf("%w: another change to this Node's Firewall is still under way; try again", domain.ErrConflict)
		}
	}
}

// OpenPort adds p's rule. p is checked here too, as this runs as root.
func (f *Firewall) OpenPort(ctx context.Context, p domain.PortRule) error {
	p, err := p.Normalize()
	if err != nil {
		return err
	}
	return f.change(ctx, func(ctx context.Context, fw domain.Firewall) error {
		return f.open(ctx, fw, p)
	})
}

// open adds p's rules to fw: all of them, or none.
func (f *Firewall) open(ctx context.Context, fw domain.Firewall, p domain.PortRule) error {
	if fw.State == domain.FirewallNotInstalled {
		return fmt.Errorf("%w: ufw isn't installed on this Node, so it has no Firewall to open a port in", domain.ErrConflict)
	}
	texts := slices.DeleteFunc(ruleTexts(p), func(text string) bool { return letsInAlready(fw.Rules, text) })
	if len(texts) == 0 {
		return domain.ConflictingField("port", "a rule opens port "+p.Port+" that way already")
	}
	var required []int
	var rules []rule
	readRules := false
	for _, text := range texts {
		proposed := parse(text)
		for _, port := range f.Required {
			if !proposed.coversTCP(port.Port) {
				continue
			}
			if !readRules {
				var err error
				rules, err = f.rules(ctx)
				if err != nil {
					return err
				}
				readRules = true
			}
			for _, r := range rules {
				if (r.denies || r.limited) && r.sameMatch(proposed) {
					return blockedRequired(port.Port, r.Text)
				}
			}
			if !proposed.anyTraffic() {
				continue
			}
			if _, blocker := requiredAccess(rules, port.Port); blocker != "" {
				return blockedRequired(port.Port, blocker)
			}
			required = append(required, port.Port)
			if p.Note == "" && p.Protocol == domain.FirewallTCP && strconv.Itoa(port.Port) == p.Port {
				p.Note = domain.PantalanNote
			}
		}
	}
	undo := func(added []string, err error) error {
		for _, text := range added {
			err = errors.Join(err, f.UFW.Delete(ctx, text))
		}
		return err
	}
	for i, text := range texts {
		if err := f.UFW.Add(ctx, text, p.Note); err != nil {
			return undo(texts[:i], err)
		}
	}
	if len(required) > 0 {
		rules, err := f.rules(ctx)
		if err != nil {
			return undo(texts, err)
		}
		for _, port := range required {
			if open, blocker := requiredAccess(rules, port); !open {
				if blocker == "" {
					err = fmt.Errorf("ufw didn't open Required port %d/tcp", port)
				} else {
					err = blockedRequired(port, blocker)
				}
				return undo(texts, err)
			}
		}
	}
	return nil
}

// letsInAlready is whether rules have text, an allow, or the same as a
// limit: ufw would put text in that one's place.
func letsInAlready(rules []domain.FirewallRule, text string) bool {
	return slices.ContainsFunc(rules, func(r domain.FirewallRule) bool {
		return r.Text == text || r.Text == "limit "+strings.TrimPrefix(text, "allow ")
	})
}

// CloseRule deletes the rule with ID id, whoever made it.
func (f *Firewall) CloseRule(ctx context.Context, id string) error {
	return f.change(ctx, func(ctx context.Context, fw domain.Firewall) error {
		i, err := find(fw, id)
		if err != nil {
			return err
		}
		if fw.Rules[i].Required {
			return fmt.Errorf("%w: this rule opens a Required port, which Pantalan needs open", domain.ErrConflict)
		}
		return f.close(ctx, fw.Rules[i])
	})
}

// find is the index of the rule with ID id in fw.
func find(fw domain.Firewall, id string) (int, error) {
	i := slices.IndexFunc(fw.Rules, func(r domain.FirewallRule) bool { return r.ID == id })
	if i < 0 {
		return 0, fmt.Errorf("%w: the rule is no longer in this Node's Firewall", domain.ErrNotFound)
	}
	return i, nil
}

// close deletes r, and checks it is gone: ufw doesn't fail when it finds
// no such rule.
func (f *Firewall) close(ctx context.Context, r domain.FirewallRule) error {
	if err := f.UFW.Delete(ctx, r.Text); err != nil {
		return err
	}
	left, err := f.rules(ctx)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(left, func(l rule) bool { return l.ID == r.ID }) {
		return fmt.Errorf("ufw didn't delete the rule %q", r.Text)
	}
	return nil
}

// ruleTexts are the rules that open p, as ufw prints them: two for a range
// of both protocols, as ufw takes none without one.
func ruleTexts(p domain.PortRule) []string {
	protocols := []string{p.Protocol}
	if p.Protocol == "both" {
		protocols = []string{""}
		if strings.Contains(p.Port, ":") {
			protocols = []string{"tcp", "udp"}
		}
	}
	var texts []string
	for _, protocol := range protocols {
		switch {
		case p.Source == "" && protocol == "":
			texts = append(texts, "allow "+p.Port)
		case p.Source == "":
			texts = append(texts, "allow "+p.Port+"/"+protocol)
		case protocol == "":
			texts = append(texts, "allow from "+p.Source+" to any port "+p.Port)
		default:
			texts = append(texts, "allow from "+p.Source+" to any port "+p.Port+" proto "+protocol)
		}
	}
	return texts
}
