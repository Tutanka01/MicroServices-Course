import { describe, expect, it, vi } from "vitest";
import { clearSession, createSession, decodeJwt, getAccessToken, loadSession, rememberDisplayName, SESSION_EVENT } from "./session.js";
import { makeToken } from "../test/helpers.js";

describe("session", () => {
  it("decodes the camelCase claims of the Auth service token", () => {
    expect(decodeJwt(makeToken({ userId: "u-é" }))).toMatchObject({ userId: "u-é", companyId: "company-1", role: "marketing_user" });
    expect(decodeJwt("not-a-token")).toBeNull();
  });

  it("stores the session with the expiry of the token and the remembered name", () => {
    rememberDisplayName("user-1", "Ada Lovelace");
    const session = createSession({ accessToken: makeToken(), expiresIn: 2700 }, { email: "ada@example.com" });
    expect(session.user).toEqual({ userId: "user-1", companyId: "company-1", role: "marketing_user", email: "ada@example.com", name: "Ada Lovelace" });
    expect(getAccessToken()).toBe(session.accessToken);
    expect(loadSession()).toEqual(session);
  });

  it("drops an expired token instead of sending it", () => {
    const past = Math.floor(Date.now() / 1000) - 10;
    createSession({ accessToken: makeToken({ exp: past }) }, { email: "a@b.co" });
    expect(getAccessToken()).toBeNull();
    expect(loadSession()).toBeNull();
  });

  it("removes the keys of the old prototype and announces sign-outs", () => {
    localStorage.setItem("access_token", "old");
    localStorage.setItem("brightfield_campaigns", "[]");
    loadSession();
    expect(localStorage.getItem("access_token")).toBeNull();
    expect(localStorage.getItem("brightfield_campaigns")).toBeNull();

    const listener = vi.fn();
    window.addEventListener(SESSION_EVENT, listener);
    clearSession("expired");
    window.removeEventListener(SESSION_EVENT, listener);
    expect(listener.mock.calls[0][0].detail.reason).toBe("expired");
  });
});
