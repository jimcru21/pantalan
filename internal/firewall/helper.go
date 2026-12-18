package firewall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Socket is where the installer has systemd listen for the root helper on
// the Node Pantalan is installed on (pantalan-firewall.socket). Only the
// service's user may connect to it.
const Socket = "/run/pantalan-firewall.sock"

// readTimeout is how long a read may take: ufw waits for whoever else runs
// it.
const readTimeout = 30 * time.Second

// request is what the root helper is asked, one to a connection, as JSON;
// answer is what it answers.
type request struct {
	Do string `json:"do"` // "read"
}

type answer struct {
	Firewall *domain.Firewall `json:"firewall,omitempty"`
	Error    string           `json:"error,omitempty"`
}

// Answer reads one request from in, does it, and writes the answer to out.
func (f *Firewall) Answer(ctx context.Context, in io.Reader, out io.Writer) error {
	var req request
	if err := json.NewDecoder(io.LimitReader(in, 64<<10)).Decode(&req); err != nil {
		return fmt.Errorf("read the request: %w", err)
	}
	var a answer
	switch req.Do {
	case "read":
		fw, err := f.Read(ctx)
		if err != nil {
			a.Error = err.Error()
		} else {
			a.Firewall = &fw
		}
	default:
		a.Error = fmt.Sprintf("can't do %q", req.Do)
	}
	return json.NewEncoder(out).Encode(a)
}

// Helper is the Firewall of the Node Pantalan is installed on, asked for
// through the root helper: the service itself can't read ufw.
type Helper struct {
	Socket string
}

// Read reads the Firewall. With no socket there is no helper, as in the
// dev stack, and it is unavailable.
func (h Helper) Read(ctx context.Context) (domain.Firewall, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", h.Socket)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.EmptyFirewall(domain.FirewallUnavailable), nil
	}
	if err != nil {
		return domain.Firewall{}, fmt.Errorf("reach the Firewall's root helper: %w", err)
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	if err := json.NewEncoder(conn).Encode(request{Do: "read"}); err != nil {
		return domain.Firewall{}, fmt.Errorf("ask the Firewall's root helper: %w", err)
	}
	var a answer
	if err := json.NewDecoder(conn).Decode(&a); err != nil {
		return domain.Firewall{}, fmt.Errorf("the Firewall's root helper gave no answer (its log: journalctl -u 'pantalan-firewall@*'): %w", err)
	}
	if a.Firewall == nil {
		return domain.Firewall{}, fmt.Errorf("the Firewall's root helper: %s", a.Error)
	}
	return *a.Firewall, nil
}
