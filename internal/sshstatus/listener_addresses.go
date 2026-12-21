package sshstatus

import "context"

// StandardListeners reports live TCP endpoints of the distro OpenSSH service or its socket.
func StandardListeners(ctx context.Context) (ports []int, addresses []string) {
	p, owners, addrs := listenerDetails(ctx, true)
	if p == nil || len(*p) == 0 || !standardLaunch(ctx, owners) {
		return nil, nil
	}
	return *p, addrs
}
