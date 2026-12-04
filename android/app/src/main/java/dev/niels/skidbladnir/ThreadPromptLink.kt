package dev.niels.skidbladnir

import android.net.Uri

internal data class ThreadPromptLink(val machine: MachineHandle, val thread: String, val text: String?, val removed: Int)

// The mobile prompt-link contract counts UTF-16 units before cleaning and preserves emoji joiners.
private val hiddenPromptCharacters = Regex(
    """[\x{0000}-\x{0008}\x{000B}\x{000C}\x{000E}-\x{001F}\x{007F}-\x{009F}\x{00AD}\x{034F}\x{061C}\x{115F}\x{1160}\x{17B4}\x{17B5}\x{180B}-\x{180F}\x{200B}\x{200C}\x{200E}\x{200F}\x{202A}-\x{202E}\x{2060}-\x{206F}\x{3164}\x{FE00}-\x{FE0D}\x{FEFF}\x{FFA0}\x{FFF0}-\x{FFFB}\x{1BCA0}-\x{1BCA3}\x{1D173}-\x{1D17A}\x{E0000}-\x{E0FFF}]"""
)
private fun emojiPart(code: Int?) = code != null && (code in 0x1f000..0x1faff || code in 0x2190..0x2bff || code == 0xfe0f)

internal fun parseThreadPromptLink(uri: Uri): ThreadPromptLink {
    require(uri.scheme == "skid" && uri.encodedAuthority == "threads" && uri.isHierarchical) { "Unrecognized conversation link" }
    val path = uri.encodedPath.orEmpty().split('/')
    require(path.size == 3 && path[0].isEmpty() && path.drop(1).all { it.isNotEmpty() }) { "Invalid conversation address" }
    val parts = uri.pathSegments
    require(parts.size == 2 && parts.all {
        it.isNotBlank() && it == it.trim() && it.encodeToByteArray().size <= 256 &&
            !it.hasDisplayUnsafeCodePoint() && '/' !in it
    }) { "Invalid conversation address" }
    val raw = uri.getQueryParameter("prompt").orEmpty()
    require(raw.length <= 8_000) { "The linked prompt exceeds 8,000 characters" }
    var removed = 0
    val visible = hiddenPromptCharacters.replace(raw.replace("\r\n", "\n").replace(Regex("[\r\u2028\u2029]"), "\n")) {
        removed++
        ""
    }.codePoints().toArray()
    val text = buildString {
        for ((index, code) in visible.withIndex()) {
            if (code == 0x200d && !(emojiPart(visible.getOrNull(index - 1)) && emojiPart(visible.getOrNull(index + 1)))) removed++
            else appendCodePoint(code)
        }
    }.trim()
    require(text.isNotEmpty() || removed == 0) { "The linked prompt contains only hidden characters" }
    return ThreadPromptLink(MachineHandle(parts[0]), parts[1], text.takeIf { it.isNotEmpty() }, removed)
}
