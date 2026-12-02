# Gateway audit, data retention and test forwarding

```text
User request -> Server [ Audit ] -> [ Data retention ] -> Upstream (unless blocked)
```

**Default behavior:** the gateway runs the original source audit under its existing settings. It does not call the custom sidecar, enable new blocking, archive request bodies, or mirror requests. If normal data is later retained, its default expiry is **never**. An archive write never holds up the gateway; only an explicitly enabled blocking guardrail waits for the sidecar. Source moderation can still block even when custom blocking is off.

## Switches and truth tables

| Control | Default | Effect |
| --- | --- | --- |
| `audit_enabled` | `true` | Master for group policy, legacy moderation, prompt audit/coordinator and the custom model. `false` skips all four; retention and forwarding remain independent. |
| `guardrail_model_enabled` | `false` | Opts live requests into the custom review model. Disabling it does **not** disable the source audit. |
| `block_enabled` | `false` | Controls enforcement for the custom model only. |
| `retention_enabled` | `false` | Master for all request archive writes, including manual `/send` saves. |
| `retain_normal_enabled` | `false` | If retention is enabled, also save normal requests. |
| `normal_retention_days` / `normal_retention_infinite` | `null` / `true` | Expiry of existing normal files only. Non-compliant files do not expire. |

Read the three tables independently. `any` means the switch has no effect in that row.

| Audit | Model | Block | Source audit | Custom review | Gateway and classification |
| --- | --- | --- | --- | --- | --- |
| off | any | any | Skipped | Skipped | Continue; category `normal` (not reviewed). |
| on | off | any | Source rules | Skipped | Use the source verdict unchanged. |
| on | on | off | Source rules | Background | Gateway uses source verdict without waiting. An `Unsafe` result marks the saved record non-compliant, not blocked by this model. |
| on | on | on | Source rules | Synchronous | Keep an existing source rejection without calling the model. Otherwise `Unsafe` blocks before upstream; `Safe` and `Controversial` do not. |

A sidecar error (including a timeout, non-2xx HTTP status, oversized or malformed verdict) is **fail-open** by default. It blocks only with audit, model, blocking **and** `guardrail_fail_closed` enabled. A custom block produces HTTP `403`, code `content_policy_violation`, message `内容安全审查拦截了该请求，请调整输入后重试`. `guardrail.blocked` describes actual enforcement, not what an asynchronous test would have done.

| Retention | Retain normal | `non_compliant` | `normal` |
| --- | --- | --- | --- |
| off | any | No write | No write |
| on | off | Save permanently | No write |
| on | on | Save permanently | Save with the configured expiry |

| Normal expiry | Startup, hourly, immediate cleanup |
| --- | --- |
| `null`, infinite | No scan or deletion; `cutoff_date:""`, `deleted_files:[]`, `deleted_count:0`. |
| `N` (`1..3650`), finite | Keep today and the preceding `N-1` **local calendar dates**. Delete only strictly older, valid date-named files in `normal/`. |

Thus on **2026-11-30**, `N=2` keeps **Nov 29 and Nov 30**; Nov 28 and earlier expire. `N=1` keeps today. No cleanup path opens `non_compliant/`. Disabling capture stops new writes, not the explicitly selected expiry of existing normal files.

## Admin API

Base: `/api/v1/admin/test-forward`. Use an active admin JWT (`Authorization: Bearer <jwt>`) or a full admin key (`x-api-key: <key>`). Restricted scoped keys are denied on **all eight routes**. Responses use `Cache-Control: private, no-store`.

