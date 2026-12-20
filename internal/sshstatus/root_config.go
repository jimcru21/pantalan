package sshstatus

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const (
	mainConfig      = "/etc/ssh/sshd_config"
	fragmentGlob    = "/etc/ssh/sshd_config.d/*.conf"
	rootFragment    = "/etc/ssh/sshd_config.d/00-pantalan-root-login.conf"
	rootRestriction = "# Managed by Pantalan: direct root login\nPermitRootLogin no\n"
)

var (
	errUnknownFragment = errors.New("The Pantalan SSH file was changed outside the Dashboard. Pantalan will not replace it.")
	errConditional     = errors.New("This Node has conditional SSH settings. Change direct root login on the Node instead.")
)

func fragmentPresent() (bool, error) {
	info, err := os.Lstat(rootFragment)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errUnknownFragment
	}
	b, err := os.ReadFile(rootFragment)
	if err != nil {
		return false, err
	}
	if string(b) != rootRestriction {
		return false, errUnknownFragment
	}
	return true, nil
}

func setRootFragment(present bool) error {
	if present {
		return writeFile(rootFragment, []byte(rootRestriction), 0644, false)
	}
	if err := os.Remove(rootFragment); err != nil {
		return err
	}
	return syncDir(filepath.Dir(rootFragment))
}

// A shadow main file uses the same include order, substituting only Pantalan's
// fragment. OpenSSH, not a local parser, decides the meaning of the directives.
func validateRootCandidate(ctx context.Context, disable bool) ([]byte, error) {
	ports, owners := listeners(ctx)
	if ports == nil || len(*ports) == 0 || !standardLaunch(ctx, owners) {
		return nil, errors.New("Pantalan could not verify how this Node runs OpenSSH.")
	}
	if p, err := properties(ctx, "ssh.service", "KillMode"); err != nil || p["KillMode"] != "process" {
		return nil, errors.New("This Node's SSH service may end existing sessions when restarted.")
	}
	// Older sshd versions require this directory even when testing an idle socket.
	if err := os.MkdirAll("/run/sshd", 0755); err != nil {
		return nil, errors.New("Could not prepare OpenSSH validation.")
	}
	before, debug, err := effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-T", "-ddd"))
	if err != nil || (len(owners) != 0 && !currentConfig(ctx, debug)) {
		return nil, errors.New("Could not verify the running SSH settings against the configuration on disk.")
	}
	if hasMatch(debug) {
		return nil, errConditional
	}
	dir, err := os.MkdirTemp(stateDir, "candidate-")
	if err != nil {
		return nil, errors.New("Could not prepare an SSH candidate.")
	}
	defer os.RemoveAll(dir)
	main := filepath.Join(dir, "sshd_config")
	if err := shadowConfig(main, disable); errors.Is(err, errConditional) {
		return nil, err
	} else if err != nil {
		return nil, errors.New("Pantalan could not verify this Node's OpenSSH Include layout. Change direct root login on the Node instead.")
	}
	candidate, debug, err := effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-T", "-ddd", "-f", main))
	if err != nil || hasMatch(debug) {
		return nil, errors.New("OpenSSH did not accept the proposed settings.")
	}
	prefix, suffix := withoutRoot(before)
	candidatePrefix, candidateSuffix := withoutRoot(candidate)
	if !bytes.Equal(prefix, candidatePrefix) || !bytes.Equal(suffix, candidateSuffix) ||
		(disable && rootOption(candidate) != "no") {
		return nil, errors.New("Pantalan cannot change direct root login without conflicting with this Node's SSH settings.")
	}
	if disable && rootOption(before) == "no" {
		return nil, errors.New("This Node already disallows direct root login.")
	}
	return candidate, nil
}

func shadowConfig(target string, disable bool) error {
	main, err := os.ReadFile(mainConfig)
	if err != nil {
		return err
	}
	files, err := filepath.Glob(fragmentGlob)
	if err != nil {
		return err
	}
	if disable {
		if err := os.WriteFile(target+".root", []byte(rootRestriction), 0600); err != nil {
			return err
		}
	}
	var shadow strings.Builder
	seen := false
	for line := range strings.SplitSeq(string(main), "\n") {
		if sshDirective(line, "match") {
			return errConditional
		}
		if !sshDirective(line, "include") {
			shadow.WriteString(line + "\n")
			continue
		}
		fields := strings.Fields(strings.SplitN(line, "#", 2)[0])
		if seen || len(fields) != 2 || fields[1] != fragmentGlob {
			return errors.New("nonstandard Include")
		}
		seen = true
		insert := disable
		for _, path := range files {
			if insert && path >= rootFragment {
				fmt.Fprintf(&shadow, "Include %s.root\n", target)
				insert = false
			}
			if path == rootFragment {
				continue
			}
			if strings.ContainsAny(path, " \t\r\n\"'\\#*?[]") {
				return errors.New("nonstandard Include filename")
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			for line := range strings.SplitSeq(string(b), "\n") {
				if sshDirective(line, "match") {
					return errConditional
				}
				if sshDirective(line, "include") {
					return errors.New("nested Include")
				}
			}
			fmt.Fprintf(&shadow, "Include %s\n", path)
		}
		if insert {
			fmt.Fprintf(&shadow, "Include %s.root\n", target)
		}
	}
	if !seen {
		return errors.New("no standard Include")
	}
	return os.WriteFile(target, []byte(shadow.String()), 0600)
}

func sshDirective(line, name string) bool {
	line = strings.TrimLeft(line, " \t")
	if i := strings.IndexAny(line, " \t="); i >= 0 {
		line = line[:i]
	}
	return strings.EqualFold(line, name)
}

func rootOption(config []byte) string {
	for line := range bytes.SplitSeq(config, []byte("\n")) {
		if value, ok := bytes.CutPrefix(line, []byte("permitrootlogin ")); ok {
			return string(value)
		}
	}
	return ""
}

func withoutRoot(config []byte) (prefix, suffix []byte) {
	prefix, root, ok := bytes.Cut(config, []byte("\npermitrootlogin "))
	if ok {
		_, suffix, _ = bytes.Cut(root, []byte("\n"))
	}
	return prefix, suffix
}
