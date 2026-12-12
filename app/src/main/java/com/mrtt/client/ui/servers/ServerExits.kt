// SPDX-License-Identifier: GPL-3.0-only
package com.mrtt.client.ui

import android.content.Context
import com.mrtt.client.AdminApiClient
import com.mrtt.client.ManagedServer
import com.mrtt.client.PeerAddress
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.security.MessageDigest
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

/** Выход каскада: туннель MRTT с этого сервера на другой VPS со своей таблицей маршрутов. */
internal data class ServerExit(val id: String, val name: String, val host: String, val table: Int, val accessId: String = "") {
    fun json(): JSONObject = JSONObject().put("id", id).put("name", name).put("host", host)
        .put("table", table).put("access_id", accessId)
}

internal data class ExitState(
    val exits: List<ServerExit> = emptyList(),
    val defaultExit: String = "",
    /** "" — главнее настройка сервера, "config" — настройка конфига. */
    val priority: String = "",
    /** Пароль конфига → его выход: "" как на сервере, "direct" этот сервер, иначе ID выхода. */
    val configs: Map<String, String> = emptyMap(),
    val routingProfiles: List<NodeRoutingProfile> = emptyList(),
    val routingConfigs: Map<String, String> = emptyMap(),
)

internal const val EXIT_DIRECT = "direct"
internal const val EXIT_PRIORITY_CONFIG = "config"
private const val EXITS_COMMAND = "/usr/local/bin/mrtt-server --exits"

private fun quoted(value: String) = "'" + value.replace("'", "'\"'\"'") + "'"

private suspend fun exitsRequest(context: Context, server: ManagedServer, request: JSONObject): String =
    withContext(Dispatchers.IO) {
        ManagedServerSSH.connect(context, server).use { ssh ->
            val payload = request.toString().toByteArray()
            try { ssh.runRoot(EXITS_COMMAND, payload) } finally { payload.fill(0) }
        }
    }

internal suspend fun loadExits(context: Context, server: ManagedServer, passwords: List<String>): ExitState {
    val reply = JSONObject(exitsRequest(context, server, JSONObject().put("op", "get").put("passwords", JSONArray(passwords))))
    val exits = reply.optJSONArray("exits") ?: JSONArray()
    val configs = reply.optJSONArray("configs") ?: JSONArray()
    val routingConfigs = reply.optJSONArray("routing_configs") ?: JSONArray()
    return ExitState(
        exits = List(exits.length()) { i ->
            exits.getJSONObject(i).let {
                ServerExit(it.getString("id"), it.optString("name"), it.optString("host"), it.getInt("table"), it.optString("access_id"))
            }
        },
        defaultExit = reply.optString("default_exit"),
        priority = reply.optString("exit_priority"),
        configs = passwords.indices.associate { passwords[it] to configs.optString(it) },
        routingProfiles = parseNodeRouting(reply.optJSONArray("routing_profiles")),
        routingConfigs = passwords.indices.associate { passwords[it] to routingConfigs.optString(it) },
    )
}

internal suspend fun saveNodeRouting(context: Context, server: ManagedServer, profile: JSONObject) {
    exitsRequest(context, server, JSONObject().put("op", "routing-save").put("routing", profile))
}

internal suspend fun deleteNodeRouting(context: Context, server: ManagedServer, id: String) {
    exitsRequest(context, server, JSONObject().put("op", "routing-delete").put("routing_id", id))
}

internal suspend fun setNodeRouting(context: Context, server: ManagedServer, password: String, id: String) {
    exitsRequest(context, server, JSONObject().put("op", "routing-config").put("password", password).put("routing_id", id))
}

internal suspend fun removeServerCascades(context: Context, deleted: ManagedServer, servers: List<ManagedServer>) {
    fun host(server: ManagedServer) = PeerAddress.host(server.ip).removeSurrounding("[", "]")
    val installed = servers.filter { it.adminApiToken.isNotBlank() }
    val states = installed.associateWith { loadExits(context, it, emptyList()) }
    for ((entry, state) in states) {
        for (exit in state.exits) {
            val target = when {
                entry.id == deleted.id -> installed.firstOrNull { host(it).equals(exit.host, true) }
                host(deleted).equals(exit.host, true) -> deleted
                else -> null
            }
            if (target != null) removeExit(context, entry, target, exit)
        }
    }
}

internal suspend fun saveExitSettings(context: Context, server: ManagedServer, exits: List<ServerExit>, defaultExit: String, priority: String) {
    val list = JSONArray(exits.map(ServerExit::json))
    exitsRequest(context, server, JSONObject().put("op", "set").put("exits", list)
        .put("default_exit", defaultExit).put("exit_priority", priority))
}

internal suspend fun setConfigExit(context: Context, server: ManagedServer, password: String, exit: String) {
    exitsRequest(context, server, JSONObject().put("op", "config").put("password", password).put("exit", exit))
}

