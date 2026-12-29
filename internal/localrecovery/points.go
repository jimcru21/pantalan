// Package localrecovery captures, inventories and restores the installer's
// root-only Local recovery points.
package localrecovery

import (
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/pantalan/pantalan/internal/config"
	"github.com/pantalan/pantalan/internal/domain"
)

const (
	Directory   = "/var/lib/pantalan-recovery"
	DataDir     = "/var/lib/pantalan"
	stage       = ".capture-"
	stamp       = "20060102T150405.000000000Z"
	binPath     = "usr/local/bin/pantalan"
	envPath     = "etc/pantalan/pantalan.env"
	unitDir     = "etc/systemd/system/"
	dataPath    = "var/lib/pantalan/"
	dbPath      = dataPath + "pantalan.db"
	certPath    = dataPath + "tls/cert.pem"
	keyPath     = dataPath + "tls/key.pem"
	manifest    = "manifest.json"
	manifestSum = "manifest.sha256"
	filesDir    = "files"
)

var (
	releaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	unitWords  = regexp.MustCompile(`"([^"\\]|\\.)*"|'[^']*'|[^[:space:]"']+`)
	units      = []string{
		"pantalan.service", "pantalan-upgrade.path", "pantalan-upgrade.service",
		"pantalan-firewall.socket", "pantalan-firewall@.service",
		"pantalan-ssh-protection.socket", "pantalan-ssh-protection@.service",
		"pantalan-ssh-status.socket", "pantalan-ssh-status@.service",
		"pantalan-volume-capture.socket", "pantalan-volume-capture@.service",
	}
	required = []string{binPath, envPath, unitDir + "pantalan.service", dbPath, certPath, keyPath}
	optional = []string{"usr/local/bin/railpack", "etc/pantalan/installed", dataPath + "app-bans"}
	certDirs = []string{dataPath + "certs/letsencrypt", dataPath + "certs/letsencrypt-staging", dataPath + "certs/cloudflare-origin-ca"}
)

// Point is the metadata returned by the offline inventory and validator.
// Files maps paths under Directory/ID/files to restoration metadata. Data
// files use the standard member names even when DataDirectory is relocated.
type Point struct {
	Format          int               `json:"format"`
	ID              string            `json:"id"`
	Release         string            `json:"release"`
	CapturedAt      time.Time         `json:"capturedAt"`
	Arch            string            `json:"arch"`
	Files           map[string]Member `json:"files"`
	BootstrapTarget string            `json:"bootstrapTarget,omitempty"`
	DataDirectory   string            `json:"dataDirectory,omitempty"`
}

type Member struct {
	SHA256 string `json:"sha256"`
	Mode   uint32 `json:"mode"`
	UID    uint32 `json:"uid"`
	GID    uint32 `json:"gid"`
}

func (p Point) dataDir() string {
	if p.DataDirectory != "" {
		return p.DataDirectory
	}
	return DataDir
}

func (p Point) destination(name string) string {
	if suffix, ok := strings.CutPrefix(name, dataPath); ok {
		return filepath.Join(p.dataDir(), suffix)
	}
	return "/" + name
}

