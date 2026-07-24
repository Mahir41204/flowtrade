// Generic client-side error reporter for React error boundaries.
//
// This intentionally has no third-party dependency. It logs to the console
// in every environment so errors are never silently swallowed, and exposes
// a single seam (`reportError`) where a real error-tracking service (Sentry,
// Bugsnag, an internal endpoint, etc.) can be wired in later without having
// to touch every call site.
type ErrorReportContext = Record<string, unknown>;

export function reportError(error: unknown, context: ErrorReportContext = {}) {
  console.error("[error-boundary]", error, {
    route: typeof window !== "undefined" ? window.location.pathname : undefined,
    ...context,
  });

  // Hook point for a real error-tracking service, e.g.:
  //   Sentry.captureException(error, { extra: context });
}
