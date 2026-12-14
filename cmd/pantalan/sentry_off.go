//go:build !dev

package main

import (
	"log/slog"
	"net/http"
)

// Release builds have no Sentry: see sentry_dev.go.

func startSentry(_ func(string) string, logs slog.Handler) (slog.Handler, func()) {
	return logs, func() {}
}

func instrument(h http.Handler) http.Handler { return h }
