package dev.niels.skidbladnir

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.ImageDecoder
import java.io.DataInputStream
import java.io.File
import java.io.IOException
import java.io.RandomAccessFile
import java.security.DigestInputStream
import java.security.MessageDigest
import kotlin.math.roundToInt
import kotlin.math.sqrt

private const val INPUT_PIXELS = 64_000_000L

// The platform PNG decoder can expose only the primary still. Count the actual APNG frame-control chunks.
private fun pngAnimation(file: File): Boolean? {
    RandomAccessFile(file, "r").use { input ->
        input.seek(8)
        var expected = 0
        var frames = 0
        var imageData = false
        while (input.length() - input.filePointer >= 12) {
            val length = input.readInt()
            val type = input.readInt()
            val end = input.filePointer + length + 4
            if (length < 0 || end > input.length()) return null
            when (type) {
                0x6163544c -> { // acTL
                    if (length != 8 || expected != 0 || imageData) return null
                    expected = input.readInt()
                    if (expected <= 0) return null
                }
                0x6663544c -> { // fcTL
                    if (length != 26 || ++frames > expected) return null
                }
                0x49444154 -> imageData = true // IDAT
                0x49454e44 -> return (frames > 1).takeIf { length == 0 && imageData && frames == expected } // IEND
            }
            input.seek(end)
        }
    }
    return null
}

// Decode visible pixels and refuse partial-image callbacks. Other recoveries are up to the device codec.
private fun imageAnimation(file: File, mime: String, width: Int, height: Int): Boolean? {
    if (mime == "image/jpeg" && !completeJpeg(file)) return null
    var animated = if (mime == "image/png") pngAnimation(file) ?: return null else false
    return try {
        ImageDecoder.decodeBitmap(ImageDecoder.createSource(file)) { decoder, info, _ ->
            animated = animated || info.isAnimated
            val size = info.size
            if (!(size.width == width && size.height == height || size.width == height && size.height == width))
                throw IOException("inconsistent image dimensions")
            decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
            val scale = minOf(1.0, sqrt(1_000_000.0 / (width.toLong() * height)))
            decoder.setTargetSize((size.width * scale).roundToInt().coerceAtLeast(1),
                (size.height * scale).roundToInt().coerceAtLeast(1))
            decoder.setOnPartialImageListener { false }
        }.recycle()
        animated
    } catch (_: IOException) { null }
}

// Older journals may predate the wire animation marker. Inspect their private bytes before a Codex image upload.
internal fun requireCodexStill(path: File, part: ReviewAttachment) {
    if (part.kind != "image" || part.mediaType !in setOf("image/gif", "image/png", "image/webp")) return
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(path.path, bounds)
    if (part.animated || bounds.outWidth <= 0 || bounds.outHeight <= 0 ||
        imageAnimation(path, part.mediaType, bounds.outWidth, bounds.outHeight) != false)
        throw ReviewCallFailure(null, "codex needs a verified still image · reattach the original as a file", notSent = true)
}

// Android can recover a missing EOI. Skip length-delimited headers (including EXIF thumbnails)
// and stop at the outer EOI, allowing camera data after it. ImageDecoder owns the scan contents.
private fun completeJpeg(file: File): Boolean = DataInputStream(file.inputStream().buffered()).use { input ->
    try {
        if (input.readUnsignedShort() != 0xffd8) return@use false
        var sawScan = false
        var byte = input.read()
        while (byte >= 0) {
            if (byte == 0xff) {
                var marker = input.readUnsignedByte()
                while (marker == 0xff) marker = input.readUnsignedByte()
                when (marker) {
                    0xd9 -> return@use sawScan
                    0x00, 0x01, in 0xd0..0xd7 -> Unit
                    else -> {
                        val size = input.readUnsignedShort() - 2
                        if (size < 0 || input.skipBytes(size) != size) return@use false
                        if (marker == 0xda) sawScan = true
                    }
                }
            }
            byte = input.read()
        }
        false
    } catch (_: java.io.EOFException) { false }
}

// Sequence brands matter even on devices whose HEIF decoder exposes just the primary image.
private fun imageBrands(file: File): List<String> = DataInputStream(file.inputStream()).use { input ->
    if (file.length() < 16) return@use emptyList()
    val size = input.readInt()
    if (input.readInt() != 0x66747970 || size !in 16..4096 || size > file.length() || size % 4 != 0) return@use emptyList()
    (0 until (size - 8) / 4).map { String(input.readNBytes(4), Charsets.US_ASCII) }
        .filterIndexed { index, _ -> index != 1 } // minor version
}

private fun convertedName(name: String, extension: String): String {
    var stem = name.substringBeforeLast('.', name).ifEmpty { "image" }
    while (stem.encodeToByteArray().size + 1 + extension.length > 255) {
        stem = stem.substring(0, stem.offsetByCodePoints(stem.length, -1))
    }
    return "$stem.$extension"
}

private fun Bitmap.hasVisibleTransparency(): Boolean {
    if (!hasAlpha()) return false
    val span = minOf(width, 8192)
    val rows = minOf(height, 8192 / span)
    val values = IntArray(span * rows)
    for (y in 0 until height step rows) {
        val h = minOf(rows, height - y)
        for (x in 0 until width step span) {
            val w = minOf(span, width - x)
            getPixels(values, 0, w, x, y, w, h)
            for (i in 0 until w * h) if (values[i] ushr 24 != 255) return true
        }
    }
    return false
}

