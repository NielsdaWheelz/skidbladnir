package dev.niels.skidbladnir

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonObject

internal const val SIDE_CHAT_CAPABILITY = "review-side-chat/1"

@Serializable internal data class SideChatSource(val target: JsonObject, val epoch: String, val environmentId: String, val throughTurn: String? = null)

@Serializable internal data class SideChatCommand(val note: Boolean, val original: List<ReviewSegment>, val text: String,
    val references: List<ReviewThreadReference>)

internal fun sideChatQuestion(text: String?): String? {
    val words = text?.trim() ?: return null
    val end = words.indexOfFirst { it.isWhitespace() }.let { if (it == -1) words.length else it }
    return when (words.substring(0, end).lowercase()) {
        "/side", "/btw" -> words.substring(end).trim()
        else -> null
    }
}

@Serializable internal data class SideChatAttempt(val id: String, val source: SideChatSource, val digest: String? = null,
    val command: SideChatCommand? = null, val delivery: PendingSend? = null, val operation: LifecycleOperationKey? = null)

@Serializable internal data class SideChatReceipt(
    val asideId: String, val digest: String, val state: String, val sideChatFrom: SideChatSource?,
    val child: JsonObject? = null, val ready: JsonObject? = null, val readyEpoch: String? = null, val reason: String? = null,
    val operation: LifecycleOperationKey? = null, val live: LifecycleLiveTarget? = null,
)
