package com.mrtt.client.ui

import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mrtt.client.GeoDatabases
import com.mrtt.client.GeoKind
import com.mrtt.client.GeoSource
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun GeoDatabaseDialog(onClose: () -> Unit) {
    val context = LocalContext.current
    val databases = remember(context) { GeoDatabases(context) }
    val scope = rememberCoroutineScope()
    var sources by remember { mutableStateOf(databases.sources()) }
    var selected by remember { mutableStateOf<GeoSource?>(null) }
    var adding by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf("") }

    fun perform(block: suspend () -> Unit) {
        if (busy) return
        busy = true
        message = ""
        scope.launch {
            try { block(); sources = databases.sources().toList() }
            catch (e: CancellationException) { throw e }
            catch (e: Exception) { message = e.message ?: "Не удалось обновить геобазу" }
            finally { busy = false }
        }
    }

    MrttDialog(onDismissRequest = { if (!busy) onClose() }, title = { Text("Базы GeoIP и GeoSite") }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
            for (source in sources) {
                val installed = databases.installed(source)
                key(source.id) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text("${source.name} · ${source.kind.label}")
                            TextButton(enabled = installed && !busy, onClick = { selected = source }) {
                                Text(if (installed) "Категории" else "Не установлена")
                            }
                        }
                        TextButton(enabled = !busy, onClick = { perform { databases.update(source) } }) {
                            Text(if (installed) "Обновить" else "Установить")
                        }
                        if (!source.builtIn) IconButton(enabled = !busy, onClick = { perform { databases.remove(source) } }) {
                            Icon(Icons.Filled.DeleteOutline, "Удалить ${source.name}")
                        }
                    }
                }
            }
        }
    }, confirmButton = { Button(enabled = !busy, onClick = { adding = true }) { Text("Добавить") } },
        dismissButton = { TextButton(enabled = !busy, onClick = onClose) { Text("Закрыть") } })

    selected?.let { source ->
        val tags by produceState<List<String>>(emptyList(), source) {
            value = withContext(Dispatchers.IO) { databases.tags(source).sorted() }
        }
        MrttDialog(onDismissRequest = { selected = null }, title = { Text("${source.name} · ${source.kind.label}") },
            text = { Text(tags.joinToString("\n")) },
            confirmButton = { TextButton(onClick = { selected = null }) { Text("Готово") } })
    }

    if (adding) {
        var name by remember { mutableStateOf("") }
        var link by remember { mutableStateOf("") }
        var kind by remember { mutableStateOf(GeoKind.IP) }
        MrttDialog(onDismissRequest = { if (!busy) adding = false }, title = { Text("Новая геобаза") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(name, { name = it.take(80) }, label = { Text("Название") }, singleLine = true)
                    OutlinedTextField(link, { link = it.take(2048) }, label = { Text("Ссылка на .dat в GitHub") }, singleLine = true)
                    MrttChoice("Тип", kind.name, GeoKind.entries.map { it.name to it.label }) { kind = GeoKind.valueOf(it) }
                    if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
                }
            }, confirmButton = {
                Button(enabled = !busy && name.isNotBlank() && link.isNotBlank(), onClick = {
                    perform { databases.add(name, kind, link); adding = false }
                }) { Text("Установить") }
            }, dismissButton = { TextButton(enabled = !busy, onClick = { adding = false }) { Text("Отмена") } })
    }
}

@Composable
internal fun GeoRuleSuggestions(input: String, onSelect: (String) -> Unit) {
    val prefix = input.trim().lowercase()
    if (prefix.isEmpty() || !prefix.startsWith("geo")) return
    val context = LocalContext.current
    val suggestions by produceState<List<String>>(emptyList(), prefix, context) {
        value = withContext(Dispatchers.IO) { GeoDatabases(context).suggestions(prefix) }
    }
    for (selector in suggestions) {
        TextButton(onClick = { onSelect(selector) }) { Text(selector) }
    }
}
