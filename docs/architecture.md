**SYSTEM ARCHITECTURE DOCUMENT**

**Autonomous Investment & Algorithmic Trading Platform**

*Document 2 of 6 — Derived from the Master Project Description and the
Software Requirements Specification (SRS)*

Covering: Service Architecture · Communication Architecture · Deployment
Architecture · Networking Architecture · Data Flow

Version 1.0

Status: Draft for Review

July 2026

Table of Contents

1\. Introduction

1.1 Purpose

This System Architecture Document (SAD) defines the concrete service
topology, communication patterns, deployment model, network design, and
data flow for the Autonomous Investment & Algorithmic Trading Platform.
It translates the architectural principles and functional requirements
captured in the Master Project Description and the Software Requirements
Specification (SRS, Document 1 of 6) into an implementable architecture.

Where the SRS defines what the platform must do, this document defines
how the platform is structured to do it: which services exist, how they
talk to one another, where they run, how the network is segmented, and
how data flows between the Customer Portal, the Trading Engine, and the
Administration & Operations Platform.

1.2 Scope

This document covers architecture for all three primary applications and
the shared platform-wide infrastructure that supports them:

- Customer Portal — public-facing investor application.

- Trading Engine — private, non-public execution core.

- Administration & Operations Platform — internal-only operations
  application.

- Shared platform services — API gateway, identity, event bus, data
  stores, observability, secrets management.

It addresses five architectural concerns in depth: (1) service
decomposition and responsibilities, (2) synchronous and event-driven
communication, (3) deployment topology and release management, (4)
network segmentation and zero-trust controls, and (5) data ownership,
storage, and flow, including the treatment of financial data integrity
and audit immutability.

Detailed schema design is deferred to the Database Design Document;
concrete authentication, encryption, and threat-model mechanisms are
deferred to the Security Architecture Document; this SAD establishes the
structural boundaries within which those documents operate.

1.3 Relationship to Other Documents

| **Document**                                | **Relationship to this SAD**                                                                                                                              |
|---------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------|
| Master Project Description                  | Source of product vision, philosophy, and the three-application structure this SAD implements.                                                            |
| Software Requirements Specification (SRS)   | Source of functional (FR-CP/FR-TE/FR-AO) and non-functional (NFR-\*) requirements that every architectural decision in this document traces back to.      |
| Database Design Document (downstream)       | Will define concrete schemas, entities, and constraints for the data stores identified in Section 7.                                                      |
| Security Architecture Document (downstream) | Will define concrete authentication/authorization mechanisms, encryption standards, and threat models for the zero-trust boundaries defined in Section 6. |
| AI Development Constitution (downstream)    | Will define coding and review standards for engineers and AI coding agents implementing the services catalogued in Section 3.                             |
| Development Roadmap (downstream)            | Will sequence delivery of the services and infrastructure defined here across the Foundation → Expansion → Intelligence → Ecosystem stages.               |

1.4 Non-Negotiable Architectural Constraints

The following constraints are treated as fixed inputs to every decision
in this document. They originate directly from the Master Project
Description and Section 2.5 of the SRS and are not subject to trade-off
against convenience or delivery speed.

- The Customer Portal shall never execute trades; all execution occurs
  inside the Trading Engine.

- The Trading Engine shall never expose a public interface and shall
  never be directly reachable from the internet.

- The Administration & Operations Platform shall never be accessible to
  customers.

- Every strategy (curated or custom) must run as a plugin behind a
  standardized execution interface; the Trading Engine must never
  require code changes to add a new strategy.

- All broker communication must flow through a single Broker Adapter
  Layer; no strategy or business logic may call a broker API directly.

- Every proposed trade must pass through the centralized Risk Engine
  before it can reach a broker, regardless of which strategy produced
  it.

- Market data access must be abstracted behind a provider interface so
  that data vendors are interchangeable.

- Every service-to-service request is authenticated under Zero Trust;
  network location (e.g., “inside the VPC”) is never treated as
  sufficient authorization.

- Secrets must never appear in source code, frontend bundles, client
  storage, logs, or error messages, and must be centrally managed.

- Historical financial records and audit logs are append-only and must
  never be edited or overwritten.

2\. Architectural Overview

2.1 Architectural Style

The platform is a cloud-native, event-driven distributed system composed
of three independently deployable applications, each with a single
clearly defined responsibility, and a set of shared platform services
consumed by all three. Business logic lives exclusively in backend
services; frontends are presentation layers. Services communicate
through versioned APIs for request/response interactions and through an
event bus for state-change propagation, keeping subsystems loosely
coupled and independently scalable.

2.2 High-Level System Architecture

Figure 1 shows the three primary applications, the shared infrastructure
they depend on, and the external systems the platform integrates with.
The Customer Portal sits in the public-facing tier; the Trading Engine
sits in a private tier with no inbound public route; the Administration
& Operations Platform sits in a restricted internal tier reachable only
by platform personnel.

<img src="media/542e126c7229917310f2e219971a7b682596c172.png"
style="width:6.25in;height:2.73958in" />

*Figure 1 — High-Level System Architecture*

2.3 Application Responsibilities

