import { describe, it, expect } from "vitest";
import { BOOT_RECOVERY_SCRIPT } from "../../frontend/src/lib/boot-recovery";

// BOOT_RECOVERY_SCRIPT is a string of plain JS injected as an inline <script>
// in <head> (see __root.tsx). It's the ONLY thing in the app that reloads the
// page on its own. It nearly caused a mobile reload loop: the sessionStorage
// one-shot guard used to be cleared by a React mount effect that fired while
// the page was still blank, so every reload wiped the guard before the
// watchdog checked it. These tests run the actual script text against a fake
// DOM/storage/location and pin the behaviour that makes a loop impossible:
//   - at most MAX_RELOADS (1) auto-reloads across a streak of blank boots
//   - the guard is only ever cleared once real content is on screen
//   - if storage can't persist the guard, it refuses to auto-reload at all

interface FakeEnv {
  bodyText: string;
  store: Map<string, string>;
  storageThrows: boolean;
  reloads: number;
  promptShown: boolean;
  run(): void;
  fireTimeout(): void;
  fire(event: "error" | "unhandledrejection"): void;
}

function makeEnv(opts: { bodyText?: string; store?: Map<string, string>; storageThrows?: boolean } = {}): FakeEnv {
  const env = {
    bodyText: opts.bodyText ?? "",
    store: opts.store ?? new Map<string, string>(),
    storageThrows: opts.storageThrows ?? false,
    reloads: 0,
    promptShown: false,
  } as FakeEnv;

  const timers: Array<() => void> = [];
  const listeners: Record<string, Array<() => void>> = {};

  const fakeDocument = {
    get body() {
      return {
        get innerText() {
          return env.bodyText;
        },
        set innerHTML(_v: string) {
          env.promptShown = true;
        },
      };
    },
    getElementById: () => null,
  };
  const fakeWindow = {
    addEventListener: (type: string, cb: () => void) => {
      (listeners[type] ||= []).push(cb);
    },
  };
  const fakeSessionStorage = {
    getItem: (k: string) => {
      if (env.storageThrows) throw new DOMException("denied", "SecurityError");
      return env.store.has(k) ? env.store.get(k)! : null;
    },
    setItem: (k: string, v: string) => {
      if (env.storageThrows) throw new DOMException("quota", "QuotaExceededError");
      env.store.set(k, String(v));
    },
    removeItem: (k: string) => {
      if (env.storageThrows) throw new DOMException("denied", "SecurityError");
      env.store.delete(k);
    },
  };
  const fakeLocation = {
    reload: () => {
      env.reloads += 1;
    },
  };
  const fakeSetTimeout = (cb: () => void) => {
    timers.push(cb);
    return timers.length;
  };

  env.run = () => {
    // eslint-disable-next-line @typescript-eslint/no-implied-eval
    new Function(
      "document",
      "window",
      "sessionStorage",
      "location",
      "setTimeout",
      BOOT_RECOVERY_SCRIPT,
    )(fakeDocument, fakeWindow, fakeSessionStorage, fakeLocation, fakeSetTimeout);
  };
  env.fireTimeout = () => {
    const t = timers.shift();
    if (t) t();
  };
  env.fire = (event) => {
    (listeners[event] || []).forEach((cb) => cb());
  };

  return env;
}

const KEY = "rf-boot-recovery";

describe("BOOT_RECOVERY_SCRIPT", () => {
  it("reloads once when the page is still blank at the timeout", () => {
    const env = makeEnv({ bodyText: "   \n  " });
    env.run();
    env.fireTimeout();
    expect(env.reloads).toBe(1);
    expect(env.store.get(KEY)).toBe("1");
    expect(env.promptShown).toBe(false);
  });

  it("does NOT reload when content has painted, and clears the guard", () => {
    const env = makeEnv({ bodyText: "Loading your workspace…", store: new Map([[KEY, "1"]]) });
    env.run();
    env.fireTimeout();
    expect(env.reloads).toBe(0);
    expect(env.store.has(KEY)).toBe(false);
  });

  it("shows the manual prompt instead of reloading a second time", () => {
    const env = makeEnv({ bodyText: "", store: new Map([[KEY, "1"]]) });
    env.run();
    env.fireTimeout();
    expect(env.reloads).toBe(0);
    expect(env.promptShown).toBe(true);
  });

  it("caps total auto-reloads at 1 across a streak of blank boots (no loop)", () => {
    // Carry sessionStorage across simulated reloads, the way a real browser
    // does. This is the exact scenario that used to loop forever.
    const store = new Map<string, string>();
    let totalReloads = 0;
    let promptEventuallyShown = false;
    for (let i = 0; i < 6; i += 1) {
      const env = makeEnv({ bodyText: "", store });
      env.run();
      env.fireTimeout();
      totalReloads += env.reloads;
      promptEventuallyShown ||= env.promptShown;
    }
    expect(totalReloads).toBe(1);
    expect(promptEventuallyShown).toBe(true);
  });

  it("refuses to auto-reload when sessionStorage can't persist the guard", () => {
    const env = makeEnv({ bodyText: "", storageThrows: true });
    env.run();
    env.fireTimeout();
    // Can't guarantee a one-shot without durable storage -> prompt, no reload.
    expect(env.reloads).toBe(0);
    expect(env.promptShown).toBe(true);
  });

  it("treats a pre-paint error/rejection as a failed boot, but ignores them once painted", () => {
    const blank = makeEnv({ bodyText: "" });
    blank.run();
    blank.fire("error");
    expect(blank.reloads).toBe(1);

    const painted = makeEnv({ bodyText: "Dashboard" });
    painted.run();
    painted.fire("unhandledrejection");
    expect(painted.reloads).toBe(0);
  });

  it("counts an error event and the timeout as a single failure, not two", () => {
    const env = makeEnv({ bodyText: "" });
    env.run();
    env.fire("error"); // -> reload #1, persists count "1"
    env.fireTimeout(); // still blank, count is 1 -> prompt, NOT another reload
    expect(env.reloads).toBe(1);
    expect(env.promptShown).toBe(true);
  });
});
