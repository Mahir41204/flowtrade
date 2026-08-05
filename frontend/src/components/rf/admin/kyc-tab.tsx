import { useQueryClient } from "@tanstack/react-query";
import { adminApi } from "@/lib/api/resources";
import { ApiError } from "@/lib/api/http";
import type { KYCSubmission } from "@/lib/api/types";
import { Button } from "@/components/ui/button";
import { relTime } from "@/lib/format";
import { toast } from "sonner";
import type { OpenPromptDialog } from "@/components/rf/admin/prompt-dialog";

export function KycTab({
  kycQueue,
  openPromptDialog,
}: {
  kycQueue: KYCSubmission[] | undefined;
  openPromptDialog: OpenPromptDialog;
}) {
  const qc = useQueryClient();

  async function recordKycDecision(userId: string, decision: "approve" | "reject", notes: string) {
    try {
      await adminApi.reviewKYC(userId, decision, notes);
      qc.invalidateQueries({ queryKey: ["adm-kyc"] });
      toast.success(decision === "approve" ? "KYC approved" : "KYC rejected");
    } catch (err) {
      toast.error(err instanceof ApiError ? err.message : "Failed to record decision");
    }
  }

  function decideKyc(userId: string, decision: "approve" | "reject") {
    if (decision === "approve") {
      void recordKycDecision(userId, "approve", "");
      return;
    }
    openPromptDialog({
      title: "Reject KYC",
      description: "Reason for rejection -- shown to the user. Required.",
      required: true,
      submitLabel: "Reject",
      onSubmit: (notes) => recordKycDecision(userId, "reject", notes),
    });
  }

  if ((kycQueue ?? []).length === 0) {
    return (
      <div className="p-6 text-sm text-muted-foreground">No KYC submissions pending review.</div>
    );
  }

  return (
    <ul className="divide-y divide-border">
      {(kycQueue ?? []).map((k) => (
        <li key={k.id} className="flex items-center justify-between gap-4 p-4 text-sm">
          <div className="min-w-0">
            <p className="font-medium">{k.full_name || "(no name given)"}</p>
            <p className="text-xs text-muted-foreground">{k.email}</p>
            {/* Masked, not the real PAN. It's encrypted at rest and
                never leaves the server (see models.Profile). A
                reviewer's job is to confirm a plausible, well-formed
                submission with a matching name -- which doesn't
                require handing every administrator a bulk export of
                every user's government ID. */}
            <p className="mt-1 text-xs text-muted-foreground">
              PAN {k.pan_mask || "not submitted"} · submitted{" "}
              {k.kyc_submitted_at ? relTime(k.kyc_submitted_at) : "—"}
            </p>
            {/* Real vendor evidence when Cashfree PAN verification
                is configured (see internal/kyc/cashfree) --
                absent, not a red flag, when it isn't: this is
                "ready but not activated" the same way the Upstox
                broker adapter is. Never a decision on its own. */}
            {k.pan_verification_checked && (
              <p className="mt-1 flex items-center gap-1.5 text-xs">
                <span
                  className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${
                    k.pan_verification_valid
                      ? "bg-success/10 text-success"
                      : "bg-destructive/10 text-destructive"
                  }`}
                >
                  PAN{" "}
                  {k.pan_verification_status || (k.pan_verification_valid ? "valid" : "invalid")}
                </span>
                {k.pan_verification_name_match && (
                  <span
                    className={`rounded-full px-2 py-0.5 text-[10px] uppercase ${
                      k.pan_verification_name_match === "DIRECT_MATCH"
                        ? "bg-success/10 text-success"
                        : k.pan_verification_name_match === "NO_MATCH"
                          ? "bg-destructive/10 text-destructive"
                          : "bg-warning/10 text-warning"
                    }`}
                  >
                    name {k.pan_verification_name_match.replace(/_/g, " ").toLowerCase()}
                  </span>
                )}
              </p>
            )}
          </div>
          <div className="flex shrink-0 gap-2">
            <Button size="sm" variant="outline" onClick={() => decideKyc(k.id, "reject")}>
              Reject
            </Button>
            <Button
              size="sm"
              className="bg-success text-success-foreground hover:bg-success/90"
              onClick={() => decideKyc(k.id, "approve")}
            >
              Approve
            </Button>
          </div>
        </li>
      ))}
    </ul>
  );
}
