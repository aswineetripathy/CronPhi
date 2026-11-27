# syntax=docker/dockerfile:1
FROM node:22 AS web
WORKDIR /web
COPY web/package.json web/package-lock.json ./
RUN npm ci
COPY web/ ./
RUN npm run build

FROM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server && \
    CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/gamesvc ./cmd/gamesvc

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /server
# The game server (Play Game While You Wait): run the same image with --entrypoint /gamesvc.
# The game client is included when scripts/build-games.sh ran before docker build.
COPY --from=build /out/gamesvc /gamesvc
COPY --from=web /web/dist /web
ENV WEB_DIR=/web
EXPOSE 8080 9090
USER nonroot:nonroot
ENTRYPOINT ["/server"]
CMD ["serve"]
