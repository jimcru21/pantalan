//go:build dev

package main

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/getsentry/sentry-go"
	sentryhttp "github.com/getsentry/sentry-go/http"
	sentryslog "github.com/getsentry/sentry-go/slog"
)

// Sentry is in dev builds only (-tags dev: make run and the dev stack's
// air); release binaries don't link it. Without SENTRY_DSN it sends nothing.

// startSentry adds Sentry beside logs; the returned func flushes it.
func startSentry(getenv func(string) string, logs slog.Handler) (slog.Handler, func()) {
	err := sentry.Init(sentry.ClientOptions{
		Dsn:              getenv("SENTRY_DSN"),
		Environment:      "development",
		EnableTracing:    true,
		TracesSampleRate: 1.0,
	})
	if err != nil {
		slog.New(logs).Error("not reporting to Sentry", "err", err)
		return logs, func() {}
	}
	return slog.NewMultiHandler(logs, sentryslog.Option{}.NewSentryHandler(context.Background())),
		func() { sentry.Flush(2 * time.Second) }
}

// instrument reports a handler's panics and traces its requests.
func instrument(h http.Handler) http.Handler {
	return sentryhttp.New(sentryhttp.Options{Repanic: true}).Handle(h)
}
