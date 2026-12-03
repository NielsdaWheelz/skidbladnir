import AppKit
import ScreenCaptureKit

// One explicit system selection owns both the pixels and their window metadata.
@MainActor
final class CaptureWindow: NSObject, NSApplicationDelegate, SCContentSharingPickerObserver {
    let destination: URL
    init(_ destination: URL) { self.destination = destination }

    static func present(_ file: URL) {
        DispatchQueue.global().async {
            _ = FileHandle.standardInput.readData(ofLength: 1)
            exit(2)
        }
        let chooser = CaptureWindow(file)
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        app.delegate = chooser
        withExtendedLifetime(chooser) { app.run() }
    }

    func applicationDidFinishLaunching(_ notification: Notification) {
        let picker = SCContentSharingPicker.shared
        var configuration = SCContentSharingPickerConfiguration()
        configuration.allowedPickerModes = [.singleWindow]
        configuration.allowsChangingSelectedContent = false
        picker.defaultConfiguration = configuration
        picker.add(self)
        picker.isActive = true
        NSApp.activate()
        picker.present(using: .window)
    }

    nonisolated func contentSharingPicker(_ picker: SCContentSharingPicker, didCancelFor stream: SCStream?) { exit(2) }
    nonisolated func contentSharingPickerStartDidFailWithError(_ error: Error) { exit(1) }

    nonisolated func contentSharingPicker(_ picker: SCContentSharingPicker, didUpdateWith filter: SCContentFilter, for stream: SCStream?) {
        Task { @MainActor in
            guard filter.style == .window, filter.includedWindows.count == 1, let window = filter.includedWindows.first else { exit(1) }
            let points = filter.contentRect.size
            let pixelsPerPoint = CGFloat(filter.pointPixelScale)
            let size = CGSize(width: points.width * pixelsPerPoint, height: points.height * pixelsPerPoint)
            guard size.width > 0, size.height > 0 else { exit(1) }
            let scale = min(1, 2560 / size.width, 1600 / size.height)
            let config = SCStreamConfiguration()
            config.width = max(1, Int((size.width * scale).rounded()))
            config.height = max(1, Int((size.height * scale).rounded()))
            config.showsCursor = false
            config.ignoreShadowsSingleWindow = true
            do {
                let image = try await SCScreenshotManager.captureImage(contentFilter: filter, configuration: config)
                let bitmap = NSBitmapImageRep(cgImage: image)
                guard let bytes = bitmap.representation(using: .png, properties: [:]) else { exit(1) }
                try bytes.write(to: destination, options: .withoutOverwriting)
                var source: [String: String] = [:]
                if let app = window.owningApplication?.applicationName, !app.isEmpty { source["appName"] = app }
                if let title = window.title, !title.isEmpty { source["windowTitle"] = title }
                FileHandle.standardOutput.write(try JSONEncoder().encode(source))
                exit(0)
            } catch { exit(1) }
        }
    }
}
