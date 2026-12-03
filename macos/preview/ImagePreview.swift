import AppKit

// Fit never enlarges a small image. Explicit zoom keeps the native image inside a scrollable canvas.
@MainActor
final class ImagePreview: NSView {
    private let picture = NSImageView()
    private let expandButton = NSButton()
    private let canvas = NSView()
    private let scroll = NSScrollView()
    private let label = NSTextField(labelWithString: "")
    private let controls = NSStackView()
    private let sourceSize: NSSize
    private var zoom: CGFloat?

    init?(file: URL) {
        guard let image = NSImage(contentsOf: file),
              let raster = image.representations.max(by: { $0.pixelsWide < $1.pixelsWide }),
              raster.pixelsWide > 0, raster.pixelsHigh > 0 else { return nil }
        sourceSize = NSSize(width: raster.pixelsWide, height: raster.pixelsHigh)
        super.init(frame: .zero)
        picture.image = image
        picture.animates = true
        picture.imageScaling = .scaleAxesIndependently
        canvas.addSubview(picture)
        expandButton.isTransparent = true
        expandButton.setAccessibilityLabel("Expand image")
        expandButton.target = self
        expandButton.action = #selector(expand)
        canvas.addSubview(expandButton)
        scroll.documentView = canvas
        scroll.hasHorizontalScroller = true
        scroll.hasVerticalScroller = true
        scroll.autohidesScrollers = true
        scroll.drawsBackground = false
        addSubview(scroll)
        controls.addArrangedSubview(NSTextField(labelWithString: "\(raster.pixelsWide) × \(raster.pixelsHigh)"))
        for (name, action) in [
            ("Zoom out", #selector(zoomOut)), ("Zoom in", #selector(zoomIn)),
            ("Fit", #selector(fit)), ("Actual size", #selector(actual)),
        ] {
            let button = NSButton(title: name, target: self, action: action)
            button.bezelStyle = .rounded
            controls.addArrangedSubview(button)
        }
        label.font = .monospacedDigitSystemFont(ofSize: NSFont.smallSystemFontSize, weight: .regular)
        controls.addArrangedSubview(label)
        controls.spacing = 6
        addSubview(controls)
    }

    required init?(coder: NSCoder) { nil }

    override func viewDidMoveToWindow() {
        super.viewDidMoveToWindow()
        window?.collectionBehavior.insert(.fullScreenPrimary)
    }

    private var fitScale: CGFloat {
        min(1, max(1, scroll.contentSize.width - 32) / sourceSize.width,
            max(1, scroll.contentSize.height - 32) / sourceSize.height)
    }

    @objc private func zoomOut() { zoom = max(0.05, (zoom ?? fitScale) / 1.25); needsLayout = true }
    @objc private func zoomIn() { zoom = min(8, (zoom ?? fitScale) * 1.25); needsLayout = true }
    @objc private func fit() { zoom = nil; needsLayout = true }
    @objc private func actual() { zoom = 1; needsLayout = true }
    @objc private func expand() { window?.toggleFullScreen(nil) }

    override func magnify(with event: NSEvent) {
        zoom = min(8, max(0.05, (zoom ?? fitScale) * (1 + event.magnification)))
        needsLayout = true
    }

    override func layout() {
        super.layout()
        let bar = controls.fittingSize
        controls.frame = NSRect(x: 12, y: bounds.height - bar.height - 3, width: bar.width, height: bar.height)
        scroll.frame = NSRect(x: 0, y: 0, width: bounds.width, height: max(0, controls.frame.minY - 6))
        let scale = zoom ?? fitScale
        let width = sourceSize.width * scale
        let height = sourceSize.height * scale
        let size = NSSize(width: max(scroll.contentSize.width, width + 32), height: max(scroll.contentSize.height, height + 32))
        canvas.frame.size = size
        picture.frame = NSRect(x: (size.width - width) / 2, y: (size.height - height) / 2, width: width, height: height)
        expandButton.frame = picture.frame
        label.stringValue = "\(Int((100 * scale).rounded()))%"
    }
}
