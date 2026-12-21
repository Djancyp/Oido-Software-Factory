// Browsers never get here: Traefik sends /api to the auth-gateway. Next does:
// when a server action redirects to /api/auth/github (lib/auth.ts), it first
// fetches that path from this app. Its 404 page would then be rendered in
// place; an empty non-RSC response makes the browser navigate for real.
export function GET() {
  return new Response(null, { status: 204 });
}
