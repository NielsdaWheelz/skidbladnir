package dev.niels.skidbladnir

import android.content.Context
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import java.io.IOException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

internal data class ParentEditChoice(val target: LifecycleLiveTarget?, val label: String, val sessionId: String? = null)
internal data class ParentEditorState(
    val child: ParentEditChoice? = null,
    val choices: List<ParentEditChoice> = emptyList(),
    val expected: LifecycleParentBinding? = null,
    val selection: ParentEditChoice? = null,
    val authority: LifecycleAuthority? = null,
    val fleet: String? = null,
    val attempt: LifecycleParentAttempt? = null,
    val receipt: LifecycleParentReceipt? = null,
    val pending: Boolean = false,
    val notice: String? = null,
) {
    val canDrive get() = attempt != null && attempt.request.hub == authority && attempt.request.fleet == fleet &&
        receipt?.historical != true && receipt?.settled != true
    val canCancel get() = canDrive && (receipt == null || receipt.phase in setOf("checking", "preparing"))
    val canDismissOld get() = authority != null && attempt != null && attempt.request.fleet == fleet && attempt.request.hub != authority

    fun label(target: LifecycleLiveTarget) = (choices + listOfNotNull(child)).firstOrNull { it.target == target }?.label
        ?: "session ${target.address.instance.take(8)} on ${target.address.host.encoded}"
}

