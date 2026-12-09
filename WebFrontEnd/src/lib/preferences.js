// Small per-browser preferences and hand-offs between pages (no backend for them).

const PREFS_KEY = "brightfield_preferences";
const AUTO_KEY = (campaignId) => `brightfield_autogenerate_${campaignId}`;

export function readPreferences() {
  try {
    return { includeMedia: false, autoGenerate: true, ...JSON.parse(localStorage.getItem(PREFS_KEY)) };
  } catch {
    return { includeMedia: false, autoGenerate: true };
  }
}

export function writePreferences(update) {
  const next = { ...readPreferences(), ...update };
  localStorage.setItem(PREFS_KEY, JSON.stringify(next));
  return next;
}

/** Ask the campaign page to start generation as soon as the brief is analysed. */
export function requestAutoGenerate(campaignId, { includeMedia }) {
  sessionStorage.setItem(AUTO_KEY(campaignId), JSON.stringify({ includeMedia, at: Date.now() }));
}

export function takeAutoGenerate(campaignId) {
  try {
    const value = JSON.parse(sessionStorage.getItem(AUTO_KEY(campaignId)));
    return value && Date.now() - value.at < 30 * 60_000 ? value : null;
  } catch {
    return null;
  }
}

export function clearAutoGenerate(campaignId) {
  sessionStorage.removeItem(AUTO_KEY(campaignId));
}
