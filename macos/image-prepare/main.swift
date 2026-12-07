import Foundation
import ImageIO
import UniformTypeIdentifiers
import zlib

enum Refusal: Error { case unsupported, tooLarge, cannotFit }
enum HelperFailure: String, Error {
    case usage = "expected SOURCE DEST JPEG_ROOM PNG_ROOM or {--inspect|--metadata} SOURCE"
    case sourceInfo = "could not read source file properties"
    case sourceChanged = "source size changed while reading"
    case bitmap = "could not allocate the output bitmap"
    case encoder = "could not encode the prepared image"
    case colorSpace = "could not initialize the sRGB colour space"
}

let types = [
    UTType.jpeg.identifier: "image/jpeg", UTType.png.identifier: "image/png",
    UTType.gif.identifier: "image/gif", UTType.webP.identifier: "image/webp",
    UTType.heic.identifier: "image/heic", UTType.heif.identifier: "image/heif",
]

// A HEIF can expose a still cover AND a timed sequence. Item count only covers the former.
func hasMovieBox(_ data: Data) -> Bool {
    var start = 0
    while start + 8 <= data.count {
        if data[start + 4..<start + 8].elementsEqual("moov".utf8) { return true }
        var size = data[start..<start + 4].reduce(UInt64(0)) { $0 << 8 | UInt64($1) }
        if size == 0 { return false } // last box extends to EOF
        var header = 8
        if size == 1 {
            header = 16
            guard start + header <= data.count else { return true }
            size = data[start + 8..<start + header].reduce(UInt64(0)) { $0 << 8 | UInt64($1) }
        }
        guard size >= header, size <= data.count - start else { return true }
        start += Int(size)
    }
    return start != data.count
}

// ImageIO recovers partial images for display. Do not publish a recovered prefix as a valid attachment.
func completeContainer(_ data: Data, _ media: String) -> Bool {
    switch media {
    case "image/png":
        return data.withUnsafeBytes { (bytes: UnsafeRawBufferPointer) -> Bool in
            guard let base = bytes.bindMemory(to: UInt8.self).baseAddress else { return false }
            var offset = 8
            while offset + 12 <= data.count {
                let n = Int(UInt32(bigEndian: bytes.loadUnaligned(fromByteOffset: offset, as: UInt32.self)))
                guard n <= data.count - offset - 12 else { return false }
                let expected = UInt32(bigEndian: bytes.loadUnaligned(fromByteOffset: offset + n + 8, as: UInt32.self))
                guard crc32(0, base + offset + 4, UInt32(n + 4)) == expected else { return false }
                if data[offset + 4..<offset + 8].elementsEqual("IEND".utf8) {
                    return n == 0 && offset + 12 == data.count
                }
                offset += n + 12
            }
            return false
        }
    case "image/jpeg": return data.suffix(2).elementsEqual([0xff, 0xd9])
    case "image/gif": return data.last == 0x3b
    case "image/webp":
        guard data.count >= 12 else { return false }
        let size = data[4..<8].reversed().reduce(0) { $0 << 8 | Int($1) }
        return size == data.count - 8
    default: return !hasMovieBox(data)
    }
}

