package dev.niels.skidbladnir

import java.nio.charset.CharacterCodingException
import java.time.Instant
import java.util.Base64
import kotlinx.serialization.ExperimentalSerializationApi
import kotlinx.serialization.KSerializer
import kotlinx.serialization.json.JsonClassDiscriminator
import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.Transient
import kotlinx.serialization.decodeFromString
import kotlinx.serialization.encoding.Decoder
import kotlinx.serialization.encoding.Encoder
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonDecoder
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonEncoder
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.encodeToJsonElement
import kotlinx.serialization.json.jsonObject

internal const val CURRENT_HEADER = "X-Skid-Current"
internal const val CURRENT_PROTOCOL = "current/4"
internal const val LIFECYCLE_HEADER = "Skidbladnir-Lifecycle-Protocol"
internal const val LIFECYCLE_PROTOCOL = "lifecycle/4"
internal const val LIFECYCLE_TARGET_HEADER = "Skidbladnir-Target"
internal const val LIFECYCLE_COLUMNS_HEADER = "Skidbladnir-Columns"
internal const val LIFECYCLE_ROWS_HEADER = "Skidbladnir-Rows"

private val lifecycleJson = Json
private val uuid = Regex("[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")
private val hostID = Regex("mh-[0-9a-f]{32}")
private val enrollmentID = Regex("d-[0-9a-f]{32}")
private val serverID = Regex("v1-[0-9a-f]{32}\\.[1-9][0-9]*\\.[1-9][0-9]*")
private val paneID = Regex("%[0-9]+")
private val processBirth = Regex("[1-9][0-9]*\\.[1-9][0-9]*")
private val digits = Regex("[0-9]+")

// The wire trims Unicode White_Space. The JVM includes four ASCII separators
// in Char.isWhitespace and excludes NEL.
private fun lifecycleSpace(ch: Char) = ch == '\u0085' || ch.isWhitespace() && ch !in '\u001C'..'\u001F'

private fun validLifecycleField(value: String) =
    value.isNotEmpty() && !lifecycleSpace(value.first()) && !lifecycleSpace(value.last())

@Serializable internal data class LifecycleOperationKey(val storeIncarnation: String, val id: String) {
    init {
        require(uuid.matches(storeIncarnation) && uuid.matches(id))
    }
    override fun toString() = "$storeIncarnation.$id"

    companion object {
        fun parse(text: String) = runCatching {
            LifecycleOperationKey(text.substringBefore('.', ""), text.substringAfter('.', ""))
        }.getOrNull()

        fun predecessor(host: MachineHandle, id: String): LifecycleOperationKey? {
            if (!uuid.matches(id) || !hostID.matches(host.encoded)) return null
            val digest = sha256(("skid workflow predecessor lifecycle namespace\u0000" + host.encoded).encodeToByteArray())
            val namespace = listOf(digest.substring(0, 8), digest.substring(8, 12), digest.substring(12, 16),
                digest.substring(16, 20), digest.substring(20, 32)).joinToString("-")
            return LifecycleOperationKey(namespace, id)
        }
    }
}

@Serializable internal data class LifecycleLiveAddress(val enrollment: String, val host: MachineHandle, val instance: String) {
    init { require(enrollmentID.matches(enrollment) && hostID.matches(host.encoded) && uuid.matches(instance)) }
}

@Serializable internal data class LifecycleSessionAddress(val enrollment: String, val host: MachineHandle, val sessionId: String) {
    init { require(enrollmentID.matches(enrollment) && hostID.matches(host.encoded) && uuid.matches(sessionId)) }
}

@Serializable internal data class LifecycleFamilyLink(val session: LifecycleSessionAddress, val revision: String) {
    init { require(revision.isNotBlank()) }
}

@Serializable internal data class LifecycleCurrentFamily(
    val parent: LifecycleFamilyLink? = null, val children: List<LifecycleFamilyLink> = emptyList(),
)

private val accountScope = Regex("[0-9a-f]{64}")

@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
internal sealed interface LifecycleAccount {
    val scope: String

    @Serializable data class SubscriberValue(val scope: String) {
        init { require(accountScope.matches(scope)) }
    }
    @Serializable data class OwnerHomeValue(val homeScope: String, val observed: ObservedSubscriber) {
        init { require(accountScope.matches(homeScope)) }
    }

