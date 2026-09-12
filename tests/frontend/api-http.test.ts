import { describe, it, expect, vi, beforeEach } from "vitest";
import { apiRequest, tokenStore, ApiError } from "../../frontend/src/lib/api/http";

// The access token lives only in an in-memory module variable (see
// http.ts's top-of-file comment) -- there's nothing in localStorage to
// clear between tests, just the module state itself via tokenStore.clear().
beforeEach(() => {
  tokenStore.clear();
  vi.restoreAllMocks();
});

describe("tokenStore", () => {
  it("returns null when nothing is stored", () => {
    expect(tokenStore.getAccess()).toBeNull();
  });

  it("setAccess() stores the token and dispatches rf-auth-change", () => {
    const handler = vi.fn();
    window.addEventListener("rf-auth-change", handler);
    tokenStore.setAccess("access-1");
    expect(tokenStore.getAccess()).toBe("access-1");
    expect(handler).toHaveBeenCalledTimes(1);
    window.removeEventListener("rf-auth-change", handler);
  });

  it("clear() removes the token and dispatches rf-auth-change", () => {
    tokenStore.setAccess("access-1");
    const handler = vi.fn();
    window.addEventListener("rf-auth-change", handler);
    tokenStore.clear();
    expect(tokenStore.getAccess()).toBeNull();
    expect(handler).toHaveBeenCalledTimes(1);
    window.removeEventListener("rf-auth-change", handler);
  });
});

describe("apiRequest", () => {
  it("attaches a bearer token when one is stored", async () => {
    tokenStore.setAccess("my-token");
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));

    await apiRequest("/api/whatever");

    const [, init] = fetchMock.mock.calls[0];
    expect((init?.headers as Record<string, string>).Authorization).toBe("Bearer my-token");
  });

  it("sends credentials: include so the httpOnly refresh cookie round-trips", async () => {
    tokenStore.setAccess("my-token");
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));

    await apiRequest("/api/whatever");

    const [, init] = fetchMock.mock.calls[0];
    expect(init?.credentials).toBe("include");
  });

  it("does not attach a bearer token for anonymous requests", async () => {
    tokenStore.setAccess("my-token");
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));

    await apiRequest("/api/auth/login", { anonymous: true, method: "POST" });

    const [, init] = fetchMock.mock.calls[0];
    expect((init?.headers as Record<string, string>).Authorization).toBeUndefined();
  });

  it("throws ApiError with the server's error message on a non-2xx response", async () => {
    vi.spyOn(global, "fetch").mockResolvedValue(
      new Response(JSON.stringify({ error: "invalid credentials" }), { status: 401 }),
    );

    await expect(apiRequest("/api/auth/login", { anonymous: true })).rejects.toMatchObject({
      status: 401,
      message: "invalid credentials",
    });
  });

  it("does not attempt a refresh for an anonymous request's 401", async () => {
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ error: "invalid credentials" }), { status: 401 }));

    await expect(apiRequest("/api/auth/login", { anonymous: true })).rejects.toBeInstanceOf(ApiError);
    // Only the one call -- no refresh attempt for an anonymous request.
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("refreshes once on a 401 and retries the original request", async () => {
    tokenStore.setAccess("expired-token");

    let protectedCallCount = 0;
    const fetchMock = vi.spyOn(global, "fetch").mockImplementation(async (_url, init) => {
      const authHeader = (init?.headers as Record<string, string> | undefined)?.Authorization;
      if (_url.toString().includes("/api/auth/refresh")) {
        return new Response(JSON.stringify({ access_token: "new-access-token" }), { status: 200 });
      }
      protectedCallCount++;
      if (authHeader === "Bearer expired-token") {
        return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
      }
      return new Response(JSON.stringify({ data: "secret", authHeader }), { status: 200 });
    });

    const result = await apiRequest<{ data: string; authHeader: string }>("/api/protected");

    expect(result.data).toBe("secret");
    expect(result.authHeader).toBe("Bearer new-access-token");
    expect(tokenStore.getAccess()).toBe("new-access-token");
    expect(protectedCallCount).toBe(2); // original 401 + retry
    expect(fetchMock).toHaveBeenCalled();
  });

  it("coalesces concurrent refreshes into a single /api/auth/refresh call", async () => {
    tokenStore.setAccess("expired-token");

    let refreshCallCount = 0;
    vi.spyOn(global, "fetch").mockImplementation(async (_url, init) => {
      if (_url.toString().includes("/api/auth/refresh")) {
        refreshCallCount++;
        return new Response(JSON.stringify({ access_token: "new-access-token" }), { status: 200 });
      }
      const authHeader = (init?.headers as Record<string, string> | undefined)?.Authorization;
      if (authHeader === "Bearer expired-token") {
        return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
      }
      return new Response(JSON.stringify({ ok: true }), { status: 200 });
    });

    await Promise.all([apiRequest("/api/protected/a"), apiRequest("/api/protected/b")]);

    expect(refreshCallCount).toBe(1);
  });

  it("clears the token and throws if the refresh attempt itself fails", async () => {
    tokenStore.setAccess("expired-token");

    vi.spyOn(global, "fetch").mockImplementation(async (url) => {
      if (url.toString().includes("/api/auth/refresh")) {
        return new Response(JSON.stringify({ error: "invalid refresh token" }), { status: 401 });
      }
      return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
    });

    await expect(apiRequest("/api/protected")).rejects.toBeInstanceOf(ApiError);
    expect(tokenStore.getAccess()).toBeNull();
  });
});

