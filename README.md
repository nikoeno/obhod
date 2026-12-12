# obhod

A traffic splitter for networks that block parts of the internet. It probes your own network to find which domains are blocked and how, then decides for each domain whether to go **direct**, use a local **desync** fix, take a **tunnel**, go through a **proxy**, or be **blocked**. All logs, decisions and reports stay on your machine; there is no telemetry.

The desktop app (Windows first, Linux supported) is the main product: one button, and the app decides routes on its own. An OpenWrt router variant (domain lists for podkop) is planned.

## How it works

1. **Analyze.** The analyzer probes domains politely (low concurrency, jitter) and classifies each failure: DNS poisoning, TCP/TLS blocking, SNI filtering and so on.
2. **Decide.** The checker turns probe results into a per-network, per-domain decision with hysteresis, and publishes a `RouteTable`.
3. **Apply.** On the desktop the engine regenerates a [sing-box](https://github.com/SagerNet/sing-box) config from the table and runs a [zapret2](https://github.com/bol-van/zapret2) desync engine (winws2 / nfqws2) for domains where a quiet fix works. It can search desync presets automatically per network.

Users see friendly names: *Everyday sites* (direct), *Blocked sites* (tunnel), *Picky sites* (desync). Tunnel servers come from share links, raw sing-box outbounds or subscriptions, and you can add your own per-site rules.

## Components

| Part | Where | What |
|---|---|---|
| `splitter` | `api/desktop`, composes `internal/pc` | the desktop engine; `splitter run` connects from a terminal, `splitter run --ui` serves the local control API for the app |
| Desktop app | `ui/` | Tauri v2 + Vue 3 app (Home, Sites, Activity, Settings, Help); starts the engine elevated and is its only API client |
| `blockanalyzer` | `internal/blockanalyzer` | CLI that prints what is blocked and how |
| `splitter-router` | `internal/router` | OpenWrt app that keeps podkop domain lists up to date (planned) |
| `lab` | `lab/` | end-to-end lab in Linux network namespaces with a fake DPI |

Third-party programs (sing-box, zapret2) are never committed; they are pinned with checksums in `third_party/manifest.yaml`.

## Getting started

Prerequisites: Go (see `go.mod`), Node 22+ and Rust stable for the UI. On Windows the Rust MSVC toolchain and WebView2.

```bash
make fetch    # download and verify the pinned sing-box / zapret2 into third_party/bin/
make build    # build the Go binaries
make test     # unit tests (no network, no admin rights)
```

Build the Windows app folder (`dist/app`: `splitter.exe`, `Obhod.exe` and the pinned programs):

```bash
make app
```

Work on the UI without an engine: `npm ci && npm run dev` in `ui/` runs it against a fake backend with a scenario panel (`Ctrl+Shift+D`). See [ui/README.md](ui/README.md).

The engine needs administrator rights (TUN adapter, WinDivert/nfqws2), so running the real app triggers a UAC / pkexec prompt.

## Make targets

| make | what |
|---|---|
| `build` | `go build ./cmd/...` |
| `test` | `go test ./...` |
| `test-lab` | `go test -tags lab ./...` |
| `arch` | architecture rules test (`arch_test.go`) |
| `vet`, `lint` | `go vet`, `golangci-lint` |
| `cross` | build for windows/amd64, linux/amd64, linux/arm64, linux/mipsle |
| `fetch`, `fetch-check` | download / verify pinned third-party binaries |
| `app` | build the Windows app folder `dist/app` |
| `e2e` | end-to-end lab (WSL2 or Linux, root); checklist in [docs/RELEASE.md](docs/RELEASE.md) |
| `lab-clean` | remove leftovers of a crashed lab run (root) |
| `clean` | remove `bin/` and `dist/` |

## Code layout

The Go code is a tree of modules. Each folder has an `API.md` contract, and a module may import only its direct children and the `lib/` folders of its ancestors; `arch_test.go` enforces this.

- `cmd/<binary>/`: one-line entry points
- `internal/`: the apps and their modules (`internal/lib/` is shared across apps)
- `api/`: HTTP API gateways for the UI
- `lab/`: the test lab
- `ui/`: the Tauri desktop app (its own rules in `ui/AGENTS.md`)
- `docs/`: architecture, UI spec, ADRs, release checklist

## Docs

- [docs/architecture.md](docs/architecture.md): module tree and placement
- [docs/UI.md](docs/UI.md): pages and user actions
- [api/desktop/API.md](api/desktop/API.md): the control API
- [docs/adr/](docs/adr/): architecture decisions
- [docs/RELEASE.md](docs/RELEASE.md): release checklist
- [docs/tasks/10-tcp-freeze-and-tunnel-transports.md](docs/tasks/10-tcp-freeze-and-tunnel-transports.md): TSPU per-flow packet freeze (2026-11 measurement), the gaps it exposes and the options for more tunnel transports
- [AGENTS.md](AGENTS.md): rules for AI agents working in this repo

## Safety rules

No MITM and no root certificates on a real system, no secrets or server addresses in the repo, polite probing, and never targeting censorship infrastructure. See [AGENTS.md](AGENTS.md).

## Status

Early but working: the analyzer, checker, desktop engine, control API and desktop UI are implemented. The router app is still planned. No license file has been added yet.
