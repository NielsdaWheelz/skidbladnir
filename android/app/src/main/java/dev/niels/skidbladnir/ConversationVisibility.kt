package dev.niels.skidbladnir

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Modifier
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.UUID
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put

@Serializable
internal data class ConversationVisibility(
    val state: String,
    val snoozedUntil: String? = null,
) {
    val label: String get() {
        if (state != "snoozed" || snoozedUntil == null) return state.replaceFirstChar(Char::uppercase)
        val wake = runCatching { Instant.parse(snoozedUntil).atZone(ZoneId.systemDefault()) }.getOrNull()
        return if (wake == null) "Snoozed" else "Snoozed until " + wake.format(DateTimeFormatter.ofPattern("EEE d MMM HH:mm"))
    }
}

@Serializable
private data class VisibilityReceipt(val id: String, val thread: String, val state: String, val reason: String? = null, val lifecycle: ConversationVisibility)

@Composable
internal fun ConversationVisibilityButton(
    gateway: ReviewGateway, machine: MachineHandle, thread: String,
    initial: ConversationVisibility, enabled: Boolean = true, onChanged: () -> Unit = {},
) {
    var opened by rememberSaveable(machine.encoded, thread) { mutableStateOf(false) }
    var id by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var pending by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var wake by rememberSaveable(machine.encoded, thread) { mutableStateOf("") }
    var selected by remember(thread) { mutableStateOf(initial) }
    var busy by remember(thread) { mutableStateOf(false) }
    var custom by remember(thread) { mutableStateOf(false) }
    var entry by rememberSaveable(thread) { mutableStateOf("") }
    var notice by remember(thread) { mutableStateOf("") }
    val scope=rememberCoroutineScope()
    val path= listOf("v1","app-conversations",thread,"lifecycle")
    fun check(op: String = "", at: String = "", observe: Boolean = false) {
        if (busy) return
        if (op.isNotEmpty()) {id=UUID.randomUUID().toString();pending=op;wake=at}
        busy=true
        scope.launch {
            try {
                if (id.isEmpty()) {
                    selected=gateway.read(machine,"GET",path)
                    notice=""
                } else {
                    val body=if(observe) null else buildJsonObject {
                        put("operation",pending);if(wake.isNotEmpty()) put("until",wake)
                    }
                    val receipt=gateway.read<VisibilityReceipt>(machine,if(observe) "GET" else "PUT",path+id,body)
                    if(receipt.id!=id || receipt.thread!=thread || receipt.state !in setOf("applied","refused")) {
                        throw ReviewCallFailure(null,"Conversation changed")
                    }
                    selected=receipt.lifecycle
                    notice=receipt.reason.orEmpty()
                    id="";pending="";wake=""
                }
            } catch(e: CancellationException) {throw e}
              catch(e: Exception) {notice=if(id.isEmpty()) "Could not read visibility." else "Change unconfirmed. Check the saved action."}
            finally {busy=false}
        }
    }
    TextButton(enabled=enabled,onClick={opened=true;check(observe=true)}) {Text("Visibility")}
    if (!opened) return
    fun close() {opened=false; custom=false; onChanged()}
    AlertDialog(onDismissRequest=::close, title={Text("Conversation visibility")},confirmButton={
        TextButton(onClick=::close){Text("Done")}
    }, text={
        Column(Modifier.verticalScroll(rememberScrollState())) {
            Text(selected.label)
            if (notice.isNotBlank()) Text(notice)
            when {
                busy->Text("Checking…")
                id.isNotEmpty()->TextButton(onClick={check(observe=true)}){Text("Check saved action")}
                selected.state=="settled"->TextButton(onClick={check("unsettle")}){Text("Return to active")}
                else -> {
                    TextButton(onClick={check("settle")}){Text("Settle when idle")}
                    if (selected.snoozedUntil!=null) TextButton(onClick={check("unsnooze")}){Text("Wake now")}
                    TextButton(onClick={check("snooze",Instant.now().plusSeconds(3600).toString())}) {Text("Snooze for an hour")}
                    TextButton(onClick={
                        val zone=ZoneId.systemDefault()
                        check("snooze",java.time.LocalDate.now(zone).plusDays(1).atTime(9,0).atZone(zone).toInstant().toString())
                    }){Text("Snooze until tomorrow at 9")}
                    TextButton(onClick={custom=!custom}) {Text("Choose wake time")}
                    if (custom) {
                        OutlinedTextField(entry,{entry=it},Modifier.fillMaxWidth(),label={Text("Local date and time")},placeholder={Text("yyyy-mm-dd hh:mm")},singleLine=true)
                        TextButton(onClick={
                            val parsed=runCatching { LocalDateTime.parse(entry,DateTimeFormatter.ofPattern("uuuu-MM-dd HH:mm")
                                .withResolverStyle(java.time.format.ResolverStyle.STRICT)).atZone(ZoneId.systemDefault()).toInstant() }.getOrNull()
                            if(parsed!=null&&parsed>Instant.now()) {custom=false;check("snooze",parsed.toString())}
                            else notice="Enter a future local date and time."
                        }){Text("Snooze")}
                    }
                }
            }
        }
    })
}
