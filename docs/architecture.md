# Architecture

## 1. Overview

Generated from the API.md headers. docs/project-notes.md was not present when this file was generated.

## 2. Rules

The architecture rules (module shape, placement, import rules a-f, API.md header) are in [BOOTSTRAP.md](../BOOTSTRAP.md) section 1 and condensed in [AGENTS.md](../AGENTS.md). The `api/` tree (gateways that may import any `internal/` module, rule f) is decided in [ADR 0004](adr/0004-api-tree-and-gateway-rule.md). The first gateway is `api/desktop` (the `splitter` app); it serves the control API (milestone 3) and the server-management endpoints (milestone 4).

## 3. Module tree

  - `internal/blockanalyzer`: runs the analyzer from the command line and prints what is blocked and how
    - `internal/lib/analyzer`: probes domains from the local network and classifies whether and how they are blocked
      - `internal/lib/analyzer/classify`: maps a failed probe stage and error to a verdict (pure functions)
      - `internal/lib/analyzer/dialer`: opens probe connections through a given route without being captured by TUN or desync
      - `internal/lib/analyzer/dnscheck`: resolves via DoH, detects DNS poisoning, FakeIP and ISP stubs, and looks up ASNs
        - `internal/lib/analyzer/lib/verdict`: defines the verdict, stage, blocking and evidence types shared inside the analyzer
    - `internal/lib/checker`: runs the network-aware probe → decide → store cycle and publishes the current RouteTable
      - `internal/lib/checker/decide`: turns probe results and the current decision into a new decision, with hysteresis (pure)
        - `internal/lib/checker/lib/model`: defines the decision and network identity types shared inside the checker
      - `internal/lib/checker/lists`: loads and merges domain lists: candidates to check and static proxy/block entries
      - `internal/lib/checker/netwatch`: identifies the current network (networkId) and emits change events
      - `internal/lib/checker/schedule`: decides when to run checks: timer with jitter, network change, expired TTL, failure threshold
      - `internal/lib/checker/store`: persists decisions per network and domain with atomic writes
    - `internal/lib/clock`: provides an injectable clock with a real and a fake implementation
    - `internal/lib/faultserver`: runs localhost servers that misbehave in specific, DPI-like ways
    - `internal/lib/netif`: finds the physical uplink interface and binds sockets to it, bypassing TUN adapters
    - `internal/lib/paths`: resolves per-OS runtime locations for config, data, logs and secrets
    - `internal/lib/proc`: lists and finds running processes per OS
    - `internal/lib/route`: defines the route kinds, domain normalization and the RouteTable shared by all modules
    - `internal/lib/testca`: creates an in-memory test certificate authority for lab and fault-server tests
    - `internal/lib/version`: holds build version information injected at link time
  - `internal/pc`: composes the desktop engine: checker, sing-box, desync engine, monitor and status page
    - `internal/pc/desync`: builds the local desync engine plan (zapret2: winws2 or nfqws2) for the desync domains
      - `internal/pc/desync/nfqws`: renders nfqws2 (zapret2) arguments, hostlist and nftables rules
      - `internal/pc/desync/winws`: renders winws2 (zapret2, WinDivert) arguments and hostlist
      - `internal/pc/lib/clashapi`: a minimal client for sing-box's Clash-compatible API
    - `internal/pc/autodesync`: searches the desync presets for the one that fixes the blocked sites of a network, and remembers the winner per network
    - `internal/pc/monitor`: watches live connections via the Clash API, detects failures and counts traffic per route
    - `internal/pc/procman`: starts, stops, restarts and supervises child processes that die with the parent
    - `internal/pc/servers`: parses, validates, stores and activates tunnel servers (share links and raw sing-box outbound JSON)
    - `internal/pc/sites`: stores the user's per-site routing rules (domain + action) in a small private JSON file
    - `internal/pc/singbox`: generates and validates the sing-box config from a RouteTable
    - `internal/pc/status`: serves a local read-only status page with routes, network and VPS savings
    - `internal/pc/subfetch`: fetches a subscription (a provider's server list) over HTTPS from the physical uplink, with address, redirect, size and time limits, and reads its metadata
  - `internal/router`: runs the checker on OpenWrt and keeps podkop's domain lists up to date
    - `internal/router/podkop`: renders podkop-format domain lists from a RouteTable and triggers a podkop reload
- `lab`: runs end-to-end scenarios in Linux network namespaces with a fake TSPU
  - `lab/fakeasn`: serves fake public-IP echo and Cymru-style ASN answers for the lab
  - `lab/fakedns`: serves the lab's DoH and plain DNS with a static zone, poisoning and a query log
  - `lab/fakedpi`: emulates TSPU-like blocking on packets via NFQUEUE inside a lab namespace
  - `lab/fakesub`: serves scripted fake subscription responses over TLS and logs what each request showed (source address, SNI, path, header names)
  - `lab/netns`: creates and tears down network namespaces, veth links and routes for the lab
- `api/desktop`: the splitter app: command line in front of `internal/pc` (HTTP API gateway for the desktop UI, ADR 0004)

## 4. Placement

| Path | Kind | Consumers | Children | Status |
|---|---|---|---|---|
| `api/desktop` | app | cmd/splitter | – | implemented (CLI, control API, server management) |
| `internal/blockanalyzer` | app | cmd/blockanalyzer | – | design ready (see internal/lib/analyzer/AGENTS.md) |
| `internal/lib/analyzer` | lib | internal/blockanalyzer, internal/lib/checker, internal/lib/checker/decide, internal/lib/checker/lib/model, internal/lib/checker/netwatch, internal/pc, internal/pc/monitor, internal/router, lab, lab/fakeasn | internal/lib/analyzer/classify, internal/lib/analyzer/dnscheck, internal/lib/analyzer/dialer, internal/lib/analyzer/lib/verdict | design ready (see DESIGN.md, AGENTS.md) |
| `internal/lib/analyzer/classify` | child | internal/lib/analyzer | – | design ready |
| `internal/lib/analyzer/dialer` | child | internal/lib/analyzer | – | design ready (direct only) |
| `internal/lib/analyzer/dnscheck` | child | internal/lib/analyzer | – | design ready |
| `internal/lib/analyzer/lib/verdict` | lib | internal/lib/analyzer, internal/lib/analyzer/classify, internal/lib/analyzer/dialer, internal/lib/analyzer/dnscheck | – | design ready |
| `internal/lib/checker` | lib | internal/pc, internal/router | internal/lib/checker/decide, internal/lib/checker/store, internal/lib/checker/netwatch, internal/lib/checker/lists, internal/lib/checker/schedule, internal/lib/checker/lib/model | implemented |
| `internal/lib/checker/decide` | child | internal/lib/checker | – | implemented |
| `internal/lib/checker/lib/model` | lib | internal/lib/checker, internal/lib/checker/decide, internal/lib/checker/netwatch, internal/lib/checker/schedule, internal/lib/checker/store | – | implemented |
| `internal/lib/checker/lists` | child | internal/lib/checker | – | implemented |
| `internal/lib/checker/netwatch` | child | internal/lib/checker | – | implemented |
| `internal/lib/checker/schedule` | child | internal/lib/checker | – | implemented |
| `internal/lib/checker/store` | child | internal/lib/checker | – | implemented |
| `internal/lib/clock` | lib | internal/lib/analyzer, internal/lib/checker, internal/lib/checker/netwatch, internal/lib/checker/schedule, internal/lib/checker/store, internal/pc, internal/pc/autodesync, internal/pc/monitor, internal/pc/procman, internal/router | – | planned |
| `internal/lib/faultserver` | test-only | internal/lib/analyzer, lab | – | implemented (M3, lab L2) |
| `internal/lib/netif` | lib | internal/lib/analyzer/dialer, internal/lib/checker/netwatch, internal/pc, internal/pc/desync | – | planned |
| `internal/lib/paths` | lib | internal/blockanalyzer, internal/pc, internal/router | – | implemented |
| `internal/lib/proc` | lib | internal/lib/analyzer, internal/pc, internal/pc/procman | – | planned |
| `internal/lib/route` | lib | internal/blockanalyzer, internal/lib/analyzer, internal/lib/analyzer/dialer, internal/lib/checker, internal/lib/checker/decide, internal/lib/checker/lib/model, internal/lib/checker/lists, internal/lib/checker/schedule, internal/pc, internal/pc/desync, internal/pc/monitor, internal/pc/sites, internal/pc/singbox, internal/pc/status, internal/router, internal/router/podkop, lab | – | planned |
| `internal/lib/testca` | test-only | internal/lib/analyzer, internal/lib/faultserver, lab | – | planned |
| `internal/lib/version` | lib | internal/blockanalyzer, internal/pc, internal/router | – | implemented |
| `internal/pc` | child | api/desktop | internal/pc/singbox, internal/pc/desync, internal/pc/autodesync, internal/pc/procman, internal/pc/monitor, internal/pc/status, internal/pc/servers, internal/pc/sites, internal/pc/subfetch, internal/pc/lib/clashapi | implemented (subscriptions: task 09, 2026-11-08) |
| `internal/pc/desync` | child | internal/pc | internal/pc/desync/winws, internal/pc/desync/nfqws | implemented |
| `internal/pc/desync/nfqws` | child | internal/pc/desync | – | implemented |
| `internal/pc/desync/winws` | child | internal/pc/desync | – | implemented |
| `internal/pc/lib/clashapi` | lib | internal/pc, internal/pc/monitor, internal/pc/status | – | implemented |
| `internal/pc/monitor` | child | internal/pc | – | implemented |
| `internal/pc/procman` | child | internal/pc | – | implemented |
| `internal/pc/servers` | child | internal/pc | – | implemented (`ParseList`, `socks://` and the subscription store: task 09, 2026-11-08) |
| `internal/pc/sites` | child | internal/pc | – | implemented |
| `internal/pc/autodesync` | child | internal/pc | – | implemented |
| `internal/pc/singbox` | child | internal/pc | – | implemented |
| `internal/pc/status` | child | internal/pc | – | implemented |
| `internal/pc/subfetch` | child | internal/pc | – | implemented (task 09 M4) |
| `internal/router` | app | cmd/splitter-router | internal/router/podkop | planned |
| `internal/router/podkop` | child | internal/router | – | planned |
| `lab` | lab | – (go test only) | lab/netns, lab/fakedpi, lab/fakeasn, lab/fakedns, lab/fakesub | implemented (lab/PLAN.md) |
| `lab/fakeasn` | lab | lab | – | implemented (lab L3) |
| `lab/fakedns` | lab | lab | – | implemented (lab L3) |
| `lab/fakedpi` | lab | lab | – | implemented (lab L4a, L4b) |
| `lab/fakesub` | lab | lab | – | implemented (task 09 M8) |
| `lab/netns` | lab | lab | – | implemented (lab L1) |

## 5. Data flow: subscriptions (implemented 2026-11-08)

Built by `docs/tasks/09-happ-subscriptions.md` (approved 2026-11-07; contracts M1, code M2-M8, all 2026-11-08). The new module is `internal/pc/subfetch`, a child of `internal/pc`; nothing else changes place.

```
UI paste → Rust client → api/desktop (POST /subscriptions, 202) → internal/pc
                                       ├─ subfetch.Fetch: HTTPS from the physical uplink, names via DoH   (network; no lock; no sibling import)
                                       ├─ servers.ParseList: body → servers + counts                      (pure)
                                       ├─ dry run (singbox.Generate + sing-box check): new or changed only (no lock)
                                       └─ servers.Store.ApplySubscription                                 (atomic; a.op held)
                                            └─ active server's settings changed → applyActiveUpdate → reload path, with rollback
                                       → EventSubscription → api/desktop SSE `subscription` → UI refetches /subscriptions and /servers
```

- `internal/pc` wires `subfetch` with the checker's uplink-following direct dialer and the analyzer's DoH resolver (interfaces defined in `subfetch`), so a fetch never enters the TUN or FakeIP, connected or not.
- The subscription URL is stored only in `Paths.Secrets/servers/subscriptions.json` (0600) and is never logged, returned or put in an event.
- A refresh loop in `internal/pc` (on `clock.Clock`, under `App.Run`) fetches one subscription at a time on the provider's interval, with jitter and backoff.
- The lab has a fake provider, `lab/fakesub`, and `TestSubscription` (23 report rows) proves the route of every fetch.

## 6. Binaries

| Binary | App module |
|---|---|
| `blockanalyzer` | `internal/blockanalyzer` |
| `splitter` | `api/desktop` |
| `splitter-router` | `internal/router` |
