import { describe, it, expect } from "vitest";
import { shouldConfirmBeforePlacing } from "../../frontend/src/routes/_authenticated/app/trade";

// This is the single client-side gate between clicking "Place order" and a
// REAL broker order going out with no further review -- a paper order fires
// immediately, a real (broker-connected) order must always stop at the
// confirm dialog first. See trade.tsx's own comment on handleSubmitClick.
describe("shouldConfirmBeforePlacing", () => {
  it("does not require confirmation for a paper order", () => {
    expect(shouldConfirmBeforePlacing("paper")).toBe(false);
  });

  it("requires confirmation for any real broker connection id", () => {
    expect(shouldConfirmBeforePlacing("a1b2c3d4-broker-connection-id")).toBe(true);
  });

  it("requires confirmation for an empty venue rather than defaulting to no confirmation", () => {
    // An empty string is not "paper" -- if venue selection is ever reset to
    // "" by a bug, this must still fail safe (require confirmation) rather
    // than silently behaving like a paper order.
    expect(shouldConfirmBeforePlacing("")).toBe(true);
  });
});
