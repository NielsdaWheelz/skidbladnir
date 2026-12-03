import AppKit
import AVKit
import QuickLookUI
import WebKit

// This process owns a single, client-local preview. Closing the window releases the downloaded file.
@MainActor
private final class PreviewWindow: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate {
    let file: URL
    let title: String
    let mode: String
    let renderedMarkdown: URL?
    let documentURL: URL?
    var reader: Process?
    var window: NSWindow?
    var loading: NSProgressIndicator?
    private var markdownToggle: NSButton?
    private weak var markdownWeb: WKWebView?

    init(file: URL, title: String, mode: String, renderedMarkdown: URL?, documentURL: URL?) {
        self.file = file
        self.title = title
        self.mode = mode
        self.renderedMarkdown = renderedMarkdown
        self.documentURL = documentURL
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let rect = NSRect(x: 0, y: 0, width: 760, height: 540)
        let window = NSWindow(contentRect: rect,
            styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        self.window = window
        window.isReleasedWhenClosed = false
        window.title = title
        window.delegate = self
        if mode == "image" {
            if let image = ImagePreview(file: file) { present(image) }
            else { showError() }
        } else if mode == "media" {
            let viewer = AVPlayerView()
            viewer.controlsStyle = .inline
            viewer.player = AVPlayer(url: file)
            present(viewer)
        } else if mode != "document" {
            let configuration = WKWebViewConfiguration()
            configuration.websiteDataStore = .nonPersistent()
            configuration.defaultWebpagePreferences.allowsContentJavaScript = documentURL != nil || mode == "office"
            let web = WKWebView(frame: rect, configuration: configuration)
            let indicator = NSProgressIndicator()
            indicator.style = .spinning
            indicator.controlSize = .regular
            indicator.translatesAutoresizingMaskIntoConstraints = false
            web.addSubview(indicator)
            NSLayoutConstraint.activate([
                indicator.centerXAnchor.constraint(equalTo: web.centerXAnchor),
                indicator.centerYAnchor.constraint(equalTo: web.centerYAnchor),
            ])
            indicator.startAnimation(nil)
            loading = indicator
            web.navigationDelegate = self
            if renderedMarkdown != nil { markdownWeb = web }
            present(web)
            if let documentURL {
                web.load(URLRequest(url: documentURL.appending(queryItems: [URLQueryItem(name: "nativeLinks", value: "1")])))
            } else if mode == "rendered" || mode == "office" {
                web.loadFileURL(file, allowingReadAccessTo: file)
            } else {
                inspect(web, query: "")
            }
        } else {
            guard let preview = QLPreviewView(frame: rect, style: .normal) else {
                NSApp.terminate(nil)
                return
            }
            preview.autostarts = false
            preview.previewItem = file as NSURL
            present(preview)
        }
        window.center()
        NSApp.activate()
        window.makeKeyAndOrderFront(nil)
        // The terminal owns the foreground when its explicit preview action launches this helper.
        window.orderFrontRegardless()
    }

    private func present(_ viewer: NSView) {
        let frame = NSView()
        let ownership = NSTextField(labelWithString: mode == "mcp-app" ? "Conversation app" : mode == "html-output" ? "Generated output" : "Working copy at open")
        ownership.font = .preferredFont(forTextStyle: .caption1)
        ownership.textColor = .secondaryLabelColor
        ownership.translatesAutoresizingMaskIntoConstraints = false
        viewer.translatesAutoresizingMaskIntoConstraints = false
        frame.addSubview(ownership)
        if renderedMarkdown != nil {
            let toggle = NSButton(title: "Show source", target: self, action: #selector(showMarkdownSource))
            toggle.bezelStyle = .rounded
            toggle.translatesAutoresizingMaskIntoConstraints = false
            frame.addSubview(toggle)
            NSLayoutConstraint.activate([
                toggle.trailingAnchor.constraint(equalTo: frame.trailingAnchor, constant: -12),
                toggle.centerYAnchor.constraint(equalTo: ownership.centerYAnchor),
            ])
            markdownToggle = toggle
        }
        frame.addSubview(viewer)
        NSLayoutConstraint.activate([
            ownership.leadingAnchor.constraint(equalTo: frame.leadingAnchor, constant: 14),
            ownership.topAnchor.constraint(equalTo: frame.topAnchor, constant: 6),
            viewer.topAnchor.constraint(equalTo: ownership.bottomAnchor, constant: 6),
            viewer.leadingAnchor.constraint(equalTo: frame.leadingAnchor),
            viewer.trailingAnchor.constraint(equalTo: frame.trailingAnchor),
            viewer.bottomAnchor.constraint(equalTo: frame.bottomAnchor),
        ])
        window?.contentView = frame
    }

    @objc private func showMarkdownSource() {
        guard let web = markdownWeb else { return }
        inspect(web, query: "view=source")
    }

    // Re-read the private snapshot for navigation. An archive member is never a host pathname.
    private func inspect(_ web: WKWebView, query: String) {
        guard reader == nil, let executable = Bundle.main.executableURL else { return }
        if let renderedMarkdown {
            markdownToggle?.isHidden = !query.isEmpty
            if query.isEmpty {
                web.loadFileURL(renderedMarkdown, allowingReadAccessTo: renderedMarkdown)
                return
            }
        }
        let python = executable.deletingLastPathComponent().deletingLastPathComponent()
            .appendingPathComponent("bin/python3.12")
        let process = Process()
        let output = Pipe()
        process.executableURL = python
        process.arguments = ["-I", "-B", "-m", "skid_managed._file_preview", "--inspect", mode, title, file.path, query]
        process.standardOutput = output
        process.standardError = FileHandle.nullDevice
        do {
            try process.run()
        } catch {
            showError()
            return
        }
        reader = process
        Task {
            let html = await Task.detached(priority: .userInitiated) {
                let data = try? output.fileHandleForReading.readToEnd()
                process.waitUntilExit()
                return process.terminationStatus == 0 ? data.flatMap { String(data: $0, encoding: .utf8) } : nil
            }.value
            reader = nil
            if let html {
                web.loadHTMLString(html, baseURL: nil)
                web.window?.makeFirstResponder(web)
            } else {
                showError()
            }
        }
    }

    func windowWillClose(_ notification: Notification) {
        if let reader, reader.isRunning { reader.terminate() }
    }

    func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
        if loading != nil, documentURL != nil { webView.window?.makeFirstResponder(webView) }
        loading?.removeFromSuperview()
        loading = nil
    }

    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        showError()
    }

