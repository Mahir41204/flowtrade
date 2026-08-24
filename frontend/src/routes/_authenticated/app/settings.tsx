import { createFileRoute, useNavigate } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { userApi, reportsApi, mfaApi, authApi, dataRightsApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser, useIsAdmin, useFeatureFlag } from "@/lib/use-auth";
import { FLAG_IDENTITY_VERIFICATION, FLAG_PAID_TRIAL } from "@/lib/feature-flags";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { toast } from "sonner";
import { Textarea } from "@/components/ui/textarea";
import { dateTime } from "@/lib/format";
import { useTheme } from "@/lib/theme";
import { Moon, Sun, CheckCircle2 } from "lucide-react";

export const Route = createFileRoute("/_authenticated/app/settings")({
  component: Settings,
});

const KYC_STATUS_LABEL: Record<string, string> = {
  pending: "Not started",
  submitted: "Submitted — awaiting review",
  verified: "Verified",
  rejected: "Rejected",
};

type MfaStep =
  | { kind: "idle" }
  | { kind: "enrolling"; secret: string; otpauthUrl: string; code: string }
  | { kind: "backup-codes"; codes: string[] }
  | { kind: "disabling"; password: string };

function MFASection({ enabled, isAdmin }: { enabled: boolean; isAdmin: boolean }) {
  const qc = useQueryClient();
  const [step, setStep] = useState<MfaStep>({ kind: "idle" });
  const [busy, setBusy] = useState(false);

  async function startEnroll() {
    setBusy(true);
    try {
      const res = await mfaApi.enroll();
      setStep({ kind: "enrolling", secret: res.secret, otpauthUrl: res.otpauth_url, code: "" });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to start MFA enrollment");
    } finally {
      setBusy(false);
    }
  }

  async function confirmEnroll(e: React.FormEvent) {
    e.preventDefault();
    if (step.kind !== "enrolling") return;
    setBusy(true);
    try {
      const res = await mfaApi.confirm(step.code.trim());
      setStep({ kind: "backup-codes", codes: res.backup_codes });
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Incorrect code");
    } finally {
      setBusy(false);
    }
  }

  async function disable(e: React.FormEvent) {
    e.preventDefault();
    if (step.kind !== "disabling") return;
    setBusy(true);
    try {
      await mfaApi.disable(step.password);
      toast.success("MFA disabled");
      setStep({ kind: "idle" });
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Incorrect password");
    } finally {
      setBusy(false);
    }
  }

  return (
    <Section title="Two-factor authentication (MFA)" className="lg:col-span-2">
      <div className="space-y-4 p-5 text-sm">
        {step.kind === "idle" && (
          <>
            <div className="flex items-center justify-between">
              <div>
                <p className="font-medium">
                  {enabled ? "Enabled" : "Not enabled"}
                  {isAdmin && (
                    <span className="ml-2 rounded-full bg-warning/15 px-2 py-0.5 text-xs text-warning">
                      Required for admin
                    </span>
                  )}
                </p>
                <p className="text-xs text-muted-foreground">
                  {isAdmin
                    ? "Admin accounts can halt every automation on the platform and approve KYC -- MFA is mandatory before any admin action."
                    : "Adds a 6-digit code from an authenticator app on top of your password at sign-in. Optional."}
                </p>
              </div>
              {enabled ? (
                <Button
                  variant="outline"
                  onClick={() => setStep({ kind: "disabling", password: "" })}
                >
                  Disable
                </Button>
              ) : (
                <Button onClick={startEnroll} disabled={busy}>
                  Enable
                </Button>
              )}
            </div>
          </>
        )}

        {step.kind === "enrolling" && (
          <form onSubmit={confirmEnroll} className="space-y-3">
            <p className="text-muted-foreground">
              Add this key to your authenticator app (Google Authenticator, 1Password, Authy…), then
              enter the 6-digit code it shows.
            </p>
            <div className="rounded-md border border-border bg-surface p-3 font-mono text-xs break-all">
              {step.secret}
            </div>
            <div>
              <Label>6-digit code</Label>
              <Input
                autoFocus
                required
                value={step.code}
                onChange={(e) => setStep({ ...step, code: e.target.value })}
                className="mt-1.5 tracking-widest"
                placeholder="123456"
              />
            </div>
            <div className="flex gap-2">
              <Button type="submit" disabled={busy}>
                Confirm
              </Button>
              <Button type="button" variant="ghost" onClick={() => setStep({ kind: "idle" })}>
                Cancel
              </Button>
            </div>
          </form>
        )}

        {step.kind === "backup-codes" && (
          <div className="space-y-3">
            <p className="font-medium text-warning">
              Save these backup codes now -- they won't be shown again.
            </p>
            <p className="text-xs text-muted-foreground">
              Each one works exactly once if you lose access to your authenticator app.
            </p>
            <div className="grid grid-cols-2 gap-2 rounded-md border border-border bg-surface p-3 font-mono text-xs">
              {step.codes.map((c) => (
                <span key={c}>{c}</span>
              ))}
            </div>
            <Button onClick={() => setStep({ kind: "idle" })}>Done</Button>
          </div>
        )}

        {step.kind === "disabling" && (
          <form onSubmit={disable} className="space-y-3">
            <p className="text-muted-foreground">Confirm your password to disable MFA.</p>
            <div>
              <Label>Password</Label>
              <Input
                type="password"
                autoFocus
                required
                value={step.password}
                onChange={(e) => setStep({ ...step, password: e.target.value })}
                className="mt-1.5"
              />
            </div>
            <div className="flex gap-2">
              <Button type="submit" variant="destructive" disabled={busy}>
                Disable MFA
              </Button>
              <Button type="button" variant="ghost" onClick={() => setStep({ kind: "idle" })}>
                Cancel
              </Button>
            </div>
          </form>
        )}
      </div>
    </Section>
  );
}