/** The caller owns this private, unpublished file until the journal commits the returned descriptor. */
internal fun prepareAttachment(path: File, destination: File, id: String, name: String, routes: List<AttachmentRoute>,
    prior: List<ReviewAttachment>, question: Boolean, reportedType: String?): PickedAttachment {
    val sourceBytes = path.length()
    if (sourceBytes !in 1L..FILE_LIMIT.toLong()) throw ReviewCallFailure(null, "$name must be between 1 byte and 50 MiB")
    val length = sourceBytes.toInt()
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    BitmapFactory.decodeFile(path.path, bounds)
    val image = bounds.outMimeType?.takeIf { it.startsWith("image/") }?.let { if (it == "image/vnd.microsoft.icon") "image/x-icon" else it }
    val pixels = bounds.outWidth.toLong() * bounds.outHeight
    val header = path.inputStream().use { it.readNBytes(12) }
    val pdf = header.size >= 5 && String(header, 0, 5, Charsets.US_ASCII) == "%PDF-"
    fun descriptor(mime: String, bytes: Int, filename: String = name): ReviewAttachment {
        val kind = when {
            mime.startsWith("image/") -> "image"
            mime == "application/pdf" && !question -> "document"
            else -> "file"
        }
        return ReviewAttachment(kind, mime, filename, bytes, "")
    }
    fun fits(part: ReviewAttachment) = routes.any { it.problem(prior + part) == null }
    val animation = if (image != null && bounds.outWidth > 0 && bounds.outHeight > 0)
        imageAnimation(path, image, bounds.outWidth, bounds.outHeight) else null
    val native = when {
        image != null && animation != null -> descriptor(image, length).copy(animated = animation)
        pdf && !question -> descriptor("application/pdf", length)
        else -> null
    }
    var prepared = native?.takeIf(::fits)
    val brands = imageBrands(path)
    val heif = brands.any { it in setOf("heic", "heix", "heim", "heis", "mif1") } &&
        brands.none { it in setOf("msf1", "hevc", "hevx", "hevm", "hevs", "avis", "avif") }
    val photo = image != null || reportedType?.startsWith("image/") == true || heif ||
        brands.any { it in setOf("avif", "avis", "msf1", "hevc", "hevx", "hevm", "hevs") } ||
        header.size >= 3 && header[0] == 0xff.toByte() && header[1] == 0xd8.toByte() && header[2] == 0xff.toByte()
    val canConvert = (image in setOf("image/png", "image/jpeg", "image/webp", "image/gif") ||
        heif && image in setOf("image/heic", "image/heif")) && animation == false && pixels <= INPUT_PIXELS &&
        listOf("image/jpeg", "image/png").any { fits(descriptor(it, 1)) }
    var converted: File? = null
    try {
        if (prepared == null && canConvert) {
            destination.parentFile!!.mkdirs()
            val scratch = File.createTempFile("prepare-", ".tmp", destination.parentFile)
            converted = scratch
            // Bound decoded memory independently of compressed bytes. ImageDecoder applies encoded orientation.
            var scale = minOf(1.0, sqrt((Runtime.getRuntime().maxMemory() / 16).toDouble() / pixels))
            while (true) {
                val bitmap = try {
                    ImageDecoder.decodeBitmap(ImageDecoder.createSource(path)) { decoder, info, _ ->
                        if (info.isAnimated || info.size.width.toLong() * info.size.height > INPUT_PIXELS)
                            throw IOException("cannot convert this image")
                        decoder.allocator = ImageDecoder.ALLOCATOR_SOFTWARE
                        decoder.setTargetSize((info.size.width * scale).roundToInt().coerceAtLeast(1),
                            (info.size.height * scale).roundToInt().coerceAtLeast(1))
                    }
                } catch (_: IOException) { break }
                try {
                    val png = !fits(descriptor("image/jpeg", 1)) || bitmap.hasVisibleTransparency()
                    val mime = if (png) "image/png" else "image/jpeg"
                    if (!fits(descriptor(mime, 1))) break
                    val format = if (png) Bitmap.CompressFormat.PNG else Bitmap.CompressFormat.JPEG
                    if (!scratch.outputStream().use { bitmap.compress(format, 90, it) }) break
                    if (scratch.length() > FILE_LIMIT) { scale /= 2; continue }
                    val part = descriptor(mime, scratch.length().toInt(), convertedName(name, if (png) "png" else "jpg"))
                    if (fits(part)) {
                        prepared = part
                        break
                    }
                    if (bitmap.width == 1 && bitmap.height == 1) break
                    scale /= 2
                } finally { bitmap.recycle() }
            }
        }
        val part = prepared ?: descriptor(FILE_MEDIA_TYPE, length)
        if (!fits(part)) throw ReviewCallFailure(null, "$name does not fit an available attachment route")
        val transformed = prepared != null && prepared != native
        val payload = if (transformed) requireNotNull(converted) else path
        val digest = MessageDigest.getInstance("SHA-256")
        PrivateFile(destination).write { out ->
            val copied = DigestInputStream(payload.inputStream(), digest).use { it.copyTo(out) }
            if (copied != part.length.toLong()) throw IOException("attachment size changed during preparation")
        }
        return PickedAttachment(id, part.copy(sha256 = digest.digest().joinToString("") { "%02x".format(it) }),
            sourceName = name.takeIf { transformed },
            fileOnly = part.mediaType == FILE_MEDIA_TYPE && (photo || pdf))
    } finally { converted?.delete() }
}
