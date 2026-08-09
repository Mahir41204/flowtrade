import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
  Outlet,
  createRootRouteWithContext,
  useRouter,
  HeadContent,
  Scripts,
} from "@tanstack/react-router";
import { useEffect, type ReactNode } from "react";

import appCss from "../styles.css?url";
import { reportError } from "../lib/error-reporting";
import { THEME_INIT_SCRIPT } from "../lib/theme";
import { Toaster } from "@/components/ui/sonner";

// Guards against a rare crash where the app never gets past boot -- seen
// only against the real deployed edge (not local dev, not a local prod-mode
// build), landing on a permanently blank page that reads to a user like "I
// got logged out" once they give up and navigate away. Confirmed in
// production that the console shows an error ("Uncaught undefined") but
// neither `window`'s "error" nor "unhandledrejection" event ever fires --
// so whatever's throwing is being caught and logged somewhere inside the
// framework/router's own async machinery, not genuinely reaching the
// window. That rules out catching this by event; the only signal that's
// actually reliable is the symptom itself: a watchdog timer checks whether
// *anything* has painted, and if not, treats it as a failed boot. Since a
// React error boundary (see `errorComponent` below) only ever sees in-tree
// route errors, this has to be plain script, run before any app code.
// First failure: reload once (sessionStorage guards against looping if the
// failure is deterministic). Second failure in the same session: fall back
// to a manual reload prompt instead of leaving the tab blank forever.
const BOOT_RECOVERY_SCRIPT = `(function(){
  var KEY = "rf-boot-recovery";
  function hasVisibleContent(){
    // innerText, NOT textContent: textContent concatenates every descendant
    // text node including <script> bodies, so on the real deployed edge --
    // which injects its own bot-detection <script> into every response --
    // this was true even on a totally blank page, and the watchdog below
    // never fired at all. innerText is layout-aware and reflects only what
    // a person actually sees, the same way a screen reader or Ctrl+A would.
    if (!document.body) return false;
    var text = "innerText" in document.body ? document.body.innerText : document.body.textContent;
    return !!(text && text.trim().length > 0);
  }
  function recover(){
    if (hasVisibleContent()) return;
    try {
      if (!sessionStorage.getItem(KEY)) {
        sessionStorage.setItem(KEY, "1");
        location.reload();
        return;
      }
    } catch (e) {}
    if (document.body) {
      document.body.innerHTML = '<div style="display:flex;min-height:100vh;align-items:center;justify-content:center;font-family:system-ui,sans-serif;padding:24px;text-align:center;">' +
        '<div><p style="font-size:15px;color:#888;margin:0 0 16px;">The page didn\\'t finish loading.</p>' +
        '<button id="rf-boot-recover-btn" style="padding:8px 20px;border-radius:6px;border:1px solid #ccc;background:transparent;color:inherit;font-size:14px;cursor:pointer;">Reload</button></div></div>';
      var btn = document.getElementById("rf-boot-recover-btn");
      if (btn) btn.onclick = function(){ try { sessionStorage.removeItem(KEY); } catch (e) {} location.reload(); };
    }
  }
  window.addEventListener("error", recover);
  window.addEventListener("unhandledrejection", recover);
  // Primary safety net -- covers failures that never surface as a
  // catchable window-level event at all (see comment above).
  setTimeout(recover, 6000);
})();`;

function NotFoundComponent() {
  return (
    <div className="flex min-h-screen items-center justify-center bg-background px-4">
      <div className="max-w-md text-center">
        <p className="text-xs uppercase tracking-widest text-muted-foreground">FlowTrade</p>
        <h1 className="mt-4 text-6xl font-semibold tracking-tight text-gradient">404</h1>
        <p className="mt-3 text-sm text-muted-foreground">This page couldn't be found.</p>
        <a
          href="/"
          className="mt-6 inline-flex items-center justify-center rounded-md gradient-primary px-4 py-2 text-sm font-medium text-primary-foreground"
        >
          Back to home
        </a>
      </div>
    </div>
  );
}