// Capture must run under both installer locks. snapshot writes a committed
// SQLite view to a root-only file without opening the live DB as root.
// publishedSHA must come from the originating Release's checksum manifest.
func Capture(ctx context.Context, dataDir, release, publishedSHA, bootstrapTarget string, snapshot func(*os.File) error) (Point, error) {
	var empty Point
	if !releaseTag.MatchString(release) || !validDigest(publishedSHA) {
		return empty, errors.New("invalid originating Release or published checksum")
	}
	resolved, err := filepath.EvalSymlinks(dataDir)
	if err != nil || resolved != dataDir || !filepath.IsAbs(dataDir) || dataDir == "/" {
		return empty, errors.New("cannot verify the installation data directory")
	}
	if err := os.Mkdir(Directory, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return empty, err
	}
	entries, err := entriesInStore()
	if err != nil {
		return empty, err
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), stage) && entry.IsDir() {
			if err := os.RemoveAll(filepath.Join(Directory, entry.Name())); err != nil {
				return empty, err
			}
		}
	}
	work, err := os.MkdirTemp(Directory, stage)
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(work)
	now := time.Now().UTC()
	p := Point{
		Format: 1, ID: now.Format(stamp) + "-" + release, Release: release,
		CapturedAt: now, Arch: runtime.GOARCH, Files: make(map[string]Member),
	}
	if dataDir != DataDir {
		p.Format = 2
		p.DataDirectory = dataDir
	}
	// Never finish an Upgrade with a point that retention considers older
	// than the current points, e.g. after the host clock moved backwards.
	for _, entry := range entries {
		if validID(entry.Name()) && entry.Name() >= p.ID {
			return empty, errors.New("a Local recovery point has a later timestamp; correct this Node's clock and retry")
		}
	}
	if err := captureFiles(work, &p, snapshot, publishedSHA); err != nil {
		return empty, err
	}
	if err := checkRecoveryBoot(ctx, filepath.Join(work, filesDir, binPath), p.Release); err != nil {
		if !errors.Is(err, errLegacyBoot) || !domain.NewerRelease(bootstrapTarget, release) ||
			!strings.HasPrefix(bootstrapTarget, "v0.") {
			return empty, err
		}
		p.BootstrapTarget = bootstrapTarget
	}
	contents, err := json.Marshal(p)
	if err != nil {
		return empty, err
	}
	if err := writeFile(filepath.Join(work, manifest), 0o600, func(f *os.File) error {
		_, err := f.Write(contents)
		return err
	}); err != nil {
		return empty, err
	}
	if err := writeFile(filepath.Join(work, manifestSum), 0o600, func(f *os.File) error {
		_, err := fmt.Fprintf(f, "%x\n", sha256.Sum256(contents))
		return err
	}); err != nil {
		return empty, err
	}
	if _, err := validate(ctx, work, p.ID); err != nil {
		return empty, err
	}
	// Persist the tree (including the manifest's directory entry) before
	// the atomic rename makes the point visible.
	if err := filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			return syncDirectory(path)
		}
		return err
	}); err != nil {
		return empty, err
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	// The first capture may have created the store itself.
	if err := syncDirectory(filepath.Dir(Directory)); err != nil {
		return empty, err
	}
	if err := os.Rename(work, filepath.Join(Directory, p.ID)); err != nil {
		return empty, err
	}
	if err := syncDirectory(Directory); err != nil {
		return empty, err
	}
	if err := prune(ctx, entries); err != nil {
		return empty, err
	}
	return p, nil
}