type CloseAccountStep = { kind: "idle" } | { kind: "confirming"; password: string };

/** DPDP self-serve data rights -- "download a copy of my data" and "close
 * my account", the same two actions RUNBOOK.md's breach section and
 * backend handlers.GetDataExport/CloseAccount's own doc comments describe.
 * Modeled on MFASection's inline-step pattern above rather than a modal,
 * for the same reason: a destructive action re-confirmed with a password
 * belongs in the flow, not hidden behind an extra dialog layer. */
function DataRightsSection() {
  const navigate = useNavigate();
  const [step, setStep] = useState<CloseAccountStep>({ kind: "idle" });
  const [exporting, setExporting] = useState(false);
  const [busy, setBusy] = useState(false);

  async function exportData() {
    setExporting(true);
    try {
      const data = await dataRightsApi.export();
      const blob = new Blob([JSON.stringify(data, null, 2)], { type: "application/json" });
      const url = URL.createObjectURL(blob);
      const a = document.createElement("a");
      a.href = url;
      a.download = `flowtrade-data-export-${new Date().toISOString().slice(0, 10)}.json`;
      a.click();
      URL.revokeObjectURL(url);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to export your data");
    } finally {
      setExporting(false);
    }
  }

  async function closeAccount(e: React.FormEvent) {
    e.preventDefault();
    if (step.kind !== "confirming") return;
    setBusy(true);
    try {
      await dataRightsApi.closeAccount(step.password);
      toast.success("Your account has been closed");
      authApi.logout();
      navigate({ to: "/" });
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Incorrect password");
      setBusy(false);
    }
  }

  return (
    <Section title="Your data" className="lg:col-span-2">
      <div className="space-y-4 p-5 text-sm">
        {step.kind === "idle" && (
          <>
            <div className="flex items-center justify-between">
              <div>
                <p className="font-medium">Download a copy of your data</p>
                <p className="text-xs text-muted-foreground">
                  A JSON file with your profile, trades, orders, automations, and everything else
                  this app stores about your account.
                </p>
              </div>
              <Button variant="outline" onClick={exportData} disabled={exporting}>
                {exporting ? "Preparing…" : "Download"}
              </Button>
            </div>
            <div className="flex items-center justify-between border-t border-border pt-4">
              <div>
                <p className="font-medium text-destructive">Close account</p>
                <p className="text-xs text-muted-foreground">
                  Signs you out everywhere and removes your personal details. Your trade and order
                  history is kept as an unalterable financial record, as required by CLAUDE.md's
                  append-only rule and standard brokerage recordkeeping practice.
                </p>
              </div>
              <Button
                variant="outline"
                className="border-destructive text-destructive hover:bg-destructive/10"
                onClick={() => setStep({ kind: "confirming", password: "" })}
              >
                Close account
              </Button>
            </div>
          </>
        )}

        {step.kind === "confirming" && (
          <form onSubmit={closeAccount} className="space-y-3">
            <p className="text-destructive">
              This can't be undone. Every running automation will be stopped and your broker
              connections disconnected. Confirm your password to proceed.
            </p>
            <div>
              <Label>Password</Label>
              <Input
                type="password"
                autoFocus
                required
                value={step.password}
                onChange={(e) => setStep({ ...step, password: e.target.value })}
                className="mt-1.5"
              />
            </div>
            <div className="flex gap-2">
              <Button type="submit" variant="destructive" disabled={busy}>
                Permanently close my account
              </Button>
              <Button type="button" variant="ghost" onClick={() => setStep({ kind: "idle" })}>
                Cancel
              </Button>
            </div>
          </form>
        )}
      </div>
    </Section>
  );
}

