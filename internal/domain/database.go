package domain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

// DatabaseLabel is on every Database's container, its value the
// Database's ID.
const DatabaseLabel = "pantalan.database"

// DatabaseContainerPrefix is followed by the Database ID in its container name.
const DatabaseContainerPrefix = "pantalan-db-"

// PgAdminLabel marks a Project's pgAdmin container; its value is the
// Project's ID.
const PgAdminLabel = "pantalan.pgadmin"

// PhpMyAdminLabel marks a Project's phpMyAdmin container; its value is
// the Project's ID.
const PhpMyAdminLabel = "pantalan.phpmyadmin"

// Engine is the server a Database runs.
type Engine string

const (
	EnginePostgreSQL Engine = "postgresql"
	EngineMariaDB    Engine = "mariadb"
	EngineRedis      Engine = "redis"
)

// DatabaseVersions are the versions Pantalan runs of each engine, oldest
// first: the official image's tags.
var DatabaseVersions = map[Engine][]string{
	EnginePostgreSQL: {"15", "16", "17", "18", "19"},
	EngineMariaDB:    {"10.11", "11.4", "11.8", "12.3", "13.1"},
	EngineRedis:      {"8.4", "8.6", "8.8", "8.10", "8.12"},
}

// Size is how much CPU and memory a Database may use and how many
// connections it accepts.
type Size string

const (
	SizeSmall   Size = "small"
	SizeMedium  Size = "medium"
	SizeLarge   Size = "large"
	SizeXLarge  Size = "xlarge"
	Size2XLarge Size = "2xlarge"
)

// NodeCapacity is the Node's CPUs and memory (bytes), which no
// Size or Limit may exceed, and the memory all Databases' Sizes and all
// Apps' memory Limits add up to, whatever their state: the Dashboard
// warns when that exceeds the Node's.
type NodeCapacity struct {
	CPUs            int   `json:"cpus"`
	Memory          int64 `json:"memory"`
	CommittedMemory int64 `json:"committed_memory"`
}

// SizeLimits are what a Size gives a Database.
type SizeLimits struct {
	CPUs        float64
	Memory      int64 // bytes
	Connections int
}

// DatabaseSizes are the Sizes, the same for every engine.
var DatabaseSizes = map[Size]SizeLimits{
	SizeSmall:   {CPUs: 0.5, Memory: 256 << 20, Connections: 30},
	SizeMedium:  {CPUs: 1, Memory: 512 << 20, Connections: 50},
	SizeLarge:   {CPUs: 1, Memory: 1 << 30, Connections: 100},
	SizeXLarge:  {CPUs: 2, Memory: 2 << 30, Connections: 150},
	Size2XLarge: {CPUs: 2, Memory: 4 << 30, Connections: 200},
}

// DatabaseState is where a Database stands.
type DatabaseState string

const (
	// DatabaseStarting: its container is starting, and the engine's
	// health check hasn't passed yet.
	DatabaseStarting DatabaseState = "starting"
	DatabaseRunning  DatabaseState = "running"
	// DatabaseStopped: the Admin stopped it, and it stays stopped until
	// they start it.
	DatabaseStopped DatabaseState = "stopped"
	DatabaseFailed  DatabaseState = "failed"
)

// DatabaseActivity is what Pantalan is doing to a Database beside its
// state; while it lasts, the other actions are refused.
type DatabaseActivity string

const (
	DatabaseBackingUp DatabaseActivity = "backing_up"
	DatabaseRestoring DatabaseActivity = "restoring"
)

