FROM --platform=$BUILDPLATFORM golang:1.26.6-bookworm AS build
ARG TARGETARCH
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
ARG VERSION=development
# The Kubernetes runner daemon runs on this image too: it needs m-runner and kubectl.
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-X main.version=${VERSION}" -o /m-factory ./controlplane \
    && CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-X main.version=${VERSION}" -o /m-runner ./runner

FROM debian:bookworm-slim
ARG TARGETARCH
ARG KUBECTL_VERSION=v1.36.4
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl git python3 procps \
    && rm -rf /var/lib/apt/lists/* \
    && curl -fsSLo /usr/local/bin/kubectl "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl" \
    && curl -fsSLo /tmp/kubectl.sha256 "https://dl.k8s.io/release/${KUBECTL_VERSION}/bin/linux/${TARGETARCH}/kubectl.sha256" \
    && echo "$(cat /tmp/kubectl.sha256)  /usr/local/bin/kubectl" | sha256sum --check \
    && chmod 0755 /usr/local/bin/kubectl && rm /tmp/kubectl.sha256
RUN command -v ps >/dev/null && ps axeww -o pid=,command= >/dev/null
COPY --from=build /m-factory /usr/local/bin/m-factory
COPY --from=build /m-runner /usr/local/bin/m-runner
ENV HOME=/var/lib/m-factory/home GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /var/lib/m-factory
# Kubernetes ignores HEALTHCHECK and uses the probes in control-plane/resources.yaml;
# this one serves the image when it runs under Docker.
# The health check asks GET /readyz (the process is up and its database
# answers) through the binary, found from server.listen in config.yaml.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 CMD ["m-factory", "healthcheck", "--config=/var/lib/m-factory/config.yaml"]
ENTRYPOINT ["m-factory"]
CMD ["start", "--config=/var/lib/m-factory/config.yaml"]