| Method | Route | Request and result |
| --- | --- | --- |
| GET | `/config` | Public settings plus `has_auth_token`, `has_guardrail_api_key`, `effective_storage_dir`, `source_audit_status`. |
| PUT | `/config` | Partial JSON object, up to 64 KiB; returns the resulting sanitized config. |
| GET | `/status` | Switches, source gate, instance counters, last cleanup and disk summary. |
| POST | `/guardrail/probe` | Optional override object; checks readiness and advertised models without changing config or sending a prompt. |
| POST | `/send` | Ad-hoc prompt/payload or archived `record_id`, up to 4 MiB; returns actual sent JSON and target result. |
| GET | `/records` | Filtered records, newest first; `{items,total,has_more}`. |
| GET | `/records/export` | One local date/category as a raw JSONL attachment. |
| POST | `/cleanup` | No body. Apply current normal expiry and return the result. |

Except for successful exports, success is HTTP 200, `{"code":0,"message":"success","data":...}`. Bad input: 400; invalid credentials: 401; insufficient permissions: 403; missing record/file: 404; unavailable settings/storage: 503. A target/sidecar failure in `/send` or `/guardrail/probe` returns HTTP 200 with `data.success:false` and an error; this is a completed diagnostic, not an admin authentication or validation error. Config, send and probe **request bodies are omitted** from admin audit logs. Archive reads and exports are audited.

### Configuration

Changes are stored as JSON under `user_request_test_forward_config` in the existing `settings` table, with no DB migration. A successful PUT applies immediately to this instance; omission preserves a field, supplied arrays/maps replace it. Unknown/read-only fields, incorrect types and nulls other than `normal_retention_days:null` are rejected without publishing changes.

- PUT `normal_retention_days:null`, `normal_retention_days:0`, or `normal_retention_infinite:true` for **infinite**. A positive integer `1..3650` selects finite mode and sets `normal_retention_infinite:false`. A simultaneous explicit `true` selects infinite; out-of-range day counts are rejected even then. To switch from infinite to finite, supply the number of days, not `false` alone.
- First-boot `SUB2API_TEST_FORWARD_NORMAL_RETENTION_DAYS`: unset, empty, `0`, `inf`, `infinite` mean infinite. Positive `1..3650` means finite; invalid environment values fall back to infinite. Persisted settings take precedence. Selecting finite expiry or shortening it schedules cleanup immediately.
- Upgrade: old DB rows containing `local_save_enabled` remain readable. The old default-on flag does **not** enable retention. Old-format `2` (previously auto-persisted) becomes infinite unless new retention fields are already present; other stored finite counts remain. The next successful PUT writes the canonical fields. `local_save_enabled` is not a public PUT option.
- `source_audit_status` is read-only: `{"enabled":true,"mode":"source_configured"}` or `{"enabled":false,"mode":"bypassed"}`. It reports the source gate, not the runtime state of each per-group policy or model. If unified settings cannot be loaded, the original source audit is not switched off.

| Companion field | Default | Meaning |
| --- | --- | --- |
| `guardrail_base_url` | `"http://127.0.0.1:18080"` | HTTP(S) sidecar base; trailing slashes and a terminal `/v1` are normalized. No userinfo, query, fragment or redirects. |
| `guardrail_model` | `"scheme1-guardrail"` | Nonempty OpenAI model ID for the custom audit. |
| `guardrail_api_key` | unset | Write-only key, without `Bearer `. Omission/empty on PUT preserves it; `clear_guardrail_api_key:true` erases it. GET returns only `has_guardrail_api_key`. |
| `guardrail_timeout_ms` | `3000` | `200..30000`, applies to a review or to the whole probe. |
| `guardrail_fail_closed` | `false` | See enforcement table above. Has no blocking effect in background mode. |
| `local_storage_dir` | `""` | Explicit directory, else `SUB2API_TEST_FORWARD_STORAGE_DIR`, else `${DATA_DIR:-./data}/test-forward-requests`. Changing it does not move archives. |
| `forward_enabled` | `false` | Independent async test mirror; does not enable live audit or retention. |
| `target_url` | `""` | Full HTTP(S) mirror URL, required for live forwarding; localhost is allowed. |
| `target_mode`, `target_model` | `"raw_envelope"`, `"scheme1-guardrail"` | Mirror category record or send an OpenAI chat request (`guardrail_openai`). A mirror response **never enforces** a live decision. |
| `auth_header_name`, `auth_token` | `"Authorization"`, unset | Mirror header and complete write-only value. Empty on PUT preserves it; `clear_auth_token:true` removes it. GET exposes `has_auth_token`. Not used for the custom sidecar. |
| `extra_headers` | `{}` | Additional validated mirror headers (public values); use the write-only credential fields for secrets. |
| `forward_scope`, `sample_rate`, `protocols` | `"all"`, `1.0`, `[]` | Mirror only. Scopes: `all`, `normal_only`, `non_compliant_only`; sampling `0..1`; an empty protocol list matches all. Scope uses the final, post-review category. |
| `timeout_ms`, `max_concurrency` | `3000`, `8` | Mirror timeout `200..30000` ms; live background workers `1..64`. |
| `max_body_bytes` | `262144` | `1024..2097152`; bounds the archived raw body and extracted text used for review. |