func captureFiles(work string, p *Point, snapshot func(*os.File) error, publishedSHA string) error {
	source, err := os.OpenRoot("/")
	if err != nil {
		return err
	}
	defer source.Close()
	data, err := source.OpenRoot(strings.TrimPrefix(p.dataDir(), "/"))
	if err != nil {
		return err
	}
	defer data.Close()
	memberLocation := func(name string) (*os.Root, string) {
		if relative, ok := strings.CutPrefix(name, dataPath); ok {
			return data, relative
		}
		return source, name
	}
	capture := func(name string, optional bool) error {
		root, path := memberLocation(name)
		if root == data && filepath.Dir(path) != "." {
			parent, err := root.Lstat(filepath.Dir(path))
			if optional && errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if err != nil || !parent.IsDir() {
				return fmt.Errorf("%s is not a regular data directory", filepath.Dir(path))
			}
		}
		file, err := root.OpenFile(path, syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if optional && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular installation file", name)
		}
		st := info.Sys().(*syscall.Stat_t)
		if name == binPath && (st.Uid != 0 || info.Mode().Perm()&0o022 != 0) {
			return fmt.Errorf("%s is not a protected Release binary", name)
		}
		target := filepath.Join(work, filesDir, name)
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return err
		}
		copyFile := func(dst *os.File) error { _, err := io.Copy(dst, file); return err }
		if name == dbPath {
			copyFile = snapshot
		}
		if err := writeFile(target, storedMode(name), copyFile); err != nil {
			return err
		}
		sum, err := digest(target)
		if err != nil {
			return err
		}
		if name == binPath && sum != publishedSHA {
			return fmt.Errorf("installed Pantalan does not match the published %s binary", p.Release)
		}
		p.Files[name] = Member{SHA256: sum, Mode: uint32(info.Mode().Perm()), UID: st.Uid, GID: st.Gid}
		return nil
	}
	captureDir := func(dir string) error {
		root, installedDir := memberLocation(dir)
		info, err := root.Lstat(installedDir)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || !info.IsDir() {
			return fmt.Errorf("%s is not an installation directory", dir)
		}
		entries, err := fs.ReadDir(root.FS(), installedDir)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			name := dir + "/" + entry.Name()
			if allowed(name) {
				if err := capture(name, false); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for _, name := range required {
		if err := capture(name, false); err != nil {
			return fmt.Errorf("capture %s: %w", name, err)
		}
	}
	for _, name := range optional {
		if err := capture(name, true); err != nil {
			return err
		}
	}
	for _, unit := range units {
		if _, ok := p.Files[unitDir+unit]; !ok {
			if err := capture(unitDir+unit, true); err != nil {
				return err
			}
		}
		if err := captureDir(unitDir + unit + ".d"); err != nil {
			return err
		}
	}
	for _, dir := range certDirs {
		if err := captureDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func writeFile(path string, mode fs.FileMode, write func(*os.File) error) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if err := write(f); err != nil {
		return errors.Join(err, f.Close())
	}
	return errors.Join(f.Sync(), f.Close())
}

// List returns only usable points, newest first. Invalid points never
// displace usable ones during retention, even if they have newer names.
func List(ctx context.Context) ([]Point, error) {
	entries, err := entriesInStore()
	points := []Point{}
	if errors.Is(err, fs.ErrNotExist) {
		return points, nil
	}
	if err != nil {
		return nil, err
	}
	for i := len(entries) - 1; i >= 0; i-- {
		id := entries[i].Name()
		if !validID(id) {
			continue
		}
		if p, err := validate(ctx, filepath.Join(Directory, id), id); err == nil {
			points = append(points, p)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return points, nil
}

// Validate checks a selected point by ID without using the installed binary.
// Call again under the shared installer lock immediately before restoring.
func Validate(ctx context.Context, id string) (Point, error) {
	if !validID(id) {
		return Point{}, errors.New("invalid Local recovery point ID")
	}
	if err := private(Directory, fs.ModeDir|0o700); err != nil {
		return Point{}, err
	}
	return validate(ctx, filepath.Join(Directory, id), id)
}

func validate(ctx context.Context, dir, id string) (Point, error) {
	var p Point
	if err := private(dir, fs.ModeDir|0o700); err != nil {
		return p, err
	}
	for _, name := range []string{manifest, manifestSum} {
		if err := private(filepath.Join(dir, name), 0o600); err != nil {
			return p, err
		}
	}
	contents, err := os.ReadFile(filepath.Join(dir, manifest))
	if err != nil {
		return p, err
	}
	sum, err := os.ReadFile(filepath.Join(dir, manifestSum))
	if err != nil || string(sum) != fmt.Sprintf("%x\n", sha256.Sum256(contents)) {
		return p, errors.New("damaged Local recovery point manifest")
	}
	if err := json.Unmarshal(contents, &p); err != nil ||
		!(p.Format == 1 && p.DataDirectory == "" || p.Format == 2 && p.DataDirectory != "") ||
		p.Arch != runtime.GOARCH || p.ID != id ||
		id != p.CapturedAt.UTC().Format(stamp)+"-"+p.Release || !releaseTag.MatchString(p.Release) {
		return Point{}, errors.New("incompatible Local recovery point manifest")
	}
	for _, name := range required {
		if _, ok := p.Files[name]; !ok {
			return Point{}, fmt.Errorf("Local recovery point is missing %s", name)
		}
	}
	base := filepath.Join(dir, filesDir)
	for name, member := range p.Files {
		if !allowed(name) || member.Mode&^uint32(0o777) != 0 || !validDigest(member.SHA256) {
			return Point{}, errors.New("invalid Local recovery point inventory")
		}
	}
	count := 0
	if err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			return private(path, fs.ModeDir|0o700)
		}
		name := strings.TrimPrefix(path, base+"/")
		member, ok := p.Files[name]
		if !ok {
			return errors.New("Local recovery point contains an unlisted file")
		}
		if err := private(path, storedMode(name)); err != nil {
			return err
		}
		if sum, err := digest(path); err != nil || sum != member.SHA256 {
			return fmt.Errorf("damaged Local recovery point member: %s", name)
		}
		count++
		return nil
	}); err != nil {
		return Point{}, err
	}
	if count != len(p.Files) {
		return Point{}, errors.New("Local recovery point inventory is incomplete")
	}
	if err := checkSavedUnitLayout(base, p); err != nil {
		return Point{}, err
	}
	if err := checkPayload(ctx, base, p.Release); err != nil {
		return Point{}, err
	}
	err = checkRecoveryBoot(ctx, filepath.Join(base, binPath), p.Release)
	if p.BootstrapTarget == "" {
		if err != nil {
			return Point{}, err
		}
	} else if !errors.Is(err, errLegacyBoot) || !strings.HasPrefix(p.BootstrapTarget, "v0.") ||
		!domain.NewerRelease(p.BootstrapTarget, p.Release) {
		return Point{}, errors.New("invalid legacy bootstrap recovery point")
	}
	return p, nil
}

func allowed(name string) bool {
	if name != filepath.Clean(name) || filepath.IsAbs(name) {
		return false
	}
	if slices.Contains(required, name) || slices.Contains(optional, name) {
		return true
	}
	dir, file := filepath.Dir(name), filepath.Base(name)
	if strings.HasPrefix(file, ".") {
		return false
	}
	if slices.Contains(certDirs, dir) {
		// Cache hostnames and persisted keys, not temporary ACME challenges
		// or unrelated files beside the certificates.
		if dir == dataPath+"certs/cloudflare-origin-ca" {
			return domain.ValidateHostname(strings.TrimSuffix(file, "+request")) == nil
		}
		return file == "acme_account+key" || file == "acme_account.key" ||
			domain.ValidateHostname(strings.TrimSuffix(file, "+rsa")) == nil
	}
	if dir == strings.TrimSuffix(unitDir, "/") {
		return slices.Contains(units, file)
	}
	if unit, ok := strings.CutPrefix(dir, unitDir); ok && strings.HasSuffix(file, ".conf") && file != bootOverride {
		base, ok := strings.CutSuffix(unit, ".d")
		return ok && slices.Contains(units, base)
	}
	return false
}

func checkSavedUnitLayout(base string, p Point) error {
	var fileDir string
	if _, ok := p.Files[envPath]; ok {
		env, err := config.ReadInstalledEnvironment(filepath.Join(base, envPath))
		if err != nil {
			return err
		}
		if dir, ok := env["PANTALAN_DATA_DIR"]; ok {
			if dir == "" {
				return errors.New("Local recovery point has an explicitly empty PANTALAN_DATA_DIR")
			}
			fileDir = dir
		}
		if err := config.CheckInstallationSettings(config.InstallationSettings(func(key string) string { return env[key] })); err != nil {
			return err
		}
	}
	inlineDir := ""
	unit := unitDir + mainUnit
	for name := range p.Files {
		if name != unit && !strings.HasPrefix(name, unit+".d/") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(base, name))
		if err != nil {
			return err
		}
		for line := range strings.SplitSeq(string(body), "\n") {
			line = strings.TrimSpace(line)
			key, value, _ := strings.Cut(line, "=")
			switch strings.TrimSpace(key) {
			case "Environment":
				if !strings.Contains(value, "PANTALAN_DATA_DIR") {
					continue
				}
				// A portable, literal assignment can be verified without
				// executing the saved unit or reading external settings.
				found := false
				for _, word := range unitWords.FindAllString(value, -1) {
					dir, ok := strings.CutPrefix(strings.Trim(word, `"'`), "PANTALAN_DATA_DIR=")
					if !ok {
						continue
					}
					if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\t\r\n\\\"'%") || inlineDir != "" && inlineDir != dir {
						return fmt.Errorf("conflicting or nonliteral PANTALAN_DATA_DIR in %s", name)
					}
					inlineDir, found = dir, true
				}
				if found {
					continue
				}
			case "PassEnvironment", "UnsetEnvironment":
				if !strings.Contains(value, "PANTALAN_DATA_DIR") {
					continue
				}
			case "EnvironmentFile":
				if name == unit && strings.TrimSpace(value) == "/"+envPath {
					continue
				}
			case "RootDirectory", "RootImage", "BindPaths", "BindReadOnlyPaths", "TemporaryFileSystem":
				if strings.TrimSpace(value) == "" {
					continue
				}
			default:
				continue
			}
			return fmt.Errorf("Local recovery point uses an unsupported systemd layout in %s", name)
		}
	}
	if fileDir != "" && inlineDir != "" && inlineDir != fileDir {
		return errors.New("Local recovery point has conflicting configured data directories")
	}
	path := cmp.Or(fileDir, inlineDir, DataDir)
	if path != p.dataDir() || !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" {
		return errors.New("Local recovery point does not match the saved data directory configuration")
	}
	return nil
}

