# TCP freeze by AS, and more tunnel transports

Status: **analysis only, no code written.** This file records what we learned from a measurement of Russian TSPU behaviour (2026-11) and what it would take to support tunnel types beyond VLESS+Reality. It exists so the facts and the cost estimates are not lost. Turning any part of it into work needs the human's approval (root `AGENTS.md`, Workflow 6), because the interesting parts change the route model, the frozen verdict/transport contracts or add a third-party dependency.

Read root `AGENTS.md` first. Where this file and a module `API.md` disagree, the `API.md` wins; if they disagree in a way not covered here, stop and ask.

## Part 1. The measurement this is based on

Source: Mark Sinakaev, *"Из России режут не сайты, а целые сети. Проверил"*, Habr, 2026-11-10, <https://habr.com/ru/articles/1104904/>. Measurement dates 2026-11-05/06. Tool and target list: <https://github.com/MarkSinD/freeze-check> (bash + curl, local only, no telemetry).

Method: 435 public hoster test endpoints at 154 companies (mostly from the `looking.house` catalogue), one connection each, try to download 256 KiB. Run once from Europe to drop dead endpoints, then from Russia from a home connection and from Beeline/MTS mobile.

Results:

- 87 % of endpoints download from home broadband. The rest stall at almost the same volume, ~16 KB, across companies and continents.
- Beeline mobile shows the same picture; a small MTS sample matches. The rule is the same for all operators, so it is not an operator policy.
- Endpoints group by **autonomous system (AS)**, not by hoster brand, country or port. The article counts 14 frozen networks; its table names these (brands in the second column only rent space in that AS):

| Frozen network | Notes from the article |
|---|---|
| OVH (FR, CA, US) | 12/12 points; also BlueVPS, IPhoster, KarasHost, SadeemRDP, ThomasHost |
| GTHost | 11/11; also Qyrax |
| HostPapa | 7/7; also RackNerd, DediRock, HostNamaste, Server Wala, SolaDrive |
| DigitalOcean | 3/3 (London, US, Australia) |
| M247 | 3/3; also 1Gbits, Hosteroid, servinga; M247 itself sells "VPN servers" |
| Hetzner (incl. US and Singapore) | all |
| Vultr, Scaleway, BuyVM, Clouvider, Glesys, iomart, TransitX | all checked points |

- Three more networks had their only checked endpoint fail; the author does not count them as confirmed.
- Passing, among ~120 companies: HostHatch, FlokiNET, Psychz, Shock Hosting, Free Range Cloud, AltusHost, Kuroit, Virtua, SpeedyPage, Time4VPS, Serverius, LiteServer, Google Cloud.
- Small hosters rent racks and IPs from a big provider and keep its AS. BlueVPS in its own AS passed 7/7; BlueVPS inside OVH/Clouvider/Glesys is frozen. RackNerd sits in HostPapa's AS and is frozen with it. A new IP or a new port at the same provider does not help; a different AS does.
- The list changes: Cloudflare's 16 KB throttle (June 2025, documented by Cloudflare) currently passes — 36/36 attempts from home and mobile. Hetzner/DigitalOcean/OVH, frozen at the same time, are still frozen.

### Mechanism

The article's probing (a server inside a frozen network recording every packet, plus small-packet flows) gives:

1. **Packets are counted, not bytes.** ~25 packets per connection on home broadband, ~**8 packets on mobile**. The familiar "16 KB" is 25 full-MSS segments; with 200-byte packets the flow dies at ~4.8 KB.
2. **The counter is per connection.** Thirty short connections all pass; one long connection dies after the first ~25 packets.
3. **Both directions.** After the threshold, client→server packets stop arriving too.
4. **Silent freeze, no RST.** The connection hangs until timeout, so applications show a spinner instead of an error.
5. **TCP only.** WireGuard and AmneziaWG (UDP) are unaffected. This is why the author's AmneziaWG worked and his Reality did not.
6. **Mobile's 8 packets** are not enough for a TLS handshake, so HTTPS and Reality get nothing at all — they look like a connect timeout, not like a stall.
7. Presumed actor: TSPU (the `суверенный интернет` filtering system at every Russian ISP), with rules set centrally by Roskomnadzor. Not an IP block (that would refuse the connection), not a per-site rule.

Caveats the author states: one person, two connections, one city, one week; hoster test files may sit in a different subnet than ordinary servers; AWS/Azure/Oracle/Contabo/Linode were not measured. **Treat the network list as perishable data with a date, never as a constant in code.**

## Part 2. What this changes for the app

The model already agrees with the important parts: `STALL_16_20` suggests `tunnel` (`internal/lib/analyzer/suggest.go`), `NetworkID` includes the AS (`internal/lib/checker/netwatch/identify.go`: `asn:<n>/gw:<…>`), ASN lookup exists (`internal/lib/analyzer/dnscheck/asn.go`, Team Cymru), and `internal/pc/monitor` detects stalls on live connections. The gaps:

