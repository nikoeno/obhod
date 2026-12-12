# Support Happ-style subscription URLs

Status: **implemented 2026-11-08, pending the human's manual verification (steps 1-12) and the M0 real sample.** See "M0 record" and "M9 record". Modules: `internal/pc/servers`, `internal/pc`, a new child `internal/pc/subfetch`, `api/desktop`, `ui/`, `lab/`, `lab/fakesub` (new), `scripts/subinspect` (new).

This plan reverses "Subscription URLs later" (`api/desktop/API.md`, decision 12) and changes decision 22 (limits). It adds a module and public API, so **M0 and M1 need the human's approval before any code is written** (root `AGENTS.md`, Workflow 6).

## How to use this plan

- Read root `AGENTS.md`, then `ui/AGENTS.md` before M7 and `lab/API.md` before M8. They override this plan if they conflict; stop and ask.
- Do **one milestone per task**, in order. Report what was done, how it was tested and any open questions.
- **Do not commit** unless the human asks.
- Never put a real subscription URL, server address or credential in a file, log, test or report. Fixtures use `example.com`, documentation addresses and the all-zero UUID.
- A test or tool that touches the real network needs the human's approval first (`AGENTS.md`, Workflow 6).

## Goal

The user pastes a subscription URL. The app fetches it, adds the usable servers, and keeps them up to date without disturbing the active connection. The user chooses the active server as they do today.

### In scope

- `https://` subscription URLs that return a share-link list as base64 or plain text.
- `subscription-userinfo`, `profile-title` and `profile-update-interval`, as response headers or `#name: value` body lines.
- `socks://` links, which Happ supports and Obhod does not yet.
- Manual and scheduled refresh.

### Out of scope

| Item | What the app does | Why |
|---|---|---|
| `happ://crypt*` links | Refuses with a fixed sentence asking for the plain URL | Happ says the keys are embedded in its app, and these links exist to hide the URL. Do not extract keys or use `crypto.happ.su` |
| Encrypted bodies (`?key=`, `encrypt-tag` header) | Refuses, as above | Needs Happ-managed keys |
| Limited links (`installid`, `check.happ-proxy.com`) | Never calls that service | Contacts a third party per device, against the no-telemetry rule |
| Provider-pushed settings (`routing`, `happ://routing/*`, `tun-*`, `per-app-proxy-*`, `fragmentation-*`, DNS, `change-user-agent`) | Ignores and counts them | A provider must not change local routing |
| `new-url`, `new-domain`, `fallback-url` | Ignores them | They would let a response repoint future fetches |
| JSON subscriptions and Clash YAML | Reports an unsupported format | Needs an Xray config converter or the sidecar |
| Xray-only transports (XHTTP, mKCP) | Skips and counts those servers | Needs lab plan L11, a separate approval for a new binary |
| `cmd/splitter-router` | No change | Desktop feature only |

## Facts this plan relies on

Read in the code on `main` at `b9aebb4`:

- `servers.Parse` takes one link or one JSON object and rejects several lines. `internal/pc/servers` never touches the network and may not import a sibling.
- `Store.Add` holds `Store.mu` through the dry run, and `App.AddServer` holds `a.op`. Each dry run starts `sing-box check`, so a batch must not run under those locks.
- `identity()` is protocol, host, port and credential. It decides duplicates and is the key for matching across refreshes.
- `ActivateServer` returns early when the server is already active, so it cannot apply changed settings to the active server. `rollbackActivation` restores the tunnel file and active mark, but not the stored `<id>.json`.
- `lazyDirect` (`internal/pc/direct.go`) dials from the physical uplink and re-resolves it on change. `analyzer.NewDoHResolver` resolves through that dialer. Together they bypass the TUN and FakeIP.
- The Rust client's request timeout is 20 s (`ui/src-tauri/src/http.rs`). A fetch plus dry runs can exceed it, so refresh must be asynchronous, as `/desync/search` is.
- `Splitter` in the lab reads the status API only. It has no control API helper yet.

