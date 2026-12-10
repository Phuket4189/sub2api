# Isolated Platform browser worker

This worker uses ordinary headless Playwright Chromium and the official Platform UI. It has no x123, Sentinel, private authentication protocol, browser fingerprint override, stealth extension, CAPTCHA solver, mailbox reader or persistent account profile. A login never creates a key. Key creation requires a separate explicit request plus visible matching email, organization ID and Owner role.

## Current evidence and limitation

The local real-Chromium tests run a **synthetic HTML fixture** intercepted at official origin strings. They prove state handling, standard email/password/MFA controls, exact origin checks, explicit one-shot creation, receipt retention and redaction. They do **not** prove the current logged-in Platform UI contains the expected identity controls.

Public unauthenticated `https://platform.openai.com/login` returned HTTP 403 to standard urllib during this implementation. The parent also observed the standard Chromium security challenge. No real account login or actual key creation was performed by this worker implementation. `challenge_required` is the correct result for this page. There is no challenge bypass or silent alternative.

Production selectors use accessible button labels and visible readonly textboxes or definition lists labeled **Email**, **Organization ID**, **Organization role**. Before key creation the worker navigates to `/settings/organization/admin-keys` and verifies those metadata again. The actual authenticated DOM has not been verified. If those metadata are absent, editable, ambiguous, or not colocated on the page, the worker returns `layout_changed / IDENTITY_METADATA_UNAVAILABLE` and stops. The fixture intentionally renders semantic definition lists; no invented test-only data-testid attributes are required in production. A future provider adapter update must be grounded in an observed Owner session, not assume synthetic markup equals production. This release is a bounded fail-closed browser integration, not a claim of successful live first-key issuance.

## Deployment

Build context is this directory. The Dockerfile pins both the official image digest and Python Playwright 1.58.0:

```text
mcr.microsoft.com/playwright/python:v1.58.0-noble@sha256:678457c4c323b981d8b4befc57b95366bb1bb6aa30057b1269f6b171e8d9975a
```

PyPI package metadata was checked at https://pypi.org/pypi/playwright/1.58.0/json. Parent resolved the image digest from the registry. Run as `pwuser`, fixed listen `0.0.0.0:8092`, only on a Docker internal control network. Publish no host port. Keep it off the main core/database network. Parent manages the separate egress network, CPU/memory/PID limits, shm and container security settings. Chromium launches with `chromium_sandbox=True`; there is no fallback disabling sandbox. Use the official Playwright seccomp/user-namespace configuration where required.

Supply exactly one of `PLATFORM_WORKER_TOKEN_FILE` (recommended mounted secret) or `PLATFORM_WORKER_TOKEN`, containing 32–256 ASCII alphanumeric/underscore/hyphen characters. Set no DEBUG/PWDEBUG/tracing variables. Mount `/tmp` as bounded tmpfs: Chromium creates temporary profile files there even though no persistent profile is requested. The base image home must remain readonly. No screenshot, trace, HAR, video or storage-state API is called. HTTP access logging is disabled and errors contain fixed codes only.

Container launch-only check, no network:

```sh
python -I /app/worker.py --self-test-browser
```

## HTTP contract

Every route, including health, requires exactly one `Authorization: Bearer <dedicated token>` header. Requests are JSON, at most 16 KiB, no duplicate object fields, no Transfer-Encoding, exact paths without query strings. No CORS is enabled. Bodies are consumed only after bearer validation. Requests run synchronously; the accountdesk backend runs its own asynchronous job. Worker waits at most 90 seconds; its browser flow budget is 80 seconds and page navigation/selector calls have shorter timeouts. A single dedicated executor thread owns every Playwright object. Concurrent requests return `409 WORKER_BUSY`; no queued browser actions execute in parallel.

