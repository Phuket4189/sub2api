# Account Desk implementation snapshot

This Git snapshot records the implemented work on the original Sub2API UI branch.
It keeps the custom account intelligence tests, ticket-health display, proxy
extensions and Cyber Audit view alongside the Account Desk changes.

## Implemented

- Separate Account Desk navigation, intake parsing and encrypted private storage.
- Dedicated Go runtime, private database and blue/green release controller with
  versioned frontend assets and rollback checks.
- Ledger columns, stable record numbers, selection, sorting, sticky columns and
  the account detail drawer.
- Owner-scoped operation audit, action/account/date/result filters, and a
  chronological flat log in the top-level log dialog.
- Per-row intake deletion with confirmation, active-task/issuance guards and
  retained audit history. Core Account Management records are not deleted.
- Platform task controls and encrypted key-receipt storage.
- A protocol-worker state-lock repair: successful login and session lookup no
  longer reacquire the same non-reentrant mutex. Timed-out child threads keep
  execution exclusive until they exit.
- Administrator/super-administrator role compatibility and restored backend
  routes for the preserved custom features.

## Implementation boundaries

- Login and Admin Key creation remain separate actions. The later request for
  automatic key creation immediately after login is still planned.
- Per-account IP selection plus persistent environment storage and propagation
  into core Account Management are not a completed end-to-end feature here.
- The operation audit records committed database changes and coordinator
  milestones. It does not claim to expose every internal protocol/SDK step.
- The protocol worker has a smaller endpoint set than the browser worker. Its
  README lists the current contract and missing receipt/verification endpoints.
- The optional local OAuth receiver intentionally pins the test-site origin.
  That source constant and its matching receiver/tests must be reviewed together
  for another deployment; it is not an automatically discovered redirect target.
- The long reference-image inventory (sales, billing, mailbox changes, marketplace
  delivery and expanded key management) remains planning material.

## Source and runtime data

Git contains application source, migrations, local synthetic tests and deploy
configuration templates. Runtime accounts, passwords, two-factor seeds, tokens,
keys, session files, database backups, temporary deployment scripts and generated
release bundles belong outside the repository. Proxy and worker token values are
read from protected files on the deployment host.

## Verification for this snapshot

The pre-push checks cover 291 frontend tests, Vue type checking, the standalone
Go runtime and proxy kernel, targeted core service/handler/repository/route tests,
9 protocol concurrency tests, 14 release-controller tests and 3 bridge tests.
The core server also compiles. PostgreSQL-dependent tests can require a separate
local database toolchain; their availability is reported by the test harness.
