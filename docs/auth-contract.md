# Authentication and credential contract

The CLI keeps three credentials together: the Qobuz App ID, its App Secret, and
the user token issued while using that App ID. A saved token records its issuing
App ID. Replacing the App ID invalidates the saved token unless the user
explicitly supplies `--app-id` to pin the pair.

## Implementation

`internal/auth.Manager` owns the credential and login sequence. The CLI is a
thin adapter: `setupClient` maps flags to `auth.Options`, calls `Prepare()`, and
uses the returned API client and account. `auth doctor` uses
`PrepareDiagnostics()` and `ValidateUserToken()`, which prepare and validate
credentials without logging in or writing `account.json`.

`Manager` exposes its furthest successful stage:

| State | Meaning |
| --- | --- |
| `new` | No account or credential work has started. |
| `account_loaded` | The persisted account was loaded (or initialized empty). |
| `app_credentials_ready` | An App ID/Secret pair exists and an API client was created. |
| `secret_valid` | Secret validation classified the pair as valid. |
| `token_valid` | An existing token passed `user/login` validation. |
| `authenticated` | A fresh password login succeeded. |
| `unauthenticated` | The CLI signed out locally, or the server started without a user token. |

Tests inject account storage, secret discovery, client construction, and sleep
through `auth.Dependencies`, so the state machine is verified without network
or filesystem side effects.

## When checks run

- `login`, `dl`, and `search` initialize app credentials, validate the selected secret,
  validate an existing token, and log in only when necessary.
- `serve` performs the same app credential checks but may start without a user
  token. Its current public endpoint behavior is unchanged.
- Explicit `--email` always starts a fresh password login, even for the same
  email address. `--email` and `--token` are mutually exclusive.
- Resource metadata requests report missing tracks/albums independently from
  authentication failures.

## Local account commands

`login` saves a successful session by default. `--nosave` keeps the session
in the current process. `status` reads the saved account offline. It reports a
saved token first, then an email and password available for sign-in, and
otherwise a signed-out state. `auth doctor` checks online whether the token
still works.

`logout` clears the saved email, password, user ID, token, and the token's
issuing App ID and Secret. It preserves the application's App ID and Secret
and `last_bundle_sha256`. An absent account file or one that already has no
user data requires no write. `logout --nosave` returns an error. Both `status`
and `logout` skip update checks.

## Browser authorization

`login --oauth` and the terminal login menu share `Manager.PrepareOAuth`.
The caller selects a registered app. A saved secret is usable only for an
explicitly matching App ID. This path never discovers an OAuth key from the
player. It does not silently use the previous token or submit a password.

The system browser opens Qobuz `signin/oauth` with `ext_app_id`, `redirect_url`,
a random state and an S256 challenge. A short-lived IPv4 loopback listener
accepts a single GET with `code` or `code_autorisation`. A dynamic callback binds
the session through its random path. Fixed paths require the same state in
the response. Any supplied state must match. Cancellation closes the listener.

The client posts the code, verifier, App ID and optional exchange key to
`oauth/callback` directly, without redirects or retries. Only the returned
`token` or `user_auth_token` goes through normal `user/login` validation.
The validated token, identity and App ID binding follow the same storage
rules as explicit token login. Authorization codes, verifiers and exchange
keys stay out of account storage and diagnostic output.

Live testing still needs a registered app to verify callback support,
form exchange, and whether the provider enforces PKCE.

## Terminal account center

The terminal prepares sign-ins and app credential edits on a copy of the
current account with automatic saving disabled. An error or cancellation
discards that attempt. A completed check can only update the active session
after the UI accepts its result. A temporary session never writes its
credentials during queue validation or an app credential edit.

`Manager.CheckCredentials` validates the proposed app and, when present, the
current token without password fallback. Changing the App ID still requires
checking the original token before accepting the new binding. With a pending
`--email` login, diagnostics only check the app. An app-only configuration
can be saved while signed out. The connection check displays its results
without adopting the prepared client or saving the account.

If a custom app check fails, the user can explicitly keep the submitted App ID
and optional secret in `pending_app_id` and `pending_app_secret`. The pending
secret uses the same obfuscation as the active secret. This action preserves
the current credentials and token binding. Temporary sessions keep this draft
in memory. The TUI offers it on the next email or token form unless startup
flags specify an app.

An explicit email or token login with the exact complete pending pair checks
the app signature after obtaining a session. A failed check discards the new
session. Restoring a verified session can send its saved token on the app check
only when both the App ID and secret match the recorded issuing pair.
Background restores never select a draft. An anonymous server session cannot
promote a draft. The initial signature check for browser sign-in, connection
checks and diagnostics always omits the saved token. The separate token check
in account diagnostics still validates the requested session.

## Secret validation

