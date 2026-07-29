# Legal / compliance documents — status

The three documents in this folder (Terms of Service, Privacy Policy, Risk
Disclosure) are **drafts written by an engineering pass through the
codebase**, not finished legal documents. They accurately describe what the
product does today, but they are not a substitute for professional review.

## What's real vs. placeholder

Everything describing *product behavior* (how KYC data is encrypted, how
stop-losses are evaluated, which strategies use simulated fundamentals, how
tokens are stored, what the deployment gates check) was written by reading
the actual implementation and is kept in sync with it as the product
changes. Everything else is a placeholder, marked `_[fill in ...]_` inline:
legal entity name, governing-city jurisdiction, grievance officer contact,
pricing/fee terms, and SEBI registration status.

## Before these are shown to a real (non-test) user

1. **Legal review.** Have a lawyer qualified in Indian contract, technology,
   and data-protection law review all three documents, and a
   SEBI-registered compliance professional review the Risk Disclosure
   Document and the SEBI-registration-status line specifically.
2. **Fill in every placeholder.** Search the three files for `[fill in`
   and `[Grievance` etc. — do not adopt with placeholders still present.
3. **State actual SEBI status accurately.** `risk-disclosure.md` §3 must
   say what RuleForge's real algorithmic-trading self-attestation /
   registration status is at the time it's shown to users — never a status
   that hasn't actually been obtained.
4. **Keep them in sync with the product.** If KYC fields change, if a new
   simulated-fundamentals strategy is added, if the token-storage design
   changes, if pricing launches — update these documents in the same
   change, not as a follow-up.

## Where they're surfaced

Linked from the marketing footer (`frontend/src/routes/index.tsx`) and from
the signup flow. The existing "Not investment advice. For demonstration
only." disclosure stays in place until real SEBI registration is obtained —
these documents make the disclosure *complete*, they don't replace that
line.
