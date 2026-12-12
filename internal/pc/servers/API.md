# Module: servers

| Field | Value |
|---|---|
| Path | internal/pc/servers |
| Kind | child |
| Binary | – |
| Purpose | parses, validates, stores and activates tunnel servers (share links and raw sing-box outbound JSON) |
| Consumers | internal/pc |
| Children | – |
| Uses libs | – |
| Build tags | – |
| Status | implemented (ADR 0004 milestone 4; contract approved by the human 2026-10-31, decisions 12-23 in `api/desktop/API.md`); subscriptions (`ParseList`, `socks://`, `subscriptions.json`, `ApplySubscription`): implemented 2026-11-08 (`docs/tasks/09-happ-subscriptions.md` M2-M3, contract below, decisions 45-53); wiring in `internal/pc`: implemented 2026-11-08 (M5) |

## Responsibility

The UI must add a tunnel server without hand-editing files. This module **parses** an input into a sing-box outbound, **validates** it, **stores** it and keeps the **active** mark. It never touches the network, the running sing-box or the `tunnel` secret file by itself: `internal/pc` wires it (the dry run, the copy to the `tunnel` file, the reload) and `api/desktop` maps HTTP onto `pc`. It imports no sibling; the dry run is injected.

Engines: only `singbox` in v1. The `engine` field is reserved for `xray` (transports sing-box lacks, for example XHTTP): the Xray sidecar is lab plan L11, a new third-party binary, and **not** part of this milestone. Anything that needs it is rejected as `unsupported_protocol`.

## Public API

```go
package servers

const (
    MaxServers    = 20
    MaxInputBytes = 32 << 10
    MaxNameRunes  = 60
    EngineSingBox = "singbox"
)

// Server is the non-secret summary. It never has a key, UUID, password, the link or the outbound.
type Server struct {
    ID, Name string
    Protocol string // sing-box outbound "type": vless | vmess | trojan | shadowsocks | hysteria2 | tuic
    Host     string
    Port     int
    Engine   string // "singbox" now; "xray" later
    AddedAt  time.Time
    Active   bool
}

// Parse is pure: a share link or one raw outbound JSON object -> outbound + non-secret summary.
func Parse(input string) (Parsed, error)
type Parsed struct {
    Outbound json.RawMessage // what singbox.Outbounds.Tunnel takes; the "tag" is dropped (singbox.Generate sets it)
    Protocol, Host string
    Port     int    // for hysteria2 with only port ranges: the first range's start
    Engine   string
    Name     string // from the link's fragment (cut to 60 characters); "" when there is none
}

// Checker is the dry run: pc renders a full config with the candidate as the tunnel outbound
// (singbox.Generate) and runs singbox.Check. nil skips it. Its error text is dropped, never shown or logged here.
type Checker func(ctx context.Context, outbound json.RawMessage) error

// FS is the file system the store writes to (tests may replace it); OSFS() is the real one.
type FS interface {
    MkdirAll(dir string, perm fs.FileMode) error
    ReadFile(path string) ([]byte, error)
    WriteFileAtomic(path string, data []byte, perm fs.FileMode) error // temp file next to path, chmod, rename
    Remove(path string) error
    ReadDir(dir string) ([]string, error)
}
func OSFS() FS

type Store struct{ /* directory, index, fs; safe for concurrent use */ }
type Option func(*Store)
func WithClock(now func() time.Time) Option // stamps AddedAt; default time.Now
func New(dir string, fs FS, check Checker, newID func() string, opts ...Option) (*Store, error) // dir = Paths.Secrets/servers; newID nil = RandomID
func RandomID() string // 16 hex characters from crypto/rand, never derived from content

func (s *Store) List() ([]Server, error)                                   // oldest first, never nil
func (s *Store) Get(id string) (Server, error)
func (s *Store) Active() string                                            // "" when none
func (s *Store) Add(ctx context.Context, input, name string) (Server, error) // not activated, not even the first one
func (s *Store) Outbound(id string) (json.RawMessage, error)               // for pc only; the gateway never gets it
func (s *Store) Verify(ctx context.Context, id string) error               // the dry run again on a stored server
func (s *Store) Test(ctx context.Context, id, input string) (protocol string, err error) // parse (or load) + dry run; touches nothing
func (s *Store) SetActive(id string) error                                 // "" clears; pc copies the file (ExportTo)
func (s *Store) ExportTo(id, file string) error                            // atomic copy of the outbound to file, 0600 (the tunnel secret)
func (s *Store) Delete(id string) error                                    // deleting the active one clears the mark
func ValidName(s string) bool                                              // 1 to 60 printable characters

// Errors: test with errors.Is. Every error these functions return for bad input is an *Error whose
// Error() and UserMessage() are one fixed sentence that names the kind of problem and never a value.
var (
    ErrInvalidInput, ErrUnsupportedProtocol, ErrDuplicate, ErrLimit, ErrNotFound, ErrTooLarge error
)
```

