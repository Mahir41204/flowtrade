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
// First failure: reload once (sessionStorage guards against looping if the
// failure is deterministic). Second failure in the same session: fall back
// to a manual reload prompt instead of leaving the tab blank forever.
//
// Pulled into its own module (rather than inlined in __root.tsx), matching
// THEME_INIT_SCRIPT's existing lib/theme.ts placement -- keeps __root.tsx
// focused on JSX composition rather than embedded script bodies.
export const BOOT_RECOVERY_SCRIPT = `(function(){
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
