package com.mrtt.client.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import com.mrtt.client.AdminApiClient
import com.mrtt.client.ManagedServer
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import org.json.JSONObject

private const val MONITORING_INTERVAL_MS = 3_000L

/** Нагрузка VPS и последние строки журнала mrtt-server. */
@Composable
internal fun ServerMonitoringSection(server: ManagedServer) {
    val scope = rememberCoroutineScope()
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    var state by remember(server.id) { mutableStateOf<JSONObject?>(null) }
    var error by remember(server.id) { mutableStateOf("") }
    var log by remember(server.id) { mutableStateOf<List<String>?>(null) }
    var logError by remember(server.id) { mutableStateOf("") }
    var logBusy by remember(server.id) { mutableStateOf(false) }

    // Опрос идёт, только пока раздел на экране.
    LaunchedEffect(server.id) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            while (true) {
                when (val r = server.manage("/admin/monitoring")) {
                    is AdminApiClient.Result.Success -> { state = r.value; error = "" }
                    is AdminApiClient.Result.Failure -> error = r.message
                }
                delay(MONITORING_INTERVAL_MS)
            }
        }
    }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (error.isNotEmpty()) Text(error, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
        val s = state
        if (s == null) {
            if (error.isEmpty()) Text("Загружаем…", style = MaterialTheme.typography.bodySmall)
            return@Column
        }
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("Сервер", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            val cpu = s.optDouble("cpu_percent", 0.0)
            UsageBar("Процессор", "%.0f%% · ядер: %d · нагрузка %s".format(cpu, s.optInt("cpu_cores"), s.optString("load")), cpu / 100)
            val memTotal = s.optLong("mem_total")
            val memUsed = memTotal - s.optLong("mem_available")
            UsageBar("Память", "${formatTraffic(memUsed)} из ${formatTraffic(memTotal)}", share(memUsed, memTotal))
            val diskTotal = s.optLong("disk_total")
            val diskUsed = diskTotal - s.optLong("disk_free")
            UsageBar("Диск", "${formatTraffic(diskUsed)} из ${formatTraffic(diskTotal)}", share(diskUsed, diskTotal))
            Row(Modifier.fillMaxWidth()) {
                InfoStat("VPS работает", formatUptime(s.optLong("host_uptime")), Modifier.weight(1f))
                InfoStat("MRTT работает", formatUptime(s.optLong("uptime")), Modifier.weight(1f))
            }
        }
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("Подключения", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            Row(Modifier.fillMaxWidth()) {
                InfoStat("Устройства в сети", s.optInt("devices").toString(), Modifier.weight(1f))
                InfoStat("Потоки", s.optInt("connections").toString(), Modifier.weight(1f))
            }
            Row(Modifier.fillMaxWidth()) {
                InfoStat("Действующие конфиги", "${s.optInt("active_configs")} из ${s.optInt("configs")}", Modifier.weight(1f))
                InfoStat("Память MRTT", formatTraffic(s.optLong("server_memory")), Modifier.weight(1f))
            }
        }
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            Text("Трафик", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            Row(Modifier.fillMaxWidth()) {
                InfoStat("Клиентам", formatRate(s.optDouble("tunnel_down_bps", 0.0)), Modifier.weight(1f))
                InfoStat("От клиентов", formatRate(s.optDouble("tunnel_up_bps", 0.0)), Modifier.weight(1f))
            }
            Row(Modifier.fillMaxWidth()) {
                InfoStat("VPS принимает", formatRate(s.optDouble("net_in_bps", 0.0)), Modifier.weight(1f))
                InfoStat("VPS отправляет", formatRate(s.optDouble("net_out_bps", 0.0)), Modifier.weight(1f))
            }
            Row(Modifier.fillMaxWidth()) {
                InfoStat("Клиентам с запуска", formatTraffic(s.optLong("tunnel_down")), Modifier.weight(1f))
                InfoStat("От клиентов с запуска", formatTraffic(s.optLong("tunnel_up")), Modifier.weight(1f))
            }
        }
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Журнал сервера", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            OutlinedButton(enabled = !logBusy, shape = CircleShape, modifier = Modifier.fillMaxWidth(), onClick = {
                logBusy = true
                scope.launch {
                    when (val r = server.manage("/admin/log")) {
                        is AdminApiClient.Result.Success -> {
                            val lines = r.value.optJSONArray("lines")
                            log = List(lines?.length() ?: 0) { lines!!.optString(it) }.asReversed()
                            logError = ""
                        }
                        is AdminApiClient.Result.Failure -> logError = r.message
                    }
                    logBusy = false
                }
            }) { Text(if (log == null) "Показать" else "Обновить") }
            if (logError.isNotEmpty()) Text(logError, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            log?.let { lines ->
                Text(if (lines.isEmpty()) "Журнал пуст" else "Последние строки, новые сверху",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (lines.isNotEmpty()) SelectionContainer {
                    Text(lines.joinToString("\n"), style = MaterialTheme.typography.bodySmall, fontFamily = FontFamily.Monospace)
                }
            }
        }
    }
}

@Composable
private fun UsageBar(title: String, value: String, share: Double) {
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("$title: $value", style = MaterialTheme.typography.bodyMedium)
        val color = if (share >= 0.9) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.primary
        LinearProgressIndicator(progress = { share.toFloat().coerceIn(0f, 1f) }, modifier = Modifier.fillMaxWidth(), color = color)
    }
}

private fun share(used: Long, total: Long): Double = if (total <= 0) 0.0 else used.toDouble() / total

private fun formatRate(bytesPerSecond: Double): String = "%.1f Мбит/с".format(bytesPerSecond * 8 / 1_000_000)

private fun formatUptime(seconds: Long): String = when {
    seconds >= 86_400 -> "${seconds / 86_400} д ${seconds % 86_400 / 3_600} ч"
    seconds >= 3_600 -> "${seconds / 3_600} ч ${seconds % 3_600 / 60} мин"
    else -> "${seconds / 60} мин"
}
