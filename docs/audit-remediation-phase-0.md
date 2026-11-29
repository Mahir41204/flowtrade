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

Phase 1 remains **in progress**. The focused correctness and safety packages
pass, but the phase completion gate is not met: broker-specific stop behavior
has not been verified in sandbox/UAT, partial-fill stop resizing is not
implemented, and restart/outage recovery is not yet demonstrated end to end.
See [live-order lifecycle](live-order-lifecycle.md),
[risk-gate failure modes](risk-gate-failure-modes.md), and
[Upstox order API verification](upstox-order-api-reference.md). Manual-only
verification steps and the current environment blocker are tracked in the
[manual verification checklist](manual-verification-checklist.md).

| Finding area | Current status | Evidence and remaining work |
| --- | --- | --- |
| Risk state read failures | **Fixed, targeted tests pass** | Critical budget, drawdown, and automation suspension gates fail closed if required database reads fail. Order validation loads held lots through checked queries and rejects when risk state is unavailable. Engine and handler paths apply first-run risk defaults only when no settings row exists; other risk-settings read failures skip automated evaluation, leave resting paper orders unfilled, reject manual order/modify/flatten submissions, and prevent risk-gated liquidation. The risk settings endpoint returns an error instead of showing defaults during an outage. Regression coverage: `engine/risk_settings_test.go`, `api/handlers/manual_trade_intent_test.go`. |
| Backtest strategy stops | **Daily OHLC model implemented; targeted tests pass** | Pending target `StopLossPrice` levels now execute against each held position's daily OHLC bar. A gap through a sell stop fills at the open; an intraday touch fills at the stop. Invalid OHLC is ignored safely. Daily candles cannot establish intraday ordering and the model does not represent stop-limit non-fills. |
| Motilal modify-order contract | **Corrected to published API schema; fixture tests added** | Modify requests now use the documented `new*` keys and the order book's `lastmodifiedtime`/`qtytradedtoday`; the adapter refuses unknown/non-resting statuses and missing concurrency fields. Local FlowTrade IDs are no longer sent as MO's exchange `algoid`. Unit tests exercise request fields, status rejection, and local-ID omission. Live/UAT broker validation remains outstanding. |
| Motilal price tick rounding | **Fixed using broker scrip-master tick size; targeted tests pass** | Marketable limits and derived stop-limit prices now use the resolved instrument's `ticksize`. Missing/invalid tick size blocks marketable order construction instead of falling back to a hard-coded ₹0.05. This follows the broker's [scrip-master schema](https://invest.motilaloswal.com/moAPI/APIDocumentation/Introduction); market buffer and stop execution still need UAT verification. |
| Upstox order API contract | **V3 contract corrected; explicit sandbox connection implemented; manual verification pending** | The adapter parses v3 `order_ids`, disables slicing until one-to-many persistence exists, sends automatic market protection, and uses v3 cancel. Incomplete stop-limit requests fail closed. Sandbox mode now uses an explicit sandbox app token on the documented V3 hosts, only outside production; the manual broker run remains pending. See [Upstox order API verification](upstox-order-api-reference.md) and the [manual verification checklist](manual-verification-checklist.md). |
| Protective-stop quantity and delayed-fill recovery | **Fixed for confirmed fills; targeted tests pass** | Stops use the broker-reported filled quantity for the exact entry. Live entry rows persist their intended stop price. Reconciliation now attempts a stop once a later order-book snapshot reports a fill. Stop intent is persisted before broker submission; uncertain responses are not retried automatically. If a later partial fill changes the covered quantity, automatic stop resize remains blocked pending broker-specific cancel/replace verification. |
| Pending live orders and durable submission intent | **Fixed for automated and manual broker paths; targeted tests pass** | Both paths write an idempotent `submitting` order row before calling the broker. Duplicate requests resolve to that row without a second broker call; DB failures prevent submission. Broker errors or missing IDs leave an unresolved state. The automated engine blocks further actions for the automation/symbol while entry or protective-stop submission is unresolved; reconciled resting protective stops do not block the position. Manual retry resolution and restart recovery still need end-to-end review. |
| Manual live-order price freshness | **Aligned with automated live gate; verification pending** | Exposure-increasing manual broker orders now require a fresh real stored-bar reference before risk validation and submission; a provided limit price does not bypass the freshness check. Reducing sells still require a broker-confirmed held quantity but do not depend on a market-data feed. Tomorrow's verification should confirm stale/missing bars produce no buy call. |
| Emergency broker flatten and market-data outage | **Feed dependency removed for long-position closes; verification pending** | Admin flatten-all uses the broker-reported position quantity and no longer skips a long-position market close solely because stored bars are stale or missing. Broker session, position snapshot, risk-settings, kill-switch, and API checks remain required. |
| Reconciliation failure visibility and accounting reads | **Improved; targeted tests pass** | Unresolved submission intents are now included in local reconciliation results, local order/tracked-symbol query failures mark the run as an error, and unavailable broker position/holding snapshots become explicit discrepancies rather than a clean run. Trade-history read errors now abort the status/accounting transaction instead of being mistaken for a missing provisional trade. Broker-side matching for an order with no returned ID remains manual because symbol/side/quantity matching is ambiguous. |
| Motilal stop execution | **Deployment blocker remains** | FlowTrade maps stops to MO `STOPLOSS` plus a derived stop-limit price. This has not been verified in UAT, including trigger gaps, delayed fills, partial fills, and cancel/replace races. Delayed-fill recovery now exists, but automatic resizing after a later partial fill and broker stop lifecycle semantics still require sandbox verification. Keep live automated protective-stop deployment gated. |

Official broker contract reviewed 2026-11-29: [Motilal Oswal API Introduction](https://invest.motilaloswal.com/moAPI/APIDocumentation/Introduction) and [Motilal Oswal API FAQ](https://invest.motilaloswal.com/moAPI/APIDocumentation/FAQ). The public documentation describes order submission as asynchronous and lists the modify-order concurrency fields; no real account or order was used for this source review.

## Explicit limitations

- The source audits are missing, so the consolidated finding inventory is incomplete until they are supplied or located.
- This is not a full audit of strategies, data provenance, cost schedules, database environments, broker adapters, or deployment controls.
- No profitability claim or live-trading readiness claim is supported by this baseline.
- The app's default research results remain provisional until execution timing, costs, market data, universe history, accounting, and statistical controls are validated.
