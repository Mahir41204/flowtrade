export function getApiBaseUrl(): string {
  return import.meta.env.VITE_API_BASE_URL || "http://localhost:3000";
}

// The access token lives ONLY in this module-level variable -- never
// localStorage, never a cookie JS can read. It disappears on every full page
// reload by design; bootstrapAuth() below repopulates it from the refresh
// token, which the backend holds as an httpOnly cookie (see
// backend/internal/api/handlers/auth.go's setRefreshCookie) that JavaScript
// can't read, write, or exfiltrate via XSS the way the old localStorage
// refresh token could be.
let accessToken: string | null = null;

// setAccessLocal updates THIS tab's in-memory token and notifies in-tab
// listeners (the router re-runs its auth-gated loaders on "rf-auth-change").
// It deliberately does NOT tell other tabs -- callers that should fan out to
// siblings go through tokenStore.setAccess / .clear, which wrap this. Keeping
// the two paths separate is what stops a received cross-tab broadcast from
// echoing straight back out into a loop.
function setAccessLocal(token: string | null) {
  accessToken = token;
  window.dispatchEvent(new Event("rf-auth-change"));
}

export const tokenStore = {
  getAccess(): string | null {
    return accessToken;
  },
  setAccess(token: string) {
    setAccessLocal(token);
    broadcastAuth({ type: "access", token });
  },
  clear() {
    setAccessLocal(null);
    broadcastAuth({ type: "clear" });
  },
};

