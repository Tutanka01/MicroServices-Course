
const API_BASE_URL = import.meta.env.VITE_API_BASE_URL;

export class ApiError extends Error {
  constructor(message, status, details = null) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.details = details;
  }
}

function getAuthToken() {
  return localStorage.getItem("access_token");
}

function isFormData(value) {
  return typeof FormData !== "undefined" && value instanceof FormData;
}

function isRawBody(value) {
  return (
    (typeof Blob !== "undefined" && value instanceof Blob) ||
    (typeof ArrayBuffer !== "undefined" && value instanceof ArrayBuffer) ||
    (typeof ReadableStream !== "undefined" && value instanceof ReadableStream)
  );
}

export async function apiRequest(path, options = {}) {
  if (!API_BASE_URL) {
    throw new Error(
      "VITE_API_BASE_URL is not configured. Add it to WebFrontEnd/.env."
    );
  }

  const { headers = {}, body, ...rest } = options;
  const token = getAuthToken();

  const requestHeaders = {
    Accept: "application/json",
    ...headers,
  };

  if (token) {
    requestHeaders.Authorization = `Bearer ${token}`;
  }

  let requestBody;

  if (body === undefined || body === null) {
    requestBody = undefined;
  } else if (isFormData(body) || isRawBody(body)) {
    // Keep FormData and raw file bodies unchanged.
    requestBody = body;
  } else if (typeof body === "string") {
    requestBody = body;
  } else {
    if (!requestHeaders["Content-Type"]) {
      requestHeaders["Content-Type"] = "application/json";
    }

    requestBody = JSON.stringify(body);
  }

  const response = await fetch(
    `${API_BASE_URL.replace(/\/$/, "")}${path}`,
    {
      ...rest,
      headers: requestHeaders,
      body: requestBody,
    }
  );

  if (response.status === 204) {
    return null;
  }

  const contentType = response.headers.get("content-type") || "";

  const payload = contentType.includes("application/json")
    ? await response.json()
    : contentType.startsWith("text/")
      ? await response.text()
      : response;

  if (!response.ok) {
    const message =
      (
        payload &&
        typeof payload === "object" &&
        !(payload instanceof Response) &&
        (
          payload.error?.message ||
          payload.message ||
          payload.detail
        )
      ) ||
      `Request failed (${response.status})`;

    // Only an invalid access token should expire the session.
    // INVALID_CREDENTIALS must remain a normal login form error.
    if (
      response.status === 401 &&
      payload?.error?.code === "INVALID_TOKEN"
    ) {
      localStorage.removeItem("access_token");
      localStorage.removeItem("access_token_expires_at");
      localStorage.removeItem("brightfield_user");

      window.dispatchEvent(
        new CustomEvent("brightfield:auth-expired")
      );
    }

    throw new ApiError(message, response.status, payload);
  }

  return payload;
}
