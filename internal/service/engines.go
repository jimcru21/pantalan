package service

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
)

// engineSpec is everything Pantalan does differently for one engine. An
// engine it doesn't back up has none of the backup and restore fields.
type engineSpec struct {
	// scheme and port are what a connection URL names.
	scheme string
	port   int
	// builtInUser is whom a connection URL logs in as when the engine's
	// Databases have no username of their own.
	builtInUser string
	// rootPassword: the Database gets a root password Pantalan generates
	// and keeps, for the statements it runs inside the container.
	rootPassword bool
	// gzipped: the engine's dump is plain text, which Pantalan gzips into
	// the Backup's file, and gunzips to restore it.
	gzipped bool
	// backupExt is what a Backup's file name ends with.
	backupExt string
	// container fills in the image, its environment, the data mount, if
	// it keeps its data, and the Size's engine settings of db's container.
	container func(db domain.Database, spec *ContainerSpec)
	// healthCheck exits 0 inside the container once the engine accepts
	// connections. Over TCP, not the socket: during the first start a
	// temporary server answers on the socket only.
	healthCheck func(db domain.Database) []string
	// backup writes a dump of db's database to stdout, and validDump
	// checks one by its first and last bytes.
	backup    func(db domain.Database) []string
	validDump func(head, tail []byte) bool
	// restore loads a dump, fed on its stdin, into db's database.
	restore func(db domain.Database) []string
	// S3 restores validate the full staged dump before replacing target data.
	validateS3Dump func(context.Context, Runtime, domain.Database, *os.File) string
	restoreS3      func(domain.Database) []string
	// password gives db's user password.
	password func(db domain.Database, password string) []string
	// usage writes db's open connections, its own left out, and the bytes
	// its data takes, separated by blanks (see ParseDatabaseUsage).
	usage func(db domain.Database) []string
}

// engines are the engines' specs: one for each of domain.DatabaseVersions.
var engines = map[domain.Engine]engineSpec{
	domain.EnginePostgreSQL: postgres,
	domain.EngineMariaDB:    mariadb,
	domain.EngineRedis:      redis,
}

func engineOf(engine domain.Engine) engineSpec { return engines[engine] }

var postgres = engineSpec{
	scheme: "postgresql", port: 5432, backupExt: ".dump",
	container: func(db domain.Database, spec *ContainerSpec) {
		// From 18 the image keeps its data under a version's folder of
		// /var/lib/postgresql; before, a mount there loses the data on a
		// new container.
		mount := "/var/lib/postgresql/data"
		if major, _ := strconv.Atoi(db.Version); major >= 18 {
			mount = "/var/lib/postgresql"
		}
		for _, setting := range postgresSettings[db.Size] {
			spec.Args = append(spec.Args, "-c", setting)
		}
		spec.ShmSize = postgresShm[db.Size]
		spec.Image = "postgres:" + db.Version
		spec.Env = map[string]string{"POSTGRES_USER": db.Username, "POSTGRES_PASSWORD": db.Password, "POSTGRES_DB": db.DatabaseName}
		spec.Mounts = []Mount{{Volume: databaseContainerName(db.ID), Path: mount}}
	},
	healthCheck: func(db domain.Database) []string {
		return []string{"pg_isready", "-h", "127.0.0.1", "-U", db.Username, "-d", db.DatabaseName}
	},
	backup: func(db domain.Database) []string {
		return []string{"pg_dump", "--username=" + db.Username, "--dbname=" + db.DatabaseName, "--format=custom"}
	},
	validateS3Dump: validatePostgresS3Dump,
	restoreS3:      postgresS3RestoreCommand,
	// A custom-format archive starts with PGDMP.
	validDump: func(head, _ []byte) bool { return bytes.Equal(head, []byte("PGDMP")) },
	// pg_restore into a scratch database, which then replaces the real
	// one, so a failed restore leaves the data untouched.
	restore: func(db domain.Database) []string {
		scratch := restoreScratch
		if db.DatabaseName == scratch {
			scratch += "_2"
		}
		// $1 user, $2 database, $3 scratch: identifiers (domain.Validate),
		// so quoting them is enough.
		return []string{"sh", "-c", `set -e
user=$1
sql() { PGOPTIONS='-c client_min_messages=warning' psql --username="$user" --dbname=postgres --set=ON_ERROR_STOP=1 --quiet "$@"; }
sql -c "DROP DATABASE IF EXISTS \"$3\"" -c "CREATE DATABASE \"$3\""
if ! pg_restore --username="$user" --dbname="$3" --exit-on-error; then
	sql -c "DROP DATABASE \"$3\""
	exit 1
fi
sql -c "DROP DATABASE \"$2\" WITH (FORCE)" -c "ALTER DATABASE \"$3\" RENAME TO \"$2\""`,
			"sh", db.Username, db.DatabaseName, scratch}
	},
	// ALTER ROLE through local psql.
	password: func(db domain.Database, password string) []string {
		return []string{"psql", "--username=" + db.Username, "--dbname=" + db.DatabaseName, "--set=ON_ERROR_STOP=1",
			"--command=" + fmt.Sprintf(`ALTER ROLE "%s" PASSWORD '%s'`, db.Username, password)}
	},
	usage: func(db domain.Database) []string {
		return []string{"psql", "--username=" + db.Username, "--dbname=" + db.DatabaseName, "--no-psqlrc", "--tuples-only", "--no-align", "--field-separator= ",
			"--command=SELECT (SELECT count(*) FROM pg_stat_activity WHERE backend_type = 'client backend' AND pid <> pg_backend_pid()), " +
				"(SELECT sum(pg_database_size(oid)) FROM pg_database WHERE NOT datistemplate)"}
	},
}

