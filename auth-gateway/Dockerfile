FROM golang:1.27-alpine AS base
WORKDIR /app
COPY go.mod go.sum* ./
RUN go mod download

# ── Dev: hot reload with air ─────────────────────────────────────
FROM base AS dev
RUN go install github.com/air-verse/air@latest
# Non-root dev user. uid 1000 matches the usual host uid, so the
# ./auth-gateway:/app bind mount (air writes tmp/) stays writable; on a host
# with another uid, build with --build-arg UID=$(id -u) GID=$(id -g).
# Owns GOPATH (/go: module cache, air) so new deps can still be downloaded.
ARG UID=1000
ARG GID=1000
RUN addgroup -g "$GID" app && adduser -D -u "$UID" -G app app \
    && chown -R app:app /go /app
COPY --chown=app:app . .
USER app
CMD ["air", "-c", ".air.toml"]

# ── Build ────────────────────────────────────────────────────────
FROM base AS builder
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -o /bin/server ./cmd/auth-gateway

# ── Production ───────────────────────────────────────────────────
FROM gcr.io/distroless/static-debian12 AS production
COPY --from=builder /bin/server /server
# distroless ships nonroot (uid/gid 65532); the port is unprivileged and the
# binary writes nothing to disk.
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/server"]
