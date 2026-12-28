#!/bin/sh
# Entrypoint of the root Dockerfile (the control plane image). Prepares the state
# directory on first start and then runs `m-factory` with the given arguments.
# When the first argument is m-factory, it runs the arguments as given. The
# runner has its own image, runner.Dockerfile.
#
#   M_FACTORY_GITEA_URL  Gitea instance for `m-factory init` (optional)
#   M_FACTORY_HANDLE     Gitea login of the runner account (optional)
#   M_FACTORY_REPO       repositories to allow, comma-separated owner/name (optional)
#
# `init` keeps files that already exist, so restarts never overwrite a config.
set -eu

case "${1:-}" in
m-factory) exec "$@" ;;
esac

if [ "${1:-}" = "start" ] && [ ! -f config.yaml ]; then
  init_args=""
  [ -n "${M_FACTORY_GITEA_URL:-}" ] && init_args="$init_args --gitea-url $M_FACTORY_GITEA_URL"
  [ -n "${M_FACTORY_HANDLE:-}" ] && init_args="$init_args --handle $M_FACTORY_HANDLE"
  if [ -n "${M_FACTORY_REPO:-}" ]; then
    # Word splitting is intended: one --repo flag per comma-separated entry.
    old_ifs=$IFS
    IFS=,
    for repo in $M_FACTORY_REPO; do
      init_args="$init_args --repo $repo"
    done
    IFS=$old_ifs
  fi
  # shellcheck disable=SC2086
  m-factory init . $init_args >/dev/null
  # A fresh config listens on loopback, which is unreachable through a published
  # container port. Publish the port on the host's loopback interface instead.
  sed "s|^\( *listen:\) 127\.0\.0\.1:\([0-9]*\)|\1 0.0.0.0:\2|" config.yaml >config.yaml.tmp
  mv config.yaml.tmp config.yaml
fi

exec m-factory "$@"
