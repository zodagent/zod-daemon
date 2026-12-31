# The Zod daemon in a container, for a server or a deployment.
#   docker build -t zod-daemon .
#   docker run -d --name zod-daemon -p 127.0.0.1:8785:8785 -e ZOD_DAEMON_TOKEN="$(openssl rand -hex 24)" -v zod-daemon:/data zod-daemon
# The build runs on the build machine's own architecture and cross-compiles (Go needs no emulation), so a multi-architecture build is fast.
FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS build
ARG TARGETOS
ARG TARGETARCH
ARG VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY sdk ./sdk
COPY modelpack ./modelpack
# the hub and the observer are packages of the same module: the build needs them (hub also embeds texts/texts.json)
COPY hub ./hub
COPY observe ./observe
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.Version=$VERSION" -o /out/zod-daemon .

FROM alpine:3.20
# libgcc and libstdc++ are what the musl build of Bun (the routines runtime) needs
RUN apk add --no-cache libgcc libstdc++ && adduser -D -u 10001 zod && mkdir /data && chown zod /data
COPY --from=build /out/zod-daemon /usr/local/bin/zod-daemon
USER zod
# inside a container it must listen on all addresses; publish the port on the host's loopback or behind a TLS proxy
ENV ZOD_DAEMON_DIR=/data ZOD_DAEMON_HOST=0.0.0.0 ZOD_DAEMON_PORT=8785
VOLUME /data
EXPOSE 8785
HEALTHCHECK --interval=30s --timeout=5s --start-period=5s CMD ["zod-daemon", "status", "--check"]
ENTRYPOINT ["zod-daemon"]
CMD ["serve"]
