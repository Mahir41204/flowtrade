import { createFileRoute, Outlet, redirect } from "@tanstack/react-router";
import { bootstrapAuth, tokenStore } from "@/lib/api/http";
import { userApi } from "@/lib/api/resources";

export const Route = createFileRoute("/_authenticated")({
  ssr: false,
  beforeLoad: async () => {
    // The access token lives only in memory (see http.ts) and is gone after
    // any full page load -- including landing here fresh (a bookmark, a
    // reload) and the broker hosted-login callback's own external redirect
    // (see app/brokers_.callback.$broker.tsx). bootstrapAuth silently
    // exchanges the httpOnly refresh cookie for a new access token before
    // falling back to "not signed in".
    if (!tokenStore.getAccess()) await bootstrapAuth();
    if (!tokenStore.getAccess()) throw redirect({ to: "/auth" });
    try {
      const user = await userApi.me();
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
