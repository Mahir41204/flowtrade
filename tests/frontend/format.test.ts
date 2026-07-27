import { describe, it, expect, vi, afterEach } from "vitest";
import { inr, price, pct, num, relTime, dateTime, timeOnly, dateOnly } from "../../frontend/src/lib/format";

describe("inr", () => {
  it("formats a plain rupee amount with locale grouping", () => {
    expect(inr(150000)).toBe("₹1,50,000");
  });

  it("returns an em dash for non-finite input", () => {
    expect(inr(NaN)).toBe("—");
    expect(inr(Infinity)).toBe("—");
  });

  it("adds a plus sign only when sign requested and value is positive", () => {
    expect(inr(500, { sign: true })).toBe("+₹500");
    expect(inr(-500, { sign: true })).toBe("₹-500");
  });

  describe("compact mode", () => {
    it("formats crores (>= 1e7)", () => {
      expect(inr(25000000, { compact: true })).toBe("₹2.50Cr");
    });
    it("formats lakhs (>= 1e5, < 1e7)", () => {
      expect(inr(250000, { compact: true })).toBe("₹2.50L");
    });
    it("formats thousands (>= 1e3, < 1e5)", () => {
      expect(inr(2500, { compact: true })).toBe("₹2.5K");
    });
    it("formats sub-thousand values with no suffix", () => {
      expect(inr(250, { compact: true })).toBe("₹250");
    });
    it("respects sign in compact mode too", () => {
      expect(inr(25000000, { compact: true, sign: true })).toBe("+₹2.50Cr");
    });
    it("uses magnitude, not raw value, to pick the suffix for negatives", () => {
      // A naive implementation might fail to apply the Cr suffix to a large
      // negative number if it compares the signed value instead of abs().
      expect(inr(-25000000, { compact: true })).toBe("₹-2.50Cr");
    });
  });
});

describe("pct", () => {
  it("defaults to 2 decimal places with a leading + for positive values", () => {
    expect(pct(3.14159)).toBe("+3.14%");
  });
  it("does not add a + sign for zero or negative values", () => {
    expect(pct(0)).toBe("0.00%");
    expect(pct(-1.5)).toBe("-1.50%");
  });
  it("honors a custom digit count", () => {
    expect(pct(3.14159, 0)).toBe("+3%");
  });
  it("can suppress the sign entirely", () => {
    expect(pct(3.14159, 2, false)).toBe("3.14%");
  });
  it("returns an em dash for non-finite input", () => {
    expect(pct(NaN)).toBe("—");
  });
});

describe("num", () => {
  it("formats with locale grouping and default 2-decimal precision", () => {
    expect(num(1234.5)).toBe("1,234.5");
  });
  it("returns an em dash for non-finite input", () => {
    expect(num(Infinity)).toBe("—");
  });
});

describe("relTime", () => {
  afterEach(() => vi.useRealTimers());

  it("formats seconds", () => {
    vi.useFakeTimers().setSystemTime(new Date("2026-01-01T00:00:30Z"));
    expect(relTime(new Date("2026-01-01T00:00:00Z"))).toBe("30s ago");
  });
  it("formats minutes", () => {
    vi.useFakeTimers().setSystemTime(new Date("2026-01-01T00:10:00Z"));
    expect(relTime(new Date("2026-01-01T00:00:00Z"))).toBe("10m ago");
  });
  it("formats hours", () => {
    vi.useFakeTimers().setSystemTime(new Date("2026-01-01T05:00:00Z"));
    expect(relTime(new Date("2026-01-01T00:00:00Z"))).toBe("5h ago");
  });
  it("formats days", () => {
    vi.useFakeTimers().setSystemTime(new Date("2026-01-05T00:00:00Z"));
    expect(relTime(new Date("2026-01-01T00:00:00Z"))).toBe("4d ago");
  });
  it("accepts an ISO string as well as a Date", () => {
    vi.useFakeTimers().setSystemTime(new Date("2026-01-01T00:00:30Z"));
    expect(relTime("2026-01-01T00:00:00Z")).toBe("30s ago");
  });
});

describe("price", () => {
  // A fill price is quoted to the paisa -- trimming the trailing zeros the
  // way inr() does makes ₹1,847.50 read as a truncated ₹1,847.5.
  it("always shows two decimals", () => {
    expect(price(1847.5)).toBe("₹1,847.50");
    expect(price(500)).toBe("₹500.00");
  });
  it("groups with the Indian locale", () => {
    expect(price(1234567.891)).toBe("₹12,34,567.89");
  });
  it("returns an em dash for non-finite input", () => {
    expect(price(NaN)).toBe("—");
  });
});

describe("dateTime", () => {
  // Seconds are the point: several engine fills can land inside the same
  // minute, and "which came first" is unanswerable without them.
  it("includes date and a 24-hour time down to the second", () => {
    const out = dateTime("2026-07-27T09:31:07Z");
    expect(out).toMatch(/2026/);
    expect(out).toMatch(/Jul/);
    expect(out).toMatch(/\d{2}:\d{2}:\d{2}/);
  });
  it("accepts a Date as well as an ISO string", () => {
    expect(dateTime(new Date("2026-07-27T09:31:07Z"))).toBe(dateTime("2026-07-27T09:31:07Z"));
  });
  it("returns an em dash for an unparseable timestamp", () => {
    expect(dateTime("not a date")).toBe("—");
    expect(timeOnly("not a date")).toBe("—");
    expect(dateOnly("not a date")).toBe("—");
  });
});

describe("timeOnly", () => {
  it("is clock time to the second, no date", () => {
    const out = timeOnly("2026-07-27T09:31:07Z");
    expect(out).toMatch(/^\d{2}:\d{2}:\d{2}$/);
    expect(out).not.toMatch(/2026/);
  });
});
