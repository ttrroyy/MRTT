package com.mrtt.client.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.mrtt.client.AdminApiClient
import com.mrtt.client.ManagedServer
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

// Разделы сервера из MRTT 1.0: группы с правилами маршрутизации и локальный SOCKS5 на VPS.

internal data class RoutingRuleData(
    val id: String = "",
    val name: String = "",
    val appsMode: String = "",
    val packages: List<String> = emptyList(),
    val domainsMode: String = "",
    val domains: List<String> = emptyList(),
    val templateDomains: Boolean = false,
    val ipsMode: String = "",
    val ips: List<String> = emptyList(),
) {
    fun toJson(): JSONObject = JSONObject().put("id", id).put("name", name)
        .put("apps_mode", appsMode).put("packages", JSONArray(packages))
        .put("domains_mode", domainsMode).put("domains", JSONArray(domains)).put("template_domains", templateDomains)
        .put("ips_mode", ipsMode).put("ips", JSONArray(ips))
}

internal data class GroupData(val id: String = "", val name: String = "", val ruleId: String = "")

internal data class ProxyProfileData(val id: String = "", val name: String = "", val port: Int = 1080,
                                     val username: String = "", val password: String = "")

private fun JSONArray?.strings(): List<String> = if (this == null) emptyList() else (0 until length()).map { optString(it) }
private fun JSONArray?.objects(): List<JSONObject> = if (this == null) emptyList() else (0 until length()).mapNotNull { optJSONObject(it) }

internal fun parseRoutingRules(o: JSONObject) = o.optJSONArray("rules").objects().map {
    RoutingRuleData(it.optString("id"), it.optString("name"), it.optString("apps_mode"), it.optJSONArray("packages").strings(),
        it.optString("domains_mode"), it.optJSONArray("domains").strings(), it.optBoolean("template_domains"),
        it.optString("ips_mode"), it.optJSONArray("ips").strings())
}

internal fun parseServerGroups(o: JSONObject) = o.optJSONArray("groups").objects().map {
    GroupData(it.optString("id"), it.optString("name"), it.optString("routing_rule_id"))
}

private fun lines(text: String) = text.split('\n', ',', ' ').map { it.trim() }.filter { it.isNotEmpty() }

private suspend fun ManagedServer.manage(path: String, body: JSONObject? = null): AdminApiClient.Result<JSONObject> {
    AdminApiClient.configureServer(ip, apiPort, adminCertPin)
    return AdminApiClient.manage(ip, apiPort, adminApiToken, path, body)
}

