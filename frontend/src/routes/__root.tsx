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
import { BOOT_RECOVERY_SCRIPT } from "../lib/boot-recovery";
import { getApiBaseUrl } from "../lib/api/http";
import { Toaster } from "@/components/ui/sonner";

// Only worth a preconnect hint when it's a real cross-origin host --
// against localhost (local dev) the handshake it would save doesn't exist.
function apiPreconnectOrigin(): string | undefined {
  try {
    const url = new URL(getApiBaseUrl());
    return url.hostname === "localhost" || url.hostname === "127.0.0.1"
      ? undefined
      : url.origin;
  } catch {
    return undefined;
  }
}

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
      // SVG first (modern browsers use this -- crisp at any size, matches
      // the in-app sidebar/nav mark exactly); .ico stays as the fallback
      // for browsers that don't support SVG favicons yet (old Safari).
      // Both replace the Lovable.dev scaffold default that shipped here
      // unchanged since before the rename to FlowTrade.
      { rel: "icon", href: "/favicon.svg", type: "image/svg+xml" },
      { rel: "alternate icon", href: "/favicon.ico", type: "image/x-icon" },
      { rel: "apple-touch-icon", href: "/apple-touch-icon.png" },
      // Geist/Geist Mono are bundled into appCss above (self-hosted via
      // @fontsource-variable, see styles.css) rather than fetched from
      // fonts.googleapis.com -- that external chain was the single biggest
      // contributor to LCP. What's left worth preconnecting to is the API
      // origin: every authenticated route fires a request there within
      // milliseconds of hydration.
      ...(apiPreconnectOrigin()
        ? [{ rel: "preconnect", href: apiPreconnectOrigin() as string }]
        : []),
    ],
  }),
  shellComponent: RootShell,
  component: RootComponent,
  notFoundComponent: NotFoundComponent,
  errorComponent: ErrorComponent,
});

function RootShell({ children }: { children: ReactNode }) {
  // Matches HeadContent/ScriptOnce's own pattern for reading the per-request
  // CSP nonce the router was created with (see router.tsx) -- both of this
  // file's own inline scripts need to carry it too, or the CSP set in
  // server.ts blocks them same as any other unrecognized inline script.
  const nonce = useRouter().options.ssr?.nonce;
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
        {/* suppressHydrationWarning on both: the client-side router stub
            always returns nonce=undefined by design (see router.tsx's
            createIsomorphicFn().client() branch) -- a nonce is only ever
            meaningful for the browser's *first, server-rendered* parse of
            these tags, and deliberately isn't reachable from client JS
            afterwards (leaking it there would let an XSS payload read it
            back and use it to defeat the CSP it exists to enforce). */}
        <script
          nonce={nonce}
          suppressHydrationWarning
          dangerouslySetInnerHTML={{ __html: THEME_INIT_SCRIPT }}
        />
        <script
          nonce={nonce}
          suppressHydrationWarning
          dangerouslySetInnerHTML={{ __html: BOOT_RECOVERY_SCRIPT }}
        />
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
  // NOTE: BOOT_RECOVERY_SCRIPT's retry guard is deliberately NOT cleared
  // here. This effect runs the instant React hydrates, which on the
  // `ssr: false` /app and /admin routes is seconds before <Outlet/> has
  // anything in it (their beforeLoad does two sequential auth round-trips
  // with no pending UI). Clearing the guard in that gap defeated its
  // one-shot: on a slow mobile connection the 6s watchdog fired while the
  // page was still blank, and since every reload had already wiped the
  // guard, the tab reload-looped. The watchdog now clears its own guard
  // once it has actually seen painted content -- see lib/boot-recovery.ts.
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
