import { QueryClient } from "@tanstack/react-query";
import { createRouter } from "@tanstack/react-router";
import { createIsomorphicFn } from "@tanstack/react-start";
import { getRequestHeader } from "@tanstack/react-start/server";
import { routeTree } from "./routeTree.gen";
import { CSP_NONCE_HEADER } from "./lib/csp-nonce";

// createIsomorphicFn is TanStack Start's own sanctioned way to reach a
// server-only import (getRequestHeader, which pulls in node:async_hooks)
// from a file the client also loads: its Vite plugin splits the .server()
// implementation out of the client bundle at build time, rather than
// relying on a runtime `import.meta.env.SSR` check -- a plain top-level
// import of "@tanstack/react-start/server" here is flatly rejected by the
// framework's own import-protection plugin at dev-serve/build time
// ("Import denied in client environment"), and a dynamic import behind a
// runtime guard hits the same rejection (the plugin scans for the
// specifier regardless of static/dynamic).
const getSsrNonce = createIsomorphicFn()
  .server(() => getRequestHeader(CSP_NONCE_HEADER))
  .client(() => undefined);

export const getRouter = () => {
  const queryClient = new QueryClient();

  const router = createRouter({
    routeTree,
    context: { queryClient },
    scrollRestoration: true,
    defaultPreloadStaleTime: 0,
    // See __root.tsx's RootShell for where the same nonce gets attached to
    // our own two inline scripts, and server.ts for where it's minted and
    // put in both the CSP_NONCE_HEADER request header this reads and the
    // CSP response header it must match.
    ssr: { nonce: getSsrNonce() },
  });

  return router;
};
