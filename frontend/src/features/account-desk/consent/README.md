# Single-account consent receiver

The operator signs in and approves access on `https://auth.openai.com`. The optional receiver automates only delivery of that authorization response to the initiating Account Desk tab. The desk still uses its existing, authenticated `/oauth/finish` operation, including the existing administrator step-up if required. A successful exchange saves a staged row; checking and publishing are separate actions.

## On the operator's computer

1. On `https://test.phuketcore.com/admin/account-desk`, select one account and get its authorization link. Choose **Receive callback locally**.
2. Download and inspect the session-specific Python script. Run `python3 account-desk-receiver.py` from the download directory (Windows: `py -3 account-desk-receiver.py`). Use Python 3.8+ and the same machine and browser profile for the whole flow. The script must claim `127.0.0.1:1455` and `[::1]:1455` before printing `Ready`. There is no network installation step.
3. Click **Connect receiver** and allow the popup. Leave the local popup and desk tab open. When the desk reports **Receiver connected**, open the official link. Complete the provider's sign-in, account selection, MFA and consent yourself. The provider redirects to the already-registered `http://localhost:1455/auth/callback`.
4. The receiver exits after the first matching redirect (including rejection), or at expiry, at most ten minutes after start. Return to the desk for the exchange result. Remove the downloaded session file after use. To stop early, cancel in the desk and press Ctrl+C in the receiver terminal. Cancelling the page cannot terminate a separately launched process.

**Fallback.** A busy port, unavailable loopback address family, blocked popup, isolated browser profile, blocked cross-origin window messaging or COOP separation can prevent pairing. Stop the helper with Ctrl+C, select **Paste callback manually**, open the official link, and paste the full matching localhost address into the same desk. If a callback was already consumed or the page/attempt expired, start a fresh session. No provider web redirect to the desk is assumed.

## Data path

- The download contains the fixed origin, exact core-issued authorize URL, expected state, expiration and two independently random 256-bit pairing values. It contains no password, verifier, provider grant, tokens, account-desk session ID or desk credentials. Treat it as private to this attempt.
- The desk opens a blank popup on a user gesture, detaches its opener, and navigates it to fixed `/desk-bridge` on the loopback origin. Only the exact window, origin and per-download witness may complete pairing. Neither direction uses wildcard `postMessage` targets. Pairing shares a private local `BroadcastChannel` name with this popup; the desk never joins that channel.
- Only a GET for the exact loopback callback path with a unique matching state, valid code (or denial) and allowlisted query fields receives the callback script. The script removes the query from its document URL, then hands the code and state to the paired local popup. The popup forwards them exclusively to the originating desk WindowProxy and origin. Browsers may retain traces of the original, provider-required loopback navigation outside application control.
- The helper makes no outbound HTTP requests, ignores cookies, exposes no polling/upload API, and emits no request targets to stdout or stderr. Responses are `no-store`, forbid framing and send no referrer. The callback is never placed in desk URLs, fragments, browser storage, downloaded code, or logs by this flow. PKCE verifier and exchange remain server-side. The host and its browser (including localhost handlers/extensions) are part of the trust boundary.

## Offline verification

Build standalone assets into a temporary directory named for the release, then run `browser_smoke.py [DIST] [CHROME_EXECUTABLE]` with Playwright installed and port 1455 free. The smoke test opens the actual desk bundle in Chrome with a synthetic administrator, downloads the generated receiver, runs it locally, checks bad Host/state/query inputs and delivers one synthetic loopback response. It fulfills the exact test-site origin in-process and blocks external URLs. No provider sign-in is performed.
