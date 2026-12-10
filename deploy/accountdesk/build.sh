#!/bin/sh
# Run on the dedicated build worker, never as part of deskctl publish.
set -eu
export LC_ALL=C
id=${1:?usage: build.sh RELEASE [linux/amd64|linux/arm64]}
platform=${2:-linux/amd64}
case $id in ''|[!A-Za-z0-9]*|*[!A-Za-z0-9._-]*) echo 'invalid release ID' >&2; exit 2;; esac
[ "${#id}" -le 64 ] || exit 2
case $platform in linux/amd64|linux/arm64) ;; *) exit 2;; esac
[ "$(docker buildx inspect accountdesk-ci --format '{{.Driver}}')" = docker-container ] || { echo 'create the capped accountdesk-ci builder first' >&2; exit 2; }
[ -z "$(docker image ls -q "accountdesk-ci:$id")" ] || { echo 'existing local build tag' >&2; exit 2; }
root=$(CDPATH='' cd -- "$(dirname -- "$0")/../.." && pwd)
exec docker buildx build --builder accountdesk-ci --platform "$platform" --build-arg "ACCOUNT_DESK_RELEASE=$id" --file "$root/deploy/accountdesk/Dockerfile" --tag "accountdesk-ci:$id" --load "$root"