internal class ParentEdits(
    context: Context, private val store: MachineStore, private val scope: CoroutineScope,
    private val credential: (MachineHandle) -> MachineCredential?, private val refresh: (Set<MachineHandle>) -> Unit,
) {
    private data class Hub(val fleet: String, val credential: MachineCredential, val authority: LifecycleAuthority)
    private val keys = context.getSharedPreferences("parent-edits-v2", Context.MODE_PRIVATE)
    var state by mutableStateOf<ParentEditorState?>(null)
        private set

    private suspend fun hub(): Hub {
        val paired = withContext(Dispatchers.IO) { store.association() }?.takeIf { it.joined && it.fleetId.matches(Regex("[a-f0-9]{64}")) }
            ?: throw ReviewCallFailure(null, "Fleet membership unavailable")
        val credential = paired.hubCredential() ?: throw ReviewCallFailure(null, "Parent hub unavailable")
        return Hub(paired.fleetId, credential, GatewayClient.readLifecycleCapabilities(credential).value().identity)
    }

    private fun saved(fleet: String): LifecycleParentAttempt? = keys.getString(fleet, null)?.let {
        try { decodeSavedParentAttempt(it).also { attempt -> if (attempt == null) keys.edit().remove(fleet).apply() } }
        catch (_: IllegalArgumentException) { throw ReviewCallFailure(null, "Saved parent change unreadable") }
    }

    private fun <T> GatewayResult<T>.value(): T = when (this) {
        is GatewayResult.Success -> value
        is GatewayResult.Failure -> throw failure.reviewCallFailure()
    }

    private fun work(editor: ParentEditorState, apply: suspend () -> Unit) {
        if (state?.pending == true) return
        state = editor.copy(pending = true, notice = null)
        scope.launch {
            try { apply() }
            catch (e: ReviewCallFailure) { state = state?.copy(notice = e.message) }
            catch (_: IOException) { state = state?.copy(notice = "Could not read fleet or parent change state") }
            catch (_: java.security.GeneralSecurityException) { state = state?.copy(notice = "Could not read the paired fleet") }
            finally { state = state?.copy(pending = false) }
        }
    }

    fun open(child: ParentEditChoice?, choices: List<ParentEditChoice>) = work(ParentEditorState(child, choices)) {
        val hub = hub()
        state = state?.copy(authority = hub.authority, fleet = hub.fleet)
        val local = saved(hub.fleet)
        if (local != null) {
            observe(hub, local)
            return@work
        }
        if (observe(hub, null)) return@work
        val target = child?.target
        if (target == null) {
            state = state?.copy(notice = "No parent change is held")
            return@work
        }
        val expected = parent(target)
        if (expected.child.sessionId != child.sessionId) throw ReviewCallFailure(null, "Selected session changed")
        if (expected.ended) throw ReviewCallFailure(null, "This session has ended")
        state = state?.copy(expected = expected)
    }

    private suspend fun parent(target: LifecycleLiveTarget): LifecycleParentBinding {
        val owner = credential(target.address.host)?.takeIf { it.machine.origin != null }
            ?: throw ReviewCallFailure(null, "Selected machine unavailable")
        return GatewayClient.readLifecycleParent(owner, target).value()
    }

    private fun show(hub: Hub, receipt: LifecycleParentReceipt) {
        if (receipt.request.fleet != hub.fleet) {
            state = state?.copy(notice = "The hub reports a held change from a previous fleet")
            return
        }
        if (!receipt.historical && receipt.settled && saved(hub.fleet) == receipt.attempt()) keys.edit().remove(hub.fleet).apply()
        if (!receipt.historical && receipt.settled) refresh(receipt.request.members().map { it.target.address.host }.toSet())
        state = state?.copy(attempt = receipt.attempt(), receipt = receipt, authority = hub.authority, fleet = hub.fleet)
    }

    private suspend fun observe(hub: Hub, attempt: LifecycleParentAttempt?): Boolean {
        if (attempt != null) state = state?.copy(attempt = attempt, authority = hub.authority, fleet = hub.fleet)
        if (attempt != null && (attempt.request.hub.host != hub.authority.host || attempt.request.hub.enrollment != hub.authority.enrollment)) {
            state = state?.copy(notice = "The saved edit belongs to a previous hub enrollment")
            return true
        }
        val result = GatewayClient.parentEdit(hub.credential, hub.authority, hub.fleet, attempt, ParentEditAction.Observe)
        if (result is GatewayResult.Failure && result.failure.parentEditUnobserved()) {
            if (attempt == null) return false
            val held = GatewayClient.parentEdit(hub.credential, hub.authority, hub.fleet, null, ParentEditAction.Observe)
            if (held is GatewayResult.Success) {
                if (held.value.operation == attempt.operation && held.value.attempt() != attempt) {
                    throw ReviewCallFailure(null, "Held parent change differs from the saved request")
                }
                show(hub, held.value)
                if (held.value.operation != attempt.operation && held.value.request.fleet == hub.fleet) {
                    state = state?.copy(notice = "The hub holds another parent change. The original key remains saved.")
                }
            } else if (held is GatewayResult.Failure && held.failure.parentEditUnobserved()) {
                state = state?.copy(notice = "No receipt for the original parent change yet")
            } else {
                state = state?.copy(notice = "Could not determine whether the hub holds the original change")
            }
            return true
        }
        show(hub, result.value())
        return true
    }

    fun choose(choice: ParentEditChoice) {
        val editor = state ?: return
        if (!editor.pending && editor.expected != null && editor.attempt == null) state = editor.copy(selection = choice)
    }

    fun submit() {
        val editor = state ?: return
        val expected = editor.expected ?: return
        val selected = editor.selection ?: return
        if (editor.attempt != null || expected.parent?.target?.address == selected.target?.address ||
            expected.child.target.address == selected.target?.address) return
        work(editor) {
            val hub = hub()
            if (editor.authority != hub.authority || editor.fleet != hub.fleet) {
                throw ReviewCallFailure(null, "Parent authority changed · reopen the editor")
            }
            val original = saved(hub.fleet)
            if (original != null) {
                observe(hub, original)
                return@work
            }
            val next = selected.target?.let { target ->
                val observed = parent(target)
                if (observed.child.sessionId != selected.sessionId) throw ReviewCallFailure(null, "Selected parent changed")
                if (observed.ended) throw ReviewCallFailure(null, "Selected parent has ended")
                observed.child
            }
            val request = LifecycleParentRequest(hub.authority, hub.fleet, expected, next)
            val attempt = LifecycleParentAttempt(LifecycleOperationKey(hub.authority.storeIncarnation, reviewId()), request)
            val pinned = withContext(Dispatchers.IO) {
                keys.edit().putString(hub.fleet, productJson.encodeToString(LifecycleParentAttempt.serializer(), attempt)).commit()
            }
            if (!pinned) throw ReviewCallFailure(null, "Could not save the parent change key")
            state = state?.copy(attempt = attempt, authority = hub.authority)
            drive(hub, attempt, ParentEditAction.Continue)
        }
    }

    private suspend fun drive(hub: Hub, attempt: LifecycleParentAttempt, action: ParentEditAction) {
        when (val result = GatewayClient.parentEdit(hub.credential, hub.authority, hub.fleet, attempt, action)) {
            is GatewayResult.Success -> show(hub, result.value)
            is GatewayResult.Failure -> {
                val previous = state?.receipt
                val failure = gatewayFailureMessage(result.failure)
                val extra = try { observe(hub, attempt); state?.notice }
                    catch (e: ReviewCallFailure) { e.message }
                if (state?.receipt == previous || extra != null) {
                    state = state?.copy(notice = listOfNotNull(failure, extra).distinct().joinToString(" · "))
                }
            }
        }
    }

    fun check() {
        val editor = state ?: return
        work(editor) {
            val hub = hub()
            state = state?.copy(authority = hub.authority, fleet = hub.fleet)
            if (!observe(hub, editor.attempt ?: saved(hub.fleet))) state = state?.copy(notice = "No parent change is held")
        }
    }

    fun continueChange(cancel: Boolean = false) {
        val editor = state ?: return
        val attempt = editor.attempt ?: return
        if (!editor.canDrive || cancel && !editor.canCancel) return
        work(editor) {
            val hub = hub()
            state = state?.copy(authority = hub.authority, fleet = hub.fleet)
            if (hub.authority != attempt.request.hub || hub.fleet != attempt.request.fleet) {
                observe(hub, attempt)
            } else drive(hub, attempt, if (cancel) ParentEditAction.Cancel else ParentEditAction.Continue)
        }
    }

    fun dismissOld() {
        val editor = state ?: return
        val attempt = editor.attempt ?: return
        if (editor.pending || !editor.canDismissOld) return
        if (saved(attempt.request.fleet) == attempt) keys.edit().remove(attempt.request.fleet).apply()
        state = null
    }

    fun close() { if (state?.pending != true) state = null }
}

