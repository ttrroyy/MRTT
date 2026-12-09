package com.mrtt.client.ui

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.draw.drawBehind
import androidx.compose.foundation.background
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mrtt.client.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext
import kotlin.math.roundToInt

@Composable
internal fun SettingsTab(store: SettingsStore, state: SettingsStore.TransportScreenState) {
    val context = LocalContext.current
    val profiles = remember(context) { ProfilesStore(context) }
    val scope = rememberCoroutineScope()
    val (profileId, endpoint, srtp, turn, workers) = state
    val running by TunnelManager.running.collectAsStateWithLifecycle()
    val starting by TunnelManager.isConnecting.collectAsStateWithLifecycle()
    val reconnecting by TunnelManager.isReconnecting.collectAsStateWithLifecycle()
    val enabled = !running && !starting && !reconnecting
    val ready = profileId.isNotBlank() && endpoint.isNotBlank()
    var revision by remember { mutableIntStateOf(0) }
    val bindingResult by key(profileId, endpoint) {
        produceState<Result<ProfileTurnBindings?>?>(null, revision) {
            value = withContext(Dispatchers.IO) { runCatching { TurnBindings(context).storedOptions(profileId, endpoint) } }
        }
    }
    val bindings = bindingResult?.getOrNull()
    val provider = state.preferredProvider ?: bindings?.selected ?: "vk"
    val serverSelected = bindings?.serverSelected == true
    val binding = bindings?.takeIf { it.serverSelected }?.grants?.firstOrNull { it.provider == provider }
    val bindingMatches = bindings?.active?.peer == endpoint
    var message by remember { mutableStateOf("") }
    var loginBusy by remember { mutableStateOf(false) }
    var checking by remember(profileId, endpoint) { mutableStateOf(false) }
    var vkSignedIn by remember { mutableStateOf(false) }
    var vkId by remember { mutableStateOf<String?>(null) }
    var showMaxAuth by remember { mutableStateOf(false) }
    // VK Teams (основной способ) работает без ссылок и входа в VK.
    val vkTeamsCreds by store.vkTeamsCreds.collectAsStateWithLifecycle(initialValue = true)
    val teams = provider == "vk" && !serverSelected && vkTeamsCreds
    // Серверная привязка идёт только через MDTT: без него в ссылке конфига она недоступна.
    val hasMdtt by produceState(false, profileId) {
        value = withContext(Dispatchers.IO) {
            runCatching { org.json.JSONObject(profiles.getProfileOnce(profileId)?.serverAccess.orEmpty()).optString("dk").isNotBlank() }
                .getOrDefault(false)
        }
    }
    val maxGroup by produceState<String?>(null, revision) {
        value = withContext(Dispatchers.IO) { runCatching { PersonalMax(context).group() }.getOrNull() }
    }
    LaunchedEffect(Unit) {
        val (signedIn, id) = withContext(Dispatchers.IO) {
            VkAuthWebViewManager.hasVkSessionCookie() to VkAuthWebViewManager.accountId()
        }
        vkSignedIn = signedIn
        vkId = id
    }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 32.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppSectionCard(contentPadding = PaddingValues(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Транспорт", style = MaterialTheme.typography.titleMedium)
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                listOf("vk" to "VK", "max" to "MAX").forEach { (id, label) ->
                    FilterChip(
                        selected = provider == id, enabled = enabled, shape = CircleShape,
                        modifier = Modifier.weight(1f),
                        label = { Text(label, fontWeight = if (provider == id) FontWeight.Bold else FontWeight.Medium) },
                        onClick = {
                            if (provider != id) scope.launch {
                                store.saveTransportProvider(profileId, id)
                                message = ""
                            }
                        },
                    )
                }
            }
            Text("Выберите транспорт для подключения.", style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant)
            ConnectionModeSwitch(
                options = listOf(
                    ConnectionModeOption("own", "Свой аккаунт"),
                    ConnectionModeOption("server", "Серверная привязка", enabled = ready && hasMdtt),
                ),
                selected = if (serverSelected) "server" else "own",
                enabled = enabled && bindingResult != null,
                onSelect = { source ->
                    scope.launch {
                        val changed = withContext(Dispatchers.IO) {
                            runCatching { TurnBindings(context).selectSource(profileId, endpoint, source == "server") }.getOrDefault(false)
                        }
                        if (changed) {
                            message = ""
                            revision++
                        } else message = "Сервер конфига не ответил. Проверьте подключение к интернету и что MRTT на сервере обновлён."
                    }
                },
            )
            val warning = when {
                ready && !hasMdtt -> "Серверная привязка работает через MDTT. Попросите у владельца сервера новую ссылку на конфиг."
                bindingResult?.isFailure == true -> "Не удалось прочитать привязку. Импортируйте ссылку повторно."
                serverSelected && !bindingMatches -> "Серверный доступ выдан на другой адрес или порт."
                binding == null && serverSelected -> "В ссылке нет привязки ${provider.uppercase()}."
                else -> null
            }
            warning?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
            if (serverSelected && binding?.hasDnsTunnel == true) MdttDnsChoice(store, enabled)
            if (binding != null) {
                TextButton(enabled = enabled && bindingMatches && !checking, onClick = {
                    val id = profileId
                    scope.launch {
                        checking = true
                        try {
                            val profile = withContext(Dispatchers.IO) { profiles.getProfileOnce(id) }
                            val rtt = profile?.let { PingHelper.measurePing(context, it.copy(peer = endpoint), binding.provider) } ?: -1
                            message = if (rtt >= 0) "Доступен ($rtt мс)." else "Привязка недоступна."
                        } finally { checking = false }
                    }
                }) { Text("Проверить привязку") }
            }
            if (checking) LinearProgressIndicator(Modifier.fillMaxWidth())
            if (message.isNotEmpty()) Text(message, style = MaterialTheme.typography.bodySmall)
        }

        if (provider == "max" && !serverSelected) {
            AppSectionCard(contentPadding = PaddingValues(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("MAX", style = MaterialTheme.typography.titleMedium)
                Text(if (maxGroup != null) "Группа: $maxGroup" else "Войдите в MAX и откройте нужную группу.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                Button(enabled = enabled, onClick = { showMaxAuth = true }, modifier = Modifier.fillMaxWidth(), shape = CircleShape) {
                    Text(if (maxGroup == null) "Привязать MAX" else "Изменить привязку")
                }
            }
        }
        if (provider == "vk" && !serverSelected) {
            AppSectionCard(contentPadding = PaddingValues(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text("VK", style = MaterialTheme.typography.titleMedium)
                MrttChoice("Способ", if (vkTeamsCreds) "teams" else "account",
                    listOf("teams" to "VK Teams", "account" to "Аккаунт VK"), enabled) {
                    scope.launch { store.saveVkTeamsCreds(it == "teams") }
                }
                Text(if (vkTeamsCreds) "Ничего настраивать не нужно: ни ссылок на звонки, ни входа в VK."
                    else "Запасной способ: звонки создаются через ваш аккаунт VK.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (!vkTeamsCreds && vkSignedIn) Text(vkId?.let { "ID: $it" } ?: "Аккаунт привязан",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                if (!vkTeamsCreds) Button(enabled = enabled && !loginBusy, modifier = Modifier.fillMaxWidth(), shape = CircleShape, onClick = {
                    if (vkSignedIn) {
                        VkAuthWebViewManager.clearVkAuthCookies()
                        vkSignedIn = false
                        vkId = null
                    } else scope.launch {
                        loginBusy = true
                        try {
                            VkAuthWebViewManager.loginOnly(context).getOrThrow()
                            vkSignedIn = true
                            vkId = withContext(Dispatchers.IO) { VkAuthWebViewManager.accountId() }
                            message = ""
                        } catch (e: CancellationException) { throw e }
                        catch (_: Exception) { message = "Не удалось завершить вход в VK." }
                        finally { loginBusy = false }
                    }
                }) { Text(if (loginBusy) "Вход…" else if (vkSignedIn) "Выйти из VK" else "Привязать VK") }
            }
        }

        AppSectionCard(contentPadding = PaddingValues(16.dp), verticalArrangement = Arrangement.spacedBy(0.dp)) {
            MrttChoice("Режим SRTP", srtp,
                listOf("wrap" to "WRAP-SRTP", "dtls" to "DTLS-SRTP", "auto" to "Авто"), enabled,
                indicator = if (srtp == "wrap") .5f else 1f,
                indicatorColor = if (srtp == "auto") Color(0xFF8A9099) else Color(0xFF43A047)) {
                scope.launch { store.saveNativeSrtpMode(it) }
            }
            MrttChoice("Транспорт", turn, listOf("tcp" to "TCP", "udp" to "UDP"), enabled,
                indicator = if (turn == "tcp") .70f else 1f,
                indicatorColor = if (turn == "tcp") Color(0xFF43A047) else Color(0xFF8A9099)) { value ->
                scope.launch { store.saveTurnTransport(value) }
            }

            TransportNetworkOptions(store, enabled)
            key(profileId, provider, serverSelected, teams) {
                val savedWorkers = if (provider == "max") state.maxWorkers else state.vkWorkers
                val limit = binding?.workers ?: when {
                    provider == "max" -> PersonalMax.MAX_WORKERS
                    teams -> SettingsStore.TEAMS_MAX_WORKERS
                    else -> SettingsStore.VK_ACCOUNT_MAX_WORKERS
                }
                val shown = (savedWorkers ?: workers).let { if (teams) SettingsStore.teamsWorkers(it) else it }
                WorkerControls(shown, limit, enabled, step = if (teams) SettingsStore.WORKERS_PER_VK_GROUP else 1) { target ->
                    scope.launch { store.saveTransportWorkers(profileId, provider, target) }
                }
                if (teams) Text("Звонков будет создано: ${shown / SettingsStore.WORKERS_PER_VK_GROUP}. Рекомендуем 20–40 потоков.",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            }

        }

    }

    if (showMaxAuth) {
        MaxOwnerDialog(onSaved = { revision++ }, onClose = { showMaxAuth = false })
    }

}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun WorkerControls(workers: Int, limit: Int, enabled: Boolean, step: Int = 1, onCommit: (Int) -> Unit) {
    val position = remember(workers, limit) { mutableFloatStateOf(workers.coerceIn(1, limit).toFloat()) }
    val rounded = (position.floatValue / step).roundToInt().coerceAtLeast(1) * step
    Row(Modifier.fillMaxWidth().padding(top = 12.dp), horizontalArrangement = Arrangement.SpaceBetween) {
        Text("Потоки", style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.Medium)
        Text(rounded.toString(), style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.SemiBold)
    }
    val colors = MaterialTheme.colorScheme
    val fill = colors.onSurface.copy(alpha = if (enabled) 1f else .38f)
    Slider(
        value = position.floatValue,
        onValueChange = { position.floatValue = it },
        onValueChangeFinished = {
            val selected = (position.floatValue / step).roundToInt().coerceAtLeast(1) * step
            if (selected != workers) onCommit(selected)
        },
        valueRange = 1f..maxOf(2, limit).toFloat(),
        enabled = enabled && limit > 1,
        modifier = Modifier.fillMaxWidth(),
        thumb = {
            Box(Modifier.size(24.dp).background(fill, CircleShape).padding(3.dp)
                .background(colors.surfaceContainer, CircleShape).padding(3.dp).background(fill, CircleShape))
        },
        track = { state ->
            Box(Modifier.fillMaxWidth().height(6.dp).drawBehind {
                val radius = CornerRadius(size.height / 2f)
                val fraction = if (limit == 1) 1f else ((state.value - 1f) / (limit - 1)).coerceIn(0f, 1f)
                val width = size.width * fraction
                drawRoundRect(colors.onSurface.copy(alpha = .14f), cornerRadius = radius)
                drawRoundRect(fill, topLeft = androidx.compose.ui.geometry.Offset(if (layoutDirection == LayoutDirection.Rtl) size.width - width else 0f, 0f),
                    size = Size(width, size.height), cornerRadius = radius)
            })
        },
    )
}

@Composable
internal fun MrttChoice(
    title: String,
    selected: String,
    options: List<Pair<String, String>>,
    enabled: Boolean = true,
    indicator: Float? = null,
    indicatorColor: Color = Color.Unspecified,
    onSelect: (String) -> Unit,
) {
    var expanded by remember { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(title, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.Medium)
        Box(Modifier.widthIn(min = 110.dp, max = 140.dp)) {
            OutlinedButton(onClick = { expanded = true }, enabled = enabled, shape = CircleShape,
                modifier = Modifier.fillMaxWidth().heightIn(min = 44.dp), contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp)) {
                Column(Modifier.weight(1f).padding(start = 5.dp)) {
                    Text(options.firstOrNull { it.first == selected }?.second ?: selected,
                        maxLines = 1, overflow = TextOverflow.Ellipsis, softWrap = false)
                    if (indicator != null) {
                        val progress = animateFloatAsState(indicator, label = "modeBar")
                        val track = MaterialTheme.colorScheme.onSurface.copy(alpha = .12f)
                        Spacer(Modifier.padding(top = 2.dp).fillMaxWidth().height(4.dp).drawBehind {
                            val corners = CornerRadius(size.height / 2f)
                            drawRoundRect(track, cornerRadius = corners)
                            drawRoundRect(indicatorColor, size = Size(size.width * progress.value, size.height), cornerRadius = corners)
                        })
                    }
                }
                Icon(Icons.Default.ArrowDropDown, contentDescription = null, modifier = Modifier.size(20.dp))
            }
            MrttMenu(expanded = expanded, onDismissRequest = { expanded = false }) {
                options.forEach { (value, label) ->
                    DropdownMenuItem(text = { Text(label, fontWeight = if (value == selected) FontWeight.Bold else FontWeight.Normal) },
                        onClick = { expanded = false; if (value != selected) onSelect(value) })
                }
            }
        }
    }
}

