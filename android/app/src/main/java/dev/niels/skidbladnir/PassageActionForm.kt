package dev.niels.skidbladnir

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.Saver
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.input.KeyboardType
import kotlinx.serialization.Serializable
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.*

@Serializable internal data class ReviewAvailableAction(
    val operation: String,
    val target: String? = null,
    val choices: List<String> = emptyList(),
    val reason: String? = null,
    val label: String? = null,
    val scope: String? = null,
    val current: String? = null,
    val forms: List<ReviewActionForm> = emptyList(),
) {
    val isMcpCallback: Boolean get() = operation == "claude.mcp.oauth.complete" || operation == "codex.mcp.oauth.complete"
    val title: String get() = if (operation == "session.interrupt") "Interrupt current turn" else label ?: operation
    val supported: Boolean get() = forms.isNotEmpty() && forms.all { form ->
        form.fields.all { it.kind in listOf("text", "choice", "integer", "boolean", "json") }
    }
}

@Serializable internal data class ReviewActionForm(
    val label: String? = null,
    val requireAny: Boolean = false,
    val fields: List<ReviewActionField> = emptyList(),
)

@Serializable internal data class ReviewActionField(
    val key: String,
    val label: String,
    val kind: String,
    val required: Boolean = false,
    val choices: List<String> = emptyList(),
    val min: Long? = null,
    val mustBeTrue: Boolean = false,
    val nullable: Boolean = false,
    val dependsOn: String? = null,
    val choicesBy: Map<String, List<String>> = emptyMap(),
    val default: JsonPrimitive? = null,
    val description: String? = null,
    val choiceLabels: Map<String, String> = emptyMap(),
)

@Serializable private data class SavedActionForm(
    val variant: Int, val values: Map<String, String>, val cleared: Map<String, Boolean>,
)

internal class ActionFormState private constructor(private val offer: ReviewAvailableAction, saved: SavedActionForm) {
    constructor(offer: ReviewAvailableAction, initial: Map<String, String> = emptyMap()) : this(offer, SavedActionForm(0, initial, emptyMap()))

    var variant by mutableIntStateOf(saved.variant)
        private set
    private val values = mutableStateMapOf<String, String>().apply { putAll(saved.values) }
    private val cleared = mutableStateMapOf<String, Boolean>().apply { putAll(saved.cleared) }
    var promptError by mutableStateOf<String?>(null)
        private set
    val form: ReviewActionForm get() = offer.forms[variant]

    companion object {
        fun saver(offer: ReviewAvailableAction) = Saver<ActionFormState, String>(
            save = { if (offer.isMcpCallback) null else productJson.encodeToString(SavedActionForm.serializer(),
                SavedActionForm(it.variant, it.values.toMap(), it.cleared.toMap())) },
            restore = { ActionFormState(offer, productJson.decodeFromString(SavedActionForm.serializer(), it)) },
        )
    }

    fun chooseVariant(index: Int) {
        if (index == variant) return
        values.clear()
        cleared.clear()
        variant = index
    }

    fun choices(field: ReviewActionField): List<String> = when (field.kind) {
        "boolean" -> listOf("true", "false")
        else -> field.dependsOn?.let { key -> values[key]?.let { field.choicesBy[it].orEmpty() } } ?: field.choices
    }

    fun value(field: ReviewActionField) = values[field.key].orEmpty()

    fun argumentsContain(field: ReviewActionField) = field.key in values

    fun setValue(field: ReviewActionField, value: String) {
        if (offer.operation == "queue.edit" && field.key == "text") {
            promptError = promptEditProblem(value) { value(field) }
            if (promptError != null) return
        } else if (value.encodeToByteArray().size > REVIEW_PAYLOAD_BYTES) return
        if (value.isEmpty() && !(offer.operation.isEmpty() && field.kind == "text")) values.remove(field.key) else values[field.key] = value
        cleared.remove(field.key)
        for (dependent in form.fields) {
            if (dependent.dependsOn == field.key && values[dependent.key] !in choices(dependent)) {
                values.remove(dependent.key)
            }
        }
    }

    fun isCleared(field: ReviewActionField) = cleared[field.key] == true

    fun clear(field: ReviewActionField, clear: Boolean) {
        values.remove(field.key)
        if (clear) cleared[field.key] = true else cleared.remove(field.key)
    }

    fun arguments(attachmentOnly: Boolean = false): JsonObject? {
        val args = mutableMapOf<String, JsonElement>()
        for (field in form.fields) {
            val value = value(field)
            if (field.nullable && isCleared(field)) {
                args[field.key] = JsonNull
                continue
            }
            val prompt = offer.operation == "queue.edit" && field.key == "text"
            if (prompt && promptProblem(value) != null) return null
            val blank = when {
                prompt -> value.all(Char::isPromptSpace)
                offer.operation.isEmpty() && field.kind == "text" && !field.required -> field.key !in values
                else -> value.isBlank()
            }
            if (blank && prompt && attachmentOnly) {
                args[field.key] = JsonPrimitive(value)
                continue
            }
            if (blank) {
                if (field.required || field.mustBeTrue) return null
                continue
            }
            args[field.key] = when (field.kind) {
                "text" -> JsonPrimitive(value)
                "choice" -> if (value in choices(field)) JsonPrimitive(value) else return null
                "integer" -> {
                    val n = value.trim().toLongOrNull() ?: return null
                    if (field.min != null && n < field.min) return null
                    JsonPrimitive(n)
                }
                "boolean" -> when {
                    value == "true" -> JsonPrimitive(true)
                    value == "false" && !field.mustBeTrue -> JsonPrimitive(false)
                    else -> return null
                }
                "json" -> try {
                    productJson.parseToJsonElement(value).also { if (!validJsonValue(it)) return null }
                } catch (_: SerializationException) {
                    return null
                }
                else -> return null
            }
        }
        return if (form.requireAny && args.isEmpty()) null else JsonObject(args)
    }
}

