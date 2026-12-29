package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/pantalan/pantalan/internal/backupstorage"
	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/installationbackup"
	"github.com/pantalan/pantalan/internal/installationstate"
	"github.com/pantalan/pantalan/internal/password"
	"github.com/pantalan/pantalan/internal/service"
	"github.com/pantalan/pantalan/internal/store/sqlite"
	"golang.org/x/sys/unix"
)

func installationBackupState() installationbackup.State {
	return installationbackup.State{
		Snapshot: sqlite.CaptureInstallation,
		Check: func(ctx context.Context, image []byte) (domain.InstallationBackupKeyRecord, error) {
			return sqlite.CheckInstallation(ctx, image, password.ValidHash)
		},
	}
}

func installationBackupCmd(ctx context.Context, inv invocation) int {
	args := inv.args
	state := installationBackupState()
	out := json.NewEncoder(inv.stdio.Out)
	out.SetIndent("", "  ")
	var err error
	switch {
	case len(args) == 2 && args[0] == "create" && (args[1] == "--s3" || !strings.HasPrefix(args[1], "--")),
		len(args) == 3 && args[0] == "create" && args[1] == "--from-env" && (args[2] == "--s3" || !strings.HasPrefix(args[2], "--")):
		dataDir := config.DataDir(inv.getenv)
		if err := becomeDataDirOwner(dataDir); err != nil {
			fmt.Fprintln(inv.stdio.Err, "installation-backup:", err)
			return 1
		}
		capture := installationbackup.Capture{
			DataDir: dataDir, Release: buildInfo().Version, State: state,
			Settings: func() (map[string]string, error) {
				if len(args) == 3 {
					return config.InstallationSettings(inv.getenv), nil
				}
				// An Upgrade might have replaced our executable while we
				// waited for the lock. Do not label its state with our Release.
				running, runningErr := os.Stat("/proc/self/exe")
				installed, installedErr := os.Stat("/usr/local/bin/pantalan")
				if runningErr != nil || installedErr != nil || !os.SameFile(running, installed) {
					return nil, errors.New("run the installed /usr/local/bin/pantalan to capture installed settings, or use --from-env for a custom service")
				}
				return config.InstalledSettings(envFile, dataDir)
			},
		}
		destination := args[len(args)-1]
		if destination == "--s3" {
			var backup domain.InstallationBackup
			backup, err = uploadInstallationBackup(ctx, capture, inv.world)
			if err == nil {
				err = out.Encode(backup)
			}
		} else {
			var metadata domain.InstallationBackupArtifact
			metadata, err = capture.Create(ctx, destination, inv.world.now(), nil)
			if err == nil {
				err = out.Encode(metadata)
			}
		}
	case (len(args) == 5 || len(args) == 6) && args[0] == "verify" && args[1] == "--verifier-key":
		inv.args = args[2:]
		var receipt domain.VerificationReceipt
		receipt, err = issueInstallationBackupReceipt(ctx, inv, state, args[2])
		if err == nil {
			err = out.Encode(receipt)
		}
	case (len(args) == 3 || len(args) == 4) && args[0] == "verify" && args[1] != "--verifier-key":
		var result installationbackup.Verified
		result, err = verifyInstallationBackup(ctx, inv, state, nil, "")
		if err == nil {
			err = out.Encode(result)
		}
	case len(args) == 2 && (args[0] == "import-receipt" || args[0] == "set-verifier"),
		len(args) == 1 && (args[0] == "receipt-status" || args[0] == "require-receipt" || args[0] == "revoke-verifier"):
		err = installationBackupVerificationCLI(ctx, inv, out)
	case (len(args) == 4 || len(args) == 5) && args[0] == "restore-stage":
		err = stageInstallationRestore(ctx, inv)
	default:
		fmt.Fprintln(inv.stdio.Err, `Usage: pantalan installation-backup create [--from-env] <destination|--s3>
       pantalan installation-backup verify [--verifier-key <private-key-file>] <artifact> <recovery-kit> [recovery-key-file]
       pantalan installation-backup set-verifier <public-key-file> | revoke-verifier
       pantalan installation-backup import-receipt <receipt.json> | receipt-status | require-receipt`)
		return 2
	}
	if err != nil {
		fmt.Fprintln(inv.stdio.Err, "installation-backup:", err)
		return 1
	}
	return 0
}

