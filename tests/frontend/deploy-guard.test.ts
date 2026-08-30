import { describe, it, expect } from "vitest";
import { isDeployDisabled } from "../../frontend/src/routes/_authenticated/app/deploy/$id";

// isDeployDisabled is the client-side gate on the one button that starts a
// real automation. Every one of these is ALSO enforced server-side (the
// Risk Engine gate applies regardless), so this is a UX safeguard, not the
// actual safety boundary -- but a regression here would mean the button
// silently stops blocking on e.g. an unconfirmed "go live" warning.
function baseOpts() {
  return {
    submitting: false,
    belowMin: false,
    customPoolEmpty: false,
    phoneUnverified: false,
    mode: "paper",
    brokerId: "conn-1",
    liveBlocked: false,
    liveConfirmed: true,
  };
}

describe("isDeployDisabled", () => {
  it("is not disabled for a valid paper deploy", () => {
    expect(isDeployDisabled(baseOpts())).toBe(false);
  });

  it("is disabled while a submission is already in flight", () => {
    expect(isDeployDisabled({ ...baseOpts(), submitting: true })).toBe(true);
  });

  it("is disabled below the strategy's minimum capital", () => {
    expect(isDeployDisabled({ ...baseOpts(), belowMin: true })).toBe(true);
  });

  it("is disabled when a custom symbol pool is selected but empty", () => {
    expect(isDeployDisabled({ ...baseOpts(), customPoolEmpty: true })).toBe(true);
  });

  it("is disabled when the user's phone isn't verified", () => {
    expect(isDeployDisabled({ ...baseOpts(), phoneUnverified: true })).toBe(true);
  });

  it("ignores broker/liveBlocked/liveConfirmed for paper mode", () => {
    // Paper mode never routes through a broker, so none of the live-only
    // gates should be able to block it even if they'd fail for live.
    expect(
      isDeployDisabled({
        ...baseOpts(),
        mode: "paper",
        brokerId: null,
        liveBlocked: true,
        liveConfirmed: false,
      }),
    ).toBe(false);
  });

  it("is disabled for live mode with no broker connection selected", () => {
    expect(isDeployDisabled({ ...baseOpts(), mode: "live", brokerId: null })).toBe(true);
  });

  it("is disabled for live mode when a compliance gate (KYC/SEBI/track record) blocks it", () => {
    expect(isDeployDisabled({ ...baseOpts(), mode: "live", liveBlocked: true })).toBe(true);
  });

  it("is disabled for live mode until the user has explicitly confirmed", () => {
    expect(isDeployDisabled({ ...baseOpts(), mode: "live", liveConfirmed: false })).toBe(true);
  });

  it("is enabled for a fully-cleared live deploy", () => {
    expect(
      isDeployDisabled({
        ...baseOpts(),
        mode: "live",
        brokerId: "conn-1",
        liveBlocked: false,
        liveConfirmed: true,
      }),
    ).toBe(false);
  });

  it("is not disabled for a valid futures paper deploy", () => {
    expect(isDeployDisabled({ ...baseOpts(), isFutures: true })).toBe(false);
  });

  it("is disabled for a futures deploy that somehow still has mode=live", () => {
    // The mode-pin effect normally forces paper; this guards the frame
    // before it runs.
    expect(isDeployDisabled({ ...baseOpts(), isFutures: true, mode: "live" })).toBe(true);
  });
});
