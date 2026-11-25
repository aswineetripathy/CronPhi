import type { ApiErrorBody } from "./types";

/** An error response from the API, in its single error shape. */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    readonly details: Record<string, unknown> = {},
    readonly retryAfter?: number,
  ) {
    super(message);
    this.name = "ApiError";
  }
}

/** The request never reached the server, or the response never came back. */
export class NetworkError extends Error {
  constructor() {
    super("No connection — try again");
    this.name = "NetworkError";
  }
}

export interface RequestOptions {
  idempotencyKey?: string;
  signal?: AbortSignal;
}

export interface ApiClient {
  request<T>(method: string, path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
  get<T>(path: string, opts?: RequestOptions): Promise<T>;
  post<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
  put<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
  patch<T>(path: string, body?: unknown, opts?: RequestOptions): Promise<T>;
}

export interface ClientConfig {
  /** The Authorization header value, or null for anonymous requests. */
  auth: () => string | null;
  /** Called once on a 401; returning true retries the request (e.g. after refreshing the token). */
  onUnauthorized?: () => Promise<boolean>;
  base?: string;
}

async function parse(res: Response): Promise<unknown> {
  if (res.status === 204) return undefined;
  const text = await res.text();
  if (!text) return undefined;
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}

export function createClient(cfg: ClientConfig): ApiClient {
  const base = cfg.base ?? "";

  async function send<T>(method: string, path: string, body: unknown, opts: RequestOptions, retried: boolean): Promise<T> {
    const headers: Record<string, string> = { Accept: "application/json" };
    const auth = cfg.auth();
    if (auth) headers.Authorization = auth;
    if (body !== undefined) headers["Content-Type"] = "application/json";
    if (opts.idempotencyKey) headers["Idempotency-Key"] = opts.idempotencyKey;
    let res: Response;
    try {
      res = await fetch(base + path, {
        method,
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
        credentials: "same-origin",
        signal: opts.signal,
      });
    } catch (e) {
      if (e instanceof DOMException && e.name === "AbortError") throw e;
      throw new NetworkError();
    }
    const data = await parse(res);
    if (res.ok) return data as T;
    if (res.status === 401 && !retried && cfg.onUnauthorized && (await cfg.onUnauthorized())) {
      return send<T>(method, path, body, opts, true);
    }
    const err = (data as ApiErrorBody | undefined)?.error;
    const retryAfter = Number(res.headers.get("Retry-After")) || undefined;
    throw new ApiError(res.status, err?.code ?? "http_" + res.status, err?.message ?? res.statusText, err?.details ?? {}, retryAfter);
  }

  const request = <T>(method: string, path: string, body?: unknown, opts: RequestOptions = {}) =>
    send<T>(method, path, body, opts, false);
  return {
    request,
    get: (path, opts) => request("GET", path, undefined, opts),
    post: (path, body, opts) => request("POST", path, body, opts),
    put: (path, body, opts) => request("PUT", path, body, opts),
    patch: (path, body, opts) => request("PATCH", path, body, opts),
  };
}

/** A user-facing message for any error thrown by the client. */
export function errorMessage(e: unknown): string {
  if (e instanceof ApiError || e instanceof NetworkError) return e.message;
  return "Something went wrong — try again";
}
