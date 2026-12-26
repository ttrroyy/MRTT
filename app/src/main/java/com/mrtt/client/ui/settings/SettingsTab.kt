package com.mrtt.client.ui

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.clickable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.foundation.background
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mrtt.client.*
import com.mrtt.client.R
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.collectLatest
import kotlinx.coroutines.withContext
import kotlin.math.roundToInt

internal class TransportDetails {
    var bindingResult by mutableStateOf<Result<ProfileTurnBindings?>?>(null)
    var hasMdtt by mutableStateOf(false)
    var maxGroup by mutableStateOf<String?>(null)
    var vkSignedIn by mutableStateOf(false)
    var vkId by mutableStateOf<String?>(null)
    var loaded by mutableStateOf(false)
    var revision by mutableIntStateOf(0)
}

@Composable
internal fun rememberTransportDetails(profileId: String, endpoint: String): TransportDetails {
    val context = LocalContext.current
    val details = remember(profileId, endpoint) { TransportDetails() }
    LaunchedEffect(details, details.revision) {
        val profiles = ProfilesStore(context)
        val (maxGroup, signedIn, vkId) = withContext(Dispatchers.IO) {
            val maxGroup = runCatching { PersonalMax(context).group() }.getOrNull()
            Triple(maxGroup, VkAuthWebViewManager.hasVkSessionCookie(), VkAuthWebViewManager.accountId())
        }
        details.maxGroup = maxGroup
        details.vkSignedIn = signedIn
        details.vkId = vkId
        profiles.transportBindingChanges(profileId).collectLatest {
            val (bindings, hasMdtt) = withContext(Dispatchers.IO) {
                val options = runCatching { TurnBindings(context).storedOptions(profileId, endpoint) }
                val available = runCatching {
                    org.json.JSONObject(profiles.getProfileOnce(profileId)?.serverAccess.orEmpty())
                        .optString("dk").isNotBlank()
                }.getOrDefault(false)
                options to available
            }
            details.bindingResult = bindings
            details.hasMdtt = hasMdtt
            details.loaded = true
        }
    }
    return details
}

