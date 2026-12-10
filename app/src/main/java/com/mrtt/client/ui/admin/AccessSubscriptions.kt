package com.mrtt.client.ui

import android.content.Context
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.ContentCopy
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.unit.dp
import com.mrtt.client.AdminApiClient
import com.mrtt.client.LegacyMrttLink
import com.mrtt.client.ManagedServer
import com.mrtt.client.SecureStringStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

private data class AccessSubscription(
    val id: String,
    val name: String,
    val passwords: Set<String>,
    val accounts: Map<String, String> = emptyMap(),
    val provider: String = "vk",
    val links: Map<String, String> = emptyMap(),
)

private fun JSONObject.strings(name: String): Map<String, String> = optJSONObject(name)?.let { obj ->
    obj.keys().asSequence().associateWith(obj::getString)
}.orEmpty()

@Composable
internal fun AccessSubscriptions(server: ManagedServer, profiles: List<AdminApiClient.AdminPassword>, limits: WorkerLimitState, exits: ExitState,
    createOnEntry: Boolean,
    onCreateOpened: () -> Unit, onChanged: () -> Unit, modifier: Modifier) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var subscriptions by remember(server.id) { mutableStateOf<List<AccessSubscription>?>(null) }
    var editing by remember(server.id) { mutableStateOf<AccessSubscription?>(null) }
    var message by remember(server.id) { mutableStateOf("") }
    var saving by remember(server.id) { mutableStateOf(false) }
    val storage = remember(server.id) { context.getSharedPreferences("managed_subscriptions", Context.MODE_PRIVATE) }
    val secrets = remember(context) { SecureStringStore(context) }

    LaunchedEffect(server.id) {
        runCatching {
            withContext(Dispatchers.IO) {
                val encrypted = storage.getString(server.id, null) ?: return@withContext emptyList()
                val data = JSONArray(checkNotNull(secrets.decrypt(encrypted)))
                List(data.length()) { index ->
                    val item = data.getJSONObject(index)
                    val members = item.getJSONArray("members")
                    AccessSubscription(item.getString("id"), item.getString("name"),
                        List(members.length(), members::getString).toSet(), item.strings("accounts"),
                        item.optString("provider", "vk"), item.strings("links"))
                }
            }
        }.onSuccess {
            subscriptions = it
        }.onFailure {
            if (it is kotlinx.coroutines.CancellationException) throw it
            message = "Не удалось прочитать подписки."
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
        if (subscriptions?.isEmpty() == true) item { Text("Подписок пока нет") }
        items(subscriptions.orEmpty(), key = { it.id }) { subscription ->
            val members = profiles.filter { it.password in subscription.passwords }
            AppSectionCard(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(subscription.name, style = MaterialTheme.typography.titleMedium)
                        Text("Подписка · Конфигов: ${members.size}", style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    IconButton(onClick = { editing = subscription }) { Icon(Icons.Filled.Edit, "Редактировать подписку") }
                    IconButton(enabled = members.isNotEmpty(), onClick = {
                        val port = if (server.manualPortsEnabled) server.dtlsPort else 56000
                        scope.launch {
                            try {
                                val link = withContext(Dispatchers.IO) {
                                    val links = members.map { entry ->
                                        entry.label to accessProfileLink(entry, server.ip, port, serverAccessJson(server, limits.defaults[entry.password]))
                                    }
                                    LegacyMrttLink.shareSubscription(subscription.name, links)
                                }
                                copyAccessLink(context, link)
                                message = ""
                            } catch (e: kotlinx.coroutines.CancellationException) { throw e }
                            catch (_: Exception) { message = "Не удалось собрать ссылку подписки." }
                        }
                    }) { Icon(Icons.Filled.ContentCopy, "Копировать ссылку") }
                }
            }
        }
    }

    editing?.let { initial ->
        key(initial.id) {
            var name by remember { mutableStateOf(initial.name) }
            var members by remember { mutableStateOf(initial.passwords) }
            var accounts by remember { mutableStateOf(initial.accounts) }
            var provider by remember { mutableStateOf(initial.provider) }
            var exit by remember { mutableStateOf<String?>(null) }
            val exitOverride = exits.defaultExit.isNotBlank() && exits.priority != EXIT_PRIORITY_CONFIG
            MrttDialog(onDismissRequest = { if (!saving) editing = null }, title = { Text("Подписка MRTT") }, text = {
                Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(name, { name = it.take(100) }, modifier = Modifier.fillMaxWidth(),
                        label = { Text("Название") }, singleLine = true)
                    AccountSlots(server, accounts, provider, !saving, { accounts = it }, { provider = it })
                    if (exits.exits.isNotEmpty()) {
                        HorizontalDivider()
                        MrttChoice("Выход конфигов", exit ?: "keep", listOf("keep" to "Сохранить текущие",
                            "" to "По настройке сервера", EXIT_DIRECT to "Напрямую") + exits.exits.map { it.id to it.name },
                            enabled = !saving && !exitOverride) { exit = it.takeUnless { value -> value == "keep" } }
                        Text(if (exitOverride) "В разделе «Каскад» включите приоритет конфигов."
                            else "Меняет выход выбранных конфигов во всех подписках, где они используются.",
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    HorizontalDivider()
                    Text("Конфиги · ${members.size} выбрано", style = MaterialTheme.typography.titleSmall)
                    for (profile in profiles) {
                        val selected = profile.password in members
                        Row(Modifier.fillMaxWidth().toggleable(selected, enabled = !saving, role = Role.Checkbox, onValueChange = { checked ->
                            members = if (checked) members + profile.password else members - profile.password
                        }), verticalAlignment = Alignment.CenterVertically) {
                            Checkbox(selected, onCheckedChange = null, modifier = Modifier.padding(12.dp))
                            Text(profile.label.ifBlank { "Профиль MRTT" })
                        }
                    }
                    if (message.isNotBlank()) Text(message, color = MaterialTheme.colorScheme.error)
                }
            }, confirmButton = {
                Button(enabled = !saving && name.isNotBlank() && profiles.any { it.password in members }, onClick = {
                    val chosen = profiles.filter { it.password in members }
                    val selection = accounts
                    val active = provider
                    val targetExit = exit
                    val title = name.trim()
                    val previous = subscriptions.orEmpty()
                    saving = true
                    scope.launch {
                        try {
                            subscriptions = withContext(Dispatchers.IO) {
                                val links = linkedMapOf<String, String>()
                                for (entry in chosen) {
                                    val secondsLeft = entry.expiresAt - System.currentTimeMillis() / 1000
                                    val days = ((secondsLeft + 86_399) / 86_400).coerceIn(1, 365).toInt()
                                    if (initial.accounts != selection || entry.password !in initial.passwords) {
                                        bindConfigAccounts(context, server, selection, days, entry.password)
                                    }
                                    val port = if (server.manualPortsEnabled) server.dtlsPort else 56000
                                    if (limits.defaults[entry.password] != active) setConfigDefaultProvider(context, server, entry.password, active)
                                    links[entry.password] = accessProfileLink(entry, server.ip, port, serverAccessJson(server, active))
                                }
                                if (targetExit != null) setSubscriptionExit(context, server, chosen.map { it.password }, targetExit)
                                val updated = previous.filterNot { it.id == initial.id } + AccessSubscription(initial.id, title, links.keys.toSet(), selection, active, links)
                                val data = JSONArray()
                                for (item in updated) data.put(JSONObject().put("id", item.id).put("name", item.name)
                                    .put("members", JSONArray(item.passwords.toList())).put("accounts", JSONObject(item.accounts))
                                    .put("provider", item.provider).put("links", JSONObject(item.links)))
                                check(storage.edit().putString(server.id, secrets.encrypt(data.toString())).commit())
                                updated
                            }
                            editing = null
                            message = ""
                            onChanged()
                        } catch (e: kotlinx.coroutines.CancellationException) { throw e }
                        catch (_: Exception) { message = "Не удалось сохранить подписку." }
                        finally { saving = false }
                    }
                }) { Text("Сохранить") }
            }, dismissButton = { TextButton(enabled = !saving, onClick = { editing = null }) { Text("Отмена") } })
        }
    }
}
