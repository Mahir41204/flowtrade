import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useQuery, useQueryClient } from "@tanstack/react-query";
import { userApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { Switch } from "@/components/ui/switch";
import { toast } from "sonner";
import { Textarea } from "@/components/ui/textarea";

export const Route = createFileRoute("/_authenticated/app/settings")({
  component: Settings,
});

const KYC_STATUS_LABEL: Record<string, string> = {
  pending: "Not started",
  submitted: "Submitted — awaiting review",
  verified: "Verified",
  rejected: "Rejected",
};

function Settings() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [fullName, setFullName] = useState("");
  const [riskProfile, setRiskProfile] = useState("moderate");
  const [supportMsg, setSupportMsg] = useState("");
  const [saving, setSaving] = useState(false);

  const [kycFullName, setKycFullName] = useState("");
  const [pan, setPan] = useState("");
  const [dob, setDob] = useState("");
  const [submittingKyc, setSubmittingKyc] = useState(false);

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

  useEffect(() => {
    if (user) {
      setFullName(user.full_name ?? "");
      setRiskProfile(user.risk_profile ?? "moderate");
      setKycFullName(user.full_name ?? "");
      setPan(user.pan ?? "");
      setDob(user.dob ?? "");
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

  async function save() {
    if (!user) return;
    setSaving(true);
    try {
      await userApi.updateProfile({ full_name: fullName, risk_profile: riskProfile });
      qc.invalidateQueries({ queryKey: ["auth", "me"] });
      toast.success("Profile updated");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to update profile");
    } finally {
      setSaving(false);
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
                </div>
              ) : (
                <p className="text-xs text-success">
                  Your identity is verified -- no further action needed.
                </p>
              )}
            </div>
          </Section>
          <Section title="Alerts" className="lg:col-span-2">
            <div className="grid gap-6 p-5 sm:grid-cols-2">
              <div className="space-y-3">
                <div className="flex items-center justify-between">
                  <div>
                    <p className="text-sm font-medium">Email</p>
                    <p className="text-xs text-muted-foreground">
                      Trade fills, rejections, and automation pauses -- everything the bell shows.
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
                    placeholder="https://example.com/webhooks/ruleforge"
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
          <Section title="Support" className="lg:col-span-2">
            <div className="space-y-4 p-5">
              <Textarea
                value={supportMsg}
                onChange={(e) => setSupportMsg(e.target.value)}
                placeholder="Tell us what's on your mind…"
                rows={5}
              />
              <Button
                onClick={() => {
                  toast.success("Message sent — we'll reply within 1 business day (simulated).");
                  setSupportMsg("");
                }}
                className="gradient-primary text-primary-foreground"
              >
                Send
              </Button>
            </div>
          </Section>
        </div>
      </PageBody>
    </>
  );
}