Additions to the contract text in `api/desktop/API.md` (all additive): `Parsed.Name`, `Get`, `Active`, `Verify`, `Test`, `ExportTo`, `ValidName`, `RandomID`, `OSFS`, `WithClock` and `ErrTooLarge`.

## Behavior / contract

### Storage

- `<dir>/<id>.json`, mode 0600 (directory 0700): the outbound JSON, exactly what `singbox.Outbounds.Tunnel` takes, written with temp-file-and-rename. `<id>` is 16 random hex characters; ids from callers are validated against that shape, so an id can never be a path.
- `<dir>/index.json`, 0600, atomic: `{ "active": "<id>|''", "servers": [ { "id", "name", "protocol", "host", "port", "engine", "addedAt" } ] }`. No keys, UUIDs or passwords. It sits in the secrets directory because host and port are still sensitive.
- `New` removes leftover `*.tmp*` files of an interrupted write. A corrupt index is an error (never silently reset).
- `Add` writes the server file first, then the index; if the index cannot be written the file is removed again. `Delete` writes the index first, then removes the file.
- Activation is a **copy** (`ExportTo`), not a link (Windows needs rights for links). `internal/pc`, `singbox` and the lab keep reading the `tunnel` file unchanged. A hand-made `tunnel` file stays valid: with no index nothing changes.

### Inputs

Share links (own parsers, standard library only; no URL library, so a malformed link never produces an error text that quotes it):

| Scheme | Notes |
|---|---|
| `vless://uuid@host:port?...#name` | `security=none\|tls\|reality`, `sni`, `alpn`, `fp`, `allowInsecure`, `pbk` + `sid` + `sni` (Reality: public key and server name are required, uTLS defaults to chrome), `flow=xtls-rprx-vision`, `packetEncoding`, `type=tcp\|ws\|grpc\|http\|h2\|httpupgrade` with `host`, `path` (`?ed=N` becomes early data), `serviceName`. `encryption` other than `none` (post-quantum) is unsupported |
| `trojan://password@host:port?...` | TLS on by default; the same TLS and transport options |
| `ss://` | SIP002 (`base64(method:password)@host:port` or plain percent-encoded `method:password@...`, also AEAD-2022 keys) and the legacy `base64(method:password@host:port)`; `plugin=obfs-local;...` and `v2ray-plugin;...` only; the cipher must be one of sing-box 1.14's |
| `hy2://`, `hysteria2://` | `password@host[:port[,ranges]]`; no port means 443; ranges and `mport=` become `server_ports` (`a:b`); `obfs=salamander` + `obfs-password`; `sni`, `insecure`, `alpn`. `pinSHA256` is rejected (cannot be applied) |
| `vmess://base64(json)` | the v2rayN JSON (`add`, `port`, `id`, `aid`, `scy`, `net`, `type`, `host`, `path`, `tls`, `sni`, `alpn`, `fp`, `ps`); also the URL form `vmess://uuid@host:port?...` |
| `tuic://uuid:password@host:port?...` | `congestion_control` (cubic, new_reno, bbr), `udp_relay_mode`, `reduce_rtt`, `sni`, `alpn`, `insecure` (included in v1: it cost one small parser) |

