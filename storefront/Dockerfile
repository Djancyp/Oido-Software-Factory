FROM node:24-alpine AS base
WORKDIR /app
COPY package*.json ./
RUN npm ci

# ── Dev ──────────────────────────────────────────────────────────
FROM base AS dev
# Run as the image's `node` user (uid 1000, the usual host uid, so the
# ./storefront:/app bind mount stays writable). /app is chowned so the
# anonymous volumes /app/node_modules and /app/.next are created node-owned;
# volumes created by an older root image keep root ownership: recreate them
# with `docker compose -f docker-compose.dev.yml rm -sfv storefront`.
RUN mkdir -p /app/.next && chown -R node:node /app
COPY --chown=node:node . .
USER node
CMD ["npm", "run", "dev"]

# ── Build ────────────────────────────────────────────────────────
FROM base AS builder
COPY . .
RUN npm run build

# ── Production ───────────────────────────────────────────────────
FROM node:24-alpine AS production
WORKDIR /app
ENV NODE_ENV=production
RUN addgroup --system --gid 1001 nodejs && adduser --system --uid 1001 nextjs
COPY --from=builder --chown=nextjs:nodejs /app/.next/standalone ./
COPY --from=builder --chown=nextjs:nodejs /app/.next/static ./.next/static
USER nextjs
EXPOSE 3000
CMD ["node", "server.js"]
