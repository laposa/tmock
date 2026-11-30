# syntax=docker/dockerfile:1
#
# Production image of the Go app (spec §13.2), on Docker Hardened Images (dhi.io).
# Build from the repository root:
#
#   docker login dhi.io      # once; a Docker Hub account
#   docker build -f app-go/Dockerfile -t tmock-go .
#
# What goes into the build context is decided by Dockerfile.dockerignore next to this
# file (an allowlist), not by a .dockerignore at the root, so the legacy build is
# unaffected and nothing else in the repository (database dumps, .env) is sent.
#
# Both base images are pinned by digest. To update them, look up the new digests with
#   docker buildx imagetools inspect dhi.io/golang:<version>-debian13-dev
#   docker buildx imagetools inspect dhi.io/static:<version>-debian13
# and change tag and digest together.

# ── Build: the dev variant has the Go toolchain; it runs as root and is never shipped.
FROM dhi.io/golang:1.27.4-debian13-dev@sha256:9a8a57d2e4e8b8539d502f819a8fd9d2827b2fe9da344b0d9a10ecff708165cf AS build

WORKDIR /src
# Dependencies first, in a layer of their own, checked against go.sum.
COPY app-go/go.mod app-go/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

COPY app-go/ ./
# A static binary (no cgo), reproducible: no local paths, no VCS stamp (.git is not in
# the context), no build id. The tests run in CI, not here.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -buildvcs=false \
      -ldflags="-s -w -buildid=" -o /out/tmock ./cmd/tmock

# ── Runtime: no shell, no package manager; CA certificates and tzdata included.
FROM dhi.io/static:20250419-debian13@sha256:a8b4393a4c9022a9cd165ccb713bb5bb9cd6c847e5e93015c9b37c82cd6ef83c

# Owned by root and not writable, so the process (nonroot) cannot replace itself.
COPY --from=build --chown=0:0 --chmod=0555 /out/tmock /usr/local/bin/tmock

# The image's own user, stated so that it cannot silently change: nonroot, UID 65532.
USER 65532:65532
EXPOSE 3000
ENTRYPOINT ["/usr/local/bin/tmock"]
CMD ["serve"]