Raw JSON: one object with a supported `type`; its `tag` is dropped. Keys that could take traffic around the app's routing are rejected at any depth (decision 23): `detour`, `bind_interface`, `inet4_bind_address`, `inet6_bind_address`, `routing_mark`, `netns`, `network_strategy`, `network_type`, `fallback_network_type`. Shape limits: at most 6 levels and 500 values.

Subscription URLs are not part of v1 of `Parse` (one link per call); `ParseList` and the subscription store are in "Subscriptions" below. The input exists only in memory, in the request and in the stored file; this module never logs.

### Validation (in this order)

1. At most 32 KiB, else `ErrTooLarge`. Empty input, several lines of links, or a string that is neither a link nor a JSON object: `ErrInvalidInput`.
2. Known protocol: scheme or `type` in vless, vmess, trojan, shadowsocks, hysteria2, tuic; a transport only Xray has (xhttp, splithttp, mKCP) or a quic transport; an unknown cipher, plugin, flow or `security`: `ErrUnsupportedProtocol`.
3. Required fields (server address, port 1-65535, UUID, password, method; Reality needs public key and server name), shape and forbidden keys: `ErrInvalidInput`.
4. Name 1 to 60 printable characters (or absent), else `ErrInvalidInput`.
5. Duplicate (same protocol, host, port and credential, compared in memory from the stored files): `ErrDuplicate`. More than 20 servers: `ErrLimit`.
6. The injected dry run: any failure becomes `ErrInvalidInput` with a fixed sentence; the checker's text is dropped. A cancelled context is returned as is.

### Names

Default name: the link's fragment (cleaned, cut to 60 characters), else `Server N` (N = count + 1, skipping names in use).

## Subscriptions

