import { useEffect, useState } from "react";

export type Theme = "dark" | "light";

const STORAGE_KEY = "rf-theme";

/**
 * Runs before first paint (see __root.tsx's RootShell, same pattern as
 * BOOT_RECOVERY_SCRIPT) so switching themes -- or loading the app on a
 * device whose OS prefers light mode -- never flashes the wrong palette
 * before React hydrates. Reads an explicit choice first, falls back to the
 * OS preference, and only ever adds .light (styles.css's :root/.dark
 * already carry the dark palette by default, so "do nothing" already means
 * dark).
 */
export const THEME_INIT_SCRIPT = `(function(){
  try {
    var stored = localStorage.getItem("${STORAGE_KEY}");
    var theme = stored === "light" || stored === "dark"
      ? stored
      : (window.matchMedia && window.matchMedia("(prefers-color-scheme: light)").matches ? "light" : "dark");
    if (theme === "light") document.documentElement.classList.add("light");
  } catch (e) {}
})();`;

function applyTheme(theme: Theme) {
  document.documentElement.classList.toggle("light", theme === "light");
  try {
    localStorage.setItem(STORAGE_KEY, theme);
  } catch {
    // Storage can be unavailable (private browsing, etc.) -- the theme
    // still applies for this page load, it just won't persist.
  }
}

function readCurrentTheme(): Theme {
  if (typeof document === "undefined") return "dark";
  return document.documentElement.classList.contains("light") ? "light" : "dark";
}

/**
 * Settings page's dark/light toggle. Reads the class THEME_INIT_SCRIPT
 * already applied (so there's no mismatch between what's on screen and
 * what this hook reports on first render) rather than re-deciding from
 * localStorage/system preference independently.
 */
export function useTheme(): [Theme, (theme: Theme) => void] {
  const [theme, setThemeState] = useState<Theme>(readCurrentTheme);

  useEffect(() => {
    setThemeState(readCurrentTheme());
  }, []);

  function setTheme(next: Theme) {
    applyTheme(next);
    setThemeState(next);
  }

  return [theme, setTheme];
}
