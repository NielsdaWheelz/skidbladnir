package dev.niels.skidbladnir

import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import java.util.Locale

private const val MAXIMUM_WORKING_DIRECTORY_HISTORY = 32

internal sealed interface ForgeFailure {
    data object None : ForgeFailure
    data class Definite(val rejection: GatewayFailure.Api) : ForgeFailure
    data class Unresolved(val message: String) : ForgeFailure
    data class InspectTerminal(val rejection: GatewayFailure.Api, val pane: PaneRef) : ForgeFailure
}

internal val ForgeFailure.launchRejection: GatewayFailure.Api? get() = when (this) {
    is ForgeFailure.Definite -> rejection
    is ForgeFailure.InspectTerminal -> rejection
    else -> null
}

internal sealed interface ForgeSurface {
    data object Form : ForgeSurface
    data class Quota(val provider: AgentProvider) : ForgeSurface
    data object UsageHistory : ForgeSurface
    data class DirectoryPicker(val picker: WorkingDirectoryPickerState) : ForgeSurface
    data class Conversations(
        val request: ForgeConversationRequest,
        val result: GatewayResult<RetainedConversations>? = null,
        val pendingAction: PendingSavedConversationAction? = null,
        val ordering: Boolean = false,
        val notice: String? = null,
    ) : ForgeSurface
}

internal data class WorkingDirectoryPickerState(
    val machine: PairedMachine,
    val load: DirectoryLoad,
    val history: List<DirectoryView>,
)

/** The accepted listing and its controls survive child reads, Back and app switches together. */
internal class DirectoryView(val listing: DirectoryListing) {
    val scroll = LazyListState()
    var filter by mutableStateOf("")
        private set
    var showHidden by mutableStateOf(false)
        private set

    fun refine(filter: String, showHidden: Boolean): Boolean {
        if (this.filter == filter && this.showHidden == showHidden) return false
        this.filter = filter
        this.showHidden = showHidden
        return true
    }
}

internal sealed interface DirectoryLoad {
    val view: DirectoryView?
    data class Loading(val request: DirectoryRequest, override val view: DirectoryView?) : DirectoryLoad
    data class Loaded(override val view: DirectoryView) : DirectoryLoad
    data class Failed(val candidate: HomeDirectory, override val view: DirectoryView?, val failure: DirectoryBrowseFailure) : DirectoryLoad
}

internal enum class DirectoryBrowseFailure { Transport, Unavailable, TooLarge, Internal }

/** Each read has a new identity, including retries of the same directory. */
internal class DirectoryRequest(val directory: HomeDirectory)

internal fun WorkingDirectoryPickerState.complete(
    request: DirectoryRequest,
    result: GatewayResult<DirectoryListing>,
): WorkingDirectoryPickerState {
    val loading = load as? DirectoryLoad.Loading ?: return this
    if (loading.request !== request) return this
    return when (result) {
        is GatewayResult.Success -> copy(
            load = DirectoryLoad.Loaded(DirectoryView(result.value)),
            history = loading.view?.let { (history + it).takeLast(MAXIMUM_WORKING_DIRECTORY_HISTORY) }
                ?: history,
        )
        is GatewayResult.Failure -> {
            val browse = when (val failure = result.failure) {
                GatewayFailure.Transport -> DirectoryBrowseFailure.Transport
                is GatewayFailure.Api -> when (failure.code) {
                    ApiErrorCode.DirectoryListingUnavailable -> DirectoryBrowseFailure.Unavailable
                    ApiErrorCode.DirectoryListingTooLarge -> DirectoryBrowseFailure.TooLarge
                    else -> DirectoryBrowseFailure.Internal
                }
            }
            copy(load = DirectoryLoad.Failed(request.directory, loading.view, browse))
        }
    }
}

/** The folders the view shows, each with its server ordinal as index. */
internal fun visibleWorkingDirectoryEntries(view: DirectoryView): List<IndexedValue<DirectoryEntry>> {
    val visible = view.listing.children.withIndex().filter { view.showHidden || !it.value.directory.hidden }
    if (view.filter.isEmpty()) return visible
    val query = view.filter.lowercase(Locale.ROOT)
    // Rank, then fewer scalars in the basename; the sort is stable, so remaining ties keep server order.
    return visible
        .mapNotNull { entry ->
            directoryMatchRank(entry.value.directory.basename.lowercase(Locale.ROOT), query)?.let { rank -> rank to entry }
        }
        .sortedWith(compareBy({ it.first }, { it.second.value.directory.basename.run { codePointCount(0, length) } }))
        .map { it.second }
}

private fun directoryMatchRank(candidate: String, query: String): Int? = when {
    candidate == query -> 0
    candidate.startsWith(query) -> 1
    candidate.contains(query) -> 2
    candidate.containsOrderedSubsequence(query) -> 3
    else -> null
}

private fun String.containsOrderedSubsequence(query: String): Boolean {
    val candidatePoints = codePoints().toArray()
    val queryPoints = query.codePoints().toArray()
    var candidateIndex = 0
    for (queryPoint in queryPoints) {
        while (candidateIndex < candidatePoints.size && candidatePoints[candidateIndex] != queryPoint) {
            candidateIndex++
        }
        if (candidateIndex == candidatePoints.size) return false
        candidateIndex++
    }
    return true
}

internal fun workingDirectoryPickerAfterForegroundInvalidation(forge: ForgeState): ForgeState {
    val cleared = forge.copy(directorySearch = DirectorySearchState.Idle)
    val surface = cleared.surface as? ForgeSurface.DirectoryPicker ?: return cleared
    return if (surface.picker.load is DirectoryLoad.Loading) workingDirectoryBack(cleared) else cleared
}

internal fun workingDirectoryBack(forge: ForgeState): ForgeState {
    val surface = forge.surface as? ForgeSurface.DirectoryPicker ?: return forge
    val picker = surface.picker
    val previous = if (picker.load is DirectoryLoad.Loaded) {
        picker.history.lastOrNull()?.let {
            picker.copy(load = DirectoryLoad.Loaded(it), history = picker.history.dropLast(1))
        }
    } else {
        picker.load.view?.let { picker.copy(load = DirectoryLoad.Loaded(it)) }
    }
    return forge.copy(surface = previous?.let { surface.copy(picker = it) } ?: ForgeSurface.Form)
}

internal fun cancelWorkingDirectoryPicker(forge: ForgeState): ForgeState =
    if (forge.surface is ForgeSurface.DirectoryPicker) forge.copy(surface = ForgeSurface.Form) else forge

internal fun useCurrentWorkingDirectory(forge: ForgeState): ForgeState {
    val surface = forge.surface as? ForgeSurface.DirectoryPicker ?: return forge
    val view = surface.picker.actionableDirectoryView() ?: return forge
    return forge.withForm(forge.form.copy(cwd = view.listing.directory.encoded)).copy(
        failure = forge.failure.afterWorkingDirectoryChoice(),
        surface = ForgeSurface.Form,
        directorySearch = DirectorySearchState.Idle,
    )
}

/** Choosing a folder clears a rejection of the previous one. */
internal fun ForgeFailure.afterWorkingDirectoryChoice(): ForgeFailure =
    if (this is ForgeFailure.Definite &&
        rejection.code in setOf(ApiErrorCode.WorkingDirectoryInvalid, ApiErrorCode.WorkingDirectoryUnavailable)
    ) ForgeFailure.None else this

internal fun WorkingDirectoryPickerState.actionableDirectoryView(): DirectoryView? =
    if (load is DirectoryLoad.Loading) null else load.view
