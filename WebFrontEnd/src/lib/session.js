// Access token storage. The token is the only credential: it goes in the Authorization
// header of every API call (never in a URL) and is dropped as soon as it expires.

const SESSION_KEY = "brightfield_session";
const NAMES_KEY = "brightfield_display_names";
// Old keys of the first prototype, removed on load.
const LEGACY_KEYS = ["access_token", "access_token_expires_at", "brightfield_user", "brightfield_campaigns"];
// Stop using a token a little before it expires, so a request never leaves with a dead one.
const EXPIRY_MARGIN_MS = 30_000;

// detail: {session, reason}; reason is signed_in, signed_out or expired.
export const SESSION_EVENT = "brightfield:session";

function storage() {
  try {
    return window.localStorage;
  } catch {
    return null;
  }
}

/** Payload of a JWT, or null. Not a verification: the services check the signature. */
export function decodeJwt(token) {
  try {
    const part = String(token).split(".")[1];
    const base64 = part.replace(/-/g, "+").replace(/_/g, "/").padEnd(Math.ceil(part.length / 4) * 4, "=");
    const bytes = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
    return JSON.parse(new TextDecoder().decode(bytes));
  } catch {
    return null;
  }
}

function isUsable(session, now = Date.now()) {
  return Boolean(session?.accessToken) && Number(session.expiresAt) - EXPIRY_MARGIN_MS > now;
}

export function loadSession() {
  const store = storage();
  if (!store) return null;
  LEGACY_KEYS.forEach((key) => store.removeItem(key));
  try {
    const session = JSON.parse(store.getItem(SESSION_KEY));
    if (isUsable(session)) return session;
  } catch {
    // corrupted value: treated as signed out
  }
  store.removeItem(SESSION_KEY);
  return null;
}

/** Build and store the session from the login answer of the Auth service. */
export function createSession(loginResponse, { email }) {
  const token = loginResponse?.accessToken;
  if (!token) throw new Error("The login answer has no access token.");
  const claims = decodeJwt(token) || {};
  // exp from the token wins; expiresIn (seconds) is the fallback.
  const expiresAt = claims.exp ? claims.exp * 1000 : Date.now() + Number(loginResponse.expiresIn || 2700) * 1000;
  const names = readNames();
  const session = {
    accessToken: token,
    expiresAt,
    user: {
      userId: claims.userId || null,
      companyId: claims.companyId || null,
      role: claims.role || null,
      email,
      name: (claims.userId && names[claims.userId]) || names[email] || email.split("@")[0],
    },
  };
  storage()?.setItem(SESSION_KEY, JSON.stringify(session));
  window.dispatchEvent(new CustomEvent(SESSION_EVENT, { detail: { session, reason: "signed_in" } }));
  return session;
}

export function clearSession(reason = "signed_out") {
  storage()?.removeItem(SESSION_KEY);
  window.dispatchEvent(new CustomEvent(SESSION_EVENT, { detail: { session: null, reason } }));
}

/** The token to send, or null when there is none or it has expired. */
export function getAccessToken() {
  const store = storage();
  if (!store) return null;
  try {
    const session = JSON.parse(store.getItem(SESSION_KEY));
    return isUsable(session) ? session.accessToken : null;
  } catch {
    return null;
  }
}

function readNames() {
  try {
    return JSON.parse(storage()?.getItem(NAMES_KEY)) || {};
  } catch {
    return {};
  }
}

/** The Auth service has no "me" route: keep the full name given at registration, per account. */
export function rememberDisplayName(key, name) {
  if (!key || !name) return;
  const names = readNames();
  names[key] = name;
  storage()?.setItem(NAMES_KEY, JSON.stringify(names));
}

export const SESSION_STORAGE_KEY = SESSION_KEY;
