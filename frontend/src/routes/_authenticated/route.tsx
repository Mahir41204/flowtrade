import { createFileRoute, Outlet, redirect } from "@tanstack/react-router";
import { tokenStore } from "@/lib/api/http";
import { userApi } from "@/lib/api/resources";

export const Route = createFileRoute("/_authenticated")({
  ssr: false,
  beforeLoad: async () => {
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
