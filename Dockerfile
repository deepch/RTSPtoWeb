# syntax=docker/dockerfile:1
# Source: github.com/deepch/RTSPtoWebRTC Dockerfile @ 46e6452
# Adapted for RTSPtoWeb:
# - cross-compiles on the build platform for linux/386, amd64, arm/v6, arm/v7
#   and arm64 (the sample builds one platform only);
# - distroless static has no linux/386 and linux/arm/v6 images, so those two
#   get a scratch image holding what distroless static holds: CA certificates,
#   tzdata, /etc/passwd and /etc/group with root and nonroot, /tmp;
# - config stays at /config/config.json as in the master image; web/ is not
#   copied (it is embedded with go:embed), and save/ (MP4 recordings) is a volume.

ARG TARGETARCH
ARG TARGETVARIANT

FROM --platform=$BUILDPLATFORM golang:1.27 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG TARGETOS TARGETARCH TARGETVARIANT
RUN if [ "$TARGETARCH" = arm ]; then export GOARM="${TARGETVARIANT#v}"; fi; \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w" -o /rtsptoweb .
# Root file system of the scratch image for platforms without distroless.
RUN test -d /usr/share/zoneinfo || { apt-get update && apt-get install -y --no-install-recommends tzdata; } \
    && mkdir -p /rootfs/etc/ssl/certs /rootfs/usr/share /rootfs/tmp /rootfs/home/nonroot /rootfs/root \
    && cp /etc/ssl/certs/ca-certificates.crt /rootfs/etc/ssl/certs/ \
    && cp -r /usr/share/zoneinfo /rootfs/usr/share/ \
    && printf 'root:x:0:0:root:/root:/sbin/nologin\nnobody:x:65534:65534:nobody:/nonexistent:/sbin/nologin\nnonroot:x:65532:65532:nonroot:/home/nonroot:/sbin/nologin\n' > /rootfs/etc/passwd \
    && printf 'root:x:0:\nnobody:x:65534:\nnonroot:x:65532:\n' > /rootfs/etc/group \
    && chown 65532:65532 /rootfs/home/nonroot \
    && chmod 700 /rootfs/root /rootfs/home/nonroot \
    && chmod 1777 /rootfs/tmp

FROM gcr.io/distroless/static-debian12 AS base-distroless

FROM scratch AS base-scratch
COPY --from=build /rootfs/ /

# One base per platform; BuildKit pulls only the one the target needs.
FROM base-distroless AS base-amd64
FROM base-distroless AS base-arm64
FROM base-distroless AS base-arm64v8
FROM base-distroless AS base-armv7
FROM base-scratch AS base-386
FROM base-scratch AS base-armv6

FROM base-${TARGETARCH}${TARGETVARIANT}
WORKDIR /app
COPY --from=build /rtsptoweb /app/rtsptoweb
COPY config.json /config/config.json
# MP4 recordings are written to save/ under the working directory.
VOLUME /app/save
# webrtc_port has no default (0, off) in RTSPtoWebRTC @ 46e6452 or in config.json,
# so only HTTP is exposed; publish webrtc_port with -p N:N/udp -p N:N/tcp.
EXPOSE 8083
ENTRYPOINT ["/app/rtsptoweb"]
CMD ["-config", "/config/config.json"]
