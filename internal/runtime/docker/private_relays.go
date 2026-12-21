package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/execx"
	"github.com/pantalan/pantalan/internal/service"
)

const (
	privateRelayImage = "pantalan/private-relay:1"
	privateRelayLabel = "dev.pantalan.private-relay"
)

// PrivateRelays installs the requested aliases on exactly one Docker bridge
// each. The container has no published ports, credentials, or Docker socket.
func (r *Runtime) PrivateRelays(ctx context.Context, binary, socketDir, project string, want []service.PrivateRelay) error {
	return r.privateRelays(ctx, binary, socketDir, project, privateRelayLabel, "", want)
}

// AdminRelays puts a tool's endpoints only on its Project's Databases bridge.
func (r *Runtime) AdminRelays(ctx context.Context, binary, socketDir string, engine domain.Engine, project string, want []service.PrivateRelay) error {
	return r.privateRelays(ctx, binary, socketDir, project, "dev.pantalan."+string(engine)+"-relay", "-databases", want)
}

func (r *Runtime) privateRelays(ctx context.Context, binary, socketDir, project, label, suffix string, want []service.PrivateRelay) error {
	args := []string{"ps", "--all", "--filter", "label=" + label, "--format", `{{.ID}} {{.Names}} {{.State}}`}
	if project != "" {
		args = append(args, "--filter", "label="+domain.ProjectLabel+"="+project)
	}
	out, err := execx.Output(r.command(ctx, args...))
	if err != nil {
		return err
	}
	desired := make(map[string]service.PrivateRelay, len(want))
	for _, relay := range want {
		name := fmt.Sprintf("pantalan-relay-%s-%s-%d-%s%s", relay.Project, relay.Endpoint, relay.Port, relay.Alias, suffix)
		desired[name] = relay
	}
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return fmt.Errorf("read private relay container: %q", line)
		}
		id, name, state := fields[0], fields[1], fields[2]
		if _, ok := desired[name]; ok && state == "running" {
			delete(desired, name)
		} else if err := r.Remove(ctx, id); err != nil {
			return err
		}
	}
	if len(desired) == 0 {
		return nil
	}
	if _, err := execx.Output(r.command(ctx, "image", "inspect", privateRelayImage)); err != nil {
		var empty bytes.Buffer
		if err := tar.NewWriter(&empty).Close(); err != nil {
			return err
		}
		cmd := r.command(ctx, "image", "import", "-", privateRelayImage)
		cmd.Stdin = &empty
		if _, err := execx.Output(cmd); err != nil {
			return err
		}
	}
	for name, relay := range desired {
		network := "pantalan-" + relay.Project + suffix
		if err := r.EnsureNetwork(ctx, network, map[string]string{domain.ProjectLabel: relay.Project}); err != nil {
			return err
		}
		_, err := execx.Output(r.command(ctx, "run", "--detach", "--pull=never", "--name", name,
			"--label", label, "--label", domain.ProjectLabel+"="+relay.Project,
			"--network", network, "--network-alias", relay.Alias, "--restart", "unless-stopped",
			"--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65534:65534",
			"--sysctl=net.ipv4.ip_unprivileged_port_start=0",
			"--mount", "type=bind,src="+binary+",dst=/pantalan,readonly",
			"--mount", "type=bind,src="+socketDir+",dst=/relay,readonly",
			privateRelayImage, "/pantalan", "private-relay", relay.Project, relay.Endpoint, strconv.Itoa(relay.Port)))
		if err != nil {
			return err
		}
	}
	return nil
}
