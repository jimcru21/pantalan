package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/sshstatus"
)

func sshStatusCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 0 {
		fmt.Fprintln(inv.stdio.Err, "Usage: pantalan ssh-status")
		return 2
	}
	var req service.SSHChangeRequest
	dec := json.NewDecoder(io.LimitReader(inv.stdio.In, 4096))
	dec.DisallowUnknownFields()
	var response any
	system := sshstatus.System{}
	switch err := dec.Decode(&req); {
	case errors.Is(err, io.EOF):
		response = system.ReadSSHStatus(ctx)
	case err != nil:
		response = service.SSHChangeReply{Error: "Invalid SSH sign-in request."}
	default:
		var reply service.SSHChangeReply
		if err := system.ChangeSSH(ctx, req); err != nil {
			reply.Error = err.Error()
		}
		response = reply
	}
	if err := json.NewEncoder(inv.stdio.Out).Encode(response); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan ssh-status:", err)
		return 1
	}
	return 0
}

func sshRecoverCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) != 1 {
		fmt.Fprintln(inv.stdio.Err, "Usage: pantalan ssh-recover <boot|remove|change-id>")
		return 2
	}
	if err := sshstatus.Recover(ctx, inv.args[0]); err != nil {
		fmt.Fprintln(inv.stdio.Err, "pantalan ssh-recover:", err)
		return 1
	}
	return 0
}
