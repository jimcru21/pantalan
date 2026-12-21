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

	"github.com/pantalan/pantalan/internal/domain"
)

const (
	mainConfig   = "/etc/ssh/sshd_config"
	fragmentGlob = "/etc/ssh/sshd_config.d/*.conf"
)

type restriction struct {
	name, option, path, contents string
}

var (
	rootRestriction = restriction{
		name: "direct root login", option: "permitrootlogin",
		path:     "/etc/ssh/sshd_config.d/00-pantalan-root-login.conf",
		contents: "# Managed by Pantalan: direct root login\nPermitRootLogin no\n",
	}
	passwordRestriction = restriction{
		name: "password sign-in", option: "passwordauthentication",
		path:     "/etc/ssh/sshd_config.d/00-pantalan-password.conf",
		contents: "# Managed by Pantalan: password sign-in\nPasswordAuthentication no\n",
	}
	errUnknownFragment = errors.New("The Pantalan SSH file was changed outside the Dashboard. Pantalan will not replace it.")
	errConditional     = errors.New("This Node has conditional SSH settings. Change SSH sign-in settings on the Node instead.")
)

func (r restriction) present() (bool, error) {
	info, err := os.Lstat(r.path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, errUnknownFragment
	}
	b, err := os.ReadFile(r.path)
	if err != nil {
		return false, err
	}
	if string(b) != r.contents {
		return false, errUnknownFragment
	}
	return true, nil
}

func (r restriction) set(present bool) error {
	if present {
		return writeFile(r.path, []byte(r.contents), 0644, false)
	}
	if err := os.Remove(r.path); err != nil {
		return err
	}
	return syncDir(filepath.Dir(r.path))
}

// A shadow main file uses the same include order, substituting only Pantalan's
// fragment. OpenSSH, not a local parser, decides the meaning of the directives.
func (r restriction) validateCandidate(ctx context.Context, disable bool) ([]byte, error) {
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
	if r == passwordRestriction && disable {
		if err := checkPasswordMethods(before); err != nil {
			return nil, err
		}
	}
	dir, err := os.MkdirTemp(stateDir, "candidate-")
	if err != nil {
		return nil, errors.New("Could not prepare an SSH candidate.")
	}
	defer os.RemoveAll(dir)
	main := filepath.Join(dir, "sshd_config")
	if err := r.shadowConfig(main, disable); errors.Is(err, errConditional) {
		return nil, err
	} else if err != nil {
		return nil, fmt.Errorf("Pantalan could not verify this Node's OpenSSH Include layout. Change %s on the Node instead.", r.name)
	}
	candidate, debug, err := effective(exec.CommandContext(ctx, "/usr/sbin/sshd", "-T", "-ddd", "-f", main))
	if err != nil || hasMatch(debug) {
		return nil, errors.New("OpenSSH did not accept the proposed settings.")
	}
	previous, beforePrefix, beforeSuffix := r.splitOption(before)
	next, afterPrefix, afterSuffix := r.splitOption(candidate)
	if previous == "" || next == "" || !bytes.Equal(beforePrefix, afterPrefix) || !bytes.Equal(beforeSuffix, afterSuffix) ||
		(disable && !r.disabled(candidate, debug)) {
		return nil, fmt.Errorf("Pantalan cannot change %s without conflicting with this Node's SSH settings.", r.name)
	}
	if disable && previous == "no" {
		return nil, fmt.Errorf("This Node already disallows %s.", r.name)
	}
	return candidate, nil
}

// An explicit password chain would stop working. Keyboard-interactive may
// ask for an account password even when PasswordAuthentication is off.
func checkPasswordMethods(config []byte) error {
	methods, _, _ := splitOption(config, "authenticationmethods")
	interactive, _, _ := splitOption(config, "kbdinteractiveauthentication")
	for _, chain := range strings.Fields(methods) {
		for method := range strings.SplitSeq(chain, ",") {
			name, _, _ := strings.Cut(method, ":")
			if name == "password" {
				return errors.New("This Node's SSH authentication methods explicitly require or list a password. Change the configured methods on the Node first.")
			}
			if name == "keyboard-interactive" || (name == "any" && interactive == "yes") {
				return errors.New("This Node uses keyboard-interactive SSH sign-in, which may ask for a password or be part of MFA. Pantalan will not change it.")
			}
		}
	}
	if methods == "any" {
		for _, option := range []string{"pubkeyauthentication", "hostbasedauthentication", "gssapiauthentication"} {
			if value, _, _ := splitOption(config, option); value == "yes" {
				return nil
			}
		}
		return errors.New("This Node has no non-password sign-in method enabled. Set one up before disabling password sign-in.")
	}
	return nil
}

func (r restriction) disabled(config, debug []byte) bool {
	value, _, _ := r.splitOption(config)
	if value != "no" {
		return false
	}
	if r == passwordRestriction {
		password, _ := policy(config, debug)
		return password == domain.SSHDisabled
	}
	return true
}

func (r restriction) shadowConfig(target string, disable bool) error {
	main, err := os.ReadFile(mainConfig)
	if err != nil {
		return err
	}
	files, err := filepath.Glob(fragmentGlob)
	if err != nil {
		return err
	}
	if disable {
		if err := os.WriteFile(target+".restriction", []byte(r.contents), 0600); err != nil {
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
			if insert && path >= r.path {
				fmt.Fprintf(&shadow, "Include %s.restriction\n", target)
				insert = false
			}
			if path == r.path {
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
			fmt.Fprintf(&shadow, "Include %s.restriction\n", target)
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

func (r restriction) splitOption(config []byte) (string, []byte, []byte) {
	return splitOption(config, r.option)
}

func splitOption(config []byte, name string) (value string, prefix, suffix []byte) {
	prefix, option, ok := bytes.Cut(config, []byte("\n"+name+" "))
	if ok {
		var line []byte
		line, suffix, _ = bytes.Cut(option, []byte("\n"))
		value = string(line)
	}
	return value, prefix, suffix
}