| **Application**                      | **Exposure**                                         | **Primary Responsibility**                                                                                                                                                              | **Explicitly Excluded**                                                           |
|--------------------------------------|------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|-----------------------------------------------------------------------------------|
| Customer Portal                      | Public internet (web, future mobile)                 | Onboarding, profile, dashboard, strategy marketplace browsing/configuration, portfolio views, manual order entry, notifications, reporting.                                             | Trade execution, strategy evaluation, direct broker communication.                |
| Trading Engine                       | Private network only — no public ingress             | Strategy execution, market analysis, signal generation, risk validation, order management, broker communication, portfolio synchronization, reconciliation.                             | User authentication, UI rendering, customer profile management, admin dashboards. |
| Administration & Operations Platform | Internal-only, authenticated corporate network / VPN | Operational visibility, customer support tooling, strategy operations console, security operations center, incident/alert management, audit, business intelligence, emergency controls. | Customer trading activity, strategy execution.                                    |

2.4 Governing Architectural Principles

Every service in every application is designed against the same set of
cross-cutting principles:

- Modularity — services are independently replaceable; broker
  integrations, market data providers, strategies, notification
  providers, and analytics modules are all pluggable.

- Security by default — Zero Trust between services; least-privilege
  access; auditability of every sensitive action.

- Observability first — every service exposes health, metrics,
  structured logs, and traces before it exposes business functionality.

- Event-driven decoupling — state changes are published as events rather
  than requiring synchronous chains of calls.

- Fault isolation — a failure in one broker, one strategy, or one
  customer's execution must never cascade to another.

- Correctness over speed — in the Trading Engine specifically, a delayed
  order is acceptable; a duplicate or incorrect order is a critical
  failure.

- Infrastructure as Code — every environment is reproducible from
  version-controlled definitions, never hand-configured.

3\. Service Architecture

This section catalogues the services within each application and the
shared platform layer. Identifiers use the prefixes SVC-CP (Customer
Portal), SVC-TE (Trading Engine), SVC-AO (Administration & Operations),
and SVC-PLAT (shared platform services) for traceability into the
Database Design and Security Architecture documents.

3.1 Customer Portal Services

The Customer Portal is composed of a thin presentation layer backed by a
set of Backend-for-Frontend (BFF) and domain services. It never calls
brokers or executes trades directly; write operations for automation are
expressed as configuration and authorization records that the Trading
Engine acts upon, and manual orders are submitted through the same Order
Management System used by automated strategies.

| **ID**    | **Service**                         | **Responsibility**                                                                                                                                                          | **Traces to** |
|-----------|-------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------|---------------|
| SVC-CP-01 | Identity & Onboarding Service       | Account creation, email verification, MFA enrollment, identity verification framework, agreement acceptance.                                                                | FR-CP-001–014 |
| SVC-CP-02 | Profile Service                     | Owns personal, investment, automation, risk, and broker-linkage profile data that drives personalization.                                                                   | FR-CP-020–025 |
| SVC-CP-03 | Dashboard Aggregation Service (BFF) | Composes portfolio, automation, and notification state from multiple domains into a single dashboard read model.                                                            | FR-CP-030–038 |
| SVC-CP-04 | Portfolio Read Service              | Presents holdings, positions, allocation, and performance; sources authoritative data via events from the Trading Engine's Portfolio Engine — never computes truth locally. | FR-CP-040–046 |
| SVC-CP-05 | Strategy Marketplace Service        | Strategy catalog, search/filter/discovery, documentation, lifecycle-stage display, verification badges.                                                                     | FR-CP-050–054 |
| SVC-CP-06 | Strategy Configuration Service      | Captures and validates strategy activation parameters before handing an authorized configuration to the Trading Engine.                                                     | FR-CP-055–057 |
| SVC-CP-07 | Custom Strategy Builder Service     | Rule-based / visual / code-based authoring surface for advanced users; submits candidate strategies for validation.                                                         | FR-CP-060–063 |
| SVC-CP-08 | Paper Trading Service               | Requests and displays simulated executions; delegates actual simulation to the Trading Engine's execution pipeline in paper mode.                                           | FR-CP-070–072 |
| SVC-CP-09 | Manual Order Service                | Accepts manual market/limit/stop order requests and submits them into the same Order Management System as automated orders.                                                 | FR-CP-080–086 |
| SVC-CP-10 | Notification Preference Service     | Per-category notification channel configuration; actual dispatch is performed by the Trading Engine's Notification Dispatcher.                                              | FR-CP-090–092 |
| SVC-CP-11 | Reporting & Analytics Service       | Portfolio/strategy performance, risk, drawdown, allocation, and benchmark analytics for customer consumption.                                                               | FR-CP-100–110 |

3.2 Trading Engine Services

The Trading Engine is the private execution core. It has no user-facing
interface and communicates only with the Customer Portal (indirectly,
via events and configuration), the Administration Platform (via scoped
operational APIs), brokers, and market data providers. Every service
below owns its own data and communicates through the internal event bus
or narrowly-scoped internal APIs.

