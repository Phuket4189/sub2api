# Protocol worker source snapshot

This directory records the independently deployed Platform worker and the local
state-lock repair. It is separate from the Account Desk Go runtime and the core
Sub2API server.

## Build inputs

Build from this directory with its Dockerfile. The required
`vendor/account_register` source snapshot is included explicitly in Git; it is
not a dependency cache. It was copied from the supplied `gpt-account-manager`
project's `protocol/vendor/account_register` directory. Python bytecode, account
files, runtime sessions, generated keys, local proxy credentials and server
backups are excluded from this snapshot.

The Dockerfile installs `curl_cffi==0.13.0` and Node.js. The worker loads the
vendored Python client and its JavaScript resources from `PROTOCOL_VENDOR`.
The Python base tag and the distribution's Node.js package are not pinned to
immutable digests/versions in this snapshot; rebuilding can select newer system
dependencies. The source snapshot alone does not guarantee an identical image.

## Runtime configuration

- `PROTOCOL_WORKER_TOKEN_FILE`: file containing the internal bearer token.
- `PROTOCOL_DEFAULT_PROXY_FILE`: file containing the operator's configured proxy.
- `PROTOCOL_LISTEN_PORT`: internal HTTP port, default `8092`.
- `HOME`: writable private temporary directory; image default
  `/tmp/deskproto-home`.

The protocol image runs as UID/GID `65532:65532`. The browser-worker compose
example under `../platform-runtime/` uses `pwuser`; use the protocol overlay in
that directory when selecting this image. Set `PLATFORM_WORKER_IMAGE` to the
built protocol image and `PLATFORM_PROXY_FILE` to the absolute proxy-secret file
path. `PLATFORM_WORKER_TOKEN_PATH` overrides the compose token file path when
using a non-default state directory; its default is
`/var/lib/accountdesk-release/secrets/platform-worker-token`. No live credential
values belong here.

## Current behavior and limits

- The worker implements `/login`, `/create-key`, `/cancel`, and authenticated
  `/healthz`.
- Login and key creation remain separate Account Desk operations. Automatic key
  creation immediately after login is a later change, not part of this snapshot.
- The Go coordinator also calls `/verify`, `/receipt`, and `/ack`; this protocol
  worker does not implement those endpoints yet. The older browser worker has a
  different endpoint set. Do not treat them as interchangeable complete contracts.
- Session state is memory-only. Login-provider and account-device behavior is
  controlled by the provider, not guaranteed by this worker.
- The repaired session sweep requires its caller to hold the mutex. This removes
  the self-deadlock that occurred when successful login tried to store its result.
- A timed-out child retains exclusive execution eligibility until it actually
  exits. The worker never manufactures a free slot while the old child remains
  alive. A permanently stuck child requires operator recovery.

## Offline regression

```sh
python3 -B test_concurrency.py -v
```

The regression uses synthetic flows and credentials, with no provider requests.
It exercises successful session commit, unknown/expired sessions, cached create
responses, cleanup, cancellation after completion, and exclusivity around
thread timeouts and handler-side state commits.
