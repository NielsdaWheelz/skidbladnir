package dev.niels.skidbladnir

import java.util.Locale
import kotlinx.serialization.Serializable

/** A group label as the host sent it or the owner typed it; the host's group.Parse is the only check. */
@JvmInline @Serializable internal value class GroupLabel(val text: String)

/** Empty is unassigned; any other draft goes to the host as typed. */
internal fun groupLabelOf(draft: String): GroupLabel? = if (draft.isEmpty()) null else GroupLabel(draft)

internal fun groupFingerprint(label: GroupLabel) = dashboardFingerprint("skidbladnir.space-label.v1", label.text)

internal sealed interface DashboardViewKey {
    data object NeedsInput : DashboardViewKey
    data object All : DashboardViewKey
    data object Unassigned : DashboardViewKey
    data class Named(val fingerprint: String) : DashboardViewKey {
        init { require(DashboardCardKey.isFingerprint(fingerprint)) }
    }
}

internal sealed interface DashboardViewSelection {
    val key: DashboardViewKey
    data object NeedsInput : DashboardViewSelection { override val key = DashboardViewKey.NeedsInput }
    data object All : DashboardViewSelection { override val key = DashboardViewKey.All }
    data object Unassigned : DashboardViewSelection { override val key = DashboardViewKey.Unassigned }
    data class Named(val fingerprint: String, val label: GroupLabel? = null) : DashboardViewSelection {
        init {
            require(DashboardCardKey.isFingerprint(fingerprint))
            require(label == null || groupFingerprint(label) == fingerprint)
        }
        override val key = DashboardViewKey.Named(fingerprint)
    }
}

internal fun DashboardViewKey.selection(): DashboardViewSelection = when (this) {
    DashboardViewKey.NeedsInput -> DashboardViewSelection.NeedsInput
    DashboardViewKey.All -> DashboardViewSelection.All
    DashboardViewKey.Unassigned -> DashboardViewSelection.Unassigned
    is DashboardViewKey.Named -> DashboardViewSelection.Named(fingerprint)
}

internal fun DashboardViewSelection.matchesGroup(label: GroupLabel?): Boolean = when (this) {
    DashboardViewSelection.NeedsInput, DashboardViewSelection.All -> true
    DashboardViewSelection.Unassigned -> label == null
    is DashboardViewSelection.Named -> label != null && groupFingerprint(label) == fingerprint
}

internal fun DashboardViewSelection.displayLabel(): String = when (this) {
    DashboardViewSelection.NeedsInput -> "needs input"
    DashboardViewSelection.All -> "all"
    DashboardViewSelection.Unassigned -> "unassigned"
    is DashboardViewSelection.Named -> label?.text ?: "previously selected group"
}

internal sealed interface GroupDraft {
    data object Unresolved : GroupDraft
    data class Chosen(val text: String) : GroupDraft
}

internal fun DashboardViewSelection.creationDraft(): GroupDraft = when (this) {
    DashboardViewSelection.NeedsInput, DashboardViewSelection.All, DashboardViewSelection.Unassigned -> GroupDraft.Chosen("")
    is DashboardViewSelection.Named -> label?.let { GroupDraft.Chosen(it.text) } ?: GroupDraft.Unresolved
}

internal fun observedGroups(machines: List<MachineState>): List<GroupLabel> = machines
    .flatMap { it.inventory.lastSnapshot()?.sessions.orEmpty() }
    .mapNotNull(TmuxSession::group).distinct()
    .sortedWith { first, second -> compareCaseInsensitiveUtf8(first.text, second.text) }

/** The view strip's choices in order: needs input, all, observed groups (and a selected label not observed), an unresolved selected group, then unassigned when selected or present. */
internal fun dashboardViews(machines: List<MachineState>, selected: DashboardViewSelection): List<DashboardViewSelection> {
    val labels = observedGroups(machines).toMutableList()
    val selectedGroup = selected as? DashboardViewSelection.Named
    selectedGroup?.label?.let { if (it !in labels) labels.add(it) }
    return buildList<DashboardViewSelection> {
        add(DashboardViewSelection.NeedsInput)
        add(DashboardViewSelection.All)
        labels.sortedWith { first, second -> compareCaseInsensitiveUtf8(first.text, second.text) }
            .forEach { add(DashboardViewSelection.Named(groupFingerprint(it), it)) }
        if (selectedGroup != null && selectedGroup.label == null && none { it.key == selectedGroup.key }) {
            add(selectedGroup)
        }
        if (selected == DashboardViewSelection.Unassigned || machines.any { machine ->
                machine.inventory.lastSnapshot()?.sessions.orEmpty().any { it.group == null }
            }) add(DashboardViewSelection.Unassigned)
    }
}

/** Observed labels ranked against the typed text (exact, ascii-folded equal, prefix, substring, subsequence). */
internal fun groupCandidates(text: String, labels: List<GroupLabel>): List<GroupLabel> {
    if (text.isEmpty()) return labels
    val foldedQuery = foldGroupAscii(text)
    // Stable sorting retains the observed label order for equal ranks.
    return labels.mapNotNull { label ->
        val foldedLabel = foldGroupAscii(label.text)
        val rank = when {
            label.text == text -> 0
            foldedLabel == foldedQuery -> 1
            foldedLabel.startsWith(foldedQuery) -> 2
            foldedLabel.contains(foldedQuery) -> 3
            else -> {
                var queryIndex = 0
                var labelIndex = 0
                while (queryIndex < foldedQuery.length && labelIndex < foldedLabel.length) {
                    val labelScalar = foldedLabel.codePointAt(labelIndex)
                    val queryScalar = foldedQuery.codePointAt(queryIndex)
                    if (labelScalar == queryScalar) queryIndex += Character.charCount(queryScalar)
                    labelIndex += Character.charCount(labelScalar)
                }
                if (queryIndex == foldedQuery.length) 4 else return@mapNotNull null
            }
        }
        rank to label
    }.sortedBy { it.first }.map { it.second }
}

