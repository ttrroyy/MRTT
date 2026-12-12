package com.mrtt.client.ui

import androidx.compose.foundation.layout.*
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import com.mrtt.client.DownloadState
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import java.io.File

internal object DownloadTasks {
    const val UPDATE = "update"
    const val GEO = "geo"
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)
    private val jobs = mutableMapOf<String, Job>()
    val entries = MutableStateFlow<Map<String, Entry>>(emptyMap())

    data class Entry(val title: String, val state: DownloadState)

    fun start(key: String, title: String, block: suspend ((Float?) -> Unit) -> File?) {
        if (key in jobs) return
        fun publish(state: DownloadState) = entries.update { it + (key to Entry(title, state)) }
        publish(DownloadState.Downloading(null))
        jobs[key] = scope.launch {
            try {
                val file = block { progress ->
                    entries.update { current ->
                        if (current[key]?.state is DownloadState.Downloading) {
                            current + (key to Entry(title, DownloadState.Downloading(progress)))
                        } else current
                    }
                }
                currentCoroutineContext().ensureActive()
                publish(DownloadState.Finished(file))
            } catch (e: CancellationException) {
                publish(DownloadState.Cancelled)
                throw e
            } catch (e: Exception) {
                if (entries.value[key]?.state == DownloadState.Cancelling) {
                    publish(DownloadState.Cancelled)
                } else {
                    publish(DownloadState.Error(e.message ?: "Не удалось скачать файл"))
                }
            } finally {
                jobs.remove(key)
            }
        }
    }

    fun stop(key: String) {
        val job = jobs[key] ?: return
        entries.update { current ->
            val entry = current[key]
            if (entry?.state is DownloadState.Downloading) {
                current + (key to entry.copy(state = DownloadState.Cancelling))
            } else current
        }
        job.cancel()
    }

    fun clear(key: String) {
        if (key !in jobs) entries.update { it - key }
    }
}

@Composable
internal fun DownloadProgress(title: String, progress: Float?, onStop: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Text(title, style = MaterialTheme.typography.bodyMedium)
            if (progress == null) {
                LinearProgressIndicator(Modifier.fillMaxWidth())
            } else {
                LinearProgressIndicator(progress = { progress }, modifier = Modifier.fillMaxWidth())
                Text("${(progress * 100).toInt()} %", style = MaterialTheme.typography.labelSmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
        IconButton(onClick = onStop) { Icon(Icons.Filled.Close, "Отменить загрузку: $title") }
    }
}
