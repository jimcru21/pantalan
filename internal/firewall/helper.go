package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// Socket is where the installer has systemd listen for the root helper on
// the Node Pantalan is installed on (pantalan-firewall.socket). Only the
// service's user may connect to it.
const Socket = "/run/pantalan-firewall.sock"

// Request is what the root helper is asked, one to a connection, as JSON.
// A Node agent is asked to change its Node's Firewall with the same.
type Request struct {
	Do string `json:"do"` // "read", "open", "edit", "close", "on" or "off"
	// Open is the port to open, or what to make the rule Edit into.
	Open *domain.PortRule `json:"open,omitempty"`
	// Edit is the ID of the rule to edit.
	Edit string `json:"edit,omitempty"`
	// Close is the ID of the rule to close.
	Close string `json:"close,omitempty"`
}

// Reply is the answer to a Request.
type Reply struct {
	Firewall *domain.Firewall `json:"firewall,omitempty"`
	// Error is why it wasn't done, "" when it was; Kind which of kinds it
	// is, if any, and Field the field it is about (domain.FieldError).
	Error string `json:"error,omitempty"`
	Kind  string `json:"kind,omitempty"`
	Field string `json:"field,omitempty"`
}

// kinds are the errors a Reply tells apart, by their text.
var kinds = []error{domain.ErrNotFound, domain.ErrInvalid, domain.ErrConflict}

// fail has the Reply say err.
func (r *Reply) fail(err error) {
	r.Error = err.Error()
	for _, kind := range kinds {
		if errors.Is(err, kind) {
			r.Kind, r.Error = kind.Error(), strings.TrimPrefix(r.Error, kind.Error()+": ")
		}
	}
	var field *domain.FieldError
	if errors.As(err, &field) {
		r.Field = field.Field
	}
}

// Err is the error the Reply says, of the kind it was; nil when what was
// asked was done.
func (r Reply) Err() error {
	for _, kind := range kinds {
		if r.Kind == kind.Error() {
			if r.Field != "" {
				return &domain.FieldError{Field: r.Field, Kind: kind, Msg: r.Error}
			}
			return fmt.Errorf("%w: %s", kind, r.Error)
		}
	}
	if r.Error != "" {
		return errors.New(r.Error)
	}
	return nil
}

// Answer reads one request from in, does it, and writes the answer to out.
// Turning the Firewall on is answered once it has begun, and Answer returns
// once it has ended, whoever still listens.
func (f *Firewall) Answer(ctx context.Context, in io.Reader, out io.Writer) error {
	var req Request
	if err := json.NewDecoder(io.LimitReader(in, 64<<10)).Decode(&req); err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	var r Reply
	var err error
	var finish func() error
	switch {
	case req.Do == "read":
		var fw domain.Firewall
		if fw, err = f.ReadFirewall(ctx); err == nil {
			r.Firewall = &fw
		}
	case req.Do == "open" && req.Open != nil:
		err = f.OpenPort(ctx, *req.Open)
	case req.Do == "edit" && req.Open != nil:
		err = f.EditRule(ctx, req.Edit, *req.Open)
	case req.Do == "close":
		err = f.CloseRule(ctx, req.Close)
	case req.Do == "on":
		finish, err = f.BeginTurningOn(ctx)
	case req.Do == "off":
		err = f.TurnOff(ctx)
	default:
		err = fmt.Errorf("can't do %q", req.Do)
	}
	if err != nil {
		r.fail(err)
	}
	err = json.NewEncoder(out).Encode(r)
	if finish != nil {
		err = errors.Join(err, finish())
	}
	return err
}

// Helper is the Firewall of the Node Pantalan is installed on, asked for
// through the root helper: the service itself can't read ufw.
type Helper struct {
	Socket string
}

// ReadFirewall reads the Firewall. With no socket there is no helper, as in the
// dev stack, and it is unavailable.
func (h Helper) ReadFirewall(ctx context.Context) (domain.Firewall, error) {
	r, err := h.ask(ctx, Request{Do: "read"})
	if errors.Is(err, fs.ErrNotExist) {
		return domain.EmptyFirewall(domain.FirewallUnavailable), nil
	}
	if err != nil {
		return domain.Firewall{}, err
	}
	if r.Firewall == nil {
		return domain.Firewall{}, fmt.Errorf("the Firewall's root helper: %w", r.Err())
	}
	return *r.Firewall, nil
}

// OpenPort has the root helper open p.
func (h Helper) OpenPort(ctx context.Context, p domain.PortRule) error {
	return h.change(ctx, Request{Do: "open", Open: &p})
}

// EditRule has the root helper make the rule with ID id into p's.
func (h Helper) EditRule(ctx context.Context, id string, p domain.PortRule) error {
	return h.change(ctx, Request{Do: "edit", Edit: id, Open: &p})
}

// CloseRule has the root helper delete the rule with ID id.
func (h Helper) CloseRule(ctx context.Context, id string) error {
	return h.change(ctx, Request{Do: "close", Close: id})
}

// TurnOn has the root helper turn the Firewall on.
func (h Helper) TurnOn(ctx context.Context) error {
	return h.change(ctx, Request{Do: "on"})
}

// TurnOff has the root helper turn the Firewall off.
func (h Helper) TurnOff(ctx context.Context) error {
	return h.change(ctx, Request{Do: "off"})
}

func (h Helper) change(ctx context.Context, req Request) error {
	r, err := h.ask(ctx, req)
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: the Firewall isn't available here: Pantalan has no root helper on this Node", domain.ErrConflict)
	}
	if err != nil {
		return err
	}
	return r.Err()
}

// ask sends the root helper req. ctx ends the wait for its answer, not what
// it has begun: it runs as a process of its own.
func (h Helper) ask(ctx context.Context, req Request) (Reply, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return Reply{}, fmt.Errorf("reach the Firewall's root helper: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return Reply{}, fmt.Errorf("ask the Firewall's root helper: %w", err)
	}
	var r Reply
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		return Reply{}, fmt.Errorf("the Firewall's root helper gave no answer (its log: journalctl -u 'pantalan-firewall@*'): %w", err)
	}
	return r, nil
}
