// SPDX-License-Identifier: GPL-3.0-only
package com.mrtt.client.ui

import android.content.Context
import com.mrtt.client.AdminApiClient
import com.mrtt.client.LegacyMrttLink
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
import java.net.URI

/** Выход каскада: туннель MRTT с этого сервера на другой VPS со своей таблицей маршрутов. */
internal data class ServerExit(
    val id: String, val name: String, val host: String, val table: Int, val accessId: String = "", val kind: String = "",
    val remoteId: String = "",
) {
    fun json(): JSONObject = JSONObject().put("id", id).put("name", name).put("host", host)
        .put("table", table).put("access_id", accessId).put("kind", kind).put("remote_id", remoteId)

    val label: String get() = "$name [$host]"
    val isManagedCascade: Boolean get() = kind.isEmpty() || kind == "remote-warp"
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
    val supportsNodeRouting: Boolean = false,
    val supportsOutbounds: Boolean = false,
)

internal const val EXIT_DIRECT = "direct"
internal const val EXIT_PRIORITY_CONFIG = "config"
private const val EXITS_COMMAND = "/usr/local/bin/mrtt-server --exits"

private fun quoted(value: String) = "'" + value.replace("'", "'\"'\"'") + "'"

private suspend fun exitsRequest(context: Context, server: ManagedServer, request: JSONObject): String =
    withContext(Dispatchers.IO) {
        ManagedServerSSH.connect(context, server).use { ssh ->
            val payload = request.toString().toByteArray()
            try {
                ssh.runRoot(EXITS_COMMAND, payload, errorMessage = { output ->
                    runCatching { JSONObject(output).getString("error").take(240) }.getOrNull()
                })
            } finally { payload.fill(0) }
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
                ServerExit(it.getString("id"), it.optString("name"), it.optString("host"), it.getInt("table"),
                    it.optString("access_id"), it.optString("kind"), it.optString("remote_id"))
            }
        },
        defaultExit = reply.optString("default_exit"),
        priority = reply.optString("exit_priority"),
        configs = passwords.indices.associate { passwords[it] to configs.optString(it) },
        routingProfiles = parseNodeRouting(reply.optJSONArray("routing_profiles")),
        routingConfigs = passwords.indices.associate { passwords[it] to routingConfigs.optString(it) },
        supportsNodeRouting = reply.has("routing_profiles"),
        supportsOutbounds = reply.optInt("outbound_version") >= 1,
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
            if (!exit.isManagedCascade) {
                if (entry.id == deleted.id || host(deleted).equals(exit.host, true)) removeOutbound(context, entry, exit)
                continue
            }
            val target = when {
                entry.id == deleted.id -> installed.firstOrNull { host(it).equals(exit.host, true) }
                host(deleted).equals(exit.host, true) -> deleted
                else -> null
            }
            if (target != null) removeExit(context, entry, target, exit)
        }
    }
}

internal suspend fun saveExitSettings(context: Context, server: ManagedServer, state: ExitState, defaultExit: String) {
    val request = JSONObject().put("default_exit", defaultExit).put("exit_priority", EXIT_PRIORITY_CONFIG)
    if (state.supportsOutbounds) request.put("op", "default")
    else request.put("op", "set").put("exits", JSONArray(state.exits.map(ServerExit::json)))
    exitsRequest(context, server, request)
}

internal suspend fun setConfigExit(context: Context, server: ManagedServer, password: String, exit: String) {
    exitsRequest(context, server, JSONObject().put("op", "config").put("password", password).put("exit", exit))
}

internal suspend fun setSubscriptionExit(context: Context, server: ManagedServer, passwords: List<String>, exit: String) {
    exitsRequest(context, server, JSONObject().put("op", "configs").put("passwords", JSONArray(passwords)).put("exit", exit))
}

private fun exitScript(context: Context) = context.assets.open("cascade-exit.sh").bufferedReader().use { it.readText() }

private val exitChanges = Mutex()
internal const val DEFAULT_OUTBOUND_PROBE = "https://www.google.com/generate_204"

internal fun outboundProbeUrl(value: String): String? = runCatching {
    val address = URI(value.trim())
    require(address.scheme in setOf("http", "https") && address.host != null &&
        address.rawUserInfo == null && address.rawFragment == null && value.length <= 2048)
    address.toASCIIString()
}.getOrNull()

internal suspend fun pingOutbound(context: Context, entry: ManagedServer, exit: ServerExit, url: String): Long =
    withContext(Dispatchers.IO) {
        val target = requireNotNull(outboundProbeUrl(url))
        ManagedServerSSH.connect(context, entry).use { ssh ->
            val output = ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit ping ${exit.id} ${quoted(target)}",
                timeoutMs = 30_000)
            Math.round(output.toDouble() * 1000)
        }
    }

