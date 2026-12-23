FROM golang:1.27-alpine AS build

WORKDIR /src

COPY services/api/go.mod services/api/go.sum ./
RUN go mod download

COPY services/api/ ./

ARG BUILD_VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags "-s -w -X main.buildVersion=${BUILD_VERSION}" \
    -o /out/api ./cmd/api && \
    CGO_ENABLED=0 GOOS=linux go build -ldflags "-s -w" -o /out/hermesctl ./cmd/hermesctl

FROM alpine:3.21

RUN adduser -D -u 10001 hermes && apk add --no-cache ca-certificates tzdata su-exec

WORKDIR /app

COPY --from=build /out/api /app/api
COPY --from=build /out/hermesctl /app/hermesctl
COPY db/migrations /app/db/migrations
COPY services/api/entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh

ENV HERMES_MIGRATIONS_DIR=/app/db/migrations
ENV TZ=UTC

EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=10s --retries=3 \
    CMD wget -qO- http://127.0.0.1:${PORT:-8080}/healthz || exit 1

ENTRYPOINT ["/app/entrypoint.sh", "/app/api"]
