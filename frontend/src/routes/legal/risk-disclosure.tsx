import { createFileRoute } from "@tanstack/react-router";
import { LegalLayout, LegalSection } from "@/components/rf/legal-layout";

export const Route = createFileRoute("/legal/risk-disclosure")({
  component: RiskDisclosurePage,
});

function RiskDisclosurePage() {
  return (
    <LegalLayout title="Risk Disclosure Document" lastUpdated="Draft — pending legal review">
      <p className="rounded-md border border-border bg-muted/30 p-4 font-medium text-foreground/90">
        Algorithmic and automated trading carries substantial risk of loss and is not suitable for
        every investor. You should not deploy capital you cannot afford to lose. Nothing in this
        document, or anywhere on FlowTrade, is investment advice or a recommendation to trade any
        particular security or strategy.
      </p>

      <LegalSection heading="1. General risks of algorithmic trading">
        <ul className="list-disc space-y-2 pl-5">
          <li>
            <span className="font-medium text-foreground/80">Strategies can lose money, including
            all deployed capital.</span> Every strategy on FlowTrade is a rules-based algorithm,
            not a guarantee. Market conditions a strategy was designed or tested under can change;
            a strategy that performed well historically can perform poorly or lose money going
            forward.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Backtested and paper-traded
            performance has known limitations.</span> Historical simulations do not account for
            every real-world factor and are shown for evaluation purposes only. Past performance —
            live, paper, or backtested — is not indicative of future results.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Automation removes human judgment
            from individual trade decisions.</span> Once you deploy an automation, it will act on
            new signals according to its rules without asking you to approve each order, subject to
            the risk limits you configure and the platform-wide risk engine. You are responsible
            for monitoring your automations.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Technology and connectivity
            risk.</span> Order placement depends on FlowTrade's infrastructure, your broker's
            systems, and the exchange being reachable and functioning correctly. Outages, latency,
            or third-party failures can cause missed exits, delayed fills, or other outcomes
            different from what a strategy's rules intended.
          </li>
        </ul>
      </LegalSection>

      <LegalSection heading="2. Risks specific to how FlowTrade is built">
        <p className="text-xs uppercase tracking-wide text-muted-foreground/80">
          These are not generic disclaimers — they describe actual, specific design choices in this
          platform that affect the risk you take on.
        </p>
        <ul className="list-disc space-y-3 pl-5">
          <li>
            <span className="font-medium text-foreground/80">Stop-losses are software-evaluated,
            not broker-resting orders.</span> FlowTrade's engine evaluates exit conditions on a
            periodic cycle during market hours (at most every 60 seconds) rather than placing a
            stop-order that rests on the exchange's order book. Between evaluation cycles, and
            during any period the engine or your connectivity is degraded, price can move past your
            configured stop level before an exit order is generated and sent. Your actual realized
            loss on a losing position can exceed the stop-loss percentage you configured,
            particularly during fast-moving or gapping markets.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Some marketplace strategies rank
            securities using simulated financial data, not real company fundamentals.</span> The
            Magic Formula and Piotroski F-Score strategies score companies using synthetically
            generated financial inputs rather than real reported fundamentals, because a licensed
            fundamentals data source has not yet been integrated. For this reason, these specific
            strategies are restricted to paper (simulated) trading only and cannot be deployed with
            real money on this platform. Any strategy available for live deployment uses real
            market price data, not simulated data, for its trading decisions.
          </li>
          <li>
            <span className="font-medium text-foreground/80">Live-mode automation requires a
            probation period in paper mode first.</span> This reduces, but does not eliminate, the
            risk of deploying an untested configuration with real money — a strategy that performed
            acceptably during its paper probation period is not guaranteed to continue performing
            acceptably once real capital and real execution frictions are involved.
          </li>
          <li>
            <span className="font-medium text-foreground/80">The platform-wide risk engine
            enforces limits, but limits are not guarantees.</span> Position sizing, sector
            exposure, correlation, and drawdown limits are enforced on every order before it can
            reach your broker. These reduce concentration and runaway-loss risk but cannot
            guarantee a profit or eliminate loss.
          </li>
          <li>
            <span className="font-medium text-foreground/80">You must monitor your own broker
            account.</span> In live mode, FlowTrade reads your positions and cash balance directly
            from your broker on each engine cycle rather than assuming a locally-tracked balance is
            correct. If your broker account is also used for manual trading outside FlowTrade, or
            another tool trades on it, that activity affects the capital and risk limits your
            automations are working against.
          </li>
          <li>
            <span className="font-medium text-foreground/80">The displayed reference price is not
            always the exact fill price.</span> Charts and dashboards may show a market price that
            updates independently of the price your order actually filled at (particularly for
            paper fills, which use the most recent stored daily close rather than a live tick).
            Refer to your actual order and execution records, not chart displays, for the price you
            paid or received.
          </li>
        </ul>
      </LegalSection>

      <LegalSection heading="3. Regulatory status">
        <p>
          FlowTrade is a software platform, not a stockbroker, Research Analyst, or Investment
          Adviser. <em>SEBI algorithmic trading framework self-attestation/registration status to
          be finalized and stated here accurately before this document is used with real users.</em>{" "}
          Trading through FlowTrade does not substitute for your own broker's terms, margin rules,
          and exchange-mandated risk disclosures, which continue to apply in full.
        </p>
      </LegalSection>

      <LegalSection heading="4. Acknowledgement">
        <p>
          Before enabling any real-money (live) automation, you will be asked to affirmatively
          confirm that you have read this document and understand that real capital is at risk.
          This acknowledgement is logged as part of the platform's audit trail.
        </p>
      </LegalSection>
    </LegalLayout>
  );
}
