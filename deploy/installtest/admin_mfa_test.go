//go:build installtest

package installtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pantalan/pantalan/internal/httpapi"
	"github.com/pantalan/pantalan/internal/testtotp"
)

// A fixture keeps its authenticator across repairs and Upgrades, like an Admin.
// A restored installation asks for enrollment again and replaces this entry.
var installerAuthenticators sync.Map // Node -> *installerAuthenticator

type installerAuthenticator struct {
	secret string
	step   time.Time
}

func (a *installerAuthenticator) code(t *testing.T) string {
	t.Helper()
	const period = 30 * time.Second
	step := time.Now().Truncate(period)
	if !step.After(a.step) {
		step = a.step.Add(period)
	}
	if delay := time.Until(step.Add(-period)); delay > 0 {
		time.Sleep(delay) // Wait until the next unused step enters the verification window.
	}
	a.step = step
	return testtotp.Code(t, a.secret, step)
}

func adminAuthPost(t *testing.T, client *http.Client, addr, path string, body any) *http.Response {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	origin := "https://" + addr
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, origin+"/api/v1/sessions"+path, bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", origin)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func authResponse[T any](t *testing.T, resp *http.Response, status int) T {
	t.Helper()
	defer resp.Body.Close()
	var result T
	if resp.StatusCode != status {
		t.Fatalf("%s: HTTP %d, want %d", resp.Request.URL.Path, resp.StatusCode, status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func authStatus(t *testing.T, resp *http.Response, status int) {
	t.Helper()
	resp.Body.Close()
	if resp.StatusCode != status {
		t.Fatalf("%s: HTTP %d, want %d", resp.Request.URL.Path, resp.StatusCode, status)
	}
}

func adminPending(t *testing.T, client *http.Client, addr, user, password string) *http.Response {
	t.Helper()
	return adminAuthPost(t, client, addr, "", httpapi.SignInRequest{Username: user, Password: password})
}

func installerSignIn(t *testing.T, n Node, client *http.Client, addr, user, password string) (*http.Cookie, []string) {
	t.Helper()
	res := adminPending(t, client, addr, user, password)
	var codes []string
	if res.StatusCode == http.StatusAccepted {
		if len(res.Cookies()) != 0 {
			t.Fatal("password alone issued a session")
		}
		pending := authResponse[httpapi.SignInResponse](t, res, http.StatusAccepted)
		if pending.Next == "enrollment" {
			code := sh(t, n, "pantalan admin enrollment-code")
			if os.Getenv("INSTALLTEST_ADMIN_BROWSER") == "1" || os.Getenv("INSTALLTEST_QUALIFICATION_BASELINE") != "" {
				return installerBrowserEnrollment(t, n, addr, user, password, code)
			}
			pending = authResponse[httpapi.SignInResponse](t, adminPending(t, client, addr, user, password), http.StatusAccepted)
			setup := authResponse[httpapi.AuthenticatorSetupResponse](t, adminAuthPost(t, client, addr,
				"/authorize", httpapi.SetupAuthorizationRequest{Challenge: pending.Challenge, Method: "enrollment", Code: code}), http.StatusOK)
			a := &installerAuthenticator{secret: setup.Secret}
			recover := authResponse[httpapi.RecoveryCodesResponse](t, adminAuthPost(t, client, addr,
				"/verify", httpapi.AuthenticatorVerificationRequest{Challenge: setup.Challenge, Code: a.code(t)}), http.StatusOK)
			authStatus(t, adminAuthPost(t, client, addr, "/confirm", httpapi.RecoveryCodesConfirmationRequest{Challenge: recover.Challenge, Saved: true}), http.StatusNoContent)
			codes = recover.Codes
			installerAuthenticators.Store(n, a)
			pending = authResponse[httpapi.SignInResponse](t, adminPending(t, client, addr, user, password), http.StatusAccepted)
		}
		value, ok := installerAuthenticators.Load(n)
		if pending.Next != "totp" || !ok {
			t.Fatalf("cannot complete two-factor sign-in: next = %q, enrolled by fixture = %t", pending.Next, ok)
		}
		res = adminAuthPost(t, client, addr, "/verify", httpapi.AuthenticatorVerificationRequest{
			Challenge: pending.Challenge, Code: value.(*installerAuthenticator).code(t),
		})
	}
	authStatus(t, res, http.StatusNoContent)
	for _, cookie := range res.Cookies() {
		if cookie.Secure && cookie.HttpOnly && strings.HasPrefix(cookie.Name, "__Host-") {
			return cookie, codes
		}
	}
	t.Fatal("sign-in did not issue a secure Dashboard session")
	return nil, nil
}

// signInForNodeCurl completes sign-in and gives node-local curl a secure cookie jar.
func signInForNodeCurl(t *testing.T, n Node, fingerprint, user, password, path string) {
	t.Helper()
	cookie := signIn(t, n, net.JoinHostPort(n.Addr(), "8443"), fingerprint, user, password)
	putRecoveryInput(t, n, path, fmt.Sprintf("127.0.0.1\tFALSE\t/\tTRUE\t0\t%s\t%s\n", cookie.Name, cookie.Value))
}

func installerBrowserEnrollment(t *testing.T, n Node, addr, user, password, code string) (*http.Cookie, []string) {
	t.Helper()
	root, err := repoRoot()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "e2e/installer-enrollment.mjs")
	cmd.Dir = filepath.Join(root, "web/app")
	cmd.Env = append(os.Environ(), "DEBUG=", "PWDEBUG=0", "NODE_DEBUG=")
	input, err := json.Marshal(map[string]string{
		"origin": "https://" + addr, "username": user, "password": password, "code": code,
	})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		// Only the driver's fixed stage text is safe to include in evidence.
		line := strings.TrimSpace(stderr.String())
		if !strings.HasPrefix(line, "Installed Dashboard enrollment failed while ") || strings.Contains(line, "\n") {
			line = "Check that Node.js and the locked Playwright Chromium are installed."
		}
		t.Fatalf("installed Dashboard enrollment: %v: %s", err, line)
	}
	var enrolled struct {
		Secret      string
		Step        int64
		Codes       []string
		Name, Value string
	}
	if json.Unmarshal(out, &enrolled) != nil || len(enrolled.Codes) != 10 ||
		len(enrolled.Secret) != 32 || enrolled.Step == 0 || !strings.HasPrefix(enrolled.Name, "__Host-") || enrolled.Value == "" {
		t.Fatal("installed Dashboard enrollment did not return valid fixture credentials")
	}
	installerAuthenticators.Store(n, &installerAuthenticator{
		secret: enrolled.Secret, step: time.Unix(enrolled.Step*30, 0),
	})
	t.Log("production Chromium completed installed Dashboard enrollment")
	return &http.Cookie{Name: enrolled.Name, Value: enrolled.Value, Secure: true, HttpOnly: true}, enrolled.Codes
}

func assertRestoredAdminReenrolls(t *testing.T, source, n Node, client *http.Client, addr, password string, oldCodes []string) *http.Cookie {
	t.Helper()
	pending := authResponse[httpapi.SignInResponse](t, adminPending(t, client, addr, "alice", password), http.StatusAccepted)
	if pending.Next != "enrollment" {
		t.Fatal("restored Admin did not require fresh enrollment")
	}
	if old, ok := installerAuthenticators.Load(source); ok {
		code := testtotp.Code(t, old.(*installerAuthenticator).secret, time.Now())
		authStatus(t, adminAuthPost(t, client, addr, "/verify", httpapi.AuthenticatorVerificationRequest{
			Challenge: pending.Challenge, Code: code,
		}), http.StatusConflict)
	}
	fresh, codes := installerSignIn(t, n, client, addr, "alice", password)
	if len(codes) != 10 {
		t.Fatal("restored Admin did not receive a new set of recovery codes")
	}
	if len(oldCodes) > 0 {
		// The snapshot was taken before the first code was spent. Neither it
		// nor an unspent code from that snapshot can authorize replacement.
		for _, code := range oldCodes[:2] {
			installerRecoveryCode(t, client, addr, password, code, http.StatusBadRequest)
		}
	}
	return fresh
}

func installerRecoveryCode(t *testing.T, client *http.Client, addr, password, code string, status int) {
	t.Helper()
	pending := authResponse[httpapi.SignInResponse](t, adminPending(t, client, addr, "alice", password), http.StatusAccepted)
	authStatus(t, adminAuthPost(t, client, addr, "/authorize", httpapi.SetupAuthorizationRequest{
		Challenge: pending.Challenge, Method: "recovery", Code: code,
	}), status)
}
