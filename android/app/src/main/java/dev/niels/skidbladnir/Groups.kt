package dev.niels.skidbladnir

import java.util.Locale
import kotlinx.serialization.Serializable

/** A group label as the host sent it or the owner typed it; the host's group.Parse is the only check. */
@JvmInline @Serializable internal value class GroupLabel(val text: String)

/** Empty is unassigned; any other draft goes to the host as typed. */
internal fun groupLabelOf(draft: String): GroupLabel? = if (draft.isEmpty()) null else GroupLabel(draft)

internal fun groupFingerprint(label: GroupLabel) = dashboardFingerprint("skidbladnir.space-label.v1", label.text)

/** A live group name is resolved from inventory. Only its key belongs in the saved task. */
internal sealed interface DashboardViewSelection {
    val key: DashboardViewKey
    data class Group(val label: GroupLabel) : DashboardViewSelection {
        override val key = DashboardViewKey.Named(groupFingerprint(label))
    }
}

internal sealed interface DashboardViewKey : DashboardViewSelection {
    override val key: DashboardViewKey get() = this
    data object NeedsInput : DashboardViewKey
    data object All : DashboardViewKey
    data object Unassigned : DashboardViewKey
    data class Named(val fingerprint: String) : DashboardViewKey {
        init { require(DashboardCardKey.isFingerprint(fingerprint)) }
    }
}

internal fun DashboardViewSelection.matchesGroup(label: GroupLabel?): Boolean = when (val view = key) {
    DashboardViewKey.NeedsInput, DashboardViewKey.All -> true
    DashboardViewKey.Unassigned -> label == null
    is DashboardViewKey.Named -> label != null && groupFingerprint(label) == view.fingerprint
}

internal fun DashboardViewSelection.displayLabel(): String = when (this) {
    DashboardViewKey.NeedsInput -> "needs input"
    DashboardViewKey.All -> "all"
    DashboardViewKey.Unassigned -> "unassigned"
    is DashboardViewKey.Named -> "previously selected group"
    is DashboardViewSelection.Group -> label.text
}

internal sealed interface GroupDraft {
    data object Unresolved : GroupDraft
    data class Chosen(val text: String) : GroupDraft
}

internal fun DashboardViewSelection.creationDraft(): GroupDraft = when (this) {
    DashboardViewKey.NeedsInput, DashboardViewKey.All, DashboardViewKey.Unassigned -> GroupDraft.Chosen("")
    is DashboardViewKey.Named -> GroupDraft.Unresolved
    is DashboardViewSelection.Group -> GroupDraft.Chosen(label.text)
}

internal fun observedGroups(machines: List<MachineState>, retained: GroupLabel? = null): List<GroupLabel> = buildSet {
    for (machine in machines) machine.inventory.lastSnapshot()?.let { snapshot ->
        snapshot.sessions.mapNotNullTo(this, TmuxSession::group)
        snapshot.pendingRecovery.mapNotNullTo(this) { it.group?.let(::groupLabelOf) }
    }
    if (retained != null) add(retained)
}.sortedWith { first, second -> compareCaseInsensitiveUtf8(first.text, second.text) }

