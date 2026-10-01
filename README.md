# Actual Windows acceptance — not a browser simulation

These tests are intended to validate the delivered Windows EXE, not just its
build or its React design preview. The UI harness never injects a bridge,
changes application scan results, opens a browser, or starts a debugging
listener.

## What gets checked

- Genuine Windows process inventory, including the test process and Windows'
  valid PID 0 system entry.
- Default and custom FiveM paths, Unicode, spaces, folder scope, real file
  hashes, excluded cache/log/crash directories, and the 5,000-file limit.
- The existing embedded entry/loading/scan interface through Windows UI
  Automation: consent gates START, invalid paths show errors, actual file
  progress, review-priority order, and process details.
- Cancelled and completed reports are saved by the real UI and read back from
  disk. A cancelled/limited report must stay explicitly partial.
- The actual binary's manifest explicitly requests `asInvoker`, not elevation.
- The app is tested from a non-administrator, medium-integrity desktop session.
- No external browser child, no app-tree TCP listener, and close-while-scanning
  stops the application.

All fixture files and the child app's local user/cache folders are isolated
under a uniquely named temporary directory. The harness does not scan an
existing FiveM installation, read login fields, or change Windows security
settings. Reports are read locally and removed with the fixtures; only test
summaries and app-window screenshots are retained.

## Run on Windows

Go from `go.mod` and Microsoft Edge WebView2 Runtime must already be installed.
Open a **normal, non-elevated** PowerShell window on an unlocked desktop:

```powershell
.\scanner\windows-tests\run-acceptance.ps1
```

In the Replit workspace, the corresponding path is
`artifacts\fivem-guard\scanner\windows-tests\run-acceptance.ps1`.

`windows-evidence/run-summary.json` reports `windowsVerified: true` only after
all required tests pass. `acceptance-results.json` preserves individual
`passed`, `failed`, and `blocked` results; screenshots and logs provide evidence.
A failed or blocked check fails the workflow. A successful build, successful
core tests, or screenshots alone do **not** label the download final.

## GitHub Actions activation

The private test repository contains `windows-acceptance.yml` at its root.
The connected OAuth permission set cannot create `.github/workflows/*`.
Using GitHub's own website, edit that file and change its filename to:

```text
.github/workflows/windows-acceptance.yml
```

Commit to `main`. This activates the Windows workflow. The agent can then
inspect the results and fix issues through the existing connection.

The hosted `windows-2022` job performs real Windows core/build tests and
attempts the real UI harness. If its desktop is non-interactive or elevated,
the GUI acceptance remains **blocked**, not passed. Full acceptance then needs
an already configured Windows runner labelled `pc-checker-interactive`,
running interactively under a normal medium-integrity user. The workflow's
`interactive_runner` option selects that runner; the tests do not install a
runner, create accounts, disable UAC, or change machine permissions.

Test artifacts stay in the private repository and expire after 14 days.
App-window screenshots of the expanded process list can include process names;
do not publish them. Hosted test machines contain no user FiveM data. Actions
usage is governed by the GitHub account's plan and limits.

## Provenance and rebuilding

The private repository mirrors the scanner source, the embedded offline HTML,
and the tests, but not Replit secrets, user reports, or the rest of the project.
The embedded HTML is generated from the existing interface in the workspace:

```sh
pnpm --filter @workspace/fivem-guard build:desktop:ui
```

`app_windows_amd64.syso` embeds the explicit normal-user execution manifest.
To regenerate it after editing `app.manifest`, run from the scanner directory:

```sh
go run github.com/akavel/rsrc@v0.10.2 -manifest app.manifest -arch amd64 -o app_windows_amd64.syso
```