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

If the broker order book contains that order but FlowTrade never received its
broker ID, an MFA-verified trading-ops administrator can link the observed ID
through `POST /api/admin/brokers/:id/orders/:orderId/link-unknown-submission`.
The request requires a short evidence note. The operation records an audit
event, refuses IDs already linked to another local order, and deliberately
keeps the local status unresolved. A subsequent reconciliation must read the
order from the broker and update its lifecycle before the live engine can
continue. This action does not assert that an order is absent and cannot clear
an unresolved intent based only on operator judgment.

Exposure-increasing manual live orders use the same stored-bar freshness gate
as automated live orders before risk sizing. A stale or missing bar is
rejected before broker submission; a user-supplied limit price does not waive
the need for a current market reference. Reducing sells remain available
without a fresh price because risk validation uses the broker-reported held
quantity and applies only the kill switch. The broker remains authoritative
for execution price.

The administrator's live flatten-all path also closes broker-reported long
positions without requiring a stored market bar. It still requires a usable
broker session, available risk settings, and the kill switch to permit
trading. It preflights the broker position endpoint before cancelling resting
orders, then rereads positions after cancellation for close quantities. If
risk settings are unavailable, the kill switch is active, or the initial
position read or local order-list read fails, it leaves resting orders
untouched. If cancellation of a resting order fails, the close for that same
symbol is skipped so the uncancelled order cannot fill alongside the market
close and reverse the position. The broker determines the market fill.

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
submission or resize is in `protection_submitting`,
`protection_submission_unknown`, or a `protection_resize_*` state. A stop with
a broker ID and a reconciled broker status such as `submitted` is treated as
a normal resting guard and does not by itself block the position's next
strategy evaluation.

When reconciliation sees a higher confirmed entry fill, it checks the broker
order book and modifies the existing stop in place only if its ID, status, and
reported total quantity match the local record. The requested total stop
quantity becomes the broker-confirmed entry fill quantity. The stop remains a
blocking resize state until a later order-book read confirms the new quantity.
An ambiguous modify result is not automatically retried; reconciliation may
resolve it only when the broker order book confirms the requested quantity.
Missing, terminal, unknown, or mismatched broker state remains a discrepancy
and keeps the automation blocked for manual review.

## Current limitations

- Broker API errors do not always establish whether the broker accepted the
  request. Unknown outcomes are deliberately held for manual review.
- There is no safe automatic way to match an order when the response omitted
  its ID. An operator must find the order in the broker order book, record
  the evidence, link the ID, and run reconciliation; ambiguous matches remain
  unresolved.
- Motilal Oswal and Upstox stop-limit execution, trigger gaps, partial fills,
  and in-place modify semantics have not been verified in broker sandboxes.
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