func uploadInstallationBackup(ctx context.Context, capture installationbackup.Capture, world World) (domain.InstallationBackup, error) {
	unlock, err := installationstate.Lock(ctx, capture.DataDir)
	if err != nil {
		return domain.InstallationBackup{}, err
	}
	if err := installationstate.CheckNormalStartup(capture.DataDir); err != nil {
		unlock()
		return domain.InstallationBackup{}, err
	}
	store, err := sqlite.OpenCurrent(ctx, capture.DataDir)
	unlock()
	if err != nil {
		return domain.InstallationBackup{}, err
	}
	defer store.Close()
	backups := service.NewInstallationBackupService(service.InstallationBackupDeps{
		Store: store, Keys: store, Destinations: store, Capture: capture,
		Upload: backupstorage.Upload, DataDir: capture.DataDir, Now: world.now,
	})
	return backups.Create(ctx, domain.InstallationBackupS3)
}

func verifyInstallationBackup(ctx context.Context, inv invocation, state installationbackup.State, digest io.Writer, verifierFingerprint string) (installationbackup.Verified, error) {
	artifact, err := openRecoveryInput(inv.args[1], "Installation Backup")
	if err != nil {
		return installationbackup.Verified{}, err
	}
	defer artifact.Close()
	kit, err := readRecoveryInput(inv.args[2], "Recovery Kit")
	if err != nil {
		return installationbackup.Verified{}, err
	}
	trust, err := parseRecoveryKit(kit)
	if err != nil {
		return installationbackup.Verified{}, err
	}
	if verifierFingerprint == trust.SigningFingerprint {
		return installationbackup.Verified{}, errors.New("use an independent verifier key, not the installation signing key")
	}
	if len(inv.args) == 4 {
		key, err := readRecoveryInput(inv.args[3], "Recovery Key")
		if err != nil {
			return installationbackup.Verified{}, err
		}
		trust.RecoveryKey, err = readAgeKey(key)
		if err != nil {
			return installationbackup.Verified{}, err
		}
	}
	var input io.Reader = artifact
	if digest != nil {
		input = io.TeeReader(input, digest)
	}
	verified, err := state.Verify(ctx, input, trust, buildInfo().Version, inv.world.now())
	if err == nil && digest != nil {
		// The verifier limits encrypted input; a receipt must digest the entire file.
		var extra [1]byte
		if _, err := io.ReadFull(artifact, extra[:]); err != io.EOF {
			return installationbackup.Verified{}, errors.New("Installation Backup has unread or trailing bytes")
		}
	}
	return verified, err
}

func openRecoveryInput(path, name string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("cannot open %s file", name)
	}
	if info, err := f.Stat(); err != nil || !info.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("%s must be a readable regular file", name)
	}
	return f, nil
}

func readRecoveryInput(path, name string) (string, error) {
	f, err := openRecoveryInput(path, name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return "", fmt.Errorf("cannot read %s file or it exceeds the supported size", name)
	}
	return string(data), nil
}

func parseRecoveryKit(body string) (domain.InstallationBackupTrust, error) {
	var trust domain.InstallationBackupTrust
	if strings.HasPrefix(strings.TrimSpace(body), "{") {
		// The key-management CLI emits JSON for an external recipient.
		var kit struct {
			InstallationID     string `json:"installation_id"`
			SigningFingerprint string `json:"signing_fingerprint"`
			RecoveryKey        string `json:"recovery_key"`
		}
		if err := json.Unmarshal([]byte(body), &kit); err != nil {
			return trust, errors.New("invalid Recovery Kit JSON")
		}
		trust = domain.InstallationBackupTrust{InstallationID: kit.InstallationID, SigningFingerprint: kit.SigningFingerprint, RecoveryKey: kit.RecoveryKey}
	} else {
		// The Dashboard downloads an age-compatible key with trusted metadata in comments.
		for line := range strings.SplitSeq(body, "\n") {
			if id, ok := strings.CutPrefix(line, "# Installation ID: "); ok {
				trust.InstallationID = strings.TrimSpace(id)
			}
			if fingerprint, ok := strings.CutPrefix(line, "# Trusted signing fingerprint: "); ok {
				trust.SigningFingerprint = strings.TrimSpace(fingerprint)
			}
		}
		key, err := readAgeKey(body)
		if err != nil {
			return trust, err
		}
		trust.RecoveryKey = key
	}
	if trust.InstallationID == "" || trust.SigningFingerprint == "" {
		return trust, errors.New("Recovery Kit must provide the independent installation ID and trusted signing fingerprint")
	}
	return trust, nil
}

func readAgeKey(body string) (string, error) {
	key := ""
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key != "" {
			return "", errors.New("Recovery Key file must contain one age private key")
		}
		key = line
	}
	return key, nil
}
