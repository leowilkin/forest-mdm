import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, buildURL, fieldsOf, messageOf, request, setUnauthorizedHandler } from "./client";

function respond(status: number, body?: unknown, headers: Record<string, string> = { "Content-Type": "application/json" }) {
  const text = body === undefined ? "" : typeof body === "string" ? body : JSON.stringify(body);
  return vi.fn(async () => new Response(status === 204 ? null : text, { status, headers }));
}

afterEach(() => {
  vi.unstubAllGlobals();
  setUnauthorizedHandler(null);
});

describe("request", () => {
  it("sends X-Forest-Request on every request that changes something, and not on reads", async () => {
    const f = respond(200, { ok: true });
    vi.stubGlobal("fetch", f);
    await request("GET", "/devices");
    await request("POST", "/groups", { body: { name: "Laptops" } });
    await request("DELETE", "/groups/g1");
    const headers = (i: number) => new Headers((f.mock.calls[i] as unknown as [string, RequestInit])[1].headers);
    expect(headers(0).has("X-Forest-Request")).toBe(false);
    expect(headers(1).get("X-Forest-Request")).toBe("1");
    expect(headers(1).get("Content-Type")).toBe("application/json");
    expect(headers(2).get("X-Forest-Request")).toBe("1");
    expect((f.mock.calls[1] as unknown as [string, RequestInit])[0]).toBe("/api/v1/groups");
    expect((f.mock.calls[1] as unknown as [string, RequestInit])[1].body).toBe('{"name":"Laptops"}');
  });

  it("returns undefined for an empty answer", async () => {
    vi.stubGlobal("fetch", respond(204));
    await expect(request("DELETE", "/groups/g1")).resolves.toBeUndefined();
  });

  it("turns the server's error into an ApiError with its message, code and fields", async () => {
    vi.stubGlobal("fetch", respond(422, { error: { code: "invalid", message: "give the group a name", fields: { name: "give the group a name" } } }));
    const err = await request("POST", "/groups", { body: {} }).catch((e: unknown) => e);
    expect(err).toBeInstanceOf(ApiError);
    const e = err as ApiError;
    expect(e.status).toBe(422);
    expect(e.code).toBe("invalid");
    expect(e.message).toBe("give the group a name");
    expect(fieldsOf(e)).toEqual({ name: "give the group a name" });
    expect(messageOf(e)).toBe("give the group a name");
  });

  it("shows the server's message for 409 and 429 as written", async () => {
    vi.stubGlobal("fetch", respond(409, { error: { code: "conflict", message: "that device is already connected this way; remove the old connection first" } }));
    await expect(request("POST", "/devices/a/merge", { body: { source_id: "b" } })).rejects.toThrow("that device is already connected this way; remove the old connection first");
    vi.stubGlobal("fetch", respond(429, { error: { code: "too_many_attempts", message: "too many attempts; try again in 15 minutes" } }));
    const err = (await request("POST", "/auth/login", { body: {} }).catch((e: unknown) => e)) as ApiError;
    expect(err.code).toBe("too_many_attempts");
    expect(err.message).toBe("too many attempts; try again in 15 minutes");
  });

  it("says something useful when the error has no JSON body", async () => {
    vi.stubGlobal("fetch", respond(502, "<html>Bad Gateway</html>", { "Content-Type": "text/html" }));
    const err = (await request("GET", "/devices").catch((e: unknown) => e)) as ApiError;
    expect(err.status).toBe(502);
    expect(err.message).toMatch(/server ran into a problem/i);
    expect(err.message).not.toContain("<html>");
    vi.stubGlobal("fetch", respond(403, ""));
    await expect(request("GET", "/users")).rejects.toThrow("Your role does not allow this.");
  });

  it("reports a network failure as status 0 with a plain message", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => {
        throw new TypeError("Failed to fetch");
      }),
    );
    const err = (await request("GET", "/devices").catch((e: unknown) => e)) as ApiError;
    expect(err).toBeInstanceOf(ApiError);
    expect(err.status).toBe(0);
    expect(err.message).not.toBe("Failed to fetch");
  });

  it("calls the unauthorized handler on 401, except for the quiet sign-in probe", async () => {
    const handler = vi.fn();
    setUnauthorizedHandler(handler);
    vi.stubGlobal("fetch", respond(401, { error: { code: "unauthorized", message: "sign in to continue" } }));
    await expect(request("GET", "/devices")).rejects.toMatchObject({ status: 401 });
    expect(handler).toHaveBeenCalledTimes(1);
    await expect(request("GET", "/auth/me", { quiet401: true })).rejects.toMatchObject({ status: 401 });
    expect(handler).toHaveBeenCalledTimes(1);
  });
});

describe("buildURL", () => {
  it("adds the API base, keeps absolute API paths, and drops empty query values", () => {
    expect(buildURL("/devices")).toBe("/api/v1/devices");
    expect(buildURL("/api/v1/android/service-account")).toBe("/api/v1/android/service-account");
    expect(buildURL("/devices", { search: "fern", platform: "", compliant: false, limit: 25, group_id: undefined })).toBe("/api/v1/devices?search=fern&compliant=false&limit=25");
  });
});

describe("messageOf and fieldsOf", () => {
  it("cope with things that are not ApiErrors", () => {
    expect(messageOf(new Error("boom"))).toBe("boom");
    expect(typeof messageOf("nope")).toBe("string");
    expect(fieldsOf(new Error("boom"))).toEqual({});
    expect(fieldsOf(null)).toEqual({});
  });
});
