import { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import { login as apiLogin, register as apiRegister } from "./api/auth.js";
import { getBrandProfile } from "./api/brand.js";
import { clearFileCache } from "./api/files.js";
import { clearSession, createSession, loadSession, rememberDisplayName, SESSION_EVENT, SESSION_STORAGE_KEY } from "./lib/session.js";

const AuthContext = createContext(null);
const EXPIRY_MARGIN_MS = 30_000;

export function AuthProvider({ children }) {
  const [session, setSession] = useState(loadSession);
  const [notice, setNotice] = useState("");
  const [company, setCompany] = useState(null);

  // Same session in every tab; a refused token anywhere signs the user out everywhere.
  useEffect(() => {
    const onSession = (event) => {
      const { session: next = null, reason } = event.detail || {};
      setSession(next);
      if (!next) {
        clearFileCache();
        if (reason === "expired") setNotice("Your session has expired. Please sign in again.");
      }
    };
    const onStorage = (event) => {
      if (event.key === SESSION_STORAGE_KEY || event.key === null) setSession(loadSession());
    };
    window.addEventListener(SESSION_EVENT, onSession);
    window.addEventListener("storage", onStorage);
    return () => {
      window.removeEventListener(SESSION_EVENT, onSession);
      window.removeEventListener("storage", onStorage);
    };
  }, []);

  // Sign out when the token expires (45 minutes), not at the next failed call.
  useEffect(() => {
    if (!session) return undefined;
    const delay = Math.max(0, session.expiresAt - Date.now() - EXPIRY_MARGIN_MS);
    const timer = setTimeout(() => clearSession("expired"), Math.min(delay, 2_147_000_000));
    return () => clearTimeout(timer);
  }, [session]);

  const token = session?.accessToken;
  const isMarketingUser = session?.user?.role === "marketing_user";
  const refreshCompany = useCallback(async () => {
    try {
      setCompany(await getBrandProfile());
    } catch {
      setCompany(null); // the sidebar falls back to a generic name
    }
  }, []);
  useEffect(() => {
    if (token && isMarketingUser) refreshCompany();
    else setCompany(null);
  }, [token, isMarketingUser, refreshCompany]);

  const login = useCallback(async ({ email, password }) => {
    const normalised = email.trim().toLowerCase();
    const answer = await apiLogin({ email: normalised, password });
    setNotice("");
    return createSession(answer, { email: normalised });
  }, []);

  const register = useCallback(
    async ({ fullName, companyName, email, password }) => {
      const normalised = email.trim().toLowerCase();
      const account = await apiRegister({ email: normalised, password, companyName: companyName.trim(), fullName: fullName.trim() });
      rememberDisplayName(account?.userId, fullName.trim());
      rememberDisplayName(normalised, fullName.trim());
      return login({ email: normalised, password });
    },
    [login],
  );

  const logout = useCallback(() => {
    setNotice("");
    clearSession("signed_out");
  }, []);

  const value = useMemo(
    () => ({ session, user: session?.user || null, company, setCompany, refreshCompany, notice, login, register, logout }),
    [session, company, refreshCompany, notice, login, register, logout],
  );
  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth() {
  const value = useContext(AuthContext);
  if (!value) throw new Error("useAuth must be used inside AuthProvider");
  return value;
}
