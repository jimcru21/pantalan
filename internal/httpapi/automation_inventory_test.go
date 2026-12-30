package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
)

func TestAutomationRouteInventory(t *testing.T) {
	data, err := os.ReadFile("../../docs/openapi-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	type security []map[string][]string
	var spec struct {
		Security security
		Paths    map[string]map[string]json.RawMessage
		Excludes map[string]struct {
			Classification string
			Reason         string
		} `json:"x-pantalan-exclusions"`
	}
	if err := json.Unmarshal(data, &spec); err != nil {
		t.Fatal(err)
	}

	classified := make(map[string]bool)
	for path, entries := range spec.Paths {
		for method, entry := range entries {
			switch method {
			case "get", "post", "put", "patch", "delete", "head", "options", "trace":
			default:
				continue
			}
			route := strings.ToUpper(method) + " " + path
			var op struct{ Security *security }
			if err := json.Unmarshal(entry, &op); err != nil {
				t.Fatalf("%s: %v", route, err)
			}
			auth := spec.Security
			if op.Security != nil {
				auth = *op.Security
			}
			admitsToken := false
			for _, alternative := range auth {
				if scopes, ok := alternative["AdminToken"]; ok && len(alternative) == 1 && len(scopes) == 0 {
					admitsToken = true
				}
			}
			if !admitsToken {
				t.Errorf("%s does not document standalone Admin Token authentication", route)
			}
			classified[route] = false
		}
	}
	if len(classified) == 0 {
		t.Fatal("Automation API must have at least one operation")
	}
	for route, exclusion := range spec.Excludes {
		if _, ok := classified[route]; ok {
			t.Errorf("%s is both supported and excluded", route)
		}
		if (exclusion.Classification != "dashboard-only" && exclusion.Classification != "unsupported") || strings.TrimSpace(exclusion.Reason) == "" {
			t.Errorf("%s must have an exclusion classification and reason", route)
		}
		classified[route] = false
	}

	fallback := http.NotFoundHandler()
	newHandler(Deps{NodeAgents: fallback, Dashboard: fallback}, func(pattern string) {
		_, path, _ := strings.Cut(pattern, " ")
		if path == "" {
			path = pattern
		}
		if path != "/api/v1" && !strings.HasPrefix(path, "/api/v1/") {
			return
		}
		if _, ok := classified[pattern]; !ok {
			t.Errorf("registered route has no classification: %s", pattern)
			return
		}
		classified[pattern] = true
	})
	for route, registered := range classified {
		if !registered {
			t.Errorf("classified route not registered: %s", route)
		}
	}
}