@Composable
internal fun SettingsTab(store: SettingsStore, state: SettingsStore.TransportScreenState, details: TransportDetails, vkTeamsCreds: Boolean) {
    val context = LocalContext.current
    val profiles = remember(context) { ProfilesStore(context) }
    val scope = rememberCoroutineScope()
    val (profileId, endpoint, srtp, turn, workers) = state
    val running by TunnelManager.running.collectAsStateWithLifecycle()
    val starting by TunnelManager.isConnecting.collectAsStateWithLifecycle()
    val reconnecting by TunnelManager.isReconnecting.collectAsStateWithLifecycle()
    val enabled = !running && !starting && !reconnecting
    val ready = profileId.isNotBlank() && endpoint.isNotBlank()
    val bindingResult = details.bindingResult
    val bindings = bindingResult?.getOrNull()
    val provider = state.preferredProvider ?: bindings?.selected ?: "vk"
    val savedServerSelected = bindings?.serverSelected == true
    var pendingSource by remember(profileId, endpoint) { mutableStateOf<Boolean?>(null) }
    var savingSource by remember(profileId, endpoint) { mutableStateOf(false) }
    val serverSelected = pendingSource ?: savedServerSelected
    val binding = bindings?.takeIf { serverSelected }?.grants?.firstOrNull { it.provider == provider }
    val bindingMatches = bindings?.active?.peer == endpoint
    var message by remember(profileId, endpoint) { mutableStateOf("") }
    var loginBusy by remember { mutableStateOf(false) }
    var checking by remember(profileId, endpoint) { mutableStateOf(false) }
    var vkSignedIn by details::vkSignedIn
    var vkId by details::vkId
    var showMaxAuth by remember { mutableStateOf(false) }
    val teams = provider == "vk" && !serverSelected && vkTeamsCreds
    val hasMdtt = details.hasMdtt
    val maxGroup = details.maxGroup
    LaunchedEffect(savedServerSelected, pendingSource, savingSource) {
        if (!savingSource && pendingSource == savedServerSelected) pendingSource = null
    }
    if (!details.loaded) {
        Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator() }
        return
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
                        leadingIcon = {
                            Icon(painterResource(if (id == "vk") R.drawable.ic_mobile_vk else R.drawable.ic_mobile_max), null)
                        },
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
                enabled = enabled && bindingResult != null && pendingSource == null,
                onSelect = { source ->
                    val useServer = source == "server"
                    if (useServer == serverSelected || pendingSource != null) return@ConnectionModeSwitch
                    pendingSource = useServer
                    savingSource = true
                    message = ""
                    scope.launch {
                        try {
                            val changed = withContext(Dispatchers.IO) {
                                TurnBindings(context).selectSource(profileId, endpoint, useServer)
                            }
                            check(changed)
                        } catch (e: CancellationException) {
                            pendingSource = null
                            throw e
                        } catch (_: Exception) {
                            pendingSource = null
                            message = "Не удалось переключить режим. Проверьте данные доступа в профиле."
                        } finally {
                            savingSource = false
                        }
                    }
                },
            )
            val warning = when {
                pendingSource != null -> null
                ready && !hasMdtt -> "Серверная привязка работает через MDTT. Попросите у владельца сервера новую ссылку на конфиг."
                bindingResult?.isFailure == true -> "Не удалось прочитать привязку. Импортируйте ссылку повторно."
                serverSelected && !bindingMatches -> "Серверный доступ выдан на другой адрес или порт."
                binding == null && serverSelected -> "В ссылке нет привязки ${provider.uppercase()}."
                else -> null
            }
            warning?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant) }
            if (serverSelected && binding?.hasDnsTunnel == true) MdttDnsChoice(store, enabled)
            if (binding != null) {
                val activeProfile = running && TunnelManager.connectedProfileId() == profileId && !reconnecting
                OutlinedButton(modifier = Modifier.fillMaxWidth(),
                    enabled = (enabled || activeProfile) && bindingMatches && !checking && pendingSource == null, onClick = {
                    val id = profileId
                    scope.launch {
                        checking = true
                        try {
                            val profile = withContext(Dispatchers.IO) { profiles.getProfileOnce(id) }
                            val rtt = when {
                                profile == null -> -1
                                activeProfile -> PingHelper.measureHttpPing(context, profile)
                                else -> PingHelper.measurePing(context, profile.copy(peer = endpoint), binding.provider)
                            }
                            message = if (rtt >= 0) "Доступен ($rtt мс)."
                                else if (activeProfile) "Нет ответа через активный туннель." else "Привязка недоступна."
                        } finally { checking = false }
                    }
                }) { Text(if (checking) "Проверяем привязку…" else "Проверить привязку") }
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
                if (!vkTeamsCreds && vkSignedIn) {
                    LaunchedEffect(details) {
                        vkId = VkCallHashGenerator.resolveAccountId(context)
                    }
                    Text("ID: ${vkId ?: "—"}", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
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
                listOf("wrap" to "WRAP-SRTP", "dtls" to "DTLS-SRTP", "auto" to "Авто"), enabled) {
                scope.launch { store.saveNativeSrtpMode(it) }
            }
            MrttChoice("Транспорт", turn, listOf("tcp" to "TCP", "udp" to "UDP"), enabled) { value ->
                scope.launch { store.saveTurnTransport(value) }
            }

            TransportNetworkOptions(store, enabled)
            key(profileId, provider, serverSelected, teams) {
                val savedWorkers = if (provider == "max") state.maxWorkers else state.vkWorkers
                val limit = when {
                    provider == "max" -> PersonalMax.MAX_WORKERS
                    teams -> SettingsStore.TEAMS_MAX_WORKERS
                    else -> SettingsStore.VK_ACCOUNT_MAX_WORKERS
                }
                val shown = (savedWorkers ?: workers).let { if (teams) SettingsStore.teamsWorkers(it) else it }
                WorkerControls(shown, limit, enabled, step = if (teams) SettingsStore.WORKERS_PER_VK_GROUP else 1) { target ->
                    scope.launch { store.saveTransportWorkers(profileId, provider, target) }
                }
            }

        }

    }

    if (showMaxAuth) {
        MaxOwnerDialog(onSaved = { details.revision++ }, onClose = { showMaxAuth = false })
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
    onSelect: (String) -> Unit,
) {
    var expanded by remember { mutableStateOf(false) }
    Row(Modifier.fillMaxWidth().padding(vertical = 6.dp), verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        Text(title, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.Medium)
        Box(Modifier.weight(1f)) {
            OutlinedButton(onClick = { expanded = true }, enabled = enabled, shape = CircleShape,
                modifier = Modifier.fillMaxWidth().heightIn(min = 44.dp), contentPadding = PaddingValues(horizontal = 8.dp, vertical = 4.dp)) {
                Column(Modifier.weight(1f).padding(start = 5.dp)) {
                    Text(options.firstOrNull { it.first == selected }?.second ?: selected, maxLines = 2, overflow = TextOverflow.Ellipsis)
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
internal val dnsOptions = listOf("operator" to "Оператор", "yandex" to "Яндекс", "cloudflare" to "Cloudflare",
    "google" to "Google", "doh-yandex" to "Яндекс (DoH)", "doh-cloudflare" to "Cloudflare (DoH)",
    "doh-google" to "Google (DoH)") + SettingsStore.EXTRA_DNS.map { (id, dns) -> id to dns.title } + ("custom" to "Свой DNS")

@Composable
private fun MdttDnsChoice(store: SettingsStore, enabled: Boolean) {
    val scope = rememberCoroutineScope()
    val preset by store.mdttDns.collectAsStateWithLifecycle(initialValue = "operator")
    val custom by store.mdttDnsCustom.collectAsStateWithLifecycle(initialValue = "")
    DnsChoice("DNS для MDTT", preset, custom, enabled) { selected, value ->
        scope.launch { store.saveMdttDns(selected, value) }
    }
}

@Composable
private fun TransportNetworkOptions(store: SettingsStore, enabled: Boolean) {
    val scope = rememberCoroutineScope()
    val obfs by store.obfsMode.collectAsStateWithLifecycle(initialValue = "unified")
    val dns by store.goDnsPreset.collectAsStateWithLifecycle(initialValue = "operator")
    val custom by store.goDnsCustom.collectAsStateWithLifecycle(initialValue = "")
    val legacyDoh by store.goDnsDohCustom.collectAsStateWithLifecycle(initialValue = "")
    MrttChoice("Тип медиапотока", obfs, listOf("audio" to "Аудио", "video" to "Видео", "unified" to "Аудио + видео"), enabled) {
        scope.launch { store.saveObfsMode(it) }
    }
    DnsChoice("DNS", if (dns == "doh-custom") "custom" else dns, if (dns == "doh-custom") legacyDoh else custom, enabled) { selected, value ->
        scope.launch { store.saveGoDns(selected, custom = value) }
    }
}

@Composable
private fun DnsChoice(title: String, preset: String, custom: String, enabled: Boolean, save: (String, String?) -> Unit) {
    var editing by remember { mutableStateOf(false) }
    MrttChoice(title, preset, dnsOptions, enabled) {
        if (it == "custom") editing = true else save(it, null)
    }
    if (preset == "custom") {
        TextButton(enabled = enabled, onClick = { editing = true }) { Text("Изменить адрес DNS") }
    }
    if (editing) {
        var input by remember { mutableStateOf(custom) }
        val normalized = SettingsStore.normalizeCustomDns(input)
        MrttDialog(onDismissRequest = { editing = false }, title = { Text(title) }, text = {
            OutlinedTextField(
                value = input, onValueChange = { input = it.take(2048) }, label = { Text("Адреса DNS") },
                supportingText = { Text("IP, udp://, tcp://, tls:// или https://. Несколько адресов через запятую.") },
                modifier = Modifier.fillMaxWidth(), minLines = 2,
            )
        }, confirmButton = {
            Button(enabled = normalized.isNotBlank(), onClick = {
                save("custom", normalized)
                editing = false
            }) { Text("Сохранить") }
        }, dismissButton = { TextButton(onClick = { editing = false }) { Text("Отмена") } })
    }
}

@Composable
internal fun MrttQuickSettings(store: SettingsStore, themeMode: String, onThemeChange: (String) -> Unit, onClose: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val wifi by store.stopOnWifi.collectAsStateWithLifecycle(initialValue = false)
    val logs by store.detailedLogs.collectAsStateWithLifecycle(initialValue = false)
    val switchLogs by store.autoSwitchToLogs.collectAsStateWithLifecycle(initialValue = true)
    val hideAddress by store.hideProfileAddress.collectAsStateWithLifecycle(initialValue = false)
    val probeUrl by store.httpProbeUrl.collectAsStateWithLifecycle(initialValue = SettingsStore.DEFAULT_HTTP_PROBE)
    var showGeo by remember { mutableStateOf(false) }
    var editProbe by remember { mutableStateOf(false) }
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
            MrttChoice("Палитра", palette, listOf("mrtt" to "MRTT", "indigo" to "Индиго", "forest" to "Лес", "espresso" to "Эспрессо", WINTER_PALETTE to "Зима")) {
                scope.launch { store.saveThemePalette(it) }
            }
            MrttToggle("Системные цвета", dynamic) { scope.launch { store.saveDynamicColor(it) } }
            MrttToggle("Автопауза при Wi-Fi", wifi) { scope.launch { store.saveStopOnWifi(it) } }
            MrttToggle("Подробные логи", logs) { scope.launch { store.saveDetailedLogs(it) } }
            MrttToggle("Открывать логи при подключении", switchLogs) { scope.launch { store.saveAutoSwitchToLogs(it) } }
            MrttToggle("Скрывать адреса профилей", hideAddress) { scope.launch { store.saveHideProfileAddress(it) } }
            SettingsAction("Базы GeoIP и GeoSite") { showGeo = true }
            SettingsAction("Адрес HTTP-пинга", probeUrl) { editProbe = true }
            MrttChoice("Интерфейс", role, listOf("admin" to "Владелец", "user" to "Участник")) {
                scope.launch { store.saveInterfaceRole(it) }
            }
            HorizontalDivider()
            SettingsAction("Проект на GitHub") { openMRTTPage(context, "https://github.com/ttrroyy/MRTT") }
        }
    }, confirmButton = {})
    if (showGeo) GeoDatabaseDialog(onClose = { showGeo = false })
    if (editProbe) {
        var address by remember { mutableStateOf(probeUrl) }
        val url = address.trim()
        val valid = runCatching {
            val uri = java.net.URI(url)
            uri.scheme in listOf("https", "http") && !uri.host.isNullOrBlank() && uri.userInfo == null
        }.getOrDefault(false)
        MrttDialog(onDismissRequest = { editProbe = false }, title = { Text("Адрес HTTP-пинга") },
            text = { OutlinedTextField(address, { address = it.take(2048) }, Modifier.fillMaxWidth(), singleLine = true) },
            confirmButton = { Button(enabled = valid, onClick = {
                scope.launch { store.saveHttpProbeUrl(url); editProbe = false }
            }) { Text("Сохранить") } },
            dismissButton = { TextButton(onClick = { address = SettingsStore.DEFAULT_HTTP_PROBE }) { Text("По умолчанию") } })
    }

}

@Composable
private fun SettingsAction(label: String, value: String? = null, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().heightIn(min = 52.dp).clip(MaterialTheme.shapes.medium)
            .clickable(onClick = onClick).padding(vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(label, style = MaterialTheme.typography.bodyLarge)
            if (value != null) Text(
                value, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 2, overflow = TextOverflow.Ellipsis,
            )
        }
        Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null,
            tint = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

@Composable
private fun SettingsField(value: String, onValueChange: (String) -> Unit, label: String, secret: Boolean = false) {
    OutlinedTextField(value, onValueChange, label = { Text(label) }, modifier = Modifier.fillMaxWidth(), singleLine = true,
        visualTransformation = if (secret) PasswordVisualTransformation() else androidx.compose.ui.text.input.VisualTransformation.None)
}

private fun openMRTTPage(context: Context, url: String) {
    runCatching { context.startActivity(Intent(Intent.ACTION_VIEW, Uri.parse(url))) }
}
