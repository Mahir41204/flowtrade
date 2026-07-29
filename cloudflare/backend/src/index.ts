// Runs the actual Go backend (../../backend/Dockerfile) as a single,
// always-on Cloudflare Container instance -- not a rewrite, not a subset,
// the real binary with its real background schedulers (simulation engine
// tick every 8s, live engine, reconciliation sweep, report scheduler --
// see backend/cmd/api/main.go). This file is just the routing shim
// Cloudflare Containers require in front of any container image.
//
// Single instance on purpose: CLAUDE.md documents that rate limiting and
// market-data caches are in-process and the app is "single-instance by
// construction" -- a second replica would silently double every per-IP
// rate limit and could double-fire the background schedulers. getContainer()
// with no name argument always resolves to the same well-known singleton
// ID, so every request (and the keep-alive cron below) routes to the one
// container instance, and max_instances is pinned to 1 in wrangler.jsonc
// as a second guard against Cloudflare ever spinning up a second one.
import { Container, getContainer } from "@cloudflare/containers";
import { env } from "cloudflare:workers";

export class FlowTradeBackend extends Container {
  defaultPort = 3000;

  // Containers otherwise scale to zero after this much idle HTTP traffic --
  // fine for a request-driven API, wrong for a trading engine whose
  // schedulers need to keep running whether or not anyone is browsing the
  // site right now. The scheduled() handler below pings every minute
  // (Cloudflare Cron Triggers can't go finer-grained than 1m), well inside
  // this 5-minute window, so in practice the container never sleeps.
  sleepAfter = "5m";

  // Worker vars (wrangler.jsonc `vars`) and secrets (`wrangler secret put`)
  // both land on `env` -- this is how they reach the Go process's actual
  // environment inside the container. Anything not listed here (SMTP_*,
  // MO_CLIENT_IP) is simply absent from the container's env, which the Go
  // app already handles gracefully (email features no-op; MO_CLIENT_IP
  // unset + MOTILAL_ENVIRONMENT=production makes the app refuse to boot on
  // purpose -- see backend/internal/config/config.go's motilalInProd check
  // and RUNBOOK.md).
  envVars = {
    PORT: env.PORT,
    ENVIRONMENT: env.ENVIRONMENT,
    CORS_ALLOWED_ORIGINS: env.CORS_ALLOWED_ORIGINS,
    PUBLIC_APP_URL: env.PUBLIC_APP_URL,
    STATIC_IP_CONFIRMED: env.STATIC_IP_CONFIRMED,
    DATABASE_URL: env.DATABASE_URL,
    JWT_SECRET: env.JWT_SECRET,
    CREDENTIAL_ENCRYPTION_KEY: env.CREDENTIAL_ENCRYPTION_KEY,
    MOTILAL_APP_KEY: env.MOTILAL_APP_KEY,
    MOTILAL_APP_SECRET: env.MOTILAL_APP_SECRET,
    MOTILAL_ENVIRONMENT: env.MOTILAL_ENVIRONMENT,
    MO_CLIENT_DEVICE_ID: env.MO_CLIENT_DEVICE_ID,
    EARLY_ACCESS_MODE: env.EARLY_ACCESS_MODE,
    EARLY_ACCESS_OWNER_EMAIL: env.EARLY_ACCESS_OWNER_EMAIL,
  };

  override onStart() {
    console.log("FlowTrade backend container started");
  }

  override onStop(params: { exitCode?: number; reason?: string }) {
    console.log("FlowTrade backend container stopped", params);
  }

  override onError(error: unknown) {
    console.log("FlowTrade backend container error:", error);
  }
}

export default {
  async fetch(request: Request, workerEnv: Env): Promise<Response> {
    const container = getContainer(workerEnv.BACKEND_CONTAINER);
    return container.fetch(request);
  },

  // Keep-alive: resets the container's idle timer every minute so
  // sleepAfter's 5-minute window never elapses, regardless of real traffic.
  async scheduled(_event: ScheduledController, workerEnv: Env): Promise<void> {
    const container = getContainer(workerEnv.BACKEND_CONTAINER);
    await container.fetch(new Request("http://internal/health"));
  },
};
