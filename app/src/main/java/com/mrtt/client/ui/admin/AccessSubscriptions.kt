package com.mrtt.client.ui

import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.DeleteOutline
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.mrtt.client.AdminApiClient
import com.mrtt.client.LegacyMrttLink
import com.mrtt.client.ManagedServer
import com.mrtt.client.SecureStringStore
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

private data class AccessSubscription(
    val id: String,
    val name: String,
    val sources: Set<String>,
    val accounts: Map<String, String> = emptyMap(),
    val provider: String = "vk",
    val members: List<AdminApiClient.AdminPassword> = emptyList(),
    val enabled: Boolean = true,
    val legacy: Boolean = false,
    val groupId: String = "",
    val maxDevices: Int = 0,
    val expiresAt: Long? = null,
)

private fun JSONObject.strings(name: String): Map<String, String> = optJSONObject(name)?.let { obj ->
    obj.keys().asSequence().associateWith(obj::getString)
}.orEmpty()

private suspend fun ManagedServer.subscriptions(body: JSONObject? = null): List<AccessSubscription> {
    AdminApiClient.configureServer(ip, apiPort, adminCertPin)
    val result = AdminApiClient.manage(ip, apiPort, adminApiToken, "/admin/subscriptions", body)
    val reply = when (result) {
        is AdminApiClient.Result.Success -> result.value
        is AdminApiClient.Result.Failure -> error(result.message)
    }.getJSONArray("subscriptions")
    return List(reply.length()) { index ->
        val item = reply.getJSONObject(index)
        val members = item.getJSONArray("members")
        val configs = List(members.length(), members::getJSONObject)
        AccessSubscription(item.getString("id"), item.getString("name"),
            configs.map { it.getString("source") }.toSet(), item.strings("accounts"),
            item.optString("provider", "vk"), configs.map(AdminApiClient::parsePassword), item.getBoolean("enabled"),
            groupId = item.optString("group_id"), maxDevices = item.optInt("max_devices"),
            expiresAt = item.optLong("expires_at").takeUnless { item.isNull("expires_at") })
    }.sortedBy { it.name.lowercase() }
}

private fun AccessSubscription.request(operation: String) = JSONObject()
    .put("op", operation).put("id", id).put("name", name).put("sources", JSONArray(sources.toList()))
    .put("accounts", JSONObject(accounts)).put("provider", provider).put("enabled", enabled)
    .put("group_id", groupId)