| **ID**    | **Service**                    | **Responsibility**                                                                                                                                                                                 | **Traces to**            |
|-----------|--------------------------------|----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|--------------------------|
| SVC-TE-01 | Market Data Service            | Abstracts one or more market data providers behind a single interface; normalizes prices, OHLC candles, corporate actions, sessions, and holidays.                                                 | FR-TE-020–024            |
| SVC-TE-02 | Strategy Manager               | Loads user and strategy configuration; tracks strategy lifecycle stage (Draft → ... → Retirement).                                                                                                 | FR-TE-013–014            |
| SVC-TE-03 | Strategy Execution Engine      | Hosts strategies as sandboxed plugins behind a standardized Input → Strategy Interface → Execution Result contract; evaluates strategies continuously and independently.                           | FR-TE-010–015            |
| SVC-TE-04 | Risk Engine                    | Centralized, mandatory gate for every candidate order; validates position size, allocation, exposure, drawdown, cash/buying power, and session rules against configurable (never hardcoded) rules. | FR-TE-050–054            |
| SVC-TE-05 | Order Management Service (OMS) | Central authority for order lifecycle: creation, validation, duplicate detection, retries, partial fills, cancellation, expiration, reconciliation.                                                | FR-TE-040–043            |
| SVC-TE-06 | Broker Adapter Layer           | One adapter per broker exposing a consistent internal contract for auth, session, order submission/modification/cancellation, position/balance retrieval, and execution confirmation.              | FR-TE-030–032            |
| SVC-TE-07 | Portfolio Engine               | Authoritative financial state per customer: holdings, cash, cost basis, realized/unrealized P&L, strategy attribution — always derived from verified broker responses, never assumptions.          | FR-TE-060–061            |
| SVC-TE-08 | Trade Reconciliation Service   | Cross-checks OMS and Portfolio Engine state against broker-of-record data to detect and resolve drift.                                                                                             | FR-TE-041, FR-TE-061     |
| SVC-TE-09 | Execution Scheduler            | Coordinates strategy schedules against exchange calendars, time zones, holidays, and maintenance windows; guarantees deterministic execution timing.                                               | FR-TE-070–071            |
| SVC-TE-10 | Execution Logger               | Structured, immutable telemetry for every pipeline stage, including risk rejections and broker errors — the primary source for explainability.                                                     | NFR-TRANS-001            |
| SVC-TE-11 | Notification Dispatcher        | Publishes trade, risk, and system notifications to configured channels on behalf of both automated and manual activity.                                                                            | FR-CP-090–092            |
| SVC-TE-12 | Analytics Pipeline             | Consumes execution and portfolio events to produce the datasets behind Customer Portal reporting and Admin Platform business intelligence.                                                         | FR-CP-100–110, FR-AO-130 |

3.2.1 Strategy Plugin Architecture

Strategies — whether platform-curated, premium, enterprise, or
user-authored — are never embedded inside Trading Engine code. Each
strategy is packaged as an isolated, sandboxed plugin implementing a
fixed interface: it receives normalized market and portfolio input, and
returns a set of candidate order intents. The Strategy Execution Engine
treats every strategy identically once loaded; only permissions and
verification status differ between an internal and an external strategy.
This means onboarding a new strategy is a deployment and verification
event, never a Trading Engine code change.

3.3 Administration & Operations Platform Services

| **ID**    | **Service**                              | **Responsibility**                                                                                                                                                                            | **Traces to**                |
|-----------|------------------------------------------|-----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|------------------------------|
| SVC-AO-01 | Access & RBAC Service                    | Enforces least-privilege, role-scoped access for Customer Support, Trading Operations, Infrastructure Operations, Security Operations, Platform Administrator, and Super Administrator roles. | FR-AO-001–006                |
| SVC-AO-02 | Operations Dashboard Service             | Real-time composite view of platform, engine, broker, market data, database, and queue health.                                                                                                | FR-AO-010                    |
| SVC-AO-03 | Customer Management Service              | Read-mostly customer lookup: profile, broker connections, strategy assignments, portfolio status, support and audit history, with sensitive fields masked.                                    | FR-AO-020–021                |
| SVC-AO-04 | Strategy Operations Console              | Strategy lifecycle management, deployment, rollback, verification workflow, and production activation gating.                                                                                 | FR-AO-030–031                |
| SVC-AO-05 | Trading Operations Console               | Live visibility into order flow, broker/market latency, throughput, and risk-engine decisions for early abnormal-behavior detection.                                                          | FR-AO-040                    |
| SVC-AO-06 | Broker & Market Data Operations Service  | Per-integration operational metrics and automatic fallback triggering when a provider degrades.                                                                                               | FR-AO-050–051, FR-AO-060–061 |
| SVC-AO-07 | Security Operations Center (SOC) Service | Authentication/authorization monitoring, suspicious activity and credential-misuse detection, centralized security visibility.                                                                | FR-AO-070–071                |
| SVC-AO-08 | Incident & Alert Management Service      | Structured incident lifecycle (Detected → ... → Archived) and severity-based alert routing/escalation.                                                                                        | FR-AO-080–091                |
| SVC-AO-09 | Infrastructure Monitoring Service        | Aggregates compute, storage, network, database, and certificate-expiry metrics with historical retention.                                                                                     | FR-AO-100                    |
| SVC-AO-10 | Deployment & Feature Flag Service        | Deployment history, rollback, environment promotion, and independent feature-flag control.                                                                                                    | FR-AO-110–111                |
| SVC-AO-11 | Audit Center Service                     | Immutable, queryable record of every administrative and security-relevant action (who/what/when/where/why).                                                                                   | FR-AO-120–121                |
| SVC-AO-12 | Business Intelligence Service            | Executive analytics: AUM, adoption, retention, availability, and growth metrics.                                                                                                              | FR-AO-130                    |
| SVC-AO-13 | Emergency Control Service                | Elevated, fully audited controls for global/broker/strategy pause, customer suspension, and maintenance mode.                                                                                 | FR-AO-140–141                |

