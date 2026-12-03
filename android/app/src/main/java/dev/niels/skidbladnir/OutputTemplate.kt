package dev.niels.skidbladnir

import androidx.compose.ui.text.TextRange
import androidx.compose.ui.text.input.TextFieldValue
import java.io.IOException

internal fun SessionDrafts.useOutputTemplate(t: ReviewTemplate) {
    if (mainOnPhone || composerPage?.editor == null) throw ReviewCallFailure(null, "Main draft unavailable")
    val draft = main.value.text
    val trimmed = draft.trimEnd(Char::isPromptSpace)
    val start = trimmed.length - t.text.length
    if (t.text.isEmpty() || trimmed.endsWith(t.text) && (start == 0 || trimmed[start - 1].isPromptSpace())) return
    val next = draft + (if (draft.isNotEmpty() && !draft.last().isPromptSpace()) " " else "") + t.text
    val saved = main.saved()
    val composition = main.composition
    try {
        editMain(TextFieldValue(next, TextRange(next.length)))
    } catch (e: IOException) {
        main.restore(saved, composition)
        throw e
    }
}
