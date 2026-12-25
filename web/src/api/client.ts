// The one place that talks HTTP. Every request is same-origin with the session
// cookie; every non-GET carries X-Forest-Request so the server accepts it.

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly fields: Record<string, string>;

  constructor(status: number, code: string, message: string, fields: Record<string, string> = {}) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.fields = fields;
  }
}

export const API_BASE = "/api/v1";

type UnauthorizedHandler = () => void;
let onUnauthorized: UnauthorizedHandler | null = null;

/** Registers what happens when any request comes back 401 (the session ended). */
export function setUnauthorizedHandler(fn: UnauthorizedHandler | null): void {
  onUnauthorized = fn;
}

export type QueryParams = Record<string, string | number | boolean | null | undefined>;

let verifier: ((grant:string)=>Promise<boolean>) | null=null;
export function setVerifier(fn:typeof verifier){verifier=fn}

export interface RequestOptions {
  retried?: boolean;
  query?: QueryParams;
  body?: unknown;
  signal?: AbortSignal;
  /** Set for the probe that asks "am I signed in?", where a 401 is an answer, not an event. */
  quiet401?: boolean;
}

export function buildURL(path: string, query?: QueryParams): string {
  // Guide forms carry absolute paths (/api/v1/...); everything else is relative to the API base.
  const url = path.startsWith(API_BASE + "/") || path === API_BASE ? path : API_BASE + path;
  if (!query) return url;
  const qs = new URLSearchParams();
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null || v === "") continue;
    qs.set(k, String(v));
  }
  const s = qs.toString();
  return s ? `${url}?${s}` : url;
}

function fallbackMessage(status: number): string {
  if (status === 401) return "Sign in to continue.";
  if (status === 403) return "Your role does not allow this.";
  if (status === 404) return "That was not found. It may have been deleted.";
  if (status === 413) return "That file is too large for the server to accept.";
  if (status >= 500) return "The server ran into a problem. Try again, and check the server log if it keeps happening.";
  return `The request did not go through (status ${status}).`;
}

/** Turns any failed response into an ApiError with a message worth showing. */
export async function errorFromResponse(res: Response): Promise<ApiError> {
  let code = "http_" + res.status;
  let message = fallbackMessage(res.status);
  let fields: Record<string, string> = {};
  try {
    const data: unknown = await res.json();
    const err = (data as { error?: unknown } | null)?.error;
    if (err && typeof err === "object") {
      const e = err as { code?: unknown; message?: unknown; fields?: unknown };
      if (typeof e.code === "string") code = e.code;
      if (typeof e.message === "string" && e.message) message = e.message;
      if (e.fields && typeof e.fields === "object") {
        fields = Object.fromEntries(
          Object.entries(e.fields as Record<string, unknown>).filter((kv): kv is [string, string] => typeof kv[1] === "string"),
        );
      }
    }
  } catch {
    // Not JSON (a proxy error page, for example): keep the fallback message.
  }
  return new ApiError(res.status, code, message, fields);
}

export async function request<T>(method: string, path: string, opts: RequestOptions = {}): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  const init: RequestInit = { method, headers, credentials: "same-origin", signal: opts.signal };
  if (method !== "GET" && method !== "HEAD") {
    headers["X-Forest-Request"] = "1";
    if (opts.body !== undefined) {
      headers["Content-Type"] = "application/json";
      init.body = JSON.stringify(opts.body);
    }
  }
  let res: Response;
  try {
    res = await fetch(buildURL(path, opts.query), init);
  } catch (e) {
    if (e instanceof DOMException && e.name === "AbortError") throw e;
    throw new ApiError(0, "network", "Cannot reach the server. Check your connection and try again.");
  }
  if (!res.ok) {
    const err = await errorFromResponse(res);
    if (err.code==="reauth" && verifier && !opts.retried && await verifier(err.fields.grant??"")) {
      return request<T>(method,path,{...opts,retried:true});
    }
    if (res.status === 401 && !opts.quiet401) onUnauthorized?.();
    throw err;
  }
  if (res.status === 204) return undefined as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

/** Fetches a file from this server with the session and hands it to the browser as a download. */
export async function downloadFile(url: string, filename: string): Promise<void> {
  let res: Response;
  try {
    res = await fetch(url, { credentials: "same-origin" });
  } catch {
    throw new ApiError(0, "network", "Cannot reach the server. Check your connection and try again.");
  }
  if (!res.ok) {
    const err = await errorFromResponse(res);
    if (res.status === 401) onUnauthorized?.();
    throw err;
  }
  const blob = await res.blob();
  const href = URL.createObjectURL(blob);
  const a = document.createElement("a");
  a.href = href;
  a.download = filename || "download";
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(href), 1000);
}

/** The best message to show for anything thrown by a request. */
export function messageOf(e: unknown): string {
  if (e instanceof ApiError) return e.message;
  if (e instanceof Error && e.message) return e.message;
  return "Something went wrong. Try again.";
}

export function fieldsOf(e: unknown): Record<string, string> {
  return e instanceof ApiError ? e.fields : {};
}