internal suspend fun installXrayOutbound(
    context: Context, entry: ManagedServer, link: XrayOutboundLink?, probe: String,
) = exitChanges.withLock {
    withContext(Dispatchers.IO) {
        val kind = link?.kind ?: "warp"
        val host = link?.host ?: PeerAddress.host(entry.ip).removeSurrounding("[", "]")
        val id = cascadeDigest(link?.json?.toString() ?: "mrtt-warp-masque").take(8)
        val state = loadExits(context, entry, emptyList())
        check(state.supportsOutbounds) { "Обновите MRTT на VPS перед установкой исходящего" }
        val existing = state.exits.firstOrNull { it.id == id }
        check(existing == null || existing.kind == kind && existing.host == host) { "ID исходящего уже занят" }
        val script = "bash -c ${quoted(exitScript(context))} mrtt-exit"
        val exit = ManagedServerSSH.connect(context, entry).use { ssh ->
            val stage = newExitStage(ssh)
            try {
                if (link == null) {
                    ssh.runRoot(
                        "umask 077; $script tools $id && $EXITS_WARP_REGISTER > '$stage/warp.json' && " +
                            "python3 -c ${quoted(WARP_STAGE_SOURCE)} '$stage'", timeoutMs = 120_000,
                    )
                } else {
                    val config = link.json.toString().toByteArray()
                    try { ssh.runRoot("umask 077; cat > '$stage/outbound.json'", config) } finally { config.fill(0) }
                }
                val target = if (link == null) requireNotNull(outboundProbeUrl(probe)) else ""
                val output = ssh.runRoot("$script install-xray $id '$stage' ${quoted(target)}", timeoutMs = 180_000)
                val table = activeExitTable(output) ?: error("Исходящее не запустилось")
                ServerExit(id, link?.name ?: "WARP MASQUE", host, table, kind = kind)
            } finally {
                withContext(NonCancellable) {
                    runCatching {
                        ssh.runRoot("if [ -s '$stage/warp-registration.json' ]; then " +
                            "/usr/local/bin/mrtt-server --warp-masque delete < '$stage/warp-registration.json' || true; " +
                            "fi; rm -rf -- '$stage'")
                    }
                }
            }
        }
        try {
            exitsRequest(context, entry, JSONObject().put("op", "upsert").put("record", exit.json()))
        } catch (e: Exception) {
            withContext(NonCancellable) {
                if (existing == null && runCatching { loadExits(context, entry, emptyList()) }.getOrNull()
                        ?.exits?.none { it.id == id } == true) {
                    runCatching { ManagedServerSSH.connect(context, entry).use { it.runRoot("$script remove $id") } }
                }
            }
            throw e
        }
    }
}

private const val EXITS_WARP_REGISTER = "/usr/local/bin/mrtt-server --warp-masque register"
private val WARP_STAGE_SOURCE = """
import json
import pathlib
import sys

root = pathlib.Path(sys.argv[1])
response = json.loads((root / "warp.json").read_text())
for name, key in [("warp-registration.json", "registration"), ("outbound.json", "outbound")]:
    (root / name).write_text(json.dumps(response[key]))
""".trimIndent()

internal suspend fun addMrttOutbound(context: Context, entry: ManagedServer, link: String) = exitChanges.withLock {
    withContext(Dispatchers.IO) {
        val profile = requireNotNull(LegacyMrttLink.importProfile(link)) { "Некорректная ссылка MRTT" }
        val host = PeerAddress.host(profile.peer)
        require(host.matches(Regex("[A-Za-z0-9.-]{1,253}"))) { "Выход MRTT требует IPv4 или доменного имени" }
        require(!host.equals(PeerAddress.host(entry.ip), true)) { "Выберите удалённый VPS MRTT" }
        require(profile.password.isNotBlank()) { "В ссылке MRTT отсутствует пароль конфига" }
        val routeId = cascadeDigest("mrtt-link\n${entry.id}\n${profile.peer}\n${profile.password}")
        val id = routeId.take(8)
        val state = loadExits(context, entry, emptyList())
        check(state.supportsOutbounds) { "Обновите MRTT на VPS перед установкой исходящего" }
        val existing = state.exits.firstOrNull { it.id == id }
        check(existing == null || existing.kind == "mrtt" && existing.host == host) { "ID исходящего уже занят" }
        val exit = ManagedServerSSH.connect(context, entry).use { ssh ->
            val stage = stageCascadeClient(context, ssh)
            try {
                val secret = profile.password.toByteArray()
                try { ssh.runRoot("umask 077; cat > '$stage/password'", secret) } finally { secret.fill(0) }
                val command = "bash -c ${quoted(exitScript(context))} mrtt-exit install $id '$stage' " +
                    "${quoted(profile.peer)} 'mrtt-exit-${routeId.take(32)}'"
                val output = ssh.runRoot(command, timeoutMs = 120_000)
                val table = activeExitTable(output) ?: error("Выход MRTT не поднялся. Проверьте адрес и доступ профиля.")
                ServerExit(id, profile.name.take(64), host, table, kind = "mrtt")
            } finally {
                runCatching { ssh.runRoot("rm -rf -- '$stage'") }
            }
        }
        try {
            exitsRequest(context, entry, JSONObject().put("op", "upsert").put("record", exit.json()))
        } catch (e: Exception) {
            withContext(NonCancellable) {
                if (existing == null && runCatching { loadExits(context, entry, emptyList()) }.getOrNull()
                        ?.exits?.none { it.id == id } == true) {
                    runCatching {
                        ManagedServerSSH.connect(context, entry).use { ssh ->
                            ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit remove $id")
                        }
                    }
                }
            }
            throw e
        }
    }
}

