# M-Factory runner (m-runner start) with the agents' CLIs. It runs in its own
# container, apart from the control plane (deploy/docker/control-plane.Dockerfile),
# so the merge token stays out of reach of agent steps. Build from the
# repository root:
#
#   docker build -f deploy/docker/runner.Dockerfile -t m-factory-runner:local .
#
# Arguments run m-runner: `docker run m-factory-runner:local check`.
ARG NODE_IMAGE=node:22.22.2-bookworm-slim
FROM --platform=$BUILDPLATFORM golang:1.26.6-bookworm AS build
ARG TARGETARCH
ARG VERSION=development
WORKDIR /src
# The module files first, so the dependency download stays cached while the
# code changes. go.work lists controlplane and e2e, so their go.mod files come too.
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
RUN for module in shared runner; do (cd "$module" && GOWORK=off go mod download); done
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-X main.version=${VERSION}" -o /m-runner ./runner

FROM ${NODE_IMAGE}
# git for checkouts, python3 with venv for factory scripts and Python tests,
# procps because runners read process lists.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git curl python3 python3-venv python3-pip procps \
    && rm -rf /var/lib/apt/lists/*
ARG CODEX_VERSION=0.175.0
ARG CLAUDE_CODE_VERSION=2.1.319
RUN npm install -g "@openai/codex@${CODEX_VERSION}" "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
    && npm cache clean --force
COPY --from=build /m-runner /usr/local/bin/
RUN mkdir -p /var/lib/m-factory /home/agent && chown -R 1000:1000 /var/lib/m-factory /home/agent
ENV HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /var/lib/m-factory
ENTRYPOINT ["m-runner"]
CMD ["start"]
