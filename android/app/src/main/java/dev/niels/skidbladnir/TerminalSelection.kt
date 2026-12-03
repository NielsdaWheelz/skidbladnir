package dev.niels.skidbladnir

import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.graphics.Rect
import android.os.PersistableBundle
import android.view.ActionMode
import android.view.Menu
import android.view.MenuItem
import android.view.View
import android.widget.Toast
import android.window.OnBackInvokedCallback
import android.window.OnBackInvokedDispatcher
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlin.math.roundToInt

@Serializable
internal data class ScreenCapture(
    val window: String,
    val startByte: Int,
    val endByte: Int,
    val clippedBefore: Boolean,
    val clippedAfter: Boolean,
) {
    val selected: String get() = window.encodeToByteArray().decodeToString(startByte, endByte, throwOnInvalidSequence = true)

    fun citation(shell: SessionLifetime, pane: RawPane): ReviewCitation {
        val source = buildJsonObject {
            put("kind", "terminal")
            put("paneId", pane.paneId)
            put("scope", pane.generation)
        }
        val anchor = ReviewAnchor(source, startByte, endByte, sha256(window.encodeToByteArray().copyOf(endByte)), selected)
        return ReviewCitation(reviewId(), selected, listOf(anchor), shell)
    }

    init {
        require(startByte >= 0 && endByte > startByte && endByte <= window.encodeToByteArray().size)
        require(endByte - startByte <= 256 * 1024)
    }
}

// The native half of the page-owned selection: a floating action toolbar over
// the page's released selection. Copy, Back or a framework dismissal clears
// that release on its page. hide() closes it
// quietly because the page already dropped the selection or is being reset.
// Main-thread only, like the view it belongs to.
internal class TerminalSelectionToolbar(
    private val view: View,
) {
    private var mode: ActionMode? = null
    private var unregisterBack: (() -> Unit)? = null

    // The anchors are the release point as fractions of the view, in 0..1.
    fun show(capture: ScreenCapture, anchorX: Double, anchorY: Double, attach: (() -> Unit)?, clearRelease: () -> Unit) {
        fun dismiss(shown: ActionMode) {
            if (shown !== mode) return
            hide()
            clearRelease()
        }

        val callback = object : ActionMode.Callback2() {
            override fun onCreateActionMode(mode: ActionMode, menu: Menu): Boolean {
                this@TerminalSelectionToolbar.mode = mode
                view.findOnBackInvokedDispatcher()?.let { dispatcher ->
                    val back = OnBackInvokedCallback { dismiss(mode) }
                    dispatcher.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_OVERLAY, back)
                    unregisterBack = { dispatcher.unregisterOnBackInvokedCallback(back) }
                }
                menu.add(Menu.NONE, R.id.terminal_selection_copy_action, Menu.NONE, R.string.terminal_selection_copy)
                    .setShowAsAction(MenuItem.SHOW_AS_ACTION_ALWAYS)
                if (attach != null) menu.add(Menu.NONE, R.id.terminal_selection_attach_action, Menu.NONE, R.string.terminal_selection_attach)
                    .setShowAsAction(MenuItem.SHOW_AS_ACTION_ALWAYS)
                return true
            }

            override fun onPrepareActionMode(mode: ActionMode, menu: Menu): Boolean = false

            override fun onActionItemClicked(mode: ActionMode, item: MenuItem): Boolean {
                if (mode !== this@TerminalSelectionToolbar.mode) return false
                when (item.itemId) {
                    R.id.terminal_selection_copy_action -> if (copy(capture.selected)) dismiss(mode)
                    R.id.terminal_selection_attach_action -> {
                        dismiss(mode)
                        attach?.invoke()
                    }
                    else -> return false
                }
                return true
            }

            // A close this class started has already cleared `mode`, so only the
            // framework's own dismissal clears this release here.
            override fun onDestroyActionMode(mode: ActionMode) {
                if (mode !== this@TerminalSelectionToolbar.mode) return
                release()
                clearRelease()
            }

            override fun onGetContentRect(mode: ActionMode, view: View, outRect: Rect) {
                val x = (anchorX * (maxOf(1, view.width) - 1)).roundToInt()
                val y = (anchorY * (maxOf(1, view.height) - 1)).roundToInt()
                outRect.set(x, y, x + 1, y + 1)
            }
        }
        if (view.startActionMode(callback, ActionMode.TYPE_FLOATING) == null) {
            release()
            clearRelease()
        }
    }

    fun hide() {
        val shown = mode ?: return
        release()
        shown.finish()
    }

    fun contentRectChanged() {
        mode?.invalidateContentRect()
    }

    private fun release() {
        mode = null
        unregisterBack?.invoke()
        unregisterBack = null
    }

    // Copy is reachable only while the toolbar is shown, and the host hides it
    // first on every loss of liveness, enablement, attachment or window focus.
    private fun copy(text: String): Boolean {
        val clip = ClipData.newPlainText(view.context.getString(R.string.terminal_selection_clip_label), text)
        clip.description.extras = PersistableBundle().apply {
            putBoolean(ClipDescription.EXTRA_IS_REMOTE_DEVICE, true)
        }
        try {
            view.context.getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
        } catch (_: SecurityException) {
            Toast.makeText(view.context, R.string.terminal_selection_copy_failed, Toast.LENGTH_SHORT).show()
            return false
        }
        return true
    }
}
