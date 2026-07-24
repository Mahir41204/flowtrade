import { describe, it, expect } from "vitest";
import { render, screen } from "@testing-library/react";
import { PageHeader, StatCard } from "../../frontend/src/components/rf/primitives";

describe("PageHeader", () => {
  it("renders the title and optional subtitle", () => {
    render(<PageHeader title="Positions" subtitle="Everything currently open" />);
    expect(screen.getByRole("heading", { name: "Positions" })).toBeInTheDocument();
    expect(screen.getByText("Everything currently open")).toBeInTheDocument();
  });

  it("omits the subtitle paragraph entirely when none is given", () => {
    render(<PageHeader title="Positions" />);
    expect(screen.getByRole("heading", { name: "Positions" })).toBeInTheDocument();
    expect(screen.queryByText("Everything currently open")).not.toBeInTheDocument();
  });

  it("renders action elements when provided", () => {
    render(<PageHeader title="Positions" actions={<button>Export</button>} />);
    expect(screen.getByRole("button", { name: "Export" })).toBeInTheDocument();
  });
});

describe("StatCard", () => {
  it("renders label and value", () => {
    render(<StatCard label="Portfolio value" value="₹12,34,567" />);
    expect(screen.getByText("Portfolio value")).toBeInTheDocument();
    expect(screen.getByText("₹12,34,567")).toBeInTheDocument();
  });

  it("renders a delta and hint when given", () => {
    render(<StatCard label="Day P&L" value="+₹4,200" delta="+1.2%" hint="vs yesterday" />);
    expect(screen.getByText("+1.2%")).toBeInTheDocument();
    expect(screen.getByText("vs yesterday")).toBeInTheDocument();
  });
});