@Composable
internal fun ServerRoutingSection(server: ManagedServer) {
    val scope = rememberCoroutineScope()
    var rules by remember(server.id) { mutableStateOf<List<RoutingRuleData>?>(null) }
    var groups by remember(server.id) { mutableStateOf<List<GroupData>>(emptyList()) }
    var message by remember(server.id) { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var editingRule by remember { mutableStateOf<RoutingRuleData?>(null) }
    var editingGroup by remember { mutableStateOf<GroupData?>(null) }
    var revision by remember { mutableIntStateOf(0) }

    LaunchedEffect(server.id, revision) {
        when (val r = server.manage("/admin/routing-rules")) {
            is AdminApiClient.Result.Success -> rules = parseRoutingRules(r.value)
            is AdminApiClient.Result.Failure -> message = r.message
        }
        when (val g = server.manage("/admin/groups")) {
            is AdminApiClient.Result.Success -> groups = parseServerGroups(g.value)
            is AdminApiClient.Result.Failure -> message = g.message
        }
    }
    fun act(path: String, body: JSONObject, done: String) {
        busy = true
        scope.launch {
            message = when (val r = server.manage(path, body)) {
                is AdminApiClient.Result.Success -> { revision++; done }
                is AdminApiClient.Result.Failure -> r.message
            }
            busy = false
        }
    }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        val loaded = rules
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Группы", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            if (loaded == null) {
                Text(message.ifEmpty { "Загружаем…" }, style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                return@AppSectionCard
            }
            if (groups.isEmpty()) Text("Групп пока нет", color = MaterialTheme.colorScheme.onSurfaceVariant)
            groups.forEach { group ->
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text(group.name, style = MaterialTheme.typography.bodyLarge)
                        Text(loaded.firstOrNull { it.id == group.ruleId }?.name ?: "Без правила",
                            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    TextButton(enabled = !busy, onClick = { editingGroup = group }) { Text("Изменить") }
                }
            }
            OutlinedButton(onClick = { editingGroup = GroupData() }, enabled = !busy, shape = CircleShape,
                modifier = Modifier.fillMaxWidth()) { Text("Создать группу") }
            Text("Конфиг попадает в группу в его карточке. Правило группы действует на все её конфиги после переподключения.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        if (loaded != null) AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Маршрутизация", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            if (loaded.isEmpty()) Text("Правил пока нет", color = MaterialTheme.colorScheme.onSurfaceVariant)
            loaded.forEach { rule ->
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Text(rule.name, Modifier.weight(1f), style = MaterialTheme.typography.bodyLarge)
                    TextButton(enabled = !busy, onClick = { editingRule = rule }) { Text("Изменить") }
                }
            }
            OutlinedButton(onClick = { editingRule = RoutingRuleData() }, enabled = !busy, shape = CircleShape,
                modifier = Modifier.fillMaxWidth()) { Text("Создать правило") }
        }
        if (message.isNotEmpty() && loaded != null) Text(message, style = MaterialTheme.typography.bodySmall)
    }

    editingGroup?.let { group ->
        var name by remember(group) { mutableStateOf(group.name) }
        var ruleId by remember(group) { mutableStateOf(group.ruleId) }
        MrttDialog(
            onDismissRequest = { editingGroup = null },
            title = { Text(if (group.id.isEmpty()) "Новая группа" else group.name) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(name, { name = it.take(64) }, label = { Text("Название") }, singleLine = true,
                        modifier = Modifier.fillMaxWidth())
                    MrttChoice("Маршрутизация", ruleId, listOf("" to "Без правила") + rules.orEmpty().map { it.id to it.name }) { ruleId = it }
                    if (group.id.isNotEmpty()) TextButton(onClick = {
                        editingGroup = null
                        act("/admin/groups/delete", JSONObject().put("id", group.id), "Группа удалена")
                    }) { Text("Удалить группу", color = MaterialTheme.colorScheme.error) }
                }
            },
            confirmButton = {
                Button(enabled = name.isNotBlank(), onClick = {
                    editingGroup = null
                    act("/admin/groups", JSONObject().put("id", group.id).put("name", name.trim()).put("routing_rule_id", ruleId),
                        "Группа сохранена")
                }) { Text("Сохранить") }
            },
            dismissButton = { TextButton(onClick = { editingGroup = null }) { Text("Отмена") } },
        )
    }
    editingRule?.let { rule ->
        RoutingRuleDialog(rule, onDismiss = { editingRule = null }, onDelete = {
            editingRule = null
            act("/admin/routing-rules/delete", JSONObject().put("id", rule.id), "Правило удалено")
        }) { saved ->
            editingRule = null
            act("/admin/routing-rules", saved.toJson(), "Правило сохранено")
        }
    }
}

@Composable
private fun RoutingRuleDialog(rule: RoutingRuleData, onDismiss: () -> Unit, onDelete: () -> Unit, onSave: (RoutingRuleData) -> Unit) {
    var name by remember { mutableStateOf(rule.name) }
    var appsMode by remember { mutableStateOf(rule.appsMode) }
    var packages by remember { mutableStateOf(rule.packages.joinToString("\n")) }
    var domainsMode by remember { mutableStateOf(rule.domainsMode) }
    var domains by remember { mutableStateOf(rule.domains.joinToString("\n")) }
    var template by remember { mutableStateOf(rule.templateDomains) }
    var ipsMode by remember { mutableStateOf(rule.ipsMode) }
    var ips by remember { mutableStateOf(rule.ips.joinToString("\n")) }
    MrttDialog(
        onDismissRequest = onDismiss,
        title = { Text(if (rule.id.isEmpty()) "Новое правило" else rule.name) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(name, { name = it.take(64) }, label = { Text("Название") }, singleLine = true,
                    modifier = Modifier.fillMaxWidth())
                Text("Режим исключения приложений", fontWeight = FontWeight.SemiBold)
                MrttChoice("Приложения", appsMode, listOf("" to "Все через туннель", "except" to "Кроме списка",
                    "only" to "Только список")) { appsMode = it }
                if (appsMode.isNotEmpty()) OutlinedTextField(packages, { packages = it }, label = { Text("Пакеты Android, по одному в строке") },
                    modifier = Modifier.fillMaxWidth(), minLines = 2)
                Text("Режим исключения доменов", fontWeight = FontWeight.SemiBold)
                MrttChoice("Домены", domainsMode, listOf("" to "Не задано", "direct" to "Мимо туннеля",
                    "tunnel" to "Только через туннель")) { domainsMode = it }
                if (domainsMode.isNotEmpty()) OutlinedTextField(domains, { domains = it.lowercase() }, label = { Text("Домены, по одному в строке") },
                    modifier = Modifier.fillMaxWidth(), minLines = 2)
                if (domainsMode.isNotEmpty()) GeoRuleSuggestions(domains.substringAfterLast('\n')) {
                    domains = domains.substringBeforeLast('\n', "").let { text -> if (text.isEmpty()) it else "$text\n$it" }
                }
                if (domainsMode == "direct") Row(verticalAlignment = Alignment.CenterVertically) {
                    Text("Готовый список RU доменов", Modifier.weight(1f))
                    Switch(template, { template = it })
                }
                Text("Режим исключения адресов", fontWeight = FontWeight.SemiBold)
                MrttChoice("Адреса", ipsMode, listOf("" to "Не задано", "direct" to "Мимо туннеля",
                    "tunnel" to "Только через туннель")) { ipsMode = it }
                if (ipsMode.isNotEmpty()) OutlinedTextField(ips, { ips = it }, label = { Text("IPv4, сети и диапазоны") },
                    modifier = Modifier.fillMaxWidth(), minLines = 2)
                if (ipsMode.isNotEmpty()) GeoRuleSuggestions(ips.substringAfterLast('\n')) {
                    ips = ips.substringBeforeLast('\n', "").let { text -> if (text.isEmpty()) it else "$text\n$it" }
                }
                if (rule.id.isNotEmpty()) TextButton(onClick = onDelete) {
                    Text("Удалить правило", color = MaterialTheme.colorScheme.error)
                }
            }
        },
        confirmButton = {
            Button(enabled = name.isNotBlank(), onClick = {
                onSave(rule.copy(
                    name = name.trim(),
                    appsMode = appsMode, packages = if (appsMode.isEmpty()) emptyList() else lines(packages),
                    domainsMode = domainsMode, domains = if (domainsMode.isEmpty()) emptyList() else lines(domains),
                    templateDomains = domainsMode == "direct" && template,
                    ipsMode = ipsMode, ips = if (ipsMode.isEmpty()) emptyList() else lines(ips),
                ))
            }) { Text("Сохранить") }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text("Отмена") } },
    )
}

