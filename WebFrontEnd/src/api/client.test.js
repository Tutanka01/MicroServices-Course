import { describe, expect, it, vi } from "vitest";
import { ApiError, apiRequest, apiUrl } from "./client.js";
import { createSession, getAccessToken, SESSION_EVENT } from "../lib/session.js";
import { jsonResponse, makeToken, stubFetch } from "../test/helpers.js";

const signIn = () => createSession({ accessToken: makeToken() }, { email: "a@b.co" });

describe("apiRequest", () => {
  it("sends the bearer token, a correlation id and a JSON body to the same origin", async () => {
    signIn();
    const fetch = stubFetch(() => jsonResponse(201, { campaignId: "cmp_1" }));
    const result = await apiRequest("/api/v1/campaigns", { method: "POST", body: { name: "x", channels: ["WEB"] } });

    expect(result).toEqual({ campaignId: "cmp_1" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("/api/v1/campaigns");
    expect(init.headers.Authorization).toBe(`Bearer ${getAccessToken()}`);
    expect(init.headers["Content-Type"]).toBe("application/json");
    expect(init.headers["X-Correlation-ID"]).toMatch(/.{8,}/);
    expect(JSON.parse(init.body)).toEqual({ name: "x", channels: ["WEB"] });
  });

  it("leaves FormData alone so the browser sets the multipart boundary", async () => {
    signIn();
    const fetch = stubFetch(() => jsonResponse(202, { briefId: "brf_1" }));
    const form = new FormData();
    form.append("file", new Blob(["hello"]), "brief.md");
    await apiRequest("/api/v1/campaigns/cmp_1/brief", { method: "POST", body: form });
    expect(fetch.mock.calls[0][1].body).toBe(form);
    expect(fetch.mock.calls[0][1].headers["Content-Type"]).toBeUndefined();
  });

  it("turns the unified error body into an ApiError with code and reference", async () => {
    signIn();
    stubFetch(() => jsonResponse(409, { error: { code: "CONFLICT", message: "The brand profile is incomplete." }, correlationId: "corr-1" }));
    const error = await apiRequest("/api/v1/campaigns/cmp_1/generate", { method: "POST" }).catch((e) => e);
    expect(error).toBeInstanceOf(ApiError);
    expect(error).toMatchObject({ status: 409, code: "CONFLICT", message: "The brand profile is incomplete.", correlationId: "corr-1" });
  });

  it("reads Retry-After on 429", async () => {
    signIn();
    stubFetch(() => new Response("", { status: 429, headers: { "retry-after": "30" } }));
    const error = await apiRequest("/api/v1/campaigns").catch((e) => e);
    expect(error.retryAfter).toBe(30);
    expect(error.message).toContain("30 s");
  });

  it("ends the session when a token is refused, but not for a wrong password", async () => {
    const listener = vi.fn();
    window.addEventListener(SESSION_EVENT, listener);
    stubFetch(() => jsonResponse(401, { error: { code: "INVALID_CREDENTIALS", message: "Invalid email or password." } }));
    await apiRequest("/api/v1/auth/login", { method: "POST", auth: false, body: {} }).catch(() => {});
    expect(listener).not.toHaveBeenCalled();

    signIn();
    listener.mockClear();
    stubFetch(() => jsonResponse(401, { error: { code: "INVALID_TOKEN", message: "Expired." } }));
    await apiRequest("/api/v1/campaigns").catch(() => {});
    window.removeEventListener(SESSION_EVENT, listener);
    expect(getAccessToken()).toBeNull();
    expect(listener.mock.calls.at(-1)[0].detail.reason).toBe("expired");
  });

  it("refuses to call a protected route without a session", async () => {
    const fetch = stubFetch(() => jsonResponse(200, {}));
    const error = await apiRequest("/api/v1/campaigns").catch((e) => e);
    expect(error.code).toBe("INVALID_TOKEN");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("reports network failures and timeouts in plain words", async () => {
    signIn();
    stubFetch(() => Promise.reject(new TypeError("Failed to fetch")));
    expect((await apiRequest("/api/v1/campaigns").catch((e) => e)).code).toBe("NETWORK_ERROR");

    stubFetch((url, init) => new Promise((_, reject) => init.signal.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")))));
    expect((await apiRequest("/api/v1/campaigns", { timeoutMs: 20 }).catch((e) => e)).code).toBe("TIMEOUT");
  });

  it("rethrows the caller's abort untouched", async () => {
    signIn();
    stubFetch((url, init) => new Promise((_, reject) => init.signal.addEventListener("abort", () => reject(new DOMException("Aborted", "AbortError")))));
    const controller = new AbortController();
    const pending = apiRequest("/api/v1/campaigns", { signal: controller.signal }).catch((e) => e);
    controller.abort();
    expect((await pending).name).toBe("AbortError");
  });

  it("returns blobs for downloads and null for 204", async () => {
    signIn();
    stubFetch(() => new Response("# Title", { status: 200, headers: { "content-type": "text/markdown" } }));
    const blob = await apiRequest("/api/v1/files/file_1/download", { responseType: "blob" });
    expect(await blob.text()).toBe("# Title");
    stubFetch(() => new Response(null, { status: 204 }));
    expect(await apiRequest("/api/v1/x", { method: "DELETE" })).toBeNull();
  });

  it("keeps absolute URLs and prefixes relative ones", () => {
    expect(apiUrl("https://cdn.example.com/x")).toBe("https://cdn.example.com/x");
    expect(apiUrl("/api/v1/files/f/download?token=t")).toBe("/api/v1/files/f/download?token=t");
  });
});
