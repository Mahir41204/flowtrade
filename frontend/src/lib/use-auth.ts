import { useEffect } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { tokenStore } from "@/lib/api/http";
import { userApi } from "@/lib/api/resources";

/**
 * Reactive current-user hook, backed by the Go API instead of Supabase's
 * onAuthStateChange. The "me" query is the single source of truth; login,
 * logout, and token refresh all funnel through the same
 * `window.dispatchEvent(new Event("rf-auth-change"))` in tokenStore, so
 * every component using this hook picks up the change immediately without
 * each one needing its own storage-event listener.
 */
export function useAuthUser() {
  const qc = useQueryClient();

  useEffect(() => {
    function onAuthChange() {
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
    }
    window.addEventListener("rf-auth-change", onAuthChange);
    return () => window.removeEventListener("rf-auth-change", onAuthChange);
  }, [qc]);

  const query = useQuery({
    queryKey: ["auth", "me"],
    queryFn: () => userApi.me(),
    enabled: tokenStore.getAccess() !== null,
    retry: false,
    staleTime: 60_000,
  });

  return { user: query.data ?? null, loading: query.isLoading };
}

export function useIsAdmin() {
  const { user } = useAuthUser();
  return user?.role === "admin";
}
