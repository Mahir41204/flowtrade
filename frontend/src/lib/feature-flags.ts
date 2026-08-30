/**
 * Phase 2 feature-flag keys -- must match backend/internal/featureflags.go's
 * constants exactly (string keys, not an enum, so a mismatch fails loudly
 * as "flag never turns on" rather than a compile error; kept in one place
 * here for the same reason the Go side centralizes them: so a typo can't
 * silently drift the two apart).
 */
export const FLAG_CUSTOM_STRATEGY_BUILDER = "phase2.custom_strategy_builder";
export const FLAG_AI_RECOMMENDATIONS = "phase2.ai_recommendations";
export const FLAG_COMMUNITY_STRATEGIES = "phase2.community_strategies";
export const FLAG_IDENTITY_VERIFICATION = "phase2.identity_verification";
export const FLAG_PAID_TRIAL = "phase2.paid_trial";
export const FLAG_SINGLE_STOCK_FUTURES = "phase2.single_stock_futures";
