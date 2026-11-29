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
| BT-002 | High | Unconfirmed | A shared `risk.Validate`/`ValidateManual` pipeline exists, but `simulate` sizes target weights directly and explicitly documents that it does not apply Risk Engine limits. Need map intended common risk policy and backtest API before claiming a defect or changing behavior. |
| BT-003 / BT-004 | High | Partially confirmed | Backtest simulator currently uses close-only target rebalancing and has no OHLC stop/target execution path. Need determine strategy stop semantics and support scope before designing stop ordering and gap handling. |
| BT-005 | High | Confirmed limitation | Backtest uses a flat `transactionCostBps = 10` for buys and sells, with no separate taxes, brokerage, spread, or slippage. Keep results explicitly provisional pending verified rate schedules and a configurable cost model. |
| BT-006 / BT-007 / BT-008 | High | Unconfirmed / data-dependent | The app has a large live symbol universe and collected bars; available point-in-time constituents, delisted history, corporate-action basis, and per-strategy effective history have not yet been established. No historical results should be described as survivorship-free or fully adjusted until inspected. |
| Live execution and risk findings | Critical | Not yet audited | Existing risk and broker code/tests exist, but this baseline did not trace every order path or reconcile broker lifecycle behavior. No live-readiness conclusion is made. |

## Completed first bounded task

BT-001 is corrected for the supported bar-based simulator: a strategy decision that uses a completed bar is eligible to execute at the next bar's open. Current close marking remains in place for end-of-bar portfolio valuation, and an unavailable/invalid open produces no fill. Deterministic regression coverage verifies both conditions. This changes historical backtest comparability; persisted runs made under same-close assumptions remain old-model results and should not be compared as if the assumptions matched.

## Explicit limitations

- The source audits are missing, so the consolidated finding inventory is incomplete until they are supplied or located.
- This is not a full audit of strategies, data provenance, cost schedules, database environments, broker adapters, or deployment controls.
- No profitability claim or live-trading readiness claim is supported by this baseline.
- The app's default research results remain provisional until execution timing, costs, market data, universe history, accounting, and statistical controls are validated.