@Composable internal fun ParentEditor(edits: ParentEdits, editor: ParentEditorState) {
    val attempt = editor.attempt
    val expected = attempt?.request?.expected ?: editor.expected
    val receipt = editor.receipt
    AlertDialog(
        onDismissRequest = edits::close,
        title = { Text(if (attempt == null && editor.child == null) "Parent changes" else "Change parent") },
        text = {
            Column(Modifier.heightIn(max = 400.dp).verticalScroll(rememberScrollState()), verticalArrangement = Arrangement.spacedBy(5.dp)) {
                expected?.let {
                    Text(editor.label(it.child.target))
                    val label = if (receipt?.phase in setOf("releasing", "done")) "previous parent" else "current parent"
                    Text("$label · ${it.parent?.let { p -> editor.label(p.target) } ?: "top-level"}")
                }
                if (attempt != null) {
                    Text("selected parent · ${attempt.request.next?.let { editor.label(it.target) } ?: "top-level"}")
                    Text(attempt.operation.toString())
                    receipt?.let { grant ->
                        Text(listOfNotNull(grant.phase, grant.reason, "read-only receipt".takeIf { grant.historical }).joinToString(" · "))
                    }
                    if (!editor.pending && (receipt?.settled != true || receipt.historical)) {
                        TextButton(onClick = edits::check) { Text("check change") }
                        if (editor.canCancel)
                            TextButton(onClick = { edits.continueChange(cancel = true) }) { Text("cancel change") }
                    }
                    if (editor.canDismissOld && !editor.pending) TextButton(onClick = edits::dismissOld) { Text("dismiss old change") }
                } else if (expected != null) {
                    editor.selection?.let { Text("selected parent · ${it.label}") }
                    val top = ParentEditChoice(null, "top-level")
                    for (choice in listOf(top) + editor.choices) {
                        if (choice.target?.address == expected.child.target.address || choice.target?.address == expected.parent?.target?.address) continue
                        TextButton(enabled = !editor.pending, onClick = { edits.choose(choice) }) {
                            Text(if (editor.selection == choice) "${choice.label} · selected" else choice.label)
                        }
                    }
                } else if (!editor.pending) TextButton(onClick = edits::check) { Text("check held change") }
                if (editor.pending) Text("checking parent change…")
                editor.notice?.let { Text(it) }
            }
        },
        confirmButton = {
            when {
                editor.canDrive -> TextButton(enabled = !editor.pending, onClick = { edits.continueChange() }) { Text("continue change") }
                attempt == null && expected != null -> TextButton(enabled = editor.selection != null && !editor.pending, onClick = edits::submit) { Text("change parent") }
            }
        },
        dismissButton = { TextButton(enabled = !editor.pending, onClick = edits::close) { Text("close") } },
        shape = NidavellirShapes.Card,
    )
}
