import { vi } from "vitest";

export function makeToken(claims = {}) {
  const encode = (value) => Buffer.from(JSON.stringify(value)).toString("base64url");
  const now = Math.floor(Date.now() / 1000);
  const payload = { userId: "user-1", companyId: "company-1", role: "marketing_user", iat: now, exp: now + 2700, ...claims };
  return `${encode({ alg: "RS256", typ: "JWT" })}.${encode(payload)}.signature`;
}

export function jsonResponse(status, body, headers = {}) {
  return new Response(body === undefined ? null : JSON.stringify(body), { status, headers: { "content-type": "application/json", ...headers } });
}

/** fetch stub recording the calls; answers come from `respond(url, init)`. */
export function stubFetch(respond) {
  const fetch = vi.fn(async (url, init) => respond(url, init));
  vi.stubGlobal("fetch", fetch);
  return fetch;
}
