package com.mrtt.client.ui

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.foundation.layout.Row
import androidx.compose.material3.OutlinedButton
import androidx.compose.ui.Alignment
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Button
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import com.mrtt.client.ManagedServer
import com.mrtt.client.AdminApiClient
import com.mrtt.client.PeerAddress
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

@Composable
internal fun ServerCascadeDialog(entry: ManagedServer, servers: List<ManagedServer>, onClose: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var exit by remember { mutableStateOf<ManagedServer?>(null) }
    var endpoint by remember { mutableStateOf("") }
    var configured by remember { mutableStateOf(false) }
    var busy by remember { mutableStateOf(false) }
    var confirmRemove by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf("") }
    fun apply(action: String) {
        val selected = exit
        busy = true
        scope.launch {
            try {
                val status = withContext(Dispatchers.IO) {
                    val script = context.assets.open("cascade-deploy.sh").bufferedReader().use { it.readText() }
                    fun quoted(value: String) = "'" + value.replace("'", "'\"'\"'") + "'"
                    ManagedServerSSH.connect(context, entry).use { ssh ->
                        val command = "bash -c ${quoted(script)} mrtt-cascade"
                        if (action != "install") return@use ssh.runRoot("$command $action")
                        val target = requireNotNull(selected)
                        val host = PeerAddress.host(target.ip)
                        val port = if (target.manualPortsEnabled) target.dtlsPort else 56000
                        require(host.matches(Regex("[A-Za-z0-9.-]{1,253}")) && port in 1..65535)
                        require(!host.equals(PeerAddress.host(entry.ip), ignoreCase = true))
                        ManagedServerSSH.connect(context, target).use {
                            it.runRoot("systemctl is-active --quiet mrtt && ip link show mrttraw0 >/dev/null && " +
                                // В Docker порт держит процесс контейнера mrtt-server, а не клиент docker из службы.
                                "pid=\$(docker inspect -f '{{.State.Pid}}' mrtt-server 2>/dev/null || systemctl show -p MainPID --value mrtt) && " +
                                "ss -H -lunp 'sport = :$port' | grep -Fq \"pid=\$pid,\" && " +
                                "test ! -f /etc/systemd/system/mrtt-cascade.service")
                        }
                        val peer = "$host:$port"
                        val architecture = when (ssh.runRoot("uname -m")) {
                            "x86_64" -> "amd64"
                            "aarch64", "arm64" -> "arm64"
                            "armv7l", "armv8l" -> "armv7"
                            else -> error("Архитектура входного VPS не поддерживается")
                        }
                        val stage = ssh.runRoot("umask 077; mktemp -d /etc/.mrtt-cascade.XXXXXXXX")
                        check(stage.matches(Regex("/etc/\\.mrtt-cascade\\.[A-Za-z0-9]{8}")))
                        try {
                            val binary = context.assets.open("cascade-linux-$architecture").use { it.readBytes() }
                            ssh.runRoot("umask 077; cat > '$stage/client'; chmod 700 '$stage/client'", binary, 180_000)
                            val route = context.assets.open("cascade.sh").use { it.readBytes() }
                            ssh.runRoot("umask 077; cat > '$stage/route'; chmod 700 '$stage/route'", route)
                            AdminApiClient.configureServer(target.ip, target.apiPort, target.adminCertPin)
                            val name = "Каскад · ${entry.name.ifBlank { entry.ip }}"
                            val access = AdminApiClient.createPassword(target.ip, target.apiPort, target.adminApiToken, "", 365, 1, name)
                            val password = (access as? AdminApiClient.Result.Success)?.value?.password
                                ?: error("Не удалось создать доступ на выходном VPS")
                            val secret = password.toByteArray()
                            val device = "mrtt-cascade-" + java.util.UUID.randomUUID().toString().replace("-", "")
                            try {
                                ssh.runRoot("umask 077; cat > '$stage/password'", secret)
                            } catch (e: Exception) {
                                withContext(kotlinx.coroutines.NonCancellable) {
                                    AdminApiClient.deletePassword(target.ip, target.apiPort, target.adminApiToken, password)
                                }
                                throw e
                            } finally {
                                secret.fill(0)
                            }
                            ssh.runRoot("$command install '$stage' '$peer' '$device'")
                            ssh.runRoot("$command status")
                        } finally {
                            runCatching { ssh.runRoot("rm -f -- '$stage/client' '$stage/route' '$stage/password'; rmdir -- '$stage'") }
                        }
                    }
                }
                val lines = status.lines()
                endpoint = lines.getOrNull(1).orEmpty()
                configured = lines.firstOrNull() in listOf("active", "blocked")
                message = when (lines.firstOrNull()) {
                    "active" -> "Каскад работает. Трафик выходит через второй VPS."
                    "blocked" -> "Выход недоступен. Прямой выход заблокирован."
                    "disabled" -> "Каскад выключен."
                    else -> "Каскад выключен. Обычная маршрутизация восстановлена."
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                message = "Не удалось настроить каскад. Проверьте SSH и установку MRTT на обоих VPS."
            } finally {
                busy = false
                confirmRemove = false
            }
        }
    }

    LaunchedEffect(entry.id) { apply("status") }
    val exits = servers.filter { it.id != entry.id && !PeerAddress.host(it.ip).equals(PeerAddress.host(entry.ip), true) && it.adminCertPin.isNotBlank() }

    MrttDialog(
        onDismissRequest = { if (!busy) onClose() },
        title = { Text("Каскад · ${entry.name.ifBlank { entry.ip }}") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(if (confirmRemove) "Выключить каскад и разрешить обычный выход через входной VPS?"
                else "Выходной VPS")
                if (!confirmRemove) {
                    if (exits.isEmpty()) Text("Сначала добавьте второй VPS и установите на него MRTT.", style = MaterialTheme.typography.bodySmall)
                    exits.forEach { server ->
                        val port = if (server.manualPortsEnabled) server.dtlsPort else 56000
                        FilterChip(selected = exit?.id == server.id, enabled = !busy, onClick = { exit = server },
                            modifier = Modifier.fillMaxWidth(), label = {
                                Column {
                                    Text(server.name.ifBlank { server.ip })
                                    Text("${server.ip}:$port", style = MaterialTheme.typography.bodySmall)
                                }
                            })
                    }
                    if (endpoint.isNotEmpty()) Text("Адрес выходного VPS: $endpoint", style = MaterialTheme.typography.bodyMedium)
                    TextButton(enabled = !busy && configured, onClick = { confirmRemove = true }) { Text("Выключить для всех") }
                }
                if (message.isNotEmpty()) Text(message)
            }
        },
        confirmButton = {
            Button(
                enabled = !busy && (confirmRemove || exit != null),
                onClick = { apply(if (confirmRemove) "remove" else "install") },
            ) { Text(if (busy) "Выполняется…" else if (confirmRemove) "Выключить" else "Включить для всех") }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = { if (confirmRemove) confirmRemove = false else onClose() }) { Text("Отмена") } },
    )
}

