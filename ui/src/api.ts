import type { Problem, Result } from "./types";

export class ApiError extends Error {
  constructor(message: string, readonly status: number, readonly problems: Problem[] = []) {
    super(message);
  }
}

const key = "rulebreaker.token";
export const token = {
  get: () => sessionStorage.getItem(key) ?? "",
  set: (t: string) => sessionStorage.setItem(key, t),
};

async function request(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<Response> {
  const headers: Record<string, string> = {};
  if (token.get()) headers.Authorization = `Bearer ${token.get()}`;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  let res: Response;
  try {
    res = await fetch(`/api/${path}`, { method, headers, body: body === undefined ? undefined : JSON.stringify(body), signal });
  } catch (e) {
    if (signal?.aborted) throw e;
    throw new ApiError("The server does not answer.", 0);
  }
  if (!res.ok) {
    const f = (await res.json().catch(() => ({}))) as { error?: string; problems?: Problem[] };
    throw new ApiError(f.error ?? res.statusText, res.status, f.problems);
  }
  return res;
}

export async function api<T>(method: string, path: string, body?: unknown, signal?: AbortSignal): Promise<T> {
  return (await request(method, path, body, signal)).json() as Promise<T>;
}

/** Runs a check, which reports its progress line by line. */
export async function solve(path: "check" | "compare", body: unknown, progress: (done: number, all: number) => void, signal?: AbortSignal): Promise<Result[]> {
  const res = await request("POST", path, body, signal);
  let rest = "";
  const reader = res.body!.pipeThrough(new TextDecoderStream()).getReader();
  for (;;) {
    const { value, done } = await reader.read();
    rest += value ?? "";
    const lines = rest.split("\n");
    rest = lines.pop()!;
    for (const line of lines) {
      const m = JSON.parse(line) as { done?: number; all?: number; error?: string; results?: Result[] };
      if (m.error) throw new ApiError(m.error, 500);
      if (m.results) return m.results;
      progress(m.done ?? 0, m.all ?? 0);
    }
    if (done) throw new ApiError("The check ended early.", 0);
  }
}
