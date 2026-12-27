package service

import (
	"bufio"
	"compress/gzip"
	"context"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
)

const s3BackupReadFailed = "Could not read the downloaded Backup. Download the S3 object again."

func validateS3DatabaseDump(ctx context.Context, rt Runtime, db domain.Database, file *os.File) (reason string) {
	validate := engineOf(db.Engine).validateS3Dump
	if validate == nil {
		return "S3 restore supports PostgreSQL and MariaDB Backups only."
	}
	pos, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return s3BackupReadFailed
	}
	defer func() {
		if _, err := file.Seek(pos, io.SeekStart); err != nil {
			reason = s3BackupReadFailed
		}
	}()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return s3BackupReadFailed
	}
	return validate(ctx, rt, db, file)
}

func validatePostgresS3Dump(ctx context.Context, rt Runtime, db domain.Database, file *os.File) string {
	var head [5]byte
	if _, err := file.ReadAt(head[:], 0); err != nil || string(head[:]) != "PGDMP" {
		return "The S3 object is not a PostgreSQL custom-format Backup. Select a PostgreSQL Backup from Pantalan."
	}
	code, _, err := rt.ExecStream(ctx, databaseContainerName(db.ID), []string{
		"pg_restore", "--exit-on-error", "--file=/dev/null",
	}, file, io.Discard)
	if code != 0 || err != nil || ctx.Err() != nil {
		return "The PostgreSQL Backup is incomplete, invalid, or incompatible. Check that the S3 object is intact and the target PostgreSQL version supports it."
	}
	return ""
}

func validateMariaDBS3Dump(ctx context.Context, rt Runtime, db domain.Database, file *os.File) string {
	const invalid = "The S3 object is not a complete MariaDB gzip Backup. Select an intact MariaDB Backup from Pantalan."
	compressed := bufio.NewReader(file)
	dump, err := gzip.NewReader(compressed)
	if err != nil {
		return invalid
	}
	defer dump.Close()
	dump.Multistream(false)
	edges := &dumpEdges{}
	header := bufio.NewReader(io.TeeReader(dump, edges))
	foundFormat, foundDatabase := false, false
	// Pantalan's mariadb-dump emits the database boundary before any table data.
	for lines := 0; ; lines++ {
		if lines == 100 {
			return invalid
		}
		line, err := header.ReadSlice('\n')
		if err != nil {
			return invalid
		}
		text := strings.TrimSpace(string(line))
		switch {
		case strings.HasPrefix(text, "-- MariaDB dump "):
			foundFormat = true
		case strings.HasPrefix(text, "-- Current Database: "):
			if text != "-- Current Database: `"+db.DatabaseName+"`" {
				return "The MariaDB Backup names a different Database. Select a Backup with the same database name as the target."
			}
			foundDatabase = true
		case strings.HasPrefix(text, "USE "):
			if !foundFormat || !foundDatabase || text != "USE `"+db.DatabaseName+"`;" {
				return invalid
			}
		}
		if strings.HasPrefix(text, "USE ") {
			break
		}
	}
	if _, err := io.Copy(edges, dump); err != nil || !validMariaDBDump(edges.head, edges.tail) {
		return invalid
	}
	if _, err := compressed.Peek(1); err != io.EOF {
		return invalid
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return s3BackupReadFailed
	}
	if err := dump.Reset(file); err != nil {
		return invalid
	}
	return preflightMariaDBDump(ctx, rt, db, dump)
}