3.4 Shared Platform Services

| **ID**      | **Service**                | **Responsibility**                                                                                                        |
|-------------|----------------------------|---------------------------------------------------------------------------------------------------------------------------|
| SVC-PLAT-01 | API Gateway                | Single public entry point for the Customer Portal; TLS termination, rate limiting, request validation, routing.           |
| SVC-PLAT-02 | Identity Provider (IdP)    | Email/password, OAuth, MFA, session and token lifecycle for customers; separate realm for internal staff SSO.             |
| SVC-PLAT-03 | Event Bus / Message Broker | Durable, ordered (per-key) event streaming backbone connecting all three applications and their internal services.        |
| SVC-PLAT-04 | Secrets Manager / KMS      | Central storage and rotation of credentials, API keys, and encryption keys; never embedded in code or config.             |
| SVC-PLAT-05 | Observability Platform     | Metrics, structured log aggregation, and distributed tracing consumed by engineering and surfaced in the Admin Platform.  |
| SVC-PLAT-06 | Feature Flag Service       | Runtime toggles for strategies, brokers, regional rollouts, and experimental functionality, consumed by all applications. |

4\. Communication Architecture

4.1 Communication Patterns Overview

The platform uses two complementary communication styles. Synchronous
request/response APIs (REST/gRPC) are used where a caller needs an
immediate, consistent answer — for example, a user submitting a strategy
configuration for validation. Asynchronous events are used to propagate
state changes across service and application boundaries without coupling
the publisher to every future subscriber — for example, an order fill
updating the portfolio, notification, and analytics systems
simultaneously.

| **Pattern**                   | **Used For**                                                                            | **Examples**                                                                                          |
|-------------------------------|-----------------------------------------------------------------------------------------|-------------------------------------------------------------------------------------------------------|
| Synchronous API (REST/gRPC)   | Request/response interactions requiring an immediate result or strong consistency.      | Strategy configuration validation; manual order submission; Admin Platform read queries; RBAC checks. |
| Asynchronous Events (pub/sub) | State-change propagation across services/applications without tight coupling.           | Order Filled → Portfolio Updated → Notification Sent → Analytics Updated → Audit Logged.              |
| Scoped Operational API        | Admin Platform → Trading Engine control-plane actions requiring elevated authorization. | Emergency pause, strategy activation approval, execution-queue inspection.                            |

4.2 Customer Portal Communication

The Customer Portal never calls the Trading Engine directly. All
portal-originated actions that affect trading (strategy activation,
manual orders, automation authorization) are written as validated
configuration/order records via the API Gateway into Customer
Portal-owned services, which publish an event or write to a shared,
access-controlled table that the Trading Engine consumes. All read-side
dashboard, portfolio, and analytics data in the Portal is populated from
events emitted by the Trading Engine and Analytics Pipeline — the Portal
never queries Trading Engine databases directly. This one-directional
data ownership boundary is what allows the Trading Engine to remain
fully isolated from public-facing infrastructure.

4.3 Trading Engine Internal Communication

Within the Trading Engine, services are decoupled through the internal
event bus wherever possible; only latency-sensitive stages of the
execution pipeline (e.g., Risk Engine approval, Broker Adapter
submission) use direct synchronous calls. Figure 2 shows the internal
service topology and its call/event relationships.

<img src="media/4cf32edd234fcc3597a4ea9f902182badfed97c0.png"
style="width:5.83333in;height:2.16667in" />

*Figure 2 — Trading Engine Internal Service Architecture*

4.4 Strategy Execution Pipeline

Every strategy evaluation cycle — whether triggered on a schedule, a
market event, or a manual paper-trading run — follows the same
fifteen-stage pipeline, ensuring every execution is deterministic,
observable, and explainable. Figure 3 traces this pipeline end to end.

<img src="media/5ae330f4114cf2218e8ba259356ab7e09ceee0e6.png"
style="width:5.83333in;height:2.71875in" />

*Figure 3 — Strategy Execution Pipeline (per FR-TE-015)*

Every stage emits structured telemetry to the Execution Logger, and Risk
Engine rejections short-circuit the pipeline before any broker call is
made — a rejected trade never reaches the Broker Adapter Layer.

4.5 Event Catalog

The following events form the backbone of cross-service and
cross-application communication (non-exhaustive; extended per SRS
Section 6.4):

| **Event**                | **Published By**                           | **Consumed By**                                                     |
|--------------------------|--------------------------------------------|---------------------------------------------------------------------|
| User Registered          | Identity & Onboarding Service (SVC-CP-01)  | Profile Service, Notification Dispatcher                            |
| Broker Connected         | Profile Service (SVC-CP-02)                | Broker Adapter Layer, Audit Center                                  |
| Strategy Activated       | Strategy Configuration Service (SVC-CP-06) | Strategy Manager, Notification Dispatcher, Audit Center             |
| Market Updated           | Market Data Service (SVC-TE-01)            | Strategy Execution Engine, Execution Scheduler                      |
| Signal Generated         | Strategy Execution Engine (SVC-TE-03)      | Risk Engine, Execution Logger                                       |
| Risk Approved / Rejected | Risk Engine (SVC-TE-04)                    | Order Management Service, Execution Logger, Notification Dispatcher |
| Order Submitted / Filled | Order Management Service (SVC-TE-05)       | Portfolio Engine, Trade Reconciliation, Analytics Pipeline          |
| Portfolio Updated        | Portfolio Engine (SVC-TE-07)               | Portfolio Read Service, Analytics Pipeline, Notification Dispatcher |
| Notification Sent        | Notification Dispatcher (SVC-TE-11)        | Notification Preference Service, Audit Center                       |
| Audit Logged             | Execution Logger / Audit Center Service    | Business Intelligence Service, SOC Service                          |

