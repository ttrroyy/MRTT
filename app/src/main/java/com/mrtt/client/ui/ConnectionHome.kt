package com.mrtt.client

import androidx.compose.ui.draw.blur
import androidx.compose.ui.semantics.clearAndSetSemantics

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import java.util.Locale
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import com.mrtt.client.ui.mrttGlass
import com.mrtt.client.ui.MrttDialog

@Composable
internal fun ConnectionHome(
    settingsStore: SettingsStore,
    openProfiles: () -> Unit,
    onConnectRequested: () -> Unit,
) {
    val context = LocalContext.current
    val peer by settingsStore.peer.collectAsStateWithLifecycle(initialValue = null)
    val hideAddress by settingsStore.hideProfileAddress.collectAsStateWithLifecycle(initialValue = true)
    val loadedProfileId by settingsStore.currentProfileId.collectAsStateWithLifecycle<String?>(initialValue = null)
    val profilesStore = remember(context) { ProfilesStore(context) }
    val profiles by profilesStore.profiles.collectAsStateWithLifecycle<List<ConnectionProfile>?>(initialValue = null)
    val profile = profiles?.firstOrNull { it.id == loadedProfileId }
    val running by TunnelManager.running.collectAsStateWithLifecycle()
    val starting by TunnelManager.isConnecting.collectAsStateWithLifecycle()
    val reconnecting by TunnelManager.isReconnecting.collectAsStateWithLifecycle()
    val stats by TunnelManager.stats.collectAsStateWithLifecycle()
    val colors = MaterialTheme.colorScheme
    val busy = starting || reconnecting
    val action = when {
        running || busy -> "Отключить"
        else -> "Подключить"
    }

    Column(
        modifier = Modifier.fillMaxSize().padding(start = 20.dp, end = 20.dp, bottom = 12.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        BoxWithConstraints(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
            val orbSize = minOf(260.dp, maxWidth, (maxHeight - if (running) 140.dp else 55.dp).coerceAtLeast(92.dp))
            Column(
                Modifier.fillMaxWidth().verticalScroll(rememberScrollState()),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                ConnectionOrb(running, busy, action, Modifier.size(orbSize)) {
                    when {
                        running || busy -> TunnelControl.stop(context)
                        profile == null || peer.isNullOrBlank() ->
                            android.widget.Toast.makeText(context, "Сначала выберите профиль", android.widget.Toast.LENGTH_SHORT).show()
                        else -> MainActivity.currentActivity?.prepareVpnThen {
                            onConnectRequested()
                            TunnelControl.startFromSavedSettings(context)
                        }
                    }
                }
                Text(
                    when {
                        busy && stats.startsWith("VK:") -> stats
                        reconnecting -> "Переподключение"
                        starting -> "Подключение"
                        running -> "Подключено"
                        else -> "Отключено"
                    },
                    style = MaterialTheme.typography.bodyMedium,
                    fontWeight = FontWeight.Bold,
                    color = if (running || busy) colors.primary else colors.onSurfaceVariant,
                )
                ConnectionUptime()
                if (running) TrafficRates()
                if (running || busy) {
                    val workers by TunnelManager.activeWorkers.collectAsStateWithLifecycle()
                    Text("Активных воркеров: $workers", style = MaterialTheme.typography.labelMedium, color = colors.onSurfaceVariant)
                }
            }
        }
        val profileShape = RoundedCornerShape(24.dp)
        val loadingProfile = loadedProfileId == null || profiles == null
        Surface(onClick = openProfiles, modifier = Modifier.fillMaxWidth().mrttGlass(profileShape),
            shape = profileShape, color = Color.Transparent, contentColor = colors.onSurface) {
            Column(Modifier.padding(horizontal = 20.dp, vertical = 14.dp)) {
                Text(profile?.name ?: if (loadingProfile) "" else "Профиль не выбран", style = MaterialTheme.typography.titleMedium,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
                Text(if (hideAddress && profile != null && android.os.Build.VERSION.SDK_INT < 31) "••••••••"
                    else profile?.peer ?: if (loadingProfile) "" else "Нажмите, чтобы выбрать", style = MaterialTheme.typography.bodyMedium,
                    modifier = if (hideAddress && profile != null) Modifier.blur(7.dp).clearAndSetSemantics {} else Modifier,
                    color = colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
    }
}

@Composable
private fun ConnectionUptime() {
    val since by TunnelManager.connectedSinceMs.collectAsStateWithLifecycle()
    var seconds by remember(since) { mutableStateOf(0L) }
    LaunchedEffect(since) {
        while (since > 0) {
            seconds = ((System.currentTimeMillis() - since) / 1000).coerceAtLeast(0)
            delay(1000)
        }
    }
    Text(String.format(Locale.getDefault(), "%02d:%02d:%02d", seconds / 3600, seconds / 60 % 60, seconds % 60),
        style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Bold,
        color = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = .7f))
}

@Composable
internal fun BindingDialog(profileId: String, peer: String, initialProvider: String, onClose: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var provider by remember { mutableStateOf(initialProvider) }
    var input by remember { mutableStateOf("") }
    var message by remember { mutableStateOf("") }
    var saving by remember { mutableStateOf(false) }
    val bindings = remember(context) { TurnBindings(context) }
    var linked by remember(bindings, profileId, peer) { mutableStateOf(false) }
    LaunchedEffect(bindings, profileId, peer) { linked = bindings.hasBinding(profileId, peer) }
    MrttDialog(
        onDismissRequest = onClose,
        title = { Text("Серверная привязка") },
        text = {
            Column(
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                TextButton(onClick = { provider = "vk" }) {
                    Text(if (provider == "vk") "✓ Серверная привязка VK" else "Серверная привязка VK")
                }
                TextButton(onClick = { provider = "max" }) {
                    Text(if (provider == "max") "✓ Серверная привязка MAX" else "Серверная привязка MAX")
                }
                Text("Импортируйте JSON от владельца сервера для выбранного профиля ($peer). Ранее импортированные по адресу привязки нужно импортировать заново.")
                OutlinedTextField(
                    value = input,
                    onValueChange = { input = it.take(4096) },
                    label = { Text("Конфигурация привязки") },
                    visualTransformation = PasswordVisualTransformation(),
                    shape = MaterialTheme.shapes.small,
                    maxLines = 4,
                )
                if (message.isNotEmpty()) Text(message)
                if (linked) {
                    TextButton(onClick = {
                        scope.launch {
                            message = withContext(Dispatchers.IO) {
                                runCatching { bindings.remove(profileId, peer) }
                                    .fold({ "Привязка удалена для $peer" }, { "Не удалось удалить привязку" })
                            }
                            linked = bindings.hasBinding(profileId, peer)
                        }
                    }) { Text("Удалить привязку: $peer") }
                }
            }
        },
        confirmButton = {
            TextButton(
                enabled = input.isNotBlank() && !saving,
                onClick = {
                    saving = true
                    val configText = input
                    val selectedProvider = provider
                    scope.launch {
                        message = withContext(Dispatchers.IO) {
                            runCatching { bindings.save(profileId, peer, configText, selectedProvider) }
                                .fold({ "${it.label} сохранена для ${it.peer}" }, { "Не удалось импортировать конфигурацию выбранного режима" })
                        }
                        linked = bindings.hasBinding(profileId, peer)
                        input = ""
                        saving = false
                    }
                },
            ) { Text("Сохранить") }
        },
        dismissButton = { TextButton(onClick = onClose) { Text("Закрыть") } },
    )
}

/** Скорость без графика, как в MRTT 1.0. */
@Composable
private fun TrafficRates() {
    val samples by TunnelManager.trafficRates.collectAsStateWithLifecycle()
    val (download, upload) = samples.lastOrNull() ?: (0L to 0L)
    Text(
        String.format(Locale.getDefault(), "↓ %.2f   ↑ %.2f Мбит/с", download * 0.000008, upload * 0.000008),
        style = MaterialTheme.typography.bodyMedium,
    )
}
