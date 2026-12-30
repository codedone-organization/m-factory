# M-Factory control plane: web UI + m-factory, built from source. The runner
# has its own image, runner.Dockerfile, and runs in its own container.
#
#   docker build -t m-factory .
#
# The state directory /var/lib/m-factory holds config.yaml, factory/ and
# .m-factory/ (SQLite, tokens), so keep it on a volume. On the first start an
# empty directory is filled by `m-factory init`:
#
#   docker run -d --name m-factory \
#     -p 127.0.0.1:7331:7331 \
#     -v m-factory-data:/var/lib/m-factory \
#     -e M_FACTORY_GITEA_URL=https://gitea.example.com \
#     -e M_FACTORY_HANDLE=m-factory-bot \
#     -e M_FACTORY_REPO=acme/app \
#     -e GITEA_TOKEN=<token of the merge account> \
#     m-factory
#   docker exec m-factory m-factory token create "$USER"   # operator token, shown once
#
# The agent CLIs are here for the AI page, which runs them in the control plane.
#
# Port 7331 is published on the loopback interface only: the control plane
# serves the UI and API without TLS (see SECURITY.md before exposing it).
ARG NODE_IMAGE=node:22.22.2-bookworm-slim

# --- Web UI (embedded into the binary) ---
FROM ${NODE_IMAGE} AS web
WORKDIR /web
COPY controlplane/web/package.json controlplane/web/package-lock.json ./
RUN npm ci
COPY controlplane/web ./
RUN npm run build

# --- Go binary ---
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
COPY --from=web /web/dist controlplane/web/dist
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath \
    -ldflags="-X main.version=${VERSION}" -o /m-factory ./controlplane

# --- Runtime ---
FROM ${NODE_IMAGE}
# git for the AI page's checkouts, python3 for factory scripts.
RUN apt-get update \
    && apt-get install -y --no-install-recommends ca-certificates git curl python3 \
    && rm -rf /var/lib/apt/lists/*
ARG CODEX_VERSION=0.175.0
ARG CLAUDE_CODE_VERSION=2.1.319
RUN npm install -g "@openai/codex@${CODEX_VERSION}" "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}" \
    && npm cache clean --force
COPY --from=build /m-factory /usr/local/bin/
COPY deploy/docker/entrypoint.sh /usr/local/bin/m-factory-entrypoint
RUN chmod 0755 /usr/local/bin/m-factory-entrypoint \
    && mkdir -p /var/lib/m-factory /home/agent \
    && chown -R 1000:1000 /var/lib/m-factory /home/agent
ENV HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0
USER 1000:1000
WORKDIR /var/lib/m-factory
VOLUME /var/lib/m-factory
EXPOSE 7331
# The health check asks GET /readyz (the process is up and its database
# answers) through the binary, found from server.listen in config.yaml.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --retries=3 CMD ["m-factory", "healthcheck"]
ENTRYPOINT ["m-factory-entrypoint"]
CMD ["start"]
