// AMM — native (Apple Silicon + Intel) re-implementation of
// prashantgupta24/automatic-mouse-mover.
//
// Same behaviour as the original: when the Mac has been idle for 60 seconds,
// nudge the mouse 1px (and back) so the session stays active. It never moves
// while you are using the computer.
//
// What's different under the hood:
//   * No global event hooks. Idle time comes from CGEventSource, so there is
//     no event tap (the main crash risk of the x86 build under Rosetta).
//   * All UI and timers run on the main thread.
//   * Optional launch-at-login via a LaunchAgent that also restarts the app
//     if it ever crashes (a normal Quit is respected).

import Cocoa
import ApplicationServices
import IOKit.pwr_mgt

let kVersion = "2.0.0"
let kIdleSeconds: TimeInterval = 60   // same as the original app
let kCheckEvery: TimeInterval = 10
let kFallbackBundleID = "com.qi.amm"

// MARK: - Launch at login (LaunchAgent, restarts on crash)

enum LoginItem {
    static var label: String { Bundle.main.bundleIdentifier ?? kFallbackBundleID }

    static var plistURL: URL {
        FileManager.default.homeDirectoryForCurrentUser
            .appendingPathComponent("Library/LaunchAgents/\(label).plist")
    }

    static var isEnabled: Bool {
        FileManager.default.fileExists(atPath: plistURL.path)
    }

    static func enable() throws {
        guard let exe = Bundle.main.executablePath else { return }
        let dict: [String: Any] = [
            "Label": label,
            "ProgramArguments": [exe],
            "RunAtLoad": true,
            "KeepAlive": ["SuccessfulExit": false],   // restart only after a crash
            "ThrottleInterval": 10,
            "ProcessType": "Interactive",
            "LimitLoadToSessionType": "Aqua",
        ]
        try FileManager.default.createDirectory(
            at: plistURL.deletingLastPathComponent(), withIntermediateDirectories: true)
        let data = try PropertyListSerialization.data(
            fromPropertyList: dict, format: .xml, options: 0)
        try data.write(to: plistURL, options: .atomic)
    }

    static func disable() {
        try? FileManager.default.removeItem(at: plistURL)
    }
}

// MARK: - Idle time

func systemIdleSeconds() -> TimeInterval {
    guard let anyEvent = CGEventType(rawValue: ~0) else { return 0 }
    return CGEventSource.secondsSinceLastEventType(.combinedSessionState, eventType: anyEvent)
}

// MARK: - Status dot

final class StatusDotView: NSView {
    var color: NSColor = .systemGray {
        didSet { needsDisplay = true }
    }

    override func draw(_ dirtyRect: NSRect) {
        color.setFill()
        NSBezierPath(ovalIn: bounds.insetBy(dx: 0.5, dy: 0.5)).fill()
    }

    // Let clicks fall through to the status bar button.
    override func hitTest(_ point: NSPoint) -> NSView? { nil }
}

// MARK: - App

final class AppController: NSObject, NSApplicationDelegate, NSMenuDelegate {
    private var isRunning = false
    private var screenLocked = false
    private var systemAsleep = false
    private var lastMoved: Date?
    private var moveCount = 0

    private var timer: Timer?
    private var activityToken: NSObjectProtocol?
    private var userActivityID: IOPMAssertionID = 0

    private var statusItem: NSStatusItem!
    private let statusDot = StatusDotView(frame: .zero)
    private let menu = NSMenu()
    private let infoItem = NSMenuItem(title: "", action: nil, keyEquivalent: "")
    private let permissionItem = NSMenuItem(title: "⚠️ Grant Accessibility Permission…",
                                            action: #selector(openAccessibilitySettings),
                                            keyEquivalent: "")
    private let startItem = NSMenuItem(title: "Start", action: #selector(startClicked),
                                       keyEquivalent: "")
    private let stopItem = NSMenuItem(title: "Stop", action: #selector(stopClicked),
                                      keyEquivalent: "")
    private let loginItem = NSMenuItem(title: "Launch at Login", action: #selector(toggleLoginItem),
                                       keyEquivalent: "")

    private let timeFormatter: DateFormatter = {
        let f = DateFormatter()
        f.dateFormat = "HH:mm"
        return f
    }()

    // MARK: Lifecycle