var mariadb = engineSpec{
	scheme: "mysql", port: 3306, rootPassword: true, gzipped: true, backupExt: ".sql.gz",
	container: configureMariaDBContainer,
	// The image's own script, logging in as the healthcheck user it
	// creates.
	healthCheck: func(domain.Database) []string {
		return []string{"healthcheck.sh", "--connect", "--innodb_initialized"}
	},
	backup: func(db domain.Database) []string {
		return asMariaDBRoot(`mariadb-dump --user=root --single-transaction --routines --events --hex-blob --add-drop-database --databases "$1"`, db.DatabaseName)
	},
	validDump:      validMariaDBDump,
	validateS3Dump: validateMariaDBS3Dump,
	restoreS3:      mariaDBS3RestoreCommand,
	// The dump drops and recreates the database itself, over the live one.
	restore: func(domain.Database) []string { return asMariaDBRoot("mariadb --user=root") },
	// ALTER USER as root.
	password: func(db domain.Database, password string) []string {
		return asMariaDBRoot(`mariadb --user=root -e "$1"`, fmt.Sprintf("ALTER USER '%s'@'%%' IDENTIFIED BY '%s'", db.Username, password))
	},
	// Threads_connected counts this statement's own connection too.
	usage: func(domain.Database) []string {
		return asMariaDBRoot(`mariadb --user=root -NBe "$1"`, "SELECT (SELECT VARIABLE_VALUE - 1 FROM information_schema.GLOBAL_STATUS WHERE VARIABLE_NAME = 'THREADS_CONNECTED'), "+
			"(SELECT COALESCE(SUM(DATA_LENGTH + INDEX_LENGTH), 0) FROM information_schema.TABLES WHERE TABLE_SCHEMA NOT IN ('information_schema', 'performance_schema'))")
	},
}

func configureMariaDBContainer(db domain.Database, spec *ContainerSpec) {
	for _, setting := range mariadbSettings[db.Size] {
		spec.Args = append(spec.Args, "--"+setting)
	}
	spec.Image = "mariadb:" + db.Version
	// Root logs in only from inside the container, where Pantalan
	// runs its own statements; the image grants the user its one
	// database only.
	spec.Env = map[string]string{"MARIADB_USER": db.Username, "MARIADB_PASSWORD": db.Password, "MARIADB_DATABASE": db.DatabaseName,
		"MARIADB_ROOT_PASSWORD": db.RootPassword, "MARIADB_ROOT_HOST": "localhost"}
	spec.Mounts = []Mount{{Volume: databaseContainerName(db.ID), Path: "/var/lib/mysql"}}
}

// mariadb-dump's last line says the dump completed.
func validMariaDBDump(_, tail []byte) bool {
	lines := strings.Split(strings.TrimSpace(string(tail)), "\n")
	return strings.HasPrefix(lines[len(lines)-1], "-- Dump completed")
}

