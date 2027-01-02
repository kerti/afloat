# syntax=docker/dockerfile:1

# Multi-arch (linux/amd64 + linux/arm64) without QEMU: every stage but the last
# runs on the *build* platform and the Go compiler cross-compiles to the target,
# which CGO_ENABLED=0 allows. The only target-platform stage is the final one,
# and it holds COPY and metadata, no RUN. Modelled on github.com/kerti/uruni's
# Dockerfile. BOOTSTRAP.md section 14.4.

# 1) Build the React PWA -> frontend/dist, and the frontend's licence notices.
# node:26-alpine (Node 26, .nvmrc)
FROM --platform=$BUILDPLATFORM node:26-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33 AS web
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./frontend/
RUN --mount=type=cache,target=/root/.npm cd frontend && npm ci
COPY frontend/ ./frontend/
# The one file outside frontend/ the build imports (src/components/settings).
COPY contract/testdata/currency.json ./contract/testdata/
COPY scripts/third-party-notices.sh ./scripts/
# The header's version label is fixed at build time (vite.config.ts), and the
# build context has no .git to read a tag from: the release's VERSION is it.
ARG VERSION=dev
RUN cd frontend && AFLOAT_VERSION=${VERSION} npm run build \
 && ../scripts/third-party-notices.sh frontend . > /THIRD-PARTY-NOTICES.frontend

# 2) Build the Go binary with the frontend embedded (what `make frontend-build`
#    does), and assemble /licenses.
# golang:1.27.5-alpine (the Go patch the toolchain here is built with)
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS build
WORKDIR /src
COPY backend/go.mod backend/go.sum ./backend/
RUN --mount=type=cache,target=/go/pkg/mod cd backend && go mod download
COPY backend/ ./backend/
COPY --from=web /src/frontend/dist/ ./backend/internal/web/dist/
ARG TARGETOS
ARG TARGETARCH
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    cd backend && CGO_ENABLED=0 GOOS=${TARGETOS} GOARCH=${TARGETARCH} \
    go build -trimpath -ldflags "-s -w" -o /out/afloat ./cmd/afloat
# Licences of what the binary links, for the platform it is built for. After the
# Go build, so editing the script or the frontend's notices does not recompile.
COPY LICENSE NOTICE ./
COPY scripts/third-party-notices.sh ./scripts/
COPY --from=web /THIRD-PARTY-NOTICES.frontend /tmp/
RUN --mount=type=cache,target=/go/pkg/mod mkdir /licenses && cp LICENSE NOTICE /licenses/ \
 && { cat /tmp/THIRD-PARTY-NOTICES.frontend; \
      GOOS=${TARGETOS} GOARCH=${TARGETARCH} CGO_ENABLED=0 scripts/third-party-notices.sh go backend; \
    } > /licenses/THIRD-PARTY-NOTICES

# 3) The data and backup directories, made where a shell exists.
# golang:1.27.5-alpine again (already pulled for stage 2)
FROM --platform=$BUILDPLATFORM golang:1.27.5-alpine@sha256:116c17d8c68fa18fe4d06e6701246279c4640780f2b45d91282fa33b3bc8e3b1 AS data
RUN mkdir -p /stage/data /stage/backups

# 4) Minimal runtime: distroless static, nonroot (uid/gid 65532). The one thing
#    it writes are the SQLite database under /data and the Backups under
#    /backups (AFLOAT_BACKUP_DIR, ADR 0007). Distroless has no shell to mkdir or
#    chown, and a named volume is seeded from the image path with its ownership,
#    so both are made here and COPYed in owned by 65532: without it the volume is
#    root:root and SQLite opens read-only, and every Backup fails to write. They
#    are two volumes on purpose: a Backup in /data would die with the volume it
#    protects.
# gcr.io/distroless/static-debian13:nonroot
FROM gcr.io/distroless/static-debian13:nonroot@sha256:8ce6dd87e9823c5b48dcfb2c8604714ccb351ce59607327bcc4957448da279b5
LABEL org.opencontainers.image.source="https://github.com/kerti/afloat" \
      org.opencontainers.image.licenses="AGPL-3.0"
# What GET /api/health reports. release.yml fills it from the pushed tag; an
# image that says dev makes the upgrade contract unverifiable (BOOTSTRAP.md 14.4).
ARG VERSION=dev
ENV AFLOAT_VERSION=${VERSION}
COPY --from=build /out/afloat /afloat
COPY --from=build /licenses /licenses
COPY --from=data --chown=65532:65532 /stage/data /data
COPY --from=data --chown=65532:65532 /stage/backups /backups
EXPOSE 16730
USER nonroot:nonroot
# No shell and no curl in distroless, so the binary checks itself.
HEALTHCHECK --interval=30s --timeout=3s --start-period=10s --retries=3 \
    CMD ["/afloat", "healthcheck"]
ENTRYPOINT ["/afloat"]
CMD ["serve"]
