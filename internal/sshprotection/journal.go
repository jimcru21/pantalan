package sshprotection

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"
)

func journal(ctx context.Context, args ...string) (string, error) {
	return command(ctx, "/usr/bin/journalctl", append([]string{"--quiet", "--boot", "--output=cat", "--no-pager"}, args...)...)
}

func journalAvailable(ctx context.Context) bool {
	id, err := systemctl(ctx, "show", "--property=InvocationID", "--value", "ssh.service")
	if err != nil || len(strings.TrimSpace(id)) != 32 {
		return false
	}
	out, err := journal(ctx, "--lines=1", "_SYSTEMD_INVOCATION_ID="+strings.TrimSpace(id),
		"_SYSTEMD_UNIT=ssh.service", "_COMM=sshd", "_COMM=sshd-session")
	return err == nil && strings.TrimSpace(out) != ""
}

// Read and close the SSH banner; no account or credential is sent.
// A real peer port ties the journal entry to this connection rather than an old log entry.
func probeJournal(ctx context.Context, addresses []string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	since := strconv.FormatInt(time.Now().Unix(), 10)
	pending := make(map[string][]string, len(addresses))
	for _, addr := range addresses {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return err
		}
		switch host {
		case "*", "::":
			host = "::1"
		case "0.0.0.0":
			host = "127.0.0.1"
		}
		pending[port] = append(pending[port], net.JoinHostPort(host, port))
	}
	peers := make(map[string][]string, len(pending))
	args := append([]string{"--since=@" + since, "--lines=1000"}, strings.Fields(journalMatch)...)
	for round := range 3 {
		for port, addrs := range pending {
			// A dual-stack port can be reached through either family of the same ssh.service.
			if peer := probeBanner(ctx, addrs[round%len(addrs)]); peer != "" {
				peers[port] = append(peers[port], peer)
			}
		}
		for range 3 {
			out, err := journal(ctx, args...)
			if err != nil {
				return err
			}
			for port, records := range peers {
				for _, record := range records {
					if strings.Contains(out, record+"\n") || strings.Contains(out, record+" [preauth]\n") {
						delete(pending, port)
						delete(peers, port)
						break
					}
				}
			}
			if len(pending) == 0 {
				return nil
			}
			select {
			case <-ctx.Done():
				return errors.New("the live SSH connections didn't appear in the system journal")
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return errors.New("the live SSH connections didn't appear in the system journal")
}

func probeBanner(ctx context.Context, address string) string {
	ctx, cancel := context.WithTimeout(ctx, 600*time.Millisecond)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", address)
	if err != nil {
		return ""
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	banner, err := bufio.NewReaderSize(conn, 256).ReadSlice('\n')
	if err != nil || !strings.HasPrefix(string(banner), "SSH-2.0-OpenSSH") {
		return ""
	}
	tcp := conn.(*net.TCPConn)
	tcp.CloseWrite()
	io.Copy(io.Discard, tcp)
	peer := tcp.LocalAddr().(*net.TCPAddr)
	return fmt.Sprintf(" by %s port %d", peer.IP, peer.Port)
}
