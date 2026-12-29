package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/pantalan/pantalan/internal/adminmfa"
	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
)

// exitNoAdmin is the exit code of `admin show` (and `reset-password`) when
// there is no Admin, so that scripts (the installer) can tell "none yet"
// from a failure.
const exitNoAdmin = 3

// adminCmd manages local Admin credentials. Generated credentials are
// printed once, alone on stdout.
func adminCmd(ctx context.Context, inv invocation) int {
	if len(inv.args) == 0 {
		return adminUsage(inv.stdio.Err)
	}
	sub, args := inv.args[0], inv.args[1:]
	switch sub {
	case "create":
		return adminCreate(ctx, inv, args)
	case "show":
		if len(args) != 0 {
			return adminUsage(inv.stdio.Err)
		}
		// Read-only: the installer asks this before it changes the host.
		return adminShow(ctx, inv)
	case "rotate-token":
		if len(args) != 0 {
			return adminUsage(inv.stdio.Err)
		}
		return rotateAdminToken(ctx, inv)
	case "enrollment-code", "reset-mfa", "reset-password":
		if len(args) != 0 {
			return adminUsage(inv.stdio.Err)
		}
		return adminCredential(ctx, inv, sub)
	default:
		return adminUsage(inv.stdio.Err)
	}
}

func adminCredential(ctx context.Context, inv invocation, sub string) int {
	dataDir := config.DataDir(inv.getenv)
	if uid := os.Geteuid(); uid != 0 {
		owner, err := statOwner(dataDir)
		if err != nil || uid != owner.UID {
			return fail(inv, fmt.Errorf("run sudo pantalan admin %s on the installation Node", sub))
		}
	}
	return withAdmins(ctx, inv, true, func(admins *service.AdminService) int {
		var secret, message string
		var err error
		switch sub {
		case "enrollment-code":
			secret, err = admins.IssueEnrollmentCode(ctx)
			message = "Use this Enrollment code with the Admin password within 15 minutes."
		case "reset-mfa":
			secret, err = admins.ResetMFA(ctx)
			if err == nil {
				// Revoke all proofs before retiring the key; do not reveal
				// the usable Enrollment code until retirement is durable.
				err = (adminmfa.Key{Dir: dataDir}).Retire()
				if err != nil {
					err = fmt.Errorf("authenticator reset, but could not retire its Node key; correct the filesystem issue and rerun reset-mfa: %w", err)
				}
			}
			message = "Authenticator reset; the Node key, Dashboard sessions and Sign-in recovery codes were revoked. Use the Enrollment code within 15 minutes."
		case "reset-password":
			secret, err = admins.ResetPassword(ctx)
			message = "Password reset; every Dashboard session is signed out and sign-in throttling is cleared. The authenticator is unchanged."
		}
		if err != nil {
			return failAdmin(inv, err)
		}
		if _, err := fmt.Fprintln(inv.stdio.Out, secret); err != nil {
			return fail(inv, errors.New("could not print the credential; rerun the command from a private terminal"))
		}
		fmt.Fprintln(inv.stdio.Err, message)
		return 0
	})
}