    @Serializable @SerialName("subscriber")
    data class Subscriber(val value: SubscriberValue) : LifecycleAccount {
        override val scope get() = value.scope
    }
    @Serializable @SerialName("ownerHome")
    data class OwnerHome(val value: OwnerHomeValue) : LifecycleAccount {
        override val scope get() = value.homeScope
    }
}

@OptIn(ExperimentalSerializationApi::class)
@Serializable
@JsonClassDiscriminator("kind")
internal sealed interface ObservedSubscriber {
    @Serializable data object Empty
    @Serializable data class VerifiedValue(val scope: String, val tier: String) {
        init { require(accountScope.matches(scope) && validLifecycleField(tier)) }
    }

    @Serializable @SerialName("unverified") data class Unverified(val value: Empty) : ObservedSubscriber
    @Serializable @SerialName("verified") data class Verified(val value: VerifiedValue) : ObservedSubscriber
}

@Serializable(with = LifecycleBindingSerializer::class)
internal sealed interface LifecycleBinding {
    @Serializable data class Owned(val server: String, val session: String, val pane: String, val generation: String) : LifecycleBinding {
        init { require(nativeBinding(server, session, pane) && uuid.matches(generation)) }
    }
    @Serializable data class Imported(val server: String, val session: String, val pane: String, val birth: String) : LifecycleBinding {
        init { require(nativeBinding(server, session, pane) && processBirth.matches(birth)) }
    }
    @Serializable data class Managed(
        val conversation: String, @SerialName("account") val accountBinding: LifecycleAccount, val epoch: String,
    ) : LifecycleBinding {
        init { require(uuid.matches(conversation) && uuid.matches(epoch)) }
        val account: String get() = accountBinding.scope
    }
}

private fun nativeBinding(server: String, session: String, pane: String): Boolean =
    serverID.matches(server) && session.startsWith("$server.") && digits.matches(session.substring(server.length + 1)) && paneID.matches(pane)

@Serializable private data class LifecycleVariant(val kind: String, val value: JsonElement)

internal object LifecycleBindingSerializer : KSerializer<LifecycleBinding> {
    override val descriptor = LifecycleVariant.serializer().descriptor

    override fun serialize(encoder: Encoder, value: LifecycleBinding) {
        val variant = when (value) {
            is LifecycleBinding.Owned -> LifecycleVariant("owned", lifecycleJson.encodeToJsonElement(value))
            is LifecycleBinding.Imported -> LifecycleVariant("imported", lifecycleJson.encodeToJsonElement(value))
            is LifecycleBinding.Managed -> LifecycleVariant("managed", lifecycleJson.encodeToJsonElement(value))
        }
        (encoder as JsonEncoder).encodeJsonElement(lifecycleJson.encodeToJsonElement(variant))
    }

    override fun deserialize(decoder: Decoder): LifecycleBinding {
        val variant = lifecycleJson.decodeFromJsonElement<LifecycleVariant>((decoder as JsonDecoder).decodeJsonElement())
        return when (variant.kind) {
            "owned" -> lifecycleJson.decodeFromJsonElement<LifecycleBinding.Owned>(variant.value)
            "imported" -> lifecycleJson.decodeFromJsonElement<LifecycleBinding.Imported>(variant.value)
            "managed" -> lifecycleJson.decodeFromJsonElement<LifecycleBinding.Managed>(variant.value)
            else -> throw SerializationException("invalid lifecycle binding")
        }
    }
}

internal sealed interface LifecycleReference

@Serializable internal data class LifecycleLiveTarget(val address: LifecycleLiveAddress, val binding: LifecycleBinding) : LifecycleReference {
    fun matches(session: TmuxSession, pane: TerminalBinding): Boolean = when (val observed = binding) {
        is LifecycleBinding.Owned -> pane is TerminalBinding.Owned && observed.session == session.identityToken &&
            observed.pane == pane.paneId && observed.generation == pane.generation
        is LifecycleBinding.Imported -> pane is TerminalBinding.Imported && observed.session == session.identityToken &&
            observed.pane == pane.paneId && observed.birth == pane.rootPidStart
        is LifecycleBinding.Managed -> false
    }
}


internal fun LifecycleLiveTarget.lifecycleLifetime(): SessionLifetime = when (val native = binding) {
    is LifecycleBinding.Managed -> SessionLifetime(address.host, conversationId = native.conversation)
    is LifecycleBinding.Owned -> SessionLifetime(address.host, "$" + native.session.substringAfterLast('.'), native.session)
    is LifecycleBinding.Imported -> SessionLifetime(address.host, "$" + native.session.substringAfterLast('.'), native.session)
}

