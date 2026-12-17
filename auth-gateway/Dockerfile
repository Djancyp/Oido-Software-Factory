FROM golang:1.27-alpine AS base
WORKDIR /app
COPY go.mod go.sum* ./
RUN go mod download

# ── Dev: hot reload with air ─────────────────────────────────────
FROM base AS dev
RUN go install github.com/air-verse/air@latest
COPY . .
CMD ["air", "-c", ".air.toml"]

# ── Build ────────────────────────────────────────────────────────
FROM base AS builder
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /bin/server ./cmd/auth-gateway

# ── Production ───────────────────────────────────────────────────
FROM gcr.io/distroless/static-debian12 AS production
COPY --from=builder /bin/server /server
EXPOSE 8080
ENTRYPOINT ["/server"]