@Composable
private fun MrttToggle(title: String, value: Boolean, enabled: Boolean = true, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().heightIn(min = 52.dp), verticalAlignment = Alignment.CenterVertically) {
        Text(title, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.Medium)
        Switch(checked = value, enabled = enabled, onCheckedChange = onChange)
    }
}

@Composable
private fun SocksOptions(store: SettingsStore, enabled: Boolean) {
    val scope = rememberCoroutineScope()
    val port by store.socksPort.collectAsStateWithLifecycle(initialValue = 1080)
    val auth by store.socksAuthEnabled.collectAsStateWithLifecycle(initialValue = false)
    val username by store.socksUsername.collectAsStateWithLifecycle(initialValue = "")
    val password by store.socksPassword.collectAsStateWithLifecycle(initialValue = "")
    var edit by remember { mutableStateOf(false) }
    Column {
        HorizontalDivider()
        TextButton(onClick = { edit = true }, enabled = enabled) { Text("SOCKS5 · 127.0.0.1:$port") }
        MrttToggle("Авторизация SOCKS5", auth, enabled) {
            scope.launch { store.saveSocksAuthEnabled(it) }
            if (it) edit = true
        }
    }
    if (edit) {
        var newPort by remember(port) { mutableStateOf(port.toString()) }
        var user by remember(username) { mutableStateOf(username) }
        var secret by remember(password) { mutableStateOf(password) }
        MrttDialog(onDismissRequest = { edit = false }, title = { Text("SOCKS5") }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                SettingsField(newPort, { newPort = it.filter(Char::isDigit).take(5) }, "Локальный порт")
                if (auth) {
                    SettingsField(user, { user = it }, "Логин")
                    SettingsField(secret, { secret = it }, "Пароль", secret = true)
                }
            }
        }, confirmButton = {
            val parsed = newPort.toIntOrNull()
            TextButton(enabled = parsed != null && parsed in 1..65535 &&
                (!auth || user.isNotBlank() && secret.isNotBlank() && user.toByteArray().size <= 255 && secret.toByteArray().size <= 255),
                onClick = {
                    scope.launch {
                        store.saveSocksPort(requireNotNull(parsed))
                        if (auth) {
                            store.saveSocksUsername(user)
                            store.saveSocksPassword(secret)
                        }
                    }
                    edit = false
                }) { Text("Сохранить") }
        }, dismissButton = { TextButton(onClick = { edit = false }) { Text("Отмена") } })
    }
}