private fun foldGroupAscii(text: String): String = buildString(text.length) {
    text.forEach { append(if (it in 'A'..'Z') it + ('a' - 'A') else it) }
}

internal sealed interface DashboardItem {
    val key: DashboardItemKey
    data class Heading(val label: GroupLabel?) : DashboardItem {
        override val key = label?.let { DashboardItemKey.Group(groupFingerprint(it)) }
            ?: DashboardItemKey.Unassigned
    }
    data class Session(
        val visible: VisibleSession,
        val childCount: Int = 0,
        val parentNotice: String? = null,
        val context: Boolean = false,
    ) : DashboardItem { override val key = visible.cardKey }
}

/** The dashboard, including each disclosure, projects the same exact session edges. */
internal class SessionTree(machines: List<MachineState>, notifications: NotificationView) {
    private val available = machines.filter {
        it.access == MachineAccess.Ready && (it.inventory is InventoryState.Fresh || it.inventory is InventoryState.Superseded)
    }.map { it.machine.handle }.toSet()
    val sessions = machines.flatMap { state ->
        state.inventory.lastSnapshot()?.sessions.orEmpty().map { session ->
            val target = SessionTarget(state.machine.handle, session)
            VisibleSession(state.machine, target, state.executionContext(session, session),
                sessionStatusContent(state, target, notifications, session))
        }
    }.sortedWith(compareBy<VisibleSession> { it.machine.label.text.lowercase(Locale.ROOT) }
        .thenBy { it.machine.label.text }
        .thenBy { it.machine.handle.encoded }
        .thenBy { it.target.session.tmuxId.substring(1).toBigInteger() })

    private val byLifetime = buildMap {
        for (row in sessions) {
            put(row.target.lifetime, row)
            for (old in row.target.session.previous) put(old, row)
        }
    }
    // Independent host samples may span opposite sides of a parent edit. Every
    // member of a reported cycle has an unverified parent; children outside it
    // keep their observed edges. Previous lifetimes name the same visible row.
    private val cyclic = buildSet {
        val visited = mutableSetOf<SessionLifetime>()
        for (start in sessions) {
            if (start.target.lifetime in visited || start.target.session.parent == null) continue
            val path = linkedSetOf<SessionLifetime>()
            var row: VisibleSession? = start
            while (row != null && visited.add(row.target.lifetime)) {
                path.add(row.target.lifetime)
                row = byLifetime[row.target.session.parent]
            }
            val end = row?.target?.lifetime ?: continue
            if (end in path) addAll(path.dropWhile { it != end })
        }
    }

    fun parentOf(target: SessionTarget): VisibleSession? =
        if (target.lifetime in cyclic) null
        else target.session.parent?.takeIf { it.machine in available }?.let(byLifetime::get)

    val hasUnresolvedParents = cyclic.isNotEmpty() || sessions.any { it.target.session.parentUnresolved }

    private fun parentNotice(target: SessionTarget): String? = when {
        target.session.parentUnresolved || target.lifetime in cyclic -> "parent relationship unresolved"
        target.session.parent != null && parentOf(target) == null -> "parent unavailable"
        else -> null
    }

    fun parentDescription(target: SessionTarget): String? = parentOf(target)?.let {
        "parent: ${it.target.session.tmuxName} on ${it.machine.label.text}"
    } ?: parentNotice(target)

    fun items(view: DashboardViewSelection, branch: SessionLifetime? = null): List<DashboardItem> {
        if (view == DashboardViewSelection.NeedsInput) {
            return sessions.filter { it.target.session.isTopLevel && it.status.queued }
                .sortedBy { it.status.sign }.map { DashboardItem.Session(it) }
        }
        val included = mutableSetOf<SessionLifetime>()
        for (match in sessions) {
            if (!view.matchesGroup(match.target.session.group)) continue
            var ancestor: VisibleSession? = match
            while (ancestor != null && included.add(ancestor.target.lifetime)) ancestor = parentOf(ancestor.target)
        }
        val branches = sessions.filter { it.target.lifetime in included }.groupBy { parentOf(it.target)?.target?.lifetime }
        val rows = branches[branch].orEmpty().map { row ->
            DashboardItem.Session(
                row, branches[row.target.lifetime]?.size ?: 0,
                parentNotice(row.target),
                !view.matchesGroup(row.target.session.group),
            )
        }
        if (branch != null || view != DashboardViewSelection.All) return rows
        val grouped = rows.groupBy { it.visible.target.session.group }
        val labels = grouped.keys.filterNotNull().sortedWith { a, b -> compareCaseInsensitiveUtf8(a.text, b.text) }
        return buildList {
            for (label in labels + listOf(null)) {
                grouped[label]?.let { add(DashboardItem.Heading(label)); addAll(it) }
            }
        }
    }
}
