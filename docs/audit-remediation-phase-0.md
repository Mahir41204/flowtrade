# FlowTrade audit remediation: Phase 0 baseline

**Baseline date:** 2026-11-29  
**Repository commit:** `888f8920ab1abc184c1e60f9341717fffd071132`  
**Application state:** Go 1.25 module with toolchain pin in `backend/go.mod`, Gin/GORM/Postgres backend, TanStack Start frontend, and existing Go/frontend tests.

## Scope and evidence

The supplied master remediation brief is available. The two audit reports it refers to were not present in the repository or alongside the brief, so their finding IDs and full details cannot yet be reconciled. This baseline uses the brief's consolidated finding list as an initial inventory, not as verified evidence.

The Git working tree contains numerous pre-existing untracked files and directories, including database files, backtest diagnostics, strategy experiments, local settings, and a compiled executable. These were present before this remediation work and have been left untouched. The tracked backtest simulator and its test file are available for a narrow code correction. No branch, reset, cleanup, database connection, migration, or data modification was performed; a database backup was not needed for this source-only task.

The repository documents its actual stack in `CLAUDE.md` and `README.md`. Existing tests include direct deterministic tests for `internal/backtest.simulate`, risk-gate tests, broker adapter tests, and Postgres-backed integration tests. There are no audit report files matching audit-report names in `docs/` or `backend/`.

## Initial finding register

| ID | Severity | Current status | Evidence and next step |
| --- | --- | --- | --- |
| BT-001 | Critical for research validity | **Fixed, verified** | `backend/internal/backtest/simulate.go` previously evaluated the strategy with the current day's candle history, then filled targets using `lastClose` from that same history. The simulator now queues completed-bar targets for the next available bar open, skips a fill when that open is unavailable/invalid, and continues marking equity at the bar close. The returned assumption text was updated. `go test ./internal/backtest` passes, including next-open price/date and invalid-open regression cases. |
| Backtest invalid close marks | High | **Fixed, targeted tests pass** | An invalid/zero/NaN latest close no longer marks an open holding at zero or poisons equity; the simulator uses the latest valid close, then cost basis only if no valid close exists. This carry-forward is provisional for stale data and does not replace Phase 2 data-quality diagnostics. |
| BT-002 | High | Unconfirmed | A shared `risk.Validate`/`ValidateManual` pipeline exists, but `simulate` sizes target weights directly and explicitly documents that it does not apply Risk Engine limits. Need map intended common risk policy and backtest API before claiming a defect or changing behavior. |
| BT-003 / BT-004 | High | Partially confirmed | Backtest simulator currently uses close-only target rebalancing and has no OHLC stop/target execution path. Need determine strategy stop semantics and support scope before designing stop ordering and gap handling. |
| BT-005 | High | Confirmed limitation | Backtest uses a flat `transactionCostBps = 10` for buys and sells, with no separate taxes, brokerage, spread, or slippage. Keep results explicitly provisional pending verified rate schedules and a configurable cost model. |
| BT-006 / BT-007 / BT-008 | High | Unconfirmed / data-dependent | The app has a large live symbol universe and collected bars; available point-in-time constituents, delisted history, corporate-action basis, and per-strategy effective history have not yet been established. No historical results should be described as survivorship-free or fully adjusted until inspected. |
| Live execution and risk findings | Critical | Partially audited | Phase 1 work has verified and corrected risk-state fail-open paths, the Motilal modify-order request contract, and protective-stop sizing to broker-confirmed fills. Pending-fill stop recovery, broker timeout/restart behaviour, full order/position reconciliation, and the remaining adapters still need review. No live-readiness conclusion is made. |

## Completed first bounded task

BT-001 is corrected for the supported bar-based simulator: a strategy decision that uses a completed bar is eligible to execute at the next bar's open. Current close marking remains in place for end-of-bar portfolio valuation, and an unavailable/invalid open produces no fill. Deterministic regression coverage verifies both conditions. This changes historical backtest comparability; persisted runs made under same-close assumptions remain old-model results and should not be compared as if the assumptions matched.

## Phase 1 progress

Phase 1 remains **in progress**. Broker configuration and sandbox/UAT checks
are intentionally deferred until all non-broker implementation and local
verification work across the phases is complete. They are a final external
verification gate, not a prerequisite for continuing local coding. Phase 1
still has coding and local verification work. Partial-fill stop resizing now
has a fail-closed implementation and regression coverage that is pending a
test run. An audited, MFA-protected order-ID link path is now implemented for
an operator who finds an unresolved submission in the broker order book;
regression tests are pending the agreed test run. Restart/outage recovery
still needs end-to-end local verification.
Unverified protective-stop behavior remains a deployment blocker until the
final gate passes.
See [live-order lifecycle](live-order-lifecycle.md),
[risk-gate failure modes](risk-gate-failure-modes.md), and
[Upstox order API verification](upstox-order-api-reference.md). Manual-only
verification steps and the current environment blocker are tracked in the
[manual verification checklist](manual-verification-checklist.md).

