package service

import (
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
)

func TestRestoreFenceNeedsMariaDBInputThroughEOF(t *testing.T) {
	var dump bytes.Buffer
	writer := gzip.NewWriter(&dump)
	sql := "CREATE TABLE t (v int);"
	_, _ = io.WriteString(writer, sql)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&dump)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	in := &restoreInput{Reader: gz}
	b := make([]byte, len(sql))
	if _, err := io.ReadFull(in, b); err != nil || string(b) != sql || in.eof {
		t.Fatalf("final bytes had not yet been accepted: read %q, err %v, eof %t", b, err, in.eof)
	}
	if _, err := in.Read(b); err != io.EOF || !in.eof {
		t.Fatalf("consumed input did not confirm EOF: %v, %t", err, in.eof)
	}
}

func TestRestoreFenceRecoveredSuccessDependsOnEngine(t *testing.T) {
	for _, tt := range []struct {
		engine domain.Engine
		status string
		want   bool
	}{
		{domain.EnginePostgreSQL, "finished:0", true},
		{domain.EnginePostgreSQL, "finished:42", true},
		{domain.EnginePostgreSQL, "finished:1", false},
		{domain.EngineMariaDB, "finished:0", false},
	} {
		if _, ok := recoveredRestoreResult(tt.engine, tt.status); ok != tt.want {
			t.Errorf("%s %s confirmed = %t, want %t", tt.engine, tt.status, ok, tt.want)
		}
	}
}

func TestRestoreFenceCancelsDelayedDispatcher(t *testing.T) {
	dir := t.TempDir()
	run := func(script string, args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), "sh", append([]string{"-c", strings.Replace(script, "/dev/shm", dir, 1), "restore-test", "op"}, args...)...)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run(restoreArm); err != nil {
		t.Fatalf("arm: %q, %v", out, err)
	}
	if out, err := run(restoreProbe); err != nil || out != "cancelled" {
		t.Fatalf("cancel: %q, %v", out, err)
	}
	target := filepath.Join(dir, "replacement")
	if out, err := run(restoreRun, "touch", target); err == nil {
		t.Fatalf("cancelled dispatcher succeeded: %q", out)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("cancelled dispatch touched its target: %v", err)
	}
	if out, err := run(restoreProbe); err != nil || out != "cancelled" {
		t.Fatalf("probe after delayed dispatch: %q, %v", out, err)
	}
}
