export function getApiBaseUrl(): string {
  return import.meta.env.VITE_API_BASE_URL || "http://localhost:3000";
}

// The access token lives ONLY in this module-level variable -- never
// localStorage, never a cookie JS can read. It disappears on every full page
// reload by design; bootstrapAuth() below repopulates it from the refresh
// token, which the backend now holds as an httpOnly cookie (see
// backend/internal/api/handlers/auth.go's setRefreshCookie) that JavaScript
// can't read, write, or exfiltrate via XSS the way the old localStorage
// refresh token could be.
let accessToken: string | null = null;

export const tokenStore = {
  getAccess(): string | null {
    return accessToken;
  },
  setAccess(token: string) {
    accessToken = token;
    window.dispatchEvent(new Event("rf-auth-change"));
  },
  clear() {
    accessToken = null;
    window.dispatchEvent(new Event("rf-auth-change"));
  },
};

export class ApiError extends Error {
  status: number;
  /** Machine-readable discriminator for error bodies that carry one (e.g.
   * `{"code":"beta_mode","error":"..."}`) -- lets a caller branch on the
   * failure REASON instead of string-matching `message`, which is meant for
   * display, not comparison. Undefined for the common case of a plain
   * `{"error":"..."}` body. */
  code?: string;
  constructor(status: number, message: string, code?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

// Coalesces concurrent refresh attempts into a single in-flight request,
// so 5 components all getting a 401 at once don't each independently spend
// the same refresh token (the backend would only honor the first).
let refreshInFlight: Promise<boolean> | null = null;

async function tryRefresh(): Promise<boolean> {
  if (refreshInFlight) return refreshInFlight;

  refreshInFlight = (async () => {
    try {
      // credentials: "include" is what actually sends the httpOnly rf_refresh
      // cookie -- there is no token to put in this request's body anymore.
      const res = await fetch(`${getApiBaseUrl()}/api/auth/refresh`, {
        method: "POST",
        credentials: "include",
      });
      if (!res.ok) {
        tokenStore.clear();
        return false;
      }
      const data = (await res.json()) as { access_token: string };
      tokenStore.setAccess(data.access_token);
      return true;
    } catch {
      // Same outcome as the !res.ok branch above, and deliberately so: a
      // network exception here is indistinguishable from "the session is
      // gone" to the caller, and leaving the OLD access token in place (the
      // one that just got a 401, which is what triggered this refresh
      // attempt in the first place) means every subsequent request keeps
      // retrying against a token already known to be dead instead of
      // cleanly reflecting "not signed in" -- a half-authenticated UI state
      // that only clears once something else happens to call
      // tokenStore.clear(). A transient blip costs a re-login; a silently
      // stuck session costs someone staring at a broken app.
      tokenStore.clear();
      return false;
    }
  })();

  try {
    return await refreshInFlight;
  } finally {
    refreshInFlight = null;
  }
}

/**
 * Repopulates the in-memory access token from the refresh cookie. Call once
 * on app boot (and on any fresh page load, e.g. after an external redirect
 * back from a broker's hosted login) before deciding whether the user is
 * signed in -- see routes/_authenticated/route.tsx's beforeLoad. A missing
 * or expired cookie simply resolves false; that's "not signed in", not an
 * error.
 *
 * Memoized for the page's lifetime, success or failure: TanStack Router can
 * invoke a route's beforeLoad more than once for a single navigation (e.g.
 * while resolving a redirect it just threw), and without this the "signed
 * out" case fired a burst of duplicate /api/auth/refresh calls -- each a
 * legitimate 401, but enough of them to trip the 10/min auth rate limit and
 * lock out the login the user was on their way to retry. The cookie's
 * validity can't change mid-page-load, so one attempt is all this ever needs;
 * a genuinely new attempt (after logging in, or on the next full page load)
 * gets a fresh module instance of this promise.
 */
let bootstrapPromise: Promise<boolean> | null = null;
export function bootstrapAuth(): Promise<boolean> {
  if (accessToken) return Promise.resolve(true);
  if (!bootstrapPromise) bootstrapPromise = tryRefresh();
  return bootstrapPromise;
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
 * Core request function for the Go backend. Retries exactly once after a
 * successful token refresh on a 401 -- if the retry also 401s, or refresh
 * itself fails, the error propagates so callers (route guards) can redirect
 * to /auth rather than looping forever.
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
    const refreshed = await tryRefresh();
    if (refreshed) res = await doFetch();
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