Status: **implemented** (M2 and M3, 2026-11-08). Contract of `docs/tasks/09-happ-subscriptions.md` M1 (2026-11-08), approved with decisions 45-53 in `api/desktop/API.md` (the plan's D1-D9). `ParseList` and `socks://` are M2; the store additions are M3. Everything above stays as it is: these are additions. `internal/pc` calls them since M5 (2026-11-08).

The module stays pure and offline: `internal/pc/subfetch` downloads the body, `internal/pc` runs the dry run, and this module parses the body and stores the result. It still imports no sibling.

### Public API additions

```go
package servers

const (
    MaxSubscriptions       = 5       // decision 47
    MaxSubscriptionServers = 100     // per subscription, after duplicates are removed
    MaxListBytes           = 1 << 20 // a body for ParseList
    MaxURLBytes            = 2 << 10 // a stored subscription URL
    // MaxServers (20) now counts manual servers only; subscription servers have their own limit.
)

// Server gains two fields (additive; zero values for every existing server).
type Server struct {
    // ... the fields above ...
    Subscription string // id of the owning subscription; "" for a manual server
    Stale        bool   // only for a subscription server: gone from the last response but active (decision 50)
}

// ParseList is pure: a fetched subscription body -> the usable servers and counts.
// Errors: ErrTooLarge (over MaxListBytes), ErrFormat (JSON, Clash YAML, HTML, base64 that does
// not decode to text, binary), ErrEmpty (no line at all after decoding). Zero usable servers with
// some lines is not an error: the caller sees len(Servers) == 0 and the counts.
func ParseList(body []byte) (List, error)

type List struct {
    Servers []Parsed          // in body order, duplicates removed by identity, at most MaxSubscriptionServers
    Meta    map[string]string // "#name: value" body lines for profile-title, subscription-userinfo and
                              // profile-update-interval only (lowercase names, raw values); subfetch.ParseMeta reads them
    Counts  Counts
}

// Counts never holds line text, so no error or log line built from it can quote one.
type Counts struct {
    Servers            int // usable servers (len(List.Servers), or stored after ApplySubscription)
    SkippedUnsupported int // a known link this version cannot use (Xray-only transport, unknown scheme, happ://crypt)
    SkippedInvalid     int // a malformed link; pc adds the servers that failed the dry run
    SkippedDuplicate   int // same identity earlier in the list; ApplySubscription adds those owned by a manual server or another subscription
    Truncated          int // usable servers past MaxSubscriptionServers
    Ignored            int // happ://routing/* lines and other provider directives (never applied)
}

// Subscription is the stored, non-secret summary. It never has the URL.
type Subscription struct {
    ID            string    // 16 hex characters, RandomID
    Name          string    // user's name, else profile-title, else "Subscription N"
    NameSet       bool      // the user chose the name; a profile-title never replaces it
    Host          string    // the URL's host name, for display behind a reveal (decision 17)
    AddedAt       time.Time
    AutoUpdate    bool      // default true (decision 48)
    IntervalHours int       // from profile-update-interval as stored (0 = not sent); pc clamps it
    Usage         *Usage    // nil when the provider sent none
    LastAttemptAt time.Time // zero = never
    LastSuccessAt time.Time // zero = never
    LastError     string    // "" or a lastError code (api/desktop/API.md); set by RecordAttempt
    Counts        Counts    // of the last successful refresh
}
type Usage struct {
    Upload, Download, Total int64     // bytes; Total 0 = unlimited
    Expire                  time.Time // zero = no expiry
}

// Update is what a successful refresh records besides the servers.
type Update struct {
    At            time.Time
    Title         string // profile-title after Merge; used as Name unless NameSet
    IntervalHours int
    Usage         *Usage
    Counts        Counts // ParseList's counts plus pc's dry-run failures
}

// ApplyResult says what ApplySubscription changed.
type ApplyResult struct {
    Added, Updated, Removed, Unchanged int
    StaleMarked   int    // active servers kept with Stale (at most 1: one active server)
    ActiveChanged bool   // the active server's stored outbound was replaced: pc must re-apply it
    Counts        Counts // as stored (SkippedDuplicate includes cross-owner duplicates)
}

func (s *Store) Subscriptions() ([]Subscription, error)            // oldest first, never nil
func (s *Store) GetSubscription(id string) (Subscription, error)
func (s *Store) SubscriptionURL(id string) (string, error)         // for pc only; the gateway never gets it
// AddSubscription stores a new subscription with no servers. rawURL must already pass
// subfetch.CheckURL (pc calls it); here only its length and an exact-match duplicate are checked.
func (s *Store) AddSubscription(rawURL, name string, autoUpdate bool) (Subscription, error) // ErrInvalidInput, ErrDuplicate, ErrSubscriptionLimit
func (s *Store) EditSubscription(id string, name *string, autoUpdate *bool) (Subscription, error) // nil = unchanged; "" = clear the user's name (back to the provider's title, else "Subscription N")
// Changed reports, per entry of list, whether it is new or its settings differ from the stored
// server of the same identity in this subscription: only those need the dry run. Lock-free read.
func (s *Store) Changed(subID string, list []Parsed) []bool
// ApplySubscription commits a refresh atomically (see the matching table). checked are the
// servers that are unchanged or passed the dry run. A subscription deleted meanwhile is ErrNotFound.
func (s *Store) ApplySubscription(subID string, checked []Parsed, u Update) (ApplyResult, error)
// RecordAttempt stores a failed refresh: LastAttemptAt and LastError only; servers untouched.
func (s *Store) RecordAttempt(subID string, at time.Time, code string) error
// DeleteSubscription removes the subscription and all its servers. If one of them is active the
// mark is cleared (pc refuses that while connected) and its id is returned in activeRemoved.
func (s *Store) DeleteSubscription(id string) (activeRemoved string, err error)
// PutOutbound replaces the stored <id>.json without a dry run: pc's rollback only (internal/pc/API.md).
func (s *Store) PutOutbound(id string, outbound json.RawMessage) error

var (
    ErrEncrypted         error // Parse: a happ://crypt* link; fixed sentence asking for the plain subscription URL
    ErrFormat            error // ParseList: not a share-link list
    ErrEmpty             error // ParseList: nothing in the body
    ErrManaged           error // Delete: the server belongs to a subscription (decision 49)
    ErrSubscriptionLimit error // AddSubscription: MaxSubscriptions stored
)
```

`Delete(id)` of a server whose `Subscription` is not `""` returns `ErrManaged` and changes nothing; the whole subscription is removed with `DeleteSubscription` instead. `Add` and `Test` are unchanged for manual servers (`Add` refuses a link whose identity already belongs to a subscription with `ErrDuplicate`, as for any stored server).

### `socks://` and `socks5://` (M2)

| Scheme | Notes |
|---|---|
| `socks://`, `socks5://` | `[user:password@]host:port#name` (user info percent-encoded, or `base64(user:password)` as v2rayN writes it); becomes a sing-box `socks` outbound, `version: "5"`. No port is `ErrInvalidInput`. `socks4`/`socks4a` and TLS options are `ErrUnsupportedProtocol` |

`socks` joins `supportedTypes` (raw JSON `type: socks` is accepted too) and `credentialOf` (the credential is `user:password`, empty without auth), so `identity()` and duplicates work as for the other protocols. `Server.Protocol` is `socks`.

`Parse` of a `happ://crypt`, `happ://crypt2`, `happ://crypt3` (any `happ://crypt*`) link returns `ErrEncrypted` with the fixed sentence "This is an encrypted Happ link. Ask your provider for the plain subscription URL." No key extraction is ever attempted (task out-of-scope table).

### `ParseList`

Pure, with no file, network or process access. In this order:

1. Over `MaxListBytes`: `ErrTooLarge`. Strip a UTF-8 BOM. Leading blank space only: `ErrEmpty`.
2. Format detection on the first non-blank characters: `[` or `{` (JSON), a line `proxies:` (Clash YAML), `<` (HTML or XML), or invalid UTF-8 / NUL bytes (binary): `ErrFormat`.
3. Plain text if the first non-blank line that does not start with `#` contains `://`. Otherwise the leading blank and `#` lines are read as metadata (step 5), and the rest of the body (line breaks and spaces removed) is decoded as base64 in the standard and URL alphabets, with or without padding; a rest that does not decode (a `#` line inside it included), or decodes to something that fails step 2, is `ErrFormat`. Metadata lines inside the decoded text count too; for a name in both, the plain line before the body wins.
4. Split on `\n` and `\r\n`; trim each line; skip blank lines. A line over `MaxInputBytes` (32 KiB) is counted as `SkippedInvalid` without being parsed.
5. `#name: value` lines: the three metadata names go to `List.Meta` (the first value of each wins); other `#` lines are comments. `happ://routing/*` lines and other `happ://` directives (except `happ://crypt*`) count as `Ignored` and are never applied.
6. Every other line goes through `Parse`. `ErrUnsupportedProtocol` and `ErrEncrypted` count as `SkippedUnsupported`, every other error as `SkippedInvalid`; a bad line never fails the rest.
7. Duplicates by `identity()` (the first one wins) count as `SkippedDuplicate`; the first `MaxSubscriptionServers` (100) usable servers are kept, the rest count as `Truncated`.

`List` holds no line text, and `ParseList` errors are fixed sentences, so nothing from the body can reach an error.

### Storage additions

- `<dir>/subscriptions.json`, 0600, atomic (temp file and rename): `{ "subscriptions": [ { "id", "url", "name", "nameSet", "host", "addedAt", "autoUpdate", "intervalHours", "usage", "lastAttemptAt", "lastSuccessAt", "lastError", "counts", "title" } ] }` (`title`: the provider's `profile-title` of the last successful refresh, `omitempty`; the name goes back to it when the user clears theirs). **The only file that holds the URL** (rule 4 of the task's Design: the URL is a secret). Missing = no subscriptions; corrupt = an error from `New` (never silently reset), like the index.
- `index.json` gains two fields per server: `"subscription": "<id>"` (`omitempty`) and `"stale": true` (`omitempty`). An index written today loads unchanged and every existing server stays manual. Servers still have no secret in the index.
- `New` also removes `<id>.json` files the index does not name (orphans of an interrupted refresh or delete), but only after the index has loaded successfully; a corrupt index removes nothing. A server whose `subscription` id is not in `subscriptions.json` is loaded as a manual server (it can then be removed normally).
- Limits: at most `MaxSubscriptions` (5) subscriptions (`ErrSubscriptionLimit`), at most `MaxSubscriptionServers` (100) servers each (more are cut by `ParseList` and counted), at most `MaxServers` (20) manual servers (unchanged; subscription servers do not count toward it), URL at most `MaxURLBytes` (2 KiB).
- The same URL (byte-for-byte, after trimming spaces) twice is `ErrDuplicate`.

### `ApplySubscription`: matching

Matched by `identity()` (protocol, host, port, credential) against all stored servers:

| Case | Result |
|---|---|
| Same identity in this subscription, same settings | Keep the id; update the name (from the link fragment, else the existing name); `Unchanged` |
| Same identity in this subscription, changed settings | Keep the id; replace `<id>.json`; `Updated`; `ActiveChanged` when it is the active server |
| New identity | Add with a new id; `Added` |
| Same identity as a manual server or another subscription's server | Leave the owner alone; count as `SkippedDuplicate` |
| Stored in this subscription, gone from the response, not active | Remove; `Removed` |
| Stored in this subscription, gone from the response, active | Keep and mark `Stale` (decision 50); `StaleMarked` |
| Stored in this subscription with `Stale`, no longer active | Remove at this refresh (whether or not it is back in the response: if it is back, it is matched as a normal entry and `Stale` is cleared) |

"Same settings" compares the stored outbound JSON with the new one byte for byte after the same canonical encoding `Parse` produces. A refresh never changes the active mark (rule 2): if the active server is kept its id stays the same, and if it is gone it is kept as stale.

Write order: (1) new and replaced server files (temp file and rename each), (2) `subscriptions.json`, (3) `index.json`, (4) remove the files of removed servers. A failure at (1), (2) or (3) removes the new files written so far, writes the previous content (kept in memory) back into every replaced file, and restores the previous `subscriptions.json` if (2) was written; the error is returned and the stored state is the one before the refresh. If that undo fails too, the old index still names every old file, so the result loads; orphans are removed by the next `New`. A failure at (4) leaves orphans for the next `New`. In every case the result loads, and the active mark is never lost.

`DeleteSubscription` writes the index first (servers and active mark gone), then `subscriptions.json`, then removes the files. A subscription deleted while a refresh was waiting for the lock makes `ApplySubscription` return `ErrNotFound`, and the refresh result is discarded.

### Details fixed by the implementation (M2-M3, additive)

- JSON tags: `Server` gains `subscription` and `stale` (`omitempty`); `Counts` and `Usage` carry the camelCase names `subscriptions.json` uses. The gateway maps its own bodies and is unaffected.
- `AddSubscription` also needs a URL with a host name (else `ErrInvalidInput`), since `Host` comes from it. `EditSubscription` with a non-nil empty name clears the user's name (`NameSet` false): the name becomes the stored provider title, else `Subscription N` (N from its position, skipping names other subscriptions use). Any other non-nil name must be valid (`ErrInvalidInput`). A refresh without a valid title forgets the stored one and keeps the current name.
- `RecordAttempt` accepts only a code (lowercase letters and `_`, at most 32 bytes), else `ErrInvalidInput`, so an error text that might quote the URL is never stored.
- `ApplySubscription`: while this subscription owns the active server, that server keeps one of the 100 places (from the response or as stale), so the others are cut at 99 and counted as `Truncated`. Duplicates inside `checked` count as `SkippedDuplicate`. `Counts.Servers` is the number of stored servers of the subscription, stale included. A `profile-title` is cleaned like a link name and used only if it is a valid name. A new server without a link name gets `Server N`.
- `Changed` returns `true` for an entry whose identity belongs to a manual server or another subscription (the apply then counts it as a duplicate).

### Errors and secrets

As for single servers: every error is a fixed sentence that names the kind of problem and never a value. No error, summary, `index.json`, `Counts` or log line contains the URL, a line of the body or a credential; the URL is only in `subscriptions.json`. The leak tests (M2, M3) plant a marker in the URL, in every secret field and on every bad line.

### Testing

- M2: golden fixtures in `testdata/` (base64 standard, URL-safe, unpadded, line-wrapped; plain; CRLF; BOM; `#` metadata; a mix of good, bad and XHTTP lines; duplicates; more than 100 servers; `happ://routing/*` lines; `socks://` and `socks5://` forms); a negative table (empty, whitespace, JSON array, Clash YAML, HTML, binary, base64 that decodes to garbage, a line over 32 KiB); `FuzzParseList` with a seed corpus (plain `go test` runs the seeds); the leak test; a `socks` fixture through the pinned `sing-box check` in `internal/pc/servers_integration_test.go`.
- M3: one test per row of the matching table; active kept, stale, then removed on the right refresh; a failing `FS` at each step of the write order leaves a state that loads with no lost active mark; a golden `index.json` of today loads with every server manual; orphan cleanup only after a valid index; file modes (skipped on Windows); concurrent apply and delete (`-race` in WSL2); the limits; `Delete` of a subscription's server is `ErrManaged`; a URL marker absent from `index.json` and every error.

## Config

None.

## Errors

See the Public API block. No error, summary, index file or log line contains a value from the input (a leak test plants a marker in every secret field).

## Testing

- Golden fixtures in `testdata/*.in` with `*.golden.json` per protocol (VLESS plain, TLS+WS, Reality, gRPC, Trojan, Shadowsocks in four forms, Hysteria2 with obfs and with ports, VMess, TUIC, raw JSON), fake credentials only (`example.com`, documentation addresses, the all-zero UUID). Updated only with `-update`.
- A negative table: missing or bad port, empty credential, unknown scheme, bad base64, oversized input, JSON with `detour` or a bind key, two objects, Xray-only transports.
- Store tests: modes 0600/0700 (skipped on Windows), atomic writes (a failing FS leaves nothing), leftover temp files, copy to the tunnel file, delete rules, limit, duplicate, ids that are not paths.
- A secret-leak test: a marker in every secret field of every protocol; no error, `UserMessage`, summary or `index.json` may contain it.
- The round trip of every fixture through `singbox.Generate` (and, with the `integration` tag, the pinned `sing-box check`) lives in `internal/pc`, which may import both modules.

## Out of scope

Fetching subscription URLs (that is `internal/pc/subfetch`; this module only parses a fetched body and stores the result), the Xray sidecar, groups, failover, latency tests, the `proxy` outbound, the network.

## Known limits (v1, fixed 2026-10-31)

Decisions and limits are kept in `api/desktop/API.md` ("Server management decisions", items 12-26, and "Known limits"). In short: share links and raw sing-box JSON only; Xray-only transports, subscriptions (stored here, see "Subscriptions"; fetched and wired by `internal/pc` since M5; the HTTP side is `api/desktop`, implemented in M6) and the `proxy` outbound are not supported; hy2 `pinSHA256` is rejected; one active server; 20 servers, 32 KiB input, 60-character names; the dry run skips `sing-box check` when the binary is missing; hostname servers are re-resolved at the next connect.