4.6 External Interfaces

4.6.1 Broker Interfaces

All broker communication passes through the Broker Adapter Layer
(SVC-TE-06). Each adapter implements a common internal contract
(authentication, session management, order
submission/cancellation/modification, position/balance retrieval,
portfolio synchronization, execution confirmation, error handling)
regardless of the vendor's native API shape. Adding a broker means
writing one new adapter; no other service is modified.

4.6.2 Market Data Interfaces

Market data providers are abstracted behind the Market Data Service
(SVC-TE-01). Initial releases may run on simulated or delayed data;
providers are swapped by configuration, not code change, and the service
supports automatic fallback if a primary provider degrades (Section 3.3,
SVC-AO-06).

4.6.3 Notification Channel Interfaces

The Notification Dispatcher (SVC-TE-11) integrates with Email, Browser,
Mobile Push, SMS, Webhook, and future third-party channels. Channel
selection per category is configured through the Customer Portal
(SVC-CP-10) and enforced at dispatch time.

4.7 API Design Standards

- Every API is versioned (e.g., /v1/...) and changes follow controlled,
  backward-compatible evolution wherever practical.

- Every request and response is validated against a published schema;
  invalid input is rejected before it reaches business logic.

- Every request generates a structured, correlation-ID-tagged log entry
  and a distributed trace span.

- Internal service-to-service calls use mutual TLS and service identity
  tokens issued by the platform's Zero Trust control plane — never bare
  network trust.

5\. Deployment Architecture

5.1 Deployment Philosophy

The platform assumes cloud deployment from inception. Every environment
is defined as code and reproducible; there is no manually configured
infrastructure. Each of the services catalogued in Section 3 has its own
deployment lifecycle, container image, and scaling policy, allowing
teams to ship the Strategy Marketplace, for example, without redeploying
the Risk Engine.

5.2 Container & Orchestration Model

Services are packaged as containers and run on a managed Kubernetes
cluster (or equivalent container orchestrator), organized into
namespaces that mirror the application boundaries defined in Section 2:

| **Namespace / Domain** | **Contains**                                      | **Network Placement**                                                  |
|------------------------|---------------------------------------------------|------------------------------------------------------------------------|
| customer-portal        | SVC-CP-01…11, API Gateway ingress controller      | Public subnet workloads behind the load balancer                       |
| trading-engine         | SVC-TE-01…12                                      | Private application subnet; no ingress from the public load balancer   |
| admin-ops              | SVC-AO-01…13                                      | Restricted admin subnet; reachable only via bastion/zero-trust proxy   |
| platform-shared        | SVC-PLAT-01…06, event bus brokers, cache clusters | Private subnets, reachable by all namespaces via internal service mesh |

Kubernetes NetworkPolicies (or equivalent) enforce that the
trading-engine namespace accepts no inbound connections originating
outside the cluster's private subnets, and that admin-ops can only be
reached through the bastion path — realizing the exposure constraints
from Section 1.4 at the orchestration layer, not just at the perimeter.

5.3 Environments

The platform maintains at minimum three environment tiers with
equivalent infrastructure topology to avoid “works in staging, fails in
production” drift:

- Development — shared or ephemeral environments for feature branches;
  simulated market data and sandboxed/paper broker connections only.

- Staging — production-equivalent topology used for integration testing,
  load testing, and pre-release verification, including paper trading
  validation of new strategies.

- Production — live customer traffic and live broker connections, with
  the highest change-control rigor.

5.4 CI/CD Pipeline

Every deployable service follows the same automated pipeline:

- Build & unit test → static analysis & dependency/security scanning →
  containerize & sign image.

- Deploy to staging → automated integration, performance, and (for
  strategies) paper-trading verification.

- Deployment approval gate → progressive rollout to production (canary
  or blue/green) → automated health-check monitoring.

- Automatic rollback on health-check regression; manual rollback
  available at any time through the Deployment & Feature Flag Service
  (SVC-AO-10).

New strategies additionally pass through the Strategy Lifecycle gates
(Draft → Development → Internal Testing → Backtesting → Paper Trading →
Verification → Production Release) before the Strategy Operations
Console (SVC-AO-04) allows production activation — this is an explicit
approval gate layered on top of the standard CI/CD pipeline, not a
substitute for it.

5.5 Scaling Model

