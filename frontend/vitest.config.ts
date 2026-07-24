import { fileURLToPath } from "node:url";
import { defineConfig } from "vitest/config";
import viteReact from "@vitejs/plugin-react";
import tsConfigPaths from "vite-tsconfig-paths";

// Deliberately separate from vite.config.ts: unit tests don't need the
// TanStack Start / Nitro / Cloudflare SSR pipeline, and mixing them in
// slows tests down and drags in unrelated failure modes.
export default defineConfig({
  esbuild: {
    jsx: "automatic",
  },
  plugins: [tsConfigPaths({ projects: ["./tsconfig.json"] }), viteReact()],
  resolve: {
    alias: {
      "@": fileURLToPath(new URL("./src", import.meta.url)),
    },
  },
  server: {
    fs: {
      allow: [fileURLToPath(new URL("..", import.meta.url))],
    },
  },
  test: {
    environment: "jsdom",
    globals: true,
    setupFiles: ["../tests/frontend/setup.ts"],
    include: ["../tests/frontend/**/*.test.{ts,tsx}"],
    css: false,
  },
});
