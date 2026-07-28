import { createFileRoute, Link, useNavigate } from "@tanstack/react-router";
import { useEffect, useRef, useState } from "react";
import { z } from "zod";
import { Loader2, XCircle } from "lucide-react";
import { authApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Button } from "@/components/ui/button";

// NOTE the trailing underscore in this file's name (`auth_.verify-email`):
// it keeps the URL at /auth/verify-email while opting OUT of nesting under
// auth.tsx, which has no <Outlet/> and would otherwise stop rendering as a
// standalone page -- same convention as
// _authenticated/app/brokers_.callback.$broker.tsx.
const searchSchema = z.object({ token: z.string().optional() });

export const Route = createFileRoute("/auth_/verify-email")({
  validateSearch: searchSchema,
  component: VerifyEmailPage,
});

function VerifyEmailPage() {
  const { token } = Route.useSearch();
  const navigate = useNavigate();
  const [status, setStatus] = useState<"working" | "error">("working");
  const [message, setMessage] = useState("");
  const submitted = useRef(false);

  useEffect(() => {
    if (submitted.current) return;
    submitted.current = true;

    if (!token) {
      setStatus("error");
      setMessage("This link is missing its verification token.");
      return;
    }

    authApi
      .verifyEmail(token)
      .then(() => navigate({ to: "/app" }))
      .catch((err) => {
        setStatus("error");
        setMessage(err instanceof ApiError ? err.message : "Verification failed.");
      });
  }, [token, navigate]);

  return (
    <div className="flex min-h-screen flex-col items-center justify-center gap-4 px-4 text-center">
      {status === "working" ? (
        <>
          <Loader2 className="h-8 w-8 animate-spin text-primary" />
          <p className="text-sm text-muted-foreground">Verifying your email…</p>
        </>
      ) : (
        <>
          <XCircle className="h-8 w-8 text-destructive" />
          <p className="text-sm font-medium">{message}</p>
          <Button asChild size="sm" variant="outline">
            <Link to="/auth" search={{ mode: "signin" }}>
              Back to sign in
            </Link>
          </Button>
        </>
      )}
    </div>
  );
}