| # | Gap | Where |
|---|---|---|
| G1 | **Bytes vs packets.** `StallWin` is 12–36 KiB and `Bulk.Size` 64 KiB; the monitor compares `download` bytes against `StallMinBytes`/`StallMaxBytes`. Mobile's ~8 packets ≈ 11 KB sits just below the 12 KiB floor; a small-packet flow freezing at 4.8 KB is reported as `READ_TIMEOUT`/`UNKNOWN` with no suggestion. | `internal/lib/analyzer/config.go`, `internal/lib/analyzer/DESIGN.md` §4.1, `internal/pc/monitor/detect.go` |
| G2 | **Desync is suggested where it cannot help.** When the freeze kills the handshake, the result is a TLS-stage failure, which since 2026-11-01 suggests `desync`. Desync (splitting/faking) only adds packets to the frozen flow, so it cannot beat a per-flow packet counter; `internal/pc/autodesync` would cycle through presets on a network where only a tunnel (ideally UDP) works. | `internal/lib/analyzer/AGENTS.md` "Suggested starting route", `internal/pc/autodesync` |
| G3 | **UDP is blocked by default.** `BlockQUIC` is a hard-coded default `true` and renders a global `udp/443 reject` **before** the domain rules, so even tunneled and desynced domains lose QUIC. On a TCP-only freeze that removes the one transport that still works. There is one global switch and no per-network or per-route policy. | `internal/pc/config.go:138`, `internal/pc/singbox/singbox.go` |
| G4 | **No failover, no spare server.** One active server (`Store.SetActive`); groups, failover and latency tests are explicitly out of scope. The article's main advice — keep a second server in a different AS — cannot be expressed or automated. | `internal/pc/servers/API.md` ("Out of scope", "Known limits") |
| G5 | **The lab models the freeze in bytes.** `fakedpi`'s `stall` kind drops server→client data after N bytes, one direction, keyed on SNI/prefix. A packet-count freeze (both directions, silent, flow stays open) would reproduce the measured behaviour and is exactly the profile that separates "desync works" from "tunnel needed". | `lab/fakedpi/API.md` |
| G6 | **No AS awareness on the server side.** `LookupASN` exists but nothing tells the user that their tunnel server's AS is a known-frozen one, and there is no place to keep such a list. | `internal/lib/analyzer/dnscheck`, `internal/pc/servers` |
| G7 | Small: `socks` is missing from the UI's protocol names, so a SOCKS server shows as `socks`. | `ui/src/lib/serverText.ts` `PROTOCOL_NAMES` |

Consequence for route choice: on a frozen AS, **no TCP tunnel protocol fixes anything** — the flow still gets 25 packets. What helps is a server in a passing AS, or a UDP transport. Today the app can tell a user neither of these.

## Part 3. What is already supported (so "only Reality" is a UI impression)

`servers.Parse` (`internal/pc/servers/parse.go`, `protocols.go`) already accepts:

| Protocol | Forms |
|---|---|
| VLESS | `security=none\|tls\|reality`, `sni`, `alpn`, `fp`, `allowInsecure`, Reality `pbk`+`sid`, `flow=xtls-rprx-vision`, `packetEncoding`, transports `tcp\|ws\|grpc\|http\|h2\|httpupgrade` with `host`/`path`/`serviceName`; PQ `encryption` rejected |
| VMess | v2rayN base64 JSON and the URL form |
| Trojan | TLS on by default, same TLS/transport options |
| Shadowsocks | SIP002, plain percent-encoded, legacy base64, AEAD-2022 keys; `obfs-local`, `v2ray-plugin` |
| Hysteria2 | `password@host[:port[,ranges]]`, `server_ports`, `obfs=salamander`, `sni`, `insecure`, `alpn`; `pinSHA256` rejected |
| TUIC | cubic/new_reno/bbr, `udp_relay_mode`, `reduce_rtt`, TLS options |
| SOCKS5 | `socks://`, `socks5://`, with or without auth |

Plus one raw sing-box outbound object, with a deny-list of keys that could route traffic around the app (`detour`, `bind_interface`, `routing_mark`, `netns`, …).

`singbox.Generate` takes `Outbounds.Tunnel json.RawMessage` and only forces the tag — nothing in the generator assumes VLESS/Reality. So **Hysteria2 or TUIC (UDP-based) servers can be added and activated today**, as long as the link parses and `sing-box check` accepts the outbound. The limitation is not the protocol list; it is the architecture around the tunnel (G3, G4) and anything sing-box does not speak (Xray-only transports, AmneziaWG).

Touch points for adding a protocol that sing-box already speaks: `parse.go` (`supportedTypes`, `identity`, `credentialOf`), a new `protocols.go` parser, `internal/pc/servers/testdata/` goldens plus the negative table, `ui/src/lib/serverText.ts`, and the "Inputs" table in `internal/pc/servers/API.md` (additive, but the doc is a contract — update it in the same change).

## Part 4. Options and rough cost

Estimates are for one developer with the existing test/lab habits; they are not commitments.

