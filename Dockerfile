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

FROM ${DOCKER_MIRROR}/library/golang:1.26-alpine AS build
RUN apk add --no-cache ca-certificates
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/portal/static ./internal/portal/static
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/k8s-access ./cmd/k8s-access
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/k8s-executor ./cmd/k8s-executor

# kubectl and helm come from the Alpine k8s image; pin the tag so clusters do not drift
# under the assistant. The executor runs the same image with a different command.
FROM ${DOCKER_MIRROR}/alpine/k8s:1.31.4 AS tools

FROM ${GHCR_MIRROR}/erebe/wstunnel:v11.0.0 AS wstunnel

FROM ${GCR_MIRROR}/distroless/base-debian13:nonroot
COPY --from=build /out/k8s-access /usr/local/bin/k8s-access
COPY --from=build /out/k8s-executor /usr/local/bin/k8s-executor
COPY --from=tools /usr/bin/kubectl /usr/local/bin/kubectl
COPY --from=tools /usr/bin/helm /usr/local/bin/helm
COPY --from=wstunnel /home/app/wstunnel /usr/local/bin/wstunnel
COPY --from=wstunnel /lib/*-linux-gnu/libgcc_s.so.1 /usr/lib/
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt

USER 65532:65532
ENTRYPOINT ["/usr/local/bin/k8s-access"]
