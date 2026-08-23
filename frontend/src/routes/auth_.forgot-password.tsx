import { createFileRoute, Link } from "@tanstack/react-router";
import { useState } from "react";
import { Layers, Loader2, MailCheck } from "lucide-react";
import { authApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

// Trailing underscore opts out of nesting under auth.tsx -- see
// auth_.verify-email.tsx's comment.
export const Route = createFileRoute("/auth_/forgot-password")({
  component: ForgotPasswordPage,
});

function ForgotPasswordPage() {
  const [email, setEmail] = useState("");
  const [loading, setLoading] = useState(false);
  const [sent, setSent] = useState<{ devLink?: string } | null>(null);
  const [error, setError] = useState("");

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setLoading(true);
    setError("");
    try {
      const res = await authApi.forgotPassword(email);
      // Deliberately shown regardless of whether the address is registered
      // -- see backend AuthHandler.ForgotPassword's doc comment.
      setSent({ devLink: res.dev_link });
    } catch (err) {
      setError(err instanceof ApiError ? err.message : "Something went wrong");
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="flex min-h-screen items-center justify-center p-8">
      <div className="w-full max-w-sm">
        <Link to="/" className="mb-8 flex items-center gap-2">
          <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
            <Layers className="h-4 w-4" />
          </div>
          <span className="text-lg font-semibold">FlowTrade</span>
        </Link>

        {sent ? (
          <div className="space-y-4">
            <div className="flex h-12 w-12 items-center justify-center rounded-full bg-primary/10 text-primary">
              <MailCheck className="h-6 w-6" />
            </div>
            <h1 className="text-2xl font-semibold tracking-tight">Check your email</h1>
            <p className="text-sm text-muted-foreground">
              If that address has an account, we've sent a link to reset the password. It expires in
              an hour.
            </p>
            {sent.devLink && (
              <Button asChild variant="outline" size="sm" className="w-full">
                <Link
                  to="/auth/reset-password"
                  search={{ token: new URL(sent.devLink).searchParams.get("token") ?? undefined }}
                >
                  Dev only: reset now
                </Link>
              </Button>
            )}
            <Link
              to="/auth"
              search={{ mode: "signin" }}
              className="text-sm text-primary hover:underline"
            >
              Back to sign in
            </Link>
          </div>
        ) : (
          <>
            <h1 className="text-2xl font-semibold tracking-tight">Reset your password</h1>
            <p className="mt-1 text-sm text-muted-foreground">
              Enter your account email and we'll send you a reset link.
            </p>
            <form onSubmit={submit} className="mt-6 space-y-4">
              <div>
                <Label htmlFor="email">Email</Label>
                <Input
                  id="email"
                  type="email"
                  required
                  autoFocus
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  className="mt-1.5"
                  placeholder="you@example.com"
                />
              </div>
              {error && <p className="text-sm text-destructive">{error}</p>}
              <Button
                type="submit"
                disabled={loading}
                className="w-full gradient-primary text-primary-foreground"
              >
                {loading && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
                Send reset link
              </Button>
            </form>
            <Link
              to="/auth"
              search={{ mode: "signin" }}
              className="mt-6 block text-center text-sm text-primary hover:underline"
            >
              Back to sign in
            </Link>
          </>
        )}
      </div>
    </div>
  );
}