export class ApiError extends Error {
  status: number;
  /** Machine-readable discriminator for error bodies that carry one (e.g.
   * `{"code":"beta_mode","error":"..."}`) -- lets a caller branch on the
   * failure REASON instead of string-matching `message`, which is meant for
   * display, not comparison. Undefined for the common case of a plain
   * `{"error":"..."}` body. `"backend_unavailable"` is synthesised locally
   * (never sent by the server) when a token refresh can't be completed
   * because the API is unreachable -- see apiRequest's 401 path. */
  code?: string;
  constructor(status: number, message: string, code?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

// ---------------------------------------------------------------------------
// Cross-tab refresh coordination
// ---------------------------------------------------------------------------
// The backend rotates the refresh token on every /api/auth/refresh call and
// treats any refresh token whose JTI isn't the current one as a stolen-token
// replay -- which force-logs-out the WHOLE account (see Refresh in
// backend/internal/api/handlers/auth.go). A deploy reloads every open tab of
// the app at nearly the same instant; without coordination each tab POSTs
// /api/auth/refresh with the same pre-rotation cookie, the first tab rotates
// it, and every other tab then looks exactly like a replay -- so a routine
// deploy signs the user out of all of them.
//
// This collapses a reload storm to a single network refresh per browser:
//   - A Web Lock ("rf-auth-refresh") serialises refreshes across every tab.
//   - The tab that wins the lock does the real refresh and BroadcastChannels
//     the fresh access token to its siblings, then holds the lock a moment
//     longer so that message is delivered before any waiter can acquire.
//   - Waiters, once they hold the lock, find the just-broadcast token and
//     adopt it instead of spending the (already-rotated) cookie again.
//
// The token crosses tabs only in memory over BroadcastChannel -- it is never
// written to storage, so the "access token lives only in memory" property
// above still holds. Where Web Locks / BroadcastChannel aren't available the
// code falls back to a plain per-tab refresh: correctness rests on the
// backend either way, this is purely a thundering-herd guard.

type AuthBroadcast = { type: "access"; token: string } | { type: "clear" };

const AUTH_CHANNEL_NAME = "rf-auth";
const REFRESH_LOCK_NAME = "rf-auth-refresh";
// A sibling tab's broadcast token counts as usable for this long after it
// arrives -- comfortably longer than a reload storm takes to settle, far
// shorter than the 15-minute access token lifetime.
const SIBLING_TOKEN_MAX_AGE_MS = 10_000;
// How long the lock winner keeps the lock after broadcasting, so the message
// reaches sibling tabs before they can acquire it and refresh again.
const BROADCAST_SETTLE_MS = 150;
// Hard ceiling on one refresh network call, so a hung request can't hold the
// cross-tab lock (or this tab's own single-flight) open indefinitely.
const REFRESH_TIMEOUT_MS = 15_000;

let authChannel: BroadcastChannel | null = null;
let lastSiblingToken: { token: string; at: number } | null = null;

function crossTabEnabled(): boolean {
  return (
    typeof BroadcastChannel !== "undefined" &&
    typeof navigator !== "undefined" &&
    typeof navigator.locks?.request === "function"
  );
}

function getAuthChannel(): BroadcastChannel | null {
  if (!crossTabEnabled()) return null;
  if (authChannel) return authChannel;
  try {
    authChannel = new BroadcastChannel(AUTH_CHANNEL_NAME);
    authChannel.onmessage = (ev: MessageEvent<AuthBroadcast>) => {
      const msg = ev.data;
      if (!msg) return;
      if (msg.type === "access" && typeof msg.token === "string") {
        lastSiblingToken = { token: msg.token, at: Date.now() };
        // Adopt it directly too: a tab sitting idle with a near-expired
        // token gets the sibling's fresh one without waiting for its own
        // 401 first.
        if (msg.token !== accessToken) setAccessLocal(msg.token);
      } else if (msg.type === "clear") {
        lastSiblingToken = null;
        if (accessToken !== null) setAccessLocal(null);
      }
    };
  } catch {
    authChannel = null;
  }
  return authChannel;
}

function broadcastAuth(msg: AuthBroadcast) {
  if (!crossTabEnabled()) return;
  try {
    getAuthChannel()?.postMessage(msg);
  } catch {
    // Best-effort: a failed post just means a sibling does its own refresh.
  }
}

function freshSiblingToken(): string | null {
  if (!lastSiblingToken) return null;
  if (Date.now() - lastSiblingToken.at >= SIBLING_TOKEN_MAX_AGE_MS) return null;
  return lastSiblingToken.token;
}

// ---------------------------------------------------------------------------
// Token refresh
// ---------------------------------------------------------------------------

// The three ways a refresh attempt can end. The distinction that matters:
// only "unauthenticated" means the session is actually gone. "unavailable"
// means we couldn't reach the backend to ask -- which is exactly what a
// deploy's cutover gap looks like -- and must NOT tear the session down.
type RefreshOutcome = "ok" | "unauthenticated" | "unavailable";

// Coalesces concurrent refresh attempts in THIS tab into a single in-flight
// request, so 5 components all getting a 401 at once don't each independently
// spend the same refresh token. Cross-tab coalescing is separate -- see
// coordinatedRefresh.
let refreshInFlight: Promise<RefreshOutcome> | null = null;

function tryRefresh(): Promise<RefreshOutcome> {
  if (refreshInFlight) return refreshInFlight;
  refreshInFlight = coordinatedRefresh().finally(() => {
    refreshInFlight = null;
  });
  return refreshInFlight;
}

async function coordinatedRefresh(): Promise<RefreshOutcome> {
  if (!crossTabEnabled() || !navigator.locks) return attemptRefresh();
  getAuthChannel(); // make sure this tab is listening before siblings broadcast
  return navigator.locks.request(REFRESH_LOCK_NAME, async () => {
    // Let a sibling broadcast that landed while we were queued for the lock
    // finish processing before we decide whether we still need to refresh.
    await new Promise((resolve) => setTimeout(resolve, 0));
    const sibling = freshSiblingToken();
    if (sibling) {
      if (sibling !== accessToken) setAccessLocal(sibling);
      return "ok";
    }
    const outcome = await attemptRefresh();
    if (outcome === "ok") {
      // Keep the lock briefly so the access broadcast (sent from inside
      // tokenStore.setAccess) reaches sibling tabs before any of them can
      // acquire the lock and refresh the now-rotated cookie -- which the
      // backend would read as token reuse and use to revoke the account.
      await new Promise((resolve) => setTimeout(resolve, BROADCAST_SETTLE_MS));
    }
    return outcome;
  });
}

async function attemptRefresh(): Promise<RefreshOutcome> {
  let res: Response;
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), REFRESH_TIMEOUT_MS);
  try {
    // credentials: "include" is what actually sends the httpOnly rf_refresh
    // cookie -- there is no token in this request's body anymore.
    res = await fetch(`${getApiBaseUrl()}/api/auth/refresh`, {
      method: "POST",
      credentials: "include",
      signal: controller.signal,
    });
  } catch {
    // Network-level failure: offline, DNS, connection refused, TLS, CORS, or
    // the request aborting on timeout. A backend redeploy's cutover gap
    // looks exactly like this for a few seconds. This is "couldn't ask",
    // NOT "the session is invalid" -- leave the in-memory token untouched so
    // the caller can retry (see bootstrapAuth's retry loop and apiRequest's
    // 401 path) instead of forcing a re-login over a transient blip.
    return "unavailable";
  } finally {
    clearTimeout(timeout);
  }