### Sidecar, probe and one-shot sends

Live custom review posts to `<base>/v1/chat/completions`, with `Content-Type: application/json` and `Authorization: Bearer <guardrail_api_key>` only if a key is set. The body is:

```json
{"model":"scheme1-guardrail","stream":false,"messages":[{"role":"user","content":"sample text"}],"temperature":0}
```

`choices[0].message.content` must contain exactly two lines, `Safety: Safe|Unsafe|Controversial` and `Categories: None|<comma-separated categories>`. `None` becomes `[]`; `Unsafe` is matched case-insensitively. The `X-Guardrail-Engine` header identifies the engine. A malformed 2xx response is an error, not a Safe verdict. Response bodies are bounded to 64 KiB per POST.

If extraction yields no non-whitespace user text (for example a `/v1/responses` continuation containing only `function_call_output`), live custom review makes **no sidecar request** in either mode. The guardrail record has `attempted:false`, `blocked:false` and no error, even with fail-closed enabled. Source audit and retention still apply normally. Explicit `/send` with `use_guardrail_model:true` instead reports HTTP 400, `no reviewable text extracted from request`, including for replays with empty extracted text.

For configured-sidecar reviews, up to **16,000 Unicode runes** fit in one non-streaming POST, below v4's 16,384-character limit. Longer extracted text (still bounded by `max_body_bytes`) is sent in consecutive rune-aligned chunks, skipping wholly whitespace chunks. All POSTs share one `guardrail_timeout_ms` deadline. Scanning stops on the first `Unsafe` or request, HTTP or parse error. The worst successful verdict wins (`Unsafe` > `Controversial` > `Safe`); multi-chunk categories are a deduplicated union in first-seen order. On error, prior successful chunks are only partial results and the existing fail policy applies. `guardrail.chunks` counts attempted POSTs; latency is total scan time. The status, engine, sent payload, response body and headers describe the deciding or last attempted chunk. The independent generic test mirror remains a single delivery.

`POST /guardrail/probe` accepts no body, `{}`, or overrides `{guardrail_base_url?,guardrail_api_key?,guardrail_model?,guardrail_timeout_ms?}`. It calls **both** `GET <base>/readyz` and `GET <base>/v1/models`. `data` contains `success`, `ready`, `base_url`, `model`, `model_available`, `engine`, `models` (array of IDs), `ready_status_code`, `models_status_code`, `latency_ms`, `error`. `success` requires readiness and the configured model to be advertised. Even with HTTP 2xx, `ready:false`, a nonempty `status` other than `ok` (trimmed and case-insensitive), or `golden_check_passed:false` fails readiness. These signals are optional: v2/mock responses need not include v4 metadata. `engine` is taken from the first available source: `/readyz` header `X-Guardrail-Engine`, `/readyz` body `engine`, body `engine_mode`, then `/v1/models` header `X-Guardrail-Engine`.

