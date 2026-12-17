FROM node:24-alpine AS base
WORKDIR /app
COPY package*.json ./
RUN npm ci

# ── Dev ──────────────────────────────────────────────────────────
FROM base AS dev
COPY . .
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
