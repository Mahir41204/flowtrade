import { createFileRoute, Outlet, redirect } from "@tanstack/react-router";
import { ApiError, bootstrapAuth, tokenStore } from "@/lib/api/http";
import { userApi } from "@/lib/api/resources";

// Rendered while beforeLoad runs. beforeLoad here is `ssr: false` and does
// two sequential network round-trips (bootstrapAuth -> /api/auth/refresh,
// then userApi.me()); on a fresh load or a hard reload that is the entire
// gap between the HTML arriving and anything appearing on screen. Without
// this the <body> stayed blank the whole time -- which on a slow mobile
// connection outlasted BOOT_RECOVERY_SCRIPT's watchdog and got the tab
// stuck reload-looping. Any visible text is enough to tell the watchdog the
// boot is progressing; keep this dependency-free so it renders instantly.
function AuthPending() {
  return (
    <div className="flex min-h-screen items-center justify-center bg-background">
      <div className="flex flex-col items-center gap-3 text-muted-foreground">
        <div className="h-6 w-6 animate-spin rounded-full border-2 border-current border-t-transparent" />
        <p className="text-sm">Loading your workspace…</p>
      </div>
    </div>
  );
}

export const Route = createFileRoute("/_authenticated")({
  ssr: false,
  pendingComponent: AuthPending,
  beforeLoad: async ({ context }) => {
    // The access token lives only in memory (see http.ts) and is gone after
    // any full page load -- including landing here fresh (a bookmark, a
    // reload) and the broker hosted-login callback's own external redirect
    // (see app/brokers_.callback.$broker.tsx). bootstrapAuth silently
    // exchanges the httpOnly refresh cookie for a new access token before
    // falling back to "not signed in".
    if (!tokenStore.getAccess()) await bootstrapAuth();
    if (!tokenStore.getAccess()) throw redirect({ to: "/auth" });
    try {
      // Routed through the same queryClient + queryKey useAuthUser (use-
      // auth.ts) reads, via ensureQueryData rather than a bare userApi.me()
      // call -- NOT for the caching itself (staleTime: 60_000 there already
      // means a second call within a minute is normally free), but because
      // TanStack Router can invoke beforeLoad more than once for a single
      // navigation (the same reason bootstrapAuth above is memoized; see its
      // own doc comment), and a bare call has no such protection. Confirmed
      // in production logs: one real navigation fired beforeLoad 13 times in
      // ~300ms, and each one called userApi.me() again, uncached -- 13 real
      // network round trips to answer the same question once. ensureQueryData
      // coalesces concurrent calls for the same key into a single in-flight
      // request, so a beforeLoad storm now costs one real fetch, not N.
      const user = await context.queryClient.ensureQueryData({
        queryKey: ["auth", "me"],
        queryFn: () => userApi.me(),
        staleTime: 60_000,
      });
      return { user };
    } catch (err) {
      // A refresh that failed only because the backend was briefly
      // unreachable (a deploy's cutover) surfaces as this code from http.ts,
      // with the in-memory token left intact -- rethrow it so the router
      // shows its error boundary (which offers a reload) instead of logging
      // a still-valid session out. A reload resumes the session once the
      // backend is back.
      if (err instanceof ApiError && err.code === "backend_unavailable") throw err;
      // Otherwise the access token is genuinely invalid/expired and the
      // refresh failed with a real 401/403 -- tokenStore.clear() has already
      // run inside the failed refresh attempt, so just send them to sign in.
      throw redirect({ to: "/auth" });
    }
  },
  component: () => <Outlet />,
});