/** Через какие DNS-серверы MDTT получает TURN, когда VPS напрямую недоступен. */
@Composable
private fun MdttDnsChoice(store: SettingsStore, enabled: Boolean) {
    val scope = rememberCoroutineScope()
    val preset by store.mdttDns.collectAsStateWithLifecycle(initialValue = "operator")
    val custom by store.mdttDnsCustom.collectAsStateWithLifecycle(initialValue = "")
    var editing by remember { mutableStateOf(false) }
    MrttChoice("DNS для MDTT", preset, listOf("operator" to "Оператор", "yandex" to "Яндекс", "google" to "Google",
        "cloudflare" to "Cloudflare", "custom" to "Свой"), enabled) {
        if (it == "custom") editing = true else scope.launch { store.saveMdttDns(it) }
    }
    Text("Через эти DNS-серверы MDTT получает TURN. «Оператор» — DNS вашей сети.",
        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    if (editing) {
        var input by remember { mutableStateOf(custom) }
        MrttDialog(onDismissRequest = { editing = false }, title = { Text("DNS для MDTT") },
            text = { SettingsField(input, { input = it }, "IP-адреса через запятую") },
            confirmButton = { TextButton(enabled = SettingsStore.normalizeGoDnsServers(input).isNotBlank(), onClick = {
                scope.launch { store.saveMdttDns("custom", input) }
                editing = false
            }) { Text("Сохранить") } },
            dismissButton = { TextButton(onClick = { editing = false }) { Text("Отмена") } })
    }
}

@Composable
private fun TransportNetworkOptions(store: SettingsStore, enabled: Boolean) {
    val scope = rememberCoroutineScope()
        val obfs by store.obfsMode.collectAsStateWithLifecycle(initialValue = "audio")
        val dns by store.goDnsPreset.collectAsStateWithLifecycle(initialValue = "yandex")
        val custom by store.goDnsCustom.collectAsStateWithLifecycle(initialValue = "")
        val doh by store.goDnsDohCustom.collectAsStateWithLifecycle(initialValue = "")
        var dnsEditor by remember { mutableStateOf<String?>(null) }
            MrttChoice("Тип медиапотока", obfs, listOf("audio" to "Аудио", "video" to "Видео", "unified" to "Аудио + видео"), enabled) {
                scope.launch { store.saveObfsMode(it) }
            }
            MrttChoice("DNS", dns, listOf("yandex" to "Яндекс", "cloudflare" to "Cloudflare", "google" to "Google",
                "operator" to "Оператор", "custom" to "Свой DNS", "doh-custom" to "Свой DoH"), enabled) {
                if (it == "custom" || it == "doh-custom") dnsEditor = it
                else scope.launch { store.saveGoDns(it) }
            }
            if (dns == "custom" || dns == "doh-custom") TextButton(enabled = enabled, onClick = { dnsEditor = dns }) {
                Text("Изменить адрес DNS")
            }
        dnsEditor?.let { kind ->
            var input by remember(kind) { mutableStateOf(if (kind == "custom") custom else doh) }
            val valid = if (kind == "custom") SettingsStore.normalizeGoDnsServers(input).isNotBlank()
                else runCatching { java.net.URI(input.trim()).let { it.scheme == "https" && it.host != null && it.userInfo == null } }.getOrDefault(false)
            MrttDialog(onDismissRequest = { dnsEditor = null }, title = { Text("Адрес DNS") },
                text = { SettingsField(input, { input = it }, if (kind == "custom") "IP-адрес" else "HTTPS URL") },
                confirmButton = { TextButton(enabled = valid, onClick = {
                    scope.launch { store.saveGoDns(kind, custom = input.trim().takeIf { kind == "custom" },
                        dohCustom = input.trim().takeIf { kind == "doh-custom" }) }
                    dnsEditor = null
                }) { Text("Сохранить") } },
                dismissButton = { TextButton(onClick = { dnsEditor = null }) { Text("Отмена") } })
        }
}

@Composable
internal fun MrttQuickSettings(store: SettingsStore, themeMode: String, onThemeChange: (String) -> Unit, onClose: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val wifi by store.stopOnWifi.collectAsStateWithLifecycle(initialValue = false)
    val logs by store.detailedLogs.collectAsStateWithLifecycle(initialValue = false)
    val switchLogs by store.autoSwitchToLogs.collectAsStateWithLifecycle(initialValue = true)
    val pipeline by store.connectionPipelineEnabled.collectAsStateWithLifecycle(initialValue = true)
    val palette by store.themePalette.collectAsStateWithLifecycle(initialValue = "mrtt")
    val dynamic by store.isDynamicColor.collectAsStateWithLifecycle(initialValue = false)
    val role by store.interfaceRole.collectAsStateWithLifecycle(initialValue = "admin")
    MrttDialog(onDismissRequest = onClose, title = {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Text("Настройки", fontWeight = FontWeight.Bold, style = MaterialTheme.typography.titleLarge, modifier = Modifier.weight(1f))
            IconButton(onClick = onClose) { Icon(Icons.Default.Close, contentDescription = "Закрыть") }
        }
    }, text = {
        Column {
            MrttChoice("Оформление", themeMode, listOf("system" to "Системное", "light" to "Светлое", "dark" to "Тёмное"), onSelect = onThemeChange)
            MrttChoice("Палитра", palette, listOf("mrtt" to "MRTT", "indigo" to "Индиго", "forest" to "Лес", "espresso" to "Эспрессо")) {
                scope.launch { store.saveThemePalette(it) }
            }
            MrttToggle("Системные цвета", dynamic) { scope.launch { store.saveDynamicColor(it) } }
            MrttToggle("Автопауза при Wi-Fi", wifi) { scope.launch { store.saveStopOnWifi(it) } }
            MrttToggle("Подробные логи", logs) { scope.launch { store.saveDetailedLogs(it) } }
            MrttToggle("Открывать логи при подключении", switchLogs) { scope.launch { store.saveAutoSwitchToLogs(it) } }
            MrttToggle("Этапы подключения", pipeline) { scope.launch { store.saveConnectionPipelineEnabled(it) } }
            MrttChoice("Интерфейс", role, listOf("admin" to "Владелец", "user" to "Участник")) {
                scope.launch { store.saveInterfaceRole(it) }
            }
            HorizontalDivider()
            TextButton(onClick = { openMRTTPage(context, "https://github.com/ttrroyy/MRTT/releases") }) { Text("Обновления MRTT") }
            TextButton(onClick = { openMRTTPage(context, "https://github.com/ttrroyy/MRTT") }) { Text("Проект на GitHub") }
        }
    }, confirmButton = {})
}

@Composable
private fun SettingsField(value: String, onValueChange: (String) -> Unit, label: String, secret: Boolean = false) {
    OutlinedTextField(value, onValueChange, label = { Text(label) }, modifier = Modifier.fillMaxWidth(), singleLine = true,
        visualTransformation = if (secret) PasswordVisualTransformation() else androidx.compose.ui.text.input.VisualTransformation.None)
}

private fun openMRTTPage(context: Context, url: String) {
    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
}
