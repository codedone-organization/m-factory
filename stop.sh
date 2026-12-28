#!/bin/sh
set -eu
BIN="$(cd "$(dirname "$0")" && pwd -P)/bin"
ROOT="$(cd "$(dirname "$0")" && pwd -P)"
if [ -f "$ROOT/.m-factory/ai-factory-path" ]; then
  IFS= read -r FACTORY_DIR < "$ROOT/.m-factory/ai-factory-path"
else
  FACTORY_DIR="$ROOT/../ai-factory"
fi
cd "$FACTORY_DIR"

# stop_service stops the process its pid file names when that process runs one
# of the given commands, and only then, so a reused pid is never killed.
stop_service() {
  pid_file=".m-factory/$1.pid"
  shift
  [ -f "$pid_file" ] || return 0
  pid=$(cat "$pid_file")
  running=$(ps -p "$pid" -o command= || true)
  for command in "$@"; do
    if [ "$running" = "$command" ]; then
      kill "$pid"
      i=0
      while kill -0 "$pid" 2>/dev/null; do
        i=$((i + 1))
        [ "$i" -lt 30 ] || { echo "Timeout stopping $command" >&2; exit 1; }
        sleep 1
      done
      break
    fi
  done
  rm -f "$pid_file"
}

# A runner started before m-runner existed ran as m-factory runner start.
stop_service runner "$BIN/m-runner start" "$BIN/m-factory runner start"
stop_service cp "$BIN/m-factory start"
