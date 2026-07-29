# FlowTrade Risk Disclosure Document

> **DRAFT — NOT LEGAL ADVICE, NOT YET REVIEWED BY COUNSEL.**
> Written as an engineering-accurate description of the specific ways this
> platform can produce a loss, as a starting point for review by a
> SEBI-registered compliance professional before real users see it. Do not
> present this as a final disclosure until reviewed. See
> `docs/legal/README.md`.

**Last updated:** _[fill in on adoption]_

---

**Algorithmic and automated trading carries substantial risk of loss and is
not suitable for every investor. You should not deploy capital you cannot
afford to lose. Nothing in this document, or anywhere on FlowTrade, is
investment advice or a recommendation to trade any particular security or
strategy.**

## 1. General risks of algorithmic trading

- **Strategies can lose money, including all deployed capital.** Every
  strategy on FlowTrade is a rules-based algorithm, not a guarantee. Market
  conditions a strategy was designed or tested under can change; a
  strategy that performed well historically can perform poorly or lose
  money going forward.
- **Backtested and paper-traded performance has known limitations.**
  Historical simulations do not account for every real-world factor
  (liquidity constraints, slippage beyond what is modeled, changing market
  microstructure) and are shown for evaluation purposes only. **Past
  performance — live, paper, or backtested — is not indicative of future
  results.**
- **Automation removes human judgment from individual trade decisions.**
  Once you deploy an automation, it will act on new signals according to
  its rules without asking you to approve each order, subject to the risk
  limits you configure and the platform-wide risk engine. You are
  responsible for monitoring your automations.
- **Technology and connectivity risk.** Order placement depends on
  FlowTrade's infrastructure, your broker's systems, and the exchange
  being reachable and functioning correctly. Outages, latency, or
  third-party failures can cause missed exits, delayed fills, or other
  outcomes different from what a strategy's rules intended.

## 2. Risks specific to how FlowTrade is built

These are not generic disclaimers — they describe actual, specific design
choices in this platform that affect the risk you take on.

- **Stop-losses are software-evaluated, not broker-resting orders.**
  FlowTrade's engine evaluates exit conditions on a periodic cycle during
  market hours (at most every 60 seconds) rather than placing a
  stop-order that rests on the exchange's order book. Between evaluation
  cycles, and during any period the engine or your connectivity is
  degraded, price can move past your configured stop level before an exit
  order is generated and sent. This means your actual realized loss on a
  losing position can exceed the stop-loss percentage you configured,
  particularly during fast-moving or gapping markets.
- **Some marketplace strategies rank securities using simulated financial
  data, not real company fundamentals.** The Magic Formula and Piotroski
  F-Score strategies score companies using synthetically generated
  financial inputs rather than real reported fundamentals, because a
  licensed fundamentals data source has not yet been integrated. **For
  this reason, these specific strategies are restricted to paper
  (simulated) trading only and cannot be deployed with real money on this
  platform.** Any strategy available for live deployment uses real market
  price data, not simulated data, for its trading decisions.
- **Live-mode automation requires a probation period in paper mode
  first.** This reduces, but does not eliminate, the risk of deploying an
  untested configuration with real money — a strategy that performed
  acceptably during its paper probation period is not guaranteed to
  continue performing acceptably once real capital and real execution
  frictions are involved.
- **The platform-wide risk engine enforces limits, but limits are not
  guarantees.** Position sizing, sector exposure, correlation, and
  drawdown limits are enforced on every order before it can reach your
  broker. These reduce concentration and runaway-loss risk but cannot
  guarantee a profit or eliminate loss — a diversified, correctly-sized,
  rule-compliant portfolio can still lose money if the underlying
  strategies underperform or the market moves against them.
- **You must monitor your own broker account.** In live mode, FlowTrade
  reads your positions and cash balance directly from your broker on each
  engine cycle rather than assuming a locally-tracked balance is correct.
  If your broker account is also used for manual trading outside
  FlowTrade, or another tool trades on it, that activity affects the
  capital and risk limits your automations are working against.
- **The displayed reference price is not always the exact fill price.**
  Charts and dashboards may show a market price that updates independently
  of the price your order actually filled at (particularly for paper
  fills, which use the most recent stored daily close rather than a live
  tick). Refer to your actual order and execution records, not chart
  displays, for the price you paid or received.

## 3. Regulatory status

FlowTrade is a software platform, not a stockbroker, Research Analyst, or
Investment Adviser. _[SEBI algorithmic trading framework
self-attestation/registration status to be completed and stated here
accurately before this document is used with real users — do not state a
registration status that has not actually been obtained.]_ Trading through
FlowTrade does not substitute for your own broker's terms, margin rules,
and exchange-mandated risk disclosures, which continue to apply in full.

## 4. Acknowledgement

Before enabling any real-money (live) automation, you will be asked to
affirmatively confirm that you have read this document and understand that
real capital is at risk. This acknowledgement is logged as part of the
platform's audit trail.

---

*See also: [Terms of Service](./terms-of-service.md) ·
[Privacy Policy](./privacy-policy.md)*
