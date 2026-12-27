package health_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/pantalan/pantalan/internal/domain"
	"github.com/pantalan/pantalan/internal/health"
	"github.com/pantalan/pantalan/internal/service"
)

func TestReadinessRequiresDirectSuccess(t *testing.T) {
	for _, tc := range []struct {
		name, path string
		status     int
		wantError  string
	}{
		{"readiness", "/ready", 204, ""},
		{"explicit root", "/", 200, ""},
		{"readiness redirect", "/ready", 302, "status 302"},
		{"root redirect", "/", 302, "status 302"},
		{"readiness client error", "/ready", 404, "status 404"},
		{"readiness server error", "/ready", 503, "status 503"},
		{"root client error", "/", 404, "status 404"},
		{"root server error", "/", 503, "status 503"},
		{"ordinary redirect", "", 302, ""},
		{"ordinary client error", "", 404, ""},
		{"ordinary server error", "", 503, "status 503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				firstPath := tc.path
				if firstPath == "" {
					firstPath = "/"
				}
				h := health.NewHTTP(nil)
				h.Client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet {
						t.Fatalf("method %s, want GET", r.Method)
					}
					switch r.URL.Path {
					case firstPath:
						res := response(tc.status)
						res.Header.Set("Location", "/redirected")
						return res, nil
					case "/redirected":
						if tc.path != "" {
							t.Fatal("explicit path followed a redirect")
						}
						return response(200), nil
					default:
						t.Fatalf("unexpected probe path %s", r.URL.Path)
						return nil, nil
					}
				})
				err := h.Wait(t.Context(), service.HTTPProbe{Upstream: "127.0.0.1:8080", Policy: domain.HTTPHealthCheck{Path: tc.path, TimeoutSeconds: 1}})
				if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError) || strings.Contains(err.Error(), "private response body")) {
					t.Fatalf("probe error = %v, want %q", err, tc.wantError)
				}
			})
		})
	}
}

func TestReadinessBudgetAndContainerObservation(t *testing.T) {
	for _, tc := range []struct {
		name         string
		grace, ready int
		exit, stall  int // negative stall stalls only the first request
		elapsed      time.Duration
		wantError    string
	}{
		{name: "ready during grace", grace: 30, ready: 3, elapsed: 3 * time.Second},
		{name: "ready after grace", grace: 30, ready: 75, elapsed: 75 * time.Second},
		{name: "persistent failure", grace: 30, elapsed: 90 * time.Second, wantError: "status 503"},
		{name: "zero grace", elapsed: 60 * time.Second, wantError: "status 503"},
		{name: "stalled request capped at five seconds", stall: -1, ready: 3, elapsed: 5 * time.Second},
		{name: "stalled request capped by remaining budget", grace: 30, stall: 89, elapsed: 90 * time.Second, wantError: "deadline exceeded"},
		{name: "exit observed during stalled request", grace: 30, stall: 1, exit: 2, elapsed: 2 * time.Second, wantError: "container exited"},
		{name: "restart observed during grace", grace: 30, exit: 3, ready: 3, elapsed: 3 * time.Second, wantError: "container restarted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				h := health.NewHTTP(func(_ context.Context, id string) error {
					if id != "replacement" {
						t.Errorf("observing %q, want replacement", id)
					}
					if tc.exit != 0 && time.Since(start) >= time.Duration(tc.exit)*time.Second {
						return errors.New(tc.wantError)
					}
					return nil
				})
				h.Client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
					elapsed := time.Since(start)
					if tc.stall == -1 && elapsed == 0 || tc.stall > 0 && elapsed >= time.Duration(tc.stall)*time.Second {
						<-r.Context().Done()
						return nil, r.Context().Err()
					}
					if tc.ready != 0 && elapsed >= time.Duration(tc.ready)*time.Second {
						return response(200), nil
					}
					return response(503), nil
				})
				err := h.Wait(t.Context(), service.HTTPProbe{Upstream: "127.0.0.1:8080", ContainerID: "replacement", Policy: domain.HTTPHealthCheck{Path: "/ready", GraceSeconds: tc.grace}})
				if elapsed := time.Since(start); elapsed != tc.elapsed {
					t.Errorf("elapsed %s, want %s", elapsed, tc.elapsed)
				}
				if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
					t.Fatalf("probe error = %v, want %q", err, tc.wantError)
				}
			})
		})
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func response(code int) *http.Response {
	return &http.Response{StatusCode: code, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("private response body"))}
}
