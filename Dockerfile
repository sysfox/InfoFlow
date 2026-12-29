# syntax=docker/dockerfile:1

# Root all-in-one Dockerfile for zero-config Railway & container auto-detection.
# Builds the embedded React SPA + Go API single binary with Railway volume support.
ARG BUILD_EMBED_UI=1

FROM --platform=$BUILDPLATFORM node:24-alpine AS frontend-builder
ARG BUILD_EMBED_UI
WORKDIR /src/frontend
RUN corepack enable && corepack prepare pnpm@11.10.0 --activate
COPY frontend/package.json frontend/pnpm-lock.yaml* ./
RUN if [ "$BUILD_EMBED_UI" = "1" ]; then pnpm install --frozen-lockfile || pnpm install; fi
COPY frontend/ ./
RUN if [ "$BUILD_EMBED_UI" = "1" ]; then pnpm build; else mkdir -p dist; fi

FROM golang:1.26-alpine AS backend-builder
ARG BUILD_EMBED_UI
ARG TARGETOS=linux
ARG TARGETARCH=amd64
WORKDIR /src/backend
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ ./
COPY --from=frontend-builder /src/frontend/dist ./internal/webui/dist
RUN if [ "$BUILD_EMBED_UI" = "1" ]; then \
      CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -tags embed_ui -trimpath -ldflags="-s -w" -o /out/infoflow ./cmd/infoflow; \
    else \
      CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/infoflow ./cmd/infoflow; \
    fi

FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata su-exec \
    && adduser -D -H -u 10001 infoflow
WORKDIR /app
COPY --from=backend-builder /out/infoflow /app/infoflow
COPY deploy/entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh \
    && mkdir -p /app/data/uploads /app/data/backups /app/data/reports /app/data/agent-releases \
    && chown -R infoflow:infoflow /app

ENV INFOFLOW_SERVE_UI=true \
    INFOFLOW_AUTO_MIGRATE=true \
    INFOFLOW_UPLOAD_DIR=/app/data/uploads \
    INFOFLOW_BACKUP_DIR=/app/data/backups \
    INFOFLOW_REPORT_DIR=/app/data/reports \
    INFOFLOW_AGENT_RELEASES_DIR=/app/data/agent-releases

EXPOSE 8080
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
  CMD wget -qO- "http://127.0.0.1:${PORT:-8080}/healthz" || exit 1
ENTRYPOINT ["/app/entrypoint.sh"]