@Composable
internal fun ServerProxySection(server: ManagedServer) {
    val scope = rememberCoroutineScope()
    var state by remember(server.id) { mutableStateOf<JSONObject?>(null) }
    var message by remember(server.id) { mutableStateOf("") }
    var busy by remember { mutableStateOf(false) }
    var editing by remember { mutableStateOf<ProxyProfileData?>(null) }

    fun call(path: String, body: JSONObject? = null, done: String = "") {
        busy = true
        scope.launch {
            when (val r = server.manage(path, body)) {
                is AdminApiClient.Result.Success -> { state = r.value; message = done }
                is AdminApiClient.Result.Failure -> message = r.message
            }
            busy = false
        }
    }
    LaunchedEffect(server.id) { call("/admin/local-proxy") }

    val profiles = state?.optJSONArray("profiles").objects().map {
        ProxyProfileData(it.optString("id"), it.optString("name"), it.optInt("port", 1080),
            it.optString("username"), it.optString("password"))
    }
    val activeId = state?.optString("active_profile_id").orEmpty()
    val active = profiles.firstOrNull { it.id == activeId }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Локальный прокси", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            Text("Локальный SOCKS5 на сервере: весь трафик клиентов можно отправить через прокси на 127.0.0.1 " +
                "этого VPS, например через клиент Xray. Локальные и частные адреса идут напрямую.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (state == null) {
                Text(message.ifEmpty { "Загружаем…" }, style = MaterialTheme.typography.bodySmall)
                return@AppSectionCard
            }
            if (active == null) Text("Выключен: клиенты выходят напрямую", style = MaterialTheme.typography.bodyMedium)
            else {
                Text("Активен: ${active.name} · 127.0.0.1:${active.port}", style = MaterialTheme.typography.bodyMedium)
                if (state?.optBoolean("port_listening") == false) Text("Порт прокси не слушает: клиенты без интернета",
                    style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
                OutlinedButton(onClick = { call("/admin/local-proxy/activate", JSONObject().put("id", ""), "Прокси выключен") },
                    enabled = !busy, shape = CircleShape, modifier = Modifier.fillMaxWidth()) { Text("Выключить") }
            }
            state?.optString("error")?.takeIf { it.isNotBlank() }?.let {
                Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error)
            }
        }
        if (state != null) AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Профили SOCKS5", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            profiles.forEach { profile ->
                Column {
                    Text(profile.name, style = MaterialTheme.typography.bodyLarge)
                    Text("127.0.0.1:${profile.port}" + if (profile.username.isNotEmpty()) " · с авторизацией" else "",
                        style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    Row {
                        if (profile.id != activeId) TextButton(enabled = !busy, onClick = {
                            call("/admin/local-proxy/activate", JSONObject().put("id", profile.id), "Прокси включён")
                        }) { Text("Сделать активным") }
                        TextButton(enabled = !busy, onClick = { editing = profile }) { Text("Изменить") }
                    }
                }
            }
            OutlinedButton(onClick = { editing = ProxyProfileData() }, enabled = !busy, shape = CircleShape,
                modifier = Modifier.fillMaxWidth()) { Text("Добавить профиль SOCKS5") }
        }
        if (message.isNotEmpty() && state != null) Text(message, style = MaterialTheme.typography.bodySmall)
    }

    editing?.let { profile ->
        var name by remember(profile) { mutableStateOf(profile.name) }
        var port by remember(profile) { mutableStateOf(profile.port.toString()) }
        var username by remember(profile) { mutableStateOf(profile.username) }
        var password by remember(profile) { mutableStateOf(profile.password) }
        val portValue = port.toIntOrNull()?.takeIf { it in 1..65535 }
        val authOk = username.isEmpty() == password.isEmpty()
        MrttDialog(
            onDismissRequest = { editing = null },
            title = { Text(if (profile.id.isEmpty()) "Новый SOCKS5" else profile.name) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    OutlinedTextField(name, { name = it.take(64) }, label = { Text("Название") }, singleLine = true,
                        modifier = Modifier.fillMaxWidth())
                    OutlinedTextField(port, { port = it.filter(Char::isDigit).take(5) }, label = { Text("Порт на 127.0.0.1") },
                        singleLine = true, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        modifier = Modifier.fillMaxWidth())
                    OutlinedTextField(username, { username = it.take(255) }, label = { Text("Логин, необязательно") },
                        singleLine = true, modifier = Modifier.fillMaxWidth())
                    OutlinedTextField(password, { password = it.take(255) }, label = { Text("Пароль") },
                        singleLine = true, modifier = Modifier.fillMaxWidth())
                    if (!authOk) Text("Логин и пароль задаются вместе", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.error)
                    if (profile.id.isNotEmpty()) TextButton(onClick = {
                        editing = null
                        call("/admin/local-proxy/delete", JSONObject().put("id", profile.id), "Профиль удалён")
                    }) { Text("Удалить профиль", color = MaterialTheme.colorScheme.error) }
                }
            },
            confirmButton = {
                Button(enabled = name.isNotBlank() && portValue != null && authOk, onClick = {
                    editing = null
                    call("/admin/local-proxy", JSONObject().put("id", profile.id).put("name", name.trim()).put("port", portValue)
                        .put("username", username).put("password", password), "Профиль сохранён")
                }) { Text("Сохранить") }
            },
            dismissButton = { TextButton(onClick = { editing = null }) { Text("Отмена") } },
        )
    }
}

