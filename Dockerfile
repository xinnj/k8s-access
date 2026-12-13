# Registry mirrors can be overridden for networks without direct access to
# Docker Hub, GHCR or GCR. Defaults keep the public registries.
ARG DOCKER_MIRROR=docker.io
ARG GHCR_MIRROR=ghcr.io
ARG GCR_MIRROR=gcr.io

FROM ${DOCKER_MIRROR}/library/node:24-alpine AS web
WORKDIR /src
COPY web ./web
RUN mkdir -p /src/internal/portal/static
WORKDIR /src/web
RUN npm ci
RUN npm run build

# Headlamp v0.46.0 is vendored under third_party. Only its frontend is built
# here: the root "npm run build" also builds the Go backend, which this node
# stage does not have, and "npm ci" without --omit=dev pulls the browser test
# tooling (a Chromium download). The frontend keeps its build tools in
# dependencies, so production-only installs are enough. frontend/build is the
# rsbuild output (package.json "frontend:build"), and app/package.json supplies
# the product name.
FROM ${DOCKER_MIRROR}/library/node:24-alpine AS headlamp-web
WORKDIR /src/third_party/headlamp
COPY third_party/headlamp/frontend/package*.json ./frontend/
RUN cd frontend && npm ci --omit=dev
COPY third_party/headlamp ./
RUN cd frontend && npm run build

FROM ${DOCKER_MIRROR}/library/golang:1.26-alpine AS headlamp-build
WORKDIR /src/third_party/headlamp/backend
COPY third_party/headlamp/backend/go.mod third_party/headlamp/backend/go.sum ./
RUN go mod download
COPY third_party/headlamp/backend ./
# Upstream builds ./cmd (the server's main package lives there in v0.46.0).
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/headlamp-server ./cmd
RUN mkdir -p /out/plugins

FROM ${DOCKER_MIRROR}/library/golang:1.26-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/portal/static ./internal/portal/static
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/k8s-access ./cmd/k8s-access
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/k8s-executor ./cmd/k8s-executor
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/k8s-headlamp ./cmd/k8s-headlamp

# kubectl and helm come from the Alpine k8s image; pin the tag so clusters do not drift
# under the assistant. The executor runs the same image with a different command.
FROM ${DOCKER_MIRROR}/alpine/k8s:1.31.4 AS tools

FROM ${GHCR_MIRROR}/erebe/wstunnel:v11.0.0 AS wstunnel

FROM ${GCR_MIRROR}/distroless/base-debian13:nonroot
COPY --from=build /out/k8s-access /usr/local/bin/k8s-access
COPY --from=build /out/k8s-executor /usr/local/bin/k8s-executor
COPY --from=build /out/k8s-headlamp /usr/local/bin/k8s-headlamp
COPY --from=headlamp-build /out/headlamp-server /headlamp/headlamp-server
COPY --from=headlamp-web /src/third_party/headlamp/frontend/build /headlamp/frontend
COPY --from=headlamp-build /out/plugins /headlamp/plugins
# Apache-2.0 attribution for the vendored Headlamp; distroless has no shell, so
# the licenses are copied rather than installed by a package manager.
COPY third_party/headlamp/LICENSE /headlamp/LICENSE
COPY third_party/headlamp/NOTICE /headlamp/NOTICE
COPY --from=tools /usr/bin/kubectl /usr/local/bin/kubectl
COPY --from=tools /usr/bin/helm /usr/local/bin/helm
COPY --from=wstunnel /home/app/wstunnel /usr/local/bin/wstunnel
COPY --from=wstunnel /lib/*-linux-gnu/libgcc_s.so.1 /usr/lib/
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/k8s-access"]
