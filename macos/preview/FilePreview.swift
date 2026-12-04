import ImageIO
import AppKit
import AVKit
import QuickLookUI
import WebKit

// This process owns a single, client-local preview. Closing the window releases the downloaded file.
@MainActor
private final class PreviewWindow: NSObject, NSApplicationDelegate, NSWindowDelegate, WKNavigationDelegate, WKScriptMessageHandlerWithReply {
    let file: URL
    let title: String
    let mode: String
    let attachment: Bool
    let renderedMarkdown: URL?
    let documentURL: URL?
    private var pdf: NSPDFImageRep?
    private let pdfPage = NSImageView()
    private let pdfPosition = NSTextField(labelWithString: "")
    var reader: Process?
    var window: NSWindow?
    var loading: NSProgressIndicator?
    private var markdownToggle: NSButton?
    private weak var markdownWeb: WKWebView?
    private var siteRuleStore: WKContentRuleListStore?
    private var siteRules: WKContentRuleList?

    init(file: URL, title: String, mode: String, renderedMarkdown: URL?, documentURL: URL?) {
        self.file = file
        self.title = title
        self.attachment = mode.hasPrefix("attachment-")
        self.mode = attachment ? String(mode.dropFirst("attachment-".count)) : mode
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
        if attachment {
            NSEvent.addLocalMonitorForEvents(matching: .keyDown) { event in
                if event.keyCode == 53 {
                    window.performClose(nil)
                    return nil
                }
                return event
            }
        }
        window.delegate = self
        if mode == "image" {
            if let image = ImagePreview(file: file) { present(image) }
            else { showError() }
        } else if mode == "pdf" {
            // Draw one PDF page. Its annotations, links and actions have no input handler.
            if let data = try? Data(contentsOf: file), let document = NSPDFImageRep(data: data), document.pageCount > 0 {
                pdf = document
                pdfPage.imageScaling = .scaleProportionallyUpOrDown
                let controls = NSStackView(views: [
                    NSButton(title: "Previous", target: self, action: #selector(previousPDFPage)),
                    pdfPosition,
                    NSButton(title: "Next", target: self, action: #selector(nextPDFPage)),
                ])
                let pages = NSStackView(views: [pdfPage, controls])
                pages.orientation = .vertical
                pages.alignment = .centerX
                present(pages)
                pdfPage.widthAnchor.constraint(equalTo: pages.widthAnchor).isActive = true
                showPDFPage(0)
            } else { showError() }
        } else if mode == "media" {
            let viewer = AVPlayerView()
            viewer.controlsStyle = .inline
            viewer.player = AVPlayer(url: file)
            present(viewer)
        } else if mode != "document" {
            let configuration = WKWebViewConfiguration()
            configuration.websiteDataStore = .nonPersistent()
            if mode == "mcp-app" {
                configuration.userContentController.addScriptMessageHandler(self, contentWorld: .page, name: "skidLocal")
            } else if mode == "html", documentURL != nil {
                let directory = file.deletingLastPathComponent().appendingPathComponent("site-rules", isDirectory: true)
                do {
                    try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true)
                    siteRuleStore = WKContentRuleListStore(url: directory)
                    configuration.userContentController.addScriptMessageHandler(self, contentWorld: .page, name: "skidSites")
                } catch {
                    // The broker's ordinary browser policy remains available.
                }
            }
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
                let request = URLRequest(url: documentURL.appending(queryItems: [URLQueryItem(name: "nativeLinks", value: "1")]))
                if siteRuleStore != nil {
                    filterSites([], for: web) { applied in
                        if !applied {
                            web.configuration.userContentController.removeScriptMessageHandler(forName: "skidSites", contentWorld: .page)
                        }
                        web.load(request)
                    }
                } else {
                    web.load(request)
                }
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
        let ownership = NSTextField(labelWithString: attachment ? "Selected attachment" : mode == "mcp-app" ? "Conversation app" : mode == "html-output" ? "Generated output" : "Working copy at open")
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

    // Browser source expressions grant scheme upgrades. WebKit's request filter
    // can admit a single literal origin, including the exact scheme and port.
    private func filterSites(_ sites: [String], for web: WKWebView, done: @escaping (Bool) -> Void) {
        guard let store = siteRuleStore, let documentURL, let local = URLComponents(url: documentURL, resolvingAgainstBaseURL: false),
              let host = local.host, let port = local.port else { done(false); return }
        var allowed = ["http://" + host + ":" + String(port) + local.path]
        for site in sites {
            guard let url = URLComponents(string: site), ["http", "https"].contains(url.scheme),
                  url.host != nil, url.user == nil, url.password == nil, url.path.isEmpty,
                  url.query == nil, url.fragment == nil else { done(false); return }
            allowed.append(site + "/")
        }
        var rules: [[String: Any]] = [
            ["trigger": ["url-filter": "^https?://"], "action": ["type": "block"]],
            ["trigger": ["url-filter": "^wss?://"], "action": ["type": "block"]]
        ]
        for prefix in allowed {
            // Prefixes contain only a URL origin and the local broker's fixed UUID path.
            let pattern = "^" + prefix.replacingOccurrences(of: ".", with: "\\.")
                .replacingOccurrences(of: "[", with: "\\[").replacingOccurrences(of: "]", with: "\\]")
            rules.append(["trigger": ["url-filter": pattern, "url-filter-is-case-sensitive": true],
                          "action": ["type": "ignore-previous-rules"]])
        }
        guard let bytes = try? JSONSerialization.data(withJSONObject: rules), let source = String(data: bytes, encoding: .utf8)
        else { done(false); return }
        store.compileContentRuleList(forIdentifier: UUID().uuidString, encodedContentRuleList: source) { [weak self] list, _ in
            guard let self, let list else { done(false); return }
            let controller = web.configuration.userContentController
            controller.add(list)
            if let old = self.siteRules { controller.remove(old) }
            self.siteRules = list
            done(true)
        }
    }

    // Only the trusted shell may hand the user a reviewed local value. App documents
    // are opaque subframes; neither a proposed path nor an app-supplied URL is accepted.
    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        guard message.frameInfo.isMainFrame,
              let source = message.frameInfo.request.url, let documentURL,
              source.scheme == documentURL.scheme, source.host == documentURL.host,
              source.port == documentURL.port, source.path == documentURL.path else {
            replyHandler(nil, "Local action unavailable")
            return
        }
        if mode == "html", message.name == "skidSites", let sites = message.body as? [String], let web = message.webView {
            filterSites(sites, for: web) { replyHandler($0, nil) }
            return
        }
        guard mode == "mcp-app", message.name == "skidLocal",
              let window, window.attachedSheet == nil, let body = message.body as? [String: Any],
              let method = body["method"] as? String, let params = body["params"] as? [String: Any] else {
            replyHandler(nil, "Local action unavailable")
            return
        }
        if method == "client/copy-text" {
            guard params.count == 1, let text = params["text"] as? String, text.utf8.count <= 256 * 1024 else {
                replyHandler(nil, "Invalid clipboard text")
                return
            }
            let board = NSPasteboard.general
            board.prepareForNewContents(with: .currentHostOnly)
            if board.setString(text, forType: .string) { replyHandler([:], nil) }
            else { replyHandler(nil, "Copy failed") }
            return
        }
        guard ["client/open-file", "client/save-file"].contains(method), params.count == 3,
              let name = params["name"] as? String, !name.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty,
              name != ".", name != "..", name.utf16.count <= 200,
              name.rangeOfCharacter(from: CharacterSet(charactersIn: "/\\:*?\"<>|").union(.controlCharacters)) == nil,
              let mimeType = params["mimeType"] as? String, let encoded = params["data"] as? String,
              encoded.utf8.count <= ((25 * 1024 * 1024 + 2) / 3) * 4,
              let bytes = Data(base64Encoded: encoded), bytes.count <= 25 * 1024 * 1024 else {
            replyHandler(nil, "Invalid local file")
            return
        }
        if method == "client/save-file" {
            let panel = NSSavePanel()
            panel.nameFieldStringValue = name
            panel.beginSheetModal(for: window) { response in
                guard response == .OK, let destination = panel.url else {
                    replyHandler(["isError": true], nil)
                    return
                }
                guard let web = message.webView, let current = web.url,
                      current.scheme == documentURL.scheme, current.host == documentURL.host,
                      current.port == documentURL.port, current.path == documentURL.path else {
                    replyHandler(["isError": true], nil)
                    return
                }
                web.callAsyncJavaScript("return typeof window.skidAppMaySave === 'function' && await window.skidAppMaySave() === true",
                                        arguments: [:], in: nil, in: .page) { answer in
                    guard case let .success(value) = answer, value as? Bool == true else {
                        replyHandler(["isError": true], nil)
                        return
                    }
                    do {
                        let volume = try destination.deletingLastPathComponent().resourceValues(forKeys: [.volumeIsLocalKey])
                        guard destination.isFileURL, volume.volumeIsLocal == true else {
                            replyHandler(nil, "Choose a local destination")
                            return
                        }
                        try bytes.write(to: destination, options: .atomic)
                        replyHandler([:], nil)
                    } catch { replyHandler(nil, "Could not save the selected file") }
                }
            }
            return
        }
        let type = mimeType.components(separatedBy: ";")[0].trimmingCharacters(in: .whitespaces).lowercased()
        let alert = NSAlert()
        alert.messageText = name
        alert.addButton(withTitle: "Close")
        if type.hasPrefix("text/") || type == "application/json" {
            let text = NSTextView()
            text.isEditable = false
            text.isRichText = false
            text.isAutomaticLinkDetectionEnabled = false
            let limit = 64 * 1024
            text.string = String(decoding: bytes.prefix(limit), as: UTF8.self)
            if bytes.count > limit { alert.informativeText = "Showing the first 64 KiB" }
            let box = NSScrollView(frame: NSRect(x: 0, y: 0, width: 430, height: 250))
            box.hasVerticalScroller = true
            text.autoresizingMask = [.width]
            text.frame = box.contentView.bounds
            box.documentView = text
            alert.accessoryView = box
        } else if ["image/png", "image/jpeg"].contains(type),
                  let source = CGImageSourceCreateWithData(bytes as CFData, nil),
                  let format = CGImageSourceGetType(source) as? String, ["public.png", "public.jpeg"].contains(format),
                  let raster = CGImageSourceCreateThumbnailAtIndex(source, 0, [
                    kCGImageSourceCreateThumbnailFromImageAlways: true,
                    kCGImageSourceCreateThumbnailWithTransform: true,
                    kCGImageSourceThumbnailMaxPixelSize: 1024,
                  ] as CFDictionary) {
            let view = NSImageView(frame: NSRect(x: 0, y: 0, width: 430, height: 250))
            view.image = NSImage(cgImage: raster, size: .zero)
            view.imageScaling = .scaleProportionallyDown
            alert.accessoryView = view
        } else {
            replyHandler(nil, "No passive preview for this file type")
            return
        }
        alert.beginSheetModal(for: window) { _ in replyHandler([:], nil) }
    }

    private func showPDFPage(_ page: Int) {
        guard let pdf else { return }
        pdf.currentPage = min(max(page, 0), pdf.pageCount - 1)
        let image = NSImage(size: pdf.size)
        image.addRepresentation(pdf)
        pdfPage.image = image
        pdfPosition.stringValue = "\(pdf.currentPage + 1) / \(pdf.pageCount)"
    }

    @objc private func previousPDFPage() { if let pdf { showPDFPage(pdf.currentPage - 1) } }
    @objc private func nextPDFPage() { if let pdf { showPDFPage(pdf.currentPage + 1) } }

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
              ["document", "attachment-pdf", "attachment-image", "attachment-office", "attachment-rendered", "office", "media", "image", "rendered", "archive", "sqlite", "table", "markdown", "text", "html", "html-output", "mcp-app"].contains(args[1]),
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