internal suspend fun removeOutbound(context: Context, entry: ManagedServer, exit: ServerExit) =
    exitChanges.withLock {
        require(!exit.isManagedCascade)
        withContext(Dispatchers.IO) {
            ManagedServerSSH.connect(context, entry).use { ssh ->
                ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit quiesce ${exit.id}")
            }
            exitsRequest(context, entry, JSONObject().put("op", "remove").put("exit", exit.id))
            ManagedServerSSH.connect(context, entry).use { ssh ->
                ssh.runRoot("bash -c ${quoted(exitScript(context))} mrtt-exit remove ${exit.id}")
            }
        }
    }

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
            require(exit.isManagedCascade)
            val routeId = managedRouteId(entry, host, exit.remoteId)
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
    val stage = newExitStage(ssh)
    try {
        val binary = context.assets.open("cascade-linux-$architecture").use { it.readBytes() }
        ssh.runRoot("umask 077; cat > '$stage/client'; chmod 700 '$stage/client'", binary, 180_000)
        return stage
    } catch (e: Exception) {
        withContext(NonCancellable) { runCatching { ssh.runRoot("rm -rf -- '$stage'") } }
        throw e
    }
}

private fun newExitStage(ssh: ManagedServerSSH): String =
    ssh.runRoot("umask 077; mktemp -d /etc/.mrtt-exit.XXXXXXXX").trim().also {
        check(it.matches(Regex("/etc/\\.mrtt-exit\\.[A-Za-z0-9]{8}")))
    }

internal suspend fun addRemoteWarp(context: Context, entry: ManagedServer, target: ManagedServer, remote: ServerExit) =
    exitChanges.withLock {
        require(remote.kind == "warp")
        withContext(Dispatchers.IO) { addExitLocked(context, entry, target, remote) }
    }

private suspend fun addExitLocked(context: Context, entry: ManagedServer, target: ManagedServer, remote: ServerExit? = null) {
    val host = PeerAddress.host(target.ip).removeSurrounding("[", "]")
    val port = if (target.manualPortsEnabled) target.dtlsPort else 56000
    require(host.matches(Regex("[A-Za-z0-9.-]{1,253}"))) { "Выход по IPv6 не поддерживается" }
    require(!host.equals(PeerAddress.host(entry.ip), ignoreCase = true)) { "Выход должен быть на другом VPS" }
    val routeId = managedRouteId(entry, host, remote?.id.orEmpty())
    val id = routeId.take(8)
    val state = loadExits(context, entry, emptyList())
    check(remote == null || state.supportsOutbounds) { "Обновите MRTT на входном VPS для удалённого WARP" }
    val registered = state.exits.firstOrNull { it.id == id }
    if (registered != null) {
        check(registered.host.equals(host, ignoreCase = true) && registered.remoteId == remote?.id.orEmpty()) {
            "Этот ID выхода уже занят"
        }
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
        if (remote != null) setConfigExit(context, target, password, remote.id)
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
                if (remote == null) ServerExit(id, target.name.ifBlank { target.ip }, host, table, accessId)
                else ServerExit(id, "WARP MASQUE · ${target.name.ifBlank { "VPS" }}", host, table,
                    accessId, kind = "remote-warp", remoteId = remote.id)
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

private fun managedRouteId(entry: ManagedServer, host: String, remoteId: String): String {
    val route = "${PeerAddress.host(entry.ip).lowercase()}\n${host.lowercase()}"
    return cascadeDigest(if (remoteId.isEmpty()) route else "$route\n$remoteId")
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
