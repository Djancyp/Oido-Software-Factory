import { cookies, headers } from "next/headers";
import { redirect } from "next/navigation";

// Server-only helpers. The storefront calls services on the Docker network,
// forwarding the browser's session cookie to the gateway.

// Response shapes, hand-mirrored from auth-gateway/internal/api (no spec to
// generate from; see docs/architecture/storefront-typescript.md).
export type Me = {
  id: string;
  name: string;
  email: string | null;
  avatar_url: string | null;
  github_login: string;
};

export type Settings = { theme: string };

export type Repo = { id: number; full_name: string; private: boolean };

export type Installation = {
  id: number;
  account_login: string;
  account_type: string;
  suspended: boolean;
  repos: Repo[];
};

type RequestOpts = { method?: string; body?: unknown };

async function sid() {
  return (await cookies()).get("sid")?.value;
}

async function gateway(path: string, { method = "GET", body }: RequestOpts = {}) {
  const s = await sid();
  if (!s) return null;
  return fetch(`${process.env.API_URL}${path}`, {
    method,
    headers: { cookie: `sid=${s}`, ...(body ? { "content-type": "application/json" } : {}) },
    body: body ? JSON.stringify(body) : undefined,
    cache: "no-store",
  });
}

// Current user from the gateway, or null.
export async function getMe(): Promise<Me | null> {
  const res = await gateway("/me");
  if (!res || res.status === 401) return null;
  if (!res.ok) throw new Error(`GET /me: ${res.status}`);
  return res.json();
}

// User settings, or null when signed out.
export async function getSettings(): Promise<Settings | null> {
  const res = await gateway("/me/settings");
  if (!res || res.status === 401) return null;
  if (!res.ok) throw new Error(`GET /me/settings: ${res.status}`);
  return res.json();
}

// Returns the HTTP status (401 when signed out).
export async function updateSettings(patch: Partial<Settings>): Promise<number> {
  const res = await gateway("/me/settings", { method: "PATCH", body: patch });
  if (!res) return 401;
  if (res.status >= 500) throw new Error(`PATCH /me/settings: ${res.status}`);
  return res.status;
}

// GitHub installations + granted repos, [] when none, or null when the
// gateway has repo access disabled (no GitHub App configured).
export async function getInstallations(): Promise<Installation[] | null> {
  const res = await gateway("/me/installations");
  if (!res || res.status === 404) return null;
  if (!res.ok) throw new Error(`GET /me/installations: ${res.status}`);
  return res.json();
}

// Repo writes need a recent login (auth.md ADR-005): sign in again, then come
// back to the page the action was called from. That is the Referer (same
// origin, so it has the full path); the gateway checks `next` again.
async function reauth(): Promise<never> {
  let next = "/factory";
  try {
    const page = new URL((await headers()).get("referer") ?? "");
    next = page.pathname + page.search;
  } catch {} // no Referer
  redirect(`/api/auth/github?next=${encodeURIComponent(next)}`);
}

// Calls the factory service directly (not via Traefik), so it does what
// Traefik's forwardAuth would: verify the session at the gateway, then pass
// the verified user id and login age. Returns { status, data }; throws on 5xx.
// When the factory wants a fresher login it redirects, which also throws: a
// caller that catches must unstable_rethrow() first.
// T is the caller's expected JSON shape; non-JSON bodies come back as text.
// ponytail: T is trusted, not validated; parse with zod where a wrong shape would hurt.
export async function factory<T = unknown>(
  path: string,
  { method = "GET", body }: RequestOpts = {},
): Promise<{ status: number; data: T | null }> {
  const res = await gateway("/auth/verify");
  const uid = res?.status === 204 && res.headers.get("x-user-id");
  if (!uid) return { status: 401, data: null };
  const f = await fetch(`${process.env.FACTORY_URL}${path}`, {
    method,
    headers: {
      "x-user-id": uid,
      "x-login-age": res.headers.get("x-login-age") ?? "",
      ...(body ? { "content-type": "application/json" } : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
    cache: "no-store",
  });
  if (f.status >= 500) throw new Error(`${method} ${path}: ${f.status}`);
  const json = f.headers.get("content-type")?.includes("application/json");
  const data = json ? await f.json() : (await f.text()).trim();
  if (f.status === 403 && data === "reauth_required") return reauth();
  return { status: f.status, data: data as T };
}