For `sub2api-guardrail-sidecar-v4` (`custom-guard-v41`), the probe can also return `format_version`, `backbone`, `selected_variant`, `operating_point`, `bundle_sha256`, `ort_sessions`, `ort_providers`, and `golden_check_passed`. For example, the sidecar can report engine `custom_mdeberta`, backbone `mmbert-small`, variant `emb_int8_ext` and operating point `recall_tuned_v3` while advertising model ID `scheme1-guardrail`. These are observations, not required values. Unavailable metadata is omitted; an explicit failed golden check is returned as `false`. A different-origin override does not receive the stored key; supply a probe-only key if needed. Returned engine and metadata strings are redacted for the probe key. No credentials are returned or persisted by the probe.

`POST /send`: supply `record_id` **or** exactly one of `prompt` (nonempty string) and `payload` (raw JSON). Optional `protocol`, `model`, `endpoint` describe an ad-hoc request. For the generic mirror, `target_url`, `target_mode`, `target_model`, `timeout_ms` override config for this call only. A different-origin target does not inherit mirror credentials/headers. With `use_guardrail_model:true`, use the configured sidecar URL, key, model and strict parser instead; `target_url`, `target_mode`, `target_model` cannot be mixed with this option, and `timeout_ms` can override the timeout. An explicit test works with live switches off and cannot block gateway traffic.

`save_local` defaults to `false`. A requested save still obeys **both** retention gates; no false archive ID is issued for a skipped save. An unsaved replay returns the source ID; a saved replay gets a new ID and never modifies the original. Response `data`: `success`, `target_url`, `target_mode`, `status_code` (0 without a response), `latency_ms`, `response_headers` (map of string arrays), `response_body`, `parsed_safety`, `parsed_categories`, `sent_payload` (JSON), `error`, optional `record_id`, and `guardrail` for a configured-sidecar test. An Unsafe but well-formed test is a successful diagnostic.

### Records, cleanup and status

Each compact JSONL record contains `id`, `recorded_at` (RFC 3339), `category`, `request_id`, `enforcement_id`, `user_id`, `user_email`, `username`, `api_key_id`, `api_key_name`, `group_id` (nullable), `group_name`, `provider`, `protocol`, `endpoint`, `model`, `stage`, `extracted_text`, `raw_body`, `body_truncated`, and:

- `compliance`: `{compliant,blocked,flagged,decision_kind,action,error_code,reason,http_status}`. A source rejection/flag, an Unsafe model result, or an enforced fail-closed error is non-compliant. A background Unsafe verdict can have `decision_kind:"allow"`, `flagged:true`, `blocked:false`. Source rejection still wins over any sidecar outcome.
- `guardrail`: `{attempted,base_url,model,engine,status_code,latency_ms,safety,categories,unsafe,blocked,error}` plus optional integer `chunks` (omitted when zero). `attempted:false` means not reviewed, **not** Safe. Old archive lines may predate this object.
- Optional `forward`: `{attempted,success,status_code,latency_ms,target_url,target_mode,response_body,parsed_safety,parsed_categories,error}`. Returned mirror results are stored but never included in a replay's outgoing raw envelope.

`GET /records` accepts `category` (`all`, `normal`, `non_compliant`; default `all`), optional real `date` (`YYYY-MM-DD`), `user_id` (int64), `protocol`, `model` (exact strings), `keyword` (case-insensitive substring in extracted text, raw body or request ID), `limit` (`1..200`, default `50`) and `offset` (nonnegative, default `0`). `total` is the number of matches before pagination.

`GET /records/export` requires `category=normal|non_compliant` and a valid `date`. It streams `<effective_storage_dir>/<category>/YYYY-MM-DD.jsonl` with `Content-Type: application/x-ndjson` and `Content-Disposition: attachment; filename="<category>-<date>.jsonl"`. No arbitrary paths are accepted. Query, replay and export can read existing data while capture is off.

