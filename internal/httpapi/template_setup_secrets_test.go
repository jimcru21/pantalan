package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/pantalan/pantalan/internal/domain"
	"golang.org/x/crypto/argon2"
)

func TestTemplateSetupRejectsInvalidPORTWithoutWritingOrDisclosingIt(t *testing.T) {
	s := setupSeam(t, catalogEntry)
	project, session := s.project(), withSession(s.signedIn())
	review := s.setupReview(project, session)
	list := "/api/v1/projects/" + project + "/template-setups"
	path := list + "/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	for _, secret := range []string{"not-a-port-credential", "0", "65536", ""} {
		body, err := json.Marshal(map[string]any{
			"identity": field(t, review, "identity"), "inputs": map[string]string{"app-node": domain.FirstNodeID},
			"extra_env": map[string][]domain.TemplateEnvEntry{"workbench": {{Name: "PORT", Value: secret}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, auth := range []option{session, withToken(adminToken)} {
			got := s.do(http.MethodPut, path, string(body), auth)
			if got.status != http.StatusBadRequest || field(t, got, "field") != "extra_env.workbench" ||
				(secret == "not-a-port-credential" && strings.Contains(got.body, secret)) {
				t.Fatalf("invalid PORT: status %d, want redacted field error", got.status)
			}
		}
	}
	for _, endpoint := range []string{list, "/api/v1/apps?project_id=" + project} {
		if got := s.get(endpoint, session); got.body != "[]\n" {
			t.Fatalf("rejected PORT wrote resources at %s", endpoint)
		}
	}
}

func TestTemplateSetupVaultwardenSettingsAndOneTimeRecovery(t *testing.T) {
	catalog, err := os.ReadFile("../../web/app/e2e/vaultwarden-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct{ Templates []json.RawMessage }
	if err := json.Unmarshal(catalog, &fixture); err != nil {
		t.Fatal(err)
	}
	s := setupSeam(t, string(fixture.Templates[0]))
	project, session := s.project(), withSession(s.signedIn())
	if got := s.do(http.MethodPost, catalogURL+"/refresh", "", session); got.status != http.StatusOK {
		t.Fatalf("refresh = %d %s", got.status, got.body)
	}
	base := "/api/v1/projects/" + project
	review := s.do(http.MethodPost, base+"/templates/vaultwarden/review", "", session)
	if review.status != http.StatusOK || strings.Contains(review.body, `"setup_blocker"`) {
		t.Fatalf("Vaultwarden is not offered for Setup: %d %s", review.status, review.body)
	}
	list := base + "/template-setups"
	path := list + "/6b920ad4-01de-4c52-90f2-2858a1b50c81"
	const smtpPassword = "throwaway-smtp-credential"
	const customSecret = "throwaway-extra-credential"
	inputs := map[string]string{
		"app-node": domain.FirstNodeID, "hostname": "Vault.Example.Test", "smtp-host": "smtp.example.test",
		"smtp-from": "vault@example.test", "smtp-username": "vault", "smtp-password": smtpPassword,
	}
	confirm := func(changes map[string]string, env string) response {
		t.Helper()
		values := maps.Clone(inputs)
		maps.Copy(values, changes)
		body, err := json.Marshal(map[string]any{"identity": field(t, review, "identity"), "inputs": values,
			"extra_env": map[string]json.RawMessage{"vaultwarden": json.RawMessage(env)}})
		if err != nil {
			t.Fatal(err)
		}
		return s.do(http.MethodPut, path, string(body), session)
	}
	redacted := func(got response, values ...string) {
		t.Helper()
		for _, v := range values {
			if v != "" && strings.Contains(got.body, v) {
				t.Fatal("response exposed a credential")
			}
		}
	}
	for _, tc := range []struct {
		changes    map[string]string
		env, field string
	}{
		{map[string]string{"smtp-from": ""}, `[]`, "inputs.smtp-from"},
		{map[string]string{"smtp-from": "Display <vault@example.test>"}, `[]`, "inputs.smtp-from"},
		{map[string]string{"smtp-host": "https://smtp.example.test"}, `[]`, "inputs.smtp-host"},
		{map[string]string{"undeclared": smtpPassword}, `[]`, "inputs"},
		{map[string]string{"smtp-security": "invalid"}, `[]`, "inputs.smtp-security"},
		{map[string]string{"smtp-port": "65536"}, `[]`, "inputs.smtp-port"},
		{map[string]string{"smtp-password": ""}, `[]`, "inputs.smtp-password"},
		{map[string]string{"smtp-username": ""}, `[]`, "inputs.smtp-username"},
		{nil, `[{"name":"DOMAIN","value":"` + customSecret + `"}]`, "extra_env.vaultwarden"},
		{nil, `[{"name":"ADMIN_TOKEN","value":"` + customSecret + `"}]`, "extra_env.vaultwarden"},
		{nil, `[{"name":"EXTRA","value":"one"},{"name":"EXTRA","value":"` + customSecret + `"}]`, "extra_env.vaultwarden"},
		{nil, `[{"name":"` + customSecret + ` invalid","value":"two"}]`, "extra_env.vaultwarden"},
		{nil, `[{"name":"EXTRA","value":"` + customSecret + `\nsecond"}]`, "extra_env.vaultwarden"},
	} {
		got := confirm(tc.changes, tc.env)
		redacted(got, smtpPassword, customSecret)
		if got.status != http.StatusBadRequest || field(t, got, "field") != tc.field {
			t.Errorf("invalid confirmation: want field %q, got %d %s", tc.field, got.status, got.body)
		}
	}
	malformed := s.do(http.MethodPut, path, `{"`+customSecret+`":"`+smtpPassword+`"}`, session)
	redacted(malformed, smtpPassword, customSecret)
	if malformed.status != http.StatusBadRequest {
		t.Fatalf("malformed confirmation = %d", malformed.status)
	}
	for _, endpoint := range []string{list, "/api/v1/apps?project_id=" + project} {
		if got := s.get(endpoint, session); got.body != "[]\n" {
			t.Fatalf("rejected confirmations created resources at %s", endpoint)
		}
	}
	const extras = `[{"name":"EXTRA","value":"ordinary"},{"name":"CUSTOM_SECRET","value":"` + customSecret + `"}]`
	accepted := confirm(nil, extras)
	redacted(accepted, smtpPassword, customSecret, "$argon2id$")
	if accepted.status != http.StatusAccepted || accepted.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("first confirmation = %d, cache policy %q", accepted.status, accepted.header.Get("Cache-Control"))
	}
	var reply struct {
		Recovery []struct{ App, Name, Value string }
	}
	if err := json.Unmarshal([]byte(accepted.body), &reply); err != nil || len(reply.Recovery) != 1 || reply.Recovery[0].App != "vaultwarden" || reply.Recovery[0].Name != "ADMIN_TOKEN" {
		t.Fatal("first confirmation did not deliver the one-time Vaultwarden credential")
	}
	recovery := reply.Recovery[0].Value
	if raw, err := base64.RawURLEncoding.DecodeString(recovery); err != nil || len(raw) != 32 {
		t.Fatal("recovery is not a token from 32 random bytes")
	}
	secrets := []string{smtpPassword, customSecret, recovery, "$argon2id$"}
	complete := s.waitForSetup(path, session, "complete")
	for _, secret := range secrets {
		assertSetupPlanCredential(t, s, path, secret, false)
	}
	app := setupAppProgress(t, complete, 1)[0]
	appPath := "/api/v1/apps/" + app.ID
	redacted(complete, secrets...)
	for range 2 {
		got := confirm(map[string]string{"smtp-password": "ignored-replay-value"}, `[]`)
		redacted(got, secrets...)
		if got.status != http.StatusAccepted || strings.Contains(got.body, `"recovery"`) || setupAppProgress(t, got, 1)[0].ID != app.ID {
			t.Fatal("confirmation replay disclosed recovery or changed the App")
		}
		s.restartWithReopenedStore()
	}
	s.runQueued()
	if got := s.get(appPath+"/deployments/"+app.DeploymentID, session); field(t, got, "status") != "live" {
		t.Fatalf("Vaultwarden Deployment did not go live: %d %s", got.status, got.body)
	}
	actual := s.runtime.envOf(s.liveContainer(app.ID))
	for key, want := range map[string]string{"DOMAIN": "https://vault.example.test", "SIGNUPS_ALLOWED": "false",
		"SMTP_HOST": "smtp.example.test", "SMTP_FROM": "vault@example.test", "SMTP_SECURITY": "starttls", "SMTP_PORT": "587",
		"SMTP_USERNAME": "vault", "SMTP_PASSWORD": smtpPassword, "EXTRA": "ordinary", "CUSTOM_SECRET": customSecret} {
		if actual[key] != want {
			t.Errorf("Vaultwarden received the wrong value for %s", key)
		}
	}
	assertSetupPHC(t, actual["ADMIN_TOKEN"], recovery)
	for _, endpoint := range []string{list, path, appPath, appPath + "/deployments", appPath + "/deployments/" + app.DeploymentID + "/log"} {
		got := s.get(endpoint, session)
		if got.status != http.StatusOK {
			t.Fatalf("ordinary status/log at %s = %d", endpoint, got.status)
		}
		redacted(got, secrets...)
	}
	const rotated = "ordinary-replacement-credential"
	editable := s.get(appPath+"/env", session)
	if editable.status != http.StatusOK || strings.Contains(editable.body, recovery) {
		t.Fatal("ordinary Env settings did not expose only the workload form")
	}
	env := field(t, editable, "env").(string)
	env = strings.Replace(env, "ADMIN_TOKEN="+actual["ADMIN_TOKEN"], "ADMIN_TOKEN="+rotated, 1)
	if got := s.do(http.MethodPut, appPath+"/env", envBody(t, env), session); got.status != http.StatusOK {
		t.Fatalf("ordinary Env rotation = %d", got.status)
	}
	if got := s.do(http.MethodPost, appPath+"/deployments", `{}`, session); got.status != http.StatusAccepted {
		t.Fatalf("queue rotated Deployment = %d", got.status)
	}
	s.runQueued()
	if s.runtime.envOf(s.liveContainer(app.ID))["ADMIN_TOKEN"] != rotated {
		t.Fatal("ordinary Deployment did not use the rotated credential")
	}
	if mount := s.volumeAt(app.ID, "/data"); mount != "pantalan-"+app.ID+"-volume-"+app.Volumes[0].ID {
		t.Fatal("credential rotation did not retain the Setup's Volume")
	}
}

func assertSetupPHC(t *testing.T, workload, recovery string) {
	t.Helper()
	parts := strings.Split(workload, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v=19" {
		t.Fatal("the App did not receive an Argon2id PHC hash")
	}
	var m, iterations uint32
	var p uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &m, &iterations, &p); err != nil || m > 256*1024 || iterations > 10 || p > 8 || m == 0 || iterations == 0 || p == 0 {
		t.Fatal("invalid Argon2id parameters")
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 16 {
		t.Fatal("invalid Argon2id salt")
	}
	key := argon2.IDKey([]byte(recovery), salt, iterations, m, p, 32)
	if base64.RawStdEncoding.EncodeToString(key) != parts[5] {
		t.Fatal("workload hash does not verify the one-time recovery token")
	}
}
