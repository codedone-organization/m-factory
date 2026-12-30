# M-Factory

M-Factory is a platform for running AI agents that work on tasks in Gitea and GitHub
repositories. Teams describe the work as pipelines, and the control plane and runners
organize its execution. Jobs can be created through the web interface, API, MCP, or
Gitea issues, while automations can run recurring work. The interface shows job status,
step progress, results, and a link to the pull request.

A factory brings together pipelines, agent roles, prompts, and scripts. Teams can adapt
it to their process by choosing agents and their harnesses and adding checks and human
approval. Runners operate locally or in isolated Docker and Kubernetes environments;
the control plane separately controls the merge decision.

### AI Factory BDD pipeline

The [AI Factory pipeline](controlplane/templates/ai-factory/factory/factory.yaml) is
based on **BDD (Behavior-Driven Development)**: expected behavior is described in
scenarios before implementation, then verified against the completed change. An analyst
prepares requirements and acceptance criteria, an architect defines the separate BDD
module structure, a BDD agent writes scenarios, and a
person reviews them and can approve them or send them back for revision. Approved
scenarios are protected from changes.

**The developer agent cannot see the approved BDD scenarios**: they are stored outside
the workspace and become available during QA. This allows the implementation to be
checked against scenarios the developer did not use when writing the code. The architect
cannot see the scenarios either; both work from the requirements and acceptance criteria.
The developer writes code and unit tests, while a separate QA agent implements and runs
BDD tests. After the full test suite runs, an independent agent reviews the change. The
development cycle repeats if tests fail or there are blocking findings. Once the attempts
are exhausted, the decision is passed to a person. After the change is accepted, the
documentation is updated, a pull request is opened, and merge risk is assessed.

<p align="center">
  <img src="docs/ai-factory-pipeline-en.svg" alt="AI Factory BDD pipeline diagram">
</p>

This is the configurable AI Factory pipeline. The starter `default` pipeline described
below is shorter and does not include BDD stages automatically. See the
[AI Factory pipeline guide](docs/ai-factory-pipeline.md) (in Russian) for details.

## How it works

The **control plane** accepts jobs and queues runs. A **runner** requests work from the
server and executes pipeline steps in order in a shared workspace. The starter
[`default` pipeline](controlplane/templates/factory/factory.yaml) clones the repository,
asks Claude Code to make the change, publishes a pull request if there are new commits,
and assesses risk before merge. Other pipelines can use Codex, Pi, or Antigravity.

<a id="quick-start"></a>
## Quick start

Use a test repository for your first run. The example below uses Gitea, a local runner,
and SQLite. For GitHub, see [account and branch protection setup](docs/github.md).

### 1. Prepare the environment

