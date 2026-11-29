# Live order lifecycle

This describes the current FlowTrade broker-order flow. A broker's accepted
submission is not a fill. Order status and filled quantity come from later
broker order-book reconciliation.

## Submission states

| Local state | Meaning | Automatic action |
| --- | --- | --- |
| `submitting` | Durable local intent exists; broker call is in progress or its acknowledgement was not saved. | Automated runtime blocks another action for the automation and symbol. Manual clients must check the saved order before retrying. |
| Broker reported status (for example `submitted`, `Sent`, `Confirm`, `Partial`) | Broker order ID is saved and the adapter's current status is recorded. | Reconciliation refreshes it; non-terminal orders block automated follow-on actions. |
| `submission_unknown` | Broker call failed ambiguously or returned no usable order ID. | No automatic resend. Automated entries remain blocked pending operator resolution. |
| Terminal status | Broker reports rejection, cancellation, expiry, or completed execution. | Reconciliation records status and accounting changes; a later independent signal may be evaluated. |

Automated entries and manual broker orders now persist an idempotent order row
before calling `PlaceOrder`. A database error prevents the external request.
An idempotency conflict returns the original row without another broker call.
If acknowledgement persistence fails after the broker accepts an order, the
local intent remains unresolved and the handler/runtime reports that the
broker order book must be checked.

Exposure-increasing manual live orders use the same stored-bar freshness gate
as automated live orders before risk sizing. A stale or missing bar is
rejected before broker submission; a user-supplied limit price does not waive
the need for a current market reference. Reducing sells remain available
without a fresh price because risk validation uses the broker-reported held
quantity and applies only the kill switch. The broker remains authoritative
for execution price.

The administrator's live flatten-all path also closes broker-reported long
positions without requiring a stored market bar. It still requires a usable
broker session, a successful position snapshot, available risk settings, and
the kill switch to permit trading; the broker determines the market fill.

## Protective stops

The automated entry row stores its intended `StopPrice`. FlowTrade checks the
broker order book for a positive fill on the exact entry ID before initially
submitting a protective stop. The stop quantity equals the broker's confirmed
filled quantity, not the requested entry quantity.

When the immediate check sees no fill, reconciliation can later observe a
reported fill and call the same stop service. The service persists a
protective-stop intent linked to the entry before submitting it. Repeated
reconciliation sees that intent and does not blindly resubmit an uncertain
request.

The automated runtime blocks new actions for a symbol while a protective-stop
submission is in `protection_submitting` or
`protection_submission_unknown`. A stop with a broker ID and a reconciled
broker status such as `submitted` is treated as a normal resting guard and does
not by itself block the position's next strategy evaluation.

An uncertain stop submission, missing broker ID, or quantity mismatch is
reported as a reconciliation discrepancy. The system does not automatically
retry or resize it. In particular, a later partial fill that increases the
entry's filled quantity requires broker-verified cancel/replace handling and
currently needs manual review.

## Current limitations

- Broker API errors do not always establish whether the broker accepted the
  request. Unknown outcomes are deliberately held for manual review.
- There is no safe generic way to find a broker order when the response
  omitted its order ID; this requires broker-specific lookup or operator
  reconciliation.
- Motilal Oswal and Upstox stop-limit execution, trigger gaps, partial fills,
  and cancel/replace races have not been verified in broker sandboxes.
- Reconciliation-driven delayed-fill recovery is implemented, but end-to-end
  restart and outage recovery has not been exercised against broker event
  fixtures for every adapter.
- Automated live protective-stop deployment remains gated pending sandbox
  verification. No real-money order was submitted for this work.

## Evidence

- `backend/internal/engine/live.go`: automated submission intent, unresolved
  state gate, immediate fill check.
- `backend/internal/protection/stop.go`: idempotent protective-stop intent.
- `backend/internal/reconcile/reconcile.go`: order refresh and delayed-fill
  stop recovery.
- `backend/internal/api/handlers/manual_trade.go`: manual broker submission.
- `backend/internal/engine/live_order_intent_test.go`,
  `backend/internal/protection/stop_test.go`, and
  `backend/internal/api/handlers/manual_trade_intent_test.go`: persistence,
  duplicate prevention, and ambiguous-stop submission coverage.