function Settings() {
  const { user } = useAuthUser();
  const isAdmin = useIsAdmin();
  const qc = useQueryClient();
  const [theme, setTheme] = useTheme();
  const [fullName, setFullName] = useState("");
  const [phone, setPhone] = useState("");
  const [verifyingPhone, setVerifyingPhone] = useState(false);
  const [riskProfile, setRiskProfile] = useState("moderate");
  const [supportMsg, setSupportMsg] = useState("");
  const [sendingSupportMsg, setSendingSupportMsg] = useState(false);
  const [saving, setSaving] = useState(false);

  async function sendSupportMessage() {
    if (!supportMsg.trim()) return;
    setSendingSupportMsg(true);
    try {
      await userApi.submitSupportMessage(supportMsg.trim());
      toast.success("Message sent — we'll reply within 1 business day.");
      setSupportMsg("");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to send message");
    } finally {
      setSendingSupportMsg(false);
    }
  }

  const [kycFullName, setKycFullName] = useState("");
  const [pan, setPan] = useState("");
  const [dob, setDob] = useState("");
  const [submittingKyc, setSubmittingKyc] = useState(false);
  const [startingIdentityVerification, setStartingIdentityVerification] = useState(false);
  const canUseIdentityVerification = useFeatureFlag(FLAG_IDENTITY_VERIFICATION);

  const canSeeBilling = useFeatureFlag(FLAG_PAID_TRIAL);
  const [subscribing, setSubscribing] = useState(false);
  const { data: billingStatus } = useQuery({
    queryKey: ["billing-status", user?.id],
    queryFn: () => userApi.billingStatus(),
    enabled: !!user && canSeeBilling,
  });

  const { data: alertPrefs } = useQuery({
    queryKey: ["alert-preferences"],
    queryFn: () => userApi.alertPreferences(),
    enabled: !!user,
  });
  const [emailEnabled, setEmailEnabled] = useState(false);
  const [emailAddress, setEmailAddress] = useState("");
  const [webhookEnabled, setWebhookEnabled] = useState(false);
  const [webhookUrl, setWebhookUrl] = useState("");
  const [savingAlerts, setSavingAlerts] = useState(false);

  const { data: reportPrefs } = useQuery({
    queryKey: ["report-preferences"],
    queryFn: () => userApi.reportPreferences(),
    enabled: !!user,
  });
  const [dailyReports, setDailyReports] = useState(false);
  const [weeklyReports, setWeeklyReports] = useState(true);
  const [monthlyReports, setMonthlyReports] = useState(true);
  const [savingReports, setSavingReports] = useState(false);

  const { data: reportFiles } = useQuery({
    queryKey: ["report-files"],
    queryFn: () => reportsApi.list(),
    enabled: !!user,
  });

  useEffect(() => {
    if (user) {
      setFullName(user.full_name ?? "");
      setPhone(user.phone ?? "");
      setRiskProfile(user.risk_profile ?? "moderate");
      setKycFullName(user.full_name ?? "");
      // PAN/DOB are never sent back to the client -- they're encrypted at rest
      // (see models.Profile). The form starts empty; a resubmission re-enters
      // them, and user.pan_mask below shows what's already on file.
      setPan("");
      setDob("");
    }
  }, [user]);

  useEffect(() => {
    if (alertPrefs) {
      setEmailEnabled(alertPrefs.email_enabled);
      setEmailAddress(alertPrefs.email_address);
      setWebhookEnabled(alertPrefs.webhook_enabled);
      setWebhookUrl(alertPrefs.webhook_url);
    }
  }, [alertPrefs]);

  useEffect(() => {
    if (reportPrefs) {
      setDailyReports(reportPrefs.daily_enabled);
      setWeeklyReports(reportPrefs.weekly_enabled);
      setMonthlyReports(reportPrefs.monthly_enabled);
    }
  }, [reportPrefs]);

  async function saveAlertPreferences() {
    setSavingAlerts(true);
    try {
      await userApi.updateAlertPreferences({
        email_enabled: emailEnabled,
        email_address: emailAddress,
        webhook_enabled: webhookEnabled,
        webhook_url: webhookUrl,
      });
      qc.invalidateQueries({ queryKey: ["alert-preferences"] });
      toast.success("Alert preferences saved");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to save alert preferences");
    } finally {
      setSavingAlerts(false);
    }
  }

  async function saveReportPreferences() {
    setSavingReports(true);
    try {
      await userApi.updateReportPreferences({
        daily_enabled: dailyReports,
        weekly_enabled: weeklyReports,
        monthly_enabled: monthlyReports,
      });
      qc.invalidateQueries({ queryKey: ["report-preferences"] });
      toast.success("Report preferences saved");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to save report preferences");
    } finally {
      setSavingReports(false);
    }
  }

  async function downloadReport(id: string, filename: string) {
    try {
      await reportsApi.download(id, filename);
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to download report");
    }
  }

  async function save() {
    if (!user) return;
    setSaving(true);
    try {
      await userApi.updateProfile({ full_name: fullName, risk_profile: riskProfile, phone });
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
      toast.success("Profile updated");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update profile");
    } finally {
      setSaving(false);
    }
  }

  // Self-attested, not a real SMS/OTP check -- see models.Profile.
  // PhoneVerified's own doc comment for why (no viable free SMS gateway
  // for a product this size). Blocked server-side if there's an unsaved
  // phone edit sitting in the input, since verifying would otherwise
  // attest to whatever number is currently on file, not what's on screen.
  async function verifyPhone() {
    if (!user) return;
    if (phone !== (user.phone ?? "")) {
      toast.error("Save your phone number first, then verify it");
      return;
    }
    setVerifyingPhone(true);
    try {
      await userApi.verifyPhone();
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
      toast.success("Phone verified");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to verify phone");
    } finally {
      setVerifyingPhone(false);
    }
  }

  async function submitKyc() {
    setSubmittingKyc(true);
    try {
      await userApi.submitKYC({ full_name: kycFullName, pan: pan.toUpperCase(), dob });
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
      toast.success("KYC submitted — an admin will review it");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to submit KYC");
    } finally {
      setSubmittingKyc(false);
    }
  }

  async function startIdentityVerification() {
    setStartingIdentityVerification(true);
    try {
      const { verify_url } = await userApi.createPersonaInquiry();
      window.open(verify_url, "_blank", "noopener,noreferrer");
      toast.success("Verification opened in a new tab — come back here once you're done");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to start identity verification");
    } finally {
      setStartingIdentityVerification(false);
    }
  }

  async function subscribe() {
    setSubscribing(true);
    try {
      const { checkout_url } = await userApi.createSubscription();
      window.open(checkout_url, "_blank", "noopener,noreferrer");
      toast.success("Checkout opened in a new tab — come back here once you're done");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to start checkout");
    } finally {
      setSubscribing(false);
    }
  }

  const kycStatus = user?.kyc_status ?? "pending";
  const kycEditable = kycStatus !== "verified";

  return (
    <>
      <PageHeader title="Settings" subtitle="Profile, KYC, and support." />
      <PageBody>
        <div className="grid gap-6 lg:grid-cols-2">
          <Section title="Profile">
            <div className="space-y-4 p-5">
              <div>
                <Label>Email</Label>
                <Input value={user?.email ?? ""} disabled className="mt-1.5" />
              </div>
              <div>
                <Label>Full name</Label>
                <Input
                  value={fullName}
                  onChange={(e) => setFullName(e.target.value)}
                  className="mt-1.5"
                />
              </div>
              <div>
                <Label>Phone number</Label>
                <div className="mt-1.5 flex items-center gap-2">
                  <Input
                    type="tel"
                    value={phone}
                    onChange={(e) => setPhone(e.target.value)}
                    placeholder="98765 43210"
                    className="flex-1"
                  />
                  {user?.phone_verified && phone === (user.phone ?? "") ? (
                    <span className="flex shrink-0 items-center gap-1 rounded-full bg-success/10 px-2.5 py-1.5 text-xs font-medium text-success">
                      <CheckCircle2 className="h-3.5 w-3.5" /> Verified
                    </span>
                  ) : (
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      className="shrink-0"
                      onClick={verifyPhone}
                      disabled={verifyingPhone || !phone.trim()}
                    >
                      {verifyingPhone ? "Verifying…" : "Verify"}
                    </Button>
                  )}
                </div>
                <p className="mt-1.5 text-xs text-muted-foreground">
                  {phone !== (user?.phone ?? "")
                    ? "Save your number below, then verify it."
                    : user?.phone_verified
                      ? "Verified -- required before paper or live trades."
                      : "Not verified yet -- required before paper or live trades."}
                </p>
              </div>
              <div>
                <Label>Risk profile</Label>
                <select
                  value={riskProfile}
                  onChange={(e) => setRiskProfile(e.target.value)}
                  className="mt-1.5 w-full rounded-md border border-input bg-surface px-3 py-2 text-sm"
                >
                  <option value="conservative">Conservative</option>
                  <option value="moderate">Moderate</option>
                  <option value="aggressive">Aggressive</option>
                </select>
              </div>
              <Button
                onClick={save}
                disabled={saving}
                className="gradient-primary text-primary-foreground"
              >
                Save
              </Button>
            </div>
          </Section>
          <Section title="KYC">
            <div className="space-y-4 p-5 text-sm">
              <p className="text-muted-foreground">
                Status:{" "}
                <span
                  className={`rounded-full px-2 py-0.5 text-xs ${
                    kycStatus === "verified"
                      ? "bg-success/15 text-success"
                      : kycStatus === "rejected"
                        ? "bg-destructive/15 text-destructive"
                        : "bg-warning/15 text-warning"
                  }`}
                >
                  {KYC_STATUS_LABEL[kycStatus] ?? kycStatus}
                </span>
              </p>
              <p className="text-xs text-muted-foreground">
                Manually reviewed by an admin -- there's no automated KYC vendor wired in yet.
                Required before placing real (non-paper) orders through a connected broker.
              </p>
              {kycStatus === "rejected" && user?.kyc_reviewer_notes && (
                <p className="rounded-md border border-destructive/30 bg-destructive/5 p-3 text-xs text-destructive">
                  Reviewer notes: {user.kyc_reviewer_notes}
                </p>
              )}
              {kycEditable ? (
                <div className="space-y-3">
                  <div>
                    <Label>Full legal name</Label>
                    <Input
                      value={kycFullName}
                      onChange={(e) => setKycFullName(e.target.value)}
                      className="mt-1.5"
                    />
                  </div>
                  <div>
                    <Label>PAN</Label>
                    <Input
                      value={pan}
                      onChange={(e) => setPan(e.target.value.toUpperCase())}
                      placeholder="ABCDE1234F"
                      maxLength={10}
                      className="mt-1.5 uppercase"
                    />
                  </div>
                  <div>
                    <Label>Date of birth</Label>
                    <Input
                      value={dob}
                      onChange={(e) => setDob(e.target.value)}
                      placeholder="dd/mm/yyyy"
                      className="mt-1.5"
                    />
                  </div>
                  <Button
                    variant="outline"
                    onClick={submitKyc}
                    disabled={submittingKyc || !kycFullName || !pan || !dob}
                  >
                    {kycStatus === "rejected" ? "Resubmit KYC" : "Submit KYC"}
                  </Button>
                  {canUseIdentityVerification && (
                    <div className="border-t border-border pt-3">
                      <p className="mb-2 text-xs text-muted-foreground">
                        Or complete full identity verification (government ID + a live selfie
                        check) for stronger evidence on your review.
                        {user?.persona_status && (
                          <span className="ml-1">Last status: {user.persona_status}.</span>
                        )}
                      </p>
                      <Button
                        variant="outline"
                        onClick={startIdentityVerification}
                        disabled={startingIdentityVerification}
                      >
                        {startingIdentityVerification ? "Starting…" : "Verify with Persona"}
                      </Button>
                    </div>
                  )}
                </div>
              ) : (
                <p className="text-xs text-success">
                  Your identity is verified -- no further action needed.
                </p>
              )}
            </div>
          </Section>
          {canSeeBilling && (
            <Section title="Billing">
              <div className="space-y-4 p-5 text-sm">
                {billingStatus && (
                  <>
                    <p className="text-muted-foreground">
                      Subscription:{" "}
                      <span
                        className={`rounded-full px-2 py-0.5 text-xs ${
                          billingStatus.subscription_status === "active" ||
                          billingStatus.subscription_status === "authenticated"
                            ? "bg-success/15 text-success"
                            : "bg-warning/15 text-warning"
                        }`}
                      >
                        {billingStatus.subscription_status || "None"}
                      </span>
                    </p>
                    <p className="text-xs text-muted-foreground">
                      Free trial: day {billingStatus.trial_days_used} of{" "}
                      {billingStatus.trial_days_total}
                      {billingStatus.trial_expired && " -- ended"}.
                    </p>
                  </>
                )}
                <Button variant="outline" onClick={subscribe} disabled={subscribing}>
                  {subscribing ? "Starting…" : "Subscribe"}
                </Button>
              </div>
            </Section>
          )}
          <Section
            title="Appearance"
            subtitle="Applies immediately, remembered on this device."
            className="lg:col-span-2"
          >
            <div className="p-5">
              <div className="flex items-center gap-1.5 rounded-md border border-border bg-surface p-0.5 text-sm w-fit">
                <button
                  onClick={() => setTheme("dark")}
                  className={`flex items-center gap-2 rounded px-4 py-2 font-medium transition-colors ${theme === "dark" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                >
                  <Moon className="h-4 w-4" /> Dark
                </button>
                <button
                  onClick={() => setTheme("light")}
                  className={`flex items-center gap-2 rounded px-4 py-2 font-medium transition-colors ${theme === "light" ? "bg-primary/10 text-primary" : "text-muted-foreground hover:text-foreground"}`}
                >
                  <Sun className="h-4 w-4" /> Light
                </button>
              </div>
            </div>
          </Section>
          <MFASection enabled={!!user?.mfa_enabled} isAdmin={isAdmin} />
          <Section title="Alerts" className="lg:col-span-2">
            <div className="grid gap-6 p-5 sm:grid-cols-2">
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <div>
                    <p className="text-sm font-medium">Email</p>
                    <p className="text-xs text-muted-foreground">
                      KYC decisions and your reports below -- kept deliberately short so your inbox
                      isn't a copy of the notification bell. Everything still shows up there (and
                      via webhook, if that's on) regardless of this setting.
                    </p>
                  </div>
                  <Switch checked={emailEnabled} onCheckedChange={setEmailEnabled} />
                </div>
                {emailEnabled && (
                  <Input
                    value={emailAddress}
                    onChange={(e) => setEmailAddress(e.target.value)}
                    placeholder={user?.email || "you@example.com"}
                  />
                )}
              </div>
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <div>
                    <p className="text-sm font-medium">Webhook</p>
                    <p className="text-xs text-muted-foreground">
                      POSTs a JSON payload ({"{"}kind, title, body, created_at{"}"}) to your URL.
                    </p>
                  </div>
                  <Switch checked={webhookEnabled} onCheckedChange={setWebhookEnabled} />
                </div>
                {webhookEnabled && (
                  <Input
                    value={webhookUrl}
                    onChange={(e) => setWebhookUrl(e.target.value)}
                    placeholder="https://example.com/webhooks/flowtrade"
                  />
                )}
              </div>
              <Button
                onClick={saveAlertPreferences}
                disabled={savingAlerts}
                className="gradient-primary text-primary-foreground sm:col-span-2 sm:w-fit"
              >
                Save alert preferences
              </Button>
            </div>
          </Section>
          <Section title="Trade reports" className="lg:col-span-2">
            <div className="space-y-6 p-5">
              <div className="grid gap-6 sm:grid-cols-3">
                <div className="flex items-center justify-between gap-3 rounded-lg border border-border p-3">
                  <div>
                    <p className="text-sm font-medium">Daily</p>
                    <p className="text-xs text-muted-foreground">Every trading day, 3:40 PM IST</p>
                  </div>
                  <Switch checked={dailyReports} onCheckedChange={setDailyReports} />
                </div>
                <div className="flex items-center justify-between gap-3 rounded-lg border border-border p-3">
                  <div>
                    <p className="text-sm font-medium">Weekly</p>
                    <p className="text-xs text-muted-foreground">Friday, 3:50 PM IST</p>
                  </div>
                  <Switch checked={weeklyReports} onCheckedChange={setWeeklyReports} />
                </div>
                <div className="flex items-center justify-between gap-3 rounded-lg border border-border p-3">
                  <div>
                    <p className="text-sm font-medium">Monthly</p>
                    <p className="text-xs text-muted-foreground">Last trading day, 3:50 PM IST</p>
                  </div>
                  <Switch checked={monthlyReports} onCheckedChange={setMonthlyReports} />
                </div>
              </div>
              <p className="text-xs text-muted-foreground">
                Each report covers every account (paper and any real broker) with a full
                trade-by-trade breakdown, P&amp;L, win rate, open positions, and any risk events --
                delivered as an in-app notification with a downloadable file, and by email (as a PDF
                attachment) too if email alerts are enabled above.
              </p>
              <Button
                onClick={saveReportPreferences}
                disabled={savingReports}
                className="gradient-primary text-primary-foreground"
              >
                Save report preferences
              </Button>

              {reportFiles && reportFiles.length > 0 && (
                <div className="border-t border-border pt-4">
                  <p className="mb-2 text-sm font-medium">Past reports</p>
                  <ul className="divide-y divide-border rounded-lg border border-border">
                    {reportFiles.map((f) => (
                      <li
                        key={f.id}
                        className="flex items-center justify-between px-3 py-2 text-sm"
                      >
                        <span className="text-muted-foreground">{dateTime(f.created_at)}</span>
                        <Button
                          variant="outline"
                          size="sm"
                          onClick={() => downloadReport(f.id, f.filename)}
                        >
                          Download
                        </Button>
                      </li>
                    ))}
                  </ul>
                </div>
              )}
            </div>
          </Section>
          <Section title="Support" className="lg:col-span-2">
            <div className="space-y-4 p-5">
              <Textarea
                value={supportMsg}
                onChange={(e) => setSupportMsg(e.target.value)}
                placeholder="Tell us what's on your mind…"
                rows={5}
              />
              <Button
                onClick={sendSupportMessage}
                disabled={sendingSupportMsg || !supportMsg.trim()}
                className="gradient-primary text-primary-foreground"
              >
                {sendingSupportMsg ? "Sending…" : "Send"}
              </Button>
            </div>
          </Section>
          <DataRightsSection />
        </div>
      </PageBody>
    </>
  );
}