// Database is a PostgreSQL, MariaDB or Redis server Pantalan runs for one Project, reached
// by the Project's Apps at its Internal name. Everything but its Size
// and its password is fixed once it exists.
type Database struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
	NodeID    string `json:"node_id"`
	Name      string `json:"name"`
	Engine    Engine `json:"engine"`
	Version   string `json:"version"`
	Size      Size   `json:"size"`
	// Username and DatabaseName are the user and database the engine
	// creates at its first start; a Redis Database has neither.
	Username     string `json:"username"`
	DatabaseName string `json:"database_name"`
	// Persistence is whether a Redis Database keeps its data across
	// restarts; nil for the other engines, which always do.
	Persistence *bool `json:"persistence,omitempty"`
	// Password is never written as JSON: only the connection endpoint
	// hands it out.
	Password string `json:"-"`
	// RootPassword is MariaDB's root password: Pantalan generates it and
	// never hands it out. Empty for the other engines.
	RootPassword string        `json:"-"`
	State        DatabaseState `json:"state"`
	// Error is why the Database failed, with the last lines of its
	// Database Log, while State is failed.
	Error string `json:"error,omitempty"`
	// RestoreError is why its last restore failed, with the last lines
	// of output and the "Before restore" Backup to get back with.
	RestoreError string               `json:"restore_error,omitempty"`
	RestoreFence DatabaseRestoreFence `json:"-"`
	// OutOfMemoryAt is when the kernel last killed something in its
	// container for running out of memory, until the Admin dismisses it
	// or changes the Size.
	OutOfMemoryAt *time.Time `json:"out_of_memory_at,omitempty"`
	// DailyBackups is whether it is backed up at 02:00 each day, and
	// KeepBackups how many of those scheduled Backups are kept.
	DailyBackups bool `json:"daily_backups"`
	KeepBackups  int  `json:"keep_backups"`
	// ScheduledBackupFailed is whether its last scheduled Backup failed.
	ScheduledBackupFailed bool `json:"scheduled_backup_failed,omitempty"`
	// Activity is what Pantalan is doing to it now, if anything.
	Activity  DatabaseActivity `json:"activity,omitempty"`
	CreatedAt time.Time        `json:"created_at"`
	// Ran is whether it has ever been running: until then its volume
	// holds no data worth keeping.
	Ran bool `json:"-"`
	// FirstStartPending distinguishes a Template's durable insert from a completed start attempt.
	FirstStartPending bool `json:"-"`
}

// How many scheduled Backups a Database keeps: DefaultKeepBackups unless
// the Admin picks another, from 1 to MaxKeepBackups.
const (
	DefaultKeepBackups = 7
	MaxKeepBackups     = 30
)

// CheckKeepBackups refuses a keep-last number out of range.
func CheckKeepBackups(n int) error {
	if n < 1 || n > MaxKeepBackups {
		return InvalidField("keep_backups", fmt.Sprintf("keep_backups must be from 1 to %d", MaxKeepBackups))
	}
	return nil
}

// identifier is what a username or database name may be for every
// engine: the images' entrypoints neither quote nor escape some of them.
var identifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// reservedNames are the usernames and database names an engine has
// already, or would mishandle.
var reservedNames = []string{"root", "postgres", "mysql", "healthcheck", "template0", "template1", "information_schema", "performance_schema", "sys"}

// Validate checks user-supplied fields, returning a *FieldError naming
// the first field that breaks a rule.
func (d Database) Validate() error {
	switch {
	case d.ProjectID == "":
		return InvalidField("project_id", "project_id is required")
	case strings.TrimSpace(d.Name) == "":
		return InvalidField("name", "name is required")
	case InternalName(d.Name) == "":
		return InvalidField("name", "name needs a letter or digit, to give the Database an Internal name")
	case len(InternalName(d.Name)) > 63:
		return InvalidField("name", fmt.Sprintf("name is too long: its Internal name %s has more than 63 characters", InternalName(d.Name)))
	case DatabaseVersions[d.Engine] == nil:
		return InvalidField("engine", fmt.Sprintf("unknown engine %q: use postgresql, mariadb or redis", d.Engine))
	case !slices.Contains(DatabaseVersions[d.Engine], d.Version):
		return InvalidField("version", fmt.Sprintf("version must be one of %s", strings.Join(DatabaseVersions[d.Engine], ", ")))
	}
	if err := CheckSize(d.Size); err != nil {
		return err
	}
	if err := d.checkEngineFields(); err != nil {
		return err
	}
	return CheckPassword(d.Password)
}