| Tier | Work | Cost | Notes |
|---|---|---|---|
| T0 | Another protocol that sing-box 1.14.2 already speaks and whose link we can parse (`anytls://`, `shadowtls`, `hysteria://` v1, `http` proxy) | ½–2 days each | Additive; no architecture change. `socks` was done this way |
| T1 | A protocol whose link encodes behaviour the app must honour (port hopping, pinning, bandwidth, obfs keys) | +1–2 days | Validation and per-server options; still no new engine |
| T2 | **UDP/QUIC policy**: per-network (and/or per-route) instead of the global reject; verify UDP across tunnel types (hy2/tuic/ss/trojan carry it; vless/vmess need `packet_encoding`) | 2–5 days | Needs a lab scenario and a leak review; touches `internal/pc/config.go`, `internal/pc/singbox`, `internal/pc` wiring |
| T3 | **Server health, groups, failover**: "keep a spare in another AS", switch on failure | 1–3 weeks | `servers` store model (single active → set/group), `internal/pc` lifecycle (reload without dropping the table), monitor signal, UI, `api/desktop` |
| T4 | **New route dimensions** (port, network, ASN): today the table is domain-only | 1–2 weeks | `internal/lib/route`, `decide`, `checker`, `singbox`, ADR + UI copy |
| T5 | **Xray sidecar** for XHTTP/mKCP/splithttp | 1–2 weeks | `engine: xray` is already reserved in `servers`; needs a new pinned binary (`third_party/manifest.yaml`), procman, a second config generator and dry run, packaging, secret hygiene |
| T6 | **AmneziaWG** | 2–4 weeks, plus a dependency decision | Not in sing-box (it is a fork with junk-packet obfuscation). Either `amneziawg-go` as an approved Go module or the official client as a pinned binary. It is an L3 full tunnel, not a proxy outbound, so per-domain routing means policy routing between two interfaces (nftables/fwmark on Linux, route metrics/WFP on Windows), or losing the obfuscation by using sing-box's `wireguard` endpoint |
| T7 | **Chaining / multi-hop** (`detour`) | 3–5 days after a policy decision | Deliberately rejected today at any depth (decision 23); needs an allow-list and an ADR |

Ranking by user value per unit of effort, given Part 1:

1. **T2 UDP/QUIC policy.** Cheapest change with the highest real-world value: it is what actually escapes the freeze.
2. **T3 failover + G6 AS warning.** Matches the article's advice; reuses `dnscheck.LookupASN`. This is also where "the user's VPS is in a frozen network" belongs.
3. **G1/G2 freeze-aware classification** (packet counts in `Evidence`, early-stall escalation, skip desync trials on a freeze). Small, improves the analyzer's honesty; touches frozen contracts, so it needs approval.
4. **T0 parsers**, only for protocols users actually have links for.
5. **T5**, then **T6**. Both are dominated by packaging and platform integration, not protocol knowledge.

## Decisions for the human

The recommended answer is what the ordering above assumes. If a choice goes the other way, update this file first.

| # | Question | Recommended | Trade-off |
|---|---|---|---|
| D1 | Is this file the base for follow-up tasks (11+), one milestone each? | Yes; start with T2 and the AS warning | Without a decision this stays a note |
| D2 | QUIC default | Keep `true` as the global default for now, add a per-network override after a lab scenario proves UDP routing | A user on a frozen AS currently loses QUIC everywhere; flipping the default risks leaks for tunneled domains |
| D3 | Frozen-AS list: where does it live? | A dated data file shipped with releases, plus an optional manual refresh; **no automatic fetch** | Auto-fetch would contact a third party and needs approval per Workflow 6 and the no-telemetry rule |
| D4 | Failover scope | Manual switch first ("spare server" stored, one active), automatic switching after the monitor can prove a route is frozen | Auto-failover can flap on a noisy signal and needs hysteresis |
| D5 | AmneziaWG | Not in v1; if ever, an external pinned binary first, not a new Go module | The Go library is a large surface; the binary is another admin-level process |
| D6 | Xray sidecar | Only if real samples show XHTTP is common | Another GPL binary, a second engine and its dry run |
| D7 | A dedicated `STALL_FREEZE` verdict | Ask first; the `Verdict` enum and JSON schema are frozen, so this is a schema bump | The alternative is to widen `STALL_16_20` to packets and keep the name |

## Out of scope of this file

Implementing any of the above; changing the analyzer's frozen verdicts or report schema; adding a dependency; changing `BlockQUIC`'s default; contacting any third-party list service.

## Sources

- Habr article (Russian), 2026-11-10: <https://habr.com/ru/articles/1104904/>
- `freeze-check` tool and targets: <https://github.com/MarkSinD/freeze-check>
- Cloudflare on the Russian 16 KB throttle, June 2025: <https://blog.cloudflare.com/russian-internet-users-are-unable-to-access-the-open-internet/>
- M247 sell page cited by the article: <https://www.m247global.com/vpn-servers>