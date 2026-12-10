package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable

@Serializable
internal data class WorkspaceTrustSelection(
    val machine: MachineHandle,
    val profile: String,
    val account: String,
    val cwd: String,
    val launchId: String,
    val scratch: Boolean = false,
)

@Serializable
internal enum class WorkspaceTrustScope {
    @SerialName("project") Project,
    @SerialName("session") Session,
}

@Serializable
internal data class WorkspaceTrustTarget(
    val profile: String,
    val provider: AgentProvider,
    val account: String,
    val cwd: String,
    val root: String,
    val scope: WorkspaceTrustScope,
    val launchId: String? = null,
)

private val workspaceAccount = Regex("[0-9a-f]{64}")

internal enum class WorkspaceTrustPhase { ApprovalNeeded, AwaitingReceipt, Ready, Refused }

@Serializable
internal data class WorkspaceTrustDecision(
    val selection: WorkspaceTrustSelection,
    val target: WorkspaceTrustTarget,
    val phase: WorkspaceTrustPhase,
    val receiptId: String? = null,
    val reason: String? = null,
    val trustedBy: String? = null,
) {
    fun beginGrant(): WorkspaceTrustDecision {
        check(phase == WorkspaceTrustPhase.ApprovalNeeded && receiptId == null)
        return copy(phase = WorkspaceTrustPhase.AwaitingReceipt, receiptId = target.launchId ?: reviewId())
    }

    fun afterObservation(state: String, reason: String?, trustedBy: String? = null): WorkspaceTrustDecision = when (state) {
        "applied", "observed" -> {
            require(trustedBy == null || target.scope == WorkspaceTrustScope.Project && trustedBy.canonicalTrustDirectory() &&
                (target.cwd == target.root || trustedBy == target.root))
            copy(phase = WorkspaceTrustPhase.Ready, reason = null, trustedBy = trustedBy)
        }
        "refused" -> copy(phase = WorkspaceTrustPhase.Refused, reason = reason, trustedBy = null)
        "unknown" -> copy(reason = reason, trustedBy = null)
        else -> throw IllegalArgumentException("Invalid workspace trust receipt")
    }
}

private fun String.canonicalTrustDirectory() = startsWith('/') && WorkingDirectoryPath.parse(this)?.encoded == this &&
        (this == "/" || drop(1).split('/').none { it in setOf("", ".", "..") })

internal fun WorkspaceTrustTarget.inspected(
    selection: WorkspaceTrustSelection, state: String, exactCwd: Boolean, trustedBy: String? = null,
): WorkspaceTrustDecision {
    require(profile == selection.profile && account == selection.account && account.matches(workspaceAccount) && provider == AgentProvider.Claude)
    require(cwd.canonicalTrustDirectory() && root.canonicalTrustDirectory() && (!exactCwd || cwd == selection.cwd))
    require(trustedBy == null || state == "trusted" && scope == WorkspaceTrustScope.Project && trustedBy.canonicalTrustDirectory())
    when (scope) {
        WorkspaceTrustScope.Project -> require(launchId == null)
        WorkspaceTrustScope.Session -> require(launchId == selection.launchId && cwd == root)
    }
    return when (state) {
        "needs_approval" -> WorkspaceTrustDecision(selection, this, WorkspaceTrustPhase.ApprovalNeeded)
        "trusted" -> if (scope == WorkspaceTrustScope.Project) {
            WorkspaceTrustDecision(selection, this, WorkspaceTrustPhase.Ready, trustedBy = trustedBy)
        } else {
            // A home trust inspection can reflect a recorded grant. Read that exact receipt before continuing.
            WorkspaceTrustDecision(selection, this, WorkspaceTrustPhase.AwaitingReceipt, launchId)
        }
        else -> throw IllegalArgumentException("Invalid workspace trust inspection")
    }
}

internal fun workspaceTrustAction(decision: WorkspaceTrustDecision?): String? = when (decision?.phase) {
    WorkspaceTrustPhase.ApprovalNeeded -> "Grant workspace trust"
    WorkspaceTrustPhase.AwaitingReceipt -> "Check workspace approval"
    WorkspaceTrustPhase.Ready -> null
    WorkspaceTrustPhase.Refused, null -> "Inspect workspace trust"
}

@Composable
internal fun WorkspaceTrustDetails(host: String, profileIdentity: (MachineHandle, String, String) -> AgentIdentity, decision: WorkspaceTrustDecision) {
    val target = decision.target
    val profile = profileIdentity(decision.selection.machine, target.profile, target.provider.name)
    Text("Claude workspace on $host", color = Gold)
    val authority = decision.trustedBy?.let { "Trusted folder $it" } ?: "Trust root ${target.root}"
    Text("Profile ${profile.mark()}\nAccount ${target.account}\nDirectory ${target.cwd}\n$authority")
    Text(when (target.scope) {
        WorkspaceTrustScope.Project -> "Project scope"
        WorkspaceTrustScope.Session -> "Home directory · one launch\n${target.launchId}"
    }, color = Muted)
    when (decision.phase) {
        WorkspaceTrustPhase.Ready -> Text("Workspace trusted", color = Muted)
        WorkspaceTrustPhase.AwaitingReceipt -> Text("Approval unconfirmed · check receipt ${decision.receiptId}", color = Gold)
        WorkspaceTrustPhase.Refused -> Text("Workspace approval refused${decision.reason?.let { " · $it" }.orEmpty()}", color = Gold)
        WorkspaceTrustPhase.ApprovalNeeded -> Unit
    }
}

/** Keep the inspected target beside the button, even after editing a long form. */
@Composable
internal fun WorkspaceTrustFormActions(host: String, profileIdentity: (MachineHandle, String, String) -> AgentIdentity, decision: WorkspaceTrustDecision?,
    actions: @Composable () -> Unit) {
    Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (decision != null) {
            Column(Modifier.fillMaxWidth().heightIn(max = 180.dp).verticalScroll(rememberScrollState())) {
                WorkspaceTrustDetails(host, profileIdentity, decision)
            }
        }
        actions()
    }
}
