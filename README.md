# AMM: Automatic Mouse Mover

A tiny menu bar / system tray app that keeps your computer awake and your status active. After 60 seconds without input, it moves the mouse 1 pixel and back. It never moves while you're using the computer.

**macOS** (Apple Silicon + Intel) and **Windows** (x64 + ARM64). Neither build has dependencies.

<p align="center">
  <img src="docs/macos-menu.png" width="48%" alt="AMM menu on the macOS menu bar">
  &nbsp;
  <img src="docs/windows-menu.png" width="48%" alt="AMM menu in the Windows system tray">
</p>
<p align="center"><sub>macOS (left) and Windows (right). Mockups; the real menus use your system's own look.</sub></p>

This is a native rewrite of [prashantgupta24/automatic-mouse-mover](https://github.com/prashantgupta24/automatic-mouse-mover). The original ships only an Intel build for macOS, which runs under Rosetta on Apple Silicon and crashes from time to time.

## Download

Grab the latest zip from [Releases](../../releases):

| Platform | File |
|---|---|
| macOS 12+ (Apple Silicon & Intel) | `AMM-macOS-universal.zip` |
| Windows 10/11 x64 | `AMM-Windows-x64.zip` |
| Windows 11 ARM64 | `AMM-Windows-arm64.zip` |

The builds are not code-signed by a paid developer certificate, so the system warns you the first time:

- **macOS:** unzip, move `AMM.app` to Applications, and open it. If macOS blocks it, go to **System Settings → Privacy & Security** and click **Open Anyway**.
- **Windows:** unzip `AMM.exe` anywhere (for example `%LOCALAPPDATA%\AMM`) and run it. If SmartScreen appears, click **More info → Run anyway**.

## Menu

Both platforms share the same menu:

| Item | |
|---|---|
| About AMM | Version info |
| Running / Stopped · last moved HH:mm | Status |
| Start / Stop | AMM starts automatically when opened |
| Launch at Login | Starts AMM when you log in |
| Quit | |

A small dot on the icon shows the state at a glance:

<p align="center"><img src="docs/status-states.png" width="720" alt="Status dot states: green running, yellow needs attention, gray stopped"></p>

| Dot | Meaning |
|---|---|
| 🟢 Green | Running, and AMM can move the mouse |
| 🟡 Yellow | Running but needs attention: paused while the screen is locked, or (macOS) Accessibility permission is missing |
| ⚪ Gray, with a dimmed icon | Stopped |

## How it works

| | macOS | Windows |
|---|---|---|
| Idle time | `CGEventSource.secondsSinceLastEventType` | `GetLastInputInfo` |
| Nudge | `CGEvent` mouse move ±1px, plus `IOPMAssertionDeclareUserActivity` | `SendInput` mouse move ±1px, plus `SetThreadExecutionState` |
| Pauses when | screen locked, Mac asleep | session locked, PC asleep |
| Launch at Login | LaunchAgent in `~/Library/LaunchAgents` | `HKCU\…\CurrentVersion\Run` |
| Crash recovery | launchd restarts it (`KeepAlive`) | a small supervisor process restarts it |
| Code | `macos/Sources/main.swift` (Swift, AppKit) | `windows/main.go` (Go, plain Win32) |

On both platforms a normal **Quit** stays quit. AMM never installs global keyboard or mouse hooks and makes no network connections.

## macOS: Accessibility permission

Moving the cursor requires **System Settings → Privacy & Security → Accessibility → AMM**. If you build AMM yourself, each rebuild counts as a new app for macOS, so remove AMM from that list, add it again, and restart AMM. Without the permission, AMM still keeps the Mac awake, but the cursor doesn't move.

## Build from source

**macOS**: requires Xcode or the Command Line Tools.

```bash
cd macos
make            # build/AMM.app (universal)
make install    # copy to /Applications and open
```

**Windows**: requires Go 1.24+. It can be built on Windows, macOS, or Linux.

```bash
cd windows
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H windowsgui -s -w" -o AMM.exe .
```

On Windows PowerShell:

```powershell
cd windows
$env:GOOS="windows"; $env:GOARCH="amd64"; go build -trimpath -ldflags "-H windowsgui -s -w" -o AMM.exe .
```

`rsrc_windows_amd64.syso` holds the x64 exe's icon, version info, and DPI manifest. To regenerate it from `winres/amm.rc`, run `x86_64-w64-mingw32-windres --preprocessor=cpp -O coff -F pe-x86-64 -i amm.rc -o ../rsrc_windows_amd64.syso` inside `winres/`.

## Releasing

Create a release on GitHub (**Releases → Draft a new release**, new tag such as `v2.1.0`), or push a tag:

```bash
git tag v2.1.0 && git push origin v2.1.0
```

Either way, GitHub Actions builds all three zips and attaches them to that release.

## Uninstall

- **macOS:** untick Launch at Login, quit AMM, and delete `/Applications/AMM.app`.
- **Windows:** untick Launch at Login, quit AMM, and delete `AMM.exe`.

## License

MIT. Based on the original by Prashant Gupta.
