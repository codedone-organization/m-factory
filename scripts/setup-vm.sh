#!/usr/bin/env bash

set -euo pipefail

if [[ $(id -u) -ne 0 ]]; then
  echo "run this script as root" >&2
  exit 1
fi

# The script installs M-Factory from the checkout it lives in, so run it from a
# clone of the repository: bash scripts/setup-vm.sh
repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
if [[ ! -f $repo_root/go.work || ! -f $repo_root/controlplane/main.go || ! -f $repo_root/runner/main.go ]]; then
  echo "run this script from a checkout of the M-Factory repository" >&2
  exit 2
fi
if ! command -v go >/dev/null 2>&1; then
  echo "install Go first: the script builds M-Factory from source" >&2
  exit 2
fi

if [[ ! -r /etc/os-release ]]; then
  echo "unsupported Linux distribution: /etc/os-release is missing" >&2
  exit 1
fi
. /etc/os-release
if [[ ${ID:-} != ubuntu && ${ID:-} != debian ]]; then
  echo "unsupported Linux distribution: ${ID:-unknown}" >&2
  exit 1
fi

export DEBIAN_FRONTEND=noninteractive
apt-get update
apt-get install -y ca-certificates curl git jq openssh-client tar

runtime_user=m-factory
if ! id "$runtime_user" >/dev/null 2>&1; then
  useradd --create-home --shell /bin/bash "$runtime_user"
fi
runtime_home=$(getent passwd "$runtime_user" | cut -d: -f6)
if [[ -z $runtime_home || ! -d $runtime_home ]]; then
  echo "could not determine home directory for $runtime_user" >&2
  exit 1
fi

# Codex and Claude Code use per-user credentials, so install their standalone
# distributions as the account that will run M-Factory.
runuser -u "$runtime_user" -- env HOME="$runtime_home" \
  bash -c 'curl -fsSL https://chatgpt.com/codex/install.sh | sh'
runuser -u "$runtime_user" -- env HOME="$runtime_home" \
  bash -c 'curl -fsSL https://claude.ai/install.sh | bash'
(cd "$repo_root" && go build -trimpath -o "$repo_root/bin/m-factory" ./controlplane)
(cd "$repo_root" && go build -trimpath -o "$repo_root/bin/m-runner" ./runner)
install -o root -g root -m 0755 "$repo_root/bin/m-factory" /usr/local/bin/m-factory
install -o root -g root -m 0755 "$repo_root/bin/m-runner" /usr/local/bin/m-runner

# Standalone agent installers use ~/.local/bin. Login shells commonly add that
# directory to PATH, but services and other non-interactive processes do not.
for agent_command in codex claude; do
  agent_path="$runtime_home/.local/bin/$agent_command"
  if [[ ! -x "$agent_path" ]]; then
    echo "$agent_command installer did not create $agent_path" >&2
    exit 1
  fi
  ln -sfn "$agent_path" "/usr/local/bin/$agent_command"
done

# The services run from the home directory, which holds the config and factory.
runuser -u "$runtime_user" -- env HOME="$runtime_home" bash -c 'cd && m-factory init'

install -m 0644 "$repo_root/deploy/systemd/m-factory-control-plane.service" \
  /etc/systemd/system/m-factory-control-plane.service
install -m 0644 "$repo_root/deploy/systemd/m-factory-runner.service" \
  /etc/systemd/system/m-factory-runner.service
# The runner's unit needs runner.env to exist before the operator fills it in.
install -d -m 0700 /etc/m-factory
for env_file in /etc/m-factory/control-plane.env /etc/m-factory/runner.env; do
  [[ -e $env_file ]] || install -m 0600 /dev/null "$env_file"
done
systemctl daemon-reload
systemctl enable m-factory-control-plane.service
systemctl restart m-factory-control-plane.service
# The runner needs credentials first, so the operator enables it in the steps below.

cat <<'EOF'

VM bootstrap complete.

Next steps:
  1. Run `su - m-factory`, then edit ~/config.yaml and set gitea.url,
     gitea.handle (the runner account) and gitea.repositories. Set up the two
     Gitea accounts and branch protection, as in docs/gitea.md.
  2. Edit ~/runner.yaml and choose the credential for each harness. For a Claude
     login, set env: [] and login: true, then run `claude` once and sign in.
  3. Exit back to root. Put the variables listed in runner.yaml's env in
     /etc/m-factory/runner.env, with GITEA_TOKEN for the runner account. Put
     GITEA_TOKEN for the merging account in /etc/m-factory/control-plane.env.
     Make both files readable only by root.
  4. Run `systemctl restart m-factory-control-plane`.
  5. Run `su - m-factory -c 'set -a; . /etc/m-factory/runner.env; m-runner check --repo owner/name --gitea-url https://gitea.example.com'` as root.
  6. Run `systemctl enable --now m-factory-runner`.
  7. Check `systemctl status m-factory-control-plane m-factory-runner`.
  8. Run `su - m-factory -c 'm-factory token create your-name'` and copy the token.

Keep the control plane on 127.0.0.1. Reach it from your computer with:
  ssh -N -L 7331:127.0.0.1:7331 m-factory
then open http://127.0.0.1:7331, sign in with the token and start a job.
EOF
