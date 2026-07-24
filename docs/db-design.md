# Database Design Document

## Autonomous Investment & Algorithmic Trading Platform

| | |
|---|---|
| **Document Type** | Database Design Document (DDD) |
| **Target RDBMS** | PostgreSQL 16 (or later) |
| **Source of Truth** | Master Project Description (Parts 1–7) |
| **Author Role** | Principal Database Architect / Enterprise Data Engineer |
| **Status** | Implementation-Ready — v1.0 |
| **Audience** | Backend engineers, DBAs, SRE/Ops, Security, Compliance |

---

## 0. How to Read This Document

This document translates the architectural philosophy of the Master Project Description into a concrete, implementation-ready PostgreSQL schema. It does not introduce new product behavior — every design decision is traceable to a stated principle in the source document (e.g. "financial history should remain permanently auditable," "no duplicate executions," "an order executed twice is considered a critical system failure").

Where the Master Project Description is intentionally abstract (e.g. it never names tables or columns), this document makes the concrete engineering decisions required to satisfy the stated intent, and calls those decisions out explicitly as **Design Decisions**.

Schema is organized by **bounded context** (Section 4), each mapped to its own PostgreSQL schema. Every table in Section 8 (Entity Catalog) follows a fixed template: **Purpose, DDL (columns/types/constraints/PK/FK/indexes), Relationships, Expected Growth, Performance Considerations.**

---

## 1. Database Philosophy

The Master Project Description establishes that the platform is "long-term financial infrastructure," not disposable software, and that correctness must always outrank speed. Six philosophy statements govern every schema decision in this document:

1. **Correctness over convenience.** Every financial state change is atomic and durable before it is considered "done." No table may allow a customer's cash or position state to be ambiguous, even under partial failure.
2. **One authoritative owner per fact.** Every fact in the system (a balance, a position, an order status) has exactly one table that is allowed to be authoritative for it. Every other place that fact appears is either a cache, a projection, or a denormalized read model — and is explicitly labeled as such.
3. **History is permanent.** Financial and audit history is **never** updated or deleted in place. Corrections are modeled as new rows (compensating entries), never as `UPDATE` or `DELETE` on historical fact tables.
4. **The database enforces what the application cannot be trusted to enforce.** Constraints (`CHECK`, `UNIQUE`, `FOREIGN KEY`, `NOT NULL`, exclusion constraints) are the last line of defense against a bug producing an impossible state (duplicate fills, negative buying power, orphaned positions).
5. **Every table is designed for its access pattern, not just its shape.** OLTP tables (orders, positions) are optimized for low-latency point lookups and writes. Analytical/time-series tables (market data, metrics, audit) are optimized for append-heavy writes and range scans, and are partitioned accordingly.
6. **Schema evolves through versioned, reversible migrations — never through manual DDL in production.** See Section 16.

---

## 2. Data Ownership

Data ownership is modeled at the **bounded-context** level (Section 4). Each bounded context owns a PostgreSQL **schema**, and only that context's services are permitted to write to tables within it. Cross-context reads happen through:

