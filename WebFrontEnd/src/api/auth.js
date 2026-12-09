import { apiRequest } from "./client";

export function register(userDetails) {
  return apiRequest("/api/v1/auth/register", { method: "POST", body: userDetails });
}

export function login(credentials) {
  return apiRequest("/api/v1/auth/login", { method: "POST", body: credentials });
}

export function logout() {
  localStorage.removeItem("access_token");
  localStorage.removeItem("access_token_expires_at");
  localStorage.removeItem("brightfield_user");
}

export function saveSession(loginResponse, user = {}) {
  if (!loginResponse?.accessToken) throw new Error("Login response does not contain accessToken.");
  localStorage.setItem("access_token", loginResponse.accessToken);
  localStorage.setItem("access_token_expires_at", String(Date.now() + Number(loginResponse.expiresIn || 2700) * 1000));
  const payload = decodeJwtPayload(loginResponse.accessToken);
  const sessionUser = {
    ...user,
    userId: payload?.userId,
    companyId: payload?.companyId,
    role: payload?.role,
  };
  localStorage.setItem("brightfield_user", JSON.stringify(sessionUser));
  return sessionUser;
}

function decodeJwtPayload(token) {
  try {
    const part = token.split(".")[1].replace(/-/g, "+").replace(/_/g, "/");
    return JSON.parse(decodeURIComponent(escape(atob(part))));
  } catch {
    return null;
  }
}