@Serializable internal data class LifecycleSavedAddress(val enrollment: String, val host: MachineHandle, val conversation: ReviewConversation) : LifecycleReference {
    init {
        val thread = conversation.thread
        val alternateUuid = thread.lowercase().removePrefix("urn:uuid:").removePrefix("{").removeSuffix("}").replace("-", "")
        require(enrollmentID.matches(enrollment) && hostID.matches(host.encoded) &&
            validLifecycleField(conversation.provider) && validLifecycleField(conversation.account) &&
            validLifecycleField(thread) && thread.toByteArray().size <= 256 && !thread.startsWith("-") &&
            thread.none(Char::isISOControl) && (uuid.matches(thread) || !Regex("[0-9a-f]{32}").matches(alternateUuid)))
    }
}

internal fun LifecycleReference.encodeLifecycleReference(): String {
    val variant = when (this) {
        is LifecycleLiveTarget -> LifecycleVariant("live", lifecycleJson.encodeToJsonElement(this))
        is LifecycleSavedAddress -> LifecycleVariant("saved", lifecycleJson.encodeToJsonElement(this))
    }
    val json = lifecycleJson.encodeToString(LifecycleVariant.serializer(), variant)
        .replace("\u2028", "\\u2028").replace("\u2029", "\\u2029")
    val bytes = try {
        json.encodeToByteArray(throwOnInvalidSequence = true)
    } catch (failure: CharacterCodingException) {
        throw IllegalArgumentException("invalid Unicode in lifecycle reference", failure)
    }
    return ("s2." + Base64.getUrlEncoder().withoutPadding().encodeToString(bytes)).also { require(it.length <= 4096) }
}

internal fun decodeLifecycleReference(encoded: String): LifecycleReference? = try {
    require(encoded.startsWith("s2.") && encoded.length <= 4096)
    val json = Base64.getUrlDecoder().decode(encoded.substring(3)).decodeToString(throwOnInvalidSequence = true)
    val variant = lifecycleJson.decodeFromString<LifecycleVariant>(json)
    val ref = when (variant.kind) {
        "live" -> lifecycleJson.decodeFromJsonElement<LifecycleLiveTarget>(variant.value)
        "saved" -> lifecycleJson.decodeFromJsonElement<LifecycleSavedAddress>(variant.value)
        else -> throw SerializationException("invalid lifecycle reference")
    }
    ref.takeIf { it.encodeLifecycleReference() == encoded }
} catch (_: IllegalArgumentException) {
    null
} catch (_: CharacterCodingException) {
    null
}

@Serializable internal data class LifecycleCurrentRevision(val epoch: String, val revision: ULong) {
    init { require(uuid.matches(epoch)) }
}

internal class LifecycleProtocolMismatch : IllegalArgumentException()

@Serializable internal data class HostIdentity(
    val protocol: String, val host: MachineHandle, val enrollment: String, val storeIncarnation: String,
) {
    init {
        if (protocol != LIFECYCLE_PROTOCOL) throw LifecycleProtocolMismatch()
        require(enrollmentID.matches(enrollment) && hostID.matches(host.encoded) && uuid.matches(storeIncarnation))
    }
}

@Serializable internal data class HostAdvertisement(
    private val protocol: String, private val host: MachineHandle, private val enrollment: String, private val storeIncarnation: String,
    val launchProfiles: Map<String, String> = emptyMap(),
) {
    @Transient val identity = HostIdentity(protocol, host, enrollment, storeIncarnation)
}

internal fun decodeHostAdvertisement(raw: String): HostAdvertisement {
    val body = productJson.parseToJsonElement(raw).jsonObject
    if (body["currentProtocol"] != JsonPrimitive(CURRENT_PROTOCOL)) throw LifecycleProtocolMismatch()
    return productJson.decodeFromJsonElement<HostAdvertisement>(body)
}

internal suspend fun GatewayClient.readHostAdvertisement(credential: MachineCredential): GatewayResult<HostAdvertisement> =
    call(credential, "GET", listOf("v2", "capabilities"), null, 200, { raw ->
        decodeHostAdvertisement(raw).also { require(it.identity.host == credential.machine.handle) }
    })

