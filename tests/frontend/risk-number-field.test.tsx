import { describe, it, expect, vi } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { NumberField } from "../../frontend/src/routes/_authenticated/app/risk";

// NumberField's min/max/finite bounds check is the only thing stopping a
// user from typing a nonsensical risk limit (e.g. a 200% daily loss cap)
// into a field the backend also validates -- CLAUDE.md's explainability
// rule aside, this is the first line of defense, and losing it silently
// (an error class always returning null, say) would only surface once
// someone actually deployed real risk settings that never should have
// been accepted.
describe("NumberField", () => {
  it("shows no error for a value within bounds", () => {
    render(<NumberField label="Max daily loss %" value={10} onChange={vi.fn()} min={0} max={20} />);
    expect(screen.queryByText(/must be/i)).not.toBeInTheDocument();
    expect(screen.getByRole("spinbutton")).not.toHaveAttribute("aria-invalid", "true");
  });

  it("shows an error and marks aria-invalid when the value exceeds max", () => {
    render(<NumberField label="Max daily loss %" value={25} onChange={vi.fn()} min={0} max={20} />);
    expect(screen.getByText("Must be at most 20")).toBeInTheDocument();
    expect(screen.getByRole("spinbutton")).toHaveAttribute("aria-invalid", "true");
  });

  it("shows an error when the value is below min", () => {
    render(<NumberField label="Max positions" value={-1} onChange={vi.fn()} min={1} max={50} />);
    expect(screen.getByText("Must be at least 1")).toBeInTheDocument();
  });

  it("reports the new value via onChange as the user types", () => {
    const onChange = vi.fn();
    render(<NumberField label="Max daily loss %" value={10} onChange={onChange} min={0} max={20} />);
    fireEvent.change(screen.getByRole("spinbutton"), { target: { value: "15" } });
    expect(onChange).toHaveBeenCalledWith(15);
  });
});
