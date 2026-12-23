# Worker do Hermes: executa as filas de ingestão (leitura, OCR, validação) e de relatórios.
# Contexto de build: raiz do repositório, como o Dockerfile da API (services/api/Dockerfile).
#   docker build -f infra/docker/worker.Dockerfile -t hermes-worker .
FROM golang:1.27-bookworm AS build

WORKDIR /src

COPY services/api/go.mod services/api/go.sum ./
RUN go mod download

COPY services/api/ ./

ARG BUILD_VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags "-s -w -X main.buildVersion=${BUILD_VERSION}" \
    -o /out/worker ./cmd/worker

# Base Debian: o Tesseract empacotado para Alpine teve qualidade de reconhecimento pior nas medições do OCR.
FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates tzdata curl \
        tesseract-ocr tesseract-ocr-por poppler-utils util-linux \
    && rm -rf /var/lib/apt/lists/* \
    && useradd --uid 10001 --create-home hermes

WORKDIR /app

COPY --from=build /out/worker /app/worker
# As migrações entram só para o /readyz comparar a versão aplicada com a esperada; o worker não migra.
COPY db/migrations /app/db/migrations
COPY infra/docker/worker-entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/entrypoint.sh

ENV HERMES_MIGRATIONS_DIR=/app/db/migrations
ENV TZ=UTC

# Saúde (/healthz, /readyz) e métricas (/metrics); sem domínio público.
EXPOSE 8090

ENTRYPOINT ["/app/entrypoint.sh", "/app/worker"]
