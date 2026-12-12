package com.mrtt.client.ui

import android.content.Context
import android.content.Intent
import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CloudUpload
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mrtt.client.DownloadState
import com.mrtt.client.installApk
import com.mrtt.client.DeployHostKeys
import com.mrtt.client.DeployManager
import com.mrtt.client.ManagedServer
import com.mrtt.client.TunnelService
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.supervisorScope

internal object DeploymentQueue {
    data class Entry(val id: String, val name: String, val outcome: DeployOutcome? = null)
    val entries = MutableStateFlow<List<Entry>>(emptyList())
    val activeId = MutableStateFlow<String?>(null)
    val showStatus = MutableStateFlow(false)
    private val targets = mutableMapOf<String, ManagedServer>()
    private var queueJob: Job? = null
    private var activeJob: Job? = null
    val running get() = queueJob?.isActive == true

    private fun update(id: String, outcome: DeployOutcome) {
        entries.value = entries.value.map { if (it.id == id) it.copy(outcome = outcome) else it }
    }

    fun start(context: Context, servers: List<ManagedServer>): Boolean {
        if (servers.isEmpty() || running || DeployManager.isDeploying.value) return false
        val app = context.applicationContext
        servers.forEach { targets[it.id] = it }
        val ids = servers.mapTo(hashSetOf()) { it.id }
        entries.value = entries.value.filterNot { it.id in ids } +
            servers.map { Entry(it.id, it.name.ifBlank { it.ip }) }
        showStatus.value = true
        queueJob = DeployManager.scope.launch(Dispatchers.Main.immediate) {
            try {
                DeployManager.init(app)
                app.startForegroundService(Intent(app, TunnelService::class.java).apply { action = "DEPLOY_START" })
                supervisorScope {
                    for (server in servers) {
                        if (entries.value.none { it.id == server.id && it.outcome == null }) continue
                        activeId.value = server.id
                        update(server.id, DeployOutcome.InProgress)
                        val deployment = launch {
                            performMultiDeploy(app, listOf(server), {}, ::update)
                        }
                        activeJob = deployment
                        deployment.join()
                        if (deployment.isCancelled && entries.value.any {
                                it.id == server.id && it.outcome == DeployOutcome.InProgress
                            }) update(server.id, DeployOutcome.Cancelled)
                        activeJob = null
                        activeId.value = null
                    }
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                DeployManager.writeError("Не удалось запустить установку")
            } finally {
                activeJob = null
                activeId.value = null
                entries.value = entries.value.map {
                    if (it.id in ids && (it.outcome == null || it.outcome == DeployOutcome.InProgress)) {
                        it.copy(outcome = DeployOutcome.Failed("Установка не завершена"))
                    } else it
                }
                runCatching { app.startService(Intent(app, TunnelService::class.java).apply { action = "DEPLOY_STOP" }) }
            }
        }
        return true
    }

    fun stop(id: String) {
        val entry = entries.value.firstOrNull { it.id == id } ?: return
        if (entry.outcome == null) update(id, DeployOutcome.Cancelled)
        else if (activeId.value == id && entry.outcome == DeployOutcome.InProgress) activeJob?.cancel()
    }

    fun stopActive(): Boolean {
        val id = activeId.value ?: return false
        stop(id)
        return true
    }

    fun retry(context: Context, id: String) {
        targets[id]?.let { start(context, listOf(it)) }
    }

    fun remove(id: String) {
        if (entries.value.none { it.id == id && it.outcome != null && it.outcome != DeployOutcome.InProgress }) return
        entries.value = entries.value.filterNot { it.id == id }
        targets.remove(id)
    }

    fun clearHistory() {
        entries.value.filter { it.outcome != null && it.outcome != DeployOutcome.InProgress }.forEach { remove(it.id) }
    }

}

@Composable
internal fun DeploymentStatusButton() {
    val entries by DeploymentQueue.entries.collectAsStateWithLifecycle()
    val downloads by DownloadTasks.entries.collectAsStateWithLifecycle()
    val active by DeploymentQueue.activeId.collectAsStateWithLifecycle()
    val show by DeploymentQueue.showStatus.collectAsStateWithLifecycle()
    val context = androidx.compose.ui.platform.LocalContext.current
    val running = entries.any { it.outcome == null || it.outcome == DeployOutcome.InProgress }
    val close = { DeploymentQueue.showStatus.value = false }
    IconButton(onClick = { DeploymentQueue.showStatus.value = true }, modifier = Modifier.size(38.dp)) {
        Box(contentAlignment = Alignment.Center) {
            if (running || downloads.values.any { it.state is DownloadState.Downloading || it.state == DownloadState.Cancelling }) CircularProgressIndicator(Modifier.size(28.dp), color = MaterialTheme.colorScheme.onSurface, strokeWidth = 1.5.dp)
            Icon(Icons.Filled.CloudUpload, "Загрузки и деплои", modifier = Modifier.size(18.dp), tint = MaterialTheme.colorScheme.onSurface)
        }
    }
    if (show) MrttDialog(onDismissRequest = close, title = {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text("Загрузки и деплои", Modifier.weight(1f))
            IconButton(onClick = close) { Icon(Icons.Filled.Close, "Закрыть") }
        }
    }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            if (entries.isEmpty() && downloads.isEmpty()) Text("Загрузок и деплоев пока нет")
            downloads.forEach { (key, entry) ->
                when (val state = entry.state) {
                    is DownloadState.Downloading -> DownloadProgress(entry.title, state.progress) { DownloadTasks.stop(key) }
                    else -> Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            Text(entry.title)
                            when (state) {
                                is DownloadState.Finished -> Text("Загрузка завершена", style = MaterialTheme.typography.bodySmall)
                                is DownloadState.Error -> Text(state.message, color = MaterialTheme.colorScheme.error)
                                DownloadState.Cancelling -> Text("Отмена загрузки…", style = MaterialTheme.typography.bodySmall)
                                DownloadState.Cancelled -> Text("Загрузка отменена", style = MaterialTheme.typography.bodySmall)
                                else -> Unit
                            }
                            if (state is DownloadState.Finished && state.file != null) {
                                TextButton(onClick = { installApk(context, state.file) }) { Text("Установить") }
                            }
                        }
                        IconButton(onClick = { DownloadTasks.clear(key) }) {
                            Icon(Icons.Filled.DeleteOutline, "Убрать из истории")
                        }
                    }
                }
            }
            if (downloads.isNotEmpty() && entries.isNotEmpty()) HorizontalDivider()
            entries.forEach { entry ->
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.weight(1f)) {
                        if (entry.outcome == null) Text("${entry.name} · В очереди")
                        else MultiDeployStatusRow(entry.name, entry.outcome, showLiveProgress = active == entry.id)
                    }
                    if (entry.outcome == null || entry.outcome == DeployOutcome.InProgress) {
                        IconButton(onClick = { DeploymentQueue.stop(entry.id) }) {
                            Icon(Icons.Filled.Close, "Остановить деплой ${entry.name}")
                        }
                    } else {
                        if (entry.outcome is DeployOutcome.Failed || entry.outcome == DeployOutcome.Cancelled) {
                            IconButton(enabled = !running, onClick = { DeploymentQueue.retry(context, entry.id) }) {
                                Icon(Icons.Filled.Refresh, "Повторить деплой ${entry.name}")
                            }
                        }
                        IconButton(onClick = { DeploymentQueue.remove(entry.id) }) {
                            Icon(Icons.Filled.DeleteOutline, "Убрать деплой ${entry.name}")
                        }
                    }
                }
            }
        }
    }, confirmButton = {
        if (entries.any { it.outcome != null && it.outcome != DeployOutcome.InProgress }) {
            TextButton(onClick = DeploymentQueue::clearHistory) { Text("Очистить историю") }
        }
    })

}

