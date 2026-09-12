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
// React error boundary (see __root.tsx's `errorComponent`) only ever sees
// in-tree route errors, this has to be plain script, run before any app
// code.
//
// The retry budget is a COUNT in sessionStorage, and the watchdog clears it
// ITSELF the moment it sees painted content -- it must never depend on app
// code clearing it. An earlier version had __root.tsx's RootComponent clear
// a boolean guard in a mount effect, on the theory that "RootComponent
// mounted" meant "the page rendered". It doesn't: the `_authenticated`
// routes (/app, /admin) are `ssr: false` with a beforeLoad that does two
// sequential auth round-trips, so <Outlet/> stayed blank for seconds
// *after* React had hydrated. On a slow mobile connection the 6s watchdog
// fired in exactly that gap -- and because the mount effect had already
// wiped the guard, every reload wiped it again, so "reload at most once"
// never engaged and the tab reload-looped until the network caught up.
// Now: the count survives reloads, auto-reloads are capped at MAX_RELOADS
// (and only happen when the incremented count is confirmed durable, so a
// browser with storage disabled goes straight to the manual prompt rather
// than risking a loop), then a manual prompt takes over. The
// `_authenticated` routes also render a visible pending state now (see
// routes/_authenticated/route.tsx), so a slow-but-healthy boot trips
// hasVisibleContent() long before the timeout and never reloads at all.
//
// Pulled into its own module (rather than inlined in __root.tsx), matching
// THEME_INIT_SCRIPT's existing lib/theme.ts placement -- keeps __root.tsx
// focused on JSX composition rather than embedded script bodies.
export const BOOT_RECOVERY_SCRIPT = `(function(){
  var KEY = "rf-boot-recovery";
  // Auto-reload at most this many times before handing off to a manual
  // prompt. A genuinely stuck boot is fixed by one reload; more than that is
  // usually a slow network, which reloading only resets the clock on.
  var MAX_RELOADS = 1;
  // How long to give first paint before treating the boot as failed. With
  // the pending state above, a slow-but-healthy boot -- even one waiting on
  // a cold backend -- trips hasVisibleContent() well before this, so this
  // timer now only bites a genuinely blank tab.
  var TIMEOUT_MS = 12000;
  // Mirrors the persisted count for THIS page load, so an "error" event and
  // the timeout below can't be counted as two separate failures.
  var mem = 0;
  function hasVisibleContent(){
    // innerText, NOT textContent: textContent concatenates every descendant
    // text node including <script> bodies, so on the real deployed edge --
    // which injects its own bot-detection <script> into every response --
    // this was true even on a totally blank page, and the watchdog never
    // fired at all. innerText is layout-aware and reflects only what a
    // person actually sees, the same way a screen reader or Ctrl+A would.
    if (!document.body) return false;
    var text = "innerText" in document.body ? document.body.innerText : document.body.textContent;
    return !!(text && text.trim().length > 0);
  }
  function readCount(){
    try {
      var v = sessionStorage.getItem(KEY);
      if (v != null) return parseInt(v, 10) || 0;
    } catch (e) {}
    return mem;
  }
  // Returns true only if the new count is actually durable across the reload
  // we're about to trigger. If storage is unavailable we CANNOT guarantee
  // the one-shot, so this returns false and the caller shows the manual
  // prompt instead of risking a reload loop.
  function persistCount(n){
    mem = n;
    try {
      sessionStorage.setItem(KEY, String(n));
      return sessionStorage.getItem(KEY) === String(n);
    } catch (e) { return false; }
  }
  function clearCount(){
    mem = 0;
    try { sessionStorage.removeItem(KEY); } catch (e) {}
  }
  function check(){
    if (hasVisibleContent()){
      // Booted fine -- reset the budget here, at the same spot and instant
      // as the failure test, so nothing races it. A later, unrelated crash
      // in this tab then still gets its own fresh retry.
      clearCount();
      return;
    }
    var count = readCount();
    if (count < MAX_RELOADS && persistCount(count + 1)){
      location.reload();
      return;
    }
    if (document.body){
      document.body.innerHTML = '<div style="display:flex;min-height:100vh;align-items:center;justify-content:center;font-family:system-ui,sans-serif;padding:24px;text-align:center;">' +
        '<div><p style="font-size:15px;color:#888;margin:0 0 16px;">The page didn\\'t finish loading.</p>' +
        '<button id="rf-boot-recover-btn" style="padding:8px 20px;border-radius:6px;border:1px solid #ccc;background:transparent;color:inherit;font-size:14px;cursor:pointer;">Reload</button></div></div>';
      var btn = document.getElementById("rf-boot-recover-btn");
      if (btn) btn.onclick = function(){ clearCount(); location.reload(); };
    }
  }
  // These almost never fire for the failure this exists for (it doesn't
  // surface as a window-level event), but a pre-paint error that does fire
  // is a real signal. check() no-ops once anything has painted, so a
  // post-paint error -- which the app's own error boundary handles -- can't
  // trigger a reload through here.
  window.addEventListener("error", check);
  window.addEventListener("unhandledrejection", check);
  // Primary safety net -- covers failures that never surface as a catchable
  // window-level event at all (see comment above).
  setTimeout(check, TIMEOUT_MS);
})();`;