// checkEngineFields checks the fields only some engines have: a username
// and a database name, or Persistence for Redis.
func (d Database) checkEngineFields() error {
	if d.Engine == EngineRedis {
		switch {
		case d.Username != "":
			return InvalidField("username", "a Redis Database has no username")
		case d.DatabaseName != "":
			return InvalidField("database_name", "a Redis Database has no database name")
		case d.Persistence == nil:
			return InvalidField("persistence", "persistence is required for a Redis Database")
		}
		return nil
	}
	if d.Persistence != nil {
		return InvalidField("persistence", "only a Redis Database has persistence: the others always keep their data")
	}
	if err := checkIdentifier("username", d.Username); err != nil {
		return err
	}
	return checkIdentifier("database_name", d.DatabaseName)
}

// CheckSize refuses anything but the five Sizes.
func CheckSize(size Size) error {
	if _, ok := DatabaseSizes[size]; !ok {
		return InvalidField("size", fmt.Sprintf("unknown size %q: use small, medium, large, xlarge or 2xlarge", size))
	}
	return nil
}

// CheckPassword refuses a Database password that isn't letters and
// digits only, so it needs no escaping in a connection URL.
func CheckPassword(password string) error {
	if password == "" || strings.ContainsFunc(password, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9')
	}) {
		return InvalidField("password", "password must be letters and digits only, and not empty")
	}
	return nil
}

// checkIdentifier refuses a username or database name (field) the
// engines would mishandle or have reserved.
func checkIdentifier(field, name string) error {
	switch {
	case !identifier.MatchString(name) || len(name) > 63:
		return InvalidField(field, fmt.Sprintf("%s must start with a lowercase letter and have only lowercase letters, digits and _, at most 63 characters", field))
	case strings.HasPrefix(name, "pg_") || slices.Contains(reservedNames, name):
		return InvalidField(field, fmt.Sprintf("%s %s is reserved by the database engines; pick another", field, name))
	}
	return nil
}

// BackupKind is why a Backup was taken.
type BackupKind string

const (
	// BackupManual: the Admin asked for it. It stays until they delete it.
	BackupManual BackupKind = "manual"
	// BackupScheduled: the daily Backup. Local retention keeps the
	// Database's last KeepBackups done local ones.
	BackupScheduled BackupKind = "scheduled"
	// BackupBeforeRestore: taken just before a restore, to get back to.
	// It stays until the Admin deletes it.
	BackupBeforeRestore BackupKind = "before_restore"
)

// BackupState is where a Backup stands.
type BackupState string

const (
	BackupRunning BackupState = "running"
	// BackupDone: its file passed validation and is stored at its destination.
	BackupDone   BackupState = "done"
	BackupFailed BackupState = "failed"
)

// Backup is a copy of one Database's data taken at one moment, kept
// locally or in an S3-compatible bucket.
type Backup struct {
	ID         string      `json:"id"`
	DatabaseID string      `json:"database_id"`
	Kind       BackupKind  `json:"kind"`
	State      BackupState `json:"state"`
	// Size is how many bytes its file takes, once done.
	Size int64 `json:"size"`
	// Error is why it failed, with the last lines the engine's dump tool
	// wrote.
	Error        string    `json:"error,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	Bucket       string    `json:"bucket,omitempty"`
	Endpoint     string    `json:"endpoint,omitempty"`
	Region       string    `json:"region,omitempty"`
	ObjectKey    string    `json:"object_key,omitempty"`
	StagingPath  string    `json:"staging_path,omitempty"`
	CleanupError string    `json:"cleanup_error,omitempty"`
}