var redis = engineSpec{
	scheme: "redis", port: 6379, builtInUser: "default",
	container: func(db domain.Database, spec *ContainerSpec) {
		limits := domain.DatabaseSizes[db.Size]
		// No RDB snapshots either way: the append-only file is all it
		// writes, and with Persistence off it writes nothing.
		persistence := []string{"--maxmemory-policy", "allkeys-lru", "--appendonly", "no", "--save", ""}
		if *db.Persistence {
			persistence = []string{"--maxmemory-policy", "noeviction", "--appendonly", "yes", "--appendfsync", "everysec", "--save", ""}
			spec.Mounts = []Mount{{Volume: databaseContainerName(db.ID), Path: "/data"}}
		}
		spec.Image = "redis:" + db.Version
		spec.Args = append([]string{
			"--requirepass", db.Password,
			// Docker starts this container again after a Crash or a restart
			// of its Node, with the password above: one changed meanwhile is
			// in this file, which a pattern lets be missing.
			"--include", "/etc/pantalan-password*.conf",
			"--maxclients", strconv.Itoa(limits.Connections),
			// The rest of the Size's memory is for Redis's own overhead,
			// so the container isn't killed.
			"--maxmemory", fmt.Sprintf("%dmb", limits.Memory*3/4>>20),
		}, persistence...)
	},
	// redis-cli exits 0 even when Redis refuses it or is still loading its
	// data, so only the answer tells.
	healthCheck: func(db domain.Database) []string {
		return []string{"sh", "-c", `[ "$(REDISCLI_AUTH="$1" redis-cli ping)" = PONG ]`, "sh", db.Password}
	},
	// The data is what Redis uses beyond its use at startup:
	// used_memory_dataset leaves out most of what keys take, and 8.4
	// underflows it while empty. connected_clients counts this command's
	// own connection too.
	usage: func(db domain.Database) []string {
		return []string{"sh", "-c", `REDISCLI_AUTH="$1" redis-cli INFO clients memory | awk -F: '
/^connected_clients:/ { clients = $2 }
/^used_memory:/ { used = $2 }
/^used_memory_startup:/ { startup = $2 }
END { printf "%d %.0f\n", clients - 1, used - startup }'`, "sh", db.Password}
	},
	// CONFIG SET, then the file container includes: in place only once Redis
	// has the password.
	password: func(db domain.Database, password string) []string {
		return []string{"sh", "-c", `set -e
echo "requirepass $2" > /etc/pantalan-password.new
out=$(REDISCLI_AUTH="$1" redis-cli CONFIG SET requirepass "$2")
[ "$out" = OK ] || { echo "$out"; exit 1; }
mv /etc/pantalan-password.new /etc/pantalan-password.conf`, "sh", db.Password, password}
	},
}

// DatabaseUsageCommand is the command that writes db's open connections
// and data size inside its container, for ParseDatabaseUsage.
func DatabaseUsageCommand(db domain.Database) []string { return engineOf(db.Engine).usage(db) }

// ParseDatabaseUsage reads what DatabaseUsageCommand wrote: the open
// connections, then the bytes of data.
func ParseDatabaseUsage(output string) (connections, dataBytes uint64, err error) {
	fields := strings.Fields(output)
	if len(fields) == 2 {
		if connections, err = strconv.ParseUint(fields[0], 10, 64); err == nil {
			if dataBytes, err = strconv.ParseUint(fields[1], 10, 64); err == nil {
				return connections, dataBytes, nil
			}
		}
	}
	return 0, 0, fmt.Errorf("unexpected database usage output %q", output)
}

// asMariaDBRoot is the command that runs cmd as MariaDB's root, whose
// password the container has in its environment, so it is on no command
// line; args are cmd's $1 and on.
func asMariaDBRoot(cmd string, args ...string) []string {
	return append([]string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec ` + cmd, "sh"}, args...)
}

// generatePassword is a new password of 32 letters and digits, as the
// Dashboard generates them.
func generatePassword() string {
	const letters = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789"
	out := make([]byte, 0, 32)
	for buf := make([]byte, 1); len(out) < cap(out); {
		rand.Read(buf)
		// 248 is the largest multiple of 62 a byte holds: no letter is likelier.
		if buf[0] < 248 {
			out = append(out, letters[buf[0]%62])
		}
	}
	return string(out)
}
