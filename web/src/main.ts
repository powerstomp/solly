import { mount } from 'svelte';
import { normalizeUiPreferences, resolveTheme } from '$lib/stores/rankHelpers';
import App from './App.svelte';
import './app.css';

try {
  // Read before Svelte mounts to avoid dark->light theme flash.
  // oxlint-disable-next-line no-restricted-globals
  const raw = localStorage.getItem('solly.ui_prefs');
  const parsed = raw ? (JSON.parse(raw) as Record<string, unknown>) : null;
  const prefs = normalizeUiPreferences(parsed);
  const sysLight = window.matchMedia('(prefers-color-scheme: light)').matches;
  const theme = resolveTheme(prefs.theme, sysLight);
  document.documentElement.dataset.theme = theme;
  document.documentElement.classList.toggle('dark', theme === 'dark');
} catch {
  // Default dark attribute from index.html stands if storage is unavailable.
}

const target = document.getElementById('app');
if (target) {
  mount(App, { target });
}
