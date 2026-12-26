# The container image from the source in this folder. Docker is all it needs:
#
#   docker build -t spoondrive .
#
# The release image is made by .github/Dockerfile instead. The last stages of the two are the same.

# Go makes the program of another processor too, so this runs on that of the machine that builds.
FROM --platform=$BUILDPLATFORM golang:1.26.12-bookworm@sha256:d82c8c8dab5c865232fec0667bc1d1e7796800739ec1cac0c9ba88dd744adeb0 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY cmd/ cmd/
COPY internal/ internal/
# What `spoondrive version` says. The history is not in the build context, so Go cannot tell.
ARG VERSION=dev
ARG TARGETOS TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH \
    go build -trimpath -ldflags "-s -w -X github.com/kanggu12/spoondrive/internal/version.Version=$VERSION" \
    -o /out/spoondrive ./cmd/spoondrive

# No shell and no package manager: the program, CA certificates and time zones. It runs as root,
# because nobody else may mount, and with two rights and no other: that one, and to write into a folder
# of the host that belongs to somebody else:
#
#   docker run -d --name spoondrive --restart unless-stopped \
#     --device /dev/fuse --cap-drop ALL --cap-add SYS_ADMIN --cap-add DAC_OVERRIDE \
#     --security-opt apparmor=unconfined \
#     -v spoondrive:/data -v /srv/spoondrive:/mnt:rshared ghcr.io/kanggu12/spoondrive
#   docker exec -it spoondrive spoondrive login
#   docker exec spoondrive spoondrive on finance/documents
#   ls /srv/spoondrive/SharePoint
FROM gcr.io/distroless/static-debian13:latest@sha256:4c2cd1dee442c9a99924a378c7c126fac8fef14771579ef567c3f2bdd7a5122a
COPY --from=build /out/spoondrive /usr/local/bin/spoondrive
# Where those of the packages of the image are, for who looks through its files.
COPY LICENSE docs/THIRD_PARTY_NOTICES.md /usr/share/doc/spoondrive/
# The settings, the sign-in and the copies are all in one volume. The libraries appear in a folder
# below /mnt and not on it: what is left there by a container that was killed would otherwise keep
# Docker and Kubernetes from starting the next one.
ENV HOME=/ LANG=C.UTF-8 XDG_CONFIG_HOME=/data XDG_STATE_HOME=/data XDG_CACHE_HOME=/data SPOONDRIVE_FOLDER=/mnt/SharePoint
VOLUME ["/data"]
HEALTHCHECK --interval=30s --timeout=12s --start-period=30s --start-interval=2s CMD ["/usr/local/bin/spoondrive", "status", "--ready"]
ENTRYPOINT ["/usr/local/bin/spoondrive"]
# Others are all who are not root in this container, such as the people of the host.
CMD ["run", "--others"]
