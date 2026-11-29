# Upstox order API verification

Reviewed against Upstox's public developer reference on 2026-11-29. No Upstox
account, sandbox order, or live order was used.

## Verified contract changes

- Upstox identifies v3 as the replacement for v2 Place, Modify, and Cancel
  Order endpoints. The adapter now places at `/v3/order/place`, modifies at
  `/v3/order/modify`, and cancels at `/v3/order/cancel` on the documented
  `api-hft.upstox.com` host.
- The v3 placement response contains `data.order_ids` (an array). FlowTrade
  explicitly sends `slice: false` because its internal order record represents
  one broker order, and accepts exactly one returned ID.
- V3 supports market, limit, stop-loss limit (`SL`), and stop-loss market
  (`SL-M`) order types. The current adapter maps FlowTrade `stop` to `SL`,
  which requires both a limit price and trigger price. The generic FlowTrade
  protective-stop request currently provides only the trigger price, so the
  Upstox adapter refuses that stop request before HTTP submission. Upstox
  protective stops therefore remain unsupported until FlowTrade models a
  broker-appropriate stop-limit price and verifies its semantics.
- Market orders use automatic market protection (`-1`), not `0` (which Upstox
  documents as no protection and subject to rejection under exchange rules).
- V3's order book reports statuses such as `trigger pending`, `open`,
  `complete`, `cancel pending`, `cancelled`, `not cancelled`, and `rejected`,
  plus `filled_quantity`. Unrecognized statuses remain non-terminal in
  FlowTrade's automated pending-order gate.

## Remaining verification

- Place/modify/cancel and order-book behaviour still require sandbox or
  controlled account verification before this adapter is considered live
  ready.
- The public docs allow auto-slicing, but FlowTrade deliberately disables it
  until one-to-many broker order IDs can be persisted and reconciled correctly.
- Market-protection values, stop-limit price selection, partial fills, trigger
  gaps, and cancellation races require broker-specific validation.

## Sources

- [Upstox Place Order V3](https://upstox.com/developer/api-documentation/v3/place-order/)
- [Upstox Modify Order V3](https://upstox.com/developer/api-documentation/v3/modify-order/)
- [Upstox Cancel Order V3](https://upstox.com/developer/api-documentation/v3/cancel-order/)
- [Upstox Get Order Book](https://upstox.com/developer/api-documentation/get-order-book/)
- [Upstox Order Status Appendix](https://upstox.com/developer/api-documentation/appendix/order-status/)
- [Upstox v2 API Deprecation Notice](https://upstox.com/developer/api-documentation/announcements/deprecation-notice-v2/)
