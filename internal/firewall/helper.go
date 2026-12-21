package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/service"
)

// Socket is where the installer has systemd listen for the root helper on
// the Node Pantalan is installed on (pantalan-firewall.socket). Only the
// service's user may connect to it.
const Socket = "/run/pantalan-firewall.sock"

// Helper is the Firewall of the Node Pantalan is installed on, asked for
// through the root helper: the service itself can't read ufw.
type Helper struct {
	Socket string
}

// ReadFirewall reads the Firewall. With no socket there is no helper, as in the
// dev stack, and it is unavailable.
func (h Helper) ReadFirewall(ctx context.Context) (domain.Firewall, error) {
	r, err := h.ask(ctx, service.FirewallRequest{Do: "read"})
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
	return h.change(ctx, service.FirewallRequest{Do: "open", Open: &p})
}

// EditRule has the root helper make the rule with ID id into p's.
func (h Helper) EditRule(ctx context.Context, id string, p domain.PortRule) error {
	return h.change(ctx, service.FirewallRequest{Do: "edit", Edit: id, Open: &p})
}

// CloseRule has the root helper delete the rule with ID id.
func (h Helper) CloseRule(ctx context.Context, id string) error {
	return h.change(ctx, service.FirewallRequest{Do: "close", Close: id})
}

// TurnOn has the root helper turn the Firewall on.
func (h Helper) TurnOn(ctx context.Context) error {
	return h.change(ctx, service.FirewallRequest{Do: "on"})
}

// TurnOff has the root helper turn the Firewall off.
func (h Helper) TurnOff(ctx context.Context) error {
	return h.change(ctx, service.FirewallRequest{Do: "off"})
}

func (h Helper) ChangeDockerProtection(ctx context.Context, req domain.DockerProtectionChange) error {
	return h.change(ctx, service.FirewallRequest{Do: "docker-protection", DockerProtection: &req})
}

func (h Helper) change(ctx context.Context, req service.FirewallRequest) error {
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
func (h Helper) ask(ctx context.Context, req service.FirewallRequest) (service.FirewallReply, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if err != nil {
		return service.FirewallReply{}, fmt.Errorf("reach the Firewall's root helper: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return service.FirewallReply{}, fmt.Errorf("ask the Firewall's root helper: %w", err)
	}
	var r service.FirewallReply
	if err := json.NewDecoder(conn).Decode(&r); err != nil {
		return service.FirewallReply{}, fmt.Errorf("the Firewall's root helper gave no answer (its log: journalctl -u 'pantalan-firewall@*'): %w", err)
	}
	return r, nil
}
