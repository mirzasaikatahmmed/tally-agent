# Tally agent

A small program (one `.exe`, no install needed) for the computer that can reach Tally. When someone presses **Sync** on a branch in the
the ERP, the agent reads Tally and sends the vouchers to the ERP, which adds the ones it does not have yet.

* It only **reads** from Tally. It never writes to it.
* The ERP never connects to Tally, so Tally's port is not opened to the internet. The agent calls the ERP, not the other way round.
* It **updates itself**: publish a new release here and every agent installs it within about 6 hours.

## Install on the Tally computer (once per branch)

1. In Tally turn on the HTTP server (F1 Help → Settings → Connectivity, port 9000).
2. In the ERP open **Settings → Branches**, edit the branch and fill in **Tally address** (usually `127.0.0.1`) and **port** (`9000`).
   Then press **Agent secret** and copy the secret. It is shown once.
3. Download [`tally-agent-setup.exe`](../../releases/latest/download/tally-agent-setup.exe) on that computer and run it as Administrator
   (Windows may show a "publisher unknown" warning because the program is not code-signed: choose *More info → Run anyway*).
4. Fill in the ERP address, the agent secret and (optionally) the first day of the books, then finish. The agent is installed in
   `C:\Program Files\TallyAgent`, started, and set to start whenever Windows starts, **without anyone signing in**. It restarts by itself if it stops.
5. Check that Tally can be read (sends nothing), in a Command Prompt opened as Administrator:

   ```
   "C:\Program Files\TallyAgent\tally-agent.exe" check --from 2026-12-01 --tally 127.0.0.1:9000
   ```

   It should print `Looks right.` If it says "Something is missing", send its output to the developer.

Silent install (for scripts): `tally-agent-setup.exe /VERYSILENT /ERPURL=https://... /TOKEN=... /BOOKSFROM=2024-03-01`.
Running the installer again keeps the existing `agent.json`. Uninstall from **Settings → Apps → Tally Agent**; that stops the agent and deletes its folder.
`agent.json` holds the secret, so the installer lets only Administrators and SYSTEM read it.

### Without the installer

Download `tally-agent-windows-amd64.exe` from the [latest release](../../releases/latest), put it in a folder as `tally-agent.exe`, copy
`agent.example.json` next to it as `agent.json` and fill it in. Then `tally-agent run` (leave the window open), or, in an Administrator
Command Prompt, `tally-agent install` to start it at boot as a scheduled task (`tally-agent uninstall` removes it).

The agent writes `agent.log` next to itself.

## Settings

`agent.json` (next to the program), or environment variables of the same name in capitals (`ERP_URL`, `AGENT_TOKEN`, ...). Environment wins.

| Setting | Default | Meaning |
| --- | --- | --- |
| `erp_url` | | The ERP's API address |
| `agent_token` | | The branch's agent secret (keep this file private) |
| `books_from` | | First day of the books; used only when the ERP asks for everything |
| `poll_seconds` | 5 | How often to ask the ERP for a Sync request |
| `tally_pause_ms` | 400 | Pause after each request to Tally, which is easily overloaded |
| `auto_update` | true | Install newer releases automatically |
| `update_repo` | this repository | Where releases come from (`owner/name`) |

## What a Sync does

* Adds ledgers, groups and stock items the ERP lacks, and every voucher it does not have (vouchers are told apart by Tally's own id).
* Changes nothing that is already there and deletes nothing. A voucher edited or deleted in Tally after it was imported is not changed in the ERP.
* A routine Sync reads from 45 days before the newest voucher the ERP has; **Full sync** reads everything from `books_from`.
* Pressing Sync again is safe.

## Updates

Every 6 hours, and at start, the agent asks GitHub for the latest release. If it is newer, the agent downloads the program for this system,
checks it against the release's `checksums.txt`, replaces itself and exits so Task Scheduler starts the new version a minute later (if you
started it by hand, start it again). The installer is only needed for the first install. If anything fails it keeps running the current version and writes the reason to `agent.log`.
It never updates in the middle of a Sync. Run `tally-agent update` to update right now.

Trust: the agent runs whatever the newest release of this repository contains, so only the repository owner may publish releases.
The checksum protects against a damaged download, not against a compromised repository. Set `"auto_update": false` to turn it off.

## Publishing a new version (developers)

```
git tag v0.2.0 && git push origin v0.2.0
```

The Release workflow runs the tests, builds Windows/Linux/macOS programs with the version inside, builds the Windows installer
(`installer/tally-agent.iss`, Inno Setup), writes `checksums.txt` and publishes the release. CI also builds the installer on every PR and
keeps it as a downloadable artifact for 3 days, so installer changes can be tried before a release. A program built by hand (`go build`) reports `dev` and never updates itself.

```
go test ./...
go build -ldflags "-X main.version=v0.2.0" -o tally-agent.exe ./cmd/tally-agent     # Windows: GOOS=windows GOARCH=amd64
```

## Layout

```
cmd/tally-agent     command line (run, check, update, install, uninstall, version)
internal/config     agent.json and environment settings
internal/tally      read-only requests to Tally, XML parsing
internal/erp        calls to the ERP's /api/tally-agent endpoints
internal/syncer     the Sync loop
internal/updater    self-update from GitHub releases
internal/wintask    Windows Task Scheduler install (boot, SYSTEM)
installer/          Inno Setup script for tally-agent-setup.exe
```
