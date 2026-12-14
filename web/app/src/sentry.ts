// Sentry, on the dev server only: main.tsx imports this behind
// import.meta.env.DEV, so the production bundle leaves it out. It sends
// nothing unless VITE_SENTRY_DSN is set (the repository root's .env).
import * as Sentry from "@sentry/react";

Sentry.init({
  dsn: import.meta.env.VITE_SENTRY_DSN,
  environment: "development",
  integrations: [Sentry.browserTracingIntegration(), Sentry.replayIntegration()],
  tracesSampleRate: 1.0,
  // Trace headers on the API only, so a trace runs on into the server's.
  tracePropagationTargets: [/^\/api\//],
  replaysSessionSampleRate: 0.1,
  replaysOnErrorSampleRate: 1.0,
});