Secret validation sends a signed `track/getFileUrl` request for a known track.
Qobuz can acknowledge the request with restricted track metadata and omit the
audio URL. Only the signature check accepts that response. Downloads and
streaming still require a usable HTTP or HTTPS URL.

| Result | Classification | Action |
| --- | --- | --- |
| 200 with a JSON media URL (HTTP or HTTPS) | Valid secret | Continue. |
| 200 with the matching test track ID, a nonnegative duration, a restrictions array and no URL | Valid secret | Continue without granting media access. |
| 200 with HTML, malformed JSON or an invalid URL | Invalid response | Report the response problem without rotating credentials. |
| 400 with `Invalid Request Signature` | Invalid secret | Refresh bundle credentials and retry once. |
| 401 | Valid secret, missing/expired user token | Continue to token validation; do not refresh the secret. |
| 401 with an App ID rejection message | Inconclusive App ID failure | Report the mismatch; do not rotate the secret. |
| 403 | Valid secret, account/region/entitlement restriction | Continue to token validation; do not refresh the secret. |
| 404 | Inconclusive | Retry validation once; never rotate credentials for a missing test track. |
| 429 | Rate limited | During the initial credential check, retry once if the server asks for at most 5 seconds. Report longer waits immediately. |
| 5xx or transport failure | Inconclusive | Retry once; report the connection/API problem if it persists. |
| Other 400 | Inconclusive | Do not assume the signature is invalid. |

## Token and login validation

Token validation follows the session restore flow in the
[Qobuz web player 8.4.1-b002](https://play.qobuz.com/resources/8.4.1-b002/bundle.js).
It sends `POST user/login` with the form field `extra=partner`, the selected
token in `X-User-Auth-Token` and the App ID in `X-App-Id`. The token never
appears in the login URL. Login requests do not follow redirects or inherit
an earlier session's token. The password login path is separate.

A generic 401 mentioning a password on a token-only request indicates
rejection, not a confirmed expiry, wrong password or App ID mismatch.
An accepted signature does not establish that a token belongs to that app.
A successful response must be JSON with a non-empty `user_auth_token`.
When a user supplies a different token, the CLI carries a saved password across
only if the response identifies the same account. It compares user IDs when
both are available. If either ID is missing, it compares email addresses.

| Result | Classification | Action |
| --- | --- | --- |
| 200 with non-empty token | Authenticated | Store the token and its issuing App ID. |
| 200 HTML/non-JSON or empty token | Invalid response | Report a proxy/upstream response problem; do not rotate secrets. |
| 401 for the saved token | Token rejected | Sign in again with the saved password or prompt for credentials. |
| 401 for a different token supplied with `--token` | Token rejected | Report the failure and preserve the saved account. |
| 401 password login | Bad credentials | Report incorrect email/password; do not retry through another host. |
| 400/401 App ID rejection | App ID mismatch | With automatic credentials, retry once with the token's saved issuing app and verify its secret before adopting it. Skip bindings for a different token. |
| 403 | Forbidden | Report the account/region restriction; do not refresh credentials. |
| 429 | Rate limited | Return the error with the server's wait time, if available. Each password or token login makes a single attempt on this response. |
| 5xx or transport failure | Temporary failure | A proxy login may retry once against the direct API. |

Only transport and 5xx login failures use request-scoped direct fallback. This
fallback must not permanently change the client's configured API base URL.

## Rate limits and diagnostics

On HTTP 429, the client accepts `Retry-After` as a number of seconds or an HTTP
date. A past date allows an immediate retry. The initial credential check uses
its existing 500 ms delay if the header is missing or malformed. A second 429
ends the check with the new wait time. A 429 from the player page or script
also ends that request chain. The CLI and `auth doctor --json` include the wait
in the error detail. Once the client receives a 429, the status and wait time
still apply if the connection closes before the response body is complete.
In JSON mode, stdout contains a single diagnostics array on success or failure.
The CLI skips its usual version and update footer in this mode.

When authentication already fetches the public player script, the client hashes
its contents with SHA-256. A successful setup that saves the account also saves
this digest in the optional `last_bundle_sha256` field. `auth doctor` reports
whether it observed the fingerprint during this run or read it from the saved
account. The digest covers the bytes served on the route used for that request.
A run with `--nosave` or a failed account save keeps the new observation
separate from the last saved fingerprint in memory. The usual online check
determines credential validity.

## Failure behavior

- Invalid explicitly supplied app credentials produce an error; they are never
  silently replaced by automatically discovered credentials.
- 401, 403, and 429 stop quality fallback. They are not quality availability
  responses.
- `auth doctor` reports the same classifications without printing passwords,
  complete tokens, or app secrets. It is read-only and never submits a password
  or rewrites `account.json`. API requests with app or user credentials do
  not follow redirects. Media requests use a separate header set.
- Account storage uses `obf:v1:` XOR/Base64 obfuscation for local sensitive
  fields. This is not cryptographic protection against local forensic access.