  if (res.ok) {
    try {
      const data = (await res.json()) as { access_token?: string };
      if (!data.access_token) return "unavailable";
      tokenStore.setAccess(data.access_token);
      return "ok";
    } catch {
      return "unavailable";
    }
  }

  // 401/403: the backend is up and is explicitly saying this refresh session
  // is not valid (no cookie, expired, revoked, or reuse detected). This is
  // the ONLY outcome that clears the session.
  if (res.status === 401 || res.status === 403) {
    tokenStore.clear();
    return "unauthenticated";
  }

  // Anything else -- 5xx, 429, 408, or a 502/503/504 from a reverse proxy
  // with no upstream mid-deploy -- means the backend is up but not answering
  // this right now. Retryable; keep the session.
  return "unavailable";
}

// bootstrapAuth's retry budget for a refresh that keeps coming back
// "unavailable". A single-binary backend redeploy is a hard container swap
// plus on-boot schema migrate/backfill (see infra/oracle-vm/README.md) --
// typically 10-30s of the API being unreachable. Retrying across that window
// is the difference between "the page reloads once and the user stays signed
// in" and "every deploy bounces everyone to the login screen". Past the
// budget we give up and report "not signed in" so the route guard can act
// rather than hang forever.
const BOOTSTRAP_RETRY_BUDGET_MS = 40_000;
const BOOTSTRAP_RETRY_DELAYS_MS = [500, 1_000, 2_000, 3_000, 5_000, 8_000];

/**
 * Repopulates the in-memory access token from the refresh cookie. Call once
 * on app boot / any fresh page load (see routes/_authenticated/route.tsx's
 * beforeLoad) before deciding whether the user is signed in. Resolves:
 *
 *   true  -- a live access token is now in memory
 *   false -- genuinely not signed in (backend answered 401/403), OR the
 *            backend stayed unreachable for the entire retry budget
 *
 * A missing/expired cookie resolves false, not an error.
 *
 * Memoized for the page's lifetime, success or failure: TanStack Router can
 * invoke a route's beforeLoad more than once for a single navigation (e.g.
 * while resolving a redirect it just threw), and without this the signed-out
 * case fired a burst of duplicate /api/auth/refresh calls -- each a
 * legitimate 401, but enough of them to trip the 10/min auth rate limit and
 * lock out the login the user was on their way to retry. The cookie's
 * validity can't change mid-page-load, so one resolved attempt is all this
 * ever needs; a genuinely new attempt (after logging in, or on the next full
 * page load) gets a fresh module instance of this promise.
 */
let bootstrapPromise: Promise<boolean> | null = null;
export function bootstrapAuth(): Promise<boolean> {
  if (accessToken) return Promise.resolve(true);
  if (!bootstrapPromise) bootstrapPromise = runBootstrap();
  return bootstrapPromise;
}