    func applicationDidFinishLaunching(_ notification: Notification) {
        // Only one copy at a time.
        let myPID = ProcessInfo.processInfo.processIdentifier
        let bundleID = Bundle.main.bundleIdentifier ?? kFallbackBundleID
        if NSRunningApplication.runningApplications(withBundleIdentifier: bundleID)
            .contains(where: { $0.processIdentifier != myPID }) {
            NSApp.terminate(nil)
            return
        }

        // Keep the login item pointing at this copy if the app was moved.
        if LoginItem.isEnabled { try? LoginItem.enable() }

        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        statusItem.menu = menu
        buildMenu()
        observeSystem()

        // Like the original: start moving as soon as the app opens.
        requestAccessibility(prompt: true)
        start()
    }

    func applicationWillTerminate(_ notification: Notification) {
        stop()
    }

    // MARK: Menu

    private func buildMenu() {
        menu.delegate = self
        menu.autoenablesItems = false

        let about = NSMenuItem(title: "About AMM", action: #selector(showAbout), keyEquivalent: "")
        let quit = NSMenuItem(title: "Quit", action: #selector(quit), keyEquivalent: "q")
        for item in [permissionItem, startItem, stopItem, loginItem, about, quit] {
            item.target = self
        }
        infoItem.isEnabled = false

        menu.addItem(about)
        menu.addItem(.separator())
        menu.addItem(infoItem)
        menu.addItem(permissionItem)
        menu.addItem(startItem)
        menu.addItem(stopItem)
        menu.addItem(.separator())
        menu.addItem(loginItem)
        menu.addItem(.separator())
        menu.addItem(quit)
    }

    private func refreshUI() {
        let paused = screenLocked
        let trusted = AXIsProcessTrusted()

        // Green = moving the mouse, yellow = running but needs attention
        // (no Accessibility permission, or paused while locked), gray = stopped.
        let state: (color: NSColor, text: String)
        if !isRunning {
            state = (.systemGray, "Stopped")
        } else if paused {
            state = (.systemYellow, "Paused (screen locked)")
        } else if !trusted {
            state = (.systemYellow, "Running · needs Accessibility permission")
        } else {
            state = (.systemGreen, "Running")
        }

        if let button = statusItem?.button {
            if button.image == nil,
               let image = NSImage(systemSymbolName: "computermouse.fill",
                                   accessibilityDescription: "AMM") {
                image.isTemplate = true
                button.image = image
            }
            button.appearsDisabled = !isRunning
            placeStatusDot(in: button)
            statusDot.color = state.color
            button.toolTip = "AMM – " + state.text
        }

        var info = state.text
        if let last = lastMoved {
            info += " · last moved \(timeFormatter.string(from: last))"
        }
        infoItem.title = info

        permissionItem.isHidden = trusted
        startItem.isEnabled = !isRunning
        stopItem.isEnabled = isRunning
        loginItem.state = LoginItem.isEnabled ? .on : .off
    }

    /// Small colored dot in the bottom-right corner of the menu bar icon.
    private func placeStatusDot(in button: NSStatusBarButton) {
        if statusDot.superview !== button {
            button.addSubview(statusDot)
        }
        let size: CGFloat = 6
        let b = button.bounds
        let y = button.isFlipped ? b.maxY - size - 3 : b.minY + 3
        statusDot.frame = NSRect(x: b.maxX - size - 2, y: y, width: size, height: size)
    }

    func menuWillOpen(_ menu: NSMenu) {
        refreshUI()
    }

    // MARK: Core

    private func start() {
        guard !isRunning else { return }
        isRunning = true
        // Opt out of App Nap so the timer stays on time.
        activityToken = ProcessInfo.processInfo.beginActivity(
            options: [.userInitiatedAllowingIdleSystemSleep],
            reason: "AMM keeps the session active")
        let t = Timer(timeInterval: kCheckEvery, target: self, selector: #selector(tick),
                      userInfo: nil, repeats: true)
        t.tolerance = 1
        RunLoop.main.add(t, forMode: .common)
        timer = t
        refreshUI()
    }

    private func stop() {
        guard isRunning else { return }
        isRunning = false
        timer?.invalidate()
        timer = nil
        if let token = activityToken {
            ProcessInfo.processInfo.endActivity(token)
            activityToken = nil
        }
        refreshUI()
    }

    @objc private func tick() {
        defer { refreshUI() }   // also picks up a newly granted permission
        guard isRunning, !systemAsleep, !screenLocked else { return }
        if systemIdleSeconds() >= kIdleSeconds {
            moveMouse()
        }
    }

    private func moveMouse() {
        if AXIsProcessTrusted() {
            let source = CGEventSource(stateID: .hidSystemState)
            let current = CGEvent(source: nil)?.location ?? .zero
            let dx: CGFloat = (moveCount % 2 == 0) ? 1 : -1
            let shifted = CGPoint(x: current.x + dx, y: current.y)
            for point in [shifted, current] {   // 1px and back
                if let event = CGEvent(mouseEventSource: source, mouseType: .mouseMoved,
                                       mouseCursorPosition: point, mouseButton: .left) {
                    event.post(tap: .cghidEventTap)
                }
            }
        }
        // Also report user activity to the power manager (needs no permission).
        _ = IOPMAssertionDeclareUserActivity("AMM user activity" as CFString,
                                             kIOPMUserActiveLocal, &userActivityID)
        lastMoved = Date()
        moveCount += 1
    }

    @discardableResult
    private func requestAccessibility(prompt: Bool) -> Bool {
        let key = kAXTrustedCheckOptionPrompt.takeUnretainedValue() as String
        return AXIsProcessTrustedWithOptions([key: prompt] as CFDictionary)
    }

    // MARK: Actions

    @objc private func startClicked() {
        if !AXIsProcessTrusted() { requestAccessibility(prompt: true) }
        start()
    }

    @objc private func stopClicked() {
        stop()
    }

    @objc private func toggleLoginItem() {
        if LoginItem.isEnabled {
            LoginItem.disable()
        } else {
            do {
                try LoginItem.enable()
            } catch {
                showAlert(title: "Could not enable Launch at Login", text: error.localizedDescription)
            }
        }
        refreshUI()
    }

    @objc private func openAccessibilitySettings() {
        requestAccessibility(prompt: true)
        if let url = URL(string:
            "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility") {
            NSWorkspace.shared.open(url)
        }
    }

    @objc private func showAbout() {
        showAlert(title: "AMM v\(kVersion)",
                  text: "Automatic Mouse Mover for macOS (Apple Silicon & Intel).\n\n"
                      + "Keeps your Mac awake and your status active by nudging the mouse "
                      + "when the Mac has been idle for 60 seconds.\n\n"
                      + "github.com/WhatKS/amm\n"
                      + "Based on github.com/prashantgupta24/automatic-mouse-mover (MIT).")
    }

    @objc private func quit() {
        stop()
        NSApp.terminate(nil)
    }

    private func showAlert(title: String, text: String) {
        NSApp.activate(ignoringOtherApps: true)
        let alert = NSAlert()
        alert.messageText = title
        alert.informativeText = text
        alert.addButton(withTitle: "OK")
        alert.runModal()
    }

    // MARK: System events

    private func observeSystem() {
        let ws = NSWorkspace.shared.notificationCenter
        ws.addObserver(self, selector: #selector(onWillSleep(_:)),
                       name: NSWorkspace.willSleepNotification, object: nil)
        ws.addObserver(self, selector: #selector(onDidWake(_:)),
                       name: NSWorkspace.didWakeNotification, object: nil)
        let dnc = DistributedNotificationCenter.default()
        dnc.addObserver(self, selector: #selector(onScreenLocked(_:)),
                        name: NSNotification.Name("com.apple.screenIsLocked"), object: nil)
        dnc.addObserver(self, selector: #selector(onScreenUnlocked(_:)),
                        name: NSNotification.Name("com.apple.screenIsUnlocked"), object: nil)
    }

    @objc private func onWillSleep(_ note: Notification) { systemAsleep = true }
    @objc private func onDidWake(_ note: Notification) { systemAsleep = false }
    @objc private func onScreenLocked(_ note: Notification) { screenLocked = true; refreshUI() }
    @objc private func onScreenUnlocked(_ note: Notification) { screenLocked = false; refreshUI() }
}

// MARK: - Entry point

let app = NSApplication.shared
let controller = AppController()
app.delegate = controller
app.setActivationPolicy(.accessory)
app.run()