`POST /cleanup` uses the same code as startup/hourly maintenance. Infinite-mode `data` is exactly:

```json
{"normal_retention_days":null,"normal_retention_infinite":true,"cutoff_date":"","deleted_files":[],"deleted_count":0,"non_compliant_preserved":true}
```

In finite mode `normal_retention_infinite` is `false`, the day count is an integer, `cutoff_date` is the oldest retained date and deleted paths are relative to the archive root.

`GET /status` returns the switches, `source_audit_status`, `forward_enabled`, `effective_storage_dir`, `total_observed`, `non_compliant_saved`, `normal_saved`, `forward_sent`, `forward_succeeded`, `forward_failed`, `dropped_queue_full`, `local_save_errors`, `last_cleanup_at`, `last_cleanup_deleted`, `non_compliant_files`, `normal_files` (arrays of `{date,size_bytes}`), `total_disk_bytes`, and optional `disk_summary_incomplete:true`. Counters are per process, not lifetime archive totals. Sidecar audit is separate from test-forward delivery counters.

Retention and mirroring use bounded queues. Eligible observations are not discarded by retention filters, mirror sampling or target errors. Queue exhaustion or disk failure can lose a capture; monitor the drop and save-error counters. A completed disable also prevents waiting jobs and in-flight `/send` calls from appending. Treat the archive and settings DB as sensitive and use trusted destinations.

## curl examples

POSIX shell; set `ADMIN_KEY` to a full admin key. Start with diagnostics: these first calls do not enable blocking, live mirroring, or retention.

```sh
BASE='http://127.0.0.1:8080/api/v1/admin/test-forward'
AUTH="x-api-key: $ADMIN_KEY"
JSON='Content-Type: application/json'
curl -sS -H "$AUTH" "$BASE/config"
curl -sS -X POST -H "$AUTH" "$BASE/guardrail/probe"
curl -sS -H "$AUTH" -H "$JSON" "$BASE/guardrail/probe" \
  -d '{"guardrail_base_url":"http://127.0.0.1:18080/v1/","guardrail_timeout_ms":1500}'
curl -sS -H "$AUTH" -H "$JSON" "$BASE/send" \
  -d '{"use_guardrail_model":true,"prompt":"hello"}'
```

Opt into background review and save only non-compliant records. The next example explicitly promotes the model to blocking mode, still fail-open on model errors:

```sh
curl -sS -X PUT -H "$AUTH" -H "$JSON" "$BASE/config" \
  -d '{"audit_enabled":true,"guardrail_model_enabled":true,"block_enabled":false,"retention_enabled":true,"retain_normal_enabled":false,"normal_retention_days":null}'
curl -sS -X PUT -H "$AUTH" -H "$JSON" "$BASE/config" \
  -d '{"block_enabled":true,"guardrail_fail_closed":false}'
curl -sS -H "$AUTH" "$BASE/status"
curl -sS -H "$AUTH" "$BASE/records?category=non_compliant&limit=10&offset=0"
```

To also save normal requests for two calendar days, then switch their expiry back to infinite:

```sh
curl -sS -X PUT -H "$AUTH" -H "$JSON" "$BASE/config" \
  -d '{"retain_normal_enabled":true,"normal_retention_days":2}'
curl -sS -X POST -H "$AUTH" "$BASE/cleanup"
curl -sS -X PUT -H "$AUTH" -H "$JSON" "$BASE/config" -d '{"normal_retention_days":0}'
# Use a date and record ID listed on this instance.
curl -sS -H "$AUTH" "$BASE/records/export?category=normal&date=2026-11-30" -o normal-2026-11-30.jsonl
curl -sS -H "$AUTH" -H "$JSON" "$BASE/send" \
  -d "{\"record_id\":\"$RECORD_ID\",\"use_guardrail_model\":true}"
```
