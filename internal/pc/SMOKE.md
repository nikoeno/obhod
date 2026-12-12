# Smoke checklist — splitter (internal/pc)

Manual checks that need a real machine and administrator rights. The automated tests cover the logic with fakes; none of them starts a real TUN or intercepts real packets. Run these before a release and after changing `procman`, `singbox`, `desync` or the lifecycle in `app.go`.

Automated part (no admin rights): `go test -tags integration ./internal/pc/... ./api/desktop/` generates configs and runs the pinned `sing-box check` on them (`internal/pc/singbox`, `api/desktop` `TestCheckConfigWithPinnedSingBox`). `winws2.exe` asks for elevation even for `--help`, so the renderer test only checks that every emitted flag name occurs in the binary.

## Prepare

1. `make fetch` (pinned binaries into `third_party/bin/<os>-<arch>/`), then `make build`.
2. Put the tunnel outbound (a sing-box outbound as JSON, with `"server"` set to the VPS IP address) into the secrets directory as `tunnel.json`, and write `app.yaml` (candidate list, `desync.strategy`). Paths: `paths.Default("splitter")`, or set `paths.root`.
3. `splitter check-config` must print `config ok` and `sing-box check: ok`.

## Windows (elevated terminal)

1. `splitter run`: the TUN interface appears, `winws2.exe` and `sing-box.exe` run, the log shows `state=connected`.
2. Open the status page (`http://127.0.0.1:9091/`): routes, processes and the network label are shown; `Savings` changes while you browse.
3. Open a domain that is on the `desync` route and one on `tunnel`; check in the status page (or the Clash API) that connections carry the `desync` / `tunnel` tag.
4. End the `splitter.exe` process from Task Manager (kill, not Ctrl+C): `sing-box.exe` and `winws2.exe` must be gone within a few seconds (Job Object).
5. Start again: no `already running` error (stale processes under `third_party/bin` are cleaned up at start).
6. Switch Wi-Fi to Ethernet (or the other way): after about 3 s the log shows `network change`, and `winws2.exe` is restarted with the new interface index.
7. `splitter run --ui --parent-pid <pid of a notepad>`: starts disconnected; closing that notepad shuts splitter down.
8. A non-elevated `splitter run` exits with code 2 and prints how to start elevated.

## Linux (root)

The lab (`make e2e`, see [docs/RELEASE.md](../../docs/RELEASE.md)) covers what used to be manual here: the missing `inet splitter` table and its printed commands, the queue rule, the reload after applying it, both children dying on `kill -9` without orphans, the leftovers ([docs/RECOVERY.md](../../docs/RECOVERY.md)) and the teardown. See the `TestRouting` and `TestLifecycle` scenarios in the report; do not repeat them by hand.

What the lab cannot cover, on a real Linux host (not a namespace):

1. `splitter run` on the real uplink: apply the printed `nft` commands (they name the real interface), run again, open a few real sites direct, through the desync engine and through the tunnel.
2. The cleanup commands of the Linux section of `docs/RECOVERY.md` work on the host after a `kill -9`; nothing else in `nft list ruleset` changed.
3. Run `go test ./internal/pc/procman` as a normal user: the Linux-only tests (`TestStopTimeoutKills`, kill-on-parent-exit) have only been compile-checked on Windows so far.

## Subscriptions (Windows, packaged app)

Manual verification of `docs/tasks/09-happ-subscriptions.md`. These need a real provider, real ISP blocking, or elevation that agents must never use. The lab (`TestSubscription`, 23 rows in the `make e2e` report) covers the logic against a fake provider; none of it ran against a real one. Run these on Windows with the packaged app (`make app`), and write pass or fail for each step in the report. **Do not paste URLs, host names or addresses into the report** (the subscription URL is a secret).

Before step 1, run `go run ./scripts/subinspect` on your own subscription (the URL goes in through stdin) and keep its counts: server totals per scheme and transport. If the provider only answers Happ's own client, sends JSON, or the link is `happ://crypt*`, stop and tell the maintainer (the plan's stop conditions).

1. **Real subscription:** add it. The expected server count appears, and the skipped counts match the `subinspect` output.
2. **Real traffic:** activate a server and connect. A blocked site opens, and a direct site still goes direct.
3. **Details:** the name, usage and expiry match the provider's own panel.
4. **Refresh while connected:** press **Refresh** during a video call or a download. The connection does not drop if nothing changed.
5. **Provider down:** block the provider's domain with a local mechanism you are comfortable with, or test with the network off, then refresh. A clear error appears and the servers stay.
6. **Provider blocked on your real ISP (if it is):** note the result. It decides whether the tunnel fallback (decision 46) deserves its own task.
7. **Encrypted link:** paste a `happ://crypt` link. The message asks for the plain URL and nothing is stored.
8. **Restart:** quit, reopen and connect. Everything is retained, and the first automatic refresh arrives after the startup delay.
9. **Removal:** while connected, removing the subscription that holds the active server is refused. After disconnecting it works, and `subscriptions.json` no longer contains it.
10. **Leak check:** search the app's logs and `C:\ProgramData\splitter` for the URL's token, using a text search on your own machine. Only `secrets\servers\subscriptions.json` may contain it. Check that file with `icacls`: mode 0600 does not restrict access on Windows, so if ordinary users can read it, report that (the existing server files have the same exposure, so it is a separate issue).
11. **Comparison:** the servers that work in Happ also work here, except those reported as skipped.
12. **Long run:** leave the app running past one refresh interval, then confirm the last-update time moved without an unexpected restart.

Known behaviour, not a failure: a refresh right after you switch between Wi-Fi and Ethernet can fail once with "Could not reach your provider" and the next one works; after an app restart a rejected active-server update is tried once more.
