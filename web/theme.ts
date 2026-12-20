export type ThemeMode = 'system' | 'light' | 'dark';

export const THEME_KEY = 'files_theme';

function systemPrefersDark(): boolean {
  return (
    typeof window !== 'undefined' &&
    typeof window.matchMedia === 'function' &&
    window.matchMedia('(prefers-color-scheme: dark)').matches
  );
}

export function getStoredTheme(): ThemeMode {
  try {
    const value = localStorage.getItem(THEME_KEY);
    if (value === 'light' || value === 'dark' || value === 'system') return value;
  } catch {
    /* Storage may be restricted */
  }
  return 'system';
}

export function resolveTheme(mode: ThemeMode): 'light' | 'dark' {
  if (mode === 'dark') return 'dark';
  if (mode === 'light') return 'light';
  return systemPrefersDark() ? 'dark' : 'light';
}

export function applyTheme(mode: ThemeMode, persist = true): 'light' | 'dark' {
  const resolved = resolveTheme(mode);
  if (typeof document !== 'undefined') {
    if (resolved === 'dark') document.documentElement.setAttribute('data-theme', 'dark');
    else document.documentElement.removeAttribute('data-theme');
  }
  if (persist) {
    try {
      localStorage.setItem(THEME_KEY, mode);
    } catch {
      /* Storage may be restricted */
    }
  }
  return resolved;
}

export function cycleTheme(mode: ThemeMode): ThemeMode {
  const darkOS = systemPrefersDark();
  if (mode === 'system') return darkOS ? 'light' : 'dark';
  if (mode === 'dark') return darkOS ? 'system' : 'light';
  return darkOS ? 'dark' : 'system';
}

let initialized = false;
export function initTheme(): ThemeMode {
  const mode = getStoredTheme();
  applyTheme(mode, false);
  if (!initialized && typeof window !== 'undefined' && typeof window.matchMedia === 'function') {
    initialized = true;
    const mql = window.matchMedia('(prefers-color-scheme: dark)');
    const onChange = () => {
      if (getStoredTheme() === 'system') applyTheme('system', false);
    };
    if (typeof mql.addEventListener === 'function') mql.addEventListener('change', onChange);
  }
  return mode;
}