Install Git and Claude Code (`claude`), then [build M-Factory from source](#development).
In both terminals, check that the `m-factory` and `m-runner` commands are available.

```sh
m-factory --help
m-runner --help
```

Follow the [Gitea guide](docs/gitea.md) to create two accounts, issue a separate token
for each, and protect the main branch. The runner account must be able to create branches
and open pull requests. Deny it permission to push or merge into the protected branch.
Allow only the control plane account to merge into it.

### 2. Create the configuration

Replace the Gitea address, runner username, and repository name with your own values.

```sh
m-factory init "$HOME/m-factory-dev" \
  --gitea-url https://gitea.example.com \
  --handle m-factory-bot --repo acme/app
cd "$HOME/m-factory-dev"
m-factory token create "$USER"
```

Save the displayed **operator token** for signing in to the web interface. It is shown
only once. For communication between the runner and server, `init` has already created a
separate token in `.m-factory/runner.token`. The `.m-factory/` directory also contains
the SQLite database and must remain outside Git.

**For the first run**, change `auto_merge: true` to `auto_merge: false` in the `gitea`
section of `config.yaml`. M-Factory will then leave the pull request open for your review.
If the directory already existed, check the settings manually. The `init` command
preserves existing files.

### 3. Start the server and runner

In the first terminal, save the **merging account** token in the `GITEA_TOKEN`
environment variable. Start the server from the configuration directory.

```sh
m-factory start
```

In the second terminal, set `GITEA_TOKEN` to the **runner account** token and
`ANTHROPIC_API_KEY` to the Claude Code key. Check access and branch protection using
the same address and repository as in the `init` command. After the check succeeds,
start the runner.

```sh
cd "$HOME/m-factory-dev"
m-runner check --gitea-url https://gitea.example.com --repo acme/app &&
  m-runner start
```

Local steps run with the OS user's permissions. Use a dedicated account and keep the
merge token only on the server. [Docker and Kubernetes runners](docs/runners.md) are
available to isolate runs.

#### Linux runner user permissions

Run the local runner as a dedicated unprivileged OS user, for example `m-factory`.
Grant that user:

- Read and execute access to `m-runner`, Git, the configured agent CLI and the
  tools needed to build and test the projects.
- Read access to `runner.yaml`, its configured `token_file`, and any required CA
  certificates. Restrict the runner token file to its owner (`0600`). If systemd
  supplies credentials through an `EnvironmentFile`, that file can remain
  root-readable only; systemd reads it before starting the service.
- Read, write and directory traversal access to its home, the configured
  `data_directory`, and its temporary directory. Restrict private runner directories
  to the runner user (`0700`). The runner needs access to its workspaces, including
  their Git data and BDD files, to run the pipeline.
- Outbound network access to the control plane, code host and model provider, plus
  any package sources needed by the projects.

For example, after creating the `m-factory` user and group, an administrator can
create a private data directory:

```sh
sudo install -d -m 0700 -o m-factory -g m-factory /var/lib/m-factory-runner
```

Set `data_directory` to that path in `runner.yaml`. The example assumes that
`m-factory` is also the primary group.

Do not grant the local runner user root, unrestricted sudo or Docker-socket access. Its code-host
account needs repository read access and permission to create branches and pull
requests; keep merge permission and the merge token separate. For systemd setup,
see [VM deployment](docs/vm-deployment.md).

For AI Factory, an operator can configure a separate developer OS user in the
root-owned `/etc/m-factory/developer-user` file. The runner needs `acl` and a
sudoers rule allowing it to run `/usr/bin/env` **only as that developer user**.
The developer receives an ACL-protected copy without Git or BDD and a limited
control directory. The developer's home must have its own agent installation and
credentials. Keep the runner's home private from that user. Without this optional
configuration, the developer runs with the runner's permissions. This setup does
not restrict network access to the code host.

### 4. Start your first job

Open the [web interface](http://127.0.0.1:7331) and sign in with the operator token.
Under **Settings → Code hosts**, check the connection, and under **Runners**, check that
the runner is connected. Select **Jobs → New job** and specify the repository; the form
fills in the pipeline automatically. You can try this prompt:

> Add a “Running tests” section to the README. Find the command in the CI configuration,
> verify it locally, and list the tools needed to run it.

Click **Create job**, then **Start** (or **Create and start**). On the job page, check
the run's progress and open the pull request link. If the agent did not need to make
changes, read its report on the job page. Completed jobs move from the board to the
**Archive** after one week (controlled by `server.archive_after_days`); the **Archive**
button moves them there immediately.

### 5. Configure the factory with AI (optional)

The **AI** section, visible only to administrators, is a chat with an agent that answers
questions about the factory and, at your request, edits `config.yaml`, `runner.yaml`, and
`factory/`. It has read-only access to repositories. Use **Apply configuration** to apply
changes. By default, the chat uses Codex, then Claude Code if Codex is unavailable, or Pi
otherwise (`ai.harness` in `config.yaml` selects one explicitly); the chosen program must
be installed on the control plane machine. Pi is not sandboxed. Access boundaries are
described in [AI chat](docs/ai-chat.md) and [SECURITY.md](SECURITY.md).

<a id="development"></a>
## Development

Building requires Go 1.26.6 or later, Node.js 22.22.2 or a compatible later version,
npm, Git, and `just`. Run the following commands from the project root.

```sh
just build
export PATH="$PWD/bin:$PATH"
m-factory --help
m-runner --help
```

`just build` builds the web interface, embeds it in `bin/m-factory`, and builds the
`bin/m-runner` runner. The code is split into Go modules `shared`, `controlplane`,
`runner`, `e2e`, `testkit` (shared test code), and `bdd` (BDD scenarios), joined by `go.work` (see [architecture](ARCHITECTURE.md#modules)).
Add this directory to `PATH` in each terminal before changing to the configuration
directory. Use `just test` for Go tests with the race detector (the BDD scenarios in `bdd` run without it). The full `just check`
also requires Python 3 and a Git working copy.

## Documentation

- [Configuration](docs/configuration.md) and [credentials](docs/credentials.md)
- Code hosts: [Gitea](docs/gitea.md) and [GitHub](docs/github.md)
- [Runners](docs/runners.md), [VM deployment](docs/vm-deployment.md), and [observability](docs/observability.md)
- [Factory files](docs/factory.md), [pipeline recipes](docs/pipelines.md), and [merge policies](docs/merge-policies.md)
- [AI chat](docs/ai-chat.md): an agent that edits factory configuration and reads repositories
- Running jobs through the [HTTP API](docs/run-api.md), [MCP](docs/mcp.md), and [Gitea issues](docs/gitea-issues.md)
- [Architecture](ARCHITECTURE.md), [security](SECURITY.md), and [contributing](CONTRIBUTING.md)
- [All guides](docs/README.md) and [terminology](TERMINOLOGY.md)

[MIT license](LICENSE).
