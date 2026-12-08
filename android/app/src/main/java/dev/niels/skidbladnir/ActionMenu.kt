package dev.niels.skidbladnir

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

@Composable
internal fun ActionMenuButton(
    description: String,
    markCenterY: Dp,
    modifier: Modifier = Modifier,
    actions: @Composable (() -> Unit) -> Unit,
) {
    var expanded by remember { mutableStateOf(false) }
    Box(modifier) {
        Box(
            modifier = Modifier
                .size(48.dp)
                .clickable(
                    interactionSource = null,
                    indication = AngularIndication(NidavellirShapes.Chip),
                    onClick = { expanded = true },
                )
                .semantics { contentDescription = description },
        ) {
            val color = if (expanded) Gold else Muted
            // Square studs: the design language has no circles.
            Canvas(Modifier.size(48.dp)) {
                val stud = 3.dp.toPx()
                val pitch = 6.dp.toPx()
                val top = markCenterY.toPx() - stud / 2f
                val left = size.width / 2f - pitch - stud / 2f
                for (index in 0..2) {
                    drawRect(color, Offset(left + index * pitch, top), Size(stud, stud))
                }
            }
        }
        // Carved, not printed: the theme's raised container and no shadow.
        DropdownMenu(
            expanded = expanded,
            onDismissRequest = { expanded = false },
            shape = NidavellirShapes.Card,
            tonalElevation = 0.dp,
            shadowElevation = 0.dp,
        ) {
            actions { expanded = false }
        }
    }
}

@Composable
internal fun SessionControlRows(
    target: SessionTarget,
    canChangeParent: Boolean,
    canInterrupt: Boolean,
    controller: SkidbladnirController,
    dismiss: () -> Unit,
) {
    val session = target.session
    if (session.lifecycleTargets.isNotEmpty()) key(session.parent, session.parentRevision) {
        ActionRow("change parent", dismiss, canChangeParent) { controller.editParent(target) }
    }
    key(session.activePaneId) {
        if (session.agent == null) ActionRow(TERMINAL_STOP_ACTION, dismiss, canInterrupt) { controller.stopTerminal(target) }
        HorizontalDivider(Modifier.padding(vertical = 4.dp), color = Bone.copy(alpha = 0.12f))
        val canClose = canInterrupt && !controller.closeActions.pending
        if (session.managed && session.managedCloseUnqualified) {
            ActionRow("safe close unavailable", dismiss, enabled = false) {}
        } else {
            ActionRow(if (session.managed) MANAGED_CLOSE_ACTION else TERMINAL_ONLY_CLOSE_ACTION, dismiss, canClose, destructive = true) { controller.requestTerminalClose(target) }
        }
        if (session.agent == null) {
            ActionRow(TERMINAL_CLOSE_ACTION, dismiss, canClose, destructive = true) { controller.requestClose(target) }
        }
    }
}

@Composable
internal fun ActionRow(
    label: String,
    dismiss: () -> Unit,
    enabled: Boolean = true,
    destructive: Boolean = false,
    perform: () -> Unit,
) {
    // M3's DropdownMenuItem hardcodes a circular ripple, so the row is built here with the angular flash.
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 48.dp)
            .clickable(
                interactionSource = null,
                indication = AngularIndication(NidavellirShapes.Chip),
                enabled = enabled,
                onClick = {
                    dismiss()
                    perform()
                },
            )
            .padding(horizontal = 16.dp),
        contentAlignment = Alignment.CenterStart,
    ) {
        Text(
            text = label,
            color = when {
                !enabled -> Bone.copy(alpha = NidavellirMotion.DisabledAlpha.Content)
                destructive -> noticeToneColor(NoticeTone.Failure)
                else -> Bone
            },
            style = MaterialTheme.typography.labelLarge,
        )
    }
}