func preflightMariaDBDump(ctx context.Context, rt Runtime, db domain.Database, dump io.Reader) (reason string) {
	const label = "pantalan.restore-check"
	const unavailable = "Could not start an isolated MariaDB Backup check. Check the target Node's health and available resources, then retry."
	imageID, err := rt.ContainerImageID(ctx, databaseContainerName(db.ID))
	if err != nil || !fullLocalImageID.MatchString(imageID) {
		return "Could not identify the running MariaDB image for the Backup check. Check that the target Database is running, then retry."
	}
	name := "pantalan-restore-check-" + strings.ToLower(generatePassword())
	sentinel := "pantalan_check_" + strings.ToLower(generatePassword())
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if err := rt.RemoveLabelled(cleanup, label, name); err != nil && reason == "" {
			reason = "Could not clean up the isolated MariaDB Backup check. Check the target Node before retrying."
		}
	}()
	limits := domain.DatabaseSizes[db.Size]
	spec := ContainerSpec{
		Name: name, Network: "none", AutoRemove: true, Labels: map[string]string{label: name},
		CPUs: limits.CPUs, Memory: limits.Memory,
	}
	configureMariaDBContainer(db, &spec)
	spec.Image = imageID
	// No live mounts, user credentials or application network are present in the checker.
	spec.Mounts = nil
	spec.Env = map[string]string{
		"MARIADB_ROOT_PASSWORD": generatePassword(), "MARIADB_ROOT_HOST": "localhost", "MARIADB_DATABASE": db.DatabaseName,
	}
	// Leave time for the restore deadline, but eventually remove the checker even if Pantalan dies.
	spec.Entrypoint = "timeout"
	spec.Args = append([]string{"--kill-after=15s", "65m", "docker-entrypoint.sh", "mariadbd", "--skip-networking", "--event-scheduler=OFF"}, spec.Args...)
	checker, err := rt.Start(ctx, spec)
	if err != nil {
		return unavailable
	}
	code, _, err := rt.Exec(ctx, checker.ID, asMariaDBRoot(`sh -ec '
for i in $(seq 1 60); do
	for pid in $(cat /proc/1/task/1/children); do
		if [ "$(cat "/proc/$pid/comm" 2>/dev/null)" = mariadbd ] && mariadb --user=root -e "SELECT 1" >/dev/null 2>&1; then
			exit 0
		fi
	done
	sleep 1
done
exit 1'`))
	if err != nil || code != 0 {
		return unavailable
	}
	// A full Backup replaces the schema, not just the objects mentioned in the SQL.
	code, _, err = rt.Exec(ctx, checker.ID, asMariaDBRoot(`mariadb --user=root --database="$1" -e "CREATE TABLE $2 (marker INT)"`, db.DatabaseName, sentinel))
	if err != nil || code != 0 {
		return unavailable
	}
	code, _, err = rt.ExecStream(ctx, checker.ID, mariaDBS3RestoreCommand(db), dump, io.Discard)
	if err != nil || code != 0 || ctx.Err() != nil {
		return "MariaDB could not load the Backup in isolation. Check that it is intact and compatible with the target MariaDB version."
	}
	code, schemas, err := rt.Exec(ctx, checker.ID, asMariaDBRoot(`mariadb --user=root --batch --skip-column-names -e "SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME NOT IN ('information_schema', 'performance_schema', 'mysql', 'sys')"`))
	if err != nil || code != 0 || strings.TrimSpace(schemas) != db.DatabaseName {
		return "The MariaDB Backup must restore only the target's database name. Select a matching single-Database Backup from Pantalan."
	}
	code, marker, err := rt.Exec(ctx, checker.ID, asMariaDBRoot(`mariadb --user=root --batch --skip-column-names -e "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA='$1' AND TABLE_NAME='$2'"`, db.DatabaseName, sentinel))
	if err != nil || code != 0 {
		return "Could not verify that the MariaDB Backup replaces the target schema. Check the target Node, then retry."
	}
	if strings.TrimSpace(marker) != "0" {
		return "The MariaDB Backup does not replace the target schema. Select a complete MariaDB Backup from Pantalan."
	}
	return ""
}

func s3DatabaseRestoreCommand(db domain.Database) []string {
	if restore := engineOf(db.Engine).restoreS3; restore != nil {
		return restore(db)
	}
	return nil
}

func mariaDBS3RestoreCommand(domain.Database) []string {
	return asMariaDBRoot("mariadb --user=root --binary-mode --local-infile=0 --skip-reconnect")
}

const s3PostgresCleanupExitCode = 42

var s3PostgresPreviousName = regexp.MustCompile(`^pantalan_old_[a-z0-9]{32}\n$`)

func s3PostgresPreviousDatabase(stderr string) (string, bool) {
	if !s3PostgresPreviousName.MatchString(stderr) {
		return "", false
	}
	return strings.TrimSuffix(stderr, "\n"), true
}

func postgresS3RestoreCommand(db domain.Database) []string {
	tag := strings.ToLower(generatePassword())
	return []string{"sh", "-ec", `
user=$1
target=$2
scratch=$3
previous=$4
exec 3>&2 2>&1
sql() { PGOPTIONS='-c client_min_messages=warning' psql --no-psqlrc --username="$user" --dbname=template1 --set=ON_ERROR_STOP=1 --quiet "$@"; }
sql -c "CREATE DATABASE \"$scratch\" TEMPLATE template0"
trap 'sql -c "DROP DATABASE IF EXISTS \"$scratch\" WITH (FORCE)"' EXIT
pg_restore --username="$user" --dbname="$scratch" --exit-on-error --no-owner --no-privileges
sql -c "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname='$target'"
sql --single-transaction \
	-c "ALTER DATABASE \"$target\" RENAME TO \"$previous\"" \
	-c "ALTER DATABASE \"$scratch\" RENAME TO \"$target\""
trap - EXIT
if ! sql -c "DROP DATABASE \"$previous\" WITH (FORCE)"; then
	printf '%s\n' "$previous" >&3
	exit "$5"
fi
`, "sh", db.Username, db.DatabaseName, "pantalan_new_" + tag, "pantalan_old_" + tag, strconv.Itoa(s3PostgresCleanupExitCode)}
}
