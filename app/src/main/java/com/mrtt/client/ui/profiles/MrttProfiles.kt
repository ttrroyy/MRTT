package com.mrtt.client.ui

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.clickable
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.ChevronRight
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.Bolt
import androidx.compose.material.icons.outlined.Circle
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mrtt.client.*
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun MrttProfiles(onOpened: () -> Unit, onTransport: () -> Unit, scanQr: () -> Unit,
    link: String?, onLinkHandled: () -> Unit,
    file: Uri?, onFileHandled: () -> Unit, requestImport: Boolean, onImportHandled: () -> Unit) {
    val context = LocalContext.current
    val store = remember(context) { ProfilesStore(context) }
    val settings = remember(context) { SettingsStore(context) }
    val loadedProfiles by store.profiles.collectAsStateWithLifecycle<List<ConnectionProfile>?>(null)
    val profiles = loadedProfiles.orEmpty()
    val groups by store.groups.collectAsStateWithLifecycle(emptyList())
    val subscriptions by store.subscriptions.collectAsStateWithLifecycle(emptyList())
    val active by settings.currentProfileId.collectAsStateWithLifecycle("")
    val servers by remember(context) { ServersStore(context).servers }.collectAsStateWithLifecycle(emptyList())
    // Главный профиль — подключение с паролем владельца своего сервера.
    val ownerProfiles = remember(profiles, servers) {
        profiles.filter { profile -> servers.any { it.adminPassword.isNotBlank() && it.adminPassword == profile.password &&
            PeerAddress.host(profile.peer) == PeerAddress.host(it.ip) } }.map { it.id }.toSet()
    }
    val running by TunnelManager.running.collectAsStateWithLifecycle()
    val connecting by TunnelManager.isConnecting.collectAsStateWithLifecycle()
    val scope = rememberCoroutineScope()
    val snack = remember { SnackbarHostState() }
    val pings = remember { mutableStateMapOf<String, Long>() }
    var pinging by remember { mutableStateOf(false) }
    var adding by rememberSaveable { mutableStateOf(false) }
    var addMenu by remember { mutableStateOf(false) }
    var refreshing by remember { mutableStateOf(false) }
    var input by remember { mutableStateOf("") }
    var error by remember { mutableStateOf("") }
    var saving by remember { mutableStateOf(false) }
    var edit by remember { mutableStateOf<ConnectionProfile?>(null) }
    var creating by remember { mutableStateOf(false) }
    var rename by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf<ConnectionProfile?>(null) }
    var sharing by remember { mutableStateOf<ConnectionProfile?>(null) }
    val clipboard = LocalClipboardManager.current

    suspend fun importText(raw: String) {
        val text = raw.trim()
        if (saving || text.isEmpty()) return
        saving = true
        try {
            if (SubscriptionImport.isRemoteURL(text)) {
                val subscription = store.addSubscription(text).getOrThrow()
                input = ""
                adding = false
                snack.showSnackbar("Подписка добавлена: ${subscription.name}")
                return
            }
            val imported = withContext(Dispatchers.IO) { SubscriptionImport.parsePayload(text) }
                ?: kotlin.error("В переданных данных нет совместимых профилей MRTT.")
            val group = if (text.startsWith(LegacyMrttLink.SUBSCRIPTION_SCHEME, true) || imported.profiles.size > 1)
                store.resolveGroupIdForImport(imported.subscriptionName?.takeIf(String::isNotBlank) ?: "Подписка MRTT") else ""
            imported.profiles.forEach { store.saveProfile(it.copy(groupId = group)) }
            input = ""
            adding = false
            if (!running && !connecting && imported.profiles.size == 1) {
                store.applyProfile(context, imported.profiles.first().id)
            }
            snack.showSnackbar("Добавлено профилей: ${imported.profiles.size}")
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            error = e.message ?: "Не удалось импортировать профиль."
            adding = true
        } finally {
            saving = false
        }
    }

    suspend fun importFile(uri: Uri) {
        val text = withContext(Dispatchers.IO) {
            runCatching {
                context.contentResolver.openInputStream(uri)?.bufferedReader()?.use { reader ->
                    val buffer = CharArray(4096)
                    val result = StringBuilder()
                    while (result.length <= 512_000) {
                        val count = reader.read(buffer)
                        if (count < 0) break
                        result.append(buffer, 0, count)
                    }
                    result.toString().takeIf { it.length <= 512_000 }
                }
            }.getOrNull()
        }
        if (text.isNullOrBlank()) snack.showSnackbar("Не удалось прочитать конфиг.")
        else importText(text)
    }
    val openFile = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) scope.launch { importFile(uri) }
    }

    LaunchedEffect(link, file, requestImport) {
        when {
            link != null -> {
                input = link
                onLinkHandled()
                scope.launch { importText(link) }
            }
            file != null -> {
                onFileHandled()
                scope.launch { importFile(file) }
            }
            requestImport -> { addMenu = true; onImportHandled() }
        }
    }

    val shape = MaterialTheme.shapes.large
    val colors = MaterialTheme.colorScheme
    val listFill = colors.surfaceContainerLow
    Box(Modifier.fillMaxSize()) {
        LazyColumn(contentPadding = PaddingValues(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 32.dp)) {
            item(key = "heading") {
                val panel = if (profiles.isEmpty()) Modifier.mrttGlass(shape)
                    else Modifier.background(listFill, RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp))
                Column(Modifier.fillMaxWidth().then(panel).padding(18.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("Профили", Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                        IconButton(enabled = subscriptions.isNotEmpty() && !refreshing && !saving, onClick = {
                            refreshing = true
                            scope.launch {
                                try {
                                    val count = subscriptions.count { store.refreshSubscription(it.id).isSuccess }
                                    snack.showSnackbar("Обновлено подписок: $count из ${subscriptions.size}")
                                } finally { refreshing = false }
                            }
                        }) {
                            if (refreshing) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                            else Icon(Icons.Filled.Refresh, "Обновить все подписки")
                        }
                        Box {
                            IconButton(enabled = !saving && !refreshing, onClick = { addMenu = true }) {
                                Icon(Icons.Filled.Add, "Добавить профиль или подписку")
                            }
                            MrttMenu(expanded = addMenu, onDismissRequest = { addMenu = false }) {
                                DropdownMenuItem(text = { Text("Добавить из буфера") }, onClick = {
                                    addMenu = false
                                    input = clipboard.getText()?.text.orEmpty()
                                    scope.launch {
                                        if (input.isBlank()) snack.showSnackbar("В буфере обмена пусто")
                                        else importText(input)
                                    }
                                })
                                DropdownMenuItem(text = { Text("Ввести ссылку или конфиг") }, onClick = {
                                    addMenu = false; error = ""; input = ""; adding = true
                                })
                                DropdownMenuItem(text = { Text("Создать вручную") }, onClick = {
                                    addMenu = false
                                    rename = false
                                    creating = true
                                    edit = ConnectionProfile(java.util.UUID.randomUUID().toString(), "", "", "", 9, 9000, "")
                                })
                                DropdownMenuItem(text = { Text("Сканировать QR-код") }, onClick = {
                                    addMenu = false; scanQr()
                                })
                                DropdownMenuItem(text = { Text("Открыть файл") }, onClick = {
                                    addMenu = false; openFile.launch(arrayOf("application/json", "text/*", "application/octet-stream"))
                                })
                            }
                        }
                        if (profiles.isNotEmpty()) IconButton(enabled = !pinging, onClick = {
                            val snapshot = profiles
                            scope.launch {
                                pinging = true
                                pings.clear()
                                try { for (profile in snapshot) pings[profile.id] = PingHelper.measurePing(context, profile) }
                                finally { pinging = false }
                            }
                        }) {
                            if (pinging) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                            else Icon(Icons.Filled.Bolt, "Проверить пинг профилей")
                        }
                    }
                    if (loadedProfiles != null && profiles.isEmpty()) Text(
                        "Профилей пока нет. Нажмите +, чтобы добавить.",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
            profiles.groupBy { it.groupId }.forEach { (id, entries) ->
                val label = groups.firstOrNull { it.id == id }?.name
                if (!label.isNullOrBlank()) item(key = "group:$id") {
                    Text(label, Modifier.fillMaxWidth().background(listFill).padding(start = 18.dp, top = 12.dp, bottom = 4.dp),
                        style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
                items(entries, key = { "profile:${it.id}" }) { profile ->
                    fun openProfile(destination: () -> Unit) {
                        scope.launch {
                            if (active == profile.id) destination()
                            else if (running || connecting) snack.showSnackbar("Отключитесь, чтобы сменить профиль")
                            else { store.applyProfile(context, profile.id); destination() }
                        }
                    }
                    MrttProfileRow(profile, profile.id == active, profile.id in ownerProfiles, pings[profile.id], Modifier.background(listFill),
                        onSelect = { openProfile(onOpened) }, onTransport = { openProfile(onTransport) },
                        onShare = { sharing = profile }, onRename = { creating = false; rename = true; edit = profile },
                        onEdit = { creating = false; rename = false; edit = profile }, onDelete = { deleting = profile })
                }
            }
            if (profiles.isNotEmpty()) item(key = "profiles-bottom") {
                Spacer(Modifier.fillMaxWidth().height(16.dp)
                    .background(listFill, RoundedCornerShape(bottomStart = 28.dp, bottomEnd = 28.dp)))
            }
        }
        SnackbarHost(snack, Modifier.align(Alignment.BottomCenter))
    }

    if (adding) MrttDialog(onDismissRequest = { if (!saving) { adding = false; error = "" } },
        title = { Text("Добавить профиль", fontWeight = FontWeight.Bold) }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(input, { input = it.take(512_000); error = "" }, Modifier.fillMaxWidth(),
                    label = { Text("Конфиг или ссылка на подписку", maxLines = 1, overflow = TextOverflow.Ellipsis) },
                    minLines = 2, maxLines = 5, shape = MaterialTheme.shapes.small)
                if (error.isNotBlank()) Text(error, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            }
        }, confirmButton = {
            Button(enabled = !saving && input.isNotBlank(), onClick = {
                val text = input.trim()
                scope.launch { importText(text) }
            }) { Text("Добавить") }
        }, dismissButton = { OutlinedButton(enabled = !saving, onClick = { adding = false; error = "" }) { Text("Отмена") } })

    edit?.let { profile ->
        var name by remember(profile.id) { mutableStateOf(profile.name) }
        var peer by remember(profile.id) { mutableStateOf(profile.peer) }
        var password by remember(profile.id) { mutableStateOf(profile.password) }
        var canChangePeer by remember(profile.id) { mutableStateOf(false) }
        LaunchedEffect(profile.id) { canChangePeer = creating || !TurnBindings(context).hasBinding(profile.id, profile.peer) }
        MrttDialog(onDismissRequest = { edit = null }, title = {
            Text(when {
                creating -> "Создать профиль"
                rename -> "Переименовать"
                else -> "Данные профиля"
            })
        }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(name, { name = it.take(100) }, label = { Text("Название") }, singleLine = true, shape = CircleShape)
                if (!rename) {
                    OutlinedTextField(peer, { peer = it.filterNot(Char::isWhitespace).take(270) }, enabled = canChangePeer,
                        label = { Text("Адрес сервера") }, singleLine = true, shape = CircleShape)
                    if (peer != profile.peer && profile.serverAccess.isNotBlank()) {
                        Text("Для нового адреса потребуется новая серверная привязка.")
                    }
                    OutlinedTextField(password, { password = it.take(256) }, label = { Text("Пароль подключения") }, singleLine = true,
                        shape = CircleShape, visualTransformation = androidx.compose.ui.text.input.PasswordVisualTransformation())
                }
            }
        }, confirmButton = {
            Button(enabled = name.isNotBlank() && peer.isNotBlank() && password.none { it == '|' || it.isISOControl() }, onClick = {
                scope.launch {
                    store.saveProfile(profile.copy(name = name.trim(), peer = peer, password = password))
                    if (profile.id == active && !running && !connecting) store.applyProfile(context, profile.id)
                    edit = null
                }
            }) { Text("Сохранить") }
        }, dismissButton = { OutlinedButton(onClick = { edit = null }) { Text("Отмена") } })
    }
    deleting?.let { profile ->
        MrttDialog(onDismissRequest = { deleting = null }, title = { Text("Удалить профиль") },
            text = { Text("Удалить «${profile.name}» из приложения? На сервере конфиг останется.") },
            confirmButton = { Button(onClick = { scope.launch { store.deleteProfile(profile.id); deleting = null } }) { Text("Удалить") } },
            dismissButton = { OutlinedButton(onClick = { deleting = null }) { Text("Отмена") } })
    }
    sharing?.let { ExportProfileSheet(it, onDismissRequest = { sharing = null }) }
}

@Composable
private fun MrttProfileRow(profile: ConnectionProfile, active: Boolean, owner: Boolean, ping: Long?, modifier: Modifier, onSelect: () -> Unit, onTransport: () -> Unit,
    onShare: () -> Unit, onRename: () -> Unit, onEdit: () -> Unit, onDelete: () -> Unit) {
    var menu by remember { mutableStateOf(false) }
    val colors = MaterialTheme.colorScheme
    Row(modifier.fillMaxWidth().clickable(onClick = onSelect).padding(start = 18.dp, end = 12.dp, top = 4.dp, bottom = 4.dp),
        verticalAlignment = Alignment.CenterVertically) {
        Icon(if (active) Icons.Filled.CheckCircle else Icons.Outlined.Circle,
            contentDescription = if (active) "Активный профиль" else null,
            tint = if (active) colors.primary else colors.onSurfaceVariant, modifier = Modifier.size(22.dp))
        Column(Modifier.weight(1f).padding(start = 10.dp)) {
            Text(profile.name, fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(if (owner) "Главный профиль · ${profile.peer}" else profile.peer, style = MaterialTheme.typography.bodySmall,
                color = if (owner) colors.primary else colors.onSurfaceVariant, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (ping != null) Text(if (ping < 0) "нет ответа" else "$ping мс", style = MaterialTheme.typography.labelMedium,
            color = if (ping < 0) colors.error else colors.onSurfaceVariant)
        Box {
            IconButton(onClick = { menu = true }) { Icon(Icons.Filled.MoreVert, "Действия с профилем") }
            MrttMenu(expanded = menu, onDismissRequest = { menu = false }) {
                listOf("Поделиться: ссылка и QR" to onShare, "Изменить данные" to onEdit,
                    "Переименовать" to onRename, "Удалить" to onDelete).forEach { (label, action) ->
                    DropdownMenuItem(text = { Text(label) }, onClick = { menu = false; action() })
                }
            }
        }
        IconButton(onClick = onTransport) { Icon(Icons.Filled.ChevronRight, "Открыть транспорт профиля") }
    }
}