/**
 * Вкладка «Каскад» экрана сервера: выходы через другие VPS, выход сервера по умолчанию
 * и что главнее, настройка сервера или конфига. Выход конфига выбирается в его форме.
 */
@Composable
internal fun ServerCascadeSection(entry: ManagedServer, servers: List<ManagedServer>) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var loaded by remember(entry.id) { mutableStateOf<ExitState?>(null) }
    var statuses by remember(entry.id) { mutableStateOf<Map<String, String>>(emptyMap()) }
    var defaultExit by remember(entry.id) { mutableStateOf("") }
    var priority by remember(entry.id) { mutableStateOf("") }
    var message by remember(entry.id) { mutableStateOf("") }
    var busy by remember(entry.id) { mutableStateOf(false) }
    var adding by remember { mutableStateOf(false) }
    var removing by remember { mutableStateOf<ServerExit?>(null) }
    var revision by remember { mutableIntStateOf(0) }

    LaunchedEffect(entry.id, revision) {
        try {
            val state = loadExits(context, entry, emptyList())
            loaded = state
            defaultExit = state.defaultExit
            priority = state.priority
            statuses = exitStatuses(context, entry, state.exits)
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            message = "Не удалось прочитать настройки выхода. Проверьте SSH и обновите MRTT на сервере."
        }
    }
    fun act(done: String, block: suspend (ExitState) -> Unit) {
        val state = loaded ?: return
        busy = true
        scope.launch {
            message = try {
                block(state)
                revision++
                done
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                revision++
                e.message?.takeIf { it.isNotBlank() && it.length < 160 } ?: "Не удалось применить. Проверьте SSH на обоих VPS."
            } finally { busy = false }
        }
    }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(start = 20.dp, end = 20.dp, top = 8.dp, bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Выход по умолчанию", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
            val state = loaded
            if (state == null) {
                Text(message.ifEmpty { "Загружаем…" }, style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant)
                return@AppSectionCard
            }
            MrttChoice("Маршрут", defaultExit.takeIf { id -> state.exits.any { it.id == id } }.orEmpty(),
                listOf("" to "Напрямую") + state.exits.map { it.id to it.name }, !busy) { defaultExit = it }
            MrttChoice("Приоритет", priority,
                listOf("" to "Выход сервера", EXIT_PRIORITY_CONFIG to "Выход конфига"), !busy) { priority = it }
            Text(if (priority == EXIT_PRIORITY_CONFIG) "Конфиг или подписка могут выбрать свой выход."
                else "Выбранный каскад сервера имеет приоритет над выходом конфига.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
            Button(
                onClick = { act("Настройки выхода сохранены") { saveExitSettings(context, entry, it.exits, defaultExit, priority) } },
                enabled = !busy && (defaultExit != state.defaultExit || priority != state.priority),
                modifier = Modifier.fillMaxWidth(),
            ) { Text("Сохранить маршрут") }
        }
        if (loaded != null) AppSectionCard(verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Text("Выходные серверы", style = MaterialTheme.typography.titleMedium)
            val state = loaded ?: return@AppSectionCard
            state.exits.forEach { exit ->
                val target = servers.firstOrNull {
                    PeerAddress.host(it.ip).removeSurrounding("[", "]").equals(exit.host, ignoreCase = true)
                }
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Column(Modifier.weight(1f)) {
                        Text("${exit.name} · ${exit.host}", style = MaterialTheme.typography.bodyMedium)
                        Text(
                            when (statuses[exit.id]) {
                                "active" -> "Работает"
                                "blocked" -> "Нет связи: клиенты этого выхода без интернета"
                                else -> "Туннель не запущен"
                            },
                            style = MaterialTheme.typography.bodySmall,
                            color = if (statuses[exit.id] == "active") MaterialTheme.colorScheme.onSurfaceVariant
                                else MaterialTheme.colorScheme.error,
                        )
                    }
                    TextButton(enabled = !busy, onClick = { removing = exit }) { Text("Удалить") }
                }
                if (target != null) OutlinedButton(
                    enabled = !busy,
                    onClick = { act("Каскад обновлён") { updateExit(context, entry, exit, target) } },
                    modifier = Modifier.fillMaxWidth(),
                ) { Text("Обновить каскад") }
            }
            OutlinedButton(onClick = { adding = true }, enabled = !busy, shape = CircleShape, modifier = Modifier.fillMaxWidth()) {
                Text(if (busy) "Выполняется…" else "Добавить выход")
            }
            Text(
                "Каскад передаёт TCP и UDP через MRTT. Если выход недоступен, трафик через него блокируется.",
                style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant,
            )
            if (message.isNotEmpty()) Text(message, style = MaterialTheme.typography.bodySmall)
        }
    }

    val state = loaded
    if (adding && state != null) {
        val candidates = servers.filter { other ->
            other.id != entry.id && other.adminCertPin.isNotBlank() &&
                !PeerAddress.host(other.ip).equals(PeerAddress.host(entry.ip), true) &&
                state.exits.none { it.host == PeerAddress.host(other.ip).removeSurrounding("[", "]") }
        }
        var chosen by remember { mutableStateOf(candidates.firstOrNull()) }
        MrttDialog(
            onDismissRequest = { adding = false },
            title = { Text("Выход через другой VPS") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    if (candidates.isEmpty()) Text("Других серверов с установленным MRTT нет: добавьте VPS во вкладке «Серверы».",
                        style = MaterialTheme.typography.bodySmall)
                    candidates.forEach { server ->
                        FilterChip(selected = chosen?.id == server.id, onClick = { chosen = server },
                            modifier = Modifier.fillMaxWidth(), label = {
                                Column {
                                    Text(server.name.ifBlank { server.ip })
                                    Text(server.ip, style = MaterialTheme.typography.bodySmall)
                                }
                            })
                    }
                }
            },
            confirmButton = {
                Button(enabled = chosen != null, onClick = {
                    val target = chosen ?: return@Button
                    adding = false
                    act("Выход через ${target.name.ifBlank { target.ip }} добавлен") {
                        addExit(context, entry, target)
                    }
                }) { Text("Добавить") }
            },
            dismissButton = { TextButton(onClick = { adding = false }) { Text("Отмена") } },
        )
    }
    removing?.let { exit ->
        MrttDialog(
            onDismissRequest = { removing = null },
            title = { Text("Убрать выход") },
            text = { Text("Конфиги с выходом ${exit.name} вернутся к настройке сервера.") },
            confirmButton = {
                Button(onClick = {
                    removing = null
                    act("Выход ${exit.name} убран") {
                        val target = servers.firstOrNull { PeerAddress.host(it.ip).equals(exit.host, ignoreCase = true) }
                            ?: error("Добавьте выходной VPS в список серверов для отзыва доступа.")
                        removeExit(context, entry, target, exit)
                    }
                }) { Text("Убрать") }
            },
            dismissButton = { TextButton(onClick = { removing = null }) { Text("Отмена") } },
        )
    }
}