// The kotlinx tree parser also accepts unquoted literals. An attachment value
// must round-trip as standard JSON across the gateway and the provider.
private val jsonNumber = Regex("-?(0|[1-9][0-9]*)(\\.[0-9]+)?([eE][+-]?[0-9]+)?")
private fun validJsonValue(value: JsonElement): Boolean {
    val pending = ArrayDeque<JsonElement>()
    pending.add(value)
    while (pending.isNotEmpty()) {
        when (val item = pending.removeLast()) {
            is JsonObject -> pending.addAll(item.values)
            is JsonArray -> pending.addAll(item)
            is JsonPrimitive -> if (!item.isString && item != JsonNull &&
                item.content != "true" && item.content != "false" && !jsonNumber.matches(item.content)) return false
        }
    }
    return true
}

@Composable
internal fun PassageActionForm(offer: ReviewAvailableAction, state: ActionFormState) {
    Text(listOfNotNull(offer.title, offer.target).joinToString(" · "), color = Gold)
    offer.scope?.let { Text(it) }
    if (offer.isMcpCallback) {
        val url = offer.current?.takeIf { link ->
            val uri = android.net.Uri.parse(link)
            uri.scheme in setOf("http", "https") && !uri.host.isNullOrBlank()
        }
        if (url != null) {
            val browser = androidx.compose.ui.platform.LocalUriHandler.current
            var unavailable by remember(url) { mutableStateOf(false) }
            TextButton(onClick = {
                try { browser.openUri(url) } catch (_: IllegalArgumentException) { unavailable = true }
            }) { Text("Open sign-in page") }
            if (unavailable) androidx.compose.foundation.text.selection.SelectionContainer { Text(url) }
        }
    } else offer.current?.takeIf(String::isNotEmpty)?.let { Text("Current · $it") }
    if (offer.forms.size > 1) {
        val labels = offer.forms.mapIndexed { i, form -> form.label ?: "Option ${i + 1}" }
        ActionChoices("Form", labels, labels[state.variant]) { state.chooseVariant(labels.indexOf(it)) }
    }
    for (field in state.form.fields) {
        key(field.key) {
            val value = state.value(field)
            when {
                field.mustBeTrue -> Row {
                    Checkbox(checked = value == "true", onCheckedChange = { state.setValue(field, it.toString()) })
                    Text(field.label)
                }
                field.kind == "choice" || field.kind == "boolean" -> {
                    val choices = state.choices(field)
                    val label = if (offer.operation.isEmpty() && field.required) "${field.label} (required)" else field.label
                    ActionChoices(label, listOf("") + choices, value, enabled = !state.isCleared(field), titles = field.choiceLabels) {
                        state.setValue(field, it)
                    }
                }
                else -> {
                    val supporting = when {
                        field.key == "text" && state.promptError != null -> state.promptError
                        field.kind == "integer" && field.min != null -> "Whole number ≥ ${field.min}"
                        field.kind == "json" -> "JSON value"
                        field.required -> "Required"
                        else -> null
                    }
                    OutlinedTextField(value, { state.setValue(field, it) }, Modifier.fillMaxWidth(),
                        enabled = !state.isCleared(field),
                        label = { Text(field.label) },
                        supportingText = supporting?.let { hint -> { Text(hint) } },
                        singleLine = field.kind == "integer",
                        maxLines = if (offer.operation == "queue.edit") 8 else Int.MAX_VALUE,
                        visualTransformation = if (offer.isMcpCallback) androidx.compose.ui.text.input.PasswordVisualTransformation()
                            else androidx.compose.ui.text.input.VisualTransformation.None,
                        keyboardOptions = if (offer.isMcpCallback) KeyboardOptions(keyboardType = KeyboardType.Password)
                            else if (field.kind == "integer") KeyboardOptions(keyboardType = KeyboardType.Number)
                            else KeyboardOptions.Default)
                    if (offer.operation.isEmpty() && field.kind == "text" && !field.required && state.argumentsContain(field)) {
                        TextButton(onClick = { state.clear(field, false) }) { Text("Omit ${field.label}") }
                    }
                }
            }
            field.description?.let { Text(it, style = MaterialTheme.typography.bodySmall) }
            if (field.nullable) Row {
                Checkbox(checked = state.isCleared(field), onCheckedChange = { state.clear(field, it) })
                Text("Clear ${field.label}")
            }
        }
    }
}

@Composable
internal fun ActionChoices(
    label: String, choices: List<String>, selected: String, enabled: Boolean = true, titles: Map<String, String> = emptyMap(), select: (String) -> Unit,
) {
    var open by remember { mutableStateOf(false) }
    val unset = "Unspecified"
    Box {
        OutlinedButton(onClick = { open = true }, enabled = enabled && choices.any(String::isNotEmpty)) {
            Text("$label · ${titles[selected] ?: selected.ifEmpty { unset }}")
        }
        DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            for (choice in choices) {
                DropdownMenuItem(text = { Text(titles[choice] ?: choice.ifEmpty { unset }) }, onClick = {
                    open = false
                    select(choice)
                })
            }
        }
    }
}
