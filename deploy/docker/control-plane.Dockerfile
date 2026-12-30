# M-Factory control plane (m-factory start). The runner has its own image,
# deploy/docker/runner.Dockerfile, and runs in its own container. Build from the
# repository root:
#
#   docker build -f deploy/docker/control-plane.Dockerfile -t m-factory:local .
#
# Arguments run m-factory, as in `docker run m-factory:local start`.
#
# See DEPLOY.md in the ai-factory instance for a compose file that runs it with
# Gitea.
ARG NODE_IMAGE=node:22.22.2-bookworm-slim
FROM --platform=$BUILDPLATFORM golang:1.26.6-bookworm AS build
ARG TARGETARCH
ARG VERSION=development
WORKDIR /src
# The module files first, so the dependency download stays cached while the
# code changes. go.work lists runner and e2e, so their go.mod files come too.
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
RUN for module in shared controlplane; do (cd "$module" && GOWORK=off go mod download); done
COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-X main.version=${VERSION}" -o /m-factory ./controlplane

FROM ${NODE_IMAGE}
# git for the AI page's checkouts, python3 for factory scripts.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git curl python3 \
    && rm -rf /var/lib/apt/lists/*
# The agent CLIs are here for the AI page, which runs them in the control plane.
ARG CODEX_VERSION=0.175.0
ARG CLAUDE_CODE_VERSION=2.1.319
RUN npm install -g "@openai/codex@${CODEX_VERSION}" "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
    && npm cache clean --force
COPY --from=build /m-factory /usr/local/bin/
RUN mkdir -p /var/lib/m-factory /home/agent && chown -R 1000:1000 /var/lib/m-factory /home/agent
ENV HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /var/lib/m-factory
EXPOSE 7331
ENTRYPOINT ["m-factory"]
CMD ["--help"]
