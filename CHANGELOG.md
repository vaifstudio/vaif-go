# Changelog

All notable changes to this module are recorded in this file. The module
follows [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## 1.0.0 (12/19/2026)

First release under the module path `github.com/vaifstudio/vaif-go`.

Requires Go 1.27.5 or later (the `go` directive in `go.mod`). The only
direct dependency is `github.com/gorilla/websocket`
v1.5.4-0.20240701034025-d67f41855da4, the first commit that fixes
GO-2026-6278 (a weak random source for the WebSocket mask key). v1.5.3
reverted the v1.5.1 code that had the fix, v1.5.2 is retracted, and no later
release is tagged, so the module requires that commit. It brings `golang.org/x/net`, required at v0.64.0 so
that no version with a known advisory is selected.

### Client

- `NewClient(projectID, apiKey, ...Option)` creates a client for one project.
  `NewPlatformClient(...Option)` creates a client for platform operations,
  authenticated with a console session passed through `WithSession`.
- Options: `WithBaseURL`, `WithTimeout`, `WithRetryPolicy`, `WithHTTPClient`,
  `WithHeader`, `WithServerSignInKey`, `WithLocalDevelopment` and
  `WithSession`.
- A `Client` is safe for concurrent use. Every call takes a `context.Context`,
  and each HTTP attempt has its own timeout (30 seconds by default).
- A printed `Client`, in any `fmt` verb, shows only its project ID and base
  URL, never the project API key or the server sign-in key.
- The base URL must use HTTPS. Plain HTTP is accepted only for `localhost`,
  `127.0.0.1` and `::1`.
- `DefaultRetryPolicy` retries GET, HEAD and OPTIONS requests, and calls
  marked idempotent, on 429, 500, 502, 503 and 504 responses and on network
  errors: up to 3 retries, with exponential backoff from 1 second to
  30 seconds, jitter, and `Retry-After` honored on 429. A request of any
  method is retried when it failed before a connection was opened. `NoRetry`
  disables retries.

### Auth

- End-user accounts: `SignUp`, `SignIn`, `VerifyMFA`, `SignOut`, `GetUser`,
  `RequestPasswordReset` and `ResetPassword`.
- MFA management: `EnrollMFA`, `ConfirmMFA`, `DisableMFA` and
  `RegenerateMFACodes`.
- OAuth sign-in: `GetOAuthSignInURL` builds the provider URL with an S256
  PKCE challenge, and `ExchangeOAuthCode` completes the sign-in.
- Sessions are held in memory. Access tokens are refreshed 30 seconds before
  they expire and once after the API rejects one with a 401 response, and
  concurrent refreshes share a single request. After a 401, the request is
  sent again only with the session it carried, refreshed: if the user signed
  out or another session was set while it was in flight, the 401 is returned.
  A refresh that completes after `SignOut` or `SetSession` does not replace
  the newer state, and one that completes after `SignOut` revokes the refresh
  token the server issued to it.
- `SignOut` clears the session locally, then asks the server to revoke every
  session of the user. It sends the refresh token with the access token, so it
  works after the access token has expired.
- `OnSessionChange`, `SetSession`, `MarshalSession` and `UnmarshalSession`
  persist and restore a session.
- On a platform client, `Auth.SignUp` and `Auth.RequestPasswordReset` return
  an `*Error` with code `CONSOLE_ONLY` before any request is sent
  (`IsConsoleOnly`, `ErrConsoleOnly`). VAIF Studio accounts are created and
  reset in the console.

### Magic links and the server sign-in key

- Same-browser magic links (PKCE S256). `Auth.SendMagicLink` sends only the
  S256 challenge of a new verifier and returns the flow ID and the verifier,
  which the server keeps in the person's own session. `Auth.ExchangeMagicLink`
  posts the code from the callback page's fragment, or the 6-digit code from
  the email with its flow, together with the verifier to
  `POST /projects/{projectId}/auth/magic/token`, the only place a link
  becomes a session. `Auth.BeginMagicLinkConfirm` starts the flow for a link
  sent from the console. No URL carries an access token or a refresh token.
- `NewMagicLinkCallbackPage` serves the callback page: no loaded resources,
  one inline script under a per-response CSP nonce that reads the fragment
  only and removes it before its first request. `ReadMagicLinkCallback`
  checks the exchange request: a JSON POST whose `Origin` is the app's origin
  and whose `Sec-Fetch-Site`, when present, is `same-origin`.
- `RequireSameOrigin` applies the same `Origin` and `Sec-Fetch-Site` check to
  the app's endpoint that sends a link and to the one that takes the 6-digit
  code (`CROSS_SITE_REQUEST`), so that another site cannot submit the
  sign-in form with its own address and sign the person in to its account.
  It reads headers only.
- `MagicLinkFlow`, `MagicLinkConfirm`, `MagicLinkExchange` and
  `MagicLinkCallback` print, with `fmt` in any verb or with `log/slog`,
  `[redacted]` in place of a code, verifier, flow ID or continue URL
  (`Format` and `LogValue`), so that logging one shows none of them.
  `encoding/json` still writes every field.
- Both checks compare `Origin` with `appOrigin` as a browser writes it: scheme
  and host in lower case, an internationalized host in punycode, no default
  port. An `appOrigin` of `https://bücher.example` accepts
  `Origin: https://xn--bcher-kva.example`. A final `/`
  (`https://app.example.com/`) is the origin's empty path and is accepted, as
  the Python, Java and C# SDKs accept it; any other path is `ErrInvalidArg`.
- `IsRetryableMagicLinkError` tells the server whether to keep a flow for
  another try (an error returned before any request, a network error, a
  refusal of the server sign-in key or of the end-user address that the API
  answers before the route runs: 401 `INVALID_API_KEY`, a
  `SERVER_SIGNIN_KEY_` code or 400 `INVALID_END_USER_IP`, a 429 or a 5xx).
  The other-device copy is exported as `MagicLinkOtherDeviceTitle`,
  `MagicLinkOtherDeviceBody` and `MagicLinkOtherDeviceAction`.
- The server sign-in key is read from `VAIF_SERVER_SIGNIN_KEY` or
  `WithServerSignInKey`. `NewClient` refuses a value that is not `vk_sgn_`
  followed by 48 lowercase hex characters (`INVALID_SERVER_SIGNIN_KEY`, without
  the value) and refuses the key as the project API key. The key is sent in
  `x-vaif-key`, in place of the project key, only on the 11 end-user sign-in
  routes and only with the end user's public IP address in
  `X-VAIF-End-User-IP` (`MagicLinkSendOptions.EndUserIP`,
  `MagicLinkExchange.EndUserIP` or `ContextWithEndUserIP`). Those requests
  carry no `x-api-key`, `apikey` or `Origin` header.
- A private, loopback, link-local or unique-local end-user address counts as
  none, and the magic-link calls refuse before any request without the key
  (`SERVER_SIGNIN_KEY_REQUIRED`) or a usable address
  (`END_USER_IP_REQUIRED`). `WithLocalDevelopment()` lifts both rules, and
  only when the base URL's host is `localhost`, `127.0.0.1` or `::1`; a local
  base URL alone does not.
- The transport applies the same checks to every magic-link send and
  exchange, so the generated `PostProjectsByProjectIdAuthMagicSend` and
  `PostProjectsByProjectIdAuthMagicToken` refuse, before any request, without
  the key (`SERVER_SIGNIN_KEY_REQUIRED`, also for a project other than the
  client's) or a usable address (`END_USER_IP_REQUIRED`), and refuse a send
  whose `redirectUrl` fails the checks of `SendMagicLink`
  (`INVALID_REDIRECT_URL`).
- A 429 with code `SERVER_SIGNIN_KEY_RATE_LIMITED` or `RATE_LIMITED` on a
  sign-in route is returned with `RetryAfter` set and is not retried. A
  refresh refused because of the key (`INVALID_API_KEY` or a
  `SERVER_SIGNIN_KEY_` code) keeps the session.

### Database

- `Client.From(table)` returns an immutable `Query`.
- Filters: `Eq`, `Neq`, `Gt`, `Gte`, `Lt`, `Lte`, `Like`, `ILike`, `In` and
  `Where`. Shaping: `Select`, `Order`, `Limit`, `Offset` and `Range`.
- Reads: `List`, `ListInto`, `First`, `Paginate`, `Get`, `GetInto` and
  `Count`. Writes: `Insert`, `InsertMany`, `Upsert`, `Update` and `Delete`.
- Invalid arguments are returned as `ErrInvalidArg` by the call that sends
  the request; the builder methods do not panic.

### Storage

- `Upload` and `Download` request a signed URL from the API and send or read
  the bytes directly at the object store. The API key, the session token and
  `WithHeader` headers are not sent to that URL.
- A signed URL that is not HTTPS (plain HTTP only for `localhost`,
  `127.0.0.1` and `::1`) is refused with code `INSECURE_STORAGE_URL` by
  `Upload`, `Download`, `CreateSignedURL` and `CreateSignedUploadURL`. The
  signed URL is not included in any error.
- `Download` reads an object into memory and refuses objects larger than
  64 MiB with `ErrBadResponse`.
- A redirect, such as the one the API's `GET /storage/download` route sends,
  keeps only the `Accept`, `Accept-Encoding`, `Accept-Language`,
  `Content-Type`, `Range` and `User-Agent` headers once it leaves the origin
  of the first request: never the API key, the session token, cookies or any
  other header the client or the caller set. A redirect to a URL that is not
  HTTPS is refused with code `INSECURE_REDIRECT`. A network failure after a
  redirect to another origin returns `ErrNetwork` with the message "could not
  reach the object store", and the error does not include the query or
  fragment of the URL that failed.
- `CreateSignedURL` and `CreateSignedUploadURL` return signed download and
  upload URLs; `List` and `Delete` list and remove objects and require
  platform authorization.

### Functions

- `Invoke` calls a deployed function with a method, path, query parameters
  and headers. An invocation is not retried after it may have reached the
  server unless `InvokeOptions.Idempotent` is set.
- A 401 the function returned (the response carries `X-Vaif-Run-Id`) is
  returned to the caller and does not refresh the session or run the function
  again. Only a 401 from the API, which refuses the access token before the
  function runs, refreshes the session and sends the invocation once more.

### Realtime

- `Realtime.Subscribe` streams a table's database changes over
  `/realtime/ws`, with server-side filters and column lists.
- Credentials are sent in the first frame, not in the URL. The socket uses
  `wss`; `ws` is accepted only for `localhost`, `127.0.0.1` and `::1`, and any
  other scheme is refused with code `INVALID_REALTIME_URL` before a token is
  read.
- Errors from `Subscribe` and `Next` are `*Error` values: a closed or failed
  connection matches `ErrNetwork`, and a silent connection or a missing
  acknowledgment matches `ErrTimeout`.
- Presence, broadcast and automatic reconnection are not included. After an
  error, call `Subscribe` again.

### VAIF Verament

- `Client.Verament(accountToken)` returns a `BlueprintClient` with `Chat`,
  `Replan`, `PlanWithDefaults`, `ConfirmPlan`, `QueueConfirmPlan`, `GetJob`,
  `CancelPlan` and `GetSession`.
- Engine tiers (`TierLite`, `TierStandard`, `TierMax`) and effort levels
  (`EffortQuick`, `EffortBalanced`, `EffortDeep`, `EffortExtended`).
  `BlueprintEngineOfferFrom` reads the offer returned when a requested engine
  is above the plan.

### Generated operations

The generated methods and types follow the API's OpenAPI description and
change when the API changes them; the changelog lists each such change.

- `Client.Operations` has 909 methods generated from the VAIF Studio OpenAPI
  description, with typed JSON responses, binary responses and server-sent
  event streams. A failed read of an event stream's body returns an `*Error`
  matching `ErrNetwork` or `ErrTimeout`. `OperationsTable` describes them, and
  `UngeneratedOperations` lists the 162 operations without a generated method
  and the reason for each.
- Project insights (contract change of 11/01/2026): `GetProjectsByIdInsights`
  (`GET /projects/{id}/insights`) answers the checks VAIF computes from the
  project's own data, with no model call and no credits: `source` is always
  `rules`, `cached` and the `refresh` parameter are gone, and `analysis` is
  the last Verament analysis or null. The row-rules check and `analysis` are
  returned to developers and above only. New:
  `GetProjectsByIdInsightsAnalysisEstimate`
  (`GET /projects/{id}/insights/analysis/estimate`) prices an analysis, and
  `PostProjectsByIdInsightsAnalysis` (`POST /projects/{id}/insights/analysis`)
  runs one, charged like any Verament request.
  The answer's `scope` says what it covers, by the caller's role on that
  project: `all` (the row-rules check and `analysis`) or `usage` (Verament
  credit use only).
- Staff-only operations are not generated, including the ones outside
  `/admin`. The 117 operations the API answers only for VAIF platform staff
  are listed as `platform staff only`: every operation under `/admin/*` and
  `/auth/impersonate/*`, plus feature flags (`/flags`), enterprise contract
  and invoice writes and `GET /ai/copilot/stats`.

### Errors

- Every API and network failure is an `*Error` carrying `Status`, `Code`,
  `Message`, `Details`, `RequestID`, `RetryAfter` and `Body`.
- Each `*Error` matches one sentinel through `errors.Is`: `ErrValidation`,
  `ErrAuth`, `ErrNotFound`, `ErrConflict`, `ErrRateLimited`, `ErrServer`,
  `ErrRequest`, `ErrNetwork`, `ErrTimeout` (which also matches `ErrNetwork`),
  `ErrInvalidArg`, `ErrBadResponse` or `ErrConsoleOnly`. A canceled context
  still matches `context.Canceled` or `context.DeadlineExceeded`.

### Earlier versions

Versions 0.1.0 and 0.1.1 were published under the module path
`github.com/vaifllc/vaif-go` and call API routes that are not served. Their
tags remain in this repository, and `go.mod` retracts them. Version 1.0.0
replaces them.
