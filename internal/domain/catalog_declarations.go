package domain

import (
	_ "embed"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The current (non-deprecated) SPDX IDs from spdx-license-ids 3.0.24 (CC0-1.0),
// as pinned by the upstream Template v1 validator.
//
//go:embed catalog-spdx-ids.txt
var catalogSPDXIDs string

var (
	catalogLicenses       = strings.Fields(catalogSPDXIDs)
	catalogCredentialName = regexp.MustCompile(`(?:^|_)(?:(?:PASSWORD|PASSWD|PASS|TOKEN|SECRET|APIKEY|PRIVATEKEY|CREDENTIALS?)(?:_|$)|KEY$)`)
	catalogConnectionName = regexp.MustCompile(`(?:^|_)(?:(?:DATABASE|DB|POSTGRES(?:QL)?|MARIADB|MYSQL|REDIS|MONGO(?:DB)?)_(?:URL|URI)|DSN|CONNECTION_STRING)(?:_|$)`)
)

// catalogFields reuses the already schema-checked JSON without decoding it again.
type catalogFields map[string]any

func (f catalogFields) text(key string) string {
	value, _ := f[key].(string)
	return value
}

func (f catalogFields) list(key string) []any {
	items, _ := f[key].([]any)
	return items
}

func catalogIndex(items []any, key string) map[string]catalogFields {
	index := make(map[string]catalogFields, len(items))
	for _, raw := range items {
		item := catalogFields(raw.(map[string]any))
		index[item.text(key)] = item
	}
	return index
}

func addCatalogName(seen map[string]bool, name string) bool {
	if seen[name] {
		return false
	}
	seen[name] = true
	return true
}

// The upstream catalog.mjs declaration checks complement the v1 JSON Schema.
// These checks never look up local resources, resolve operator inputs, or apply a Template.
func validCatalogDefinition(definition catalogFields) bool {
	icon := catalogFields(definition["icon"].(map[string]any))
	upstream := catalogFields(definition["upstream"].(map[string]any))
	if _, ok := slices.BinarySearch(catalogLicenses, icon.text("license")); !ok ||
		!catalogMetadataURL(upstream.text("repository")) || !catalogMetadataURL(upstream.text("documentation")) {
		return false
	}
	if capacity, ok := definition["capacity"].(map[string]any); ok && !catalogMetadataURL(catalogFields(capacity).text("source")) {
		return false
	}

	inputList := definition.list("inputs")
	inputs := catalogIndex(inputList, "name")
	if len(inputs) != len(inputList) {
		return false
	}
	for name, input := range inputs {
		kind := input.text("type")
		value, hasDefault := input["default"]
		if (kind == TemplateInputEnum) != (input["choices"] != nil) ||
			(hasDefault && (!validCatalogDefault(input, kind, value) || catalogURLHasCredentials(value))) {
			return false
		}
		if companion := input.text("requiredWith"); companion != "" {
			other := inputs[companion]
			if other == nil || name == companion || input["required"] == true || other["required"] == true || hasDefault || other["default"] != nil {
				return false
			}
		}
	}
	requiredInput := func(name, kind string) bool {
		input := inputs[name]
		return input["type"] == kind && input["required"] == true
	}
	if !requiredInput(definition.text("project"), TemplateInputProject) {
		return false
	}

	workloads, hostnames := map[string]bool{}, map[string]bool{}
	workload := func(item catalogFields) bool {
		return requiredInput(item.text("node"), TemplateInputAppNode) && addCatalogName(workloads, item.text("name"))
	}
	for _, raw := range definition.list("apps") {
		app := catalogFields(raw.(map[string]any))
		if !workload(app) || (app["displayName"] != nil && !requiredInput(app.text("displayName"), TemplateInputString)) {
			return false
		}
		volumes := app.list("volumes")
		if len(catalogIndex(volumes, "name")) != len(volumes) || len(catalogIndex(volumes, "mountPath")) != len(volumes) {
			return false
		}
		domainList := app.list("domains")
		domains := catalogIndex(domainList, "name")
		if len(domains) != len(domainList) || ((len(domains) != 0 || app["readiness"] != nil) && app["httpPort"] == nil) {
			return false
		}
		for _, domain := range domains {
			host := domain.text("hostname")
			if !requiredInput(host, TemplateInputHostname) || !addCatalogName(hostnames, host) {
				return false
			}
		}
		settingList := app.list("settings")
		settings := catalogIndex(settingList, "name")
		if len(settings) != len(settingList) {
			return false
		}
		for name, setting := range settings {
			if !validCatalogSetting(name, setting, inputs, domains) {
				return false
			}
		}
	}
	for _, raw := range definition.list("databases") {
		database := catalogFields(raw.(map[string]any))
		if !workload(database) || !requiredInput(database.text("passwordInput"), TemplateInputSecret) {
			return false
		}
	}
	return true
}

func validCatalogDefault(input catalogFields, kind string, value any) bool {
	switch kind {
	case TemplateInputEnum:
		return slices.Contains(input.list("choices"), value)
	case TemplateInputString:
		_, ok := value.(string)
		return ok
	case TemplateInputBoolean:
		_, ok := value.(bool)
		return ok
	case TemplateInputInteger, TemplateInputPort:
		number, ok := value.(json.Number)
		if !ok {
			return false
		}
		n, err := number.Float64() // The schema has already checked that the number is integral.
		if kind == TemplateInputPort {
			return err == nil && n >= 1 && n <= 65535
		}
		const maxSafeInteger = 1<<53 - 1
		return err == nil && n >= -maxSafeInteger && n <= maxSafeInteger
	}
	return false
}

func validCatalogSetting(name string, setting catalogFields, inputs, domains map[string]catalogFields) bool {
	source := setting.text("source")
	payload := map[string]string{"fixed": "value", "input": "input", "domain-https-origin": "domain", "local-random-argon2id-phc": "generation"}[source]
	for _, key := range [...]string{"value", "input", "domain", "generation"} {
		if (setting[key] != nil) != (key == payload) {
			return false
		}
	}
	connection := catalogConnectionName.MatchString(name)
	credential := catalogCredentialName.MatchString(name)
	secret := connection || credential
	switch source {
	case "fixed":
		return !secret && !catalogURLHasCredentials(setting["value"])
	case "input":
		kind := inputs[setting.text("input")].text("type")
		return kind != "" && kind != TemplateInputProject && kind != TemplateInputAppNode && (!secret || kind == TemplateInputSecret)
	case "domain-https-origin":
		return !secret && domains[setting.text("domain")]["scheme"] == TemplateSchemeHTTPS
	case "local-random-argon2id-phc":
		return credential && !connection
	}
	return false
}

func catalogURLHasCredentials(value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(text))
	return err == nil && parsed.IsAbs() && parsed.User != nil && parsed.User.String() != ""
}

func catalogMetadataURL(value string) bool {
	parsed, err := url.Parse(value)
	if err != nil || parsed.Hostname() == "" {
		return false
	}
	if port := strings.TrimLeft(parsed.Port(), "0"); port != "" {
		_, err = strconv.ParseUint(port, 10, 16)
		return err == nil
	}
	return true
}
