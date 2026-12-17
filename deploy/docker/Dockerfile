FROM golang:1.23-bookworm AS build

WORKDIR /src
COPY go.mod go.sum* ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/xfetch-social ./cmd/xfetch-social

FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive
RUN apt-get update && apt-get install -y --no-install-recommends \
    chromium \
    xvfb \
    xauth \
    curl \
    ca-certificates \
    fonts-wqy-zenhei \
    tini \
    && rm -rf /var/lib/apt/lists/*

RUN useradd --create-home --home-dir /home/app --shell /usr/sbin/nologin app
WORKDIR /app
COPY --from=build /out/xfetch-social /app/xfetch-social
COPY deploy/docker/entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/xfetch-social /app/entrypoint.sh \
    && chown -R app:app /app

USER app
ENV XFECTH_CHROMIUM_PATH=/usr/bin/chromium
ENV XFECTH_BIND_ADDR=:8080
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/app/entrypoint.sh"]