async function runBootstrap(): Promise<boolean> {
  const startedAt = Date.now();
  for (let attempt = 0; ; attempt++) {
    if (accessToken) return true; // a sibling tab refreshed while we waited

    const outcome = await tryRefresh();
    if (outcome === "ok") return true;
    if (outcome === "unauthenticated") return false;

    // outcome === "unavailable": back off and retry until the budget is
    // spent, then treat it as "not signed in" so the route guard can send
    // the visitor to /auth rather than leaving them on a spinner.
    const elapsed = Date.now() - startedAt;
    if (elapsed >= BOOTSTRAP_RETRY_BUDGET_MS) return false;
    const base = BOOTSTRAP_RETRY_DELAYS_MS[Math.min(attempt, BOOTSTRAP_RETRY_DELAYS_MS.length - 1)];
    await new Promise((resolve) =>
      setTimeout(resolve, Math.min(base, BOOTSTRAP_RETRY_BUDGET_MS - elapsed)),
    );
  }
}

interface RequestOptions {
  method?: "GET" | "POST" | "PATCH" | "PUT" | "DELETE";
  body?: unknown;
  query?: Record<string, string | number | undefined>;
  /** Skip attaching a bearer token (only auth/register/login need this). */
  anonymous?: boolean;
}

function buildUrl(path: string, query?: RequestOptions["query"]): string {
  const url = new URL(path, getApiBaseUrl());
  if (query) {
    for (const [key, value] of Object.entries(query)) {
      if (value !== undefined) url.searchParams.set(key, String(value));
    }
  }
  return url.toString();
}

/**
 * Core request function for the Go backend. On a 401 it refreshes once and
 * retries. If the refresh can't be completed because the backend is
 * unreachable (not because the session is invalid) it throws a retryable
 * `backend_unavailable` ApiError and leaves the session in place, so a
 * transient gap (a deploy's cutover) doesn't cost the user their login. Only
 * an explicit 401/403 from the refresh endpoint clears the token and lets
 * the original 401 propagate for the caller (route guards) to redirect on.
 */
export async function apiRequest<T>(path: string, options: RequestOptions = {}): Promise<T> {
  const { method = "GET", body, query, anonymous } = options;

  async function doFetch(): Promise<Response> {
    const headers: Record<string, string> = { "Content-Type": "application/json" };
    if (!anonymous) {
      const token = tokenStore.getAccess();
      if (token) headers.Authorization = `Bearer ${token}`;
    }
    return fetch(buildUrl(path, query), {
      method,
      headers,
      // Required for the browser to send/store the httpOnly rf_refresh
      // cookie at all on a cross-origin request (the frontend and this API
      // are not guaranteed to share an origin) -- without it, fetch's
      // default "same-origin" credentials mode silently drops both an
      // outgoing cookie and an incoming Set-Cookie whenever they differ.
      // Harmless on every other request: those don't carry or set a cookie
      // either way, they're bearer-token authenticated.
      credentials: "include",
      body: body !== undefined ? JSON.stringify(body) : undefined,
    });
  }

  let res = await doFetch();

  if (res.status === 401 && !anonymous) {
    const outcome = await tryRefresh();
    if (outcome === "ok") {
      res = await doFetch();
    } else if (outcome === "unavailable") {
      // The refresh couldn't be completed because the backend was
      // unreachable -- not because the session is invalid. Surface a
      // distinct, retryable error and leave the in-memory access token in
      // place, so a transient gap (a deploy's cutover, a cold start) doesn't
      // cost the user their session. tokenStore is deliberately untouched
      // here; the next call after the backend is back will just work.
      throw new ApiError(
        503,
        "the server is temporarily unavailable — please try again in a moment",
        "backend_unavailable",
      );
    }
    // outcome === "unauthenticated": tryRefresh has already cleared the
    // token; fall through and let the 401 below propagate to the caller,
    // which will redirect to sign-in.
  }

  if (!res.ok) {
    let message = res.statusText;
    let code: string | undefined;
    try {
      const data = await res.json();
      if (typeof data?.error === "string") message = data.error;
      if (typeof data?.code === "string") code = data.code;
    } catch {
      // Response wasn't JSON -- keep statusText.
    }
    throw new ApiError(res.status, message, code);
  }

  if (res.status === 204) return undefined as T;
  return (await res.json()) as T;
}
