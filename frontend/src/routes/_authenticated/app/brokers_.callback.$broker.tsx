import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { brokersApi } from "@/lib/api/resources";
import type { BrokerKind } from "@/lib/api/types";
import { ApiError } from "@/lib/api/http";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";

// NOTE the trailing underscore in this file's name (`brokers_.callback...`):
// it keeps the URL at /app/brokers/callback/$broker while opting OUT of
// nesting under brokers.tsx. Named `brokers.callback.$broker.tsx`, TanStack
// treats this as a CHILD route of brokers.tsx -- which renders the
// connections page and no <Outlet />, so this component silently never
// mounts and the callback exchange below never runs.
export const Route = createFileRoute("/_authenticated/app/brokers_/callback/$broker")({
  component: HostedLoginCallback,
});

// HostedLoginCallback is where a broker's hosted login page (Model A -- see
// backend broker.HostedLoginBroker) redirects the user's browser back to
// after they log in on the broker's own site. Because Motilal Oswal requires
// that redirect target to be a trusted HTTPS host, the browser actually
// arrives here via the Cloudflare relay in cloudflare/mo-callback-relay,
// which forwards MO's query parameters through unchanged.
//
// This relies on the httpOnly refresh cookie set at login still being valid
// (see frontend/src/lib/api/http.ts's tokenStore/bootstrapAuth; the
// _authenticated layout's beforeLoad silently exchanges it for a fresh
// access token on load, since the external redirect wipes the in-memory
// one) -- the broker's redirect carries nothing of ours in it.
function HostedLoginCallback() {
  const { broker } = Route.useParams();
  const navigate = useNavigate();
  const [status, setStatus] = useState<"working" | "error">("working");
  const [message, setMessage] = useState("");
  const submitted = useRef(false);

  useEffect(() => {
    if (submitted.current) return;
    submitted.current = true;

    async function complete() {
      try {
        await brokersApi.completeHostedLogin(broker as BrokerKind, window.location.search);
        toast.success("Connected");
        navigate({ to: "/app/brokers" });
      } catch (err) {
        setStatus("error");
        setMessage(err instanceof ApiError ? err.message : "Connection failed");
      }
    }
    complete();
  }, [broker, navigate]);

  return (
    <div className="flex min-h-[60vh] flex-col items-center justify-center gap-3 text-center">
      {status === "working" ? (
        <p className="text-sm text-muted-foreground">Finishing connection…</p>
      ) : (
        <>
          <p className="text-sm font-medium text-destructive">Connection failed</p>
          <p className="max-w-sm text-xs text-muted-foreground">{message}</p>
          <Button size="sm" variant="outline" onClick={() => navigate({ to: "/app/brokers" })}>
            Back to brokers
          </Button>
        </>
      )}
    </div>
  );
}
