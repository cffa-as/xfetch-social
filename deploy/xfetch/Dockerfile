FROM golang:1.23-bookworm AS build

WORKDIR /src
ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/xfetch-social ./cmd/xfetch-social

FROM debian:bookworm-slim

ENV DEBIAN_FRONTEND=noninteractive
ARG APT_MIRROR=deb.debian.org
RUN sed -i "s#deb.debian.org#${APT_MIRROR}#g" /etc/apt/sources.list.d/debian.sources \
    && apt-get update && apt-get install -y --no-install-recommends \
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
COPY deploy/xfetch/entrypoint.sh /app/entrypoint.sh
RUN chmod +x /app/xfetch-social /app/entrypoint.sh \
    && chown -R app:app /app

USER app
EXPOSE 8080

HEALTHCHECK --interval=30s --timeout=5s --start-period=15s --retries=3 \
    CMD curl -fsS http://127.0.0.1:8080/healthz || exit 1

ENTRYPOINT ["/usr/bin/tini", "--", "/app/entrypoint.sh"]
