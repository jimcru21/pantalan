package service

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/mail"
	"slices"
	"strconv"
	"strings"

	"github.com/pantalan/pantalan/internal/domain"
	"golang.org/x/crypto/argon2"
)

type setupInput struct {
	Name, Type, RequiredWith string
	Required                 bool
	Default                  json.RawMessage
	Choices                  []string
}

type setupSetting struct {
	Name, Source, Input, Domain string
	Value                       json.RawMessage
}

func scalarEnv(raw json.RawMessage) string {
	if raw[0] == '"' {
		var value string
		_ = json.Unmarshal(raw, &value) // Already checked by Catalog validation.
		return value
	}
	return string(raw)
}

func (d setupDeclaration) resolveInputs(supplied map[string]string) (map[string]string, error) {
	values := make(map[string]string, len(d.inputs))
	known := 0
	for _, input := range d.inputs {
		value, ok := supplied[input.Name]
		if ok {
			known++
		} else if input.Default != nil {
			value = scalarEnv(input.Default)
			if input.Type == "integer" || input.Type == "port" {
				// Catalog validation limits these defaults to safe integral JSON numbers.
				n, _ := strconv.ParseFloat(value, 64)
				value = strconv.FormatFloat(n, 'f', 0, 64)
			}
		}
		switch input.Type {
		case "string":
			if strings.TrimSpace(value) == "" {
				value = ""
			}
		case "secret":
		default:
			value = strings.TrimSpace(value)
		}
		if input.Type == "hostname" {
			value = strings.ToLower(value)
		}
		values[input.Name] = value
	}
	if known != len(supplied) {
		return nil, domain.InvalidField("inputs", "Use only the inputs from this Template review.")
	}
	for _, input := range d.inputs {
		// App and Database planning validate placement using their ordinary rules.
		if input.Type == "app-node" {
			continue
		}
		value := values[input.Name]
		field := "inputs." + input.Name
		if len(d.apps) == 1 && len(d.databases) == 0 && input.Name == d.apps[0].displayName {
			field = "name"
		}
		if value == "" {
			if input.Required || values[input.RequiredWith] != "" {
				return nil, domain.InvalidField(field, "Enter a value for this required input.")
			}
			continue
		}
		if strings.ContainsAny(value, "\x00\r\n") {
			return nil, domain.InvalidField(field, "Use a single line without NUL characters.")
		}
		switch input.Type {
		case "hostname":
			if err := domain.ValidateHostname(value); err != nil {
				return nil, setupDomainField(field, err)
			}
		case "email":
			if address, err := mail.ParseAddress(value); err != nil || address.Address != value {
				return nil, domain.InvalidField(field, "Enter an email address without a display name.")
			}
		case "enum":
			if !slices.Contains(input.Choices, value) {
				return nil, domain.InvalidField(field, "Choose one of the declared options.")
			}
		case "boolean":
			if value != "true" && value != "false" {
				return nil, domain.InvalidField(field, "Choose Yes or No.")
			}
		case "integer":
			const maxSafe = 1<<53 - 1
			if n, err := strconv.ParseInt(value, 10, 54); err != nil || n < -maxSafe {
				return nil, domain.InvalidField(field, "Enter a whole number in the supported range.")
			}
		case "port":
			if n, err := strconv.ParseUint(value, 10, 16); err != nil || n == 0 {
				return nil, domain.InvalidField(field, "Enter a port from 1 to 65535.")
			}
		}
	}
	return values, nil
}

func (a setupAppDeclaration) resolveEnv(inputs map[string]string, extra []domain.TemplateEnvEntry) (map[string]string, error) {
	if len(a.settings)+len(extra) == 0 {
		return nil, nil
	}
	env := make(map[string]string, len(a.settings)+len(extra))
	owned := make(map[string]bool, len(a.settings))
	for _, setting := range a.settings {
		owned[setting.Name] = true
		switch setting.Source {
		case "fixed":
			env[setting.Name] = scalarEnv(setting.Value)
		case "input":
			if value := inputs[setting.Input]; value != "" {
				env[setting.Name] = value
			}
		case "domain-https-origin":
			for _, d := range a.domains {
				if d.Name == setting.Domain {
					env[setting.Name] = "https://" + inputs[d.Hostname]
					break
				}
			}
		}
	}
	field := "extra_env." + a.app.Name
	for _, entry := range extra {
		if owned[entry.Name] {
			return nil, domain.InvalidField(field, "A Template setting already uses this name. Change it through its declared input.")
		}
		if _, duplicate := env[entry.Name]; duplicate {
			return nil, domain.InvalidField(field, "Use each Env var name only once per App.")
		}
		env[entry.Name] = entry.Value
	}
	if domain.ValidateEnv(env) != nil {
		return nil, domain.InvalidField(field, "Use valid Env var names and single-line values.")
	}
	for name, value := range env {
		if strings.ContainsRune(name, 0) || strings.ContainsRune(value, 0) {
			return nil, domain.InvalidField(field, "Env vars cannot contain NUL characters.")
		}
	}
	return env, nil
}

func generateSetupCredential() (value, hash string) {
	var randomBytes [32]byte
	var salt [16]byte
	rand.Read(randomBytes[:])
	rand.Read(salt[:])
	value = base64.RawURLEncoding.EncodeToString(randomBytes[:])
	// OWASP's Argon2id profile; Vaultwarden reads the parameters from the PHC string.
	const memory, iterations, parallelism = 19 * 1024, 2, 1
	key := argon2.IDKey([]byte(value), salt[:], iterations, memory, parallelism, 32)
	hash = fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, memory, iterations, parallelism,
		base64.RawStdEncoding.EncodeToString(salt[:]), base64.RawStdEncoding.EncodeToString(key))
	return value, hash
}