func adminCreate(ctx context.Context, inv invocation, args []string) int {
	flags := flag.NewFlagSet("admin create", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	username := flags.String("username", "", "")
	check := flags.Bool("check", false, "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 || !isSet(flags, "username") {
		return adminUsage(inv.stdio.Err)
	}
	if *check {
		// The installer checks input before it changes the host, so this
		// must not need (or create) the data directory.
		if _, err := domain.NormalizeUsername(*username); err != nil {
			return fail(inv, err)
		}
		return 0
	}
	return withAdmins(ctx, inv, false, func(admins *service.AdminService) int {
		admin, pw, err := admins.Create(ctx, *username)
		if errors.Is(err, domain.ErrConflict) {
			fmt.Fprintln(inv.stdio.Err, "pantalan: an Admin already exists; recover it with `sudo pantalan admin show` and `sudo pantalan admin reset-password`")
			return 1
		}
		if err != nil {
			return fail(inv, err)
		}
		fmt.Fprintln(inv.stdio.Out, pw)
		fmt.Fprintf(inv.stdio.Err, "Created the Admin %s. Keep the password above; it is not shown again.\n", admin.Username)
		return 0
	})
}

// withAdmins opens the database as the data directory's owner (ADR 0001)
// and hands f the Admin service on it.
func withAdmins(ctx context.Context, inv invocation, allowRecovery bool, f func(*service.AdminService) int) int {
	dataDir := config.DataDir(inv.getenv)
	if err := becomeDataDirOwner(dataDir); err != nil {
		return fail(inv, err)
	}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return fail(inv, err)
	}
	release, err := installationstate.Lock(ctx, dataDir)
	if err != nil {
		return fail(inv, err)
	}
	defer release()
	generation, err := installationstate.RequireRecovery(dataDir)
	if errors.Is(err, installationstate.ErrNoRecoveryHandoff) {
		err = nil
	} else if err == nil && !allowRecovery {
		err = errors.New("installation is in Recovery Mode; refusing to create an Admin")
	}
	if err != nil {
		return fail(inv, err)
	}
	if generation != "" {
		// Never migrate a copy or grant access before recovery boot vets it.
		readonly, err := sqlite.OpenReadOnly(ctx, dataDir)
		if err != nil {
			return fail(inv, err)
		}
		ready, err := readonly.RecoveryStarted(ctx, generation)
		readonly.Close()
		if err != nil || !ready {
			return fail(inv, errors.New("wait for Recovery Mode to start before managing Admin credentials"))
		}
	}
	store, err := sqlite.Open(ctx, dataDir)
	if err != nil {
		return fail(inv, err)
	}
	defer store.Close()
	if generation == "" {
		if err := checkNormalStore(ctx, store); err != nil {
			return fail(inv, err)
		}
	}
	return f(service.NewAdminService(service.AdminDeps{Credentials: store, Hasher: password.Hasher{}, Now: inv.world.now}))
}

// adminShow prints the Admin's username from a database opened only to
// read: it isn't created, migrated or snapshotted. A missing database has
// no Admin.
func adminShow(ctx context.Context, inv invocation) int {
	dataDir := config.DataDir(inv.getenv)
	if err := becomeDataDirOwner(dataDir); err != nil {
		return fail(inv, err)
	}
	store, err := sqlite.OpenReadOnly(ctx, dataDir)
	if err != nil {
		return failAdmin(inv, err)
	}
	defer store.Close()
	admin, err := store.GetAdmin(ctx)
	if err != nil {
		return failAdmin(inv, err)
	}
	fmt.Fprintln(inv.stdio.Out, admin.Username)
	return 0
}

func isSet(flags *flag.FlagSet, name string) bool {
	set := false
	flags.Visit(func(f *flag.Flag) { set = set || f.Name == name })
	return set
}

// failAdmin is fail, except that a missing Admin gets the create hint and
// exitNoAdmin.
func failAdmin(inv invocation, err error) int {
	if errors.Is(err, domain.ErrNotFound) {
		fmt.Fprintln(inv.stdio.Err, "pantalan: no Admin yet; create one with: sudo pantalan admin create --username NAME")
		return exitNoAdmin
	}
	return fail(inv, err)
}

// fail reports err on stderr and returns exit code 1.
func fail(inv invocation, err error) int {
	fmt.Fprintln(inv.stdio.Err, "pantalan:", err)
	return 1
}

func adminUsage(w io.Writer) int {
	fmt.Fprint(w, `Usage: pantalan admin <command>

Commands:
  create --username NAME [--check]
                   create the Admin and print its generated password once;
                   with --check, only validate NAME
  show             print the Admin's username
  enrollment-code  print a short-lived Enrollment code for an unenrolled Admin
  reset-mfa        revoke the authenticator, its Node key, recovery codes and
                   sessions; print a fresh Enrollment code
  reset-password   print a new generated password and sign out every session
  rotate-token     replace the installed Admin Token and print it once (root only)
`)
	return 2
}