/** The view strip's choices in order: needs input, all, observed groups (and a selected label not observed), an unresolved selected group, then unassigned when selected or present. */
internal fun dashboardViews(machines: List<MachineState>, selected: DashboardViewSelection): List<DashboardViewSelection> {
    val labels = observedGroups(machines, (selected as? DashboardViewSelection.Group)?.label)
    return buildList<DashboardViewSelection> {
        add(DashboardViewKey.NeedsInput)
        add(DashboardViewKey.All)
        labels.forEach { add(DashboardViewSelection.Group(it)) }
        if (selected is DashboardViewKey.Named && none { it.key == selected }) add(selected)
        if (selected == DashboardViewKey.Unassigned || machines.any { machine ->
                machine.inventory.lastSnapshot()?.let { s -> s.sessions.any { it.group == null } || s.pendingRecovery.any { it.group.isNullOrEmpty() } } == true
            }) add(DashboardViewKey.Unassigned)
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
    private fun TmuxSession.recoveryAddress(): LifecycleSessionAddress? {
        val slot = recoverySlot ?: return null
        val address = lifecycleTargets.singleOrNull()?.address ?: return null
        return LifecycleSessionAddress(address.enrollment, address.host, slot.sessionId)
    }

    private val stableSessions = machines.asSequence().filter { it.machine.handle in available }
        .flatMap { it.inventory.lastSnapshot()?.sessions.orEmpty() }
        .mapNotNull { row -> row.recoveryAddress()?.let { it to row } }.toMap()

    val sessions = machines.sortedWith(compareBy({ it.machine.label.text.lowercase(Locale.ROOT) },
        { it.machine.label.text }, { it.machine.handle.encoded })).flatMap { state ->
        state.inventory.lastSnapshot()?.sessionsByTmuxId.orEmpty().map { observed ->
            val link = observed.recoveryFamily?.parent
            val parent = link?.let { stableSessions[it.session] }
            val own = observed.recoveryAddress()
            val session = if (link == null) observed else if (own != null && parent != null &&
                state.machine.handle in available && LifecycleFamilyLink(own, link.revision) in parent.recoveryFamily?.children.orEmpty()) {
                observed.copy(reportedParent = parent.lifetime(link.session.host), parentRevision = link.revision, parentUnresolved = false)
            } else {
                observed.copy(reportedParent = null, parentRevision = null, parentUnresolved = true)
            }
            val target = SessionTarget(state.machine.handle, session)
            VisibleSession(state, target,
                sessionStatusContent(state, target, notifications, session))
        }
    }

    // Current owners take precedence. Only the named machine can supply a former
    // owner, and null records a reference claimed by distinct former owners.
    private val parentOwners = buildMap<SessionLifetime, VisibleSession?> {
        for (row in sessions) put(row.target.lifetime, row)
        for (row in sessions) {
            for (old in row.target.session.previous) {
                if (old.machine != row.target.machineHandle) continue
                val owner = this[old]
                if (owner?.target?.lifetime == old) continue
                put(old, if (old !in this || owner === row) row else null)
            }
        }
    }

    // Independently read hosts can report opposite sides of a parent edit.
    // Mark only the cycle's members. Other children keep their observed edges.
    private val unresolved = buildSet {
        val visited = mutableSetOf<SessionLifetime>()
        for (start in sessions) {
            val target = start.target
            val parent = target.session.parent
            if (target.session.parentUnresolved || parent != null && parent in parentOwners && parentOwners[parent] == null) {
                add(target.lifetime)
            }
            if (target.lifetime in visited || parent == null) continue
            val path = linkedSetOf<SessionLifetime>()
            var row: VisibleSession? = start
            while (row != null && visited.add(row.target.lifetime)) {
                path.add(row.target.lifetime)
                row = parentOwners[row.target.session.parent]
            }
            val end = row?.target?.lifetime ?: continue
            if (end in path) addAll(path.dropWhile { it != end })
        }
    }

    fun parentOf(target: SessionTarget): VisibleSession? =
        if (target.lifetime in unresolved) null
        else parentOwners[target.lifetime]?.target?.session?.parent?.takeIf { it.machine in available }?.let(parentOwners::get)

    val hasUnresolvedParents = unresolved.isNotEmpty()

    private fun parentNotice(target: SessionTarget): String? = when {
        target.session.parentUnresolved || target.lifetime in unresolved -> "parent relationship unresolved"
        target.session.parent != null && parentOf(target) == null -> "parent unavailable"
        else -> null
    }

    fun parentDescription(target: SessionTarget): String? = parentOf(target)?.let {
        "parent: ${it.target.session.tmuxName} on ${it.owner.machine.label.text}"
    } ?: parentNotice(target)

    private val needsInput by lazy {
        sessions.filter { it.target.session.isTopLevel && it.status.queued }
            .sortedBy { it.status.sign }.map { DashboardItem.Session(it) }
    }

    val needsInputSign get() = needsInput.firstOrNull()?.visible?.status?.sign

    fun items(view: DashboardViewSelection, branch: SessionLifetime? = null): List<DashboardItem> {
        if (view == DashboardViewKey.NeedsInput) return needsInput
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
        if (branch != null || view != DashboardViewKey.All) return rows
        val grouped = rows.groupBy { it.visible.target.session.group }
        val labels = grouped.keys.filterNotNull().sortedWith { a, b -> compareCaseInsensitiveUtf8(a.text, b.text) }
        return buildList {
            for (label in labels + listOf(null)) {
                grouped[label]?.let { add(DashboardItem.Heading(label)); addAll(it) }
            }
        }
    }
}