/** Группа и трафик конфига в его карточке. */
@Composable
internal fun ConfigManageRows(server: ManagedServer, entry: AdminApiClient.AdminPassword, onChanged: () -> Unit) {
    val scope = rememberCoroutineScope()
    var groups by remember(server.id) { mutableStateOf<List<GroupData>?>(null) }
    var groupId by remember(entry.password) { mutableStateOf(entry.groupId) }
    var message by remember(entry.password) { mutableStateOf("") }
    LaunchedEffect(server.id) {
        (server.manage("/admin/groups") as? AdminApiClient.Result.Success)?.let { groups = parseServerGroups(it.value) }
    }
    fun call(path: String, body: JSONObject, done: String) {
        scope.launch {
            message = when (val r = server.manage(path, body)) {
                is AdminApiClient.Result.Success -> { onChanged(); done }
                is AdminApiClient.Result.Failure -> r.message
            }
        }
    }
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Text("Скачано ${formatTraffic(entry.downBytes)} · отдано ${formatTraffic(entry.upBytes)}",
            style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        TextButton(onClick = {
            call("/admin/passwords/reset-traffic", JSONObject().put("passwords", JSONArray(listOf(entry.password))), "Трафик сброшен")
        }) { Text("Сбросить трафик") }
        groups?.takeIf { it.isNotEmpty() }?.let { list ->
            MrttChoice("Группа", groupId, listOf("" to "Без группы") + list.map { it.id to it.name }) { chosen ->
                groupId = chosen
                call("/admin/passwords/group", JSONObject().put("passwords", JSONArray(listOf(entry.password))).put("group_id", chosen),
                    "Группа сохранена")
            }
        }
        if (message.isNotEmpty()) Text(message, style = MaterialTheme.typography.bodySmall)
    }
}

private fun formatTraffic(bytes: Long): String = when {
    bytes >= 1L shl 30 -> "%.2f ГБ".format(bytes / (1L shl 30).toDouble())
    bytes >= 1L shl 20 -> "%.1f МБ".format(bytes / (1L shl 20).toDouble())
    bytes >= 1L shl 10 -> "%.0f КБ".format(bytes / (1L shl 10).toDouble())
    else -> "$bytes Б"
}