- **Synchronous read** of another schema's tables via a narrow, versioned "public" view (rare, latency-tolerant reads only), or
- **Asynchronous projection**, where the owning context publishes a domain event and the consuming context maintains its own denormalized copy (the dominant pattern, consistent with the Master Project Description's event-driven architecture principle).

| Bounded Context | Schema | Owns | Never Owns |
|---|---|---|---|
| Identity & Access | `identity` | Users, credentials, sessions, admin accounts, RBAC | Investment profile, portfolio data |
| Customer Profile | `customer` | Personal/investment/risk profile, notification preferences, consent | Authentication secrets, trading data |
| Broker Integration | `broker` | Broker connections, credentials (encrypted), sync status | Order/execution data |
| Market Data | `market` | Instruments, exchanges, calendars, price history | Anything customer-specific |
| Strategy Marketplace | `strategy` | Strategy catalog, versions, verification, reviews | Per-user activation state |
| Strategy Deployment | `deployment` | Per-user strategy activation & configuration | Strategy catalog content, order execution |
| Trading Engine | `trading` | Orders, executions, order state, risk decisions | Strategy definitions, broker credentials |
| Portfolio | `portfolio` | Positions, cash ledger, P&L, snapshots | Order placement logic |
| Simulation | `simulation` | Backtests, paper-trading result sets | Live capital |
| Risk | `risk` | Risk rule definitions & assignments | Order execution |
| Notification | `notification` | Templates, delivery log, preferences (read model) | Source events |
| Audit & Compliance | `audit` | Immutable audit trail, admin action log | Business state |
| Operations | `ops` | Incidents, alerts, feature flags, health metrics | Customer/financial data |
| Platform | `platform` | Migration history, reference/lookup tables shared read-only | — |

**Design Decision D-1:** Ownership is enforced at the database level via PostgreSQL role grants (Section 24), not merely by convention — the `trading_svc` role, for example, has no `INSERT`/`UPDATE`/`DELETE` grant on `customer.*` or `broker.broker_credentials`.


---

## 3. Bounded Contexts

Bounded contexts mirror the three applications and internal services described in the Master Project Description (Customer Portal, Trading Engine, Administration & Operations Platform), decomposed to the granularity needed for independent schema ownership and future service extraction.

```mermaid
flowchart TB
    subgraph CustomerPortal["Customer Portal (public-facing)"]
        IDN[identity]
        CUS[customer]
        NOT[notification]
    end
    subgraph TradingEngine["Trading Engine (private network only)"]
        BRK[broker]
        MKT[market]
        STR[strategy]
        DEP[deployment]
        TRD[trading]
        PRT[portfolio]
        SIM[simulation]
        RSK[risk]
    end
    subgraph AdminOps["Administration & Operations Platform"]
        OPS[ops]
        AUD[audit]
    end
    IDN --> CUS
    CUS --> DEP
    STR --> DEP
    DEP --> TRD
    BRK --> TRD
    RSK --> TRD
    TRD --> PRT
    MKT --> TRD
    TRD --> AUD
    DEP --> AUD
    IDN --> AUD
    TRD --> NOT
    PRT --> NOT
```

**Design Decision D-2:** Bounded contexts start as schemas within **one physical PostgreSQL cluster** (Stage 1 — Foundation, per the Master Project Description's product evolution stages). Because ownership is already enforced at the schema/role level, any context can be extracted into its own physical cluster later (Stage 2+) with no application-level rework — only a change to connection routing. This directly satisfies the source document's "modularity over convenience" and "scale independently" principles without over-engineering for Day 1 volumes.

---

## 4. Database Architecture

### 4.1 Cluster Topology

```
                     ┌────────────────────┐
                     │   PgBouncer (txn)  │   ← connection pooling, per-service pools
                     └─────────┬──────────┘
                               │
                 ┌─────────────┴─────────────┐
                 │      PRIMARY (writer)      │  single-writer, all schemas
                 │  PostgreSQL 16, RF=3 WAL   │
                 └─────────────┬─────────────┘
             streaming replication (async, hot-standby)
        ┌──────────────────────┼──────────────────────┐
        │                      │                      │
 ┌──────┴──────┐        ┌──────┴──────┐        ┌───────┴──────┐
 │ Read Replica │        │ Read Replica │        │  DR Replica  │
 │ (reporting/  │        │ (customer    │        │ (cross-region│
 │  analytics)  │        │  portal read)│        │  standby)    │
 └─────────────┘        └─────────────┘        └──────────────┘
```

- **Single logical database, multiple schemas** — not one database per context — so that cross-context foreign keys can exist where genuinely justified (e.g. `deployment.strategy_activations.broker_account_id → broker.broker_accounts.id`), while still enforcing ownership through GRANT/REVOKE.
- **PgBouncer in transaction-pooling mode**, with a dedicated pool per service role, so the Trading Engine's connection behavior can never starve the Customer Portal (fault isolation principle).
- **Synchronous replication is not used** for the primary→replica path (async is sufficient given replicas are read-only); however, **synchronous commit within the primary** is mandatory for all `trading` and `portfolio` schema transactions (see Section 21).

### 4.2 Extensions

| Extension | Purpose |
|---|---|
| `pgcrypto` | `gen_random_uuid()`, encryption helpers for column-level encryption of broker tokens |
| `pg_stat_statements` | Query performance telemetry (feeds the Ops platform per "every subsystem should expose telemetry") |
| `pg_partman` | Automated partition creation/retention for time-series & audit tables |
| `btree_gist` | Exclusion constraints (e.g. preventing overlapping strategy activation windows) |
| `pg_repack` (maintenance tool, not in-DB) | Online table bloat management without long locks |

### 4.3 Naming & Design Conventions

- Schemas and tables: `snake_case`, singular schema / plural table (`trading.orders`).
- Every table has a surrogate primary key `id UUID PRIMARY KEY DEFAULT gen_random_uuid()` — UUIDs are used platform-wide because IDs are frequently created client-side/optimistically (e.g. idempotency), exposed in APIs, and must never leak sequential business volume (a security concern called out in the source document).
- Every mutable table has `created_at TIMESTAMPTZ NOT NULL DEFAULT now()` and `updated_at TIMESTAMPTZ NOT NULL DEFAULT now()` (maintained by trigger, Section 10 pattern below).
- Every mutable table involved in concurrent writes has `version INTEGER NOT NULL DEFAULT 1` for optimistic locking (Section 23).
- Money is **never** `FLOAT`/`DOUBLE PRECISION`. All monetary and quantity columns use `NUMERIC(p,s)` with an explicit scale (Section 20).
- All timestamps are `TIMESTAMPTZ`, stored in UTC; the application layer converts to the user's stored timezone (`customer.profiles.timezone`).
- Enumerations are implemented as PostgreSQL `CHECK` constraints against a `TEXT` column rather than native `ENUM` types, because native enums require an `ALTER TYPE` migration (harder to do online) whereas a check constraint can be altered inside a normal migration — chosen deliberately for the "every deployment should minimize service disruption" principle.
- Immutable/append-only tables (audit, executions, order state transitions, cash ledger) have **no `updated_at`, no `UPDATE` grants, and no `DELETE` grants** for application roles — enforced at the GRANT level, not just by convention.


---

## 5. Logical Database Design

The logical model groups entities into fourteen subject areas. Cardinalities below are the contract enforced by foreign keys and constraints in Section 8.

| # | Subject Area | Core Entities | Key Cardinalities |
|---|---|---|---|
| 1 | Identity & Access | User, Credential, MFA Device, Session, Admin User, Role, Permission | 1 User : N Sessions; 1 User : 0..N MFA Devices |
| 2 | Customer Profile | Profile, Investment Profile, Risk Preferences, Notification Preferences, Agreement Acceptance | 1 User : 1 Profile : 1 Investment Profile : 1 Risk Preferences |
| 3 | Broker Integration | Broker, Broker Account, Broker Credential, Broker Sync Log | 1 User : N Broker Accounts; 1 Broker Account : 1 Broker Credential |
| 4 | Market Data | Exchange, Instrument, Market Calendar, Price Bar | 1 Exchange : N Instruments; 1 Instrument : N Price Bars |
| 5 | Strategy Marketplace | Strategy, Strategy Version, Category, Parameter Definition, Verification, Review | 1 Strategy : N Versions; N Strategies : N Categories |
| 6 | Strategy Deployment | Strategy Activation, Activation Parameter, Activation Risk Limit | 1 User : N Activations; 1 Activation : N Parameters |
| 7 | Trading Engine | Order, Order State Transition, Execution, Risk Evaluation | 1 Activation : N Orders; 1 Order : N Executions; 1 Order : N State Transitions |
| 8 | Portfolio | Position, Position History, Cash Ledger Entry, Portfolio Snapshot, Realized P&L | 1 Broker Account : N Positions; 1 Broker Account : N Cash Ledger Entries |
| 9 | Simulation | Backtest Run, Backtest Trade, Paper Trading (shares Trading/Portfolio via `environment`) | 1 Strategy Version : N Backtest Runs |
| 10 | Risk Management | Risk Rule, Risk Rule Assignment | N Risk Rules : N Activations |
| 11 | Notification | Notification, Notification Template | 1 User : N Notifications |
| 12 | Audit & Compliance | Audit Log Entry, Admin Action Log Entry | Polymorphic reference to any entity |
| 13 | Operations | Incident, Alert, Feature Flag, Broker Health Metric | 1 Incident : N Alerts |
| 14 | Platform/Migration | Schema Migration | — |

---

## 6. Physical Database Design

### 6.1 Schemas & Roles Matrix

| Schema | Owning Role (DDL) | Read/Write Service Role | Read-Only Role |
|---|---|---|---|
| `identity` | `identity_owner` | `identity_svc` | `readonly_reporting` |
| `customer` | `customer_owner` | `customer_svc` | `readonly_reporting`, `support_ro` |
| `broker` | `broker_owner` | `broker_svc`, `trading_svc` (accounts only) | — (credentials never readable in plaintext, see 24.3) |
| `market` | `market_owner` | `market_svc` | `readonly_reporting`, `trading_svc` (read-only) |
| `strategy` | `strategy_owner` | `strategy_svc` | `readonly_reporting`, `deployment_svc` (read-only) |
| `deployment` | `deployment_owner` | `deployment_svc` | `trading_svc` (read-only) |
| `trading` | `trading_owner` | `trading_svc` | `readonly_reporting`, `ops_svc` (read-only) |
| `portfolio` | `portfolio_owner` | `trading_svc` | `readonly_reporting`, `customer_svc` (read-only) |
| `simulation` | `simulation_owner` | `simulation_svc` | `readonly_reporting` |
| `risk` | `risk_owner` | `risk_svc` | `trading_svc` (read-only) |
| `notification` | `notification_owner` | `notification_svc` | `readonly_reporting` |
| `audit` | `audit_owner` | *(append-only via `audit_writer`, no service has UPDATE/DELETE)* | `security_ro`, `compliance_ro` |
| `ops` | `ops_owner` | `ops_svc` | `readonly_reporting` |
| `platform` | superuser/migration role only | — | all roles (read-only reference data) |

### 6.2 Tablespace & Storage Strategy

- **`pg_default`** — all OLTP tables (identity, customer, broker, strategy, deployment, trading, portfolio, risk, notification metadata) on standard SSD-backed storage.
- **`ts_timeseries`** — dedicated tablespace (separate high-throughput volume) for `market.price_bars`, `ops.broker_health_metrics`, `audit.audit_log`: append-heavy, sequential-write-dominant tables benefit from being isolated from random-write OLTP I/O contention.
- **`ts_archive`** — cold storage tier (cheaper, higher-latency-tolerant volume) for detached partitions of historical tables (Section 13/14).

### 6.3 Sizing Baseline (Year 1 planning assumptions)

| Assumption | Value |
|---|---|
| Registered users, end of Year 1 | 250,000 |
| Users with automation enabled | 40% (~100,000) |
| Avg. active strategy activations / automated user | 1.8 |
| Avg. orders / active activation / day | 3 |
| Avg. price bars ingested / instrument / day (1-min bars, extended hours) | ~960 |
| Tracked instruments | 8,000 |
| Audit events / day (all sources) | ~15,000,000 |

These assumptions drive the **Expected Growth** figures in each table definition in Section 8, and directly justify the partitioning decisions in Section 13.


---

## 7. Cross-Cutting Table Pattern

Before the catalog, one trigger is defined once and reused by every mutable table to maintain `updated_at` and enforce optimistic locking together:

```sql
CREATE OR REPLACE FUNCTION platform.tg_touch_and_bump_version()
RETURNS TRIGGER AS $$
BEGIN
    NEW.updated_at := now();
    NEW.version := OLD.version + 1;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

-- Applied per table as:
-- CREATE TRIGGER trg_touch_<table> BEFORE UPDATE ON <schema>.<table>
--   FOR EACH ROW EXECUTE FUNCTION platform.tg_touch_and_bump_version();
```

Every `CREATE TABLE` statement below that includes `version` and `updated_at` is assumed to carry this trigger; it is omitted per-table to avoid repetition and listed explicitly only where it deviates.

---

## 8. Entity Catalog (Complete Entity Definitions)

### 8.1 Schema: `identity`

```mermaid
erDiagram
    USERS ||--o{ USER_CREDENTIALS : has
    USERS ||--o{ MFA_DEVICES : enrolls
    USERS ||--o{ USER_SESSIONS : opens
    USERS ||--o{ OAUTH_IDENTITIES : links
    ADMIN_USERS ||--o{ ADMIN_USER_ROLES : assigned
    ROLES ||--o{ ADMIN_USER_ROLES : grants
    ROLES ||--o{ ROLE_PERMISSIONS : composed_of
    PERMISSIONS ||--o{ ROLE_PERMISSIONS : included_in
```

#### 8.1.1 `identity.users`

**Purpose:** The single authoritative record of a platform user (customer). This is the root identity that every other bounded context references by `user_id`; it deliberately holds **no** investment/profile data (owned by `customer` schema) — only what is required to authenticate and identify the account.

```sql
CREATE TABLE identity.users (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email               CITEXT NOT NULL,
    email_verified_at   TIMESTAMPTZ,
    phone_number        TEXT,
    phone_verified_at   TIMESTAMPTZ,
    status              TEXT NOT NULL DEFAULT 'pending_verification',
    failed_login_count  SMALLINT NOT NULL DEFAULT 0,
    locked_until        TIMESTAMPTZ,
    last_login_at       TIMESTAMPTZ,
    last_login_ip       INET,
    deleted_at          TIMESTAMPTZ,               -- soft delete (Section 15)
    version             INTEGER NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_users_status CHECK (status IN
        ('pending_verification','active','suspended','disabled','closed'))
);

CREATE UNIQUE INDEX uq_users_email_active ON identity.users (email)
    WHERE deleted_at IS NULL;
CREATE INDEX ix_users_status ON identity.users (status) WHERE deleted_at IS NULL;
CREATE INDEX ix_users_last_login ON identity.users (last_login_at);
```

- **Relationships:** Parent of `identity.user_credentials`, `identity.mfa_devices`, `identity.user_sessions`, `identity.oauth_identities`, `customer.profiles` (1:1), `broker.broker_accounts` (1:N), `deployment.strategy_activations` (1:N), `notification.notifications` (1:N). Referenced platform-wide as `user_id`.
- **Expected Growth:** ~250K rows Year 1, low row-byte-width, append-mostly with occasional status updates — negligible storage growth driver (<1 GB/year).
- **Performance:** Partial unique index on `email` (excluding soft-deleted) supports login lookups in O(log n); `CITEXT` avoids application-side case-folding bugs. No partitioning needed at this scale.

#### 8.1.2 `identity.user_credentials`

**Purpose:** Stores password hashes and password lifecycle metadata, separated from `users` so that the high-value credential table can carry stricter row-level security and audit policies without widening the hot `users` table.

```sql
CREATE TABLE identity.user_credentials (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    password_hash       TEXT NOT NULL,             -- argon2id, application-computed
    password_algo       TEXT NOT NULL DEFAULT 'argon2id',
    must_change         BOOLEAN NOT NULL DEFAULT false,
    previous_hashes     TEXT[] NOT NULL DEFAULT '{}',   -- last N hashes, reuse prevention
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_user_credentials_user UNIQUE (user_id)
);
CREATE INDEX ix_user_credentials_user ON identity.user_credentials (user_id);
```

- **Relationships:** 1:1 with `identity.users`.
- **Expected Growth:** Mirrors `users` (~250K rows Year 1). Row updates only on password change — low write volume.
- **Performance:** Never joined into hot read paths (login flow reads exactly one row by `user_id`). No secrets are ever cached (Section 30).

#### 8.1.3 `identity.mfa_devices`

**Purpose:** Enrolled multi-factor authentication factors (TOTP, WebAuthn, SMS), directly satisfying the source document's "multi-factor authentication enrollment" onboarding requirement.

```sql
CREATE TABLE identity.mfa_devices (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    device_type     TEXT NOT NULL,
    secret_encrypted BYTEA NOT NULL,               -- pgcrypto, envelope-encrypted
    label           TEXT,
    is_primary      BOOLEAN NOT NULL DEFAULT false,
    last_used_at    TIMESTAMPTZ,
    disabled_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_mfa_device_type CHECK (device_type IN ('totp','webauthn','sms','recovery_code'))
);
CREATE INDEX ix_mfa_devices_user ON identity.mfa_devices (user_id) WHERE disabled_at IS NULL;
CREATE UNIQUE INDEX uq_mfa_one_primary ON identity.mfa_devices (user_id)
    WHERE is_primary = true AND disabled_at IS NULL;
```

- **Relationships:** N:1 to `identity.users`.
- **Expected Growth:** ~1.3 devices/user average → ~325K rows Year 1. Negligible.
- **Performance:** Partial unique index guarantees at most one primary factor per user without a table-level lock.

#### 8.1.4 `identity.user_sessions`

**Purpose:** Tracks active/expired authentication sessions for revocation, device recognition, and "session expiration" / "session revocation" requirements.

```sql
CREATE TABLE identity.user_sessions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    refresh_token_hash TEXT NOT NULL,
    device_fingerprint TEXT,
    ip_address      INET NOT NULL,
    user_agent      TEXT,
    issued_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at      TIMESTAMPTZ NOT NULL,
    revoked_at      TIMESTAMPTZ,
    revoked_reason  TEXT
) PARTITION BY RANGE (issued_at);

CREATE INDEX ix_sessions_user_active ON identity.user_sessions (user_id)
    WHERE revoked_at IS NULL;
CREATE UNIQUE INDEX uq_sessions_token_hash ON identity.user_sessions (refresh_token_hash);
```

- **Relationships:** N:1 to `identity.users`.
- **Expected Growth:** High-volume, append-only, short-lived — ~5–10 sessions/user/month → ~2M rows/year at 250K users. **Partitioned monthly** (Section 13) and pruned per Section 14.
- **Performance:** Monthly partitions keep the "active sessions" partial index small (old partitions contain only expired/revoked rows and are excluded from the hot working set).

#### 8.1.5 `identity.oauth_identities`

**Purpose:** Links a user to external OAuth providers (source document: "OAuth providers" under Authentication Philosophy).

```sql
CREATE TABLE identity.oauth_identities (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    provider        TEXT NOT NULL,
    provider_user_id TEXT NOT NULL,
    linked_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_oauth_provider_identity UNIQUE (provider, provider_user_id)
);
CREATE INDEX ix_oauth_identities_user ON identity.oauth_identities (user_id);
```

- **Relationships:** N:1 to `identity.users`.
- **Expected Growth:** Low; optional per user.
- **Performance:** Unique composite index doubles as the lookup path during OAuth callback.

#### 8.1.6 `identity.admin_users`, `identity.roles`, `identity.permissions`, `identity.role_permissions`, `identity.admin_user_roles`

**Purpose:** Implements the strict RBAC described for the Administration & Operations Platform ("no administrator should automatically receive unrestricted access," Principle of Least Privilege, roles: Customer Support, Trading Operations, Infrastructure Operations, Security Operations, Platform Administrators, Super Administrators).

```sql
CREATE TABLE identity.admin_users (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    email           CITEXT NOT NULL UNIQUE,
    display_name    TEXT NOT NULL,
    status          TEXT NOT NULL DEFAULT 'active',
    mfa_required    BOOLEAN NOT NULL DEFAULT true,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_admin_status CHECK (status IN ('active','suspended','disabled'))
);

CREATE TABLE identity.roles (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code            TEXT NOT NULL UNIQUE,      -- e.g. 'customer_support', 'security_operations'
    description     TEXT NOT NULL,
    is_super        BOOLEAN NOT NULL DEFAULT false,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE identity.permissions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code            TEXT NOT NULL UNIQUE,      -- e.g. 'customer.view', 'infra.deploy'
    description     TEXT NOT NULL
);

CREATE TABLE identity.role_permissions (
    role_id         UUID NOT NULL REFERENCES identity.roles(id) ON DELETE CASCADE,
    permission_id   UUID NOT NULL REFERENCES identity.permissions(id) ON DELETE CASCADE,
    PRIMARY KEY (role_id, permission_id)
);

CREATE TABLE identity.admin_user_roles (
    admin_user_id   UUID NOT NULL REFERENCES identity.admin_users(id) ON DELETE CASCADE,
    role_id         UUID NOT NULL REFERENCES identity.roles(id) ON DELETE CASCADE,
    granted_by      UUID NOT NULL REFERENCES identity.admin_users(id),
    granted_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (admin_user_id, role_id)
);
CREATE INDEX ix_admin_user_roles_admin ON identity.admin_user_roles (admin_user_id);
```

- **Relationships:** Classic RBAC many-to-many via junction tables; every grant/revoke on `admin_user_roles` is mirrored into `audit.admin_action_log` by application code within the same transaction (Section 18).
- **Expected Growth:** Tiny (hundreds of admin users, low tens of roles/permissions). Not a growth concern.
- **Performance:** Fully cached in application memory / Redis (Section 30) since it changes rarely and is read on every admin request — the database remains the source of truth but is not on the per-request hot path.


### 8.2 Schema: `customer`

```mermaid
erDiagram
    USERS ||--|| PROFILES : has
    PROFILES ||--|| INVESTMENT_PROFILES : has
    PROFILES ||--|| RISK_PREFERENCES : has
    PROFILES ||--o{ NOTIFICATION_PREFERENCES : configures
    USERS ||--o{ AGREEMENT_ACCEPTANCES : accepts
```

#### 8.2.1 `customer.profiles`

**Purpose:** Personal information layer of the user profile ("the central source of truth for every personalized platform decision" per the source document) — identity/contact metadata, distinct from authentication (`identity`) and from investment-specific data (below).

```sql
CREATE TABLE customer.profiles (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    first_name          TEXT NOT NULL,
    last_name           TEXT NOT NULL,
    date_of_birth       DATE,
    country_of_residence TEXT NOT NULL,       -- ISO 3166-1 alpha-2
    timezone            TEXT NOT NULL DEFAULT 'UTC',
    preferred_language  TEXT NOT NULL DEFAULT 'en',
    identity_verification_status TEXT NOT NULL DEFAULT 'not_started',
    identity_verified_at TIMESTAMPTZ,
    version             INTEGER NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_profiles_user UNIQUE (user_id),
    CONSTRAINT chk_profiles_iv_status CHECK (identity_verification_status IN
        ('not_started','pending','verified','rejected','expired'))
);
CREATE INDEX ix_profiles_iv_status ON customer.profiles (identity_verification_status);
```

- **Relationships:** 1:1 with `identity.users`; parent of `investment_profiles`, `risk_preferences`, `notification_preferences`.
- **Expected Growth:** 1:1 with users (~250K Year 1). Low churn.
- **Performance:** `identity_verification_status` index supports the compliance/KYC operational queue. No partitioning required at this scale.

#### 8.2.2 `customer.investment_profiles`

**Purpose:** Captures onboarding data driving strategy recommendations: objectives, experience level, preferred markets/sectors — directly implementing the "Investment Information" fields listed in the source document.

```sql
CREATE TABLE customer.investment_profiles (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id          UUID NOT NULL REFERENCES customer.profiles(id) ON DELETE CASCADE,
    investment_objectives TEXT[] NOT NULL DEFAULT '{}',
    experience_level    TEXT NOT NULL DEFAULT 'beginner',
    preferred_markets   TEXT[] NOT NULL DEFAULT '{}',
    preferred_sectors   TEXT[] NOT NULL DEFAULT '{}',
    preferred_asset_classes TEXT[] NOT NULL DEFAULT '{}',
    long_term_goals     TEXT,
    version             INTEGER NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_investment_profiles_profile UNIQUE (profile_id),
    CONSTRAINT chk_experience_level CHECK (experience_level IN ('beginner','intermediate','advanced'))
);
```

- **Relationships:** 1:1 with `customer.profiles`.
- **Expected Growth:** 1:1 with profiles. Updated occasionally (users revisit objectives).
- **Performance:** Read on marketplace personalization; cached per-user in application layer with short TTL (Section 30).

#### 8.2.3 `customer.risk_preferences`

**Purpose:** Stores the customer's declared risk tolerance and hard limits, which the Risk Engine (schema `risk`) reads at evaluation time — required by the source document's "risk tolerance assessment" and "Risk Preferences" fields (maximum allocation, acceptable volatility, maximum daily loss, maximum position size, maximum exposure, diversification preferences).

```sql
CREATE TABLE customer.risk_preferences (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id              UUID NOT NULL REFERENCES customer.profiles(id) ON DELETE CASCADE,
    risk_tolerance          TEXT NOT NULL DEFAULT 'moderate',
    max_allocation_pct      NUMERIC(5,2) NOT NULL DEFAULT 100.00,
    max_daily_loss_pct      NUMERIC(5,2),
    max_position_size_pct   NUMERIC(5,2),
    max_exposure_pct        NUMERIC(5,2),
    diversification_required BOOLEAN NOT NULL DEFAULT true,
    version                 INTEGER NOT NULL DEFAULT 1,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_risk_prefs_profile UNIQUE (profile_id),
    CONSTRAINT chk_risk_tolerance CHECK (risk_tolerance IN ('conservative','moderate','aggressive')),
    CONSTRAINT chk_risk_pct_bounds CHECK (
        max_allocation_pct BETWEEN 0 AND 100 AND
        (max_daily_loss_pct IS NULL OR max_daily_loss_pct BETWEEN 0 AND 100) AND
        (max_position_size_pct IS NULL OR max_position_size_pct BETWEEN 0 AND 100) AND
        (max_exposure_pct IS NULL OR max_exposure_pct BETWEEN 0 AND 100)
    )
);
```

- **Relationships:** 1:1 with `customer.profiles`; read (never written) by `risk.risk_rule_assignments` evaluation logic and copied into `deployment.activation_risk_limits` at activation time (Design Decision D-3 below).
- **Expected Growth:** 1:1 with profiles.
- **Performance:** `CHECK` constraints prevent an invalid percentage from ever being persisted — the database itself is a risk control, consistent with "risk rules must never be hardcoded" but must always be *validated*.

> **Design Decision D-3 (Denormalization):** When a user activates a strategy, the applicable risk limits are **copied** into `deployment.activation_risk_limits` at activation time rather than joined live from `customer.risk_preferences` at every order evaluation. This is intentional denormalization: it guarantees that changing a global risk preference does not retroactively and silently alter the risk envelope of an already-authorized, in-flight automated strategy — consistent with the source document's transparency principle ("users should always know... which risk controls were applied"). Changing global risk preferences requires the user to explicitly re-authorize existing activations, which re-copies the values. See Section 12.

#### 8.2.4 `customer.notification_preferences`

**Purpose:** Per-category notification channel opt-in, implementing "Notification preferences should be configurable independently for every category."

```sql
CREATE TABLE customer.notification_preferences (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    profile_id      UUID NOT NULL REFERENCES customer.profiles(id) ON DELETE CASCADE,
    category        TEXT NOT NULL,
    channel         TEXT NOT NULL,
    enabled         BOOLEAN NOT NULL DEFAULT true,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_notif_pref UNIQUE (profile_id, category, channel),
    CONSTRAINT chk_notif_channel CHECK (channel IN ('email','browser','mobile_push','sms','webhook'))
);
CREATE INDEX ix_notif_pref_profile ON customer.notification_preferences (profile_id);
```

- **Relationships:** N:1 to `customer.profiles`.
- **Expected Growth:** ~15 category×channel rows/user → ~3.75M rows at 250K users. Small, static rows.
- **Performance:** Fully covered by the composite unique index; read into cache on notification dispatch (Section 30).

#### 8.2.5 `customer.agreement_acceptances`

**Purpose:** Immutable record of legal agreement / consent acceptance ("acceptance of required agreements," "automated trading authorization," and the Regulatory Readiness requirement for "customer consent management"). This table is append-only for compliance defensibility.

```sql
CREATE TABLE customer.agreement_acceptances (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id         UUID NOT NULL REFERENCES identity.users(id),
    agreement_code  TEXT NOT NULL,          -- e.g. 'terms_of_service_v3', 'auto_trading_authorization_v1'
    agreement_version TEXT NOT NULL,
    accepted_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    ip_address      INET NOT NULL,
    document_hash   TEXT NOT NULL           -- SHA-256 of the exact document text shown to the user
);
CREATE INDEX ix_agreement_acceptances_user ON customer.agreement_acceptances (user_id);
CREATE INDEX ix_agreement_acceptances_code ON customer.agreement_acceptances (agreement_code);
```

- **Relationships:** N:1 to `identity.users`. No `UPDATE`/`DELETE` grants exist for any application role — this is a compliance record.
- **Expected Growth:** Several rows per user over the account lifetime (~5–10) → ~1.5–2.5M rows Year 1, growing steadily; never pruned (Section 31 — retained for the full regulatory retention window regardless of account closure).
- **Performance:** Small, append-only, indexed on both lookup paths; no update contention possible.


### 8.3 Schema: `broker`

```mermaid
erDiagram
    USERS ||--o{ BROKER_ACCOUNTS : connects
    BROKERS ||--o{ BROKER_ACCOUNTS : type_of
    BROKER_ACCOUNTS ||--|| BROKER_CREDENTIALS : secured_by
    BROKER_ACCOUNTS ||--o{ BROKER_SYNC_LOG : synchronizes
```

#### 8.3.1 `broker.brokers`

**Purpose:** Reference catalog of supported broker integrations — the concrete realization of "brokers should be abstracted through standardized adapters."

```sql
CREATE TABLE broker.brokers (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code            TEXT NOT NULL UNIQUE,      -- e.g. 'alpaca', 'ibkr'
    display_name    TEXT NOT NULL,
    adapter_version TEXT NOT NULL,
    supported_asset_classes TEXT[] NOT NULL DEFAULT '{}',
    status          TEXT NOT NULL DEFAULT 'active',
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_broker_status CHECK (status IN ('active','degraded','maintenance','deprecated'))
);
```
- **Relationships:** Parent of `broker.broker_accounts`.
- **Expected Growth:** Tens of rows. Reference data, cached in full (Section 30).
- **Performance:** Not a hot table; trivial.

#### 8.3.2 `broker.broker_accounts`

**Purpose:** A customer's connection to a specific broker — the object referenced by trading/portfolio as "where does this order execute and where do these holdings live."

```sql
CREATE TABLE broker.broker_accounts (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id             UUID NOT NULL REFERENCES identity.users(id) ON DELETE CASCADE,
    broker_id           UUID NOT NULL REFERENCES broker.brokers(id),
    external_account_id TEXT NOT NULL,       -- broker's own account identifier
    account_label       TEXT,
    authorization_status TEXT NOT NULL DEFAULT 'pending',
    sync_status         TEXT NOT NULL DEFAULT 'never_synced',
    last_synced_at      TIMESTAMPTZ,
    connected_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    disconnected_at     TIMESTAMPTZ,
    version             INTEGER NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_broker_account_external UNIQUE (broker_id, external_account_id),
    CONSTRAINT chk_auth_status CHECK (authorization_status IN ('pending','authorized','revoked','expired')),
    CONSTRAINT chk_sync_status CHECK (sync_status IN ('never_synced','synced','syncing','error'))
);
CREATE INDEX ix_broker_accounts_user ON broker.broker_accounts (user_id) WHERE disconnected_at IS NULL;
CREATE INDEX ix_broker_accounts_sync_status ON broker.broker_accounts (sync_status);
```

- **Relationships:** N:1 to `identity.users` and `broker.brokers`; parent of `broker.broker_credentials` (1:1), `portfolio.positions`, `portfolio.cash_ledger`, `trading.orders` (all N:1 back to this table).
- **Expected Growth:** ~1.3 accounts/user average → ~325K rows Year 1. Low write volume outside `sync_status`/`last_synced_at` churn.
- **Performance:** Partial index on active accounts keeps the "which accounts need syncing" scheduler query cheap. `sync_status` updates are frequent (per sync cycle) — kept on a narrow row to minimize write amplification versus storing sync metadata inline on a wider table.

#### 8.3.3 `broker.broker_credentials`

**Purpose:** Stores encrypted OAuth tokens / API keys per broker connection. Isolated into its own table so that the highest-sensitivity secret material in the entire platform ("broker credentials," explicitly called out as never to be exposed) can carry the tightest possible access grants, independent of the broader `broker_accounts` read pattern.

```sql
CREATE TABLE broker.broker_credentials (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    broker_account_id       UUID NOT NULL REFERENCES broker.broker_accounts(id) ON DELETE CASCADE,
    access_token_encrypted  BYTEA NOT NULL,     -- envelope-encrypted via KMS-backed key (Section 24)
    refresh_token_encrypted BYTEA,
    token_expires_at        TIMESTAMPTZ,
    encryption_key_id       TEXT NOT NULL,      -- KMS key version, enables key rotation
    rotated_at               TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_broker_credentials_account UNIQUE (broker_account_id)
);
REVOKE ALL ON broker.broker_credentials FROM PUBLIC;
-- Only broker_svc has SELECT/INSERT/UPDATE; no role ever has broad SELECT; no cross-schema view exposes plaintext.
```

- **Relationships:** 1:1 with `broker.broker_accounts`.
- **Expected Growth:** 1:1 with accounts. Rotated on token refresh (frequent updates, e.g. hourly for short-lived OAuth tokens) — narrow table minimizes bloat from this churn versus embedding secrets in the wider `broker_accounts` row.
- **Performance:** Never joined into analytical queries; accessed only by the Broker Adapter Layer via single-row lookup by `broker_account_id`. `pg_stat_statements` monitoring flags any unexpected access pattern against this table as a security signal (feeds `ops`).

#### 8.3.4 `broker.broker_sync_log`

**Purpose:** Operational history of synchronization attempts, feeding "Broker Operations" monitoring (API availability, latency, error rate) in the Administration Platform.

```sql
CREATE TABLE broker.broker_sync_log (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    broker_account_id   UUID NOT NULL REFERENCES broker.broker_accounts(id) ON DELETE CASCADE,
    started_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    completed_at        TIMESTAMPTZ,
    outcome             TEXT NOT NULL DEFAULT 'in_progress',
    latency_ms          INTEGER,
    error_code          TEXT,
    error_detail        TEXT
) PARTITION BY RANGE (started_at);

CREATE INDEX ix_broker_sync_log_account ON broker.broker_sync_log (broker_account_id, started_at DESC);
```

- **Relationships:** N:1 to `broker.broker_accounts`.
- **Expected Growth:** High-volume, append-only (sync every few minutes per active account) → tens of millions of rows/year at scale. **Partitioned monthly**, aggressively archived (Section 14) — this is operational telemetry, not a financial record, so it can be summarized-and-dropped after its retention window.
- **Performance:** All reads are recent-window ("last N sync attempts for this account" or "error rate in the last hour across all accounts") — partition pruning keeps both patterns fast without scanning historical partitions.


### 8.4 Schema: `market`

```mermaid
erDiagram
    EXCHANGES ||--o{ INSTRUMENTS : lists
    EXCHANGES ||--o{ MARKET_CALENDARS : defines_sessions
    INSTRUMENTS ||--o{ PRICE_BARS : has_history
```

#### 8.4.1 `market.exchanges`

**Purpose:** Reference data for exchanges, required by the scheduler's "exchange calendars, time zones, holiday awareness" and by strategies' "supported exchanges."

```sql
CREATE TABLE market.exchanges (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code        TEXT NOT NULL UNIQUE,      -- e.g. 'NASDAQ', 'NYSE'
    name        TEXT NOT NULL,
    country     TEXT NOT NULL,
    timezone    TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
- **Relationships:** Parent of `market.instruments`, `market.market_calendars`.
- **Expected Growth:** Tens of rows. Static reference data, fully cached.

#### 8.4.2 `market.instruments`

**Purpose:** Tradable security master (the "what" of every order/position).

```sql
CREATE TABLE market.instruments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    exchange_id     UUID NOT NULL REFERENCES market.exchanges(id),
    symbol          TEXT NOT NULL,
    asset_class     TEXT NOT NULL,
    name            TEXT NOT NULL,
    currency        TEXT NOT NULL DEFAULT 'USD',
    is_tradable     BOOLEAN NOT NULL DEFAULT true,
    listed_at       DATE,
    delisted_at     DATE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_instrument_symbol_exchange UNIQUE (exchange_id, symbol),
    CONSTRAINT chk_asset_class CHECK (asset_class IN
        ('equity','etf','mutual_fund','option','future','crypto','fx'))
);
CREATE INDEX ix_instruments_symbol ON market.instruments (symbol);
CREATE INDEX ix_instruments_tradable ON market.instruments (is_tradable) WHERE is_tradable;
```

- **Relationships:** N:1 to `market.exchanges`; referenced (N:1) from `market.price_bars`, `portfolio.positions`, `trading.orders`.
- **Expected Growth:** ~8,000 instruments Year 1 (baseline assumption), growing slowly (hundreds/year via new listings and future asset classes per the Long-Term Product Evolution roadmap — options, futures, crypto, FX).
- **Performance:** Symbol lookups are the single hottest read in the entire schema (every strategy evaluation, every order ticket); both indexes are small enough to remain fully resident in shared_buffers.

#### 8.4.3 `market.market_calendars`

**Purpose:** Trading sessions and holidays per exchange, consumed by the Execution Scheduler ("market open, market close, pre-market, after-hours... market holidays").

```sql
CREATE TABLE market.market_calendars (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    exchange_id     UUID NOT NULL REFERENCES market.exchanges(id),
    session_date    DATE NOT NULL,
    session_type    TEXT NOT NULL DEFAULT 'regular',
    pre_market_open TIME,
    market_open     TIME,
    market_close    TIME,
    after_hours_close TIME,
    is_holiday      BOOLEAN NOT NULL DEFAULT false,
    CONSTRAINT uq_market_calendar UNIQUE (exchange_id, session_date),
    CONSTRAINT chk_session_type CHECK (session_type IN ('regular','half_day','holiday','special'))
);
CREATE INDEX ix_market_calendar_date ON market.market_calendars (session_date);
```

- **Relationships:** N:1 to `market.exchanges`.
- **Expected Growth:** ~365 rows/exchange/year — trivial.
- **Performance:** Loaded wholesale into the Scheduler's in-memory calendar cache at service start and refreshed daily; not queried per-order.

#### 8.4.4 `market.price_bars`

**Purpose:** Historical OHLCV time series backing strategy evaluation, backtesting, and charting. This is the platform's highest-volume table by row count.

```sql
CREATE TABLE market.price_bars (
    instrument_id   UUID NOT NULL REFERENCES market.instruments(id),
    bar_time        TIMESTAMPTZ NOT NULL,
    interval        TEXT NOT NULL,          -- '1m','5m','1h','1d'
    open            NUMERIC(18,6) NOT NULL,
    high            NUMERIC(18,6) NOT NULL,
    low             NUMERIC(18,6) NOT NULL,
    close           NUMERIC(18,6) NOT NULL,
    volume          NUMERIC(20,4) NOT NULL DEFAULT 0,
    source_provider TEXT NOT NULL,
    PRIMARY KEY (instrument_id, interval, bar_time),
    CONSTRAINT chk_ohlc_sane CHECK (high >= low AND high >= open AND high >= close AND low <= open AND low <= close)
) PARTITION BY RANGE (bar_time);
```

- **Relationships:** N:1 to `market.instruments`.
- **Expected Growth:** At 8,000 instruments × ~960 one-minute bars/day ≈ **7.7M rows/day**, ~2.8B rows/year for 1-minute granularity alone (before daily/hourly rollups). This is by far the largest growth driver in the schema.
- **Performance:** **Partitioned daily** (Section 13) with the composite PK doubling as the primary access index (`instrument_id, interval, bar_time` covers "give me the last N bars for symbol X at interval Y"). Older partitions are compressed/archived (Section 14). `TimescaleDB` hypertables or native declarative partitioning with `pg_partman` are both viable; native partitioning is the Year-1 default to avoid an extra extension dependency, with TimescaleDB evaluated as a Stage-2 scaling option.


### 8.5 Schema: `strategy`

```mermaid
erDiagram
    STRATEGIES ||--o{ STRATEGY_VERSIONS : has
    STRATEGIES ||--o{ STRATEGY_CATEGORY_MAP : tagged
    CATEGORIES ||--o{ STRATEGY_CATEGORY_MAP : groups
    STRATEGY_VERSIONS ||--o{ STRATEGY_PARAMETERS : defines
    STRATEGY_VERSIONS ||--o{ STRATEGY_VERIFICATIONS : verified_by
    STRATEGIES ||--o{ STRATEGY_REVIEWS : rated
```

#### 8.5.1 `strategy.categories`

**Purpose:** The marketplace taxonomy (Trend Following, Mean Reversion, Momentum, etc. — explicitly enumerated in the source document, with room for unlimited future expansion).

```sql
CREATE TABLE strategy.categories (
    id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code        TEXT NOT NULL UNIQUE,
    name        TEXT NOT NULL,
    description TEXT,
    is_active   BOOLEAN NOT NULL DEFAULT true,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
- **Relationships:** N:M with `strategy.strategies` via `strategy_category_map`.
- **Expected Growth:** Dozens of rows; fully cached.

#### 8.5.2 `strategy.strategies`

**Purpose:** The marketplace product record — one row per strategy "product," independent of its versions (per the source document, a strategy has version history and release notes but is discovered/browsed as a single catalog entry).

```sql
CREATE TABLE strategy.strategies (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    slug                    TEXT NOT NULL UNIQUE,
    name                    TEXT NOT NULL,
    owner_type              TEXT NOT NULL DEFAULT 'platform',   -- platform | premium | community | user
    created_by_user_id      UUID REFERENCES identity.users(id),
    general_description     TEXT NOT NULL,
    investment_philosophy   TEXT,
    investment_horizon      TEXT NOT NULL,
    portfolio_type          TEXT NOT NULL,
    complexity_rating       TEXT NOT NULL DEFAULT 'beginner',
    risk_rating             SMALLINT NOT NULL,
    recommended_min_capital NUMERIC(18,2),
    execution_frequency     TEXT NOT NULL,
    lifecycle_stage         TEXT NOT NULL DEFAULT 'draft',
    is_verified              BOOLEAN NOT NULL DEFAULT false,
    current_version_id      UUID,                              -- FK added after strategy_versions created (see below)
    version                 INTEGER NOT NULL DEFAULT 1,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at               TIMESTAMPTZ,
    CONSTRAINT chk_owner_type CHECK (owner_type IN ('platform','premium','enterprise','community','user')),
    CONSTRAINT chk_complexity CHECK (complexity_rating IN ('beginner','intermediate','advanced')),
    CONSTRAINT chk_risk_rating CHECK (risk_rating BETWEEN 1 AND 5),
    CONSTRAINT chk_lifecycle_stage CHECK (lifecycle_stage IN
        ('draft','internal_development','testing','backtesting','paper_trading',
         'verification','released','deprecated','retired'))
);
CREATE INDEX ix_strategies_lifecycle ON strategy.strategies (lifecycle_stage) WHERE deleted_at IS NULL;
CREATE INDEX ix_strategies_owner ON strategy.strategies (owner_type);
CREATE INDEX ix_strategies_search ON strategy.strategies USING GIN
    (to_tsvector('english', name || ' ' || general_description));
```

- **Relationships:** Parent of `strategy.strategy_versions` (1:N; `current_version_id` is a nullable FK added via `ALTER TABLE` once `strategy_versions` exists, avoiding a circular creation-order dependency), `strategy_category_map`, `strategy_reviews`. Referenced by `deployment.strategy_activations`.
- **Expected Growth:** Starts in the low hundreds (curated marketplace, "quality over quantity"); grows into the low thousands by Stage 4 (community/developer marketplace). Not a volume concern.
- **Performance:** GIN full-text index supports marketplace search/filter ("categories, search, filters... newest releases, highest rated"); partial index on `lifecycle_stage` supports the Strategy Operations console.

#### 8.5.3 `strategy.strategy_versions`

**Purpose:** Immutable version history per strategy — release notes, known limitations, and the actual executable/plugin reference, satisfying "Version Information: Version history, Release notes, Known limitations" and the Strategy Plugin Architecture ("standardized execution interface").

```sql
CREATE TABLE strategy.strategy_versions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id         UUID NOT NULL REFERENCES strategy.strategies(id) ON DELETE CASCADE,
    version_label        TEXT NOT NULL,          -- semver, e.g. '2.3.0'
    plugin_artifact_ref  TEXT NOT NULL,           -- reference to the versioned, immutable execution artifact
    release_notes        TEXT,
    known_limitations    TEXT,
    lifecycle_stage       TEXT NOT NULL DEFAULT 'draft',
    historical_return_pct NUMERIC(9,4),
    historical_max_drawdown_pct NUMERIC(9,4),
    historical_volatility_pct NUMERIC(9,4),
    published_at          TIMESTAMPTZ,
    deprecated_at          TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_strategy_version UNIQUE (strategy_id, version_label)
);
ALTER TABLE strategy.strategies
    ADD CONSTRAINT fk_strategies_current_version
    FOREIGN KEY (current_version_id) REFERENCES strategy.strategy_versions(id);

CREATE INDEX ix_strategy_versions_strategy ON strategy.strategy_versions (strategy_id, published_at DESC);
```

- **Relationships:** N:1 to `strategy.strategies`; referenced by `deployment.strategy_activations.strategy_version_id` (an activation is always pinned to a specific version, never to a "floating" strategy — Design Decision D-4), and by `simulation.backtest_runs`.
- **Expected Growth:** ~5–10 versions/strategy over its lifetime → low thousands of rows even at marketplace maturity.
- **Performance:** Never updated after `published_at` is set (immutable once released) — only `deprecated_at` transitions, which is a single narrow column write.

> **Design Decision D-4:** `deployment.strategy_activations` references `strategy_version_id`, not `strategy_id`, directly implementing the transparency principle "which strategy generated this signal" down to the exact version, and ensuring a strategy publisher shipping a new version never silently changes the behavior of a customer's already-authorized automation. Upgrading requires an explicit re-authorization flow that creates a new activation row pointing at the new version (Section 17 — Versioning Strategy).

#### 8.5.4 `strategy.strategy_category_map`

```sql
CREATE TABLE strategy.strategy_category_map (
    strategy_id     UUID NOT NULL REFERENCES strategy.strategies(id) ON DELETE CASCADE,
    category_id     UUID NOT NULL REFERENCES strategy.categories(id) ON DELETE CASCADE,
    PRIMARY KEY (strategy_id, category_id)
);
CREATE INDEX ix_strategy_category_map_category ON strategy.strategy_category_map (category_id);
```
- **Purpose:** N:M junction enabling multi-category tagging ("categories" browsing/filtering).
- **Expected Growth:** ~2–3 rows/strategy. Trivial.
- **Performance:** Composite PK covers strategy→categories; secondary index covers categories→strategies (marketplace filter-by-category).

#### 8.5.5 `strategy.strategy_parameters`

**Purpose:** Declares the configurable parameter schema per version ("Supported Parameters: Configuration values users may customize") — the contract that `deployment.activation_parameters` values must validate against.

```sql
CREATE TABLE strategy.strategy_parameters (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy.strategy_versions(id) ON DELETE CASCADE,
    param_key           TEXT NOT NULL,
    data_type           TEXT NOT NULL,
    default_value       JSONB,
    min_value           NUMERIC,
    max_value           NUMERIC,
    is_required         BOOLEAN NOT NULL DEFAULT false,
    description         TEXT,
    CONSTRAINT uq_strategy_param UNIQUE (strategy_version_id, param_key),
    CONSTRAINT chk_param_data_type CHECK (data_type IN ('integer','decimal','boolean','string','enum'))
);
```
- **Relationships:** N:1 to `strategy.strategy_versions`.
- **Expected Growth:** ~5–15 parameters/version. Trivial volume.
- **Performance:** Fully cached per version on activation-configuration screens; not on the order-execution hot path.

#### 8.5.6 `strategy.strategy_verifications`

**Purpose:** Records the outcome of platform verification (historical testing, paper trading, risk analysis, stress testing) prior to awarding a "verification badge" — an auditable gate, not just a boolean flag.

```sql
CREATE TABLE strategy.strategy_verifications (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id UUID NOT NULL REFERENCES strategy.strategy_versions(id) ON DELETE CASCADE,
    verification_type   TEXT NOT NULL,
    outcome              TEXT NOT NULL,
    performed_by_admin_id UUID REFERENCES identity.admin_users(id),
    notes                 TEXT,
    performed_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_verification_type CHECK (verification_type IN
        ('historical_testing','paper_trading','risk_analysis','stress_testing','edge_case_evaluation','parameter_validation')),
    CONSTRAINT chk_verification_outcome CHECK (outcome IN ('passed','failed','waived'))
);
CREATE INDEX ix_strategy_verifications_version ON strategy.strategy_verifications (strategy_version_id);
```
- **Relationships:** N:1 to `strategy.strategy_versions` and `identity.admin_users`.
- **Expected Growth:** ~6 verification checks/version. Trivial; append-only (never updated — a re-verification is a new row).
- **Performance:** Non-hot-path; queried by the Strategy Operations console.

#### 8.5.7 `strategy.strategy_reviews`

**Purpose:** User ratings/reviews supporting marketplace discovery ("highest rated").

```sql
CREATE TABLE strategy.strategy_reviews (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_id     UUID NOT NULL REFERENCES strategy.strategies(id) ON DELETE CASCADE,
    user_id         UUID NOT NULL REFERENCES identity.users(id),
    rating          SMALLINT NOT NULL,
    comment          TEXT,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_review_per_user UNIQUE (strategy_id, user_id),
    CONSTRAINT chk_rating_bounds CHECK (rating BETWEEN 1 AND 5)
);
CREATE INDEX ix_strategy_reviews_strategy ON strategy.strategy_reviews (strategy_id);
```
- **Relationships:** N:1 to `strategy.strategies` and `identity.users`.
- **Expected Growth:** Bound by activations/user engagement; low millions at ecosystem maturity (Stage 4), negligible in Year 1.
- **Performance:** Aggregate (avg rating, count) maintained as a **materialized/denormalized column** on `strategy.strategies` (`avg_rating`, `review_count`, refreshed via trigger or async job) rather than computed via `COUNT`/`AVG` on every marketplace page load — Denormalization Decision, Section 12.


### 8.6 Schema: `deployment`

```mermaid
erDiagram
    USERS ||--o{ STRATEGY_ACTIVATIONS : activates
    BROKER_ACCOUNTS ||--o{ STRATEGY_ACTIVATIONS : executes_on
    STRATEGY_VERSIONS ||--o{ STRATEGY_ACTIVATIONS : instance_of
    STRATEGY_ACTIVATIONS ||--o{ ACTIVATION_PARAMETERS : configured_with
    STRATEGY_ACTIVATIONS ||--|| ACTIVATION_RISK_LIMITS : bounded_by
```

#### 8.6.1 `deployment.strategy_activations`

**Purpose:** The single row that represents "this user has authorized this strategy version to trade on this broker account" — the object created at the end of the Strategy Deployment workflow (Choose → Configure → Review Risks → Select Broker → Allocate Capital → Confirm Authorization → Activate). This is the pivot table the entire Trading Engine reads from to know what to execute and for whom.

```sql
CREATE TABLE deployment.strategy_activations (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id                 UUID NOT NULL REFERENCES identity.users(id),
    strategy_version_id     UUID NOT NULL REFERENCES strategy.strategy_versions(id),
    broker_account_id       UUID NOT NULL REFERENCES broker.broker_accounts(id),
    environment             TEXT NOT NULL DEFAULT 'live',
    status                  TEXT NOT NULL DEFAULT 'pending_authorization',
    allocated_capital        NUMERIC(18,2) NOT NULL,
    allocation_pct            NUMERIC(5,2),
    authorized_at              TIMESTAMPTZ,
    activated_at               TIMESTAMPTZ,
    paused_at                  TIMESTAMPTZ,
    stopped_at                  TIMESTAMPTZ,
    stop_reason                  TEXT,
    version                       INTEGER NOT NULL DEFAULT 1,
    created_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_activation_env CHECK (environment IN ('live','paper','backtest')),
    CONSTRAINT chk_activation_status CHECK (status IN
        ('pending_authorization','active','paused','stopped','rejected')),
    CONSTRAINT chk_allocated_capital_positive CHECK (allocated_capital >= 0)
);
CREATE INDEX ix_activations_user ON deployment.strategy_activations (user_id) WHERE status IN ('active','paused');
CREATE INDEX ix_activations_broker_account ON deployment.strategy_activations (broker_account_id);
CREATE INDEX ix_activations_status_env ON deployment.strategy_activations (status, environment);
```

- **Relationships:** N:1 to `identity.users`, `strategy.strategy_versions`, `broker.broker_accounts`. Parent of `activation_parameters` (1:N) and `activation_risk_limits` (1:1). Referenced (N:1) by `trading.orders` and `simulation.backtest_runs`.
- **Expected Growth:** ~1.8 activations/automated user (baseline assumption) → ~180K rows Year 1 across live+paper. Low write frequency per row (status transitions only).
- **Performance:** The Trading Engine's Strategy Manager polls `WHERE status = 'active' AND environment = 'live'` every scheduler tick — the composite `(status, environment)` index makes this a fast index-only scan even at multi-million-row scale in later years.

#### 8.6.2 `deployment.activation_parameters`

**Purpose:** The concrete parameter values chosen by the user for this activation, validated against `strategy.strategy_parameters` at write time (application-layer validation; `CHECK` cannot express cross-table bounds, so this is enforced by a `BEFORE INSERT/UPDATE` trigger calling a validation function — see note below).

```sql
CREATE TABLE deployment.activation_parameters (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    activation_id       UUID NOT NULL REFERENCES deployment.strategy_activations(id) ON DELETE CASCADE,
    param_key           TEXT NOT NULL,
    param_value          JSONB NOT NULL,
    CONSTRAINT uq_activation_param UNIQUE (activation_id, param_key)
);
```
- **Relationships:** N:1 to `deployment.strategy_activations`.
- **Expected Growth:** ~5–15 rows/activation → low millions eventually; trivial row size.
- **Performance:** Loaded once per execution cycle alongside the activation row; not independently queried at scale.
- **Note:** A `BEFORE INSERT OR UPDATE` trigger (`platform.tg_validate_activation_param`) checks `param_key`/type/bounds against `strategy.strategy_parameters` for the activation's `strategy_version_id`, rejecting the write with an exception if invalid — the database refuses to persist a configuration the strategy doesn't recognize, directly implementing "the platform should validate every configuration before activation."

#### 8.6.3 `deployment.activation_risk_limits`

**Purpose:** The point-in-time **copy** of applicable risk limits at authorization time (see Design Decision D-3). This is the row the Risk Engine actually reads during order evaluation — never `customer.risk_preferences` directly.

```sql
CREATE TABLE deployment.activation_risk_limits (
    activation_id           UUID PRIMARY KEY REFERENCES deployment.strategy_activations(id) ON DELETE CASCADE,
    max_position_size_pct    NUMERIC(5,2),
    max_exposure_pct          NUMERIC(5,2),
    max_daily_loss_pct         NUMERIC(5,2),
    max_simultaneous_positions SMALLINT,
    excluded_instrument_ids    UUID[] NOT NULL DEFAULT '{}',
    stop_conditions              JSONB,
    source_risk_preferences_id    UUID REFERENCES customer.risk_preferences(id),
    copied_at                      TIMESTAMPTZ NOT NULL DEFAULT now()
);
```
- **Relationships:** 1:1 with `deployment.strategy_activations`; traceable back to its source via `source_risk_preferences_id`.
- **Expected Growth:** 1:1 with activations.
- **Performance:** Single-row point lookup by `activation_id` on the hot order-evaluation path — a `PRIMARY KEY` lookup, the fastest possible access pattern in PostgreSQL.


### 8.7 Schema: `trading`

```mermaid
erDiagram
    STRATEGY_ACTIVATIONS ||--o{ ORDERS : generates
    INSTRUMENTS ||--o{ ORDERS : trades
    ORDERS ||--o{ ORDER_STATE_TRANSITIONS : records
    ORDERS ||--o{ EXECUTIONS : fills
    ORDERS ||--o{ RISK_EVALUATIONS : evaluated_by
```

This schema is the direct implementation of the source document's non-negotiable reliability guarantees for the Trading Engine: **"No duplicate executions. No lost executions. No inconsistent portfolio state... an order executed twice is considered a critical system failure."** Every constraint below exists to make that statement mechanically true, not just procedurally true.

#### 8.7.1 `trading.orders`

**Purpose:** The Order Management System's central record — "the central authority for every order," tracking the full lifecycle (Created → Validated → Risk Approved → Broker Submitted → Accepted → Partially Filled → Filled/Cancelled/Rejected → Archived).

```sql
CREATE TABLE trading.orders (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    idempotency_key         UUID NOT NULL,       -- generated once per strategy-evaluation decision
    activation_id           UUID REFERENCES deployment.strategy_activations(id),
    user_id                 UUID NOT NULL REFERENCES identity.users(id),
    broker_account_id       UUID NOT NULL REFERENCES broker.broker_accounts(id),
    instrument_id           UUID NOT NULL REFERENCES market.instruments(id),
    environment             TEXT NOT NULL DEFAULT 'live',
    origin                  TEXT NOT NULL,        -- 'automated' | 'manual'
    side                    TEXT NOT NULL,
    order_type               TEXT NOT NULL,
    time_in_force             TEXT NOT NULL DEFAULT 'day',
    quantity                   NUMERIC(20,8) NOT NULL,
    limit_price                 NUMERIC(18,6),
    stop_price                   NUMERIC(18,6),
    status                        TEXT NOT NULL DEFAULT 'created',
    rejection_reason               TEXT,
    broker_order_ref                TEXT,          -- external order ID once submitted
    filled_quantity                  NUMERIC(20,8) NOT NULL DEFAULT 0,
    avg_fill_price                    NUMERIC(18,6),
    submitted_at                       TIMESTAMPTZ,
    closed_at                           TIMESTAMPTZ,
    version                               INTEGER NOT NULL DEFAULT 1,
    created_at                            TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                             TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_orders_idempotency UNIQUE (idempotency_key),
    CONSTRAINT chk_orders_side CHECK (side IN ('buy','sell')),
    CONSTRAINT chk_orders_type CHECK (order_type IN ('market','limit','stop','stop_limit')),
    CONSTRAINT chk_orders_tif CHECK (time_in_force IN ('day','gtc','ioc','fok')),
    CONSTRAINT chk_orders_origin CHECK (origin IN ('automated','manual')),
    CONSTRAINT chk_orders_env CHECK (environment IN ('live','paper','backtest')),
    CONSTRAINT chk_orders_status CHECK (status IN
        ('created','validated','risk_approved','risk_rejected','broker_submitted',
         'accepted','partially_filled','filled','cancelled','rejected','expired','archived')),
    CONSTRAINT chk_orders_quantity_positive CHECK (quantity > 0),
    CONSTRAINT chk_orders_filled_bounds CHECK (filled_quantity >= 0 AND filled_quantity <= quantity),
    CONSTRAINT chk_orders_limit_price_required CHECK (
        (order_type IN ('limit','stop_limit') AND limit_price IS NOT NULL) OR
        (order_type NOT IN ('limit','stop_limit'))
    )
) PARTITION BY RANGE (created_at);
```

```sql
-- Supporting indexes (created on each partition automatically via the partitioned parent)
CREATE INDEX ix_orders_activation ON trading.orders (activation_id, created_at DESC);
CREATE INDEX ix_orders_broker_account_open ON trading.orders (broker_account_id)
    WHERE status IN ('created','validated','risk_approved','broker_submitted','accepted','partially_filled');
CREATE INDEX ix_orders_instrument ON trading.orders (instrument_id, created_at DESC);
CREATE INDEX ix_orders_user ON trading.orders (user_id, created_at DESC);
```

- **Relationships:** N:1 to `deployment.strategy_activations` (nullable — manual orders have no activation), `identity.users`, `broker.broker_accounts`, `market.instruments`. Parent of `trading.executions`, `trading.order_state_transitions`, `trading.risk_evaluations`.
- **Expected Growth:** ~3 orders/active-activation/day × ~180K activations → **~540K orders/day**, ~200M/year at steady state. **Partitioned monthly** (Section 13).
- **Performance:** The `UNIQUE (idempotency_key)` constraint is the mechanical guarantee behind "no duplicate executions" — the Strategy Execution Framework generates one idempotency key per trading decision and the `INSERT` is written as `ON CONFLICT (idempotency_key) DO NOTHING`, making retries after a crash provably safe (Section 21/22). The partial index on open-order status keeps "orders needing broker action" queries fast regardless of total historical volume.

#### 8.7.2 `trading.order_state_transitions`

**Purpose:** Immutable, append-only audit trail of every state change an order goes through — the mechanism behind "State transitions should be immutable and auditable" and "why was an order rejected / why was a trade delayed."

```sql
CREATE TABLE trading.order_state_transitions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id        UUID NOT NULL REFERENCES trading.orders(id) ON DELETE CASCADE,
    from_status     TEXT,
    to_status       TEXT NOT NULL,
    reason          TEXT,
    actor            TEXT NOT NULL,      -- 'system' | 'risk_engine' | 'broker' | admin_user_id | user_id
    occurred_at       TIMESTAMPTZ NOT NULL DEFAULT now()
) PARTITION BY RANGE (occurred_at);

CREATE INDEX ix_order_transitions_order ON trading.order_state_transitions (order_id, occurred_at);
```
- **Relationships:** N:1 to `trading.orders`. No `UPDATE`/`DELETE` grant for any role — append-only by design.
- **Expected Growth:** ~4–6 transitions/order → ~1B+ rows/year at steady state. **Partitioned monthly**, archived per Section 14 (Section 31 retention).
- **Performance:** Only ever read by `order_id` (support/debugging) or by narrow time windows (ops dashboards) — both patterns benefit fully from partition pruning plus the leading-column index.

#### 8.7.3 `trading.executions`

**Purpose:** Individual fills reported by the broker — the actual, broker-confirmed truth of what happened to capital, distinct from the order (an intent) which may be partially filled across multiple executions. This table, together with the cash ledger (Section 8.8), is the ultimate financial system of record.

```sql
CREATE TABLE trading.executions (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id                UUID NOT NULL REFERENCES trading.orders(id),
    broker_execution_ref    TEXT NOT NULL,        -- broker's own fill/execution ID
    quantity                 NUMERIC(20,8) NOT NULL,
    price                     NUMERIC(18,6) NOT NULL,
    fees                       NUMERIC(18,6) NOT NULL DEFAULT 0,
    executed_at                  TIMESTAMPTZ NOT NULL,
    recorded_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_execution_broker_ref UNIQUE (broker_execution_ref),
    CONSTRAINT chk_execution_quantity_positive CHECK (quantity > 0),
    CONSTRAINT chk_execution_price_positive CHECK (price > 0)
) PARTITION BY RANGE (executed_at);

CREATE INDEX ix_executions_order ON trading.executions (order_id);
```
- **Relationships:** N:1 to `trading.orders`. Feeds `portfolio.positions` and `portfolio.cash_ledger` updates within the same database transaction (Section 21) — an execution is never recorded without its corresponding portfolio/cash effect being applied atomically.
- **Expected Growth:** ≥ order volume (1 execution per order minimum, more for partial fills) → ~250–400M rows/year at steady state. **Partitioned monthly**, never deleted (financial record, Section 31).
- **Performance:** `UNIQUE (broker_execution_ref)` is the second mechanical safeguard against duplicate-execution processing — if the broker (or the platform's own retry logic) redelivers the same fill notification, the `INSERT ... ON CONFLICT (broker_execution_ref) DO NOTHING` makes reprocessing a guaranteed no-op rather than a double-counted trade.

#### 8.7.4 `trading.risk_evaluations`

**Purpose:** Records the Risk Engine's decision for every candidate order — direct implementation of "why was this trade executed / why was an execution rejected / what risk controls were applied," and the audit trail proving the Risk Engine, not any strategy, had final authority.

```sql
CREATE TABLE trading.risk_evaluations (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    order_id        UUID NOT NULL REFERENCES trading.orders(id) ON DELETE CASCADE,
    decision         TEXT NOT NULL,
    rules_evaluated   JSONB NOT NULL,     -- snapshot: which rules ran, inputs, pass/fail per rule
    evaluated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_risk_decision CHECK (decision IN ('approved','rejected'))
) PARTITION BY RANGE (evaluated_at);

CREATE INDEX ix_risk_evaluations_order ON trading.risk_evaluations (order_id);
```
- **Relationships:** N:1 to `trading.orders` (typically 1:1 in practice — one evaluation per order — modeled as N:1 to tolerate re-evaluation on retry without a unique constraint fight).
- **Expected Growth:** ≈ order volume → **~200M rows/year** at steady state. **Partitioned monthly**, append-only.
- **Performance:** `rules_evaluated JSONB` trades normalization for write simplicity and query flexibility (GIN-indexable if ad-hoc querying by rule becomes necessary) — see Denormalization Decision, Section 12.


### 8.8 Schema: `portfolio`

```mermaid
erDiagram
    BROKER_ACCOUNTS ||--o{ POSITIONS : holds
    BROKER_ACCOUNTS ||--o{ POSITION_HISTORY : held
    BROKER_ACCOUNTS ||--o{ CASH_LEDGER : books
    BROKER_ACCOUNTS ||--o{ PORTFOLIO_SNAPSHOTS : snapshotted
    INSTRUMENTS ||--o{ POSITIONS : of
```

This schema implements the source document's guarantee that **"every change to a portfolio should originate from verified broker responses rather than assumptions"** and that **"historical financial records should never be overwritten."**

#### 8.8.1 `portfolio.positions`

**Purpose:** Current, authoritative open-position state per broker account/instrument — "Current Holdings: Every owned security" and "Open Positions: Currently active trades."

```sql
CREATE TABLE portfolio.positions (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    broker_account_id   UUID NOT NULL REFERENCES broker.broker_accounts(id),
    instrument_id        UUID NOT NULL REFERENCES market.instruments(id),
    activation_id          UUID REFERENCES deployment.strategy_activations(id),  -- strategy attribution
    quantity                 NUMERIC(20,8) NOT NULL,
    avg_cost_basis             NUMERIC(18,6) NOT NULL,
    realized_pnl_to_date        NUMERIC(18,6) NOT NULL DEFAULT 0,
    opened_at                     TIMESTAMPTZ NOT NULL DEFAULT now(),
    version                         INTEGER NOT NULL DEFAULT 1,
    updated_at                       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_position_account_instrument_activation
        UNIQUE (broker_account_id, instrument_id, activation_id),
    CONSTRAINT chk_position_quantity_nonzero CHECK (quantity <> 0)
);
CREATE INDEX ix_positions_broker_account ON portfolio.positions (broker_account_id);
CREATE INDEX ix_positions_instrument ON portfolio.positions (instrument_id);
```

- **Relationships:** N:1 to `broker.broker_accounts`, `market.instruments`, `deployment.strategy_activations` (nullable — manual-trade positions have no activation). When a position's quantity reaches zero it is deleted from this table and simultaneously inserted into `portfolio.position_history` (Section 8.8.2) — enforced by application logic inside a single transaction, never by a database trigger that would obscure the closing event's context (realized P&L calculation requires values only the application layer has cheaply on hand at close time).
- **Expected Growth:** Bounded by concurrently open positions — a few positions per active activation → low millions at scale, but importantly **this table does not grow unbounded**, unlike time-series/log tables; its size tracks "current state," not history.
- **Performance:** `CHECK (quantity <> 0)` prevents a "zombie" zero-quantity row from ever being visible as an open position — closing must go through the delete+insert-to-history path. Optimistic locking via `version` (Section 23) is mandatory here: this table is updated concurrently by every execution affecting the position, and lost-update prevention is a hard financial-correctness requirement.

#### 8.8.2 `portfolio.position_history`

**Purpose:** Immutable record of every closed position — "Closed Positions: Historical completed trades" — and the audit-grade historical ledger of realized performance.

```sql
CREATE TABLE portfolio.position_history (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    broker_account_id       UUID NOT NULL REFERENCES broker.broker_accounts(id),
    instrument_id            UUID NOT NULL REFERENCES market.instruments(id),
    activation_id              UUID REFERENCES deployment.strategy_activations(id),
    quantity                     NUMERIC(20,8) NOT NULL,
    avg_cost_basis                 NUMERIC(18,6) NOT NULL,
    avg_exit_price                   NUMERIC(18,6) NOT NULL,
    realized_pnl                       NUMERIC(18,6) NOT NULL,
    opened_at                           TIMESTAMPTZ NOT NULL,
    closed_at                             TIMESTAMPTZ NOT NULL,
    holding_duration_seconds                BIGINT NOT NULL
) PARTITION BY RANGE (closed_at);

CREATE INDEX ix_position_history_account ON portfolio.position_history (broker_account_id, closed_at DESC);
CREATE INDEX ix_position_history_activation ON portfolio.position_history (activation_id);
```
- **Relationships:** N:1 to `broker.broker_accounts`, `market.instruments`, `deployment.strategy_activations`. No `UPDATE`/`DELETE` grants — write-once.
- **Expected Growth:** One row per fully closed position → tracks trading velocity, tens of millions/year at steady state. **Partitioned monthly.**
- **Performance:** Feeds "Historical Analytics," "Win Rate," "Loss Rate," "Holding Duration" reporting off the **read replica** (Section 27), never off the primary.

#### 8.8.3 `portfolio.cash_ledger`

**Purpose:** Append-only, double-entry-style ledger of every cash-affecting event per broker account (deposits, withdrawals, trade settlements, fees, dividends). This is the financial system of record for buying power and cash balance — **the current cash balance is a derived value (`SUM(amount)`), never a mutable column**, eliminating an entire class of "balance drifted from history" bugs.

```sql
CREATE TABLE portfolio.cash_ledger (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    broker_account_id   UUID NOT NULL REFERENCES broker.broker_accounts(id),
    entry_type           TEXT NOT NULL,
    amount                 NUMERIC(18,6) NOT NULL,     -- signed: positive = credit, negative = debit
    reference_execution_id UUID REFERENCES trading.executions(id),
    reference_order_id       UUID REFERENCES trading.orders(id),
    description                TEXT,
    occurred_at                  TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_cash_entry_type CHECK (entry_type IN
        ('deposit','withdrawal','trade_settlement','fee','dividend','interest','adjustment','correction'))
) PARTITION BY RANGE (occurred_at);

CREATE INDEX ix_cash_ledger_account ON portfolio.cash_ledger (broker_account_id, occurred_at DESC);
CREATE INDEX ix_cash_ledger_execution ON portfolio.cash_ledger (reference_execution_id);
```

- **Relationships:** N:1 to `broker.broker_accounts`; optionally references the `trading.executions`/`trading.orders` row that caused the entry. No `UPDATE`/`DELETE` grant for any application role, ever — a mistaken entry is corrected by inserting an offsetting `'correction'` row, never by editing history (Section 20, Financial Data Integrity).
- **Expected Growth:** ≈ execution volume + periodic deposits/fees/dividends → hundreds of millions of rows/year at steady state. **Partitioned monthly**, retained permanently (financial record — Section 31 explicitly excludes this table from any deletion policy).
- **Performance:** Current balance is computed via a maintained **materialized aggregate**, not a live `SUM()` per request (see `portfolio.portfolio_snapshots` and Denormalization Decision in Section 12) — the ledger itself stays append-only and narrow, which is what keeps write throughput high under partitioning.

#### 8.8.4 `portfolio.portfolio_snapshots`

**Purpose:** Point-in-time (daily) denormalized rollup of portfolio state, purpose-built to answer "total return, daily return, weekly/monthly/yearly return" without replaying the entire cash ledger and position history on every dashboard load.

```sql
CREATE TABLE portfolio.portfolio_snapshots (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    broker_account_id       UUID NOT NULL REFERENCES broker.broker_accounts(id),
    snapshot_date            DATE NOT NULL,
    cash_balance               NUMERIC(18,6) NOT NULL,
    market_value                 NUMERIC(18,6) NOT NULL,
    total_equity                   NUMERIC(18,6) NOT NULL,
    unrealized_pnl                   NUMERIC(18,6) NOT NULL,
    realized_pnl_to_date                NUMERIC(18,6) NOT NULL,
    CONSTRAINT uq_snapshot_account_date UNIQUE (broker_account_id, snapshot_date)
) PARTITION BY RANGE (snapshot_date);

CREATE INDEX ix_snapshots_account_date ON portfolio.portfolio_snapshots (broker_account_id, snapshot_date DESC);
```

- **Relationships:** N:1 to `broker.broker_accounts`. Built nightly by a batch job that reconciles `cash_ledger` + `positions` — **this table is explicitly a denormalized read model, not a source of truth**; it can always be rebuilt from the ledger and position history (Section 12, Section 19).
- **Expected Growth:** One row/account/day → ~325K rows/day, ~120M/year. **Partitioned monthly**, subject to rollup/compression after 2 years (Section 14).
- **Performance:** This is the primary table behind the customer dashboard's performance charts, served overwhelmingly from the **read replica**; the unique constraint doubles as the natural clustering key for range queries ("last 30 days for this account").

#### 8.8.5 `portfolio.realized_pnl_events`

**Purpose:** Fine-grained realized P&L attribution per closing trade, per strategy — feeds "Strategy Performance" and "Profit Distribution" analytics without re-deriving from `position_history` joins on every report.

```sql
CREATE TABLE portfolio.realized_pnl_events (
    id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    position_history_id UUID NOT NULL REFERENCES portfolio.position_history(id),
    broker_account_id     UUID NOT NULL REFERENCES broker.broker_accounts(id),
    activation_id            UUID REFERENCES deployment.strategy_activations(id),
    realized_pnl                NUMERIC(18,6) NOT NULL,
    occurred_at                    TIMESTAMPTZ NOT NULL
) PARTITION BY RANGE (occurred_at);

CREATE INDEX ix_realized_pnl_activation ON portfolio.realized_pnl_events (activation_id, occurred_at DESC);
```
- **Relationships:** N:1 to `portfolio.position_history`, `broker.broker_accounts`, `deployment.strategy_activations`.
- **Expected Growth:** 1:1 with `position_history` rows. **Partitioned monthly.**
- **Performance:** Denormalized specifically to make "compare strategy A vs strategy B performance" a `GROUP BY activation_id` scan instead of a multi-way join across orders/executions/positions.


### 8.9 Schema: `simulation`

**Design Decision D-5:** Paper trading reuses the `trading` and `portfolio` schemas via the `environment` column (`'live' | 'paper' | 'backtest'`) rather than duplicating every table, because the source document is explicit that paper trading must "simulate market execution, order placement, portfolio updates... using the same execution infrastructure" as live trading. Duplicating the schema would risk exactly the behavioral drift the source document warns against. Backtesting, however, is different in kind — it is not one strategy run against real-time data but potentially thousands of runs against historical data with no broker interaction at all — so it gets its own lightweight schema below rather than flowing through `trading.orders`.

```mermaid
erDiagram
    STRATEGY_VERSIONS ||--o{ BACKTEST_RUNS : tested_by
    BACKTEST_RUNS ||--o{ BACKTEST_TRADES : simulates
```

#### 8.9.1 `simulation.backtest_runs`

**Purpose:** One row per backtest execution — parameters, date range, and summary results, feeding "Verification" lifecycle gating and user-facing backtest comparisons.

```sql
CREATE TABLE simulation.backtest_runs (
    id                      UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    strategy_version_id     UUID NOT NULL REFERENCES strategy.strategy_versions(id),
    requested_by_user_id     UUID REFERENCES identity.users(id),
    requested_by_admin_id      UUID REFERENCES identity.admin_users(id),
    parameters                   JSONB NOT NULL,
    date_range_start                DATE NOT NULL,
    date_range_end                    DATE NOT NULL,
    status                              TEXT NOT NULL DEFAULT 'queued',
    total_return_pct                      NUMERIC(9,4),
    max_drawdown_pct                        NUMERIC(9,4),
    sharpe_ratio                              NUMERIC(9,4),
    win_rate_pct                                NUMERIC(5,2),
    started_at                                    TIMESTAMPTZ,
    completed_at                                    TIMESTAMPTZ,
    created_at                                        TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_backtest_status CHECK (status IN ('queued','running','completed','failed','cancelled')),
    CONSTRAINT chk_backtest_date_range CHECK (date_range_end > date_range_start)
);
CREATE INDEX ix_backtest_runs_strategy_version ON simulation.backtest_runs (strategy_version_id, created_at DESC);
```
- **Relationships:** N:1 to `strategy.strategy_versions`, optionally to `identity.users`/`identity.admin_users`.
- **Expected Growth:** Bursty — a few thousand runs/month early on, growing with the marketplace and any future "AI-assisted strategy generation" tooling (which the source document flags as a future capability likely to run large batches of backtests). Not partitioned at Year-1 volumes; revisit if AI-assisted iteration drives high-frequency backtest issuance.
- **Performance:** `parameters JSONB` avoids a rigid parameter-run schema while `status` supports the async job queue pattern (`WHERE status = 'queued'`).

#### 8.9.2 `simulation.backtest_trades`

**Purpose:** Simulated trade detail underlying a backtest run's summary statistics — enables drill-down ("show me the trades behind this Sharpe ratio").

```sql
CREATE TABLE simulation.backtest_trades (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    backtest_run_id UUID NOT NULL REFERENCES simulation.backtest_runs(id) ON DELETE CASCADE,
    instrument_id    UUID NOT NULL REFERENCES market.instruments(id),
    side              TEXT NOT NULL,
    quantity            NUMERIC(20,8) NOT NULL,
    price                 NUMERIC(18,6) NOT NULL,
    simulated_at             TIMESTAMPTZ NOT NULL,
    realized_pnl                NUMERIC(18,6),
    CONSTRAINT chk_backtest_trade_side CHECK (side IN ('buy','sell'))
);
CREATE INDEX ix_backtest_trades_run ON simulation.backtest_trades (backtest_run_id);
```
- **Relationships:** N:1 to `simulation.backtest_runs`, `market.instruments`.
- **Expected Growth:** Can be large per run (thousands of simulated trades over a multi-year backtest); cleaned up via `ON DELETE CASCADE` when a run is pruned (Section 14 — backtest detail rows are the one category of financial-shaped data that **is** eligible for hard deletion, because they represent a simulation, not an actual customer financial event).
- **Performance:** Never queried outside its parent run; no need for a broader time-based index.

---

### 8.10 Schema: `risk`

```mermaid
erDiagram
    RISK_RULES ||--o{ RISK_RULE_ASSIGNMENTS : assigned_to
```

#### 8.10.1 `risk.risk_rules`

**Purpose:** Configurable, non-hardcoded risk rule definitions — "The framework should be configurable. Risk rules must never be hardcoded."

```sql
CREATE TABLE risk.risk_rules (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code            TEXT NOT NULL UNIQUE,       -- e.g. 'max_position_concentration'
    description     TEXT NOT NULL,
    rule_definition  JSONB NOT NULL,            -- declarative rule expression consumed by the Risk Engine
    severity          TEXT NOT NULL DEFAULT 'blocking',
    is_active           BOOLEAN NOT NULL DEFAULT true,
    version               INTEGER NOT NULL DEFAULT 1,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_rule_severity CHECK (severity IN ('blocking','warning'))
);
```
- **Relationships:** N:M with scope entities via `risk_rule_assignments`.
- **Expected Growth:** Dozens to low hundreds. Fully cached, read on every order evaluation but changes rarely (cache invalidated on write).

#### 8.10.2 `risk.risk_rule_assignments`

**Purpose:** Scopes a rule to global, strategy-category, or per-activation applicability, so risk policy can be tightened for a specific strategy or category without a code deployment.

```sql
CREATE TABLE risk.risk_rule_assignments (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    risk_rule_id     UUID NOT NULL REFERENCES risk.risk_rules(id) ON DELETE CASCADE,
    scope_type        TEXT NOT NULL,
    scope_id            UUID,                  -- NULL when scope_type = 'global'
    created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_scope_type CHECK (scope_type IN ('global','strategy_category','strategy','activation'))
);
CREATE INDEX ix_risk_assignments_scope ON risk.risk_rule_assignments (scope_type, scope_id);
```
- **Relationships:** N:1 to `risk.risk_rules`; `scope_id` is a loosely-typed polymorphic reference (no FK, by design — see Denormalization/Design Decisions, Section 12) resolved by `scope_type` at read time.
- **Expected Growth:** Low hundreds. Cached alongside `risk_rules`.
- **Performance:** Loaded into the Risk Engine's in-memory rule cache at startup and refreshed on a short interval; not a per-order database round trip.


### 8.11 Schema: `notification`

```mermaid
erDiagram
    TEMPLATES ||--o{ NOTIFICATIONS : renders
    USERS ||--o{ NOTIFICATIONS : receives
```

#### 8.11.1 `notification.templates`

**Purpose:** Versioned message templates per category/channel.

```sql
CREATE TABLE notification.templates (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    category        TEXT NOT NULL,
    channel          TEXT NOT NULL,
    locale             TEXT NOT NULL DEFAULT 'en',
    subject              TEXT,
    body_template          TEXT NOT NULL,
    version                  INTEGER NOT NULL DEFAULT 1,
    is_active                  BOOLEAN NOT NULL DEFAULT true,
    created_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT uq_template_category_channel_locale_version UNIQUE (category, channel, locale, version)
);
```
- **Relationships:** Referenced by `notification.notifications.template_id`.
- **Expected Growth:** Low hundreds. Fully cached.

#### 8.11.2 `notification.notifications`

**Purpose:** Per-user delivery log across every category described in the source document (Trade Executed, Order Filled/Rejected, Strategy Activated/Disabled, Automation Stopped, Broker Disconnected, Portfolio Milestones, Risk Alerts, System/Security/Maintenance Notifications).

```sql
CREATE TABLE notification.notifications (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id          UUID NOT NULL REFERENCES identity.users(id),
    template_id       UUID REFERENCES notification.templates(id),
    category            TEXT NOT NULL,
    channel              TEXT NOT NULL,
    payload                JSONB NOT NULL DEFAULT '{}',
    status                  TEXT NOT NULL DEFAULT 'queued',
    read_at                    TIMESTAMPTZ,
    delivered_at                 TIMESTAMPTZ,
    failed_reason                  TEXT,
    created_at                       TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_notification_status CHECK (status IN ('queued','sent','delivered','failed','read'))
) PARTITION BY RANGE (created_at);

CREATE INDEX ix_notifications_user_unread ON notification.notifications (user_id, created_at DESC)
    WHERE read_at IS NULL;
CREATE INDEX ix_notifications_status ON notification.notifications (status) WHERE status IN ('queued','failed');
```
- **Relationships:** N:1 to `identity.users`, `notification.templates`.
- **Expected Growth:** High volume — every trade, alert, and system event fans out here. Conservatively 10–20 notifications/active-user/day → **hundreds of millions of rows/year**. **Partitioned monthly**, aggressively archived (Section 14 — this is operational/UX data, not a financial record).
- **Performance:** Partial index on unread notifications keeps the "unread badge count" query cheap regardless of total history; the dispatcher's retry queue reads off the `status` partial index.

---

### 8.12 Schema: `audit`

```mermaid
erDiagram
    AUDIT_LOG {
        uuid id
        text entity_type
        uuid entity_id
        text action
        jsonb before_state
        jsonb after_state
        text actor_type
        uuid actor_id
        timestamptz occurred_at
    }
    ADMIN_ACTION_LOG {
        uuid id
        uuid admin_user_id
        text action
        text target_type
        uuid target_id
        text reason
        timestamptz occurred_at
    }
```

#### 8.12.1 `audit.audit_log`

**Purpose:** The platform-wide immutable audit trail — "Every significant action... should generate immutable audit records... No audit record should ever be modified." Deliberately generic/polymorphic so that **every** bounded context can write to it without the `audit` schema needing a foreign key to every other schema (which would violate context ownership boundaries, Section 2).

```sql
CREATE TABLE audit.audit_log (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    entity_type      TEXT NOT NULL,        -- e.g. 'trading.orders', 'deployment.strategy_activations'
    entity_id          UUID NOT NULL,
    action                TEXT NOT NULL,       -- 'create' | 'update' | 'state_transition' | 'delete_soft'
    before_state             JSONB,
    after_state                 JSONB,
    actor_type                    TEXT NOT NULL,   -- 'user' | 'admin' | 'system' | 'strategy_engine'
    actor_id                        UUID,
    ip_address                         INET,
    correlation_id                       UUID,        -- ties together all audit rows for one logical operation
    occurred_at                             TIMESTAMPTZ NOT NULL DEFAULT now()
) PARTITION BY RANGE (occurred_at);

CREATE INDEX ix_audit_entity ON audit.audit_log (entity_type, entity_id, occurred_at DESC);
CREATE INDEX ix_audit_actor ON audit.audit_log (actor_type, actor_id, occurred_at DESC);
CREATE INDEX ix_audit_correlation ON audit.audit_log (correlation_id);

REVOKE UPDATE, DELETE ON audit.audit_log FROM PUBLIC;
-- No role in the system — including superuser-equivalent service roles — is granted UPDATE or DELETE.
-- Retention-driven removal happens exclusively via DETACH PARTITION + archive (Section 14), never row DELETE.
```

- **Relationships:** Logically polymorphic to every entity in the platform via `(entity_type, entity_id)`; no physical FK by design (Design Decision D-6 below).
- **Expected Growth:** The single highest-volume table in the platform — baseline assumption ~15M audit events/day → **~5.5B rows/year**. **Partitioned daily** (not monthly — see Section 13), and is the primary driver of the archive-tier storage plan (Section 14).
- **Performance:** All three indexes are chosen to match the only three access patterns that actually occur: "history of this entity," "everything this actor did," and "everything that happened in this one logical operation" (support/incident investigation via `correlation_id`). No other query shape is optimized for, deliberately, to keep index maintenance overhead sustainable at this write volume.

> **Design Decision D-6:** `audit.audit_log` has no foreign keys to the entities it describes. A physical FK from a shared audit table into fourteen different schemas would either force `audit` to take a hard dependency on every other context's primary keys (violating the ownership model in Section 2) or require ON DELETE behavior that could silently break immutability guarantees. Referential integrity for audit rows is instead guaranteed structurally: the row is written in the **same transaction** as the business change it describes (Section 21), so it can never exist without the fact it documents having actually happened, and it is never expected to "join cleanly forever" — an audited entity may itself be legitimately purged after its own retention window while its audit trail persists under the audit schema's own (longer) retention policy.

#### 8.12.2 `audit.admin_action_log`

**Purpose:** A stricter, narrower sibling of `audit_log` specifically for administrator actions, matching the source document's explicit "who / what / when / where / why" requirement and its emphasis that Super Administrator actions generate *enhanced* auditing.

```sql
CREATE TABLE audit.admin_action_log (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    admin_user_id    UUID NOT NULL REFERENCES identity.admin_users(id),
    action_code        TEXT NOT NULL,
    target_type           TEXT NOT NULL,
    target_id                UUID,
    reason                      TEXT,
    is_super_admin_action         BOOLEAN NOT NULL DEFAULT false,
    ip_address                       INET NOT NULL,
    occurred_at                         TIMESTAMPTZ NOT NULL DEFAULT now()
) PARTITION BY RANGE (occurred_at);

CREATE INDEX ix_admin_action_admin ON audit.admin_action_log (admin_user_id, occurred_at DESC);
CREATE INDEX ix_admin_action_super ON audit.admin_action_log (occurred_at DESC) WHERE is_super_admin_action;
```
- **Relationships:** N:1 to `identity.admin_users` — this table **does** carry a real FK, unlike `audit_log`, because `identity.admin_users` is a small, permanent, never-purged table, so the ownership/lifecycle conflict described in D-6 does not apply here.
- **Expected Growth:** Low volume (hundreds of admin users) — thousands to low millions of rows/year. Partitioned monthly is sufficient.
- **Performance:** The partial index on Super Administrator actions directly supports the "enhanced auditing" requirement by making that review queue instant regardless of overall table size.


### 8.13 Schema: `ops`

```mermaid
erDiagram
    INCIDENTS ||--o{ ALERTS : correlates
    FEATURE_FLAGS
    BROKER_HEALTH_METRICS
```

#### 8.13.1 `ops.incidents`

**Purpose:** Structured incident lifecycle tracking (Detected → Verified → Assigned → Investigated → Mitigated → Resolved → Reviewed → Archived).

```sql
CREATE TABLE ops.incidents (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    title            TEXT NOT NULL,
    severity          TEXT NOT NULL,
    status              TEXT NOT NULL DEFAULT 'detected',
    assigned_to_admin_id UUID REFERENCES identity.admin_users(id),
    detected_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    resolved_at               TIMESTAMPTZ,
    post_incident_notes         TEXT,
    version                       INTEGER NOT NULL DEFAULT 1,
    updated_at                      TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_incident_severity CHECK (severity IN ('informational','warning','high','critical','emergency')),
    CONSTRAINT chk_incident_status CHECK (status IN
        ('detected','verified','assigned','investigated','mitigated','resolved','reviewed','archived'))
);
CREATE INDEX ix_incidents_status ON ops.incidents (status) WHERE status NOT IN ('archived','resolved');
```
- **Relationships:** N:1 to `identity.admin_users`; parent of `ops.alerts` (loosely, via correlation, not a hard FK — alerts can precede incident creation).
- **Expected Growth:** Low volume (tens to hundreds/month). Not a scaling concern.
- **Performance:** Partial index keeps the operator's active-incidents view cheap regardless of years of resolved history.

#### 8.13.2 `ops.alerts`

**Purpose:** Individual alert events, optionally correlated to an incident, across every source category named in the source document (system failures, security events, broker failures, market data interruptions, database failures, high latency, strategy failures, deployment failures, resource exhaustion).

```sql
CREATE TABLE ops.alerts (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    incident_id      UUID REFERENCES ops.incidents(id),
    source            TEXT NOT NULL,
    severity            TEXT NOT NULL,
    message               TEXT NOT NULL,
    metadata                 JSONB NOT NULL DEFAULT '{}',
    acknowledged_at              TIMESTAMPTZ,
    triggered_at                    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_alert_severity CHECK (severity IN ('informational','warning','high','critical','emergency'))
) PARTITION BY RANGE (triggered_at);

CREATE INDEX ix_alerts_incident ON ops.alerts (incident_id);
CREATE INDEX ix_alerts_unacknowledged ON ops.alerts (triggered_at DESC) WHERE acknowledged_at IS NULL;
```
- **Relationships:** N:1 to `ops.incidents` (nullable).
- **Expected Growth:** Moderate-to-high depending on alerting sensitivity — planned for tens of millions/year at maturity. **Partitioned monthly.**
- **Performance:** Partial index on unacknowledged alerts is the single most important index in this table operationally — it must stay small and fast under all circumstances since it backs the live ops dashboard.

#### 8.13.3 `ops.feature_flags`

**Purpose:** Independent enable/disable of features (new strategies, new brokers, experimental functionality, regional rollouts, beta features, A/B testing).

```sql
CREATE TABLE ops.feature_flags (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    key               TEXT NOT NULL UNIQUE,
    description         TEXT,
    is_enabled            BOOLEAN NOT NULL DEFAULT false,
    rollout_pct              SMALLINT NOT NULL DEFAULT 0,
    rollout_scope               JSONB NOT NULL DEFAULT '{}',  -- region/user-segment targeting
    updated_by_admin_id            UUID REFERENCES identity.admin_users(id),
    version                           INTEGER NOT NULL DEFAULT 1,
    updated_at                          TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_rollout_pct_bounds CHECK (rollout_pct BETWEEN 0 AND 100)
);
```
- **Relationships:** N:1 to `identity.admin_users`.
- **Expected Growth:** Low hundreds. Fully cached (Section 30) — read on nearly every request path, so the database is the durable source of truth but never the request-path bottleneck.

#### 8.13.4 `ops.broker_health_metrics`

**Purpose:** Time-series operational metrics per broker integration (API availability, latency, error rate, rate-limit usage) feeding the Broker Operations dashboard.

```sql
CREATE TABLE ops.broker_health_metrics (
    broker_id       UUID NOT NULL REFERENCES broker.brokers(id),
    bucket_time      TIMESTAMPTZ NOT NULL,
    avg_latency_ms     NUMERIC(10,2),
    error_rate_pct        NUMERIC(5,2),
    request_count           INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (broker_id, bucket_time)
) PARTITION BY RANGE (bucket_time);
```
- **Relationships:** N:1 to `broker.brokers`.
- **Expected Growth:** One row per broker per metrics bucket (e.g. 1-minute buckets) → tens of thousands of brokers × minutes is small in absolute terms (few dozen brokers realistically), but retained at fine granularity for a short window then rolled up — **partitioned daily**, aggressively downsampled after 30 days (Section 14).
- **Performance:** Composite PK is also the ideal range-scan index for "this broker's health over the last N hours."

---

### 8.14 Schema: `platform`

#### 8.14.1 `platform.schema_migrations`

**Purpose:** Canonical migration history (Section 16), typically owned by the migration tool itself (e.g. Flyway/Sqitch) rather than hand-maintained, but modeled here for completeness since it is part of the physical schema.

```sql
CREATE TABLE platform.schema_migrations (
    version         TEXT PRIMARY KEY,
    description     TEXT NOT NULL,
    checksum          TEXT NOT NULL,
    applied_by          TEXT NOT NULL,
    applied_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    execution_time_ms        INTEGER,
    success                     BOOLEAN NOT NULL
);
```
- **Relationships:** None — infrastructure metadata table.
- **Expected Growth:** One row per migration ever run — hundreds over the platform's lifetime. Never pruned.
- **Performance:** Trivial; read once at deployment time.


---

## 9. Normalization

The schema is designed to **Third Normal Form (3NF)** as the default for all transactional (OLTP) tables — every non-key attribute depends on the key, the whole key, and nothing but the key. Concretely:

- Customer identity (`identity.users`) is separated from customer profile (`customer.profiles`) is separated from investment preferences (`customer.investment_profiles`) is separated from risk preferences (`customer.risk_preferences`) — each is a distinct normalized entity with a single, non-overlapping responsibility, even though the source document describes them narratively as one "user profile."
- Strategy catalog metadata (`strategy.strategies`) is separated from version-specific data (`strategy.strategy_versions`) is separated from parameter schema (`strategy.strategy_parameters`) — release notes for version 2.3 never risk becoming inconsistent with release notes for version 2.4 because they are different rows, not different columns.
- Orders, executions, and risk evaluations are three separate tables rather than one wide "orders" table with fill columns and risk columns bolted on — this avoids update anomalies (an order can have zero, one, or many executions; forcing that into order columns would either lose data on partial fills or require repeating-group columns, both 1NF violations).
- Junction tables (`strategy_category_map`, `role_permissions`, `admin_user_roles`) resolve every many-to-many relationship rather than using array columns or comma-separated lists for anything that needs to be queried, joined, or referentially constrained from the "many" side.

**Boyce-Codd Normal Form (BCNF)** is achieved incidentally in nearly all tables because primary keys are surrogate UUIDs with no partial-dependency candidate keys other than the natural uniques already expressed as explicit `UNIQUE` constraints (e.g. `uq_users_email_active`, `uq_position_account_instrument_activation`).

**Where 3NF is deliberately not the end state:** JSONB columns (`strategy.strategy_parameters.default_value`, `deployment.activation_parameters.param_value`, `risk.risk_rules.rule_definition`, `trading.risk_evaluations.rules_evaluated`) hold semi-structured, strategy-defined data whose shape is not known to the database schema and is validated by the owning service, not by the RDBMS. This is a conscious boundary: normalizing "strategy parameters" into a fully generic EAV (entity-attribute-value) schema would satisfy textbook normalization but would defeat the platform's own "strategies function as plug-ins" principle — the database would need to understand every strategy's parameter shape in advance, exactly the tight coupling the source document prohibits.

---

## 10. Denormalization Decisions

Every denormalization in this schema is deliberate, bounded, and documented — never accidental. The complete list:

| # | Denormalized Element | Why | Consistency Mechanism |
|---|---|---|---|
| 1 | `deployment.activation_risk_limits` copies values from `customer.risk_preferences` (D-3) | Freezes the authorized risk envelope at activation time; global preference changes must not silently alter live automation | Re-copy only occurs on explicit re-authorization; source is traceable via `source_risk_preferences_id` |
| 2 | `strategy.strategies.avg_rating`, `review_count` | Avoids `COUNT`/`AVG` over `strategy_reviews` on every marketplace page load | Maintained by an `AFTER INSERT/UPDATE/DELETE` trigger on `strategy_reviews`, or async job for very high write volumes |
| 3 | `portfolio.portfolio_snapshots` | Avoids replaying the entire cash ledger + position history for every dashboard load | Nightly batch reconciliation job; table is explicitly documented as rebuildable, never authoritative |
| 4 | `portfolio.realized_pnl_events` | Strategy-level P&L attribution without joining orders→executions→positions per report | Written in the same transaction as the `position_history` row it derives from |
| 5 | `trading.risk_evaluations.rules_evaluated` as JSONB rather than a normalized `risk_evaluation_rule_results` table | Preserves flexibility as `risk.risk_rules` definitions evolve, without a migration every time a new rule is added | Read-only after write (immutable); no update-anomaly risk since it is never edited |
| 6 | `broker.broker_accounts.sync_status` / `last_synced_at` duplicated conceptually in `broker.broker_sync_log` | The account row needs an O(1) "current status" read without scanning the log; the log needs full history | The account row is updated transactionally at the end of every sync attempt recorded in the log |
| 7 | `risk.risk_rule_assignments.scope_id` has no physical FK (polymorphic) | A single assignment table serves four different scope types without four nullable FK columns | Enforced by application-layer validation against `scope_type`; documented explicitly as a trade-off (Section 8.10.2) |
| 8 | `audit.audit_log` has no physical FK to described entities (D-6) | Avoids a shared audit table taking a hard dependency on fourteen schemas' primary keys | Same-transaction write guarantee (Section 21) |

No table in this schema stores a derived monetary total as the *only* representation of that value — every denormalized financial figure (snapshot equity, realized P&L) is reconciled against and re-derivable from an underlying append-only ledger (cash_ledger, position_history), satisfying the source document's requirement that financial history "remain permanently auditable."


---

## 11. Partitioning Strategy

Partitioning targets exactly the tables identified in Section 8 as high-volume, append-heavy, and time-oriented. All partitioning uses native PostgreSQL declarative `RANGE` partitioning on a timestamp/date column, managed by `pg_partman` for automated creation and retirement.

| Table | Partition Key | Interval | Rationale |
|---|---|---|---|
| `audit.audit_log` | `occurred_at` | **Daily** | ~15M rows/day — monthly partitions would exceed comfortable single-partition size (~450M rows/partition) |
| `market.price_bars` | `bar_time` | **Daily** | ~7.7M rows/day at 1-minute granularity; daily partitions keep "recent bars" queries scanning one small partition |
| `trading.orders` | `created_at` | Monthly | ~540K/day ≈ 16M/month — comfortable monthly partition size |
| `trading.executions` | `executed_at` | Monthly | Similar volume profile to orders |
| `trading.order_state_transitions` | `occurred_at` | Monthly | 4–6× order volume, still comfortable monthly |
| `trading.risk_evaluations` | `evaluated_at` | Monthly | ≈ order volume |
| `portfolio.cash_ledger` | `occurred_at` | Monthly | High volume, financial record — never dropped, only detached to archive tier |
| `portfolio.position_history` | `closed_at` | Monthly | Tracks trading velocity |
| `portfolio.portfolio_snapshots` | `snapshot_date` | Monthly | One row/account/day; monthly is generous headroom |
| `portfolio.realized_pnl_events` | `occurred_at` | Monthly | Tied to `position_history` volume |
| `notification.notifications` | `created_at` | Monthly | High volume, non-financial |
| `identity.user_sessions` | `issued_at` | Monthly | Short-lived rows, easy to prune |
| `broker.broker_sync_log` | `started_at` | Monthly | Operational telemetry |
| `ops.alerts` | `triggered_at` | Monthly | Operational telemetry |
| `ops.broker_health_metrics` | `bucket_time` | Daily | Fine-grained metrics, short retention |
| `audit.admin_action_log` | `occurred_at` | Monthly | Low volume relative to `audit_log` |

**Partition creation** runs 3 partitions ahead of the current period via a scheduled `pg_partman` maintenance job, so write traffic never hits a missing-partition error. **Every index defined in Section 8 is created on the partitioned parent** (`CREATE INDEX ... ON <table>`), which PostgreSQL automatically propagates to each partition — new partitions inherit the full index set with no manual step.

**Local (non-partitioned) exclusion:** `trading.risk_evaluations`, `deployment.strategy_activations`, `portfolio.positions`, and all reference/lookup tables (`market.instruments`, `broker.brokers`, `strategy.categories`, etc.) are intentionally **not** partitioned — their row counts are bounded by "current state" rather than accumulating history, and partitioning a small table only adds planning overhead.

---

## 12. Archiving Strategy

Archiving is distinct from partitioning: partitioning organizes data that stays in the primary cluster; archiving moves data **out** of the primary cluster's hot storage once it ages past its active-query window, while preserving it for the full regulatory retention period (Section 31).

**Mechanism:** `pg_partman`'s retention policy `DETACH CONCURRENTLY`-es partitions older than a configured threshold. A background job then:

1. Exports the detached partition to columnar Parquet files in object storage (cheap, durable, queryable via an analytical engine such as Trino/Athena if needed for compliance reporting), or
2. Re-attaches it to a **foreign table** (via `postgres_fdw` or a dedicated archive Postgres instance on the `ts_archive` tablespace) so it remains queryable through the same schema if ever needed for an audit or legal hold, just at higher latency and lower cost.

| Table | Active Window (primary cluster) | Archive Trigger |
|---|---|---|
| `audit.audit_log` | 13 months | Older daily partitions exported to object storage after month 13 |
| `market.price_bars` (1-minute) | 90 days | Rolled up into `1h`/`1d` aggregates (kept indefinitely, much smaller), raw 1-minute detail archived after 90 days |
| `trading.order_state_transitions` | 24 months | Archived after 24 months (financial-adjacent but not itself a settlement record) |
| `notification.notifications` | 6 months | Archived/summarized after 6 months |
| `broker.broker_sync_log` | 3 months | Archived after 3 months; only aggregated error-rate metrics retained hot |
| `ops.alerts`, `ops.broker_health_metrics` | 6 months / 30 days respectively | Rolled into hourly/daily summary tables |
| `trading.orders`, `trading.executions`, `portfolio.cash_ledger`, `portfolio.position_history` | **Never archived out of the primary cluster within the regulatory retention window** (Section 31) — these are moved to the `ts_archive` tablespace (still attached, still queryable, just slower storage) rather than exported off-cluster, given financial-record retrieval obligations |

**Design principle:** Nothing that constitutes a financial record of what actually happened to a customer's money or holdings is ever moved somewhere it cannot be produced from within a reasonable SLA for a regulatory or customer request. Archiving lowers cost and keeps the hot working set small; it does not create a second, harder-to-reach copy of the truth.

---

## 13. Soft Delete Strategy

Two different deletion semantics are used, chosen per table based on what "deleted" actually means for that entity:

**A. Soft delete (`deleted_at TIMESTAMPTZ`) — used for entities a user or admin can voluntarily remove, but where the platform needs to preserve referential and historical integrity:**
- `identity.users` (account closure — the row is never physically deleted because `identity.users.id` is referenced by years of financial history in `trading`/`portfolio`/`audit`)
- `strategy.strategies` (retirement/withdrawal from the marketplace)

Every query against a soft-deletable table filters `WHERE deleted_at IS NULL` by default; this is enforced via a `_active` convenience view per table (e.g. `identity.active_users`) that application code queries by default, with the base table reserved for administrative/compliance access.

**B. Hard delete with cascade — used only where the data has no independent legal/financial significance and its sole purpose is supporting a now-irrelevant parent:**
- `deployment.activation_parameters`, `strategy.strategy_parameters` when a parent activation/version is deleted in a pre-production state
- `simulation.backtest_trades` when their parent `backtest_run` is pruned (Section 8.9.2) — a simulation, not a real financial event
- `identity.mfa_devices`, `identity.oauth_identities` on `ON DELETE CASCADE` from `identity.users` — but note this only fires on a genuine hard delete, which in practice is reserved for GDPR/right-to-erasure requests processed through a controlled admin workflow (Section 31), not for normal account closure (which is a soft delete)

**What is never soft-deleted:** Nothing in `trading`, `portfolio`, or `audit` ever has a `deleted_at` column. An order, an execution, a cash ledger entry, or an audit record is either fully present or (after its retention window) archived per Section 12 — it is never marked "deleted" while remaining in an ambiguous state in the primary table, because "soft-deleted but still there" is precisely the kind of ambiguity a financial ledger cannot tolerate.


---

## 14. Migration Strategy

**Tooling:** Flyway (or Sqitch) — versioned, checksummed, forward-only SQL migration files, tracked in `platform.schema_migrations`. Chosen over an ORM-driven auto-migration tool because the source document requires deployments to be safe and controlled ("every deployment should be repeatable... manual production changes should be minimized"), which favors explicit, reviewed SQL over generated DDL.

**Rules:**
1. Every migration is forward-only in production; rollback is achieved by writing and applying a new, reviewed *compensating* migration — never by reverting the applied one, to avoid the classic "down-migration was never actually tested" failure mode.
2. Migrations that would lock a large table (e.g. adding a `NOT NULL` column to `trading.orders`) are always written as the safe multi-step pattern: add nullable column → backfill in batches → add `NOT NULL` via `CHECK ... NOT VALID` + `VALIDATE CONSTRAINT` (which takes only a brief lock) rather than a single blocking `ALTER TABLE ... ADD COLUMN ... NOT NULL`.
3. New partitioned tables are created with their **first three partitions pre-created** by the migration itself; ongoing partition maintenance then hands off to `pg_partman`.
4. Every migration runs against a staging environment restored from a recent production backup (Section 25) before being approved for production, satisfying the source document's "release validation" and "deployment approval" requirements.
5. Breaking changes to a shared table are always released as **additive** first (new column/table alongside the old), with a separate, later migration removing the deprecated shape only after all consuming services have migrated — mirroring the source document's API versioning philosophy ("backward compatible whenever practical... breaking changes should follow controlled versioning") applied to the database layer.

---

## 15. Versioning Strategy

Three distinct kinds of "versioning" exist in this platform, and this document deliberately keeps them separate rather than conflating them:

1. **Schema versioning** — the structure of the database itself, tracked via Flyway/`platform.schema_migrations` (Section 14).
2. **Strategy versioning** — a product concept, modeled explicitly as data via `strategy.strategy_versions` (Section 8.5.3), because the source document requires strategies to have "version history, release notes" as user-facing information, and requires activations to be pinned to a specific version (Design Decision D-4) so a strategy publisher's update never silently changes a live customer's automation.
3. **Row-level optimistic-lock versioning** — the `version INTEGER` column present on every concurrently-mutable table, used for optimistic locking (Section 23), unrelated to either of the above.

This three-way separation is itself a design decision: early designs for platforms like this often conflate "schema version" with "record version," which breaks down the moment a table needs actual per-row concurrency control. Keeping them independent means schema migrations, strategy release management, and concurrency control can all evolve on separate cadences without interfering with one another.

---

## 16. Audit Tables

Already detailed in Section 8.12; this section summarizes the *policy* layer that governs them:

- **Write path:** Every service writes to `audit.audit_log` (or the narrower `audit.admin_action_log` for admin actions) **inside the same database transaction** as the business change it documents (Section 21) — never via a separate downstream consumer of an event stream for compliance-critical actions, because an audit record that can be "lost" between the business transaction committing and an async audit write succeeding is not actually an audit record.
- **Read path:** Audit tables are queried almost exclusively from the **security/compliance read-only roles** (`security_ro`, `compliance_ro`) and the read replica, never from application service roles beyond their own `INSERT`.
- **Immutability enforcement:** `REVOKE UPDATE, DELETE` from every role including the owning service's write role (Section 8.12.1) — the database itself, not application discipline, is what makes "no audit record should ever be modified" true.
- **Retention:** See Section 31; audit data is retained the longest of any category in the platform, consistent with Regulatory Readiness's requirement for "immutable audit records" and "configurable data retention."

---

## 17. Historical Data Storage

The platform distinguishes **current state** tables from **historical fact** tables throughout, using a consistent Slowly-Changing-Dimension-inspired pattern (Type 2-like, but implemented as insert-only fact tables rather than literal SCD2 "effective date range" columns on a dimension, since these are events, not dimensional attributes):

| Current State (mutable) | Historical Fact (append-only) |
|---|---|
| `portfolio.positions` (open only) | `portfolio.position_history` (closed positions, permanent) |
| `broker.broker_accounts.sync_status` | `broker.broker_sync_log` (every attempt) |
| `trading.orders.status` | `trading.order_state_transitions` (every transition) |
| *(none — cash has no "current row" at all)* | `portfolio.cash_ledger` (the balance is a computed aggregate, not a stored current value) |
| `ops.incidents.status` | Implicit via `status` transitions logged in `audit.audit_log` |
| `deployment.strategy_activations.status` | Implicit via `audit.audit_log` (activation lifecycle is lower-volume than order lifecycle, so a dedicated transition table was judged unnecessary — Section 12 denormalization principle: only add a dedicated history table where a hot, high-cardinality history genuinely needs its own index profile) |

This pattern gives every "what is true right now" query a small, fast table to hit, while every "how did we get here" or "prove what happened" query has a purpose-built, append-only, indexed table rather than having to reconstruct history by diffing snapshots of a mutable row.


---

## 18. Financial Data Integrity

The source document states plainly: *"An order executed twice is considered a critical system failure"* and *"historical financial records should never be overwritten."* This translates into concrete, mechanical database rules — not just process discipline:

1. **No `FLOAT`/`DOUBLE PRECISION` anywhere financial.** Every monetary and quantity column uses `NUMERIC` with an explicit precision/scale (`NUMERIC(18,6)` for prices/amounts, `NUMERIC(20,8)` for quantities, to accommodate fractional-share and future crypto-asset precision). Binary floating point cannot represent common decimal fractions exactly, and rounding drift is unacceptable in a cash ledger.
2. **Cash is an append-only ledger, not a mutable balance column** (Section 8.8.3). This is the single most important integrity decision in the schema: a mutable `balance` column can be updated incorrectly by a bug and there is no way to notice; a ledger's balance is *derived*, so any bug that miscalculates it is instantly detectable by replaying the ledger and comparing, and the ledger itself is never wrong because nothing ever updates it.
3. **Idempotency keys on every economically consequential write path:** `trading.orders.idempotency_key` (unique) for order creation, `trading.executions.broker_execution_ref` (unique) for fill processing. Both are enforced via `UNIQUE` constraint plus `INSERT ... ON CONFLICT DO NOTHING`, making retried writes provably safe rather than merely "unlikely to duplicate."
4. **Corrections are new rows, never edits.** A mistaken cash ledger entry is reversed by inserting an offsetting `'correction'` entry referencing the original — the original row is untouched, so the full history of "what we believed and when we corrected it" is preserved, which is itself an auditability requirement, not just an integrity one.
5. **Quantity and price `CHECK` constraints** (`quantity > 0`, `price > 0`, `filled_quantity <= quantity`, OHLC sanity checks on price bars) reject impossible states at write time rather than allowing the application layer to be the only defense.
6. **Every financial write is transactional with its consequences** (Section 21) — an execution is never recorded without its cash ledger entry and position update committing atomically in the same transaction.

---

## 19. Transaction Strategy

**Isolation level:** `READ COMMITTED` is the PostgreSQL default and is used for the large majority of read traffic. For the specific write paths where a lost update or a non-repeatable read inside a single transaction could produce an incorrect financial outcome, the platform explicitly upgrades to `REPEATABLE READ` or relies on the row-level optimistic lock (Section 23) instead of blanket `SERIALIZABLE`, which would add unnecessary contention/retry overhead platform-wide:

| Operation | Isolation / Locking Approach |
|---|---|
| Order creation | `READ COMMITTED` + `UNIQUE(idempotency_key)` — no isolation escalation needed; the constraint itself is the safety net |
| Execution processing → position + cash ledger update | Single transaction, `READ COMMITTED`, with the position row locked via `SELECT ... FOR UPDATE` before recomputing `avg_cost_basis`/`quantity` — this is the one place a genuine row-lock (not just optimistic version-check) is used, because the calculation itself (weighted-average cost basis) must see a consistent prior state, and a failed optimistic retry here would need to re-run a non-trivial calculation |
| Risk evaluation write | `READ COMMITTED`, single insert, no lock contention (append-only) |
| Strategy activation status change | `READ COMMITTED` + optimistic `version` check (Section 23) |
| Portfolio snapshot batch job | `REPEATABLE READ` for the duration of a single account's snapshot computation, so the ledger sum and position list it reads are mutually consistent even if new executions are being written concurrently for *other* accounts |

**Transaction boundaries are drawn around business outcomes, not database convenience.** The unit of work for "process a broker fill notification" is: insert `trading.executions` row → update or insert/delete `portfolio.positions` → insert `portfolio.cash_ledger` entry → update `trading.orders.filled_quantity`/`status` → insert `trading.order_state_transitions` row → insert `audit.audit_log` row — all six statements commit together or none do. This directly implements "every operation must either succeed completely or fail safely."

---

## 20. Concurrency Handling

Three concurrency hazards are explicitly designed against:

1. **Two executions for the same order arriving concurrently** (e.g. a partial fill followed immediately by the remainder filling) — handled by locking the specific `portfolio.positions` row via `SELECT ... FOR UPDATE` before applying either execution's effect, serializing the two updates safely without blocking unrelated positions.
2. **A user changing strategy configuration while the Trading Engine is mid-evaluation of that same activation** — handled by optimistic locking on `deployment.strategy_activations.version` (Section 23): the evaluation cycle reads the activation (and its version) at the start of the cycle; if a concurrent configuration change bumps the version before the cycle's resulting order would be created, the order-creation step re-reads the activation and re-validates rather than acting on stale configuration.
3. **Two scheduler workers both believing they own the same activation's execution cycle** (a horizontally-scaled worker fleet) — handled via `SELECT ... FOR UPDATE SKIP LOCKED` when workers claim a batch of due activations from `deployment.strategy_activations`, guaranteeing each activation's evaluation cycle is claimed by exactly one worker per tick without a separate distributed lock service.

**Deadlock avoidance:** all multi-row locking within a transaction acquires rows in a fixed, documented order (`orders` → `positions` → `cash_ledger`) across the entire codebase, eliminating lock-order-inversion deadlocks by convention, enforced via code review checklist rather than a database mechanism (Postgres has no native way to enforce lock ordering).

---

## 21. Optimistic Locking

Every table listed with a `version INTEGER NOT NULL DEFAULT 1` column (Section 6.3 convention) participates in application-level optimistic locking:

```sql
UPDATE deployment.strategy_activations
SET status = 'paused', version = version + 1  -- trigger also bumps this; shown explicitly for clarity
WHERE id = :activation_id AND version = :expected_version;
-- Application checks affected row count; 0 rows = a concurrent writer won, caller re-reads and retries.
```

Optimistic locking (rather than pervasive `SELECT ... FOR UPDATE`) is the default because the vast majority of concurrent-write scenarios in this platform are "two different actors independently decide to change the same low-contention row" (a user pausing an activation while a status webhook also updates it), not "many writers competing for the same row at high frequency." Pessimistic row locks (`FOR UPDATE`) are reserved for the narrow set of genuinely high-contention, calculation-sensitive paths identified in Section 21 (position updates during execution processing), where an optimistic retry storm under load would be worse than a brief lock wait.

**Tables using optimistic locking:** `identity.users`, `customer.*` profile tables, `broker.broker_accounts`, `strategy.strategies`, `deployment.strategy_activations`, `portfolio.positions` (in addition to its `FOR UPDATE` usage — belt-and-suspenders, since not every writer path goes through the lock-acquiring code path), `ops.incidents`, `ops.feature_flags`.


---

## 22. Database Security

Directly implementing the source document's Zero Trust and Security-Above-Everything principles at the data layer:

### 22.1 Role-Based Access Control (Database Level)

- Every microservice connects with its **own** least-privilege role (`identity_svc`, `broker_svc`, `trading_svc`, etc. — Section 6.1), never a shared "app" superuser role.
- No service role has `SUPERUSER`, `CREATEDB`, or `CREATEROLE`. Schema DDL is applied only by a dedicated migration role (`platform_migrator`), never by application runtime roles — application roles get exactly `SELECT`/`INSERT`/`UPDATE`/`DELETE` grants scoped to the tables their bounded context owns, and read-only grants on the specific reference tables from other schemas they legitimately read (e.g. `trading_svc` gets `SELECT` on `market.instruments`, never on `customer.profiles`).
- `trading_svc` is explicitly denied any grant on `broker.broker_credentials` — the Trading Engine calls the Broker Adapter Layer (a separate service holding the only role with credential access), it never reads broker secrets directly from the database itself, satisfying "the Trading Engine should never expose broker credentials."

### 22.2 Row-Level Security (RLS)

RLS is enabled on every customer-data table reachable by a customer-facing API role (as opposed to internal service roles, which already have coarse table-level grants), as defense-in-depth against an application-layer authorization bug:

```sql
ALTER TABLE portfolio.positions ENABLE ROW LEVEL SECURITY;

CREATE POLICY positions_owner_only ON portfolio.positions
    USING (broker_account_id IN (
        SELECT id FROM broker.broker_accounts WHERE user_id = current_setting('app.current_user_id')::uuid
    ));
```
Applied identically across `portfolio.*`, `trading.orders` (customer-facing reads), `deployment.strategy_activations`, `customer.*`, `notification.notifications`. Internal service roles used by the Trading Engine bypass RLS via `BYPASSRLS` grants scoped only to those specific trusted roles — a deliberate, narrow exception, not a blanket bypass.

### 22.3 Encryption

- **At rest:** Full-disk/volume encryption at the storage layer (cloud provider KMS), plus **column-level envelope encryption** via `pgcrypto` for the two highest-sensitivity secret categories: `broker.broker_credentials.access_token_encrypted`/`refresh_token_encrypted` and `identity.mfa_devices.secret_encrypted`. Column-level encryption keys are themselves wrapped by a cloud KMS master key, with `encryption_key_id` recorded per row to support key rotation without a big-bang re-encryption event.
- **In transit:** `sslmode=verify-full` enforced for every client connection, including internal service-to-database traffic (Zero Trust — "private networks alone are not considered sufficient protection").
- **In backups:** Backup files are encrypted independently of the live database's encryption (Section 25).

### 22.4 Secrets Never in the Database Schema Itself

Database connection credentials, KMS keys, and service-to-service auth tokens are never stored in any table — they live in the secrets manager (Vault / cloud Secrets Manager) referenced by the application, consistent with "Secrets should never appear inside source code... Secrets should remain centrally managed."

### 22.5 Least-Privilege Read Access for Support & Compliance

`support_ro` (Customer Support role) can read `customer.*` and non-sensitive `broker.broker_accounts` columns (via a view that excludes internal sync metadata) but has zero grants on `broker.broker_credentials`, `identity.user_credentials`, or `identity.mfa_devices` — mechanically enforcing "no access to secrets, no access to production credentials" from the Administrative Roles section of the source document.

---

## 23. Backup Strategy

| Backup Type | Frequency | Retention | Mechanism |
|---|---|---|---|
| Continuous WAL archiving | Continuous | 35 days | Streamed to object storage; enables point-in-time recovery (PITR) to any second within the window |
| Full base backup | Daily | 35 days rolling, plus 12 monthly snapshots retained 1 year | `pg_basebackup` or cloud-native snapshot, taken from a replica to avoid load on the primary |
| Logical backup (`pg_dump`) of critical schemas | Weekly | 90 days | Independent recovery path in case of physical corruption affecting the WAL/base-backup chain; also used to seed staging environments (Section 14) |
| Cross-region backup replication | Continuous (async) | Matches primary retention | Backups replicated to a second geographic region for disaster recovery |

All backups are encrypted at rest with a key independent of the primary database's encryption key, and backup integrity (restorability) is verified automatically — see Section 24. Backup and restore procedures are treated as first-class, tested infrastructure, not an afterthought, directly per the source document's "Disaster recovery should be planned before production deployment... recovery procedures should be documented and periodically validated."

---

## 24. Restore Strategy

**Recovery Objectives:**

| Scenario | RPO (data loss tolerance) | RTO (time to restore) |
|---|---|---|
| Single-table logical corruption (e.g. bad migration) | 0 (restore specific rows from PITR to a scratch instance, replay forward) | < 2 hours |
| Primary instance failure | ~0 (automatic failover to synchronous-enough replica) | < 5 minutes (automated failover) |
| Full region loss | < 5 minutes (last replicated WAL) | < 1 hour (promote cross-region standby, Section 25) |
| Full cluster/backup-chain corruption | Up to 24 hours (fall back to last verified logical backup) | < 4 hours |

**Automated restore drills:** A scheduled job restores the most recent base backup + WAL into an isolated environment weekly and runs data-integrity checks (row counts, checksum comparisons on `audit.audit_log` and `portfolio.cash_ledger` against the primary) — satisfying "disaster testing" and "recovery procedures should be... periodically validated" as an automated, not manual-only, practice.

**Runbook principle:** Every restore path is scripted and idempotent (safe to re-run), and every restore target defaults to a **new, isolated instance**, never an in-place restore over a still-reachable primary — preventing an operator error during an incident from making an already-bad situation catastrophically worse.


---

## 25. Performance Optimization

Performance work follows the source document's explicit ordering: *"Speed is important. Correctness is mandatory... prioritize deterministic and accurate execution over unnecessary optimization."* Concretely:

- **Index discipline:** Every index in Section 8 exists because a named, real access pattern needs it (documented inline per table) — not speculatively. Unused indexes are actively pruned using `pg_stat_user_indexes` (`idx_scan = 0` over a full business cycle) since every index is write-amplification cost on the platform's highest-write-volume tables.
- **Partial indexes** are used aggressively wherever a query pattern only ever cares about a subset of rows (`WHERE deleted_at IS NULL`, `WHERE status IN (open states)`, `WHERE read_at IS NULL`) — this keeps hot indexes small regardless of total historical table size, which matters enormously once `trading.orders` and `audit.audit_log` reach billions of rows.
- **Covering indexes** (`INCLUDE`) are used on the highest-frequency point-lookup paths (e.g. `trading.orders` open-order index includes `instrument_id`, `quantity` so the Order Management Service's "what's outstanding for this account" query is answered entirely from the index without a heap fetch).
- **`autovacuum` tuning per table class:** append-only, high-churn tables (`trading.orders`, `portfolio.positions`) get more aggressive `autovacuum_vacuum_scale_factor` settings than default, since dead-tuple bloat on a frequently `UPDATE`d row like an open position directly degrades the platform's most latency-sensitive read path.
- **Connection pooling (PgBouncer, transaction mode)** keeps PostgreSQL's own connection/backend overhead bounded regardless of how many application instances scale out horizontally.
- **Query plan monitoring** via `pg_stat_statements`, feeding directly into the Administration Platform's "database performance," "database latency" operational metrics — this is not a separate concern from the product's own observability philosophy, it *is* that philosophy applied to the database.
- **No `SELECT *` in any documented access pattern in this design** — every query in application code names its columns, both for plan stability (covering-index eligibility) and to make future column additions non-breaking.

---

## 26. Database Scaling

Scaling follows the platform-wide principle that *"increasing customer volume should require additional infrastructure rather than architectural redesign."* The scaling path is staged, matching the Master Project Description's own Product Evolution Stages:

**Stage 1 (Foundation) — current design target:** Single primary + N read replicas, vertical scaling (larger instance class) as the first lever, schema-per-bounded-context within one cluster (Section 4).

**Stage 2 (Expansion) — horizontal read scaling:** Additional read replicas dedicated by workload (one pool for the Customer Portal's dashboard reads, a separate pool for the Administration Platform's reporting/BI queries, Section 27) so that a heavy ad-hoc admin report can never starve customer-facing read latency (fault isolation principle applied to database load).

**Stage 3 (Intelligence) / Stage 4 (Ecosystem) — context extraction and/or sharding:**
- Any bounded context whose write volume outgrows a single primary (the leading candidates by the growth figures in Section 8 are `audit`, `market.price_bars`, and `trading`/`portfolio`) is extracted to its **own physical PostgreSQL cluster**, which is a low-risk move precisely *because* ownership was already enforced at the schema/role level from Day 1 (Design Decision D-2) — no application code needs to change its data-access boundaries, only its connection configuration and the (already-narrow) set of genuinely cross-context queries need to move from a SQL join to a service call.
- Within a still-large single context (e.g. `trading`/`portfolio` at institutional scale), **hash-partitioning by `broker_account_id`** (via Postgres declarative partitioning composed with the existing range partitioning, or via an external sharding layer like Citus) becomes viable specifically because every hot table in these schemas already carries `broker_account_id` as a natural, always-present sharding key — this was a deliberate schema design choice (every trading/portfolio table's first meaningful column is the account/activation it belongs to) to keep this option open without a schema rewrite later.

**What is explicitly out of scope for Year 1:** multi-region active-active writes, cross-shard distributed transactions. The source document's own staged evolution model, and the "correctness over speed" principle, argue against taking on that complexity before write volume actually requires it.

---

## 27. Read Replicas

At least two logically separate replica pools exist from Stage 1, both fed by standard PostgreSQL streaming (async) replication from the single primary:

1. **Customer-facing read pool** — serves the Customer Dashboard, Portfolio Management, and Strategy Marketplace browsing (Section 8's read-heavy, latency-sensitive queries: marketplace search, portfolio snapshots, notification lists). Replication lag SLA target: < 1 second under normal load.
2. **Analytics/reporting read pool** — serves the Administration Platform's Business Intelligence dashboards, compliance reporting queries against `audit.audit_log`, and any long-running ad-hoc query an operator might run. This pool is explicitly allowed **higher replication lag tolerance** (seconds to low minutes) in exchange for isolation — a 30-second analytical query against a partitioned `audit_log` table must never be able to compete for I/O with a customer's live portfolio page load, which is why it never runs against the same replica pool.

**What never reads from a replica:** any read that is part of a financial write transaction (e.g. reading the current position before applying an execution) always reads from the **primary**, inside the same transaction that will write — reading stale replica data as the basis for a financial state mutation would reintroduce exactly the "inconsistent portfolio state" the source document prohibits.

---

## 28. Caching Integration

Caching exists to reduce load and latency for data that is safe to be briefly stale — never as a shortcut around the database being the source of truth for financial state, directly per the source document's Caching Philosophy: *"Financial transactions should never depend upon stale cached information."*

| Cached Data | Cache | TTL / Invalidation |
|---|---|---|
| `market.instruments` reference data | Redis / in-process | Long TTL (hours) + explicit invalidation on admin edit |
| `strategy.categories`, `strategy.strategy_parameters` per version | Redis | Long TTL; strategy versions are immutable once published, so caching them is essentially free of staleness risk |
| `risk.risk_rules` + `risk_rule_assignments` | In-process, refreshed on a short poll interval (seconds) | The Risk Engine explicitly tolerates a few seconds of staleness here in exchange for zero database round-trips per order evaluation — an acceptable trade because risk rules change on an operational timescale (minutes/hours), not a per-order one |
| `ops.feature_flags` | Redis, pub/sub invalidation on change | Near-real-time invalidation via `LISTEN`/`NOTIFY` from Postgres to the cache-invalidation worker |
| `identity.admin_users` RBAC (roles/permissions) | In-process, short TTL | Cheap to recompute; changes are rare and low-risk to be briefly stale for a read decision (write-path authorization always re-checks fresh) |
| Session validity (`identity.user_sessions`) | Redis, as the **primary** lookup path with Postgres as the durable backing store | A session cache miss falls through to Postgres; a session **revocation** always writes through to Postgres synchronously before the cache entry is invalidated, so "logged out" can never be undone by a stale cache read |
| **Never cached:** cash balances, position quantities, order status, buying power | — | These are always read live from the primary/replica per the transaction rules in Section 27 — this is the direct database-layer expression of the source document's caching philosophy statement above |

---

## 29. Retention Policies

| Data Category | Retention Period | Basis |
|---|---|---|
| Financial records: `trading.orders`, `trading.executions`, `portfolio.cash_ledger`, `portfolio.position_history` | Minimum 7 years, permanent by default | Standard financial-services retention baseline; "historical financial records should never be overwritten," Regulatory Readiness |
| `audit.audit_log`, `audit.admin_action_log` | Minimum 7 years (hot for 13 months, archived thereafter) | "Immutable audit records," Regulatory Readiness's "configurable data retention" |
| `customer.agreement_acceptances` | Full account lifetime + 7 years post-closure | Consent/authorization evidence must outlive the decisions it justified |
| `identity.user_sessions`, `broker.broker_sync_log`, `ops.alerts`, `ops.broker_health_metrics` | 3–6 months hot, aggregated summaries kept indefinitely | Operational telemetry, not evidentiary |
| `notification.notifications` | 6 months detail, then deleted (not just archived — no regulatory basis to retain) | Non-financial, non-evidentiary UX data |
| `market.price_bars` (raw 1-minute) | 90 days raw, hourly/daily rollups indefinite | Balances backtesting fidelity needs against storage cost |
| `simulation.backtest_trades` | Deleted with parent run per user/admin action, or after 12 months if the run is never revisited | Simulated, not actual, financial events |
| Personal data subject to erasure requests (`identity.users`, `customer.*`) | Retained under legal hold / regulatory minimum even after a deletion request, per applicable law | Regulatory Readiness explicitly anticipates jurisdiction-specific requirements; retention periods are configuration, not hardcoded, satisfying "configurable data retention" |

**Configurability:** retention windows for every category above are stored as configuration (`ops.feature_flags`-style key/value or a dedicated `platform.retention_policies` table, not shown in full DDL for brevity) rather than hardcoded into partition-maintenance scripts, so that international expansion into a jurisdiction with a different mandated retention period requires a configuration change, not a schema or code change — directly satisfying "the platform should provide architectural support for... configurable data retention."


---

## 30. Schema Diagrams — Full Platform Overview

```mermaid
erDiagram
    USERS ||--|| PROFILES : has
    USERS ||--o{ BROKER_ACCOUNTS : connects
    USERS ||--o{ STRATEGY_ACTIVATIONS : activates
    PROFILES ||--|| RISK_PREFERENCES : has
    BROKER_ACCOUNTS ||--|| BROKER_CREDENTIALS : secured_by
    BROKER_ACCOUNTS ||--o{ POSITIONS : holds
    BROKER_ACCOUNTS ||--o{ CASH_LEDGER : books
    STRATEGIES ||--o{ STRATEGY_VERSIONS : has
    STRATEGY_VERSIONS ||--o{ STRATEGY_ACTIVATIONS : instance_of
    STRATEGY_ACTIVATIONS ||--|| ACTIVATION_RISK_LIMITS : bounded_by
    STRATEGY_ACTIVATIONS ||--o{ ORDERS : generates
    INSTRUMENTS ||--o{ ORDERS : trades
    INSTRUMENTS ||--o{ POSITIONS : of
    ORDERS ||--o{ EXECUTIONS : fills
    ORDERS ||--o{ RISK_EVALUATIONS : evaluated_by
    ORDERS ||--o{ ORDER_STATE_TRANSITIONS : records
    EXECUTIONS ||--o{ CASH_LEDGER : settles
    POSITIONS ||--o{ POSITION_HISTORY : closes_into
    POSITION_HISTORY ||--o{ REALIZED_PNL_EVENTS : attributes
    RISK_RULES ||--o{ RISK_RULE_ASSIGNMENTS : scoped_by
```

*(Full per-context diagrams appear inline with each bounded context in Section 8; this diagram shows only the cross-context relationships that matter for understanding end-to-end data flow — order placement through settlement.)*

### 30.1 End-to-End Data Flow (Automated Trade)

```mermaid
sequenceDiagram
    participant SEF as Strategy Execution Framework
    participant DEP as deployment.strategy_activations
    participant TRD as trading.orders
    participant RSK as trading.risk_evaluations
    participant BRK as Broker Adapter Layer
    participant EXE as trading.executions
    participant PRT as portfolio.positions / cash_ledger
    participant AUD as audit.audit_log

    SEF->>DEP: Read active activation + risk limits
    SEF->>TRD: INSERT order (idempotency_key, ON CONFLICT DO NOTHING)
    TRD->>RSK: INSERT risk evaluation (approved/rejected)
    alt approved
        RSK->>BRK: Submit order
        BRK->>EXE: Broker confirms fill (broker_execution_ref, ON CONFLICT DO NOTHING)
        EXE->>PRT: Same transaction: update position, insert cash ledger entry
        PRT->>TRD: Update order.filled_quantity / status
        TRD->>AUD: INSERT audit row (same transaction)
    else rejected
        RSK->>TRD: Update order.status = risk_rejected
        RSK->>AUD: INSERT audit row (same transaction)
    end
```

---

## 31. Appendix

### A. Full Schema List

`identity` · `customer` · `broker` · `market` · `strategy` · `deployment` · `trading` · `portfolio` · `simulation` · `risk` · `notification` · `audit` · `ops` · `platform`

### B. Table Count Summary

| Schema | Table Count |
|---|---|
| identity | 9 |
| customer | 5 |
| broker | 4 |
| market | 4 |
| strategy | 7 |
| deployment | 3 |
| trading | 4 |
| portfolio | 5 |
| simulation | 2 |
| risk | 2 |
| notification | 2 |
| audit | 2 |
| ops | 4 |
| platform | 1 |
| **Total** | **54** |

### C. Design Decisions Index

| ID | Summary |
|---|---|
| D-1 | Data ownership enforced via database role grants, not convention |
| D-2 | Single physical cluster, schema-per-context, extractable later without app rework |
| D-3 | Risk limits copied to activation at authorization time, not live-joined |
| D-4 | Activations pin to a specific `strategy_version_id`, never a floating strategy |
| D-5 | Paper trading shares `trading`/`portfolio` schema via `environment` column; backtesting gets its own schema |
| D-6 | `audit.audit_log` has no physical FK to described entities; integrity via same-transaction write guarantee |

### D. Open Items for Follow-On Documents

This Database Design Document is implementation-ready for Stage 1 (Foundation). The following are explicitly deferred to the documents named in the Master Project Description's closing paragraph (PRD, SRS, System Architecture, Security Architecture, API Specifications) rather than addressed here, since they are outside a database design document's scope:

- Exact API contracts exposed over this schema
- Detailed data-retention values per specific jurisdiction (modeled here as configurable, Section 31, but actual values are a compliance/legal deliverable)
- Machine learning feature-store schema for Stage 3 "Intelligence" capabilities (deliberately not designed prematurely, per the source document's Innovation Philosophy: "novelty alone should never justify architectural change")
- Options/futures/crypto/FX instrument-specific attribute extensions to `market.instruments` (the table is designed to accept them via the existing `asset_class` check constraint + a future `instrument_attributes JSONB` extension column, without a breaking change, when those markets are actually built per the Long-Term Product Evolution roadmap)

---

*End of Database Design Document.*
