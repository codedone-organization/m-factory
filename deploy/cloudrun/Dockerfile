# Official lean M-Factory control-plane image for Google Cloud Run and
# external-runner container deployments.
#
# Distinct from deploy/kubernetes/control-plane.Dockerfile (which bundles
# kubectl and procps for in-cluster Kubernetes runners), this image contains
# only ca-certificates and /usr/local/bin/m-factory. M-Factory talks to Gitea over
# its REST API, so no code-host CLI is needed.

FROM --platform=$BUILDPLATFORM golang:1.26.6-bookworm AS build
ARG TARGETARCH
ARG VERSION=development

SHELL ["/bin/bash", "-o", "pipefail", "-c"]

WORKDIR /src
# The module files first, so the dependency download stays cached while the
# code changes. go.work lists e2e, so its go.mod comes too.
COPY go.work go.work.sum* ./
COPY shared/go.mod shared/go.sum shared/
# The go.mod replace of ../testkit needs this go.mod before go mod download;
# testkit uses only the standard library, so it has no go.sum.
COPY testkit/go.mod testkit/
COPY controlplane/go.mod controlplane/go.sum controlplane/
COPY runner/go.mod runner/go.sum runner/
COPY e2e/go.mod e2e/go.sum e2e/
# go.work lists it, so its go.mod and go.sum come too.
COPY bdd/go.mod bdd/go.sum bdd/
RUN for module in shared controlplane runner; do (cd "$module" && GOWORK=off go mod download); done
COPY . .
RUN mkdir -p /out \
    && CGO_ENABLED=0 GOOS=linux GOARCH="${TARGETARCH}" \
       go build -trimpath -ldflags="-X main.version=${VERSION}" -o /out/m-factory ./controlplane

FROM debian:bookworm-slim
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && groupadd --gid 1000 m-factory \
    && useradd --uid 1000 --gid 1000 --no-create-home --shell /usr/sbin/nologin m-factory \
    && install -d -o root -g root -m 0755 /srv/m-factory

COPY --from=build /out/m-factory /usr/local/bin/m-factory

ENV HOME=/tmp/m-factory-home \
    GIT_TERMINAL_PROMPT=0

USER 1000:1000
WORKDIR /srv/m-factory
EXPOSE 8080
# Cloud Run ignores HEALTHCHECK (it probes the port it routes to); this one
# serves the image when it runs under Docker.
# The health check asks GET /readyz (the process is up and its database
# answers) through the binary, found from server.listen in config.yaml.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 CMD ["m-factory", "healthcheck", "--config=/srv/m-factory/config.yaml"]

ENTRYPOINT ["m-factory"]
CMD ["start", "--config=/srv/m-factory/config.yaml"]
