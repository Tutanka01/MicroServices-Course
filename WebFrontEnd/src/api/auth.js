import { apiRequest } from "./client.js";

/** POST /api/v1/auth/register: a new company and its first marketing user. */
export function register({ email, password, companyName, fullName }) {
  return apiRequest("/api/v1/auth/register", { method: "POST", auth: false, body: { email, password, companyName, fullName } });
}

/** POST /api/v1/auth/login: {accessToken, tokenType, expiresIn}. */
export function login({ email, password }) {
  return apiRequest("/api/v1/auth/login", { method: "POST", auth: false, body: { email, password } });
}

// Same rules as the Auth service (RegisterRequest), checked before sending.
export const PASSWORD_MIN = 12;
export const PASSWORD_MAX = 64;
export const PASSWORD_MAX_BYTES = 72;
export const EMAIL_PATTERN = /^[^@\s]+@[^@\s]+\.[^@\s]+$/;

export function passwordProblem(password) {
  if (password.length < PASSWORD_MIN || password.length > PASSWORD_MAX) return `Use ${PASSWORD_MIN} to ${PASSWORD_MAX} characters.`;
  if (new TextEncoder().encode(password).length > PASSWORD_MAX_BYTES) return "This password is too long (accents and emojis count as several characters).";
  return null;
}
