package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// FirewallRequest is shared by the root helper and the Node agent.
type FirewallRequest struct {
	Do               string                         `json:"do"`
	Open             *domain.PortRule               `json:"open,omitempty"`
	Edit             string                         `json:"edit,omitempty"`
	Close            string                         `json:"close,omitempty"`
	DockerProtection *domain.DockerProtectionChange `json:"docker_protection,omitempty"`
}

// FirewallReply carries a result or its domain error across either link.
type FirewallReply struct {
	Firewall *domain.Firewall `json:"firewall,omitempty"`
	Error    string           `json:"error,omitempty"`
	Kind     string           `json:"kind,omitempty"`
	Field    string           `json:"field,omitempty"`
}

var firewallErrorKinds = []error{domain.ErrNotFound, domain.ErrInvalid, domain.ErrConflict}

// FirewallFailure describes err as it is presented to the caller.
func FirewallFailure(err error) FirewallReply {
	r := FirewallReply{Error: err.Error()}
	for _, kind := range firewallErrorKinds {
		if errors.Is(err, kind) {
			r.Kind, r.Error = kind.Error(), strings.TrimPrefix(r.Error, kind.Error()+": ")
		}
	}
	var field *domain.FieldError
	if errors.As(err, &field) {
		r.Field = field.Field
	}
	return r
}

// Err restores the domain error sent in the reply.
func (r FirewallReply) Err() error {
	for _, kind := range firewallErrorKinds {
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

// AnswerFirewall handles one bounded request, replying after the change ends.
func AnswerFirewall(ctx context.Context, f Firewall, in io.Reader, out io.Writer) error {
	var req FirewallRequest
	if err := json.NewDecoder(io.LimitReader(in, 64<<10)).Decode(&req); err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	var reply FirewallReply
	var err error
	switch {
	case req.Do == "read":
		var value domain.Firewall
		if value, err = f.ReadFirewall(ctx); err == nil {
			reply.Firewall = &value
		}
	case req.Do == "open" && req.Open != nil:
		err = f.OpenPort(ctx, *req.Open)
	case req.Do == "edit" && req.Open != nil:
		err = f.EditRule(ctx, req.Edit, *req.Open)
	case req.Do == "close":
		err = f.CloseRule(ctx, req.Close)
	case req.Do == "on":
		err = f.TurnOn(ctx)
	case req.Do == "off":
		err = f.TurnOff(ctx)
	case req.Do == "docker-protection" && req.DockerProtection != nil:
		err = f.ChangeDockerProtection(ctx, *req.DockerProtection)
	default:
		err = fmt.Errorf("can't do %q", req.Do)
	}
	if err != nil {
		reply = FirewallFailure(err)
	}
	return json.NewEncoder(out).Encode(reply)
}
