# syntax=docker/dockerfile:1
# One-container image for a free cloud demo (Render): the main server and the game server run side
# by side, and the Godot games are built here too (their build output isn't in git).
# Production with separate services uses the root Dockerfile instead.

FROM node:22-bookworm AS games
RUN apt-get update && apt-get install -y --no-install-recommends unzip libfontconfig1 && rm -rf /var/lib/apt/lists/*
ARG GODOT_VERSION=4.7.2-stable
RUN base=https://github.com/godotengine/godot/releases/download/${GODOT_VERSION} && \
    mkdir -p /opt/godot /root/.local/share/godot/export_templates/${GODOT_VERSION%-stable}.stable && \
    curl -fsSL -o /tmp/godot.zip "$base/Godot_v${GODOT_VERSION}_linux.x86_64.zip" && \
    unzip -q /tmp/godot.zip -d /opt/godot && \
    curl -fsSL -o /tmp/templates.tpz "$base/Godot_v${GODOT_VERSION}_export_templates.tpz" && \
    unzip -q -j /tmp/templates.tpz 'templates/web_nothreads_*' -d /root/.local/share/godot/export_templates/${GODOT_VERSION%-stable}.stable && \
    rm /tmp/godot.zip /tmp/templates.tpz
WORKDIR /src
COPY games/ games/
COPY scripts/build-games.sh scripts/
RUN mkdir -p web/public && GODOT=/opt/godot/Godot_v${GODOT_VERSION}_linux.x86_64 scripts/build-games.sh

FROM node:22 AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
COPY --from=games /src/web/public/games ./public/games
RUN npm run build

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gamesvc ./cmd/gamesvc

FROM alpine:3.22
RUN apk add --no-cache ca-certificates && adduser -D -H app
COPY --from=build /out/server /out/gamesvc /usr/local/bin/
COPY --from=web /web/dist /web
COPY deploy/start.sh /usr/local/bin/start.sh
ENV WEB_DIR=/web
USER app
EXPOSE 10000
ENTRYPOINT ["/usr/local/bin/start.sh"]
