import { createFileRoute, Outlet, redirect } from "@tanstack/react-router";
import { bootstrapAuth, tokenStore } from "@/lib/api/http";
import { userApi } from "@/lib/api/resources";

export const Route = createFileRoute("/_authenticated")({
  ssr: false,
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
    } catch {
      // Access token invalid/expired and refresh failed (apiRequest already
      // tried once) -- tokenStore.clear() has already run inside the
      // failed refresh attempt, so just send them back to sign in.
      throw redirect({ to: "/auth" });
    }
  },
  component: () => <Outlet />,
});
