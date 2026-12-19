import { cookies } from "next/headers";

// Server-only helpers. The storefront calls services on the Docker network,
// forwarding the browser's session cookie to the gateway.

async function sid() {
  return (await cookies()).get("sid")?.value;
}

async function gateway(path, { method = "GET", body } = {}) {
  const s = await sid();
  if (!s) return null;
  return fetch(`${process.env.API_URL}${path}`, {
    method,
    headers: { cookie: `sid=${s}`, ...(body && { "content-type": "application/json" }) },
    body: body && JSON.stringify(body),
    cache: "no-store",
  });
}

// Current user from the gateway, or null.
export async function getMe() {
  const res = await gateway("/me");
  if (!res || res.status === 401) return null;
  if (!res.ok) throw new Error(`GET /me: ${res.status}`);
  return res.json();
}

// User settings ({ theme }), or null when signed out.
export async function getSettings() {
  const res = await gateway("/me/settings");
  if (!res || res.status === 401) return null;
  if (!res.ok) throw new Error(`GET /me/settings: ${res.status}`);
  return res.json();
}

// Returns the HTTP status (401 when signed out).
export async function updateSettings(patch) {
  const res = await gateway("/me/settings", { method: "PATCH", body: patch });
  if (!res) return 401;
  if (res.status >= 500) throw new Error(`PATCH /me/settings: ${res.status}`);
  return res.status;
}

// GitHub installations + granted repos, [] when none, or null when the
// gateway has repo access disabled (no GitHub App configured).
export async function getInstallations() {
  const res = await gateway("/me/installations");
  if (!res || res.status === 404) return null;
  if (!res.ok) throw new Error(`GET /me/installations: ${res.status}`);
  return res.json();
}

// Calls the factory service directly (not via Traefik), so it does what
// Traefik's forwardAuth would: verify the session at the gateway, then pass
// the verified user id. Returns { status, data }; throws on 5xx.
export async function factory(path, { method = "GET", body } = {}) {
  const res = await gateway("/auth/verify");
  const uid = res?.status === 204 && res.headers.get("x-user-id");
  if (!uid) return { status: 401, data: null };
  const f = await fetch(`${process.env.FACTORY_URL}${path}`, {
    method,
    headers: { "x-user-id": uid, ...(body && { "content-type": "application/json" }) },
    body: body && JSON.stringify(body),
    cache: "no-store",
  });
  if (f.status >= 500) throw new Error(`${method} ${path}: ${f.status}`);
  const json = f.headers.get("content-type")?.includes("application/json");
  return { status: f.status, data: json ? await f.json() : (await f.text()).trim() };
}
