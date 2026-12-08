package com.mrtt.client.ui

import android.content.Context
import android.content.Intent
import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CloudUpload
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mrtt.client.DeployHostKeys
import com.mrtt.client.DeployManager
import com.mrtt.client.ManagedServer
import com.mrtt.client.TunnelService
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch

internal object DeploymentQueue {
    data class Entry(val id: String, val name: String, val outcome: DeployOutcome? = null)
    val entries = MutableStateFlow<List<Entry>>(emptyList())
    val activeId = MutableStateFlow<String?>(null)
    val showStatus = MutableStateFlow(false)
    val stopping = MutableStateFlow(false)
    private var job: Job? = null
    val running get() = entries.value.any { it.outcome == null || it.outcome == DeployOutcome.InProgress }

    fun start(context: Context, servers: List<ManagedServer>): Boolean {
        if (servers.isEmpty() || running || DeployManager.isDeploying.value) return false
        val app = context.applicationContext
        entries.value = servers.map { Entry(it.id, it.name.ifBlank { it.ip }) }
        showStatus.value = true
        fun update(id: String, outcome: DeployOutcome) {
            entries.value = entries.value.map { if (it.id == id) it.copy(outcome = outcome) else it }
        }
        job = DeployManager.scope.launch(Dispatchers.Main.immediate) {
            try {
                DeployManager.init(app)
                app.startForegroundService(Intent(app, TunnelService::class.java).apply { action = "DEPLOY_START" })
                performMultiDeploy(app, servers, { id ->
                    activeId.value = id
                    update(id, DeployOutcome.InProgress)
                }, ::update)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                DeployManager.writeError("Не удалось запустить установку")
            } finally {
                activeId.value = null
                entries.value = entries.value.map {
                    if (it.outcome == null || it.outcome == DeployOutcome.InProgress) {
                        it.copy(outcome = if (stopping.value) DeployOutcome.Cancelled else DeployOutcome.Failed("Установка не завершена"))
                    } else it
                }
                stopping.value = false
                runCatching { app.startService(Intent(app, TunnelService::class.java).apply { action = "DEPLOY_STOP" }) }
            }
        }
        return true
    }

    fun stop() {
        val activeJob = job?.takeIf { it.isActive } ?: return
        stopping.value = true
        activeJob.cancel()
    }
}

@Composable
internal fun DeploymentStatusButton() {
    val entries by DeploymentQueue.entries.collectAsStateWithLifecycle()
    val active by DeploymentQueue.activeId.collectAsStateWithLifecycle()
    val show by DeploymentQueue.showStatus.collectAsStateWithLifecycle()
    val stopping by DeploymentQueue.stopping.collectAsStateWithLifecycle()
    val running = entries.any { it.outcome == null || it.outcome == DeployOutcome.InProgress }
    val close = { DeploymentQueue.showStatus.value = false }
    if (entries.isNotEmpty()) {
        IconButton(onClick = { DeploymentQueue.showStatus.value = true }, modifier = Modifier.size(38.dp)) {
            Box(contentAlignment = Alignment.Center) {
                if (running) CircularProgressIndicator(Modifier.size(28.dp), color = MaterialTheme.colorScheme.onSurface, strokeWidth = 1.5.dp)
                Icon(Icons.Filled.CloudUpload, "Состояние установки", modifier = Modifier.size(18.dp), tint = MaterialTheme.colorScheme.onSurface)
            }
        }
    }
    if (show) MrttDialog(onDismissRequest = close, title = {
        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            Text("Установка MRTT", Modifier.weight(1f))
            IconButton(onClick = close) {
                Icon(Icons.Filled.Close, "Закрыть окно установки")
            }
        }
    }, text = {
        Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            entries.forEach { entry ->
                if (entry.outcome == null) Text("${entry.name} · В очереди")
                else MultiDeployStatusRow(entry.name, entry.outcome, showLiveProgress = active == entry.id)
            }
        }
    }, confirmButton = {
        if (running) OutlinedButton(onClick = DeploymentQueue::stop, enabled = !stopping) {
            Text(if (stopping) "Останавливаем…" else "Остановить")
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
