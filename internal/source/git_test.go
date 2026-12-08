package source

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/execx"
)

const token = "ghs_secretinstallationtoken"

func TestAFailedFetchWithATokenDoesNotPrintIt(t *testing.T) {
	// GIT_TRACE makes git print every command it runs, so a token on any
	// command line would show in the error.
	t.Setenv("GIT_TRACE", "1")
	dir := t.TempDir()

	_, err := Git{}.Fetch(t.Context(), filepath.Join(t.TempDir(), "no-such-repo"), "main", dir, token)

	if err == nil {
		t.Fatal("fetching a repo that does not exist succeeded")
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	for _, leak := range []string{token, basic} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("the error shows the token: %v", err)
		}
	}
	config, readErr := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if readErr != nil {
		t.Fatal(readErr)
	}
	if strings.Contains(string(config), basic) {
		t.Errorf(".git/config holds the token:\n%s", config)
	}
}

func TestTheTokenReachesGitAsAnExtraHeaderForGitHub(t *testing.T) {
	got, err := execx.Output(git(t.Context(), token, "config", "--get", "http.https://github.com/.extraHeader"))
	if err != nil {
		t.Fatal(err)
	}

	want := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token))
	if got != want {
		t.Errorf("extraHeader = %q, want %q", got, want)
	}
}
