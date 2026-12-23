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
import androidx.compose.ui.platform.LocalContext
import kotlinx.coroutines.CancellationException
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import com.mrtt.client.AdminApiClient
import com.mrtt.client.ManagedServer
import kotlinx.coroutines.launch
import org.json.JSONArray
import org.json.JSONObject

internal data class ProxyProfileData(val id: String = "", val name: String = "", val port: Int = 1080,
                                     val username: String = "", val password: String = "")

private fun JSONArray?.objects(): List<JSONObject> = if (this == null) emptyList() else (0 until length()).mapNotNull { optJSONObject(it) }

internal suspend fun ManagedServer.manage(path: String, body: JSONObject? = null): AdminApiClient.Result<JSONObject> {
    AdminApiClient.configureServer(ip, apiPort, adminCertPin)
    return AdminApiClient.manage(ip, apiPort, adminApiToken, path, body)
}

@Composable
internal fun ServerProxySection(server: ManagedServer, outbounds: @Composable () -> Unit) {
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
        outbounds()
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

@Composable
internal fun ConfigManageRows(server: ManagedServer, entry: AdminApiClient.AdminPassword, onChanged: () -> Unit) {
    val scope = rememberCoroutineScope()
    val context = LocalContext.current
    var exits by remember(server.id, entry.password) { mutableStateOf<ExitState?>(null) }
    var routingBusy by remember(entry.password) { mutableStateOf(false) }
    var message by remember(entry.password) { mutableStateOf("") }
    LaunchedEffect(server.id, entry.password) {
        try { exits = loadExits(context, server, listOf(entry.password)) }
        catch (e: CancellationException) { throw e }
        catch (e: Exception) { message = e.message ?: "Не удалось загрузить профили маршрутизации" }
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
        exits?.takeIf { it.routingProfiles.isNotEmpty() }?.let { state ->
            MrttChoice("Профиль маршрутизации", state.routingConfigs[entry.password].orEmpty(),
                listOf("" to "Без профиля маршрутизации") + state.routingProfiles.map { it.id to it.name },
                enabled = !routingBusy) { chosen ->
                routingBusy = true
                scope.launch {
                    try {
                        setNodeRouting(context, server, entry.password, chosen)
                        exits = state.copy(routingConfigs = state.routingConfigs + (entry.password to chosen))
                        message = ""
                    } catch (e: CancellationException) { throw e }
                    catch (e: Exception) { message = e.message ?: "Не удалось сохранить маршрутизацию" }
                    finally { routingBusy = false }
                }
            }
        }
        if (message.isNotEmpty()) Text(message, style = MaterialTheme.typography.bodySmall)
    }
}

internal fun formatTraffic(bytes: Long): String = when {
    bytes >= 1L shl 30 -> "%.2f ГБ".format(bytes / (1L shl 30).toDouble())
    bytes >= 1L shl 20 -> "%.1f МБ".format(bytes / (1L shl 20).toDouble())
    bytes >= 1L shl 10 -> "%.0f КБ".format(bytes / (1L shl 10).toDouble())
    else -> "$bytes Б"
}
