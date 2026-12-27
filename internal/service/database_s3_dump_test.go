package service

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestPostgresS3RestoreReportsPreviousDatabaseCleanupFailure(t *testing.T) {
	bin := t.TempDir()
	for name, script := range map[string]string{
		"pg_restore": "#!/bin/sh\nexit 0\n",
		"psql": `#!/bin/sh
for arg do
	case "$arg" in
	'DROP DATABASE "pantalan_old_'*) echo 'cleanup details' >&2; exit 1 ;;
	esac
done
`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	args := s3DatabaseRestoreCommand(domain.Database{Engine: domain.EnginePostgreSQL, Username: "owner", DatabaseName: "target"})
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	_, err := cmd.Output()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != s3PostgresCleanupExitCode {
		t.Fatalf("expected the post-swap cleanup exit code, got %v", err)
	}
	name, ok := s3PostgresPreviousDatabase(string(exit.Stderr))
	if !ok || name != args[7] {
		t.Fatalf("cleanup report %q did not identify renamed database %q", exit.Stderr, args[7])
	}
	if _, ok := s3PostgresPreviousDatabase("unexpected stderr\n" + string(exit.Stderr)); ok {
		t.Fatal("accepted stderr outside the machine report")
	}
}