function ErrorComponent({ error, reset }: { error: Error; reset: () => void }) {
  const router = useRouter();
  useEffect(() => reportError(error, { boundary: "root" }), [error]);
  return (
    <div className="flex min-h-screen items-center justify-center bg-background px-4">
      <div className="max-w-md text-center">
        <h1 className="text-xl font-semibold text-foreground">Something went wrong</h1>
        <p className="mt-2 text-sm text-muted-foreground">
          The engine is up. This view had a hiccup.
        </p>
        <div className="mt-6 flex justify-center gap-2">
          <button
            onClick={() => {
              router.invalidate();
              reset();
            }}
            className="rounded-md gradient-primary px-4 py-2 text-sm font-medium text-primary-foreground"
          >
            Try again
          </button>
        </div>
      </div>
    </div>
  );
}

export const Route = createRootRouteWithContext<{ queryClient: QueryClient }>()({
  head: () => ({
    meta: [
      { charSet: "utf-8" },
      { name: "viewport", content: "width=device-width, initial-scale=1" },
      { title: "FlowTrade — Rules-based investing on autopilot" },
      {
        name: "description",
        content:
          "FlowTrade automates disciplined, rules-based investing on Indian equities. Deploy proven strategies, paper trade, and let the engine work while you don't.",
      },
      { property: "og:title", content: "FlowTrade — Rules-based investing on autopilot" },
      {
        property: "og:description",
        content:
          "Deploy institutional-grade strategies on NSE. Zero emotion, transparent rules, full risk controls.",
      },
      { property: "og:type", content: "website" },
      { name: "twitter:card", content: "summary_large_image" },
    ],
    links: [
      { rel: "stylesheet", href: appCss },
      { rel: "icon", href: "/favicon.ico", type: "image/x-icon" },
      { rel: "preconnect", href: "https://fonts.googleapis.com" },
      { rel: "preconnect", href: "https://fonts.gstatic.com", crossOrigin: "anonymous" },
      {
        rel: "stylesheet",
        href: "https://fonts.googleapis.com/css2?family=Geist:wght@300;400;500;600;700&family=Geist+Mono:wght@400;500&display=swap",
      },
    ],
  }),
  shellComponent: RootShell,
  component: RootComponent,
  notFoundComponent: NotFoundComponent,
  errorComponent: ErrorComponent,
});

function RootShell({ children }: { children: ReactNode }) {
  return (
    // suppressHydrationWarning: THEME_INIT_SCRIPT runs client-side, before
    // hydration, to add className="light" ahead of first paint (see its own
    // doc comment for why -- avoiding a flash of the wrong theme). The
    // server has no access to localStorage/matchMedia and always renders
    // without that class, so this specific mismatch is expected and
    // harmless; without this, React logs a hydration-mismatch error on
    // every single page load, for every viewer, forever.
    <html lang="en" suppressHydrationWarning>
      <head>
        <script dangerouslySetInnerHTML={{ __html: THEME_INIT_SCRIPT }} />
        <script dangerouslySetInnerHTML={{ __html: BOOT_RECOVERY_SCRIPT }} />
        <HeadContent />
      </head>
      <body>
        {children}
        <Scripts />
      </body>
    </html>
  );
}

function RootComponent() {
  const { queryClient } = Route.useRouteContext();
  const router = useRouter();
  useEffect(() => {
    // Clears BOOT_RECOVERY_SCRIPT's retry guard once real content has
    // definitely rendered, so a later, unrelated crash still gets its own
    // fresh retry instead of jumping straight to the fallback prompt.
    try {
      sessionStorage.removeItem("rf-boot-recovery");
    } catch {
      // ignore -- storage can be unavailable (private browsing, etc.)
    }
  }, []);
  useEffect(() => {
    function onAuthChange() {
      router.invalidate();
      queryClient.invalidateQueries();
    }
    window.addEventListener("rf-auth-change", onAuthChange);
    return () => window.removeEventListener("rf-auth-change", onAuthChange);
  }, [router, queryClient]);
  return (
    <QueryClientProvider client={queryClient}>
      <Outlet />
      <Toaster />
    </QueryClientProvider>
  );
}