@Composable
internal fun AccessSubscriptions(server: ManagedServer, profiles: List<AdminApiClient.AdminPassword>, exits: ExitState,
    createOnEntry: Boolean, onCreateOpened: () -> Unit, onChanged: () -> Unit, modifier: Modifier) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var subscriptions by remember(server.id) { mutableStateOf<List<AccessSubscription>?>(null) }
    var previousSubscriptions by remember(server.id) { mutableStateOf<List<AccessSubscription>>(emptyList()) }
    var editing by remember(server.id) { mutableStateOf<AccessSubscription?>(null) }
    var details by remember(server.id) { mutableStateOf<AccessSubscription?>(null) }
    var deleting by remember(server.id) { mutableStateOf<AccessSubscription?>(null) }
    var routingGroups by remember(server.id) { mutableStateOf<List<GroupData>>(emptyList()) }
    var bulk by remember(server.id) { mutableStateOf(false) }
    var message by remember(server.id) { mutableStateOf("") }
    var saving by remember(server.id) { mutableStateOf(false) }
    val legacyStore = remember(context) {
        context.getSharedPreferences("managed_subscriptions", android.content.Context.MODE_PRIVATE)
    }

    fun perform(block: suspend () -> Unit) {
        if (saving) return
        saving = true
        message = ""
        scope.launch {
            try { block() }
            catch (e: CancellationException) { throw e }
            catch (e: Exception) { message = e.message ?: "Не удалось выполнить операцию." }
            finally { saving = false }
        }
    }

    suspend fun applyDefaults(subscription: AccessSubscription) {
        for (entry in subscription.members) {
            val secondsLeft = entry.expiresAt - System.currentTimeMillis() / 1000
            val days = if (entry.expiresAt == 0L) 365 else ((secondsLeft + 86_399) / 86_400).coerceIn(1, 365).toInt()
            bindConfigAccounts(context, server, subscription.accounts, days, entry.password)
            setConfigDefaultProvider(context, server, entry.password, subscription.provider)
        }
    }

    LaunchedEffect(server.id) {
        try {
            previousSubscriptions = withContext(Dispatchers.IO) {
                val saved = legacyStore.getString(server.id, null) ?: return@withContext emptyList()
                val items = JSONArray(checkNotNull(SecureStringStore(context).decrypt(saved)))
                List(items.length()) { index ->
                    val item = items.getJSONObject(index)
                    val members = item.getJSONArray("members")
                    AccessSubscription(item.getString("id"), item.getString("name"),
                        List(members.length(), members::getString).toSet(), item.strings("accounts"),
                        item.optString("provider", "vk"), legacy = true)
                }
            }
        } catch (e: CancellationException) { throw e }
        catch (_: Exception) { message = "Не удалось прочитать старые подписки." }
        try { subscriptions = server.subscriptions() }
        catch (e: CancellationException) { throw e }
        catch (e: Exception) { message = e.message ?: "Не удалось загрузить подписки." }
    }
    LaunchedEffect(server.id, editing?.id) {
        if (editing != null) {
            when (val result = AdminApiClient.manage(server.ip, server.apiPort, server.adminApiToken, "/admin/groups")) {
                is AdminApiClient.Result.Success -> routingGroups = parseServerGroups(result.value)
                is AdminApiClient.Result.Failure -> routingGroups = emptyList()
            }
        }
    }
    LaunchedEffect(createOnEntry, subscriptions != null) {
        if (createOnEntry && subscriptions != null) {
            editing = AccessSubscription(UUID.randomUUID().toString(), "", emptySet())
            onCreateOpened()
        }
    }

    LazyColumn(modifier, contentPadding = PaddingValues(20.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
        if (message.isNotBlank()) item { Text(message, color = MaterialTheme.colorScheme.error) }
        if (subscriptions == null && message.isNotBlank()) item {
            OutlinedButton(onClick = { perform { subscriptions = server.subscriptions() } }) { Text("Повторить") }
        }
        if (!subscriptions.isNullOrEmpty()) item {
            OutlinedButton(enabled = !saving, onClick = { bulk = true }) { Text("Настройки всех подписок") }
        }
        val managed = subscriptions.orEmpty()
        items(managed + previousSubscriptions.filter { old -> managed.none { it.id == old.id } }, key = { it.id }) { subscription ->
            AppSectionCard(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f).clickable(enabled = !subscription.legacy) { details = subscription }) {
                        Text(subscription.name, style = MaterialTheme.typography.titleMedium)
                        Text(if (subscription.legacy) "Переиздать с отдельными ключами" else "Конфигов · ${subscription.members.size}",
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    if (!subscription.legacy) Switch(subscription.enabled, enabled = !saving, onCheckedChange = { enabled ->
                        perform {
                            subscriptions = server.subscriptions(subscription.copy(enabled = enabled).request("enable"))
                        }
                    })
                    IconButton(enabled = !saving && subscriptions != null, onClick = { editing = subscription }) {
                        Icon(Icons.Filled.Edit, if (subscription.legacy) "Переиздать подписку" else "Редактировать подписку")
                    }
                    if (!subscription.legacy) IconButton(enabled = !saving, onClick = { deleting = subscription }) {
                        Icon(Icons.Filled.DeleteOutline, "Удалить подписку")
                    }
                }
            }
        }
        if (managed.isEmpty() && previousSubscriptions.isEmpty() && subscriptions != null) item { Text("Подписок пока нет") }
    }

    if (bulk) {
        var accounts by remember { mutableStateOf<Map<String, String>>(emptyMap()) }
        var provider by remember { mutableStateOf("vk") }
        MrttDialog(onDismissRequest = { if (!saving) bulk = false }, title = { Text("Для всех подписок") },
            text = { AccountSlots(server, accounts, provider, !saving, { accounts = it }, { provider = it }) },
            confirmButton = {
                Button(enabled = !saving, onClick = {
                    perform {
                        for (subscription in subscriptions.orEmpty()) {
                            val updated = subscription.copy(accounts = accounts, provider = provider)
                            applyDefaults(updated)
                            subscriptions = server.subscriptions(updated.request("defaults"))
                        }
                        bulk = false
                        onChanged()
                    }
                }) { Text("Применить") }
            },
            dismissButton = { TextButton(enabled = !saving, onClick = { bulk = false }) { Text("Отмена") } })
    }

    editing?.let { initial ->
        key(initial.id) {
            var name by remember { mutableStateOf(initial.name) }
            var sources by remember { mutableStateOf(initial.sources) }
            var accounts by remember { mutableStateOf(initial.accounts) }
            var provider by remember { mutableStateOf(initial.provider) }
            var exit by remember { mutableStateOf<String?>(null) }
            var groupId by remember { mutableStateOf(initial.groupId) }
            var deviceLimit by remember { mutableStateOf(initial.maxDevices.toString()) }
            var daysInput by remember { mutableStateOf("") }
            val maxDevices = deviceLimit.trim().toIntOrNull()?.takeIf { it in -1..10000 }
            val days = daysInput.trim().toIntOrNull()?.takeIf { it in 0..365 }
            val candidates = profiles.filterNot { it.isDeactivated }
            MrttDialog(onDismissRequest = { if (!saving) editing = null }, title = { Text("Подписка MRTT") }, text = {
                Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(name, { name = it.take(100) }, Modifier.fillMaxWidth(),
                        label = { Text("Название") }, singleLine = true)
                    OutlinedTextField(deviceLimit, { deviceLimit = it.take(6) }, Modifier.fillMaxWidth(),
                        label = { Text("Лимит устройств подписки") }, singleLine = true,
                        supportingText = { Text("0 — лимиты исходных конфигов, −1 — без лимита") })
                    OutlinedTextField(daysInput, { daysInput = it.take(3) }, Modifier.fillMaxWidth(),
                        label = { Text("Срок действия, дней") }, singleLine = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        supportingText = { Text(when (val expiry = initial.expiresAt) {
                            null -> "Пусто — срок исходных конфигов, 0 — бессрочно"
                            0L -> "Бессрочно. Пусто — сохранить текущий срок"
                            else -> "До ${java.text.DateFormat.getDateInstance().format(java.util.Date(expiry * 1000))}. Пусто — сохранить"
                        }) })
                    if (initial.legacy) Text("Старые ссылки используют пароль исходного конфига. Раздайте новую ссылку после переиздания.")
                    AccountSlots(server, accounts, provider, !saving, { accounts = it }, { provider = it })
                    if (routingGroups.isNotEmpty()) MrttChoice("Маршрутизация", groupId,
                        listOf("" to "Из профилей") + routingGroups.map { it.id to it.name },
                        enabled = !saving) { groupId = it }
                    if (exits.exits.isNotEmpty()) {
                        MrttChoice("Каскад", exit ?: "keep", listOf("keep" to "Сохранить текущий",
                            "" to "Общий каскад сервера", EXIT_DIRECT to "Напрямую") + exits.exits.map { it.id to it.name },
                            enabled = !saving) { exit = it.takeUnless { value -> value == "keep" } }
                    }
                    HorizontalDivider()
                    for (profile in candidates) {
                        val selected = profile.password in sources
                        Row(Modifier.fillMaxWidth().toggleable(selected, enabled = !saving, role = Role.Checkbox, onValueChange = { checked ->
                            sources = if (checked) sources + profile.password else sources - profile.password
                        }), verticalAlignment = Alignment.CenterVertically) {
                            Checkbox(selected, onCheckedChange = null, modifier = Modifier.padding(12.dp))
                            Text(profile.label.ifBlank { "Профиль MRTT" })
                        }
                    }
                    if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
                }
            }, confirmButton = {
                Button(enabled = !saving && name.isNotBlank() && maxDevices != null &&
                    (daysInput.isBlank() || days != null) && candidates.any { it.password in sources }, onClick = {
                    perform {
                        val chosen = sources.intersect(candidates.mapTo(hashSetOf()) { it.password })
                        val update = initial.copy(name = name.trim(), sources = chosen, accounts = accounts, provider = provider,
                            groupId = groupId)
                        val request = update.request("save").put("max_devices", maxDevices)
                        if (days != null) request.put("days", days)
                        val result = server.subscriptions(request)
                        val saved = result.first { it.id == initial.id }
                        applyDefaults(saved)
                        exit?.let { setSubscriptionExit(context, server, saved.members.map { member -> member.password }, it) }
                        if (initial.legacy) {
                            withContext(Dispatchers.IO) {
                                val secrets = SecureStringStore(context)
                                val saved = legacyStore.getString(server.id, null)
                                if (saved != null) {
                                    val data = JSONArray(checkNotNull(secrets.decrypt(saved)))
                                    val remaining = JSONArray()
                                    for (index in 0 until data.length()) {
                                        val old = data.getJSONObject(index)
                                        if (old.getString("id") != initial.id) remaining.put(old)
                                    }
                                    check(legacyStore.edit().putString(server.id, secrets.encrypt(remaining.toString())).commit())
                                }
                            }
                            previousSubscriptions = previousSubscriptions.filterNot { it.id == initial.id }
                        }
                        subscriptions = if (initial.members.isEmpty() && initial.enabled) {
                            server.subscriptions(saved.copy(enabled = true).request("enable"))
                        } else result
                        editing = null
                        onChanged()
                    }
                }) { Text("Сохранить") }
            }, dismissButton = { TextButton(enabled = !saving, onClick = { editing = null }) { Text("Отмена") } })
        }
    }

    deleting?.let { subscription ->
        MrttDialog(onDismissRequest = { if (!saving) deleting = null }, title = { Text("Удалить подписку?") },
            text = { Text("Сервер отзовёт все ключи подписки «${subscription.name}».") },
            confirmButton = { Button(enabled = !saving, onClick = {
                perform {
                    subscriptions = server.subscriptions(subscription.request("delete"))
                    deleting = null
                }
            }) { Text("Удалить") } },
            dismissButton = { TextButton(enabled = !saving, onClick = { deleting = null }) { Text("Отмена") } })
    }

    details?.let { subscription ->
        val port = if (server.manualPortsEnabled) server.dtlsPort else 56000
        val link = remember(subscription, server, port) {
            if (subscription.members.isEmpty()) null else runCatching {
                LegacyMrttLink.shareSubscription(subscription.name, subscription.members.map {
                    it.label to accessProfileLink(it, server.ip, port, serverAccessJson(server, subscription.provider))
                })
            }.getOrNull()
        }
        val qr by produceState<android.graphics.Bitmap?>(null, link) {
            value = withContext(Dispatchers.Default) { link?.let { generateQrCode(it, 720) } }
        }
        MrttDialog(onDismissRequest = { details = null }, title = { Text(subscription.name) },
            text = {
                Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    Text(if (subscription.enabled) "Подписка включена" else "Подписка отключена")
                    Text("${server.ip} · $port · ${subscription.provider.uppercase()}")
                    if (link == null) Text("Нет доступной ссылки подписки.")
                    else if (qr == null) Text("Если QR-код не появился, скопируйте ссылку.")
                    qr?.let { image ->
                        Image(image.asImageBitmap(), "QR-код подписки", Modifier.size(244.dp).background(Color.White).padding(10.dp))
                    }
                }
            }, confirmButton = {
                if (link != null) Button(onClick = { copyAccessLink(context, link) }) { Text("Копировать ссылку") }
            },
            dismissButton = { TextButton(onClick = { details = null }) { Text("Закрыть") } })
    }
}