// A backend redeploy is a hard container swap: for a few seconds the API is
// unreachable (connection refused) or a reverse proxy answers 5xx with no
// upstream. That window must NOT be mistaken for "the session is invalid" --
// otherwise every deploy bounces every logged-in user to the login screen.
describe("apiRequest — refresh against an unreachable backend", () => {
  it("keeps the session and throws a retryable backend_unavailable when the refresh network call fails", async () => {
    tokenStore.setAccess("live-token");

    vi.spyOn(global, "fetch").mockImplementation(async (url) => {
      if (url.toString().includes("/api/auth/refresh")) {
        throw new TypeError("Failed to fetch"); // connection refused mid-deploy
      }
      return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
    });

    await expect(apiRequest("/api/protected")).rejects.toMatchObject({
      status: 503,
      code: "backend_unavailable",
    });
    // The in-memory token is untouched: once the backend is back, the next
    // call just works -- no re-login.
    expect(tokenStore.getAccess()).toBe("live-token");
  });

  it("keeps the session on a 5xx from the refresh endpoint (proxy with no upstream)", async () => {
    tokenStore.setAccess("live-token");

    vi.spyOn(global, "fetch").mockImplementation(async (url) => {
      if (url.toString().includes("/api/auth/refresh")) {
        return new Response("502 Bad Gateway", { status: 502 });
      }
      return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
    });

    await expect(apiRequest("/api/protected")).rejects.toMatchObject({
      status: 503,
      code: "backend_unavailable",
    });
    expect(tokenStore.getAccess()).toBe("live-token");
  });

  it("still clears the session on an explicit 401 from the refresh endpoint", async () => {
    tokenStore.setAccess("live-token");

    vi.spyOn(global, "fetch").mockImplementation(async (url) => {
      if (url.toString().includes("/api/auth/refresh")) {
        return new Response(JSON.stringify({ error: "no refresh session" }), { status: 401 });
      }
      return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
    });

    await expect(apiRequest("/api/protected")).rejects.toBeInstanceOf(ApiError);
    expect(tokenStore.getAccess()).toBeNull();
  });
});

// bootstrapAuth runs on every fresh page load (route guard, see
// routes/_authenticated/route.tsx). A deploy forces that reload -- new
// frontend build, or the boot watchdog -- straight into the backend's
// cutover gap. These cover that it rides the gap out instead of resolving
// "not signed in" the instant the first refresh can't connect.
describe("bootstrapAuth — deploy-cutover resilience", () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  // Each test needs its own module instance: bootstrapAuth memoizes its
  // result for the page's lifetime.
  async function freshHttp() {
    vi.resetModules();
    return import("../../frontend/src/lib/api/http");
  }

  it("retries a refresh that keeps failing to connect, then stays signed in once it recovers", async () => {
    vi.useFakeTimers();
    const http = await freshHttp();
    let calls = 0;
    vi.spyOn(global, "fetch").mockImplementation(async () => {
      calls++;
      if (calls <= 2) throw new TypeError("Failed to fetch"); // backend still swapping
      return new Response(JSON.stringify({ access_token: "fresh-token" }), { status: 200 });
    });

    const pending = http.bootstrapAuth();
    await vi.runAllTimersAsync();

    await expect(pending).resolves.toBe(true);
    expect(http.tokenStore.getAccess()).toBe("fresh-token");
    expect(calls).toBe(3);
  });

  it("retries a 5xx refresh then succeeds", async () => {
    vi.useFakeTimers();
    const http = await freshHttp();
    let calls = 0;
    vi.spyOn(global, "fetch").mockImplementation(async () => {
      calls++;
      if (calls === 1) return new Response("bad gateway", { status: 502 });
      return new Response(JSON.stringify({ access_token: "t2" }), { status: 200 });
    });

    const pending = http.bootstrapAuth();
    await vi.runAllTimersAsync();

    await expect(pending).resolves.toBe(true);
    expect(http.tokenStore.getAccess()).toBe("t2");
  });

  it("does NOT retry a genuine 401 — resolves false on the first attempt", async () => {
    vi.useFakeTimers();
    const http = await freshHttp();
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(
        new Response(JSON.stringify({ error: "no refresh session" }), { status: 401 }),
      );

    const pending = http.bootstrapAuth();
    await vi.runAllTimersAsync();

    await expect(pending).resolves.toBe(false);
    expect(http.tokenStore.getAccess()).toBeNull();
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });

  it("gives up (resolves false) once the retry budget is spent, without spinning unbounded", async () => {
    vi.useFakeTimers();
    const http = await freshHttp();
    const fetchMock = vi.spyOn(global, "fetch").mockRejectedValue(new TypeError("Failed to fetch"));

    const pending = http.bootstrapAuth();
    await vi.runAllTimersAsync();

    await expect(pending).resolves.toBe(false);
    expect(http.tokenStore.getAccess()).toBeNull();
    expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(3);
    expect(fetchMock.mock.calls.length).toBeLessThan(15);
  });

  it("memoizes: concurrent bootstrapAuth calls share one refresh", async () => {
    vi.useFakeTimers();
    const http = await freshHttp();
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ access_token: "memo" }), { status: 200 }));

    const a = http.bootstrapAuth();
    const b = http.bootstrapAuth();
    await vi.runAllTimersAsync();

    expect(await a).toBe(true);
    expect(await b).toBe(true);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
