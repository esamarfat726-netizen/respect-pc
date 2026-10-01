# PC Checker — Windows app with the existing interface (experimental)

This is a **read-only inventory**, not a cheat detector. It lists running process names/PIDs and file metadata in a user-selected `FiveM.app` or `FiveM` directory. It hashes `.asi`, `.dll`, and `.exe` files within the published size limits. It never reads process memory, recovers deleted files, or uploads a report.

The executable opens the project's **existing React interface inside a Windows WebView2 window**. It does not launch an external browser or start a local HTTP server. All UI assets and fonts are embedded into the EXE; a restrictive content policy blocks page network connections and external assets. The application requires an installed **Microsoft Edge WebView2 Runtime** and reports a missing runtime explicitly rather than silently opening a different interface or downloading anything.

The existing entry and decorative startup screens are preserved. They are not authentication: the username/password fields are not read or sent anywhere. On the scan screen, enter the `FiveM.app` or `FiveM` folder, check the explicit consent box, and click START. The scan and report stay inside the application. Click **حفظ التقرير JSON** to write a new JSON file under your Windows user folder; the app shows the saved path. A partial scan is labeled as partial and includes warnings. Cancel an ongoing scan using the Cancel button.

The EXE includes the existing styled circular progress bar driven by real file inventory, a live list of recent files underneath, and gradual result reveal. The file count is discovered before processing; that discovery and process-inventory stage is shown as a status, not a fake timed percentage. Files with executable extensions (`.asi`, `.dll`, `.exe`) appear first as **review priorities based on type**, not confirmed dangerous files. There are no fabricated malware scores or safe verdicts. The saved JSON contains the full sorted inventory; the UI pages file and process lists 50 records at a time.

The user chose **not** to request administrator access (UAC). Windows does not provide a generic "permission to scan" prompt; consent is collected inside the application. Windows may deny access to protected processes or files; such failures are shown as warnings rather than bypassed.

## Build

From the workspace root (fonts are already vendored with their licenses):

```sh
pnpm --filter @workspace/fivem-guard build:desktop:ui
cd artifacts/fivem-guard/scanner
go test -race ./...
GOOS=windows GOARCH=amd64 go vet ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags='-H windowsgui' -o dist/PC-Checker-Windows-YourUI-preview.exe .
```

Run the executable on Windows with WebView2 Runtime installed. Its own window contains the existing entry/loading flow, folder field, consent box, circular START button, Cancel button, results, and Save button. Closing the window cancels an ongoing scan and stops the app. No external browser or console window is required. The older Win32-controls interface is retained behind the development-only `legacy_native` build tag; it is not a fallback and is not shipped in this export.

## Actual Windows acceptance

See `windows-tests/README.md`. The Windows-only tests use genuine process/file
inventory and local JSON files; `acceptance-ui.ps1` drives the actual embedded
window without a fake bridge or a debugging listener. All required UI and
normal-user checks must pass before `run-summary.json` sets `windowsVerified`.
Elevated or non-interactive CI sessions remain blocked rather than being
reported as successful desktop acceptance.

The Windows executable now embeds an explicit `asInvoker`, `uiAccess=false`
execution manifest in `app_windows_amd64.syso`. Rebuild that resource after any
manifest change using the command in the acceptance README.

**Verification limit:** Cross-compilation and Linux unit tests do not substitute for a real Windows run. Test on Windows before distributing this executable as a finished scanner. The existing Replit web preview's START counter is still visual-only and does not launch this program.

See `WINDOWS-TRYOUT.txt` in the download for the Windows acceptance checklist. This package remains an experimental tryout, not a final release.

## Current limits

- `tasklist.exe` may fail or omit protected processes. Such failures appear as warnings, not clean results. The application does not seek elevated permissions.
- The folder must exist and be named `FiveM.app` or `FiveM`; symlinks are not followed.
- Paths that resolve through a junction/symlink are rejected; files are hashed only after checking their opened handle still resolves inside the selected folder. This is not a forensic guarantee against all concurrent filesystem changes.
- `cache`, `logs`, and `crashes` are excluded. At most 5000 regular files are listed.
- Only `.asi`, `.dll`, and `.exe` files no larger than 64 MiB are hashed, up to 256 MiB total.
- File names, hashes, process names, and timestamps alone cannot establish that a user cheated.