| **Subsystem**             | **Scaling Approach**                                                                                                                                   |
|---------------------------|--------------------------------------------------------------------------------------------------------------------------------------------------------|
| Customer Portal services  | Stateless pods behind the API Gateway; horizontal pod autoscaling on request rate and CPU.                                                             |
| Strategy Execution Engine | Horizontally scaled worker pool; strategies are sharded across workers by portfolio/user so that one user's strategy load never starves another's.     |
| Risk Engine / OMS         | Scaled for throughput and low tail latency; stateless request handling backed by a strongly consistent data store for order/position state.            |
| Market Data Service       | Scaled independently of execution workers; ingestion throughput scales with subscribed symbols, not with user count.                                   |
| Event Bus                 | Partitioned by entity key (e.g., customer or portfolio ID) so ordering is preserved per entity while throughput scales horizontally across partitions. |
| Databases                 | Read replicas for read-heavy services (Portfolio Read, Reporting); vertical/partitioned scaling for the transactional order and portfolio stores.      |

5.6 High Availability & Disaster Recovery

- Critical services run with redundancy across at least two availability
  zones; no single instance is a single point of failure.

- Databases run with synchronous or near-synchronous replication and
  automated failover for transactional stores.

- The event bus is deployed with broker replication so that undelivered
  events survive a broker node failure.

- Regular backups, point-in-time recovery, and periodic
  disaster-recovery drills validate that infrastructure and data can be
  reconstituted from code and backups alone.

- Fault isolation is enforced structurally: a failing broker adapter, a
  failing strategy plugin, or a failing analytics job runs in its own
  isolated failure domain and cannot block the OMS/Risk Engine critical
  path.

5.7 Release Management

Feature flags (SVC-PLAT-06 / SVC-AO-10) decouple deployment from
release: new brokers, strategies, and experimental functionality can be
deployed dark and enabled incrementally (regional rollout, A/B test,
beta cohort) without a redeploy. Every flag change and every deployment
is recorded as an immutable audit record (Section 8.3).

6\. Networking Architecture

6.1 Network Segmentation Philosophy

The network is designed under Zero Trust: segmentation into zones
reduces blast radius and default exposure, but no service trusts another
purely because it shares a network segment. Every service-to-service
call is still authenticated and authorized regardless of which zone it
originates from.

6.2 Network Zones

Figure 4 shows the platform's cloud VPC divided into five zones: an
edge/DMZ layer, a public application subnet, a private application
subnet housing the Trading Engine, a restricted admin subnet, and a
private data subnet.

<img src="media/358427166a3425182c71f88c7098fec107c093e1.png"
style="width:5.41667in;height:3.55208in" />

*Figure 4 — Network Zones and Deployment Topology*

| **Zone**                   | **Contents**                                                                 | **Inbound Access**                                                                                                         |
|----------------------------|------------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------------------------------|
| Edge / DMZ                 | WAF, CDN, public load balancer, API Gateway                                  | Public internet (HTTPS only), filtered by WAF                                                                              |
| Public application subnet  | Customer Portal service pods                                                 | Only from the edge load balancer                                                                                           |
| Private application subnet | Trading Engine microservices, egress proxy/NAT                               | Only from platform-shared services and the admin subnet's scoped operational path; no route from the edge or public subnet |
| Restricted admin subnet    | Bastion / zero-trust access proxy, Administration & Operations Platform pods | Only from the corporate network via MFA-protected bastion                                                                  |
| Private data subnet        | Databases, caches, event bus, secrets manager/KMS                            | Only from application subnets that own the relevant data, via authenticated connections                                    |

6.3 Ingress & Edge Controls

- All public traffic terminates TLS at the edge (WAF/CDN and load
  balancer); no plaintext HTTP is served.

- The API Gateway applies rate limiting, schema validation, and
  authentication token verification before any request reaches a
  Customer Portal service.

- The Trading Engine has no listener reachable from the edge layer under
  any routing configuration — this is enforced both by subnet routing
  and by Kubernetes NetworkPolicy, giving two independent layers of
  protection against misconfiguration.

6.4 Service-to-Service Networking

Internal traffic between namespaces runs over mutual TLS, with each
service presenting a workload identity issued by the platform's
certificate authority. A service mesh (or equivalent
sidecar/library-based mTLS layer) enforces that every internal call is
authenticated and encrypted in transit, satisfying the Zero Trust
requirement that private network location alone is never sufficient
authorization (NFR-SEC-001).

6.5 Egress Control

The Trading Engine's private application subnet routes all outbound
traffic through an egress proxy / NAT gateway with an explicit
allow-list of broker and market-data endpoints. No Trading Engine
workload can reach arbitrary internet destinations; egress is
default-deny with narrow, audited exceptions.

6.6 Administrative Access Path

Platform personnel reach the Administration & Operations Platform
exclusively through a bastion / zero-trust access proxy requiring
corporate identity plus multi-factor authentication. There is no direct
network path from the public internet to the admin subnet. Communication
from the Admin Platform into the Trading Engine is limited to a narrow
set of scoped, read-mostly, and emergency-control operational APIs over
mutual TLS — the Admin Platform cannot reach Trading Engine internals
through any general-purpose channel.

6.7 Secrets and Certificate Management

- All credentials, API keys, and encryption keys are stored in the
  Secrets Manager / KMS (SVC-PLAT-04) and injected into workloads at
  runtime — never baked into images or committed to source control.

- TLS certificates for both edge and internal mTLS are issued and
  rotated automatically; expiry is tracked as an infrastructure health
  metric (SVC-AO-09).

- Only well-established cryptographic standards are used; no custom
  cryptographic implementations are permitted anywhere in the platform.

7\. Data Architecture & Data Flow

7.1 Data Ownership Principles

