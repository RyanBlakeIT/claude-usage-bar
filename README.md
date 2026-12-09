# Claude Usage Bar (unofficial)

A tiny Windows tray app that shows your **claude.ai plan usage**, the same numbers
as *claude.ai → Settings → Usage*, as a small pill on the title bar of the **Claude desktop app** or **claude.ai
installed as a web app** in Edge or Chrome, plus a tray icon.

```
  5h [====    ] 42%   7d [==      ] 18%
```

> **Unofficial.** This project is not affiliated with, endorsed by, or supported
> by Anthropic. It reads the same internal endpoint the claude.ai Usage page uses,
> which is undocumented and could change without notice.

## Features

- **Title-bar pill** that follows the Claude window, hides when it's
  minimized, and sits just above it (not on top of other apps).
- **Works with the desktop app or the web app**: also attaches to claude.ai
  installed as an app from Microsoft Edge or Google Chrome (not regular browser
  tabs). Toggle it from the menu with *Also show on Claude web app*.
- **Color-coded bars**: green under 50%, amber 50–79%, red 80% and up.
- **Hover** the pill to see when each limit resets.
- **Drag** the pill anywhere on the title bar (position is remembered, separately
  for the desktop app and the web app).
- **Tray icon** showing your current 5-hour usage, with full details on hover.
- **Organization switcher** for accounts that belong to more than one workspace.
- **No pasting needed**: sign in once in an embedded browser window.
- Single small exe, no installer, no background services.

## Requirements

- Windows 10 or 11, 64-bit
- [Microsoft Edge WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/)
  (preinstalled on Windows 11 and most up-to-date Windows 10 machines)
- A claude.ai account

## Install

1. Download the zip for your PC from the [Releases](../../releases) page and
   extract it anywhere:
   - `ClaudeUsageBar-win-x64.zip` for most Intel/AMD PCs
   - `ClaudeUsageBar-win-arm64.zip` for Windows on ARM (Snapdragon / Copilot+ PCs)

   Not sure? *Settings → System → About → System type* says "x64-based" or
   "ARM-based".
2. Keep **`ClaudeUsageBar.exe`** and **`WebView2Loader.dll`** together in the same
   folder (the two must come from the same zip; they're architecture-specific).
3. Run `ClaudeUsageBar.exe`. Windows SmartScreen may warn because the exe isn't
   code-signed: choose **More info → Run anyway**.
4. A small window opens with the claude.ai login page. Sign in normally. Once your
   usage loads, the window hides itself and the pill appears on the Claude
   desktop app's title bar (or the claude.ai web app's, if you use that).

To start it automatically, right-click the tray icon and enable
**Start with Windows**.

## Using it

| Action | What it does |
| --- | --- |
| Hover the pill | Shows when each limit resets |
| Click the pill | Refreshes now (or reopens sign-in if your session expired) |
| Drag the pill | Moves it along the title bar |
| Right-click pill or tray icon | Opens the menu |

**Menu:** Refresh now · Open usage page · Organization ▸ · Account ▸ ·
Show on Claude title bar · Reset title bar position · Start with Windows · Exit

### Organizations

If your account belongs to more than one workspace, choose which one the pill
shows from **right-click → Organization**. Only Claude (chat) organizations are
listed; the matching developer/API Console organizations have no claude.ai usage
and are hidden.

### Manual sign-in (fallback)

If the embedded browser can't start on your machine, use
**right-click → Account → Add account manually** and paste your claude.ai
`sessionKey` cookie (from your browser's developer tools → Application →
Cookies → `https://claude.ai`). If you get a Cloudflare error, paste the
`cf_clearance` cookie as well, in the form `sessionKey=...; cf_clearance=...`.
Cookies pasted this way are encrypted with Windows DPAPI for your user account.

## Settings

Settings live in `%APPDATA%\ClaudeUsageBar\config.json`. Edit it while the app is
closed.

| Key | Default | Meaning |
| --- | --- | --- |
| `refreshSeconds` | `120` | How often to poll (minimum 30). It also refreshes when you switch to the Claude window if data is over a minute old. |
| `theme` | `"auto"` | `"auto"` matches the title bar, or `"dark"` / `"light"` |
| `offsetRight` / `offsetTop` | `150` / `6` | Pill position from the window's top-right corner, in DIPs (or just drag it) |
| `showOverlay` | `true` | Show the pill on the title bar |
| `targetProcess` | `"claude.exe"` | Process name of the Claude desktop app |
| `webApps` | `true` | Also attach to claude.ai installed as a web app |
| `webAppBrowsers` | `["msedge.exe", "chrome.exe"]` | Browsers whose web-app windows are checked (add e.g. `"brave.exe"` for other Chromium browsers) |
| `webOffsetRight` / `webOffsetTop` | `230` / `5` | Pill position on web-app windows |
| `userAgent` | Chrome UA | Manual accounts only: set this to the user-agent of the browser your `cf_clearance` cookie came from |
| `debugLog` | `false` | Write a diagnostic `webview.log` next to `config.json` |