internal suspend fun setSubscriptionExit(context: Context, server: ManagedServer, passwords: List<String>, exit: String) {
    exitsRequest(context, server, JSONObject().put("op", "configs").put("passwords", JSONArray(passwords)).put("exit", exit))
}

private fun exitScript(context: Context) = context.assets.open("cascade-exit.sh").bufferedReader().use { it.readText() }

private val exitChanges = Mutex()

internal fun cascadeDigest(value: String): String =
    MessageDigest.getInstance("SHA-256").digest(value.toByteArray()).joinToString("") { "%02x".format(it) }

private suspend fun cascadePasswords(target: ManagedServer): List<AdminApiClient.AdminPassword> {
    check(target.adminCertPin.isNotBlank()) { "На выходном VPS нужен подтверждённый сертификат API" }
    AdminApiClient.configureServer(target.ip, target.apiPort, target.adminCertPin)
    return when (val passwords = AdminApiClient.listPasswords(target.ip, target.apiPort, target.adminApiToken)) {
        is AdminApiClient.Result.Success -> passwords.value
        is AdminApiClient.Result.Failure -> error("Не удалось проверить доступ на выходном VPS: ${passwords.message}")
    }
}

private suspend fun revokeExitAccess(target: ManagedServer, accessId: String) {
    val password = cascadePasswords(target).firstOrNull { cascadeDigest(it.password) == accessId }?.password ?: return
    val result = AdminApiClient.deletePassword(target.ip, target.apiPort, target.adminApiToken, password)
    if (result is AdminApiClient.Result.Failure &&
        cascadePasswords(target).any { cascadeDigest(it.password) == accessId }) {
        error("Доступ на выходном VPS ещё действует. Повторите удаление.")
    }
}

/** Состояние туннелей выходов: ID → active / blocked / disabled. */
internal suspend fun exitStatuses(context: Context, server: ManagedServer, exits: List<ServerExit>): Map<String, String> =
    withContext(Dispatchers.IO) {
        if (exits.isEmpty()) return@withContext emptyMap()
        val script = quoted(exitScript(context))
        ManagedServerSSH.connect(context, server).use { ssh ->
            exits.associate { it.id to runCatching { ssh.runRoot("bash -c $script mrtt-exit status ${it.id}").trim() }.getOrDefault("") }
        }
    }

/**
 * Поднимает выход с [entry] через [target]: заводит на выходе отдельный конфиг
 * и запускает на входе клиент MRTT с ним. Старый каскад «на весь сервер» снимается.
 */
internal suspend fun addExit(context: Context, entry: ManagedServer, target: ManagedServer) = exitChanges.withLock {
    withContext(Dispatchers.IO) { addExitLocked(context, entry, target) }
}

internal suspend fun updateExit(context: Context, entry: ManagedServer, exit: ServerExit, target: ManagedServer) =
    exitChanges.withLock {
        withContext(Dispatchers.IO) {
            val host = PeerAddress.host(target.ip).removeSurrounding("[", "]")
            check(exit.host.equals(host, ignoreCase = true)) { "Адрес выходного VPS изменился" }
            val routeId = cascadeDigest("${PeerAddress.host(entry.ip).lowercase()}\n${host.lowercase()}")
            check(exit.id == routeId.take(8)) { "Выход создан для другого адреса входного сервера" }
            val port = if (target.manualPortsEnabled) target.dtlsPort else 56000
            ManagedServerSSH.connect(context, entry).use { ssh ->
                val stage = stageCascadeClient(context, ssh)
                try {
                    ssh.runRoot("umask 077; install -m 600 /etc/mrtt-exit/${exit.id}/password '$stage/password'")
                    val output = ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit install ${exit.id} '$stage' '$host:$port' 'mrtt-exit-${routeId.take(32)}'", timeoutMs = 120_000)
                    check(activeExitTable(output) == exit.table) { "Каскад не поднялся. Проверьте порт MRTT на выходном VPS." }
                } finally {
                    runCatching { ssh.runRoot("rm -rf -- '$stage'") }
                }
            }
        }
    }

private suspend fun stageCascadeClient(context: Context, ssh: ManagedServerSSH): String {
    val architecture = when (ssh.runRoot("uname -m").trim()) {
        "x86_64" -> "amd64"
        "aarch64", "arm64" -> "arm64"
        "armv7l", "armv8l" -> "armv7"
        else -> error("Архитектура входного VPS не поддерживается")
    }
    val stage = ssh.runRoot("umask 077; mktemp -d /etc/.mrtt-exit.XXXXXXXX").trim()
    check(stage.matches(Regex("/etc/\\.mrtt-exit\\.[A-Za-z0-9]{8}")))
    try {
        val binary = context.assets.open("cascade-linux-$architecture").use { it.readBytes() }
        ssh.runRoot("umask 077; cat > '$stage/client'; chmod 700 '$stage/client'", binary, 180_000)
        return stage
    } catch (e: Exception) {
        withContext(NonCancellable) { runCatching { ssh.runRoot("rm -rf -- '$stage'") } }
        throw e
    }
}