func checkPayload(ctx context.Context, base, release string) error {
	dbDir := filepath.Join(base, dataPath)
	if _, err := tls.LoadX509KeyPair(filepath.Join(base, certPath), filepath.Join(base, keyPath)); err != nil {
		return errors.New("Local recovery point has an invalid Dashboard certificate or private key")
	}
	if err := checkDatabase(ctx, filepath.Join(base, dbPath)); err != nil {
		return err
	}
	binary := filepath.Join(base, binPath)
	version, err := exec.CommandContext(ctx, binary, "version").Output()
	if err != nil || strings.TrimSpace(string(version)) != release {
		return errors.New("Local recovery point binary cannot run or does not match its Release")
	}
	// The saved Release knows its own maximum schema and required Admin
	// tables, including Releases that predate backup signing identities.
	admin := exec.CommandContext(ctx, binary, "admin", "show")
	admin.Env = []string{"PANTALAN_DATA_DIR=" + dbDir}
	if err := admin.Run(); err != nil {
		return errors.New("Local recovery point SQLite state is incompatible with its Release")
	}
	return nil
}

func checkDatabase(ctx context.Context, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	var header [20]byte
	_, err = io.ReadFull(f, header[:])
	f.Close()
	if err != nil || header[18] != 1 || header[19] != 1 {
		return errors.New("Local recovery point SQLite state is not a standalone rollback-mode image")
	}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1&_pragma=trusted_schema(OFF)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	var result string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check(1)").Scan(&result); err != nil || result != "ok" {
		return errors.New("Local recovery point failed SQLite integrity validation")
	}
	return nil
}

