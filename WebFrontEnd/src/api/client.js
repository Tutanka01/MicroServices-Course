// The only way the web app talks to the platform: HTTPS REST calls to the API Gateway.
// Never RabbitMQ, a worker, MinIO or an AI provider directly.

import { clearSession, getAccessToken } from "../lib/session.js";

// Empty means the same origin as the web app: the gateway serves both. In `npm run dev` the
// Vite server proxies /api to the gateway (vite.config.js), so calls stay same-origin too.
const env = import.meta.env || {};
export const API_BASE_URL = env.DEV ? "" : String(env.VITE_API_BASE_URL || "").trim().replace(/\/+$/, "");
const DEFAULT_TIMEOUT_MS = 20_000;

export class ApiError extends Error {
  constructor(message, { status = 0, code = "UNKNOWN_ERROR", correlationId = null, retryAfter = null, details = null } = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.correlationId = correlationId;
    this.retryAfter = retryAfter; // seconds, from Retry-After on 429 and 503
    this.details = details;
  }
}

/** Absolute URL of an API path. Links returned by the services (package) are relative. */
export function apiUrl(path) {
  if (/^https?:\/\//i.test(path)) return path;
  return `${API_BASE_URL}${path.startsWith("/") ? path : `/${path}`}`;
}

function newCorrelationId() {
  if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID();
  return `web-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`;
}

function isRawBody(value) {
  return (
    (typeof FormData !== "undefined" && value instanceof FormData) ||
    (typeof Blob !== "undefined" && value instanceof Blob) ||
    (typeof ArrayBuffer !== "undefined" && value instanceof ArrayBuffer) ||
    (typeof URLSearchParams !== "undefined" && value instanceof URLSearchParams) ||
    typeof value === "string"
  );
}

function parseRetryAfter(header) {
  if (!header) return null;
  const seconds = Number(header);
  if (Number.isFinite(seconds)) return Math.max(0, Math.round(seconds));
  const date = Date.parse(header);
  return Number.isNaN(date) ? null : Math.max(0, Math.round((date - Date.now()) / 1000));
}

function fallbackMessage(status, retryAfter) {
  if (status === 401) return "Your session has expired. Please sign in again.";
  if (status === 403) return "Your account is not allowed to do this.";
  if (status === 404) return "Not found.";
  if (status === 413) return "The file is too large.";
  if (status === 429) return `Too many requests.${retryAfter ? ` Try again in ${retryAfter} s.` : " Try again shortly."}`;
  if (status >= 500) return "The service is temporarily unavailable. Please try again in a moment.";
  return `Request failed (${status}).`;
}

/** Message of the unified error body {error: {code, message}, correlationId}, or FastAPI's detail. */
function readError(payload) {
  if (!payload || typeof payload !== "object") return {};
  if (payload.error && typeof payload.error === "object") {
    return { code: payload.error.code, message: payload.error.message, correlationId: payload.correlationId };
  }
  if (typeof payload.detail === "string") return { message: payload.detail };
  if (Array.isArray(payload.detail)) {
    return { code: "VALIDATION_ERROR", message: payload.detail.map((d) => d.msg).filter(Boolean).join(" ") };
  }
  if (typeof payload.message === "string") return { message: payload.message, code: payload.code };
  return {};
}

async function readBody(response, responseType) {
  if (response.status === 204 || response.status === 205) return null;
  if (responseType === "blob") return response.blob();
  if (responseType === "text") return response.text();
  const type = response.headers.get("content-type") || "";
  if (type.includes("json")) {
    const text = await response.text();
    return text ? JSON.parse(text) : null;
  }
  if (type.startsWith("text/")) return response.text();
  return response.blob();
}

/**
 * Call the API. Options: method, body (object → JSON; FormData, Blob, string as is), headers,
 * signal, timeoutMs, auth (default true), responseType ("auto" | "json" | "blob" | "text").
 * Throws ApiError; an abort by the caller rethrows the AbortError untouched.
 */
export async function apiRequest(path, options = {}) {
  const { method = "GET", body, headers = {}, signal, timeoutMs = DEFAULT_TIMEOUT_MS, auth = true, responseType = "auto" } = options;

  const requestHeaders = { Accept: "application/json", "X-Correlation-ID": newCorrelationId(), ...headers };
  const token = auth ? getAccessToken() : null;
  if (auth && !token) {
    clearSession("expired");
    throw new ApiError("Your session has expired. Please sign in again.", { status: 401, code: "INVALID_TOKEN" });
  }
  if (token) requestHeaders.Authorization = `Bearer ${token}`;

  let requestBody;
  if (body !== undefined && body !== null) {
    if (isRawBody(body)) {
      requestBody = body; // FormData sets its own multipart boundary
    } else {
      requestHeaders["Content-Type"] ??= "application/json";
      requestBody = JSON.stringify(body);
    }
  }

  const controller = new AbortController();
  let timedOut = false;
  const timer = timeoutMs > 0 ? setTimeout(() => { timedOut = true; controller.abort(); }, timeoutMs) : null;
  const onAbort = () => controller.abort();
  if (signal) {
    if (signal.aborted) controller.abort();
    else signal.addEventListener("abort", onAbort, { once: true });
  }

  let response;
  try {
    response = await fetch(apiUrl(path), { method, headers: requestHeaders, body: requestBody, signal: controller.signal, credentials: "same-origin" });
  } catch (error) {
    if (signal?.aborted) throw error;
    if (timedOut) throw new ApiError("The server took too long to answer. Please try again.", { code: "TIMEOUT", correlationId: requestHeaders["X-Correlation-ID"] });
    throw new ApiError("Cannot reach the server. Check your connection and try again.", { code: "NETWORK_ERROR", correlationId: requestHeaders["X-Correlation-ID"] });
  } finally {
    if (timer) clearTimeout(timer);
    signal?.removeEventListener("abort", onAbort);
  }

  const correlationId = response.headers.get("x-correlation-id") || requestHeaders["X-Correlation-ID"];

  if (!response.ok) {
    let payload = null;
    try {
      const type = response.headers.get("content-type") || "";
      payload = type.includes("json") ? await response.json() : await response.text();
    } catch {
      payload = null;
    }
    const retryAfter = parseRetryAfter(response.headers.get("retry-after"));
    const parsed = readError(payload);
    const code = parsed.code || `HTTP_${response.status}`;
    // A refused token ends the session; INVALID_CREDENTIALS (bad password) does not.
    if (response.status === 401 && token && code !== "INVALID_CREDENTIALS") clearSession("expired");
    const message = parsed.message || fallbackMessage(response.status, retryAfter);
    throw new ApiError(message, { status: response.status, code, correlationId: parsed.correlationId || correlationId, retryAfter, details: payload });
  }

  try {
    return await readBody(response, responseType);
  } catch (error) {
    if (signal?.aborted) throw error;
    throw new ApiError("The server sent an answer that could not be read.", { status: response.status, code: "BAD_RESPONSE", correlationId });
  }
}

export function isAbortError(error) {
  return error?.name === "AbortError";
}
