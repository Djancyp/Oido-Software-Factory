import assert from "node:assert/strict";
import { registerHooks } from "node:module";
import { test } from "node:test";

// auth.ts runs inside Next; stand in for the two modules it needs from there.
let referer: string | null = null;
Object.assign(globalThis, { testReferer: () => referer });
const stubs: Record<string, string> = {
  "next/headers": `
    export const cookies = async () => ({ get: () => ({ value: "s1" }) });
    export const headers = async () => ({ get: () => globalThis.testReferer() });`,
  "next/navigation": `
    export const redirect = (url) => { throw Object.assign(new Error("redirect"), { url }); };`,
};
registerHooks({
  resolve: (specifier, context, next) =>
    stubs[specifier]
      ? { url: `data:text/javascript,${encodeURIComponent(stubs[specifier])}`, shortCircuit: true }
      : next(specifier, context),
});
process.env.API_URL = "http://gateway";
process.env.FACTORY_URL = "http://factory";
const { factory } = await import("./auth.ts");

let sent: Headers;
function serve(reply: Response) {
  globalThis.fetch = async (input, init) => {
    if (String(input) === "http://gateway/auth/verify") {
      return new Response(null, { status: 204, headers: { "x-user-id": "u1", "x-login-age": "42" } });
    }
    sent = new Headers(init?.headers);
    return reply;
  };
}

test("factory passes the verified user id and login age", async () => {
  serve(Response.json({ ok: true }));
  assert.deepEqual(await factory("/projects"), { status: 200, data: { ok: true } });
  assert.equal(sent.get("x-user-id"), "u1");
  assert.equal(sent.get("x-login-age"), "42");
});

test("reauth_required redirects to login and back to the current page", async () => {
  for (const [from, next] of [
    ["https://oido.localhost/factory/projects/p1/board?task=OSF-1&x=2", "/factory/projects/p1/board?task=OSF-1&x=2"],
    [null, "/factory"],
    ["junk", "/factory"],
  ] as const) {
    referer = from;
    serve(new Response("reauth_required\n", { status: 403 }));
    await assert.rejects(factory("/projects/p1/repos/1", { method: "PUT" }), {
      url: `/api/auth/github?next=${encodeURIComponent(next)}`,
    });
  }
});

test("other 403s come back to the caller", async () => {
  serve(new Response("cross-origin request detected\n", { status: 403 }));
  assert.deepEqual(await factory("/projects", { method: "POST" }), { status: 403, data: "cross-origin request detected" });
});
