package dev.niels.skidbladnir

import android.view.View
import android.view.ViewTreeObserver
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.ui.platform.LocalView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.coroutineScope
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

private const val FOCUS_REFRESH_MILLIS = 45_000L
private const val FOCUS_RETRY_MILLIS = 5_000L
private const val FOCUS_REQUEST_MILLIS = 3_000L

@Composable
internal fun ReportPassageFocus(
    controller: SkidbladnirController,
    reader: ConversationReader,
    covered: Boolean,
) {
    val visible = reader.window ?: return
    val live = reader.latest ?: return
    val pane = reader.pane
    val epoch = live.epoch?.takeIf(String::isNotEmpty) ?: return
    val target = live.target ?: return
    // A failed refresh can disable editing while the exact root remains on screen.
    // The gateway rechecks that root and epoch on every report.
    if (covered || visible.workId != null ||
        visible.session != pane.lifetime || visible.epoch != epoch || visible.conversation != live.conversation ||
        live.conversation?.provider != "Codex" || MANAGED_SESSION_PROTOCOL !in live.capabilities) return

    val view = LocalView.current
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    DisposableEffect(reader, target, epoch, view, lifecycle) {
        // Android parks the conversation when the activity stops. A background process
        // can be killed without a callback and cannot attest to a continuing blur.
        val reporting = lifecycle.coroutineScope.launch {
            lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
                if ((controller.state as? SkidbladnirUiState.Terminal)?.target?.pane == pane &&
                    controller.conversationShown) {
                    controller.observeFocus(view, pane.lifetime.machine, target, epoch)
                }
            }
        }
        onDispose { reporting.cancel() }
    }
}

internal data class PassageFocusReport(
    val machine: MachineHandle,
    val target: JsonObject,
    val epoch: String,
    val viewer: String,
    val sequence: Long,
    val focus: String,
) {
    fun closed() = if (focus == "closed") this else copy(sequence = sequence + 1, focus = "closed")
}

private enum class FocusPost { Accepted, Stale, Unsupported, Refused, Retry }

private suspend fun SkidbladnirController.observeFocus(
    view: View, machine: MachineHandle, target: JsonObject, epoch: String,
) {
    var report: PassageFocusReport? = null
    var mayBeRegistered = false
    var refresh = FOCUS_REFRESH_MILLIS
    val events = Channel<Unit>(Channel.CONFLATED)
    val tree = view.viewTreeObserver
    val watch = ViewTreeObserver.OnWindowFocusChangeListener { events.trySend(Unit) }
    tree.addOnWindowFocusChangeListener(watch)
    events.trySend(Unit)
    try {
        while (true) {
            withTimeoutOrNull(refresh) { events.receive() }
            val previous = report
            if (previous?.focus == "closed") {
                when (reviewGateway.postFocus(previous)) {
                    FocusPost.Retry -> continue
                    FocusPost.Unsupported, FocusPost.Refused -> {
                        mayBeRegistered = false
                        break
                    }
                    FocusPost.Accepted, FocusPost.Stale -> {
                        report = null
                        mayBeRegistered = false
                        refresh = FOCUS_REFRESH_MILLIS
                        if (view.hasWindowFocus()) events.trySend(Unit)
                        continue
                    }
                }
            }

            val next = if (view.hasWindowFocus()) "focused" else "blurred"
            if (previous == null && next == "blurred") continue
            if (next == "blurred" && next != previous?.focus) {
                // Window focus can disappear just before pause. Let lifecycle
                // cancellation retire the displayed view in that case.
                delay(300)
                if (view.hasWindowFocus()) continue
            }
            val sending = when {
                previous == null -> PassageFocusReport(machine, target, epoch, reviewId(), 1, next)
                previous.focus != next -> previous.copy(sequence = previous.sequence + 1, focus = next)
                else -> previous
            }
            report = sending
            val registeredBeforeRequest = mayBeRegistered
            mayBeRegistered = true // cancellation can follow an admitted write
            refresh = FOCUS_RETRY_MILLIS
            when (reviewGateway.postFocus(sending)) {
                FocusPost.Accepted -> refresh = FOCUS_REFRESH_MILLIS
                FocusPost.Retry -> Unit
                FocusPost.Unsupported -> {
                    // Older workers can return a 404 after recording a heartbeat.
                    if (!registeredBeforeRequest) {
                        mayBeRegistered = false
                        break
                    }
                }
                FocusPost.Stale -> {
                    if (!registeredBeforeRequest) {
                        mayBeRegistered = false
                        break
                    }
                    report = sending.closed()
                    events.trySend(Unit)
                }
                FocusPost.Refused -> {
                    mayBeRegistered = registeredBeforeRequest
                    break
                }
            }
        }
    } finally {
        if (tree.isAlive) tree.removeOnWindowFocusChangeListener(watch)
        val close = report?.closed()
        if (mayBeRegistered && close != null) withContext(NonCancellable) {
            // Try even during Activity teardown. A parked conversation can
            // continue retrying the same close while its controller survives.
            if (reviewGateway.postFocus(close) == FocusPost.Retry) retryPassageFocusClose(close)
        }
    }
}

internal suspend fun ReviewGateway.retryPassageFocusClose(report: PassageFocusReport) {
    do {
        delay(FOCUS_RETRY_MILLIS)
    } while (postFocus(report) == FocusPost.Retry)
}

private suspend fun ReviewGateway.postFocus(report: PassageFocusReport): FocusPost =
    withTimeoutOrNull(FOCUS_REQUEST_MILLIS) {
        try {
            request(report.machine, "POST", listOf("review-focus"), buildJsonObject {
                put("sessionProtocol", MANAGED_SESSION_PROTOCOL)
                put("target", report.target)
                put("epoch", report.epoch)
                put("viewer", report.viewer)
                put("sequence", report.sequence)
                put("focus", report.focus)
            })
            FocusPost.Accepted
        } catch (failure: ReviewCallFailure) {
            when {
                failure.wireCode == "ReviewStale" -> FocusPost.Stale
                failure.status == 404 -> FocusPost.Unsupported
                failure.status in setOf(400, 401, 403, 409) -> FocusPost.Refused
                else -> FocusPost.Retry
            }
        }
    } ?: FocusPost.Retry
