package com.mrtt.client.ui

import android.net.Uri
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.spring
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
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.draw.blur
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.IntOffset
import kotlin.math.roundToInt
import androidx.compose.ui.zIndex
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material.icons.filled.Share
import androidx.compose.ui.input.pointer.pointerInput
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
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun MrttProfiles(scanQr: () -> Unit,
    link: String?, onLinkHandled: () -> Unit,
    file: Uri?, onFileHandled: () -> Unit, requestImport: Boolean, onImportHandled: () -> Unit) {
    val context = LocalContext.current
    val store = remember(context) { ProfilesStore(context) }
    val settings = remember(context) { SettingsStore(context) }
    val loadedProfiles by store.profiles.collectAsStateWithLifecycle<List<ConnectionProfile>?>(null)
    val profiles = loadedProfiles.orEmpty()
    val groups by store.groups.collectAsStateWithLifecycle(emptyList())
    val subscriptions by store.subscriptions.collectAsStateWithLifecycle(emptyList())
    val refreshableSubscriptions = subscriptions.filter { it.url.isNotBlank() }
    val active by settings.currentProfileId.collectAsStateWithLifecycle("")
    val hideAddress by settings.hideProfileAddress.collectAsStateWithLifecycle(true)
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
    val pinging = remember { mutableStateMapOf<String, Boolean>() }
    var adding by rememberSaveable { mutableStateOf(false) }
    var addMenu by remember { mutableStateOf(false) }
    var refreshing by remember { mutableStateOf(false) }
    var input by remember { mutableStateOf("") }
    var error by remember { mutableStateOf("") }
    var saving by remember { mutableStateOf(false) }
    var edit by remember { mutableStateOf<ConnectionProfile?>(null) }
    var creating by remember { mutableStateOf(false) }
    var deleting by remember { mutableStateOf<ConnectionProfile?>(null) }
    var sharing by remember { mutableStateOf<ConnectionProfile?>(null) }
    val clipboard = LocalClipboardManager.current
    val listState = rememberLazyListState()
    var draggedId by remember { mutableStateOf<String?>(null) }
    var dragDistance by remember { mutableFloatStateOf(0f) }
    var groupEditor by remember { mutableStateOf<ProfileGroup?>(null) }
    var removeGroup by remember { mutableStateOf<ProfileGroup?>(null) }
    var syncId by remember { mutableStateOf<String?>(null) }
    val sections = listOf(ProfileGroup("", "Профили")) + groups
    val byGroup = profiles.groupBy { it.groupId }

    fun pingProfiles(entries: List<ConnectionProfile>) {
        val batch = entries.filter { it.id !in pinging }
        batch.forEach { pinging[it.id] = true }
        scope.launch {
            try {
                for (profile in batch) {
                    pings[profile.id] = PingHelper.measureHttpPing(context, profile)
                    pinging.remove(profile.id)
                }
            } finally {
                batch.forEach { pinging.remove(it.id) }
            }
        }
    }

    fun dropProfile(profile: ConnectionProfile) {
        val visible = listState.layoutInfo.visibleItemsInfo
        val source = visible.firstOrNull { it.key == "profile:${profile.id}" } ?: return
        val y = source.offset + source.size / 2f + dragDistance
        val target = visible.firstOrNull { it.key != source.key && y >= it.offset && y < it.offset + it.size } ?: return
        val targetKey = target.key as? String ?: return
        val targetProfile = if (targetKey.startsWith("profile:")) profiles.firstOrNull { it.id == targetKey.removePrefix("profile:") } else null
        val destination = targetProfile?.groupId ?: when {
            targetKey == "heading" -> ""
            targetKey.startsWith("group:") -> targetKey.removePrefix("group:")
            else -> return
        }
        scope.launch {
            if (destination != profile.groupId && !store.moveLocalProfile(profile.id, destination)) {
                snack.showSnackbar("Профиль обновляется из подписки и остаётся в ней")
                return@launch
            }
            if (targetProfile != null) {
                val order = byGroup[destination].orEmpty().map { it.id }.toMutableList()
                val targetIndex = order.indexOf(targetProfile.id)
                order.remove(profile.id)
                order.add(targetIndex.coerceIn(0, order.size), profile.id)
                store.reorderProfiles(order)
            }
        }
    }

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
            if (text.startsWith(LegacyMrttLink.SUBSCRIPTION_SCHEME, true) || imported.profiles.size > 1) {
                val subscription = store.addEmbeddedSubscription(imported)
                input = ""
                adding = false
                snack.showSnackbar("Подписка добавлена: ${subscription.name}")
                return
            }
            imported.profiles.forEach { store.saveProfile(it) }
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
        LazyColumn(state = listState, contentPadding = PaddingValues(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 32.dp)) {
            item(key = "heading") {
                val panel = if (byGroup[""].isNullOrEmpty()) Modifier.mrttGlass(shape)
                    else Modifier.background(listFill, RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp))
                Column(Modifier.fillMaxWidth().then(panel).padding(18.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        Text("Профили", Modifier.weight(1f), style = MaterialTheme.typography.titleMedium)
                        IconButton(enabled = refreshableSubscriptions.isNotEmpty() && !refreshing && !saving && syncId == null, onClick = {
                            refreshing = true
                            scope.launch {
                                try {
                                    val count = refreshableSubscriptions.count { store.refreshSubscription(it.id).isSuccess }
                                    snack.showSnackbar("Обновлено подписок: $count из ${refreshableSubscriptions.size}")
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
                                    creating = true
                                    edit = ConnectionProfile(java.util.UUID.randomUUID().toString(), "", "", "", 9, 9000, "")
                                })
                                DropdownMenuItem(text = { Text("Создать группу") }, onClick = {
                                    addMenu = false
                                    groupEditor = ProfileGroup(java.util.UUID.randomUUID().toString(), "")
                                })
                                DropdownMenuItem(text = { Text("Сканировать QR-код") }, onClick = {
                                    addMenu = false; scanQr()
                                })
                                DropdownMenuItem(text = { Text("Открыть файл") }, onClick = {
                                    addMenu = false; openFile.launch(arrayOf("application/json", "text/*", "application/octet-stream"))
                                })
                            }
                        }
                        if (!byGroup[""].isNullOrEmpty()) IconButton(enabled = pinging.isEmpty(),
                            onClick = { pingProfiles(byGroup[""].orEmpty()) }) {
                            Icon(Icons.Filled.Bolt, "Проверить пинг основной группы")
                        }
                    }
                    if (loadedProfiles != null && profiles.isEmpty()) Text(
                        "Профилей пока нет. Нажмите +, чтобы добавить.",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
                    )
                }
            }
            sections.forEach { group ->
                val id = group.id
                val entries = byGroup[id].orEmpty()
                val subscription = subscriptions.firstOrNull { it.groupId == id }
                if (id.isNotBlank()) item(key = "group:$id") {
                    var expanded by remember { mutableStateOf(false) }
                    Row(Modifier.fillMaxWidth().padding(top = 12.dp)
                        .background(listFill, if (entries.isEmpty()) shape else RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp))
                        .padding(start = 18.dp, end = 6.dp),
                        verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f).padding(vertical = 8.dp)) {
                            Text(group.name, style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            Text(if (subscription != null) "Подписка" else "Группа", style = MaterialTheme.typography.bodySmall)
                        }
                        if (subscription != null && subscription.url.isNotBlank()) IconButton(enabled = syncId == null && !refreshing, onClick = {
                            syncId = subscription.id
                            scope.launch {
                                try {
                                    val result = store.refreshSubscription(subscription.id)
                                    if (result.isFailure) snack.showSnackbar(result.exceptionOrNull()?.message ?: "Не удалось обновить подписку")
                                } finally { syncId = null }
                            }
                        }) {
                            if (syncId == subscription.id) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                            else Icon(Icons.Filled.Refresh, "Обновить подписку")
                        }
                        IconButton(enabled = entries.isNotEmpty() && pinging.isEmpty(), onClick = { pingProfiles(entries) }) {
                            Icon(Icons.Filled.Bolt, "Проверить пинг")
                        }
                        Box {
                            IconButton(onClick = { expanded = true }) { Icon(Icons.Filled.MoreVert, "Действия") }
                            MrttMenu(expanded, onDismissRequest = { expanded = false }) {
                                if (subscription == null) DropdownMenuItem(text = { Text("Переименовать") }, onClick = {
                                    expanded = false
                                    groupEditor = group
                                })
                                DropdownMenuItem(text = { Text(if (subscription == null) "Удалить группу" else "Удалить подписку") },
                                    onClick = { expanded = false; removeGroup = group })
                            }
                        }
                    }
                }
                items(entries, key = { "profile:${it.id}" }) { profile ->
                    MrttProfileRow(profile, profile.id == active, profile.id in ownerProfiles, hideAddress, pings[profile.id], profile.id in pinging, listFill, Modifier
                            .zIndex(if (draggedId == profile.id) 1f else 0f)
                            .graphicsLayer { translationY = if (draggedId == profile.id) dragDistance else 0f }
                            .background(listFill)
                            .pointerInput(profile.id, sections, profiles) {
                                detectDragGesturesAfterLongPress(
                                    onDragStart = { draggedId = profile.id; dragDistance = 0f },
                                    onDrag = { change, amount -> change.consume(); dragDistance += amount.y },
                                    onDragEnd = { dropProfile(profile); draggedId = null; dragDistance = 0f },
                                    onDragCancel = { draggedId = null; dragDistance = 0f },
                                )
                            },
                        onSelect = {
                            scope.launch {
                                if (settings.currentProfileId.first() != profile.id) {
                                    store.applyProfile(context, profile.id)
                                    if (TunnelManager.running.value || TunnelManager.isConnecting.value ||
                                        TunnelManager.isReconnecting.value) TunnelControl.switchProfile(context, profile.id)
                                }
                            }
                        },
                        onPing = { pingProfiles(listOf(profile)) },
                        onShare = { sharing = profile }, onEdit = { creating = false; edit = profile },
                        onDelete = { deleting = profile })

                }
                if (entries.isNotEmpty()) item(key = "bottom:$id") {
                    Spacer(Modifier.fillMaxWidth().height(12.dp)
                        .background(listFill, RoundedCornerShape(bottomStart = 28.dp, bottomEnd = 28.dp)))
                }
            }
        }
        SnackbarHost(snack, Modifier.align(Alignment.BottomCenter))
    }

    groupEditor?.let { group ->
        var name by remember(group.id) { mutableStateOf(group.name) }
        MrttDialog(onDismissRequest = { groupEditor = null },
            title = { Text(if (group.name.isBlank()) "Новая группа" else "Название группы") },
            text = { OutlinedTextField(name, { name = it.take(100) }, singleLine = true) },
            confirmButton = { Button(enabled = name.isNotBlank(), onClick = {
                scope.launch { store.saveGroup(group.copy(name = name.trim())); groupEditor = null }
            }) { Text("Сохранить") } },
            dismissButton = { TextButton(onClick = { groupEditor = null }) { Text("Отмена") } })
    }
    removeGroup?.let { group ->
        val subscription = subscriptions.firstOrNull { it.groupId == group.id }
        MrttDialog(onDismissRequest = { removeGroup = null },
            title = { Text(if (subscription == null) "Удалить группу?" else "Удалить подписку из приложения?") },
            text = { Text(if (subscription == null) "Профили вернутся в основную группу." else group.name) },
            confirmButton = { Button(onClick = {
                scope.launch {
                    if (subscription == null) store.removeLocalGroup(group.id) else store.deleteSubscription(subscription.id)
                    removeGroup = null
                }
            }) { Text("Удалить") } },
            dismissButton = { TextButton(onClick = { removeGroup = null }) { Text("Отмена") } })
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
                else -> "Данные профиля"
            })
        }, text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(name, { name = it.take(100) }, label = { Text("Название") }, singleLine = true, shape = CircleShape)
                OutlinedTextField(peer, { peer = it.filterNot(Char::isWhitespace).take(270) }, enabled = canChangePeer,
                        label = { Text("Адрес сервера") }, singleLine = true, shape = CircleShape)
                    if (peer != profile.peer && profile.serverAccess.isNotBlank()) {
                        Text("Для нового адреса потребуется новая серверная привязка.")
                    }
                    OutlinedTextField(password, { password = it.take(256) }, label = { Text("Пароль подключения") }, singleLine = true,
                        shape = CircleShape, visualTransformation = androidx.compose.ui.text.input.PasswordVisualTransformation())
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
private fun MrttProfileRow(profile: ConnectionProfile, active: Boolean, owner: Boolean, hideAddress: Boolean, ping: Long?, pinging: Boolean, fill: androidx.compose.ui.graphics.Color, modifier: Modifier, onSelect: () -> Unit, onPing: () -> Unit,
    onShare: () -> Unit, onEdit: () -> Unit, onDelete: () -> Unit) {
    val colors = MaterialTheme.colorScheme
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val shareWidth = with(density) { 96.dp.toPx() }
    val deleteWidth = with(density) { 56.dp.toPx() }
    val offset = remember(profile.id) { Animatable(0f) }
    var dragOffset by remember(profile.id) { mutableStateOf<Float?>(null) }
    var animation by remember(profile.id) { mutableStateOf<kotlinx.coroutines.Job?>(null) }
    var openSide by remember(profile.id) { mutableIntStateOf(0) }

    fun settle(side: Int) {
        animation?.cancel()
        openSide = side
        val from = dragOffset ?: offset.value
        val target = when (side) {
            1 -> shareWidth
            -1 -> -deleteWidth
            else -> 0f
        }
        animation = scope.launch {
            offset.snapTo(from)
            dragOffset = null
            offset.animateTo(target, spring(stiffness = 700f, dampingRatio = 1f))
        }
    }

    val visibleOffset = dragOffset ?: offset.value
    Box(modifier.fillMaxWidth().clipToBounds()) {
        if (visibleOffset > 0) Row(
            Modifier.align(androidx.compose.ui.AbsoluteAlignment.CenterLeft).width(96.dp)
                .background(colors.surfaceContainerHigh, RoundedCornerShape(14.dp)),
            horizontalArrangement = Arrangement.Center,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            IconButton(enabled = openSide == 1, onClick = { settle(0); onShare() }) {
                Icon(Icons.Filled.Share, "Поделиться профилем")
            }
            IconButton(enabled = openSide == 1, onClick = { settle(0); onEdit() }) {
                Icon(Icons.Filled.Edit, "Изменить профиль")
            }
        }
        if (visibleOffset < 0) Box(
            Modifier.align(androidx.compose.ui.AbsoluteAlignment.CenterRight).width(56.dp)
                .background(colors.surfaceContainerHigh, RoundedCornerShape(14.dp)),
            contentAlignment = Alignment.Center,
        ) {
            IconButton(enabled = openSide == -1, onClick = { settle(0); onDelete() }) {
                Icon(Icons.Filled.DeleteOutline, "Удалить профиль")
            }
        }
        Row(Modifier.fillMaxWidth().absoluteOffset { IntOffset((dragOffset ?: offset.value).roundToInt(), 0) }
            .background(fill)
            .pointerInput(profile.id, shareWidth, deleteWidth) {
                detectHorizontalDragGestures(
                    onDragStart = {
                        animation?.cancel()
                        dragOffset = dragOffset ?: offset.value
                    },
                    onHorizontalDrag = { change, amount ->
                        change.consume()
                        dragOffset = ((dragOffset ?: offset.value) + amount).coerceIn(-deleteWidth, shareWidth)
                    },
                    onDragEnd = {
                        val value = dragOffset ?: offset.value
                        settle(when {
                            value >= shareWidth / 2f -> 1
                            value <= -deleteWidth / 2f -> -1
                            else -> 0
                        })
                    },
                    onDragCancel = { settle(openSide) },
                )
            }
            .clickable {
                if (openSide == 0) onSelect() else settle(0)
            }
            .padding(start = 18.dp, end = 12.dp, top = 4.dp, bottom = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Icon(if (active) Icons.Filled.CheckCircle else Icons.Outlined.Circle,
                contentDescription = if (active) "Активный профиль" else null,
                tint = if (active) colors.primary else colors.onSurfaceVariant, modifier = Modifier.size(22.dp))
            Column(Modifier.weight(1f).padding(start = 10.dp)) {
                Text(profile.name, fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                    maxLines = 1, overflow = TextOverflow.Ellipsis)
                Row {
                    if (owner) Text("Главный профиль · ", style = MaterialTheme.typography.bodySmall, color = colors.primary)
                    Text(
                        if (hideAddress && android.os.Build.VERSION.SDK_INT < 31) "••••••••" else profile.peer,
                        style = MaterialTheme.typography.bodySmall,
                        modifier = if (hideAddress) Modifier.blur(7.dp).clearAndSetSemantics {} else Modifier,
                        color = if (owner) colors.primary else colors.onSurfaceVariant,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            if (!pinging && ping != null) Text(if (ping < 0) "нет ответа" else "$ping мс", style = MaterialTheme.typography.labelMedium,
                color = if (ping < 0) colors.error else colors.onSurfaceVariant)
            IconButton(enabled = !pinging && openSide == 0, onClick = onPing) {
                if (pinging) CircularProgressIndicator(Modifier.size(20.dp), strokeWidth = 2.dp)
                else Icon(Icons.Filled.Bolt, "Проверить пинг профиля")
            }
        }
    }
}
