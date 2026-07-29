# FlowTrade Privacy Policy

> **DRAFT — NOT LEGAL ADVICE, NOT YET REVIEWED BY COUNSEL.**
> Written as an engineering-accurate description of what the platform
> actually collects and does with it today, as a starting point for review
> by a lawyer qualified in Indian data protection law (DPDP Act, 2023) and
> a SEBI-registered compliance professional. Do not present this as a final
> policy until reviewed. See `docs/legal/README.md`.

**Last updated:** _[fill in on adoption]_

---

## 1. Who this policy covers

This policy explains what personal data FlowTrade ("we," "us," "our")
collects when you use the FlowTrade platform, why, how long we keep it, and
the rights you have over it under India's Digital Personal Data Protection
Act, 2023 ("DPDP Act"). "You" are a "Data Principal" under that Act; we act
as the "Data Fiduciary" for the personal data described below.

## 2. What we collect

| Category | Examples | Why |
|---|---|---|
| Account data | Name, email, hashed password | Authentication, account identification |
| KYC / identity data | PAN, date of birth | Identity verification required before real-money trading; regulatory compliance |
| Broker connection data | Broker account identifiers; broker credentials, if you opt into the stored-credential flow | Letting FlowTrade place orders through your broker on your instruction |
| Trading data | Orders, executions, positions, strategy configuration, risk settings | Core product function, audit trail, dispute resolution |
| Device / security data | IP address, session and device identifiers, MFA enrollment status | Fraud prevention, account security, abuse detection (e.g. the SSRF and rate-limiting protections built into the platform) |
| Communications | Emails we send you (verification, password reset, alerts) and their delivery status | Account security, product notifications |

We do **not** collect payment card numbers or bank account details directly
— see Section 7.

## 3. How we protect sensitive data

- **PAN and date of birth** are encrypted at rest using AES-256-GCM before
  they are stored; they are decrypted only in memory, only when needed for
  a KYC or compliance operation.
- **Stored broker credentials** (only if you opt into that flow instead of
  the direct broker-login flow) are encrypted at rest with the same
  mechanism and are never logged or returned in any API response in
  plaintext.
- **Passwords** are never stored in plaintext or reversibly encrypted — they
  are hashed with bcrypt.
- **Session tokens**: your refresh token is stored in an `httpOnly` cookie
  that JavaScript cannot read; your access token lives only in memory in
  your browser tab and is discarded on reload. Neither is stored in
  `localStorage`.
- Optional two-factor authentication (TOTP) is available for all accounts
  and mandatory for administrative accounts.

## 4. How we use your data

- To operate your account and let you configure and run trading
  automations.
- To place orders with your connected broker strictly according to the
  strategy rules and risk limits you configured — never for any purpose
  you did not initiate.
- To verify your identity (KYC) where required for real-money features.
- To detect and prevent fraud, abuse, and security incidents.
- To send you account-security emails (verification, password reset), and
  product/risk alerts you've configured (e.g. drawdown or kill-switch
  notifications).
- To comply with applicable law, including recordkeeping obligations that
  may apply to algorithmic trading platforms.

We do not sell your personal data. We do not use your trading data to train
externally-shared models or to trade on our own account.

## 5. Who we share data with

- **Your broker**, to place and manage the orders you've configured — this
  is the core function of the product and happens only for orders you
  authorized (directly or via an automation you deployed and can pause at
  any time).
- **Service providers** who process data on our behalf under contract
  (e.g. email delivery for verification/alerts, cloud hosting/database
  infrastructure). They are bound to use data only to provide the service
  to us.
- **Regulators or law enforcement**, if legally required.
- We do not share your data with third parties for their own marketing
  purposes.

## 6. Data retention

- **Financial and audit records** (orders, executions, risk evaluations,
  audit log entries) are retained in an append-only form and are not
  deleted on request, because they are the record of what actually
  happened to your money and may be required for regulatory or dispute
  purposes. _[Exact retention period to be set per applicable SEBI
  recordkeeping requirements — fill in on legal review.]_
- **Account and profile data** is retained while your account is active
  and for a limited period after closure for legal/audit purposes, then
  deleted or anonymized.
- **Verification and password-reset tokens** are single-use and expire
  automatically (short-lived, minutes to hours) regardless of use.

## 7. Payments

_[FlowTrade does not currently process subscription payments — pricing
tiers have not launched as of this document's drafting. When payment
processing is added, this section will describe the payment processor
used, what FlowTrade does and does not store (typically: nothing — card
data is handled entirely by a PCI-DSS-compliant processor), and update
accordingly.]_

## 8. Your rights under the DPDP Act, 2023

Subject to the Act's conditions and exceptions, you have the right to:

- **Access** a summary of the personal data we hold about you and how it's
  processed.
- **Correct or update** inaccurate or incomplete personal data.
- **Erase** personal data that is no longer necessary for the purpose it
  was collected — except data we are required to retain by law (see
  Section 6, financial/audit records).
- **Withdraw consent** for processing that relies on consent (e.g.
  optional notification emails), without affecting the lawfulness of
  processing already carried out.
- **Nominate** another individual to exercise these rights on your behalf
  in the event of death or incapacity.
- **Grievance redressal**: raise a complaint with us first (Section 10);
  if unresolved, you may approach the Data Protection Board of India.

To exercise these rights, contact us using the details in Section 10. We
will respond within the timeframe required by the Act.

## 9. Children's data

FlowTrade is not directed at, and is not knowingly used by, individuals
under 18. We do not knowingly collect data from minors.

## 10. Contact / Grievance Officer

_[Grievance Officer name, email, and postal address — required under the
DPDP Act — to be filled in before adoption.]_

## 11. Changes to this policy

We will notify you of material changes to this policy in-app or by email
before they take effect.

---

*See also: [Terms of Service](./terms-of-service.md) ·
[Risk Disclosure Document](./risk-disclosure.md)*