func prune(ctx context.Context, entries []os.DirEntry) error {
	keptPrior := false
	for i := len(entries) - 1; i >= 0; i-- {
		id := entries[i].Name()
		if !validID(id) {
			continue
		}
		path := filepath.Join(Directory, id)
		_, err := validate(ctx, path, id)
		if err := ctx.Err(); err != nil {
			return err
		}
		if err != nil {
			continue
		}
		if !keptPrior {
			keptPrior = true
			continue
		}
		// The replacement is already durable. Hide the retired point before
		// deleting any of its members, and leave interrupted cleanup private.
		retired := filepath.Join(Directory, stage+id)
		if err := os.Rename(path, retired); err != nil {
			return err
		}
		if err := os.RemoveAll(retired); err != nil {
			return err
		}
	}
	return syncDirectory(Directory)
}

func entriesInStore() ([]os.DirEntry, error) {
	if err := private(Directory, fs.ModeDir|0o700); err != nil {
		return nil, err
	}
	return os.ReadDir(Directory)
}

func validID(id string) bool {
	if len(id) <= len(stamp) || id[len(stamp)] != '-' || !releaseTag.MatchString(id[len(stamp)+1:]) {
		return false
	}
	_, err := time.Parse(stamp, id[:len(stamp)])
	return err == nil
}

func validDigest(sum string) bool {
	if len(sum) != sha256.Size*2 {
		return false
	}
	var b [sha256.Size]byte
	_, err := hex.Decode(b[:], []byte(sum))
	return err == nil && sum == strings.ToLower(sum)
}

func storedMode(name string) fs.FileMode {
	if name == binPath {
		return 0o700
	}
	return 0o600
}

func private(path string, mode fs.FileMode) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st := info.Sys().(*syscall.Stat_t)
	if info.Mode() != mode || st.Uid != 0 || st.Gid != 0 || (mode.IsRegular() && st.Nlink != 1) {
		return fmt.Errorf("%s is not private root-owned recovery material", path)
	}
	return nil
}

func digest(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func syncDirectory(path string) error {
	dir, err := os.Open(path)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
