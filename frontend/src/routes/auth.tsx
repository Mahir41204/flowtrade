import { createFileRoute, Link, useNavigate, useSearch } from "@tanstack/react-router";
import { useState } from "react";
import { z } from "zod";
import { motion } from "framer-motion";
import { Layers, Loader2, MailCheck, ShieldCheck } from "lucide-react";
import { authApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { toast } from "sonner";
import { MarketTextureCanvas } from "@/components/rf/market-texture-canvas";

const searchSchema = z.object({ mode: z.enum(["signin", "signup"]).catch("signin") });

export const Route = createFileRoute("/auth")({
  validateSearch: searchSchema,
  component: AuthPage,
});

type Step =
  | { kind: "form" }
  | { kind: "check-email"; email: string; devLink?: string }
  | { kind: "mfa"; pendingToken: string };

function AuthPage() {
  const { mode: initialMode } = useSearch({ from: "/auth" });
  const [mode, setMode] = useState<"signin" | "signup">(initialMode);
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [name, setName] = useState("");
  const [phone, setPhone] = useState("");
  const [mfaCode, setMfaCode] = useState("");
  const [loading, setLoading] = useState(false);
  const [step, setStep] = useState<Step>({ kind: "form" });
  const [formError, setFormError] = useState("");
  const navigate = useNavigate();

  async function submit(e: React.FormEvent) {
    e.preventDefault();
    setLoading(true);
    setFormError("");
    try {
      if (mode === "signup") {
        const res = await authApi.register(email, password, phone, name || email.split("@")[0]);
        setStep({ kind: "check-email", email: res.email, devLink: res.dev_verification_link });
        return;
      }
      const res = await authApi.login(email, password);
      if (res.mfaRequired) {
        setStep({ kind: "mfa", pendingToken: res.mfaPendingToken });
        return;
      }
      navigate({ to: "/app" });
    } catch (err) {
      // A duplicate-email signup (409) is the one error here with an
      // obvious next step -- sign in instead, with the email already typed.
      // Confirmed via production logs that this needed to be more than a
      // plain toast: the same person hit this and retried the identical
      // signup submit within 8 seconds, twice, rather than switching to
      // sign-in -- the toast's message was correct, it just didn't tell
      // them what to click. mode flips right under the same form/email
      // state this component already holds, so nothing else needs to move.
      if (mode === "signup" && err instanceof ApiError && err.status === 409) {
        toast.error(err.message, {
          action: { label: "Sign in instead", onClick: () => setMode("signin") },
        });
      } else {
        setFormError(err instanceof ApiError ? err.message : "Something went wrong");
      }
    } finally {
      setLoading(false);
    }
  }

  async function submitMfa(e: React.FormEvent) {
    e.preventDefault();
    if (step.kind !== "mfa") return;
    setLoading(true);
    try {
      await authApi.verifyMFA(step.pendingToken, mfaCode.trim());
      navigate({ to: "/app" });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Incorrect code");
    } finally {
      setLoading(false);
    }
  }

  return (
    <div className="grid min-h-screen grid-cols-1 lg:grid-cols-2">
      {/* Left: brand panel -- same ambient market texture as the landing
          hero instead of a plain static blur blob, so the funnel doesn't
          drop back into a visually unrelated screen after the hero. */}
      <div className="relative hidden overflow-hidden bg-surface lg:block">
        <MarketTextureCanvas className="opacity-60" />
        <div className="relative flex h-full flex-col justify-between p-12">
          <Link to="/" className="flex items-center gap-2 text-foreground">
            <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
              <Layers className="h-4 w-4" />
            </div>
            <span className="text-lg font-semibold">FlowTrade</span>
          </Link>
          <motion.div
            initial={{ opacity: 0, y: 12 }}
            animate={{ opacity: 1, y: 0 }}
            transition={{ duration: 0.6 }}
          >
            <h2 className="text-3xl font-semibold leading-tight tracking-tight">
              "Discipline, delivered by <span className="text-gradient">software.</span>"
            </h2>
            <p className="mt-4 text-sm text-muted-foreground">
              Every strategy is deterministic. Every trade is explained. Every risk limit is
              enforced by the engine — not by hoping you'll stick to your plan.
            </p>
          </motion.div>
          <div className="flex items-center gap-2 text-xs text-muted-foreground">
            <ShieldCheck className="h-3.5 w-3.5 text-primary" />
            Simulated NSE market · No real capital at risk
          </div>
        </div>
      </div>

      {/* Right: form */}
      <div className="flex items-center justify-center p-8">
        <motion.div
          initial={{ opacity: 0, y: 8 }}
          animate={{ opacity: 1, y: 0 }}
          transition={{ duration: 0.4 }}
          className="w-full max-w-sm"
        >
          <Link to="/" className="mb-8 flex items-center gap-2 lg:hidden">
            <div className="grid h-8 w-8 place-items-center rounded-md gradient-primary text-primary-foreground">
              <Layers className="h-4 w-4" />
            </div>
            <span className="text-lg font-semibold">FlowTrade</span>
          </Link>

          {step.kind === "check-email" && (
            <div className="space-y-4">
              <div className="flex h-12 w-12 items-center justify-center rounded-full bg-primary/10 text-primary">
                <MailCheck className="h-6 w-6" />
              </div>
              <h1 className="text-2xl font-semibold tracking-tight">Check your email</h1>
              <p className="text-sm text-muted-foreground">
                We sent a verification link to <span className="text-foreground">{step.email}</span>
                . Click it to activate your account and sign in.
              </p>
              {step.devLink && (
                <Button
                  variant="outline"
                  size="sm"
                  className="w-full"
                  onClick={() =>
                    navigate({
                      to: "/auth/verify-email",
                      search: {
                        token: new URL(step.devLink!).searchParams.get("token") ?? undefined,
                      },
                    })
                  }
                >
                  Dev only: verify now
                </Button>
              )}
              <button
                onClick={() => setStep({ kind: "form" })}
                className="text-sm text-primary hover:underline"
              >
                Back to sign in
              </button>
            </div>
          )}

          {step.kind === "mfa" && (
            <form onSubmit={submitMfa} className="space-y-4">
              <div className="flex h-12 w-12 items-center justify-center rounded-full bg-primary/10 text-primary">
                <ShieldCheck className="h-6 w-6" />
              </div>
              <h1 className="text-2xl font-semibold tracking-tight">Two-factor verification</h1>
              <p className="text-sm text-muted-foreground">
                Enter the 6-digit code from your authenticator app, or one of your backup codes.
              </p>
              <div>
                <Label htmlFor="mfa-code">Code</Label>
                <Input
                  id="mfa-code"
                  autoFocus
                  required
                  value={mfaCode}
                  onChange={(e) => setMfaCode(e.target.value)}
                  className="mt-1.5 tracking-widest"
                  placeholder="123456"
                />
              </div>
              <Button
                type="submit"
                disabled={loading}
                className="w-full gradient-primary text-primary-foreground"
              >
                {loading && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
                Verify
              </Button>
              <button
                type="button"
                onClick={() => setStep({ kind: "form" })}
                className="text-sm text-muted-foreground hover:underline"
              >
                Back to sign in
              </button>
            </form>
          )}

          {step.kind === "form" && (
            <>
              <h1 className="text-2xl font-semibold tracking-tight">
                {mode === "signin" ? "Welcome back" : "Create your account"}
              </h1>
              <p className="mt-1 text-sm text-muted-foreground">
                {mode === "signin"
                  ? "Sign in to your automated portfolio."
                  : "Start paper trading in seconds."}
              </p>

              <form onSubmit={submit} className="mt-6 space-y-4">
                {mode === "signup" && (
                  <div>
                    <Label htmlFor="name">Full name</Label>
                    <Input
                      id="name"
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      className="mt-1.5"
                      placeholder="Priya Sharma"
                    />
                  </div>
                )}
                {mode === "signup" && (
                  <div>
                    <Label htmlFor="phone">Phone number</Label>
                    <Input
                      id="phone"
                      type="tel"
                      required
                      value={phone}
                      onChange={(e) => setPhone(e.target.value)}
                      className="mt-1.5"
                      placeholder="98765 43210"
                    />
                  </div>
                )}
                <div>
                  <Label htmlFor="email">Email</Label>
                  <Input
                    id="email"
                    type="email"
                    required
                    value={email}
                    onChange={(e) => setEmail(e.target.value)}
                    className="mt-1.5"
                    placeholder="you@example.com"
                  />
                </div>
                <div>
                  <div className="flex items-center justify-between">
                    <Label htmlFor="password">Password</Label>
                    {mode === "signin" && (
                      <Link
                        to="/auth/forgot-password"
                        className="text-xs text-primary hover:underline"
                      >
                        Forgot password?
                      </Link>
                    )}
                  </div>
                  <Input
                    id="password"
                    type="password"
                    required
                    minLength={8}
                    value={password}
                    onChange={(e) => setPassword(e.target.value)}
                    className="mt-1.5"
                    placeholder="At least 8 characters"
                  />
                </div>
                {formError && <p className="text-sm text-destructive">{formError}</p>}
                <Button
                  type="submit"
                  disabled={loading}
                  className="w-full gradient-primary text-primary-foreground"
                >
                  {loading && <Loader2 className="mr-2 h-4 w-4 animate-spin" />}
                  {mode === "signin" ? "Sign in" : "Create account"}
                </Button>
              </form>

              {mode === "signup" && (
                <p className="mt-4 text-center text-xs text-muted-foreground">
                  By creating an account you agree to the{" "}
                  <Link to="/legal/terms" className="text-primary hover:underline">
                    Terms of Service
                  </Link>
                  ,{" "}
                  <Link to="/legal/privacy" className="text-primary hover:underline">
                    Privacy Policy
                  </Link>
                  , and{" "}
                  <Link to="/legal/risk-disclosure" className="text-primary hover:underline">
                    Risk Disclosure
                  </Link>
                  .
                </p>
              )}

              <p className="mt-6 text-center text-sm text-muted-foreground">
                {mode === "signin" ? "No account yet?" : "Already have one?"}{" "}
                <button
                  onClick={() => {
                    setFormError("");
                    setMode(mode === "signin" ? "signup" : "signin");
                  }}
                  className="text-primary hover:underline"
                >
                  {mode === "signin" ? "Create one" : "Sign in"}
                </button>
              </p>
            </>
          )}
        </motion.div>
      </div>
    </div>
  );
}
