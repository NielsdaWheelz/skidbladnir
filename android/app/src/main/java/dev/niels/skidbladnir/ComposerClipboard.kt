package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.net.Uri
import android.os.PersistableBundle
import android.text.TextUtils
import java.util.Base64
import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.text.contextmenu.builder.item
import androidx.compose.foundation.text.contextmenu.data.TextContextMenuKeys
import androidx.compose.foundation.text.contextmenu.modifier.appendTextContextMenuComponents
import androidx.compose.foundation.text.contextmenu.modifier.filterTextContextMenuComponents
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.input.key.*
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.copyText
import androidx.compose.ui.semantics.cutText
import androidx.compose.ui.semantics.semantics
import org.commonmark.node.*
import org.commonmark.parser.IncludeSourceSpans
import org.commonmark.parser.Parser
import kotlinx.serialization.Transient
import kotlinx.serialization.Serializable
import kotlinx.serialization.encodeToString

// Some Android clipboard bridges immediately echo this process's single text item without its HTML.
private var lastCopiedFragment: Pair<String, ComposerFragment>? = null
internal fun matchesComposerEcho(text: String, start: Int, length: Int): Boolean =
    lastCopiedFragment?.first?.let { it.length == length && text.regionMatches(start, it, 0, length) } == true

private val fragmentHtml = Regex("""data-skid-composer-v1="([A-Za-z0-9_-]+)"""")
private val copiedThreadLink = Regex("""skid://threads/((?:[A-Za-z0-9_.!~'()*-]|%[0-9A-Fa-f]{2})+)/((?:[A-Za-z0-9_.!~'()*-]|%[0-9A-Fa-f]{2})+)""")

private val threadPunctuation = Regex("""[.!~'()*]""")
private fun threadPathSegment(id: String) = threadPunctuation.replace(Uri.encode(id)) {
    "%" + it.value.single().code.toString(16).uppercase()
}
internal fun copiedThreadUrl(environment: String, thread: String) =
    "skid://threads/${threadPathSegment(environment)}/${threadPathSegment(thread)}"

private const val bareSegment = "(?:[A-Za-z0-9_-]|%[0-9A-Fa-f]{2})+"
private val bareThreadLink = Regex("""(?<![A-Za-z0-9%/?#=&@+\-])skid://threads/$bareSegment/$bareSegment(?![A-Za-z0-9%/?#=&@+-])""")
private val markdown = Parser.builder().includeSourceSpans(IncludeSourceSpans.BLOCKS_AND_INLINES).build()

/** Only links in ordinary Markdown text and link destinations name a reference. Code and images stay literal. */
private fun plainThreadFragment(text: String): ComposerFragment? {
    if (text.length > PROMPT_CHARS || !text.contains("skid://threads/")) return null
    val threads = mutableListOf<ReviewThreadReference>()
    val originals = mutableMapOf<String, String>()
    val rewritten = StringBuilder()
    var end = 0
    fun link(start: Int, stop: Int, href: String) {
        val url = copiedThreadLink.matchEntire(href) ?: return
        val ref = ReviewThreadReference(reviewId(), Uri.decode(url.groupValues[1]), Uri.decode(url.groupValues[2]), "Thread")
        threads.add(ref)
        originals[ref.contextId] = text.substring(start, stop)
        rewritten.append(text, end, start).append(ref.token)
        end = stop
    }
    if (copiedThreadLink.matches(text)) link(0, text.length, text)
    else markdown.parse(text).accept(object : AbstractVisitor() {
        override fun visit(node: Image) = Unit
        override fun visit(node: Link) {
            val spans = node.sourceSpans
            val first = spans.firstOrNull() ?: return
            val last = spans.last()
            link(first.inputIndex, last.inputIndex + last.length, node.destination)
        }
        override fun visit(node: Text) {
            for (span in node.sourceSpans) {
                val source = text.substring(span.inputIndex, span.inputIndex + span.length)
                for (match in bareThreadLink.findAll(source))
                    link(span.inputIndex + match.range.first, span.inputIndex + match.range.last + 1, match.value)
            }
        }
    })
    if (threads.isEmpty()) return null
    rewritten.append(text, end, text.length)
    return ComposerFragment(listOf(ReviewSegment(text = rewritten.toString())), threads, originals)
}

/** Only records referenced within the selected range travel with the readable clipboard item. */
@Serializable internal data class ComposerFragment(val segments: List<ReviewSegment>,
    val threads: List<ReviewThreadReference> = emptyList(),
    @Transient private val originalLinks: Map<String, String> = emptyMap()) {
    fun fallback(ref: ReviewThreadReference) = originalLinks[ref.contextId] ?: copiedThreadUrl(ref.environmentId, ref.threadId)
    fun readable() = segments.joinToString("") { segment ->
        segment.pullRequest?.remark?.url ?: segment.pullRequest?.url ?: segment.reviewComment?.prompt() ?: segment.citation?.text ?: threadLinksAsText(segment.text.orEmpty()) { ref ->
            fallback(ref)
        }
    }

    fun threadLinksAsText(text: String, replace: (ReviewThreadReference) -> String): String {
        val links = threadReferenceLinks(text)
        if (links.isEmpty()) return text
        return buildString {
            var start = 0
            for (link in links) {
                append(text, start, link.range.first)
                val ref = threads.firstOrNull { it.contextId == link.groupValues[1] }
                append(if (ref == null) link.value else replace(ref))
                start = link.range.last + 1
            }
            append(text, start, text.length)
        }
    }

    fun copyTo(clipboard: ClipboardManager) {
        val plain = readable()
        val bytes = productJson.encodeToString(this).encodeToByteArray()
        val encoded = Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)
        val html = """<pre data-skid-composer-v1="$encoded">${TextUtils.htmlEncode(plain)}</pre>"""
        val clip = if (html.length + plain.length <= 256 * 1024) ClipData.newHtmlText("Composer selection", plain, html)
            else ClipData.newPlainText("Composer selection", plain)
        clip.description.extras = PersistableBundle().apply { putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true) }
        clipboard.setPrimaryClip(clip)
        lastCopiedFragment = if (clip.getItemAt(0).htmlText == null) null else plain to this
    }
}