| Finding area | Current status | Evidence and remaining work |
| --- | --- | --- |
| Risk state read failures | **Fixed, targeted tests pass** | Critical budget, drawdown, and automation suspension gates fail closed if required database reads fail. Order validation loads held lots through checked queries and rejects when risk state is unavailable. Engine and handler paths apply first-run risk defaults only when no settings row exists; other risk-settings read failures skip automated evaluation, leave resting paper orders unfilled, reject manual order/modify/flatten submissions, and prevent risk-gated liquidation. The risk settings endpoint returns an error instead of showing defaults during an outage. Regression coverage: `engine/risk_settings_test.go`, `api/handlers/manual_trade_intent_test.go`. |
| Backtest strategy stops | **Daily OHLC model implemented; targeted tests pass** | Pending target `StopLossPrice` levels now execute against each held position's daily OHLC bar. A gap through a sell stop fills at the open; an intraday touch fills at the stop. Invalid OHLC is ignored safely. Daily candles cannot establish intraday ordering and the model does not represent stop-limit non-fills. |
| Backtest execution determinism | **Canonical target ordering implemented; regression test added, run pending** | Strategy target slices are copied and sorted by symbol and stable tie-break fields before simulated execution, so target order inherited from map iteration cannot change which assets receive constrained cash first. `TestSimulateTargetOrderDoesNotChangeConstrainedCashFills` covers reversed inputs; it has not been run in this session. |
| Motilal modify-order contract | **Corrected to published API schema; fixture tests added** | Modify requests now use the documented `new*` keys and the order book's `lastmodifiedtime`/`qtytradedtoday`; the adapter refuses unknown/non-resting statuses and missing concurrency fields. Local FlowTrade IDs are no longer sent as MO's exchange `algoid`. Unit tests exercise request fields, status rejection, and local-ID omission. Live/UAT broker validation remains outstanding. |
| Motilal price tick rounding | **Fixed using broker scrip-master tick size; targeted tests pass** | Marketable limits and derived stop-limit prices now use the resolved instrument's `ticksize`. Missing/invalid tick size blocks marketable order construction instead of falling back to a hard-coded ₹0.05. This follows the broker's [scrip-master schema](https://invest.motilaloswal.com/moAPI/APIDocumentation/Introduction); market buffer and stop execution still need UAT verification. |
| Upstox order API contract | **V3 contract corrected; explicit sandbox connection implemented; manual verification pending** | The adapter parses v3 `order_ids`, disables slicing until one-to-many persistence exists, sends automatic market protection, and uses v3 cancel. Incomplete stop-limit requests fail closed. Sandbox mode now uses an explicit sandbox app token on the documented V3 hosts, only outside production; the manual broker run remains pending. See [Upstox order API verification](upstox-order-api-reference.md) and the [manual verification checklist](manual-verification-checklist.md). |
| Protective-stop quantity, delayed-fill recovery, and resize | **Resize handling implemented; regression tests added, run pending; broker verification deferred** | Stops use the broker-reported fill quantity for the exact entry. When a later partial entry fill increases exposure, reconciliation preflights the current stop from the broker order book, persists a resize gate, modifies the existing stop in place, and waits for order-book confirmation of the requested total quantity. Ambiguous, missing, terminal, or mismatched state remains unresolved and blocks automation. Order-book parsers now expose total quantity. Sandbox validation of each broker's modify semantics remains at the final gate. |
| Pending live orders and durable submission intent | **Durable intents and duplicate prevention fixed; operator ID-link path implemented, regression tests pending** | Both paths write an idempotent `submitting` order row before calling the broker. Duplicate requests resolve to that row without a second broker call; DB failures prevent submission. Broker errors or missing IDs leave an unresolved state and the automated engine blocks further actions for the automation/symbol. MFA-protected trading ops can attach a broker order ID only with an evidence note; the status stays unresolved until reconciliation confirms broker state. End-to-end restart/outage review remains. |
| Manual live-order price freshness | **Aligned with automated live gate; local and broker verification pending** | Exposure-increasing manual broker orders now require a fresh real stored-bar reference before risk validation and submission; a provided limit price does not bypass the freshness check. Reducing sells still require a broker-confirmed held quantity but do not depend on a market-data feed. Local regression verification comes before broker sandbox/UAT checks at the final gate. |
| Emergency broker flatten and market-data outage | **Preflight and failed-cancel handling improved; local and broker verification pending** | Admin flatten-all uses broker-reported quantities and no longer skips a long-position market close solely because stored bars are stale or missing. Risk settings, kill-switch state, broker position access, and the local order list are checked before cancellation; positions are reread afterward for close sizing. A failed cancellation skips that symbol's market close to avoid double-selling. Local failure-injection checks come before broker sandbox/UAT checks at the final gate. |
| Reconciliation failure visibility and accounting reads | **Improved; targeted tests pass** | Unresolved submission intents are now included in local reconciliation results, local order/tracked-symbol query failures mark the run as an error, and unavailable broker position/holding snapshots become explicit discrepancies rather than a clean run. Trade-history read errors now abort the status/accounting transaction instead of being mistaken for a missing provisional trade. Broker-side matching remains manual because symbol/side/quantity matching is ambiguous; the new admin flow lets an operator link a broker ID only after finding it in the broker order book. |
| Motilal stop execution | **Deployment blocker remains** | FlowTrade maps stops to MO `STOPLOSS` plus a derived stop-limit price. This has not been verified in UAT, including trigger gaps, delayed fills, partial fills, and cancel/replace races. Delayed-fill recovery now exists, but automatic resizing after a later partial fill and broker stop lifecycle semantics still require sandbox verification. Keep live automated protective-stop deployment gated. |

Official broker contract reviewed 2026-11-29: [Motilal Oswal API Introduction](https://invest.motilaloswal.com/moAPI/APIDocumentation/Introduction) and [Motilal Oswal API FAQ](https://invest.motilaloswal.com/moAPI/APIDocumentation/FAQ). The public documentation describes order submission as asynchronous and lists the modify-order concurrency fields; no real account or order was used for this source review.

## Explicit limitations

- The source audits are missing, so the consolidated finding inventory is incomplete until they are supplied or located.
- This is not a full audit of strategies, data provenance, cost schedules, database environments, broker adapters, or deployment controls.
- No profitability claim or live-trading readiness claim is supported by this baseline.
- The app's default research results remain provisional until execution timing, costs, market data, universe history, accounting, and statistical controls are validated.