| Endpoint | JSON fields | Effect |
|---|---|---|
| `GET /healthz` | none | `200 {status:"authenticated",code:"READY"}`; process responsiveness, not provider availability |
| `POST /login` | `session_id,email,password,second_factor?` | Creates one isolated context, follows standard login forms |
| `POST /verify` | `session_id,code` | Submits a 6–8 digit manual code only while verification is pending |
| `POST /create-key` | `session_id,email,organization_id,name,issuance_id` | Visible UI checks then one explicit Admin Key creation attempt |
| `POST /receipt` | `session_id,issuance_id` | Reads cached created response without browser action |
| `POST /ack` | `session_id,issuance_id` | Erases cached key after backend encrypted persistence |
| `POST /cancel` | `session_id` | Closes context; keeps an already-created receipt until ack/expiry |

`session_id` and `issuance_id` are backend-generated 16–128 safe ASCII identifiers (`[A-Za-z0-9_-]`). `organization_id` is `org-...`. Key name is 1–64 ASCII alphanumeric, spaces, periods, underscores or hyphens. Sessions expire 600 seconds after context creation. A terminal pre-creation failure, a canceled login and an acknowledged receipt close the browser and release the slot immediately. Hash-only retired-session tombstones remain until original expiry (maximum 256) to reject reuse of a completed/canceled session. A creation-dispatched session retains its receipt until ack/expiry; cancellation closes its browser but keeps the receipt recoverable. Active cancellation sets a thread-safe flag and returns HTTP 202 `outcome_unknown / CANCEL_REQUESTED`; the owner thread checks it before the next browser action and before the irreversible dispatch. It never reports safe cancellation after a dispatched create. A successful create receipt still survives cancellation and must be read/saved/acknowledged.

Responses have `{status,code}` plus safe identity fields where verified. Status vocabulary:

- `authenticated`: visible identity verified; includes `email,organization_id,organization_role`.
- `verification_required`: legitimate OTP input is needed; includes `verification_kind`.
- `challenge_required`: 403/challenge page or unexpected credential/navigation origin; no bypass.
- `owner_required`, `identity_mismatch`, `layout_changed`, `failed`: no successful creation.
- `created`: includes **one secret** `admin_key`, optional `key_id` (empty when not exposed in UI), plus verified identity and `organization_role:"owner"`.
- `outcome_unknown`: create may have been sent; never automatically repeat it.

Before the first click on a creation control, the worker records `dispatched=true` and issuance ID. A subsequent exception becomes `outcome_unknown`, even if that click merely opened the dialog. Same-session/same-issuance retry returns the cached receipt if available, with no second click. Different issuance is rejected. Plaintext key exists only in memory until ack/expiry. Failed errors and normal session states never contain it. Backend must durably reserve issuance before calling, encrypt/save a created result before ack, and avoid automatic create retries after unknown outcomes. A worker restart loses in-memory tombstones: durable backend reservation is essential.

TOTP support accepts exact uppercase Base32 secrets or a strict `otpauth://totp` URI with SHA1/6 digits/30-second period. It submits a generated code only when an explicit authenticator-app prompt is visible. Email OTP is manual. It never visits a mailbox URL.

Allowed top-level hosts are exactly HTTPS `platform.openai.com` and `auth.openai.com`, port 443 only. Standard UI API requests may reach `api.openai.com`; static GET assets may reach `cdn.oaistatic.com`. Other assets are dropped. Unexpected top-level navigation or external data submission stops the flow. The host allowlist is intentionally narrow; missing provider dependencies can yield `layout_changed`, which should be reported instead of adding broad wildcard trust.

## Tests

```sh
python -B test_worker.py -v
WORKER_BROWSER_TEST=1 WORKER_TEST_CHROME='/path/to/Chrome' python -B test_worker.py -v
```

Production `main()` has no test-adapter switch. `FixtureUI` exists only in the test file and intercepts every browser request in process; test executable override is constructor-only and absent from production environment parsing. Fixtures contain no real credentials and never call the provider.