@Serializable internal data class RecoverySlot(val sessionId: String, val revision: Long) {
    init { require(uuid.matches(sessionId) && revision > 0) }
}
@Serializable internal data class RecoveryScope(val profile: String, val provider: String, val account: String) {
    init { require(validLifecycleField(profile) && validLifecycleField(provider) && accountScope.matches(account)) }
}
@Serializable internal enum class RecoverySurface {
    @SerialName("shell") Shell, @SerialName("chat") Chat, @SerialName("terminal") Terminal,
}
@Serializable internal enum class RecoveryReadiness {
    @SerialName("ready") Ready, @SerialName("choose") Choose, @SerialName("blocked") Blocked,
}
@OptIn(ExperimentalSerializationApi::class)
@Serializable @JsonClassDiscriminator("kind")
internal sealed interface RecoveryState {
    @Serializable data class Live(val target: LifecycleLiveTarget, val readiness: RecoveryReadiness, val surface: RecoverySurface, val reason: String? = null) {
        init { require(reason == null || readiness != RecoveryReadiness.Ready && validLifecycleField(reason) && !reason.hasDisplayUnsafeCodePoint()) }
    }
    @Serializable data class Op(val operation: LifecycleOperationKey)
    @Serializable data class Reason(val reason: String) { init { require(validLifecycleField(reason) && !reason.hasDisplayUnsafeCodePoint()) } }
    @Serializable data class Outcome(val operation: LifecycleOperationKey, val reason: String) { init { require(validLifecycleField(reason) && !reason.hasDisplayUnsafeCodePoint()) } }
    @Serializable @SerialName("open") data class Open(val value: Live) : RecoveryState
    @Serializable @SerialName("opening") data class Opening(val value: Op) : RecoveryState
    @Serializable @SerialName("choose") data class Choose(val value: Reason) : RecoveryState
    @Serializable @SerialName("blocked") data class Blocked(val value: Reason) : RecoveryState
    @Serializable @SerialName("unverified") data class Unverified(val value: Outcome) : RecoveryState
}

@Serializable internal data class RecoveryCandidate(val thread: String, val nativeThread: String, val evidence: String) {
    init { require(uuid.matches(thread) && uuid.matches(nativeThread) && evidence in setOf("codex_title", "claude_registry", "owner_choice")) }
}

@Serializable internal data class LifecycleCurrentRow(
    val slot: RecoverySlot, val state: RecoveryState, val scope: RecoveryScope? = null,
    @SerialName("observed_at") @Serializable(with = InstantSerializer::class) val observedAt: Instant,
    @Serializable(with = InstantSerializer::class) val statusObservedAt: Instant? = null,
    val name: String, val display: TmuxSession? = null, val group: String? = null, val workspace: String? = null,
    val parent: LifecycleLiveTarget? = null, val parentRevision: String? = null, val parentUnresolved: Boolean = false,
    val family: LifecycleCurrentFamily? = null, val detached: Boolean = false, val candidate: RecoveryCandidate? = null,
) {
    init {
        if (candidate != null) require(when (candidate.evidence) {
            "codex_title" -> scope?.provider == "Codex"
            "claude_registry" -> scope?.provider == "Claude"
            else -> scope?.provider in setOf("Codex", "Claude")
        })
        val live = (state as? RecoveryState.Open)?.value?.target
        require(statusObservedAt == null || live != null && display?.terminalStatus != null)
        require(!detached || live?.binding is LifecycleBinding.Owned)
        require(live != null || display == null && parent == null && parentRevision == null && !parentUnresolved && family == null)
        require(parentRevision == null || parentRevision.isNotBlank())
        require(parent == null || parentRevision != null && parent.address != live?.address)
        require(!parentUnresolved || parentRevision == null)
        if (family != null) {
            val own = requireNotNull(live).address.let { LifecycleSessionAddress(it.enrollment, it.host, slot.sessionId) }
            require(family.parent?.session != own && family.children.none { it.session == own })
        }
    }
}

@Serializable internal data class LifecycleCurrentPage(
    val epoch: String,
    val revision: ULong,
    @SerialName("observed_at") @Serializable(with = InstantSerializer::class) val observedAt: Instant,
    @SerialName("expires_at") @Serializable(with = InstantSerializer::class) val expiresAt: Instant,
    val rows: List<LifecycleCurrentRow>,
    val next: String? = null,
    val authority: HostIdentity? = null,
    val currentProtocol: String? = null,
    val profiles: List<ProfileChoice> = emptyList(),
) {
    val version get() = LifecycleCurrentRevision(epoch, revision)
    init { require(uuid.matches(epoch) && rows.size <= 128 && !expiresAt.isBefore(observedAt)) }
}
