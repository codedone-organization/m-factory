#!/bin/sh
set -eu
BIN="$(cd "$(dirname "$0")" && pwd -P)/bin"
for program in m-factory m-runner; do
  [ -x "$BIN/$program" ] || { echo "Run just build from the repository root first." >&2; exit 1; }
done
FACTORY_DIR=$(python3 "$(dirname "$0")/scripts/setup-ai-factory.py")
cd "$FACTORY_DIR"
. ./.m-factory/gitea-credentials.env
export PATH="/opt/homebrew/bin:$HOME/.local/bin:$PATH"

# start_service starts one program unless the process its pid file names
# already runs exactly that command, so running start.sh again starts nothing.
start_service() {
  name=$1
  program="$BIN/$2"
  shift 2
  pid_file=".m-factory/$name.pid"
  if [ -f "$pid_file" ] && [ "$(ps -p "$(cat "$pid_file")" -o command=)" = "$program $*" ]; then
    return
  fi
  nohup "$program" "$@" </dev/null >> ".m-factory/$name.log" 2>&1 &
  pid=$!
  echo "$pid" > "$pid_file"
  sleep 2
  kill -0 "$pid" 2>/dev/null || { echo "Check .m-factory/$name.log" >&2; exit 1; }
}

GITEA_TOKEN=$M_FACTORY_MERGER_TOKEN GITHUB_TOKEN=${GITHUB_MERGER_TOKEN:-${GITHUB_BOT_TOKEN:-}} start_service cp m-factory start
GITEA_TOKEN=$M_FACTORY_BOT_TOKEN GITHUB_TOKEN=${GITHUB_BOT_TOKEN:-} start_service runner m-runner start
echo "M-Factory: http://127.0.0.1:7331"
