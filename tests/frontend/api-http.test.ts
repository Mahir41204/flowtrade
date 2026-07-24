import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { apiRequest, tokenStore, ApiError } from "../../frontend/src/lib/api/http";

const ACCESS_KEY = "rf_access_token";
const REFRESH_KEY = "rf_refresh_token";

beforeEach(() => {
  localStorage.clear();
  vi.restoreAllMocks();
});
afterEach(() => {
  localStorage.clear();
});

describe("tokenStore", () => {
  it("returns null when nothing is stored", () => {
    expect(tokenStore.getAccess()).toBeNull();
    expect(tokenStore.getRefresh()).toBeNull();
  });

  it("set() persists both tokens and dispatches rf-auth-change", () => {
    const handler = vi.fn();
    window.addEventListener("rf-auth-change", handler);
    tokenStore.set("access-1", "refresh-1");
    expect(tokenStore.getAccess()).toBe("access-1");
    expect(tokenStore.getRefresh()).toBe("refresh-1");
    expect(handler).toHaveBeenCalledTimes(1);
    window.removeEventListener("rf-auth-change", handler);
  });

  it("clear() removes both tokens and dispatches rf-auth-change", () => {
    localStorage.setItem(ACCESS_KEY, "a");
    localStorage.setItem(REFRESH_KEY, "r");
    const handler = vi.fn();
    window.addEventListener("rf-auth-change", handler);
    tokenStore.clear();
    expect(tokenStore.getAccess()).toBeNull();
    expect(tokenStore.getRefresh()).toBeNull();
    expect(handler).toHaveBeenCalledTimes(1);
    window.removeEventListener("rf-auth-change", handler);
  });
});

describe("apiRequest", () => {
  it("attaches a bearer token when one is stored", async () => {
    localStorage.setItem(ACCESS_KEY, "my-token");
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200 }));

    await apiRequest("/api/whatever");

    const [, init] = fetchMock.mock.calls[0];
    expect((init?.headers as Record<string, string>).Authorization).toBe("Bearer my-token");
  });

  it("does not attach a bearer token for anonymous requests", async () => {
    localStorage.setItem(ACCESS_KEY, "my-token");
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

  it("refreshes once on a 401 and retries the original request", async () => {
    localStorage.setItem(ACCESS_KEY, "expired-token");
    localStorage.setItem(REFRESH_KEY, "valid-refresh-token");

    let callCount = 0;
    const fetchMock = vi.spyOn(global, "fetch").mockImplementation(async (_url, init) => {
      const authHeader = (init?.headers as Record<string, string> | undefined)?.Authorization;
      if (_url.toString().includes("/api/auth/refresh")) {
        return new Response(
          JSON.stringify({ access_token: "new-access-token", refresh_token: "new-refresh-token" }),
          { status: 200 },
        );
      }
      callCount++;
      if (authHeader === "Bearer expired-token") {
        return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
      }
      return new Response(JSON.stringify({ data: "secret", authHeader }), { status: 200 });
    });

    const result = await apiRequest<{ data: string; authHeader: string }>("/api/protected");

    expect(result.data).toBe("secret");
    expect(result.authHeader).toBe("Bearer new-access-token");
    expect(tokenStore.getAccess()).toBe("new-access-token");
    expect(callCount).toBe(2); // original 401 + retry
    expect(fetchMock).toHaveBeenCalled();
  });

  it("clears tokens and throws if the refresh attempt itself fails", async () => {
    localStorage.setItem(ACCESS_KEY, "expired-token");
    localStorage.setItem(REFRESH_KEY, "bad-refresh-token");

    vi.spyOn(global, "fetch").mockImplementation(async (url) => {
      if (url.toString().includes("/api/auth/refresh")) {
        return new Response(JSON.stringify({ error: "invalid refresh token" }), { status: 401 });
      }
      return new Response(JSON.stringify({ error: "token expired" }), { status: 401 });
    });

    await expect(apiRequest("/api/protected")).rejects.toBeInstanceOf(ApiError);
    expect(tokenStore.getAccess()).toBeNull();
    expect(tokenStore.getRefresh()).toBeNull();
  });

  it("does not attempt a refresh when there is no refresh token stored", async () => {
    localStorage.setItem(ACCESS_KEY, "expired-token");
    const fetchMock = vi
      .spyOn(global, "fetch")
      .mockResolvedValue(new Response(JSON.stringify({ error: "token expired" }), { status: 401 }));

    await expect(apiRequest("/api/protected")).rejects.toBeInstanceOf(ApiError);
    // Only the one call -- no refresh attempt should have been made.
    expect(fetchMock).toHaveBeenCalledTimes(1);
  });
});
