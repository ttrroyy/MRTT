package com.mrtt.client.ui

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mrtt.client.DownloadState
import com.mrtt.client.GeoDatabases
import androidx.lifecycle.compose.collectAsStateWithLifecycle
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
    var checked by remember { mutableStateOf(sources.associate { it.id to databases.lastChecked(it) }) }
    var selected by remember { mutableStateOf<GeoSource?>(null) }
    var adding by remember { mutableStateOf(false) }
    var removing by remember { mutableStateOf(false) }
    val downloads by DownloadTasks.entries.collectAsStateWithLifecycle()
    val download = downloads[DownloadTasks.GEO]
    val busy = removing || download?.state is DownloadState.Downloading || download?.state == DownloadState.Cancelling
    LaunchedEffect(download?.state is DownloadState.Finished) {
        sources = databases.sources()
        checked = sources.associate { it.id to databases.lastChecked(it) }
    }
    var message by remember { mutableStateOf("") }

    fun perform(block: suspend () -> Unit) {
        if (busy) return
        removing = true
        message = ""
        scope.launch {
            try { block(); sources = databases.sources().toList() }
            catch (e: CancellationException) { throw e }
            catch (e: Exception) { message = e.message ?: "Не удалось обновить геобазу" }
            finally { removing = false }
        }
    }

    MrttDialog(onDismissRequest = onClose, title = {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text("Базы GeoIP и GeoSite", Modifier.weight(1f))
            IconButton(onClick = onClose) { Icon(Icons.Filled.Close, "Закрыть окно") }
        }
    }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
            when (val state = download?.state) {
                is DownloadState.Downloading -> DownloadProgress(download.title, state.progress) {
                    DownloadTasks.stop(DownloadTasks.GEO)
                }
                is DownloadState.Error -> Text(state.message, color = MaterialTheme.colorScheme.error)
                DownloadState.Cancelling -> Text("Отмена загрузки…", style = MaterialTheme.typography.bodySmall)
                DownloadState.Cancelled -> Text("Загрузка отменена", style = MaterialTheme.typography.bodySmall)
                else -> Unit
            }
            for (source in sources) {
                val installed = databases.installed(source)
                key(source.id) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text("${source.name} · ${source.kind.label}")
                            if (installed && checked.getOrDefault(source.id, 0L) > 0) {
                                Text("Проверена", style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                            }
                            TextButton(enabled = installed && !busy, onClick = { selected = source }) {
                                Text(if (installed) "Категории" else "Не установлена")
                            }
                        }
                        TextButton(enabled = !busy, onClick = {
                            DownloadTasks.start(DownloadTasks.GEO, source.name) { progress ->
                                databases.update(source, progress)
                                null
                            }
                        }) {
                            Text(if (installed) "Проверить" else "Установить")
                        }
                        if (!source.builtIn) IconButton(enabled = !busy, onClick = { perform { databases.remove(source) } }) {
                            Icon(Icons.Filled.DeleteOutline, "Удалить ${source.name}")
                        }
                    }
                }
            }
        }
    }, confirmButton = { Button(enabled = !busy, onClick = { adding = true }) { Text("Добавить") } })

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
                    val sourceName = name
                    val sourceKind = kind
                    val sourceLink = link
                    DownloadTasks.start(DownloadTasks.GEO, sourceName) { progress ->
                        databases.add(sourceName, sourceKind, sourceLink, progress)
                        null
                    }
                    adding = false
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
    if (suggestions.isEmpty()) return
    key(prefix) {
        val state = rememberLazyListState()
        val rowHeight = 48.dp
        val track = MaterialTheme.colorScheme.outlineVariant
        val thumb = MaterialTheme.colorScheme.outline
        val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
        LazyColumn(
            state = state,
            contentPadding = PaddingValues(end = 14.dp),
            modifier = Modifier.fillMaxWidth().heightIn(max = rowHeight * 4).drawBehind {
                val contentHeight = rowHeight.toPx() * suggestions.size
                val viewport = size.height
                if (contentHeight <= viewport) return@drawBehind
                val position = state.firstVisibleItemIndex * rowHeight.toPx() + state.firstVisibleItemScrollOffset
                val inset = 3.dp.toPx()
                val trackHeight = (viewport - 2 * inset).coerceAtLeast(0f)
                val thumbHeight = (trackHeight * viewport / contentHeight).coerceIn(minOf(18.dp.toPx(), trackHeight), trackHeight)
                val top = inset + (trackHeight - thumbHeight) * (position / (contentHeight - viewport)).coerceIn(0f, 1f)
                val x = if (rtl) inset else size.width - inset
                drawLine(track, Offset(x, inset), Offset(x, inset + trackHeight), 2.dp.toPx(), StrokeCap.Round)
                drawLine(thumb, Offset(x, top), Offset(x, top + thumbHeight), 3.dp.toPx(), StrokeCap.Round)
            },
        ) {
            items(suggestions, key = { it }) { selector ->
                TextButton(onClick = { onSelect(selector) }, modifier = Modifier.height(rowHeight)) {
                    Text(selector, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}