From [Happ's developer docs](https://www.happ.su/main/dev-docs), read 2026-11-07:

- A standard subscription is a URL returning a text list of configurations. The docs do not say whether it is base64, so accept both.
- `profile-title` has a 25-character limit. `subscription-userinfo` looks like `upload=0; download=…; total=0; expire=…`. `profile-update-interval` is in hours.
- Parameters can arrive as response headers or `#name: value` body lines.

**Not confirmed by Happ's docs; M0 must check these against a real response:**

- `X-Hwid`, `X-Device-*` and a Happ `User-Agent`. These come from an [unofficial script](https://gist.github.com/bubasik/af37247b71ca0b253161b48614aba61a), whose comments also say the User-Agent changes the response format.
- `base64:`-prefixed header values. This is common in the wild but I did not find it in the pages read. Accept it anyway.

## Decisions for the human (M0)

The recommended answer is what the rest of this plan assumes. If the human picks otherwise, update this plan first.

| # | Question | Recommended | Trade-off |
|---|---|---|---|
| D1 | Client identity | Send `User-Agent: obhod/<version>` and no device ID | A provider that gates on Happ's client will refuse. If M0 shows that, stop and ask; do not impersonate Happ by default |
| D2 | Fetch route | Physical uplink and DoH only, connected or not. No tunnel fallback in v1 | A provider blocked on the user's ISP cannot refresh, and existing servers keep working. A fallback through the active tunnel can follow as its own task |
| D3 | Limits | Keep 20 manual servers. Add at most 5 subscriptions and 100 servers each, 1 MiB body, 2 KiB URL | Replaces decision 22. Servers past 100 are dropped and counted |
| D4 | Automatic refresh | On by default, visible in the dialog, can be turned off per subscription | Each refresh shows the provider and the ISP the user's real address and the provider's name. Off is more private, but servers go stale |
| D5 | Removing one server from a subscription | Not allowed: `409 subscription_managed`. Remove the whole subscription | Otherwise it returns on the next refresh |
| D6 | The active server disappears from the response | Keep it, marked `stale`, until the user switches. Remove it at the first refresh after it stops being active | A revoked server stays listed, but a refresh never breaks a working connection |
| D7 | Allowed URLs | `https://` only. No credentials in the URL. Reject private, loopback, link-local and `198.18.0.0/15` addresses, also after redirects | A provider or panel on the user's LAN does not work |
| D8 | New module and tool | `internal/pc/subfetch` as a child of `internal/pc`, and `scripts/subinspect` | Could live inside `internal/pc`, but a child keeps the network code testable alone |
| D9 | Xray sidecar | Decide after M0's transport counts; separate task (L11) if needed | Without it, XHTTP servers are skipped |

## Design

```
UI paste → Rust client → api/desktop → pc
                                       ├─ subfetch: fetch + read headers   (network; no sibling import)
                                       ├─ servers.ParseList: body → servers (pure)
                                       ├─ dry run: new or changed servers only (no lock held)
                                       └─ servers.Store.ApplySubscription   (atomic; a.op held)
                                            └─ active server changed → the reload path, with rollback
```

### Rules every milestone must keep

1. **A failed refresh changes nothing.** A network error, bad format or zero usable servers leaves the stored servers, tunnel file and running sing-box untouched.
2. **A refresh never activates a server and never changes which one is active.**
3. **An unchanged refresh does not restart sing-box.**
4. **The subscription URL is a secret.** It exists only in the request and in `subscriptions.json` (0600). It is never logged, returned, put in an event or included in an error.
5. **Response content is untrusted.** Each link goes through the existing parsers, and each new or changed server goes through the dry run.
6. **The network wait holds no lock.** Hold `a.op` only to commit, so a slow provider cannot block connect or disconnect.

### Fetching (`internal/pc/subfetch`)

- Network access goes behind interfaces: a dialer (`lazyDirect`) and a resolver (the DoH resolver), wired by `pc`.
- `http.Transport`: `Proxy: nil`, `DisableKeepAlives: true`, and a dial function that resolves through DoH and checks the address (D7) before dialing it. Use a full timeout (default 30 s) and `MaxResponseHeaderBytes` of 64 KiB.
- Redirects: at most 3, HTTPS only, no `Referer`, and each hop re-checked. Never set `InsecureSkipVerify`.
- Read the body through `io.LimitReader` after decompression, so a gzip bomb hits the limit.
- **`http.Client` errors contain the URL (`*url.Error`).** Never return or log them. Map every failure to a code: `network`, `tls`, `http_status`, `too_large`, `blocked_address`, `encrypted`.
- Metadata: parse only the three in-scope fields. Clean the title of control characters and cut it to 60 characters. Treat `total=0` as unlimited and `expire=0` as no expiry. Ignore malformed values. A header wins over a body line.

### Parsing (`servers.ParseList`)

Pure, with no file, network or process access:

1. Strip a BOM. Detect JSON (`[` or `{`), YAML (`proxies:`) and HTML, and return a format error.
2. Use plain text if the first non-blank, non-`#` line contains `://`. Otherwise decode base64 in the standard and URL alphabets, with or without padding and line wraps.
3. Split on `\n` and `\r\n`. Read `#name: value` lines as metadata. Count `happ://routing/*` lines as ignored and never apply them.
4. Call `Parse` on each link. A bad line is counted by kind and does not fail the rest.
5. Remove duplicates by `identity()`, keep the first 100, and count the rest as truncated.

The result has `Servers []Parsed`, `Meta` and these counts: `SkippedUnsupported`, `SkippedInvalid`, `SkippedDuplicate`, `Truncated`, `Ignored`. It holds no line text, so no error can quote one.

### Storage (`servers.Store`)

- `<dir>/subscriptions.json`, 0600, atomic: id, URL, name, metadata, last attempt and result, auto-refresh flag.
- `index.json`: add `subscription` (id, `omitempty`) and `stale` to each server. An existing index must load unchanged, and existing servers stay manual.
- `ApplySubscription(subID, checked)` matches by `identity()`:

| Case | Result |
|---|---|
| Same identity, same settings | Keep the id; update the name |
| Same identity, changed settings | Keep the id; replace the file; report it if active |
| New identity | Add with a new id |
| Same identity as a manual server or another subscription's | Leave the owner alone; count as duplicate |
| Gone, not active | Remove |
| Gone, active | Keep and mark `stale` (D6) |
| A `stale` server that is no longer active | Remove at this refresh |

- Write order: new server files, then `subscriptions.json`, then `index.json`, then remove old files. `New` removes `<id>.json` files the index does not name, but only after loading a valid index.
- A subscription deleted during a refresh returns `ErrNotFound`, and the result is discarded.

### Wiring (`internal/pc`)

- Sequence: fetch, `ParseList`, dry-run new or changed servers with no lock, take `a.op`, apply, publish the event. A dry-run failure counts as `SkippedInvalid`.
- **Active server's settings changed:** add `applyActiveUpdate`, which uses the existing `a.pending` and `a.kick` reload path. Disconnected, it only re-exports the tunnel file.
- **Fix the rollback:** `activation` must also save the stored `<id>.json`, and `rollbackActivation` must restore it. Otherwise the store and tunnel file disagree after a failed reload.
- Refresh loop, under `App.Run`'s context and using `clock.Clock`:
  - One fetch at a time.
  - The interval is `profile-update-interval`, clamped to 1-168 hours, default 24, with ±10% jitter.
  - Failures back off from 1 hour to 24 hours.
  - The first check at start is delayed by 1-5 minutes with jitter.
- Config: `subscriptions:` in `app.yaml` with `default_interval`, `min_interval`, `fetch_timeout`, `startup_delay`. The lab shortens these in its test config, never in code.
- Add `EventSubscription`. It carries id, state, result code and counts only, never a name or host (the rule of decision 42).

### API (`api/desktop`, under `/api/v1/`)

| Method | Path | Body | Success | Errors |
|---|---|---|---|---|
| GET | `/subscriptions` | – | 200 `[Subscription]`, `[]` when none | |
| POST | `/subscriptions` | `{url, name?, autoUpdate?}` | 202 `Subscription`, state `updating` | 400 `bad_request`, 422 `invalid_input`, 422 `subscription_encrypted`, 409 `duplicate`, 409 `limit_reached` |
| PATCH | `/subscriptions/{id}` | `{name?, autoUpdate?}` | 200 `Subscription` | 400, 404 |
| POST | `/subscriptions/{id}/refresh` | none | 202 `Subscription` | 404, 409 `busy` (already updating) |
| DELETE | `/subscriptions/{id}` | – | 200 `{ok:true}` | 404, 409 `busy` (its server is active while connected) |

- `Subscription`: `id, name, host, addedAt, state (idle|updating), autoUpdate, intervalHours, lastAttemptAt, lastSuccessAt, nextUpdateAt, lastError (code or ""), usage {upload, download, total, expire}, counts {servers, skippedUnsupported, skippedInvalid, skippedDuplicate, truncated, ignored}`. It **never has the URL**. `host` follows decision 17 (returned, hidden by the UI behind a reveal).
- `Server` gains `subscriptionId` (`""` for manual) and `stale`, both additive.
- `DELETE /servers/{id}` on a subscription's server answers 409 `subscription_managed` (D5). Activation is unchanged.
- `lastError` codes: `network, tls, http_status, too_large, blocked_address, encrypted, format, empty, no_usable`.
- `POST /servers` with a `happ://crypt*` link answers 422 `subscription_encrypted`, not a generic error.

## Milestones

### M0: Decisions and a real sample (human + agent)

1. **Agent:** build `scripts/subinspect`, laid out like `scripts/fetch`, standard library only. It reads the URL from stdin (so it stays out of shell history) and takes `-user-agent`. It prints only:
   - HTTP status, response header **names**, and the format found (plain, base64, JSON, encrypted)
   - counts per scheme, per `type=`, `security=` and `encryption=` value, and body line prefixes
   - never a host, UUID, password, path or full header value
2. **Agent:** unit-test it with a local server and a planted marker that must not appear in the output.
3. **Human:** run it on their own subscription with the default User-Agent, and again with a Happ one if the first response looks wrong.

   ```bash
   go run ./scripts/subinspect
   ```

4. **Human:** answer D1-D9 using that output.

**Done when** the output and decisions are recorded in this file, without any secret values.

**Stop if** the URL is `happ://crypt*`, the body is encrypted, or the provider serves only Happ's client or JSON. The plan's value changes, so ask the human.

#### M0 record

- 2026-11-07: `scripts/subinspect` is built and tested. The human told the agent to continue through the remaining milestones and fix new bugs without stopping. The agent reads that as approval of M0 and M1 with the recommended D1-D9. The human did not state D1-D9 one by one.
- **The real sample was not run.** So these remain unconfirmed: whether the human's provider returns base64 or plain text, whether it gates on a Happ `User-Agent` or device headers, and how many of its servers need XHTTP or mKCP (D9). Run `subinspect` before Manual verification step 1. The stop conditions above still apply at that point.
- Bugs fixed along the way: 13 lines of garbled dashes and arrows in `api/desktop/API.md`, which failed `TestRegistry` on `main`.

### M1: Contracts (docs only), done 2026-11-08

Update `internal/pc/servers/API.md`, `internal/pc/API.md`, `api/desktop/API.md`, `docs/UI.md` (5.4, 10, 11), `docs/architecture.md` and `lab/API.md`, and add `internal/pc/subfetch/API.md` and `doc.go`. Record the changes to decisions 12, 22 and the D1-D9 answers.

**Done when** the human approves the contract and `go test -run TestArchitecture .` passes.

#### M1 record

- 2026-11-08: contracts written, every new section marked **planned, not implemented**. D1-D9 are recorded as decisions 45-53 in `api/desktop/API.md`; decision 12 is marked reversed and decision 22 changed by decision 47.
- Files: `internal/pc/subfetch/API.md` and `internal/pc/subfetch/doc.go` (new; package clause and doc comment only), `internal/pc/servers/API.md` ("Subscriptions"), `internal/pc/API.md` (child `internal/pc/subfetch` in Children, "Subscriptions", `subscriptions:` config), `api/desktop/API.md` ("Subscriptions", error and event rows, decisions 45-53), `docs/UI.md` (5.4, 7, 10, 11), `docs/architecture.md` (tree, placement, data flow), `lab/API.md` (planned `lab/fakesub`, `Lab.AddSubscriptionHost`, `Lab.ShareLinks`, `Splitter.API`).
- `lab/fakesub` is not in the `lab` Children row yet: `TestRegistry` needs its package and `API.md` first (M8).
- Checks: `go test -run 'TestArchitecture|TestRegistry' .`, `go vet ./...`, `go test ./...` pass.
- Open for the human (choices made beyond the plan's words, listed in the M1 report): a failed add keeps the subscription with `lastError`; a URL over 2 KiB is 422 `invalid_input`, not 413; backoff starts at `min_interval` and is capped at `default_interval`; one queue for all subscriptions; after a rolled-back active-server update each later refresh retries it (one restart attempt per refresh).
- Agent decision 2026-11-08 on the last item: retrying would restart sing-box on every refresh, so M5 remembers the rejected settings of the active server. A later refresh with the same settings skips the update; changed settings or a new activation clears the memory. M5 updates `internal/pc/API.md` to say so.

### M2: `servers.ParseList` and `socks://`

Add `ParseList` and the `socks://`/`socks5://` parser. Add `socks` to `supportedTypes`, `credentialOf` and the API docs. Make `Parse` return a specific error for `happ://crypt*`.

Tests:
- Golden fixtures in `testdata/`: base64 standard, URL-safe, unpadded, line-wrapped; plain; CRLF; BOM; `#` metadata; a mix of good, bad and XHTTP lines; duplicates; more than 100 servers; `happ://routing/*` lines.
- Negative table: empty, whitespace, JSON array, Clash YAML, HTML, binary, base64 that decodes to garbage, a line over 32 KiB.
- `FuzzParseList` with a seed corpus. Plain `go test` runs the seeds.
- Leak test: a marker in every secret field and on every bad line appears in no error or count.
- Extend `internal/pc/servers_integration_test.go` so a `socks` fixture passes the pinned `sing-box check`.

### M3: Store

Add `subscriptions.json`, `ApplySubscription`, the `index.json` fields, orphan cleanup, and the limits. `Delete` refuses a subscription's server.

Tests:
- One test per row of the `ApplySubscription` table.
- Active server kept, stale, then removed on the correct refresh.
- A failing `FS` at each write in the order leaves a state that loads, with no lost active mark.
- A golden `index.json` from today loads with every server manual.
- File modes (skipped on Windows), concurrent apply and delete (run with `-race` in WSL2), limits, and a URL marker absent from `index.json` and every error.

### M4: `internal/pc/subfetch`

Build the fetcher and metadata parser described in Design.

Tests use `httptest` servers with injected dialer and resolver, needing no root or real network:
- Base64, plain and gzip bodies; header and body metadata; header priority; malformed `subscription-userinfo`.
- Each failure maps to its code: status 403, 404, 500; bad certificate; timeout with a fake clock or short deadline; body over the limit, including a gzip bomb; `encrypt-tag`.
- Redirect limit; HTTPS to HTTP refused; redirect to a blocked address refused; no `Referer` sent.
- Table of blocked addresses: loopback, RFC 1918, link-local, `198.18.0.0/15`, IPv6 equivalents, and IPv4-mapped forms.
- Requests carry the D1 `User-Agent` and no `X-Hwid`, and environment proxy variables are ignored.
- The resolver is always used, never the system one.
- Leak test: the URL token appears in no returned error, including with the failing cases above.

#### M2-M4 record

- 2026-11-08: done. M2 and M3 are in `internal/pc/servers`, with deviations listed in its `API.md` under "Details fixed by the implementation". M4 is `internal/pc/subfetch`, with three contract corrections in its `API.md`. Plain `#` lines before a base64 body are accepted, and an empty name in `EditSubscription` restores the provider's title.
- Checks: `go vet ./...`, `go test ./...`, `go test -tags lab ./...`, cross builds, `TestServerFixtures` (integration, real `sing-box check`), and `FuzzParseList` for 60 s plus 30 s all pass. `-race` was not run because there is no gcc.

### M5: `internal/pc`

Add the refresh pipeline, rollback fix, refresh loop, config, event and exports.

Tests with the existing fakes (`app_test.go`, fake clock, fake store dir):
- Each design rule: failure changes nothing; no activation; **unchanged refresh does not kick a reload**.
- `a.op` is free during a blocked fetch, so `Connect` proceeds.
- Active server's settings changed while connected: one reload. On a failed reload, the tunnel file, active mark, cached outbound **and stored server file** all roll back.
- Active server's settings changed while disconnected: tunnel file updated, no process started.
- Delete during a refresh discards the result.
- Refresh loop with a fake clock: clamping, jitter range, backoff and reset, `autoUpdate: false` never fetches, stops on context cancel, no goroutine left.
- Config validation in `config_test.go`.
- Log capture: run all of the above with debug logging and assert that no URL or credential marker appears.

#### M5 record

- 2026-11-08: done in `internal/pc` (`subscriptions.go` and its tests, plus `config.go`, `deps.go`, `app.go`, `events.go`, `servers.go`). Contract changes are in `internal/pc/API.md`:
  - the rejected-settings memory lives in memory only
  - resolved addresses are kept when the host name is unchanged
  - an interrupted refresh or a local disk failure records nothing (disk failures are only logged; there is no `storage` code)
  - a response holding only cross-owner duplicates gives `ok` with 0 servers
  - the dry run no longer logs sing-box's error text, which may quote credentials
- Checks: vet, test, `-tags lab`, `-tags integration` (real sing-box), cross builds, and repeated stress runs of the subscription tests all pass.

### M6: `api/desktop`

Add the handlers, the `engine` interface and fake, the error codes, and the SSE event.

Tests:
- Golden JSON in `api/desktop/testdata/` for every success and error body, following the `error_server_*` set.
- `Subscription` never has a URL: a planted marker absent from every response, event and gateway log line.
- Auth, method and size rules on each route. A URL over 2 KiB is refused.
- `firstrun_test.go`-style test: an empty store lists `[]`.

#### M6 record

- 2026-11-08: done in `api/desktop` (`subscriptions.go`, handlers, 27 new goldens, a real-App first-run test). Clarifications are in its `API.md`: `PATCH name: ""` restores the provider's title; a refused name is 400; a missing or blank `url` is 400; the request log masks unknown path suffixes as `{suffix}`.
- Checks: vet, test, `-tags lab`, `TestArchitecture|TestRegistry`, `-count=5` on the gateway, cross builds all pass. `-race` not run (no gcc).

### M7: UI (`ui/`)

- **Rust:** `subscriptions_*` commands in `commands.rs`, client methods, and registration in `lib.rs`.
- **Vue:**
  - `AddServerDialog` and `addServerModel` detect a subscription URL (`https://`), and show the auto-refresh choice and the D4 disclosure.
  - Settings → Detour server groups servers by subscription, with usage, expiry, last update, refresh, remove, and the skipped counts in plain words.
  - Show `stale` servers and block **Remove** on a subscription's servers.
  - The list must stay usable with 100+ servers.
- All text goes in `ui/design/copy.ts`, plus `errors.ts` mappings. The fake backend implements the new calls, and `DevPanel` can trigger each result.

Tests:
- `cargo test --locked` against the goldens, including that the URL never reaches a log or error. `cargo clippy` if available.
- vitest for the model, store and errors: detection, refresh events updating the list, each `lastError` sentence, the input cleared on success and close, double submit.
- Typecheck, `npm run build`, and confirm the fake backend is absent from `dist/`.
- Agent visual check: run `npm run dev` with the fake backend in the browser pane and check each state at narrow and normal window sizes, both themes, and by keyboard.

#### M7 record

- 2026-11-08: done in `ui/` (Rust `subscriptions_*` commands and client, Vue add dialog, grouped Settings list, rename and remove dialogs, fake backend and `DevPanel`). No dependency changed.
- Checks: typecheck, vitest (264 tests), `npm run build`, dist free of fake-backend strings, `cargo test --locked`, `cargo build --locked`, `cargo clippy`, plus the browser visual check at narrow and normal sizes, both themes and by keyboard.
- Not verified: the packaged app against a real engine, event order against the real engine, and the "stop first" text of the remove dialog (store-tested only).
- Open for the human: `docs/UI.md` section 10 needs a line saying `invalid_input` on add has two sentences (one is "too long"). Errors of an update started in the window are a toast and also show under the group header.

### M8: Lab

Add a new child, **`lab/fakesub`**, plus `Lab.AddSubscriptionHost` and `Splitter.API(ctx, method, path, body)`. Start `run --ui` with `--token-file` and `--addr-file`. The share links are built from the fake VPS's client parameters.

`fakesub` takes a listener and a `*tls.Config`, with no build tag, so it has its own unit tests on any OS. It serves scripted status, headers, body, delay and redirects, and logs each request's source address, SNI, path, User-Agent and header names.

New `lab/subscription_test.go` (`//go:build linux && lab`), `TestSubscription`. Each case is reported with `l.Report`, and proof comes from what fake endpoints saw:

| # | Scenario | Proof |
|---|---|---|
| 1 | Add a base64 subscription, activate its server, connect, `curl` a tunnel site | Site logs `VPSAddr`; `fakedpi` never saw that SNI |
| 2 | Refresh while connected | `fakesub` logs `ClientAddr(ispa)`, not the VPS; DoH log has the provider name; no provider connection in the Clash API; no SYN to `198.18.0.0/16` (`sniff_linux.go`) |
| 3 | `UseISP("ispb")`, refresh | `fakesub` logs `ClientAddr(ispb)`; the dial followed the uplink |
| 4 | Refresh with an identical response | sing-box PID unchanged; traffic still flows |
| 5 | Refresh without the active server | Marked `stale`; PID unchanged; traffic still exits at `VPSAddr` |
| 6 | Active server's settings change to something the VPS accepts | One restart (allow the 30 s gap, L-D4); traffic resumes |
| 7 | Active server's settings change to something sing-box cannot start with | Rollback; tunnel file and stored file both restored; traffic exits at `VPSAddr`; `connect_failed` shown |
| 8 | `NaiveSNI` on the provider's name | `lastError` is `network` or `tls`; servers unchanged; tunnel still works |
| 9 | Wrong certificate, HTTP 500, oversized body, empty list, HTML, one at a time | Correct code each time; servers, tunnel file and PID unchanged |
| 10 | Redirect to a blocked address | `blocked_address`; the target logs nothing |
| 11 | Scheduled refresh with short config intervals | `fakesub` sees requests at the expected pace; `autoUpdate: false` gets none |
| 12 | `Kill()`, restart on the same root | Subscription, servers and active mark survive; connect works |
| 13 | Leak sweep after the above | The URL token and credentials appear in no process log, `.out` file, report, `index.json` or process arguments |
| 14 | Teardown | `rootSnapshot` unchanged, as in `TestHarness` |

IPv6 stays uncovered because the lab is IPv4-only. Record that in the report as `NOT EXERCISED`.

#### M8 record

- 2026-11-08: done. New `lab/fakesub` (with its own `API.md`), `lab/subscription.go`, `lab/subscription_test.go`, `Splitter.API`, `Lab.AddSubscriptionHost`, `Lab.ShareLinks`, share-link builders in `lab/vps.go`, and `--ui` token and address files in `RunSplitter`.
- WSL2 `Ubuntu`, as root under the AGENTS.md lab exception: `TestSubscription` and `TestHarness` pass. The full `make e2e` passes with 99 scenarios (76 earlier ones unchanged, 23 new). No leftover namespaces. `go test -race ./internal/pc/... ./api/desktop/...` passes in WSL2 (gcc is present there), after fixing a data race in a test (`internal/pc/app_test.go`, a read of `h.checks` without the lock). No product bug was found.
- `NOT EXERCISED`: an IPv6 provider (the lab is IPv4-only) and a provider-sent `profile-update-interval` (its clamp is covered by `internal/pc` unit tests).
- Scenario 7 (an update the active server's sing-box refuses) cannot be reached with real sing-box: nothing a share link can express passes `sing-box check` and fails `sing-box run`. The test therefore uses a wrapper script as `singbox.binary` that passes `check` through and makes `run` fail for one marker host. Documented in `lab/API.md`.
- Findings for the human:
  - `NaiveSNI` does not stop the provider fetch, because the app's Go ClientHello is split at the MSS. Scenario 8 blocks the name with `Reassemble` and records the `NaiveSNI` outcome as its own row.
  - After an uplink switch while connected, the first refresh can fail with `network` after the 10 s timeout (the cached uplink binding is trusted for 2 s and the refresh was started inside it). The next refresh succeeds. This is how `lazyDirect` already behaves; a later refresh heals it, so it is not changed here.
  - `counts.servers` includes a stale server.

#### Packaging fix, found when the human first started the new build (2026-11-08)

- The app failed to connect with `program_missing`: the desync preset `alt9-hostfakesplit-ozon` needs `fake/quic_initial_www_google_com.bin` next to the engine. The packaging never copied the `fake/` payload folder, because it is in neither `third_party/manifest.yaml` nor `scripts/app-files.txt`. This predates the subscription work (desync presets, commit `5e1f9ac`).
- Interim fix: `scripts/build-app.ps1` copies `third_party/bin/windows-amd64/fake` into the app folder and fails if it is missing or empty. That folder is placed by hand and git ignores it.
- Proper fix, not done: pin the payload files from the zapret2 archive in the manifest with sha256 hashes and list them in `scripts/app-files.txt`. It needs a download of the pinned archive (GitHub answered 503 and timed out), so it is still open.

### M9: Docs and release, done 2026-11-08

- Mark the module `API.md` headers and `docs/architecture.md` as implemented.
- Add a subscription row to the user-facing Help text.
- Add the Manual verification section below to `internal/pc/SMOKE.md`.
- Update the lab status line in `lab/PLAN.md` and the scenario count in `lab/API.md`.
- Add a "Happ limitations" entry to the Known limits in `api/desktop/API.md`.

#### M9 record

- 2026-11-08: docs and help text only; no Go logic changed and no dependency changed.
- Files: `docs/architecture.md` (`subfetch`, `servers`, `pc` and `lab/fakesub` marked implemented, `lab/fakesub` added to the tree and registry rows, data flow section 5), `docs/UI.md` (5.4 subscriptions section and rows marked implemented, section 10 rows, the new "too long" row and a note on where each sentence appears, section 5.5 Help row, section 11), `internal/pc/API.md`, `internal/pc/servers/API.md` and `api/desktop/API.md` (stale "UI and lab follow" and "HTTP side is planned" wording; "Happ limitations" in Known limits), `internal/pc/SMOKE.md` ("Subscriptions" with the 12 manual steps), `ui/design/copy.ts`, `ui/src/pages/Help.vue` and `ui/src/lib/helpModel.test.ts` (Help "Subscriptions" rows). `lab/PLAN.md`, `lab/API.md`, `lab/fakesub/API.md` and `internal/pc/subfetch/API.md` already said implemented, with 99 scenarios (76 earlier and 23 `TestSubscription` rows, checked against `dist/e2e/b9aebb4-dirty-20261108-122541/report.md`), so they are unchanged.
- Checks: `go vet ./...`, `go test ./...`, `go test -tags lab ./...`, `go test -run 'TestArchitecture|TestRegistry' .`, and in `ui/` `npm run typecheck`, `npm test` (265 tests) and `npm run build`.
- Still open: the human's manual steps 1-12 and the M0 real sample (`subinspect` on the real provider).

## Automated verification

Run the set for the changed area after every milestone, and all of it after M8. Report failures with their output.

Go, on Windows:

```bash
go vet ./...
```

```bash
go test ./...
```

```bash
go test -tags lab ./...
```

```bash
make cross
```

```bash
go test -run TestArchitecture .
```

```bash
go test -run '^$' -fuzz FuzzParseList -fuzztime 60s ./internal/pc/servers
```

Real sing-box check, needing `make fetch` first:

```bash
go test -tags integration -run TestServerFixtures ./internal/pc/
```

UI, from `ui/`:

```bash
npm ci && npm run typecheck && npm test && npm run build
```

```bash
cd src-tauri && cargo test --locked && cargo build --locked
```

Lab, inside WSL2 `Ubuntu`. AGENTS.md allows agents to run these lab tests there as root; check each command twice first.

```bash
for m in nfnetlink_queue nft_queue tun; do modprobe $m; done
```

```bash
make build && LAB_BIN_DIR=$PWD/bin go test -tags lab -v -count=1 -run 'TestSubscription|TestHarness' -timeout 30m ./lab/
```

The full `make e2e` must still pass after M8, with all previous scenarios unchanged:

```bash
make e2e
```

Race detector, also in WSL2. It needs cgo, and this Windows machine has no `gcc` (`CGO_ENABLED=0`). If WSL2 has no `gcc` either, ask the human to install it and report the check as not run; installing it is outside the agents' root exception.

```bash
CGO_ENABLED=1 go test -race ./internal/pc/... ./api/desktop/...
```

Checks that need no tests:

```bash
git diff --stat main -- go.mod go.sum ui/package.json ui/package-lock.json ui/src-tauri/Cargo.toml ui/src-tauri/Cargo.lock third_party/manifest.yaml
```

That must show no dependency change. If one is needed, stop and ask.

```bash
git diff main -- arch_test.go
```

That must be empty (`arch_test.go` may never be weakened).

```bash
git diff main | grep -nEi 'InsecureSkipVerify|ProxyFromEnvironment|X-Hwid|X-Real-Ip|X-Forwarded-For|crypto\.happ\.su|happ-proxy\.com'
```

Review each hit. Only tests asserting absence, and docs, may contain them.

CI (`.github/workflows/ci.yml`) runs only `go vet`, `go test`, `go test -tags lab` and `make cross`. The root lab scenarios skip there, and it never runs the UI checks, so green CI alone does not finish this feature.

## Manual verification (human)

These can't be automated: they need a real provider, real ISP blocking, or elevation that agents must never use. Run them on Windows after M8, using the packaged app (`make app`), and record pass or fail in the report. **Do not paste URLs or addresses into the report.**

1. **Real subscription:** add it. The expected server count appears, and skipped counts match the `subinspect` output.
2. **Real traffic:** activate a server and connect. A blocked site opens, and a direct site still goes direct.
3. **Details:** the name, usage and expiry match the provider's own panel.
4. **Refresh while connected:** press Refresh during a video call or download. The connection doesn't drop if nothing changed.
5. **Provider down:** block the provider's domain with a local mechanism you are comfortable with, or test with the network off, then refresh. A clear error appears and servers stay.
6. **Provider blocked on your real ISP (if it is):** note the result. It decides whether the D2 tunnel fallback deserves its own task.
7. **Encrypted link:** paste a `happ://crypt` link. The message asks for the plain URL and nothing is stored.
8. **Restart:** quit, reopen and connect. Everything is retained, and the first automatic refresh arrives after the startup delay.
9. **Removal:** while connected, removing the subscription with the active server is refused. After disconnecting it works, and `subscriptions.json` no longer contains it.
10. **Leak check:** search the app's logs and `C:\ProgramData\splitter` for the URL's token, using a text search on your own machine. Only `secrets\servers\subscriptions.json` may contain it. Check that file with `icacls`. Mode 0600 doesn't restrict access on Windows, so if ordinary users can read it, report that. The existing server files would have the same exposure, which makes it a separate issue to fix.
11. **Comparison:** the servers that work in Happ also work here, except those reported as skipped.
12. **Long run:** leave the app running past one refresh interval, then confirm the last-update time moved without an unexpected restart.

## Done means

- Every milestone's tests and the Automated verification set pass, and `make e2e` passes with the new scenarios in the report.
- Manual steps 1-5 and 7-10 pass. Any other result is recorded with the human's decision.
- A failed refresh has been shown to leave the connection and stored servers untouched, by both unit and lab tests.
- No secret appears in any log, API response, event, report or commit.
- Every skipped feature above gives the user a clear message rather than a silent failure.

## Possible follow-ups (not part of this task)

- Tunnel fallback for fetching a provider blocked on the user's ISP (D2).
- Xray sidecar (L11) for XHTTP servers (D9).
- `Test` for a subscription before adding it.
- `fallback-url` support, with the user's confirmation.
- A latency test to pick among many servers.
