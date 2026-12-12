// SPDX-License-Identifier: GPL-3.0-only
package com.mrtt.client.ui

import android.content.Context
import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Bolt
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.unit.dp
import com.mrtt.client.ManagedServer
import com.mrtt.client.PeerAddress
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch

@Composable
internal fun ServerOutboundsSection(server: ManagedServer, servers: List<ManagedServer>) {
    val context = LocalContext.current
    val preferences = remember(context) { context.getSharedPreferences("outbound_checks", Context.MODE_PRIVATE) }
    val probeKey = "url:${server.id}"
    val scope = rememberCoroutineScope()
    var state by remember(server.id) { mutableStateOf<ExitState?>(null) }
    var url by remember(server.id) { mutableStateOf(preferences.getString(probeKey, null) ?: DEFAULT_OUTBOUND_PROBE) }
    var message by remember(server.id) { mutableStateOf("") }
    var editingUrl by remember(server.id) { mutableStateOf(false) }
    var addingLink by remember(server.id) { mutableStateOf(false) }
    var registerWarp by remember(server.id) { mutableStateOf(false) }
    var removing by remember(server.id) { mutableStateOf<ServerExit?>(null) }
    var changing by remember(server.id) { mutableStateOf(false) }
    val results = remember(server.id) { mutableStateMapOf<String, String>() }
    val checking = remember(server.id) { mutableStateMapOf<String, Boolean>() }
    val exits = state?.exits.orEmpty().filter { it.kind.isNotEmpty() }
    val canChange = state?.supportsOutbounds == true && !changing && checking.isEmpty()
    val warp = exits.firstOrNull { it.kind == "warp" }

    fun change(action: suspend () -> Unit = {}) {
        if (changing) return
        changing = true
        message = ""
        scope.launch {
            try {
                action()
                state = loadExits(context, server, emptyList())
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                message = e.message ?: "Не удалось обновить исходящие"
            } finally {
                changing = false
            }
        }
    }

    fun ping(targets: List<ServerExit>) {
        if (checking.isNotEmpty()) return
        val testUrl = url
        targets.forEach { checking[it.id] = true }
        scope.launch {
            try {
                for (exit in targets) {
                    try {
                        val ms = pingOutbound(context, server, exit, testUrl)
                        if (testUrl == url) results[exit.id] = "$ms мс"
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        if (testUrl == url) results[exit.id] = "Нет ответа"
                    } finally {
                        checking.remove(exit.id)
                    }
                }
            } finally {
                checking.clear()
            }
        }
    }

    LaunchedEffect(server.id) { change() }
    ServerProxySection(server) {
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Исходящие", Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                IconButton(enabled = canChange && exits.isNotEmpty(), onClick = { ping(exits) }) {
                    Icon(Icons.Filled.Bolt, "Проверить все исходящие")
                }
                IconButton(onClick = { editingUrl = true }) { Icon(Icons.Filled.Settings, "Адрес проверки") }
            }
            if (changing || checking.isNotEmpty()) LinearProgressIndicator(Modifier.fillMaxWidth())
            if (state?.supportsOutbounds == false) {
                Text("Обновите MRTT на VPS, чтобы добавлять исходящие.", color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            exits.forEach { exit ->
                key(exit.id) {
                    HorizontalDivider()
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(exit.name, style = MaterialTheme.typography.bodyLarge)
                            Text(
                                when {
                                    checking[exit.id] == true -> "Проверяем…"
                                    results[exit.id] != null -> results.getValue(exit.id)
                                    else -> exit.host
                                },
                                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                            )
                        }
                        IconButton(enabled = !changing && checking.isEmpty(), onClick = { ping(listOf(exit)) }) {
                            Icon(Icons.Filled.Bolt, "Проверить ${exit.name}")
                        }
                        IconButton(enabled = canChange, onClick = { removing = exit }) {
                            Icon(Icons.Filled.DeleteOutline, "Удалить ${exit.name}")
                        }
                    }
                }
            }
            OutlinedButton(enabled = canChange, onClick = { addingLink = true }, modifier = Modifier.fillMaxWidth()) {
                Text("Добавить VLESS, Hysteria 2 или MRTT")
            }
            TextButton(enabled = canChange, onClick = { registerWarp = true }) {
                Text(if (warp == null) "Установить WARP MASQUE" else "Перерегистрировать WARP MASQUE")
            }
            if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
            if (state == null && !changing) TextButton(onClick = { change() }) { Text("Повторить") }
        }
    }
    if (addingLink) {
        var link by remember { mutableStateOf("") }
        MrttDialog(onDismissRequest = { addingLink = false }, title = { Text("Исходящее по ссылке") }, text = {
            OutlinedTextField(link, { link = it.take(16_384) }, Modifier.fillMaxWidth(),
                label = { Text("Ссылка") }, singleLine = true, visualTransformation = PasswordVisualTransformation())
        }, confirmButton = {
            Button(enabled = link.isNotBlank(), onClick = {
                val value = link.trim()
                addingLink = false
                change {
                    if (value.startsWith("mrtt://", true)) addMrttOutbound(context, server, value)
                    else installXrayOutbound(context, server, parseXrayOutbound(value), url)
                }
            }) { Text("Добавить") }
        }, dismissButton = { TextButton(onClick = { addingLink = false }) { Text("Отмена") } })
    }
    if (registerWarp) {
        MrttDialog(onDismissRequest = { registerWarp = false },
            title = { Text(if (warp == null) "Установить WARP MASQUE?" else "Перерегистрировать WARP MASQUE?") },
            text = { Text("MRTT зарегистрирует новое устройство в Cloudflare и проверит через него выход в интернет.") },
            confirmButton = { Button(onClick = {
                registerWarp = false
                change {
                    installXrayOutbound(context, server, null, "https://www.cloudflare.com/cdn-cgi/trace")
                    warp?.let { results.remove(it.id) }
                }
            }) { Text("Зарегистрировать") } },
            dismissButton = { TextButton(onClick = { registerWarp = false }) { Text("Отмена") } })
    }
    removing?.let { exit ->
        MrttDialog(onDismissRequest = { removing = null }, title = { Text("Удалить ${exit.name}?") },
            text = { Text("Исходящее будет удалено с VPS. Его правила переключатся на «Выход подключения».") },
            confirmButton = { Button(onClick = {
                removing = null
                change {
                    if (exit.isManagedCascade) {
                        val target = servers.firstOrNull { PeerAddress.host(it.ip).equals(exit.host, true) }
                            ?: error("Выходного VPS больше нет в списке серверов")
                        removeExit(context, server, target, exit)
                    } else {
                        if (exit.kind == "warp") removeRemoteWarpUses(context, server, servers, exit)
                        removeOutbound(context, server, exit)
                    }
                    results.remove(exit.id)
                }
            }) { Text("Удалить") } },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("Отмена") } })
    }
    if (editingUrl) {
        var draft by remember { mutableStateOf(url) }
        val value = outboundProbeUrl(draft)
        MrttDialog(onDismissRequest = { editingUrl = false }, title = { Text("Адрес проверки исходящих") }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(draft, { draft = it.take(2048) }, Modifier.fillMaxWidth(),
                    label = { Text("URL") }, singleLine = true, isError = draft.isNotBlank() && value == null)
                TextButton(onClick = { draft = DEFAULT_OUTBOUND_PROBE }) { Text("По умолчанию") }
            }
        }, confirmButton = { Button(enabled = value != null, onClick = {
            value?.let {
                preferences.edit().putString(probeKey, it).apply()
                url = it
                results.clear()
            }
            editingUrl = false
        }) { Text("Сохранить") } }, dismissButton = { TextButton(onClick = { editingUrl = false }) { Text("Отмена") } })
    }
}

private suspend fun removeRemoteWarpUses(context: Context, target: ManagedServer, servers: List<ManagedServer>, warp: ServerExit) {
    val host = PeerAddress.host(target.ip).removeSurrounding("[", "]")
    val uses = servers.filter { it.id != target.id && it.adminApiToken.isNotBlank() }.flatMap { other ->
        loadExits(context, other, emptyList()).exits
            .filter { it.kind == "remote-warp" && it.remoteId == warp.id && it.host.equals(host, true) }
            .map { other to it }
    }
    for ((other, exit) in uses) removeExit(context, other, target, exit)
}
