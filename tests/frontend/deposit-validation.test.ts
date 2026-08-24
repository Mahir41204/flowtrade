import { describe, it, expect } from "vitest";
import { isValidDepositAmount } from "../../frontend/src/routes/_authenticated/app/index";

// The only thing standing between a blank/zero/negative deposit amount and
// a wasted round trip to portfoliosApi.deposit -- see index.tsx's addFunds
// and the depositError display logic, both of which now call this.
describe("isValidDepositAmount", () => {
  it("rejects a blank string", () => {
    expect(isValidDepositAmount("")).toBe(false);
    expect(isValidDepositAmount("   ")).toBe(false);
  });

  it("rejects zero and negative amounts", () => {
    expect(isValidDepositAmount("0")).toBe(false);
    expect(isValidDepositAmount("-500")).toBe(false);
  });

  it("rejects non-numeric input", () => {
    expect(isValidDepositAmount("abc")).toBe(false);
    expect(isValidDepositAmount("NaN")).toBe(false);
    expect(isValidDepositAmount("Infinity")).toBe(false);
  });

  it("accepts a positive amount, including decimals", () => {
    expect(isValidDepositAmount("5000")).toBe(true);
    expect(isValidDepositAmount("1234.56")).toBe(true);
    expect(isValidDepositAmount("0.01")).toBe(true);
  });
});
