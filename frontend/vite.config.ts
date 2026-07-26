import { fileURLToPath } from "node:url";
import { defineConfig } from "vite";
import { tanstackStart } from "@tanstack/react-start/plugin/vite";
import viteReact from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";
import tsConfigPaths from "vite-tsconfig-paths";

// Plain, dependency-free Vite config for TanStack Start.
//
// This project previously used `@lovable.dev/vite-tanstack-config`, a
// wrapper package published by Lovable.dev that silently assembled this
// same plugin set (plus sandbox-only tooling that only makes sense inside
// the Lovable editor). This file reproduces the parts that matter for an
// independently-hosted app -- TanStack Start, Tailwind v4, path aliasing,
// and a production build targeting Cloudflare via Nitro -- with nothing
// pulled from a third-party build tool.
export default defineConfig(async ({ command }) => ({
  server: {
    // Explicit IPv4 wildcard, not "::" or `true` -- some restricted network
    // namespaces (certain containers/CI runners) don't support IPv6 at all
    // and Node fails the whole listen() call with EAFNOSUPPORT rather than
    // falling back, so the dev server never starts.
    host: "0.0.0.0",
    port: 8080,
  },
  css: {
    // Matches the Lightning CSS transform used at build time, so dev and
    // production render identically (Vite otherwise uses PostCSS in dev).
    transformer: "lightningcss" as const,
  },
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
    dedupe: [
      "react",
      "react-dom",
      "react/jsx-runtime",
      "react/jsx-dev-runtime",
      "@tanstack/react-query",
      "@tanstack/query-core",
    ],
  },
  optimizeDeps: {
    include: [
      "react",
      "react-dom",
      "react-dom/client",
      "react/jsx-runtime",
      "react/jsx-dev-runtime",
      // @radix-ui/react-dialog specifically: without forcing it through the
      // same pre-bundling pass as react/react-dom above, Vite dev can end up
      // resolving its internal `react` import through a different module
      // graph than the app's own -- symptomless for most Radix primitives
      // (already used successfully: Select, Switch, Tabs, ...) but reliably
      // threw "Cannot read properties of null (reading 'useRef')" /
      // "Invalid hook call" from inside <Dialog> specifically, the first
      // time this app ever actually mounted one (see marketplace/index.tsx's
      // strategy-detail modal -- ui/dialog.tsx existed unused before that).
      "@radix-ui/react-dialog",
    ],
  },
  plugins: [
    tailwindcss(),
    tsConfigPaths({ projects: ["./tsconfig.json"] }),
    tanstackStart({
      importProtection: {
        behavior: "error",
        client: { files: ["**/server/**"], specifiers: ["server-only"] },
      },
      // Route TanStack Start's bundled server entry to src/server.ts, our
      // SSR error-boundary wrapper (see src/server.ts).
      server: { entry: "server" },
    }),
    viteReact(),
    // Nitro (the server build/deploy adapter) only needs to run for
    // production builds, and only ships the Cloudflare Workers output
    // target -- set NITRO_PRESET to override for a different host.
    ...(command === "build"
      ? [
          // Imported lazily so `nitro` is only required at build time.
          (await import("nitro/vite")).nitro({ preset: "cloudflare-module" }),
        ]
      : []),
  ],
}));
