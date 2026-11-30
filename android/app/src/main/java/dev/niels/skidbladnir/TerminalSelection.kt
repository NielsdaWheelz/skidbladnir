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
import kotlin.math.roundToInt

internal enum class PassageAction { Quote, Note, Ask }

@Serializable
internal data class ScreenCapture(
    val rows: List<String>,
    val firstRow: Int,
    val startByte: Int,
    val endByte: Int,
    val clippedBefore: Boolean,
    val clippedAfter: Boolean,
) {
    val window: String get() = rows.joinToString("\n")
    val selected: String get() = window.encodeToByteArray().decodeToString(startByte, endByte, throwOnInvalidSequence = true)

    init {
        require(firstRow >= 0 && startByte >= 0 && endByte > startByte && endByte <= window.encodeToByteArray().size)
        require(endByte - startByte <= 256 * 1024)
    }
}

// The native half of the page-owned selection: a floating action toolbar over
// the page's released selection. Closing it by Copy, Back or a framework
// dismissal calls onDismissed so the page drops its highlight; hide() closes it
// quietly because the page already dropped the selection or is being reset.
// Main-thread only, like the view it belongs to.
internal class TerminalSelectionToolbar(
    private val view: View,
    private val onPassage: (PassageAction, ScreenCapture) -> Unit,
    private val onDismissed: () -> Unit,
) {
    private var mode: ActionMode? = null
    private var backDispatcher: OnBackInvokedDispatcher? = null
    private var capture: ScreenCapture? = null
    private var anchorX = 0.0
    private var anchorY = 0.0

    // The floating toolbar does not consume system Back, so an overlay-priority
    // callback closes it before the screen's detach handler sees Back.
    private val back = OnBackInvokedCallback { dismiss() }

    private val callback = object : ActionMode.Callback2() {
        override fun onCreateActionMode(mode: ActionMode, menu: Menu): Boolean {
            this@TerminalSelectionToolbar.mode = mode
            backDispatcher = view.findOnBackInvokedDispatcher()?.also {
                it.registerOnBackInvokedCallback(OnBackInvokedDispatcher.PRIORITY_OVERLAY, back)
            }
            menu.add(Menu.NONE, R.id.terminal_selection_copy_action, Menu.NONE, R.string.terminal_selection_copy)
                .setShowAsAction(MenuItem.SHOW_AS_ACTION_ALWAYS)
            for (action in PassageAction.entries) {
                menu.add(Menu.NONE, action.ordinal + 1, Menu.NONE, action.name)
                    .setShowAsAction(MenuItem.SHOW_AS_ACTION_IF_ROOM)
            }
            return true
        }

        override fun onPrepareActionMode(mode: ActionMode, menu: Menu): Boolean = false

        override fun onActionItemClicked(mode: ActionMode, item: MenuItem): Boolean {
            val frozen = capture ?: return false
            if (item.itemId == R.id.terminal_selection_copy_action) copy(frozen.selected)
            else {
                val action = PassageAction.entries.getOrNull(item.itemId - 1) ?: return false
                dismiss()
                onPassage(action, frozen)
            }
            return true
        }

        // A close this class started has already cleared `mode`, so only the
        // framework's own dismissal reaches onDismissed.
        override fun onDestroyActionMode(mode: ActionMode) {
            if (mode !== this@TerminalSelectionToolbar.mode) return
            release()
            onDismissed()
        }

        override fun onGetContentRect(mode: ActionMode, view: View, outRect: Rect) {
            val x = (anchorX * (maxOf(1, view.width) - 1)).roundToInt()
            val y = (anchorY * (maxOf(1, view.height) - 1)).roundToInt()
            outRect.set(x, y, x + 1, y + 1)
        }
    }

    // The anchors are the release point as fractions of the view, in 0..1.
    fun show(capture: ScreenCapture, anchorX: Double, anchorY: Double) {
        this.capture = capture
        this.anchorX = anchorX
        this.anchorY = anchorY
        if (view.startActionMode(callback, ActionMode.TYPE_FLOATING) == null) {
            release()
            onDismissed()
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

    private fun dismiss() {
        hide()
        onDismissed()
    }

    private fun release() {
        mode = null
        capture = null
        backDispatcher?.unregisterOnBackInvokedCallback(back)
        backDispatcher = null
    }

    // Copy is reachable only while the toolbar is shown, and the host hides it
    // first on every loss of liveness, enablement, attachment or window focus.
    private fun copy(text: String) {
        val clip = ClipData.newPlainText(view.context.getString(R.string.terminal_selection_clip_label), text)
        clip.description.extras = PersistableBundle().apply {
            putBoolean(ClipDescription.EXTRA_IS_REMOTE_DEVICE, true)
        }
        try {
            view.context.getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
        } catch (_: SecurityException) {
            Toast.makeText(view.context, R.string.terminal_selection_copy_failed, Toast.LENGTH_SHORT).show()
            return
        }
        dismiss()
    }
}