Every data element has exactly one authoritative owner and one
authoritative source. Services expose their data to others through APIs
or events, not through shared direct database access. Data duplication
across services is minimized to what is strictly needed for read
performance (e.g., the Portfolio Read Service's cache of Portfolio
Engine state); consistency always takes precedence over convenience, and
any duplicated read model is clearly downstream of, and eventually
consistent with, its authoritative source.

7.2 Data Store Topology

| **Domain**                                                   | **Primary Store Pattern**                                             | **Notes**                                                                                                       |
|--------------------------------------------------------------|-----------------------------------------------------------------------|-----------------------------------------------------------------------------------------------------------------|
| Identity, profile, onboarding (SVC-CP-01/02)                 | Relational database (per-service schema)                              | Strong consistency for authentication and authorization data.                                                   |
| Order & risk state (SVC-TE-04/05)                            | Relational database with strict transactional guarantees              | Every state transition is atomic and immutable once recorded; this is the system of record for order lifecycle. |
| Portfolio & ledger state (SVC-TE-07)                         | Relational database, append-only ledger pattern for financial history | Historical records are never overwritten; corrections are recorded as new, linked entries.                      |
| Market data (SVC-TE-01)                                      | Time-series optimized store                                           | High write throughput for ticks/candles; separate from transactional stores to avoid contention.                |
| Event stream                                                 | Durable, partitioned log (event bus)                                  | Retained for a configurable window to support replay, reconciliation, and new-consumer bootstrapping.           |
| Analytics / reporting / BI (SVC-TE-12, SVC-CP-11, SVC-AO-12) | Analytical store fed by event stream (CDC/streaming ingestion)        | Decoupled from OLTP stores so heavy analytical queries never impact trading-path latency.                       |
| Audit records (SVC-AO-11)                                    | Append-only, write-once store                                         | No update or delete path exists at the application or database-permission level.                                |
| Documents, exports, backups                                  | Object storage                                                        | Encrypted at rest; lifecycle/retention policies applied per data class.                                         |
| Session & hot-path cache                                     | In-memory cache cluster                                               | Never used as the source of truth for financial state; invalidated on every underlying write.                   |

7.3 Financial Data Integrity

Every financially significant operation is atomic: an order transition,
a fill, or a balance update either completes fully and is recorded, or
it does not happen at all. There is no partial-write state visible to
other services. Financial history is treated as an append-only ledger —
corrections and reversals are new records that reference the original,
not edits to it — so the platform can always reconstruct “what did the
system believe, and when” for any point in time. This directly satisfies
the SRS requirement that historical financial records must never be
overwritten (Section 6.2 of the SRS) and underpins the platform's
transparency commitments (why was this trade executed, why was a
position closed, and so on).

7.4 End-to-End Data Flow: Strategy Execution

Figure 3 (Section 4.4) shows the control flow of a single execution
cycle. From a data perspective, that same cycle moves through the
following authoritative stores:

| **Step**                                  | **Data Touched**              | **Store**                                                          |
|-------------------------------------------|-------------------------------|--------------------------------------------------------------------|
| Load configuration                        | User & strategy configuration | Profile / Strategy Manager stores                                  |
| Load & validate market data               | Prices, sessions, holidays    | Market data store                                                  |
| Evaluate strategy, generate candidates    | Strategy state (ephemeral)    | In-memory within the sandboxed plugin execution                    |
| Risk validation                           | Position, exposure, limits    | Order & risk store (read)                                          |
| Create & execute orders                   | Order lifecycle records       | Order & risk store (write)                                         |
| Confirm broker response                   | Fill confirmations            | Order & risk store (write), broker adapter session state           |
| Update portfolio                          | Holdings, cash, cost basis    | Portfolio ledger store (write)                                     |
| Generate logs / notify / update analytics | Execution telemetry, events   | Event stream → analytics store, notification dispatch, audit store |

7.5 Caching Strategy

- Only data that tolerates brief staleness is cached — e.g., marketplace
  strategy listings, dashboard summaries.

- Financial truth (balances, positions, order state) is never served
  from cache to a code path that makes a trading decision; the Risk
  Engine and OMS always read from the authoritative transactional store.

- Cache entries are invalidated on the underlying write event, not on a
  fixed TTL alone, so stale financial reads are structurally avoided
  rather than merely time-bounded.

7.6 Cross-Application Data Flow

Data flows in one direction for trading truth: Trading Engine → event
stream → Customer Portal read models and Admin Platform dashboards. The
Customer Portal and Admin Platform never write directly into Trading
Engine transactional stores. The only writes that flow the other
direction are validated configuration, authorization, and manual order
requests, which enter through service APIs (not direct database access)
and are themselves subject to the same validation and risk checks as any
other order source.

7.7 Reporting & Business Intelligence Flow

The Analytics Pipeline (SVC-TE-12) consumes the event stream to populate
an analytical store optimized for aggregation rather than transactional
access. The Customer Portal's Reporting & Analytics Service (SVC-CP-11)
and the Admin Platform's Business Intelligence Service (SVC-AO-12) both
read from this analytical store, ensuring that heavy reporting queries
never compete with the low-latency transactional path used by the Risk
Engine and OMS.

8\. Cross-Cutting Architectural Concerns

8.1 Security Architecture Summary

