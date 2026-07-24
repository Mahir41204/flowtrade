import { createFileRoute } from "@tanstack/react-router";
import { useEffect, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { userApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import { useAuthUser } from "@/lib/use-auth";
import { PageBody, PageHeader, Section } from "@/components/rf/primitives";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Button } from "@/components/ui/button";
import { toast } from "sonner";
import { Textarea } from "@/components/ui/textarea";

export const Route = createFileRoute("/_authenticated/app/settings")({
  component: Settings,
});

function Settings() {
  const { user } = useAuthUser();
  const qc = useQueryClient();
  const [fullName, setFullName] = useState("");
  const [riskProfile, setRiskProfile] = useState("moderate");
  const [supportMsg, setSupportMsg] = useState("");
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (user) {
      setFullName(user.full_name ?? "");
      setRiskProfile(user.risk_profile ?? "moderate");
    }
  }, [user]);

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
            <div className="space-y-3 p-5 text-sm">
              <p className="text-muted-foreground">
                Status:{" "}
                <span className="rounded-full bg-warning/15 px-2 py-0.5 text-xs text-warning">
                  {user?.kyc_status === "verified" ? "Verified" : "Pending verification"}
                </span>
              </p>
              <p className="text-muted-foreground">
                Real KYC is not required for the simulated MVP. In production this collects PAN,
                Aadhaar, bank, and video verification through a certified KRA.
              </p>
              <Button
                variant="outline"
                onClick={() => toast.success("KYC step queued (simulated)")}
              >
                Start KYC (simulated)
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
