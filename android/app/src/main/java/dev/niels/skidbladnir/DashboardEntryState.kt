package dev.niels.skidbladnir

import android.os.Bundle
import androidx.compose.foundation.lazy.grid.LazyGridState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.savedstate.SavedStateRegistry
import androidx.savedstate.read
import java.nio.ByteBuffer
import java.security.MessageDigest

// The task capsule hashes each domain's UTF-8 fields with four-byte big-endian lengths.
internal fun dashboardFingerprint(domain: String, vararg fields: String): String {
    val digest = MessageDigest.getInstance("SHA-256")
    digest.update(domain.encodeToByteArray())
    val length = ByteBuffer.allocate(Int.SIZE_BYTES)
    for (field in fields) {
        val bytes = field.encodeToByteArray()
        digest.update(length.putInt(0, bytes.size).array())
        digest.update(bytes)
    }
    return digest.digest().toHexString()
}

internal sealed interface DashboardItemKey {
    val encoded: String
    data class Group(val fingerprint: String) : DashboardItemKey {
        init { require(DashboardCardKey.isFingerprint(fingerprint)) }
        override val encoded: String get() = "space:$fingerprint"
    }
    data object Unassigned : DashboardItemKey { override val encoded = "space:unassigned" }

    companion object {
        fun parse(encoded: String): DashboardItemKey? = when {
            DashboardCardKey.isFingerprint(encoded) -> DashboardCardKey(encoded)
            encoded == "space:unassigned" -> Unassigned
            encoded.startsWith("space:") && DashboardCardKey.isFingerprint(encoded.substringAfter(':')) ->
                Group(encoded.substringAfter(':'))
            else -> null
        }
    }
}

@JvmInline
internal value class DashboardCardKey(
    val lifetimeFingerprint: String,
) : DashboardItemKey {
    override val encoded: String get() = lifetimeFingerprint
    init {
        // justify-service-invariant-check: Kotlin cannot encode a lowercase SHA-256
        // string's alphabet and length in this value-class type.
        require(isFingerprint(lifetimeFingerprint))
    }

    companion object {
        private val FINGERPRINT = Regex("[0-9a-f]{64}")

        fun isFingerprint(value: String): Boolean = FINGERPRINT.matches(value)
    }
}

internal data class DashboardViewport(
    val anchor: DashboardItemKey?,
    val fallbackIndex: Int,
    val offsetPx: Int,
) {
    init {
        // justify-service-invariant-check: Kotlin cannot encode the nonnegative ranges
        // or the anchor-dependent sibling-field tuple in this data-class type.
        require(fallbackIndex >= 0)
        require(offsetPx >= 0)
        require(anchor != null || fallbackIndex == 0 && offsetPx == 0)
    }
}

internal data class DashboardEntrySnapshot(
    val viewport: DashboardViewport,
    val view: DashboardViewKey,
)

internal class DashboardEntryState {
    private var currentView by mutableStateOf<DashboardViewSelection>(DashboardViewSelection.All)
    private var pendingSnapshot by mutableStateOf<DashboardEntrySnapshot?>(null)
    private var ownedGridState by mutableStateOf(LazyGridState())
    private data class Branch(val parent: ParentChoice, val previousGrid: LazyGridState)
    private var branches by mutableStateOf(emptyList<Branch>())
    val branch: ParentChoice? get() = branches.lastOrNull()?.parent
    private var installed = false

    fun openChildren(parent: VisibleSession) {
        branches += Branch(ParentChoice(parent.target.lifetime, parent.target.session.tmuxName), ownedGridState)
        ownedGridState = LazyGridState()
    }

    fun backFromChildren() {
        val previous = branches.lastOrNull() ?: return
        ownedGridState = previous.previousGrid
        branches = branches.dropLast(1)
    }

    private fun leaveChildren() {
        branches.firstOrNull()?.let { ownedGridState = it.previousGrid }
        branches = emptyList()
    }

    val view: DashboardViewSelection get() = currentView
    val gridState: LazyGridState get() = ownedGridState
    val restorationPending: Boolean get() = pendingSnapshot != null

    fun selectView(view: DashboardViewSelection) {
        if (view.key == currentView.key) return
        leaveChildren()
        currentView = view
        pendingSnapshot = null
    }

    fun resolveGroup(labels: List<GroupLabel>) {
        val selected = currentView as? DashboardViewSelection.Named ?: return
        if (selected.label != null) return
        val label = labels.firstOrNull { groupFingerprint(it) == selected.fingerprint } ?: return
        currentView = selected.copy(label = label)
    }

    /** Creation reveals its confirmed group; its pre-render sample cannot qualify for needs input. */
    fun followCreatedMembership(label: GroupLabel?) {
        if (currentView != DashboardViewSelection.NeedsInput && currentView.matchesGroup(label)) return
        leaveChildren()
        currentView = label?.let { DashboardViewSelection.Named(groupFingerprint(it), it) } ?: DashboardViewSelection.Unassigned
        pendingSnapshot = null
        ownedGridState = LazyGridState()
    }