func prepare(_ args: [String]) throws -> [String: Any] {
    let inspect = args.count == 3 && ["--inspect", "--metadata"].contains(args[1])
    let metadataOnly = inspect && args[1] == "--metadata"
    guard inspect || args.count == 5, let jpegRoom = inspect ? 0 : Int(args[3]),
          let pngRoom = inspect ? 0 : Int(args[4]), jpegRoom >= 0, pngRoom >= 0 else { throw HelperFailure.usage }
    guard inspect || jpegRoom > 0 || pngRoom > 0 else { throw Refusal.cannotFit }
    let url = URL(fileURLWithPath: args[inspect ? 2 : 1])
    let file = try url.resourceValues(forKeys: [.isRegularFileKey, .fileSizeKey])
    guard let regular = file.isRegularFile, let size = file.fileSize else { throw HelperFailure.sourceInfo }
    guard regular, (1...(50 << 20)).contains(size) else { throw Refusal.tooLarge }
    let data = try Data(contentsOf: url, options: .mappedIfSafe)
    guard data.count == size else { throw HelperFailure.sourceChanged }
    guard let source = CGImageSourceCreateWithData(data as CFData, [kCGImageSourceShouldCache: false] as CFDictionary),
          let type = CGImageSourceGetType(source) as String?, let media = types[type],
          completeContainer(data, media)
    else { throw Refusal.unsupported }
    let count = CGImageSourceGetCount(source)
    guard count > 0, inspect || count == 1, metadataOnly || count <= 1024 else { throw Refusal.unsupported }

    var remainingPixels = 64_000_000
    var first: [String: Any] = [:]
    var edgeLimit = 0
    for index in 0..<count {
        guard let props = CGImageSourceCopyPropertiesAtIndex(source, index, nil) as? [CFString: Any],
              let w = props[kCGImagePropertyPixelWidth] as? Int, let h = props[kCGImagePropertyPixelHeight] as? Int,
              w > 0, h > 0 else { throw Refusal.unsupported }
        if index == 0 {
            let tag = props[kCGImagePropertyOrientation] as? Int ?? 1
            guard (1...8).contains(tag) else { throw Refusal.unsupported }
            let heif = media == "image/heic" || media == "image/heif"
            let swap = heif && tag >= 5
            first = ["mediaType": media, "width": swap ? h : w, "height": swap ? w : h,
                     "frames": count, "orientation": heif ? 1 : tag]
            if metadataOnly { return first }
            edgeLimit = max(w, h)
        }
        guard w <= remainingPixels / h else { throw Refusal.tooLarge }
        remainingPixels -= w * h
    }
    if inspect {
        let decode = [kCGImageSourceShouldCacheImmediately: true] as CFDictionary
        for index in 0..<count {
            let valid = autoreleasepool {
                CGImageSourceCreateImageAtIndex(source, index, decode) != nil &&
                    CGImageSourceGetStatusAtIndex(source, index) == .statusComplete
            }
            guard valid else { throw Refusal.unsupported }
        }
        return first
    }

    let options: [CFString: Any] = [
        kCGImageSourceCreateThumbnailFromImageAlways: true, kCGImageSourceCreateThumbnailWithTransform: true,
        kCGImageSourceThumbnailMaxPixelSize: edgeLimit, kCGImageSourceShouldCacheImmediately: true,
        kCGImageSourceDecodeRequest: kCGImageSourceDecodeToSDR,
    ]
    guard let upright = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary),
          CGImageSourceGetStatusAtIndex(source, 0) == .statusComplete,
          upright.width > 0, upright.height > 0, upright.width <= 64_000_000 / upright.height
    else { throw Refusal.unsupported }
    // Render into a known SDR space and byte layout. An opaque RGBA source can still use JPEG.
    guard let space = CGColorSpace(name: CGColorSpace.sRGB) else { throw HelperFailure.colorSpace }
    let layout = CGBitmapInfo.byteOrder32Big.rawValue | CGImageAlphaInfo.premultipliedLast.rawValue
    var edge = max(upright.width, upright.height)
    let originalEdge = edge
    var useJPEG = jpegRoom > 0
    while true {
        let w = max(1, Int((Double(upright.width) * Double(edge) / Double(originalEdge)).rounded()))
        let h = max(1, Int((Double(upright.height) * Double(edge) / Double(originalEdge)).rounded()))
        let encoded = try autoreleasepool { () throws -> Data? in
            guard let bitmap = CGContext(data: nil, width: w, height: h, bitsPerComponent: 8, bytesPerRow: w * 4,
                                         space: space, bitmapInfo: layout), let pixels = bitmap.data
            else { throw HelperFailure.bitmap }
            bitmap.interpolationQuality = .high
            bitmap.draw(upright, in: CGRect(x: 0, y: 0, width: w, height: h))
            if useJPEG && edge == originalEdge {
                // Check alpha at the source resolution before any size reduction.
                let bytes = pixels.assumingMemoryBound(to: UInt8.self)
                if stride(from: 3, to: w * h * 4, by: 4).contains(where: { bytes[$0] != 255 }) {
                    guard pngRoom > 0 else { throw Refusal.unsupported }
                    useJPEG = false
                }
            }
            if useJPEG && edge > 65_500 { return nil } // JPEG encoder dimension limit
            let format = useJPEG ? UTType.jpeg : UTType.png
            let output = NSMutableData()
            guard let image = bitmap.makeImage(),
                  let writer = CGImageDestinationCreateWithData(output, format.identifier as CFString, 1, nil)
            else { throw HelperFailure.encoder }
            CGImageDestinationAddImage(writer, image, [kCGImageDestinationLossyCompressionQuality: 0.85] as CFDictionary)
            guard CGImageDestinationFinalize(writer) else { throw HelperFailure.encoder }
            return output as Data
        }
        guard let encoded else { edge = 65_500; continue }
        let budget = useJPEG ? jpegRoom : pngRoom
        if encoded.count <= budget {
            try encoded.write(to: URL(fileURLWithPath: args[2]), options: .atomic)
            return ["mediaType": useJPEG ? "image/jpeg" : "image/png"]
        }
        if edge == 1 {
            guard useJPEG && pngRoom > 0 else { throw Refusal.cannotFit }
            useJPEG = false
            edge = originalEdge
            continue
        }
        edge = max(1, Int(Double(edge) * min(0.8, sqrt(Double(budget) / Double(encoded.count)) * 0.95)))
    }
}

umask(0o077)
do {
    let result = try prepare(CommandLine.arguments)
    var reply = try JSONSerialization.data(withJSONObject: result, options: .withoutEscapingSlashes)
    reply.append(0x0a)
    try FileHandle.standardOutput.write(contentsOf: reply)
} catch is Refusal {
    FileHandle.standardError.write(Data("cannot prepare this still image\n".utf8))
    exit(EX_DATAERR)
} catch {
    let message = (error as? HelperFailure)?.rawValue ?? error.localizedDescription
    FileHandle.standardError.write(Data("image preparation failed: \(message)\n".utf8))
    exit(1)
}
