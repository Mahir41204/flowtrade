import "./lib/error-capture";

import { consumeLastCapturedError } from "./lib/error-capture";
import { renderErrorPage } from "./lib/error-page";
import { getApiBaseUrl } from "./lib/api/http";
import { CSP_NONCE_HEADER } from "./lib/csp-nonce";

type ServerEntry = {
  fetch: (request: Request, env: unknown, ctx: unknown) => Promise<Response> | Response;
};

function randomNonce(): string {
  const bytes = new Uint8Array(16);
  crypto.getRandomValues(bytes);
  let binary = "";
  for (const byte of bytes) binary += String.fromCharCode(byte);
  return btoa(binary);
}

// Cached per isolate, not recomputed per request -- getApiBaseUrl() is a
// build-time-inlined env var, so this can never change until redeploy.
let apiOrigin: string | undefined;
function getApiOrigin(): string {
  if (apiOrigin === undefined) {
    try {
      apiOrigin = new URL(getApiBaseUrl()).origin;
    } catch {
      apiOrigin = "";
    }
  }
  return apiOrigin;
}

function buildCsp(nonce: string): string {
  const connectSrc = ["'self'", getApiOrigin(), "https://static.cloudflareinsights.com"]
    .filter(Boolean)
    .join(" ");
  return [
    "default-src 'self'",
    "base-uri 'self'",
    "object-src 'none'",
    "frame-ancestors 'none'",
    "form-action 'self'",
    // 'self' covers every bundled script (all same-origin, content-hashed
    // filenames); the nonce covers what 'self' can't -- the framework's
    // per-request inline hydration scripts and RootShell's own two inline
    // scripts (theme-flash prevention, boot-recovery watchdog), all three
    // of which read this same value via router.tsx / __root.tsx. That's
    // deliberately narrower than a blanket 'unsafe-inline', which would let
    // *any* injected inline script run, not just ones this server minted.
    // static.cloudflareinsights.com is Cloudflare's own Web Analytics
    // beacon, auto-injected at the edge for this zone.
    `script-src 'self' 'nonce-${nonce}' https://static.cloudflareinsights.com`,
    // 'unsafe-inline' here only reaches inline style attributes/blocks
    // (React's `style={{...}}` props, components/ui/chart.tsx's per-chart
    // CSS variables) -- unlike script-src, inline style can't execute
    // script, so this doesn't reopen the XSS hole CSP exists to close.
    "style-src 'self' 'unsafe-inline'",
    "img-src 'self' data:",
    "font-src 'self'",
    `connect-src ${connectSrc}`,
  ].join("; ");
}

function withSecurityHeaders(response: Response, nonce: string): Response {
  const headers = new Headers(response.headers);
  headers.set("Content-Security-Policy", buildCsp(nonce));
  headers.set("X-Content-Type-Options", "nosniff");
  headers.set("X-Frame-Options", "DENY");
  headers.set("Referrer-Policy", "strict-origin-when-cross-origin");
  headers.set("Cross-Origin-Opener-Policy", "same-origin");
  // Staged rollout, per Lighthouse's own guidance: start with a low
  // max-age before ratcheting up. No `preload` yet -- submitting to
  // browsers' built-in preload list is a one-way door not worth taking
  // until this has run clean in production for a while.
  headers.set("Strict-Transport-Security", "max-age=15552000; includeSubDomains");
  return new Response(response.body, {
    status: response.status,
    statusText: response.statusText,
    headers,
  });
}

let serverEntryPromise: Promise<ServerEntry> | undefined;

async function getServerEntry(): Promise<ServerEntry> {
  if (!serverEntryPromise) {
    serverEntryPromise = import("@tanstack/react-start/server-entry").then(
      (m) => (m.default ?? m) as ServerEntry,
    );
  }
  return serverEntryPromise;
}

// h3 swallows in-handler throws into a normal 500 Response with body
// {"unhandled":true,"message":"HTTPError"} — try/catch alone never fires for those.
async function normalizeCatastrophicSsrResponse(response: Response): Promise<Response> {
  if (response.status < 500) return response;
  const contentType = response.headers.get("content-type") ?? "";
  if (!contentType.includes("application/json")) return response;

  const body = await response.clone().text();
  if (!isH3SwallowedErrorBody(body)) return response;

  console.error(consumeLastCapturedError() ?? new Error(`h3 swallowed SSR error: ${body}`));
  return new Response(renderErrorPage(), {
    status: 500,
    headers: { "content-type": "text/html; charset=utf-8" },
  });
}

function isH3SwallowedErrorBody(body: string): boolean {
  try {
    const payload = JSON.parse(body) as { unhandled?: unknown; message?: unknown };
    return payload.unhandled === true && payload.message === "HTTPError";
  } catch {
    return false;
  }
}

// Carries the per-request CSP nonce to router.tsx via a request header
// (not a module-level variable, since a Worker isolate can interleave
// requests from different visitors) -- see CSP_NONCE_HEADER's own doc
// comment for the read side.
//
// Two runtimes, two different failure modes ruled out empirically:
//   - Real Workers (workerd, via `wrangler dev` against the actual
//     production build): the incoming Request's Headers are immutable --
//     `request.headers.set(...)` throws "Can't modify immutable headers."
//   - Vite dev's Node/undici Request implementation: reconstructing via
//     `new Request(existingRequestInstance, init)` throws "Cannot read
//     private member #state from an object whose class did not declare
//     it" -- an undici quirk specific to passing a Request *instance* as
//     the first argument.
// Building from `request.url` (a plain string) as the first argument
// sidesteps both: it doesn't touch the original Request's Headers, and it
// isn't the pattern that trips the undici bug.
function withNonceHeader(request: Request, nonce: string): Request {
  const headers = new Headers(request.headers);
  headers.set(CSP_NONCE_HEADER, nonce);
  const init: RequestInit & { duplex?: "half" } = {
    method: request.method,
    headers,
    body: request.body,
    redirect: request.redirect,
  };
  // Required by the fetch spec when passing a streaming body; GET/HEAD
  // requests (everything this SSR document handler cares about) have none.
  if (request.body) init.duplex = "half";
  return new Request(request.url, init);
}

export default {
  async fetch(request: Request, env: unknown, ctx: unknown) {
    const nonce = randomNonce();
    const requestWithNonce = withNonceHeader(request, nonce);
    try {
      const handler = await getServerEntry();
      const response = await handler.fetch(requestWithNonce, env, ctx);
      return withSecurityHeaders(await normalizeCatastrophicSsrResponse(response), nonce);
    } catch (error) {
      console.error(error);
      return withSecurityHeaders(
        new Response(renderErrorPage(), {
          status: 500,
          headers: { "content-type": "text/html; charset=utf-8" },
        }),
        nonce,
      );
    }
  },
};