private suspend fun addExitLocked(context: Context, entry: ManagedServer, target: ManagedServer) {
    val host = PeerAddress.host(target.ip).removeSurrounding("[", "]")
    val port = if (target.manualPortsEnabled) target.dtlsPort else 56000
    require(host.matches(Regex("[A-Za-z0-9.-]{1,253}"))) { "Выход по IPv6 не поддерживается" }
    require(!host.equals(PeerAddress.host(entry.ip), ignoreCase = true)) { "Выход должен быть на другом VPS" }
    val routeId = cascadeDigest("${PeerAddress.host(entry.ip).lowercase()}\n${host.lowercase()}")
    val id = routeId.take(8)
    val registered = loadExits(context, entry, emptyList()).exits.firstOrNull { it.id == id }
    if (registered != null) {
        check(registered.host.equals(host, ignoreCase = true)) { "Этот ID выхода уже занят" }
        return
    }
    val label = "MRTT cascade ${routeId.take(32)}"
    val existing = cascadePasswords(target).filter { it.label == label }
    check(existing.size <= 1) { "Для этого выхода найдено несколько записей доступа" }
    val password = existing.singleOrNull()?.password ?: (AdminApiClient.createPassword(
        target.ip, target.apiPort, target.adminApiToken, "", 365, 1, label,
    ) as? AdminApiClient.Result.Success)?.value?.password
        ?: error("Не удалось создать доступ на выходном VPS")
    val accessId = cascadeDigest(password)
    try {
        val exit = ManagedServerSSH.connect(context, entry).use { ssh ->
            val stage = stageCascadeClient(context, ssh)
            try {
                val secret = password.toByteArray()
                try { ssh.runRoot("umask 077; cat > '$stage/password'", secret) } finally { secret.fill(0) }
                val device = "mrtt-exit-" + routeId.take(32)
                val output = ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit install $id '$stage' '$host:$port' '$device'", timeoutMs = 120_000)
                val table = activeExitTable(output) ?: error("Выход не настроился")
                val legacy = context.assets.open("cascade-deploy.sh").bufferedReader().use { it.readText() }
                try {
                    ssh.runRoot("if [ -f /etc/systemd/system/mrtt-cascade.service ]; then bash -c ${quoted(legacy)} mrtt-cascade remove; fi")
                } catch (e: Exception) {
                    runCatching { ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit remove $id") }
                    throw e
                }
                ServerExit(id, target.name.ifBlank { target.ip }, host, table, accessId)
            } finally {
                runCatching { ssh.runRoot("rm -rf -- '$stage'") }
            }
        }
        exitsRequest(context, entry, JSONObject().put("op", "upsert").put("record", exit.json()))
    } catch (e: Exception) {
        val recovered = withContext(NonCancellable) {
            runCatching {
                val current = loadExits(context, entry, emptyList()).exits.firstOrNull { it.id == id }
                if (current?.accessId == accessId) return@runCatching true
                check(current == null)
                ManagedServerSSH.connect(context, entry).use { ssh ->
                    ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit remove $id")
                }
                revokeExitAccess(target, accessId)
                false
            }
        }
        if (e is kotlinx.coroutines.CancellationException) throw e
        if (recovered.getOrNull() == true) return
        if (recovered.isFailure) error("Состояние выхода не подтверждено. Повторите добавление того же VPS.")
        throw e
    }
}

internal fun activeExitTable(output: String): Int? {
    val lines = output.trimEnd().lineSequence().map(String::trim).toList()
    if (lines.lastOrNull() != "active") return null
    return lines.asSequence().mapNotNull { Regex("EXIT_TABLE (\\d+)").matchEntire(it)?.groupValues?.get(1)?.toIntOrNull() }
        .singleOrNull()?.takeIf { it in 2001..2999 }
}

internal suspend fun removeExit(context: Context, server: ManagedServer, target: ManagedServer, exit: ServerExit) {
    exitChanges.withLock {
        withContext(Dispatchers.IO) {
            require(PeerAddress.host(target.ip).equals(exit.host, ignoreCase = true))
            val script = "bash -c ${quoted(exitScript(context))} mrtt-exit"
            val accessId = exit.accessId.ifBlank {
                val legacyId = ManagedServerSSH.connect(context, server).use { it.runRoot("$script credential ${exit.id}") }
                check(legacyId.matches(Regex("[a-f0-9]{64}"))) { "Не удалось определить доступ старого выхода" }
                exitsRequest(context, server, JSONObject().put("op", "upsert").put("record", exit.copy(accessId = legacyId).json()))
                legacyId
            }
            ManagedServerSSH.connect(context, server).use { it.runRoot("$script quiesce ${exit.id}") }
            revokeExitAccess(target, accessId)
            ManagedServerSSH.connect(context, server).use { it.runRoot("$script remove ${exit.id}") }
            exitsRequest(context, server, JSONObject().put("op", "remove").put("exit", exit.id))
        }
    }
}
