package service

import (
	"bytes"
	"context"
	"io"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

// Reenroll runs under RecoveryMode.AfterActivation. Unlike Again it may
// only replace the existing agent's config and restart that service.
func (s *NodeSetupService) Reenroll(ctx context.Context, id, hostKey string, req NodeRequest) error {
	n, err := s.deps.Repo.GetNode(ctx, id)
	if err != nil {
		return err
	}
	nodes := s.deps.Nodes
	if !nodes.recoveryLink || !n.Added() || n.State != domain.NodeReady || nodes.Connected(id) {
		return recoveryBlocked("only a disconnected, previously set up added Node can be re-enrolled")
	}
	if !strings.HasPrefix(hostKey, "SHA256:") {
		return domain.InvalidField("host_key", "give the surviving Node's SSH host key fingerprint, including SHA256:")
	}
	n.AgentAddress = req.AgentAddress
	req.NodeAccess = n.NodeAccess
	if err := req.check(); err != nil {
		return err
	}
	key, name, err := s.signInKey(ctx, req)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, agentConnectWait+time.Minute)
	defer cancel()
	r := setupRun{s: s, node: n, req: req, key: key, keyName: name, log: io.Discard, again: true}
	if err := r.signIn(ctx); err != nil {
		return recoveryBlocked("could not sign in at the registered SSH address; check connectivity and the SSH key")
	}
	defer r.conn.Close()
	if r.conn.HostKey() != hostKey {
		return recoveryBlocked("SSH host key mismatch; verify the surviving Node at its console before trying again")
	}
	if err := r.checkUser(ctx); err != nil {
		return recoveryBlocked("the registered SSH user must be root or able to sudo without a password")
	}
	var old bytes.Buffer
	if err := r.conn.Run(ctx, r.sudo+"cat "+agentConfig, nil, &old); err != nil || old.Len() == 0 {
		return recoveryBlocked("cannot read the existing Node agent settings; verify the surviving Node")
	}
	r.oldConf = old.Bytes()
	// Older Build Node configs predate the optional role field.
	role := domain.NodeRoleBuild
	for line := range bytes.Lines(r.oldConf) {
		if value, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("role=")); ok {
			role = domain.NodeRole(value)
		}
	}
	if role != n.Role {
		return recoveryBlocked("the existing Node agent role does not match this registration")
	}
	r.secret = nodes.newSecret(id)
	if r.secret == "" {
		return recoveryBlocked("the Node has already reconnected; refresh the inspection")
	}
	if err = r.writeAgentConfig(ctx); err == nil {
		err = r.remote(ctx, "systemctl restart pantalan-agent.service", nil)
	}
	if err == nil {
		err = r.waitForAgent(ctx)
	}
	if err == nil {
		err = nodes.setUp(ctx, n)
	}
	if err != nil {
		nodes.dropNewSecret(id)
		rollback, stop := context.WithTimeout(context.WithoutCancel(ctx), removeWait)
		defer stop()
		r.putBack(rollback)
		return recoveryBlocked("re-enrollment failed; check the agent settings and Dashboard connectivity on the Node, then retry")
	}
	return nil
}
