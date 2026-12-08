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
import java.util.UUID

/** Выход каскада: туннель MRTT с этого сервера на другой VPS со своей таблицей маршрутов. */
internal data class ServerExit(val id: String, val name: String, val host: String, val table: Int)

internal data class ExitState(
    val exits: List<ServerExit> = emptyList(),
    val defaultExit: String = "",
    /** "" — главнее настройка сервера, "config" — настройка конфига. */
    val priority: String = "",
    /** Пароль конфига → его выход: "" как на сервере, "direct" этот сервер, иначе ID выхода. */
    val configs: Map<String, String> = emptyMap(),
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
    return ExitState(
        exits = List(exits.length()) { i ->
            exits.getJSONObject(i).let { ServerExit(it.getString("id"), it.optString("name"), it.optString("host"), it.getInt("table")) }
        },
        defaultExit = reply.optString("default_exit"),
        priority = reply.optString("exit_priority"),
        configs = passwords.indices.associate { passwords[it] to configs.optString(it) },
    )
}

internal suspend fun saveExitSettings(context: Context, server: ManagedServer, exits: List<ServerExit>, defaultExit: String, priority: String) {
    val list = JSONArray(exits.map { JSONObject().put("id", it.id).put("name", it.name).put("host", it.host).put("table", it.table) })
    exitsRequest(context, server, JSONObject().put("op", "set").put("exits", list)
        .put("default_exit", defaultExit).put("exit_priority", priority))
}

internal suspend fun setConfigExit(context: Context, server: ManagedServer, password: String, exit: String) {
    exitsRequest(context, server, JSONObject().put("op", "config").put("password", password).put("exit", exit))
}

private fun exitScript(context: Context) = context.assets.open("cascade-exit.sh").bufferedReader().use { it.readText() }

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
internal suspend fun addExit(context: Context, entry: ManagedServer, target: ManagedServer): ServerExit = withContext(Dispatchers.IO) {
    val host = PeerAddress.host(target.ip).removeSurrounding("[", "]")
    val port = if (target.manualPortsEnabled) target.dtlsPort else 56000
    require(host.matches(Regex("[A-Za-z0-9.-]{1,253}"))) { "Выход по IPv6 не поддерживается" }
    require(!host.equals(PeerAddress.host(entry.ip), ignoreCase = true)) { "Выход должен быть на другом VPS" }
    val id = UUID.randomUUID().toString().replace("-", "").take(8)
    AdminApiClient.configureServer(target.ip, target.apiPort, target.adminCertPin)
    val access = AdminApiClient.createPassword(target.ip, target.apiPort, target.adminApiToken, "", 365, 1,
        "Выход для ${entry.name.ifBlank { entry.ip }}")
    val password = (access as? AdminApiClient.Result.Success)?.value?.password
        ?: error("Не удалось создать доступ на выходном VPS")
    try {
        ManagedServerSSH.connect(context, entry).use { ssh ->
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
                val secret = password.toByteArray()
                try { ssh.runRoot("umask 077; cat > '$stage/password'", secret) } finally { secret.fill(0) }
                val device = "mrtt-exit-" + UUID.randomUUID().toString().replace("-", "")
                val output = ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit install $id '$stage' '$host:$port' '$device'", timeoutMs = 120_000)
                val table = activeExitTable(output) ?: error("Выход не настроился")
                val legacy = context.assets.open("cascade-deploy.sh").bufferedReader().use { it.readText() }
                try {
                    ssh.runRoot("if [ -f /etc/systemd/system/mrtt-cascade.service ]; then bash -c ${quoted(legacy)} mrtt-cascade remove; fi")
                } catch (e: Exception) {
                    runCatching { ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit remove $id") }
                    throw e
                }
                ServerExit(id, target.name.ifBlank { target.ip }, host, table)
            } finally {
                runCatching { ssh.runRoot("rm -rf -- '$stage'") }
            }
        }
    } catch (e: Exception) {
        withContext(NonCancellable) { AdminApiClient.deletePassword(target.ip, target.apiPort, target.adminApiToken, password) }
        throw e
    }
}

internal fun activeExitTable(output: String): Int? {
    val lines = output.trimEnd().lineSequence().map(String::trim).toList()
    if (lines.lastOrNull() != "active") return null
    return lines.asSequence().mapNotNull { Regex("EXIT_TABLE (\\d+)").matchEntire(it)?.groupValues?.get(1)?.toIntOrNull() }
        .singleOrNull()?.takeIf { it in 2001..2999 }
}

internal suspend fun removeExit(context: Context, server: ManagedServer, exit: ServerExit) = withContext(Dispatchers.IO) {
    ManagedServerSSH.connect(context, server).use { ssh ->
        ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit remove ${exit.id}")
    }
}