internal fun composerFragment(field: DraftField, refs: List<ReviewThreadReference>): ComposerFragment? {
    val selection = field.selection
    if (selection.collapsed) return null
    val selected = field.segments.slice(selection.min, selection.max)
    val threads = refs.usedIn(selected.fieldText())
    if (threads.isEmpty() && selected.all { it.text != null }) return null
    return ComposerFragment(selected, threads)
}

internal fun ClipData.explicitComposerText(): String? {
    val first = takeIf { itemCount == 1 }?.getItemAt(0)
    if (first == null || first.uri != null || first.intent != null || first.text?.toString() != lastCopiedFragment?.first)
        lastCopiedFragment = null
    return (0 until itemCount).firstNotNullOfOrNull { getItemAt(it).text?.toString() }
}

internal fun ClipData.composerFragment(): ComposerFragment? {
    val item = takeIf { it.itemCount == 1 }?.getItemAt(0)
    val plain = item?.takeIf { it.uri == null && it.intent == null }?.text?.toString()
    val echo = lastCopiedFragment?.takeIf { it.first == plain }
    if (echo == null) lastCopiedFragment = null
    if (plain == null) return null
    val encoded = item.htmlText?.takeIf { it.length <= 256 * 1024 }?.let(fragmentHtml::find)?.groupValues?.get(1)
    if (encoded != null) {
        val rich = try {
            productJson.decodeFromString<ComposerFragment>(Base64.getUrlDecoder().decode(encoded).decodeToString())
        } catch (_: IllegalArgumentException) { null }
        if (rich != null && rich.segments.all {
                listOfNotNull(it.text, it.citation, it.pullRequest, it.reviewComment).size == 1 && it.pullRequest?.valid() != false &&
                    it.reviewComment?.valid() != false
            } &&
            validThreadReferences(rich.threads, rich.segments.fieldText()) && rich.readable() == plain) return rich
    }
    if (echo != null && item.htmlText?.contains("data-skid-composer-v1=") != true) return echo.second
    // A thread's public link also survives plain-text-only clipboard bridges.
    return plainThreadFragment(plain)
}

@OptIn(ExperimentalFoundationApi::class)
@Composable internal fun Modifier.composerClipboard(field: DraftField, refs: List<ReviewThreadReference>,
    canEdit: Boolean, onChange: (androidx.compose.ui.text.input.TextFieldValue) -> Unit): Modifier {
    val clipboard = LocalContext.current.getSystemService(ClipboardManager::class.java)
    fun selection() = composerFragment(field, refs)
    fun copy(cut: Boolean): Boolean {
        val selected = selection() ?: return false
        selected.copyTo(clipboard)
        if (cut) {
            val range = field.selection
            onChange(field.value.copy(text = field.value.text.removeRange(range.min, range.max),
                selection = androidx.compose.ui.text.TextRange(range.min), composition = null))
        }
        return true
    }
    return onPreviewKeyEvent { e ->
        if (!e.isCtrlPressed || e.isShiftPressed || e.isAltPressed || e.isMetaPressed ||
            e.type != KeyEventType.KeyDown || e.key != Key.C && e.key != Key.X ||
            e.key == Key.X && !canEdit || selection() == null) return@onPreviewKeyEvent false
        e.nativeKeyEvent.repeatCount != 0 || copy(e.key == Key.X)
    }.semantics {
        if (selection() != null) {
            copyText { copy(false) }
            if (canEdit) cutText { copy(true) }
        }
    }.filterTextContextMenuComponents { component ->
        when (component.key) {
            TextContextMenuKeys.CopyKey, TextContextMenuKeys.CutKey -> selection() == null
            else -> true
        }
    }.appendTextContextMenuComponents {
        if (selection() != null) {
            item("skid-copy-reference", "Copy") { copy(false); close() }
            if (canEdit) item("skid-cut-reference", "Cut") { copy(true); close() }
        }
    }
}