    fun resetViewportAfterAccessLoss() {
        leaveChildren()
        pendingSnapshot = null
        ownedGridState = LazyGridState()
    }

    fun resetAll() {
        leaveChildren()
        currentView = DashboardViewSelection.All
        pendingSnapshot = null
        ownedGridState = LazyGridState()
    }

    fun restoreOnce(keys: List<DashboardItemKey>, noticeCount: Int) {
        val restored = pendingSnapshot ?: return
        if (keys.isNotEmpty()) {
            val resolvedIndex = restored.viewport.anchor?.let(keys::indexOf)
                ?.takeIf { it >= 0 }
                ?.plus(noticeCount)
                ?: restored.viewport.fallbackIndex.coerceAtMost(noticeCount + keys.lastIndex)
            gridState.requestScrollToItem(resolvedIndex, restored.viewport.offsetPx)
        }
        pendingSnapshot = null
    }

    fun snapshot(): DashboardEntrySnapshot {
        pendingSnapshot?.let { return it }
        val rootGrid = branches.firstOrNull()?.previousGrid ?: gridState
        val index = rootGrid.firstVisibleItemIndex
        val key = rootGrid.layoutInfo.visibleItemsInfo
            .singleOrNull { it.index == index }
            ?.key as? String
        val anchor = key?.let(DashboardItemKey::parse)
        return DashboardEntrySnapshot(
            view = currentView.key,
            viewport = if (anchor == null) {
                TOP_VIEWPORT
            } else {
                DashboardViewport(anchor, index, rootGrid.firstVisibleItemScrollOffset)
            },
        )
    }

    fun install(savedStateRegistry: SavedStateRegistry) {
        // justify-service-invariant-check: provider ownership is a lifecycle fact; the
        // registry API has no type that can express one installation per state holder.
        check(!installed)
        installed = true
        savedStateRegistry.consumeRestoredStateForKey(REGISTRY_KEY)?.let { encoded ->
            val restored = decodeSnapshot(encoded)
            if (restored == null) {
                resetAll()
            } else {
                currentView = restored.view.selection()
                pendingSnapshot = restored
            }
        }
        savedStateRegistry.registerSavedStateProvider(REGISTRY_KEY) { encodeSnapshot(snapshot()) }
    }

    private companion object {
        // Schema 4 persists one view and semantic anchor; keep one reader and writer.
        const val SCHEMA_VERSION = 4
        const val REGISTRY_KEY = "dev.niels.skidbladnir.dashboard-entry"
        val TOP_VIEWPORT = DashboardViewport(anchor = null, fallbackIndex = 0, offsetPx = 0)

        fun encodeSnapshot(snapshot: DashboardEntrySnapshot): Bundle = Bundle().apply {
            putInt("version", SCHEMA_VERSION)
            when (val view = snapshot.view) {
                DashboardViewKey.NeedsInput -> putString("viewKind", "needsInput")
                DashboardViewKey.All -> putString("viewKind", "all")
                DashboardViewKey.Unassigned -> putString("viewKind", "unassigned")
                is DashboardViewKey.Named -> {
                    putString("viewKind", "named")
                    putString("viewLabelSha256", view.fingerprint)
                }
            }
            when (val anchor = snapshot.viewport.anchor) {
                null -> putString("anchorKind", "none")
                is DashboardCardKey -> {
                    putString("anchorKind", "session")
                    putString("anchorSha256", anchor.lifetimeFingerprint)
                }
                is DashboardItemKey.Group -> {
                    putString("anchorKind", "space")
                    putString("anchorSha256", anchor.fingerprint)
                }
                DashboardItemKey.Unassigned -> putString("anchorKind", "unassigned")
            }
            putInt("fallbackIndex", snapshot.viewport.fallbackIndex)
            putInt("offsetPx", snapshot.viewport.offsetPx)
        }

        // Required reads enforce field types. The writer owns the exact key set for each variant.
        fun decodeSnapshot(encoded: Bundle): DashboardEntrySnapshot? = encoded.read {
            if (getInt("version") != SCHEMA_VERSION) return@read null
            val view = when (getString("viewKind")) {
                "needsInput" -> DashboardViewKey.NeedsInput
                "all" -> DashboardViewKey.All
                "unassigned" -> DashboardViewKey.Unassigned
                "named" -> DashboardViewKey.Named(getString("viewLabelSha256"))
                else -> error("invalid dashboard view")
            }
            val anchor = when (getString("anchorKind")) {
                "none" -> null
                "unassigned" -> DashboardItemKey.Unassigned
                "session" -> DashboardCardKey(getString("anchorSha256"))
                "space" -> DashboardItemKey.Group(getString("anchorSha256"))
                else -> error("invalid dashboard anchor kind")
            }
            val restored = DashboardEntrySnapshot(DashboardViewport(anchor, getInt("fallbackIndex"), getInt("offsetPx")), view)
            check(encoded.keySet() == encodeSnapshot(restored).keySet())
            restored
        }
    }
}