@Composable
internal fun SshHostConfirmation() {
    val request by DeployHostKeys.confirmation.collectAsStateWithLifecycle()
    request?.let { prompt ->
        val previous = prompt.previousFingerprint
        var verified by remember(prompt) { mutableStateOf("") }
        MrttDialog(onDismissRequest = { prompt.answer(false) }, title = {
            Text(if (previous == null) "Проверить ключ SSH" else "Ключ SSH изменился")
        }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(prompt.host)
                if (previous != null) {
                    Text("Сохранённый ключ\n$previous", style = MaterialTheme.typography.bodySmall)
                }
                Text(if (previous == null) prompt.fingerprint else "Полученный ключ\n${prompt.fingerprint}",
                    style = MaterialTheme.typography.bodySmall)
                Text("Сверьте отпечаток в консоли хостинга перед подключением.", style = MaterialTheme.typography.bodySmall)
                if (previous != null) {
                    OutlinedTextField(verified, { verified = it }, singleLine = true,
                        label = { Text("Отпечаток из консоли хостинга") })
                }
            }
        }, confirmButton = {
            Button(enabled = previous == null || verified.trim() == prompt.fingerprint,
                onClick = { prompt.answer(true, verified) }) {
                Text(if (previous == null) "Доверять" else "Заменить ключ")
            }
        },
            dismissButton = { OutlinedButton(onClick = { prompt.answer(false) }) { Text("Отмена") } })
    }
}