## Privacy and security

- The app only talks to `claude.ai`. There is no telemetry, analytics, or other
  network traffic.
- Your login lives in a private WebView2 profile under
  `%LOCALAPPDATA%\ClaudeUsageBar\WebView2`, separate from your browsers and from
  the Claude desktop app. Delete that folder to sign out completely.
- Usage is fetched from inside the signed-in page (same-origin requests), so the
  app never extracts or stores your session cookie in the embedded mode.
- It does **not** read the Claude desktop app's data or any browser's cookies.
- If you enable `debugLog`, the log can include your organization names. Review it
  before attaching it to a public issue.

## How it works

The app hosts the Edge WebView2 control (via the official `WebView2Loader.dll`)
pointed at claude.ai. After you sign in, it periodically runs a small script in
that page that calls `/api/organizations` and
`/api/organizations/{id}/usage`, then posts the JSON back to the app. A real
browser engine handles login and Cloudflare, which is why no cookies need to be
copied. The overlay is a layered Win32 window positioned over the Claude desktop
window using WinEvent hooks, so it moves with the window without constant polling.

Everything is written in Go against the Win32 API directly (no cgo, no third-party
Go modules).

## Building from source

Requirements: Go 1.24+ on Windows, and PowerShell.

```powershell
./build.ps1
```

This builds the exe for x64 and ARM64, downloads the official
`Microsoft.Web.WebView2` package from NuGet, copies the matching
`WebView2Loader.dll` next to each exe, and produces
`dist\ClaudeUsageBar-win-x64.zip` and `dist\ClaudeUsageBar-win-arm64.zip`.
Pass `-Arch x64` or `-Arch arm64` to build only one, and
`-WebView2Version 1.0.xxxx.xx` to pin a specific SDK version.

The app icon and version info (`winres\icon.ico`, `winres\winres.json`) are
embedded with [go-winres](https://github.com/tc-hib/go-winres), which the script
runs via `go run`, so there's nothing extra to install. Pass `-Version 1.2.0` to
stamp a version; in GitHub Actions the release tag is used.

To build just the exe (from any OS):

```bash
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w" -o ClaudeUsageBar.exe .
# or GOARCH=arm64 for Windows on ARM
```

You'll still need the matching `WebView2Loader.dll` from the
[Microsoft.Web.WebView2 NuGet package](https://www.nuget.org/packages/Microsoft.Web.WebView2)
(`runtimes\win-x64\native\` or `runtimes\win-arm64\native\`) next to the exe.

Pushing a tag like `v1.0.0` runs the GitHub Actions workflow, which builds both
zips and attaches them to a GitHub Release (creating it, or updating one that
already exists for that tag).

## Troubleshooting

- **"Couldn't start the Microsoft Edge WebView2 engine"**: make sure
  `WebView2Loader.dll` is next to the exe, came from the same zip (x64 vs ARM64),
  and the WebView2 Runtime is installed.
  Set `"debugLog": true` and check `webview.log` for the failing step.
- **Pill is in the wrong place**: drag it, or use *Reset title bar position*.
- **No pill on the claude.ai web app**: it only attaches to claude.ai *installed*
  as an app (Edge: *… → Apps → Install Claude*; Chrome: *⋮ → Cast, save and share →
  Install page as app*), not to a tab. Make sure *Also show on Claude web app* is
  checked. With `"debugLog": true`, `webview.log` lists each candidate window and
  its app ID. The usage numbers come from the account you signed into in this
  app, not from the browser's session.
- **Antivirus or SmartScreen warnings**: the exe is unsigned. You can build it
  yourself from this source if you prefer.
- **Numbers stop updating**: your claude.ai session may have expired; click the
  pill to sign in again.

## License

MIT. See [LICENSE](LICENSE).

`WebView2Loader.dll` is a Microsoft redistributable from the WebView2 SDK and is
covered by Microsoft's own license, which is included in release zips as
`WebView2-LICENSE.txt`. It is not part of this repository.