    private func showError() {
        let message = NSTextField(wrappingLabelWithString: "This file could not be previewed.")
        message.alignment = .center
        let stack = NSStackView(views: [message])
        stack.orientation = .vertical
        stack.distribution = .gravityAreas
        present(stack)
    }

    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if let documentURL, let url = action.request.url {
            let root = documentURL.path.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
            let withinPreview = url.scheme == documentURL.scheme && url.host == documentURL.host
                && url.port == documentURL.port && (url.path == "/" + root || url.path.hasPrefix("/" + root + "/"))
            if withinPreview || url.absoluteString == "about:blank" {
                decisionHandler(.allow)
                return
            }
            decisionHandler(.cancel)
            if mode != "mcp-app", action.navigationType == .linkActivated, ["https", "http"].contains(url.scheme),
               let window, window.attachedSheet == nil {
                if action.sourceFrame.isMainFrame {
                    NSWorkspace.shared.open(url)
                    return
                }
                let ask = NSAlert()
                ask.messageText = "Open link in your browser?"
                ask.informativeText = url.absoluteString
                ask.addButton(withTitle: "Open link")
                ask.addButton(withTitle: "Cancel")
                ask.beginSheetModal(for: window) { answer in
                    if answer == .alertFirstButtonReturn { NSWorkspace.shared.open(url) }
                }
            }
            return
        }
        if mode == "office" {
            let url = action.request.url
            let localWindow = action.targetFrame?.isMainFrame == true && url == file
            let passivePage = action.targetFrame?.isMainFrame == false && action.navigationType == .other
                && ["about:srcdoc", "about:blank"].contains(url?.absoluteString ?? "")
            decisionHandler(localWindow || passivePage ? .allow : .cancel)
            return
        }
        guard action.targetFrame?.isMainFrame == true, let url = action.request.url else {
            decisionHandler(.cancel)
            return
        }
        if let renderedMarkdown, url == renderedMarkdown {
            decisionHandler(.allow)
        } else if mode == "rendered" {
            decisionHandler(url == file ? .allow : .cancel)
        } else if url.absoluteString == "about:blank" && action.navigationType == .other {
            decisionHandler(.allow)
        } else {
            decisionHandler(.cancel)
            if url.scheme == "skid-preview", url.host == "file", url.path == "/" {
                inspect(webView, query: URLComponents(url: url, resolvingAgainstBaseURL: false)?.percentEncodedQuery ?? "")
            }
        }
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
}

@main
private struct FilePreviewApp {
    @MainActor static func main() {
        let args = CommandLine.arguments
        if args.count == 3, args[1] == "capture-window", args[2].hasPrefix("/") {
            CaptureWindow.present(URL(fileURLWithPath: args[2]))
            return
        }
        guard args.count == 4 || args.count == 5,
              ["document", "office", "media", "image", "rendered", "archive", "sqlite", "table", "markdown", "text", "html", "html-output", "mcp-app"].contains(args[1]),
              args[3].hasPrefix("/") else { exit(2) }
        let browserDocument = args[1] == "html" || args[1] == "html-output" || args[1] == "mcp-app"
        let documentURL = browserDocument && args.count == 5 ? URL(string: args[4]) : nil
        if browserDocument {
            guard let url = documentURL, url.scheme == "http", url.host == "127.0.0.1", url.port != nil,
                  url.user == nil, url.password == nil, url.pathComponents.count == 2 else { exit(2) }
        } else if args.count == 5 && (args[1] != "markdown" || !args[4].hasPrefix("/")) { exit(2) }
        let file = URL(fileURLWithPath: args[3])
        let context = PreviewWindow(file: file, title: args[2], mode: args[1],
                                    renderedMarkdown: args.count == 5 && args[1] == "markdown" ? URL(fileURLWithPath: args[4]) : nil,
                                    documentURL: documentURL)
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.delegate = context
        let menu = NSMenu()
        let root = menu.addItem(withTitle: "", action: nil, keyEquivalent: "")
        root.submenu = NSMenu()
        root.submenu?.addItem(withTitle: "Close Preview", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        app.mainMenu = menu
        withExtendedLifetime(context) { app.run() }
    }
}