This SAD establishes the structural boundaries (network zones, service
isolation, one-directional data flow) within which security controls
operate; the forthcoming Security Architecture Document defines concrete
mechanisms. The load-bearing structural decisions already fixed by this
document are: Zero Trust service-to-service authentication (Section
6.4), default-deny egress from the Trading Engine (Section 6.5), a
single audited path into the Admin Platform (Section 6.6), and
centralized secrets management with no credentials ever resident in
code, images, or logs (Section 6.7).

8.2 Observability Architecture

Every service in every namespace emits the same three observability
signals to the shared Observability Platform (SVC-PLAT-05): structured
logs (with correlation IDs, no sensitive data), metrics (health,
latency, throughput, error rate, queue depth), and distributed traces
spanning service boundaries. These feed directly into the Admin
Platform's Operations Dashboard (SVC-AO-02), Trading Operations Console
(SVC-AO-05), and Infrastructure Monitoring Service (SVC-AO-09), so
operational visibility exists continuously rather than being
reconstructed after an incident.

8.3 Reliability Patterns

- Idempotency keys on every order-creation request so retries after a
  timeout can never create a duplicate order — directly implementing the
  “no duplicate executions” guarantee (FR-TE-090).

- Circuit breakers around every broker and market-data adapter so a
  degraded external provider cannot exhaust resources or cascade into
  unrelated adapters.

- Dead-letter queues for events that cannot be processed after retry,
  with alerting so no failure is silently dropped.

- Bulkheaded execution pools per strategy/portfolio shard so one runaway
  or failing strategy cannot starve compute for others (FR-TE-012).

8.4 AI Integration Architecture

AI-powered capabilities — whether AI-assisted strategy generation,
portfolio insights, anomaly detection, or operational tooling — are
designed to integrate through the same service-interface boundaries as
any other pluggable component, never by modifying the core execution
path. Any AI-generated trading signal or recommendation still enters the
Strategy Execution Engine as a normal strategy plugin and still passes
through the mandatory Risk Engine gate before it can affect a customer's
portfolio (FR-TE-110, NFR-AI-001–004). The platform is fully functional
with zero AI components; AI is additive infrastructure, never a
dependency of the trading-critical path.

9\. Traceability Summary

This table maps the major architectural decisions in this document back
to the constraints and requirements that drove them, to support review
against the SRS and Master Project Description.

| **Architectural Decision**                                 | **Section** | **Source Requirement(s)**                            |
|------------------------------------------------------------|-------------|------------------------------------------------------|
| Three isolated applications with fixed exposure boundaries | 2.3, 6.2    | Constraints, Section 2.4–2.5 SRS                     |
| Strategy plugin architecture                               | 3.2.1       | FR-TE-013, FR-CP-060–063                             |
| Mandatory Risk Engine gate before any broker call          | 3.2, 4.4    | FR-TE-050–054                                        |
| Broker Adapter Layer as the sole broker integration path   | 3.2, 4.6.1  | FR-TE-030–032                                        |
| Event-driven cross-service communication                   | 4.1, 4.5    | FR-TE-080, SRS §6.4                                  |
| Idempotency / no-duplicate-execution guarantee             | 8.3         | FR-TE-090–093                                        |
| Zero Trust internal networking                             | 6.1, 6.4    | NFR-SEC-001, FR-TE-102                               |
| Trading Engine egress allow-listing, no public ingress     | 6.2, 6.5    | Constraints; FR-TE (private execution)               |
| Admin Platform bastion-only access                         | 6.6         | FR-AO role model; Admin Platform exposure constraint |
| Append-only financial and audit records                    | 7.3         | NFR-SEC-006, SRS §6.2                                |
| Independent, per-domain scaling                            | 5.5         | NFR-SCALE-001–003                                    |
| AI integrates via plugin interfaces only                   | 8.4         | FR-TE-110, NFR-AI-001–004                            |

10\. Assumptions, Open Items, and Next Steps

10.1 Assumptions

- Specific technology choices (cloud provider, exact database engines,
  specific service mesh product, exact Kubernetes distribution) are
  treated as implementation decisions consistent with this architecture,
  not fixed by it; none of the requirements in the SRS mandate a
  specific vendor.

- Numeric SLOs (uptime targets, latency budgets) are not asserted here,
  consistent with the SRS's own position that such figures were not
  defined in the source material; they are expected to be finalized
  alongside the Security Architecture Document and an SLA definition
  exercise.

- The three-application, event-driven structure is treated as fixed, per
  the SRS and Master Project Description.

10.2 Open Items for Stakeholder Confirmation

- Choice of managed Kubernetes provider and target cloud region(s),
  informed by the initial target jurisdiction(s).

- Choice of event bus / message broker technology and its multi-region
  replication strategy for disaster recovery.

- First-wave broker and market-data provider selection, to sequence
  Broker Adapter Layer and Market Data Service implementation.

- Whether the first release requires multi-region deployment or a
  single-region deployment with cross-region backup only.

10.3 Next Steps

- Database Design Document — formalize schemas for the data stores
  identified in Section 7.2, including the append-only ledger and audit
  models.

- Security Architecture Document — define concrete authentication,
  authorization, encryption, and threat-model mechanisms for the
  boundaries established in Section 6.

- AI Development Constitution — define engineering and review standards
  for implementing the services catalogued in Section 3.

- Development Roadmap — sequence delivery of this architecture across
  the Foundation → Expansion → Intelligence → Ecosystem stages.

*End of System Architecture Document*
