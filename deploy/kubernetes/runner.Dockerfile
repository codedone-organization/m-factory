FROM --platform=$BUILDPLATFORM golang:1.26.6-bookworm AS build
ARG TARGETARCH
ARG VERSION=development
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
RUN CGO_ENABLED=0 GOOS=linux GOARCH=${TARGETARCH} go build -trimpath -ldflags="-X main.version=${VERSION}" -o /m-runner ./runner

FROM golang:1.26.6-bookworm AS target-toolchain

FROM node:22.22.2-bookworm-slim
ARG TARGETARCH
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates git curl python3 build-essential procps && rm -rf /var/lib/apt/lists/*
ARG CODEX_VERSION=0.157.1
RUN npm install -g "@openai/codex@${CODEX_VERSION}"
ARG CLAUDE_CODE_VERSION=2.1.319
RUN npm install -g "@anthropic-ai/claude-code@${CLAUDE_CODE_VERSION}"
COPY --from=target-toolchain /usr/local/go /usr/local/go
RUN test "$(/usr/local/go/bin/go env GOHOSTARCH)" = "${TARGETARCH}" \
    && ln -s /usr/local/go/bin/go /usr/local/bin/go \
    && ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt
RUN command -v ps >/dev/null && ps axeww -o pid=,command= >/dev/null
COPY --from=build /m-runner /usr/local/bin/m-runner
ENV PATH="/usr/local/go/bin:${PATH}" HOME=/home/agent CODEX_HOME=/home/agent/.codex GIT_TERMINAL_PROMPT=0
USER 1000:1000
RUN /bin/bash -lc 'test "$(command -v go)" = /usr/local/bin/go && command -v gofmt >/dev/null && go version'
WORKDIR /source
ENTRYPOINT ["m-runner"]
CMD ["sandbox", "run"]
