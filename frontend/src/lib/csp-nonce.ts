// Shared between server.ts (which mints the nonce and puts it in the CSP
// response header) and router.tsx (which reads it back off the request to
// hand to the router's `ssr.nonce` option, so every inline script the
// framework emits during SSR -- the hydration bootstrap, streamed loader
// data, RootShell's own two inline scripts -- carries a matching
// `nonce="..."` attribute). Just the header name; safe to import from
// isomorphic code.
export const CSP_NONCE_HEADER = "x-flowtrade-csp-nonce";
