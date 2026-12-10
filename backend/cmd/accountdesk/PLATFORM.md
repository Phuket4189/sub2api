# Independent platform task contract

This code is served by the independent `accountdesk` runtime. The original core and the private bootstrap SQL are unchanged. Migration adds `accountdesk_platform_jobs` and `accountdesk_platform_issuance` to the private `accountdesk` database; it performs no job transitions. Readiness verifies the actual columns. The release controller now acquires the same PostgreSQL advisory lock as platform operations, rejects unexpired active login/verification/ready/creation sessions, and holds the lock through cutover. The check also applies to rollback, preventing a check/start race. A new runtime instance treats an earlier non-terminal login as expired and an earlier issuance reservation as outcome unknown.

## Configuration

- `ACCOUNTDESK_PLATFORM_WORKER_URL=http://platform-worker:8092` (fixed configured origin, HTTP private network only, port 8092, no redirects or request-selected URL).
- `ACCOUNTDESK_PLATFORM_WORKER_TOKEN[_FILE]`: dedicated internal bearer token, at least 32 characters. Worker receives the same secret as `PLATFORM_WORKER_TOKEN[_FILE]`.
- `ACCOUNTDESK_PLATFORM_RECOVERY_DIR=/run/platform-recovery`: absolute real directory, mode 0700, writable by runtime UID 65532; backed by protected durable storage shared between slots. Creation is disabled without it. Only owner-bound encrypted receipts are written, mode 0600, exclusive create and fsync. Existing receipts are verified before reuse. The directory is not served by HTTP.
- With the worker origin unset, status returns `disabled`; login/create are unavailable.

## Public existing intake endpoint

Authentication is still the interactive administrator gate through the core's read-only `auth/me` and account-desk list. API keys, ordinary users, inactive accounts and foreign intake IDs cannot use platform actions. Every action checks the owner; live jobs bind the access-token hash and runtime instance. A fresh JWT can replace an expired or terminal login but cannot take an active job from another JWT. A saved issuance receipt is owner-visible across refreshes.

`GET /api/v1/admin/account-desk/intake?platform_record_id=N` returns `{code:0,data:{intake_id,job_id?,status,message_code?,organization_id?,organization_role?,verification_kind?,can_create_admin_key,has_admin_key,admin_key_count}}`. Only the optional shared-client `timezone` may accompany `platform_record_id`. This GET performs no writes or worker requests.

`POST /api/v1/admin/account-desk/intake` uses one of:

- `{platform_action:"login",intake_id:N}`
- `{platform_action:"verify",intake_id:N,verification_code:"123456"}`
- `{platform_action:"create_admin_key",intake_id:N,organization_id:"org-...",key_name:"Desk key"}`
- `{platform_action:"cancel",intake_id:N}`

The legacy `{items:[...]}` import is still decoded by the original strict decoder. Mixing fields or duplicate JSON keys in platform actions is rejected. Successful responses carry metadata only. No password, factor seed, OTP, platform cookie, authorization token or Admin Key is returned.

Statuses: `disabled`, `idle`, `logging_in`, `awaiting_verification`, `challenge_required`, `ready`, `creating_admin_key`, `completed`, `failed`, `cancelled`, `outcome_unknown`. `completed` means the Admin Key and its row count committed; `ready` means a verified identity is logged in. Creation requires confirmed `organization_role=owner` and exact organization match. Verification kinds: `email`, `totp`, `one_time_code`.

## Worker boundary

The backend executes synchronous bounded worker requests asynchronously, using `/login`, `/verify`, `/create-key`, `/cancel`, `/receipt`, `/ack`. One PostgreSQL connection-scoped advisory lock serializes actions across slots. One non-terminal browser job is allowed globally. A durable issuance row keyed by `(owner_id,intake_id)` is reserved and committed **before** any creation request; it is never automatically deleted or reset. Repeated calls for a saved key return metadata. Different or repeated attempts after an ambiguous outcome do not issue another key.

Only after verifying the intake's owner, `purpose=account_desk_intake/v1`, and normalized account-key binding, the server decrypts the stored material. It sends email/password/factor directly to the fixed worker. The mailbox URL is never read or fetched. Before the worker action, the core revalidates the administrator and the durable job is checked again to close a cancellation race.

A timeout/cancellation/restart after reservation is conservative: outcome unknown. `/receipt` performs a single read-only cached-receipt recovery attempt. A received key is checked against email, organization and owner role, then encrypted using a distinct `accountdesk_platform_admin/v1` owner/intake/org/issuance envelope, fsynced to recovery storage and committed with the exact intake `admin_key_count=1` in a private transaction. `/ack` is sent only after commit. Database persistence has bounded idempotent retries; creation has none.

## Recovery and verification limits

Encrypted recovery files are deliberately retained after successful commit. A database failure leaves an encrypted file and/or worker receipt; the durable issuance remains blocked as `outcome_unknown`. Existing receipt reuse is verified, but there is no public reconciliation or automatic administrative restore endpoint. Operators must investigate the provider side and reconcile the encrypted receipt before any further issuance. Never clear the issuance row to force a retry.

The status and failure mappings are intentionally fixed and contain no raw upstream exception text. Browser UI changes, provider challenges and missing organization ownership can stop the flow. Source and mock tests validate those boundaries; successful live provider login and key issuance require a separately selected real account and operator action.
