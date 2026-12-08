package com.mrtt.client

import android.content.Context
import androidx.compose.runtime.mutableStateMapOf
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import java.io.File

internal fun diagPortsArg(basePeer: String, dtlsPort: Int, directPort: Int, rawPort: Int): String {
    val dtls = PeerAddress.port(basePeer) ?: dtlsPort
    return "dtls=$dtls,direct=$directPort,raw=$rawPort"
}

/**
 * Проверка соединения для отдельного профиля (вкладка «Профили»).
 *
 * Запускает Go-клиент в режиме -diag отдельным процессом — туннель не
 * трогается, можно проверить любой профиль, даже когда подключён другой.
 * Параметры те же, с которыми профиль подключался бы сейчас: режим, порты,
 * транспорт и свои адреса TURN, маскировка, DNS (с запасным DNS сети),
 * ключ сервера из ссылки.
 */
object ProfileDiagnostics {
    /** Состояние проверки по id профиля — для листа с подробностями. */
    val states = mutableStateMapOf<String, DiagnosticsState>()

    private const val TIMEOUT_MS = 60_000L

    fun isRunning(profileId: String): Boolean =
        states[profileId]?.let { it.running || it.requested } == true

    /**
     * Запускает проверку и ждёт итога. Возвращает задержку до сервера в мс
     * (если сервер ответил) или -1.
     */
    suspend fun run(context: Context, profile: ConnectionProfile): Long {
        val id = profile.id
        val started = withContext(Dispatchers.Main) {
            if (isRunning(id)) false else {
                states[id] = DiagnosticsState(requested = true)
                true
            }
        }
        if (!started) return -1L

        return withContext(Dispatchers.IO) {
            var credsFile: File? = null
            try {
                val process = buildProcess(context, profile) { credsFile = it }.start()
                coroutineScope {
                    try {
                        val reader = launch {
                            process.inputStream.bufferedReader().useLines { lines ->
                                for (line in lines) {
                                    val trimmed = line.trim()
                                    if (!trimmed.startsWith(ConnectionDiagnostics.LINE_PREFIX)) continue
                                    withContext(Dispatchers.Main) {
                                        val current = states[id] ?: DiagnosticsState()
                                        ConnectionDiagnostics.apply(current, trimmed)?.let { states[id] = it }
                                    }
                                }
                            }
                        }
                        withTimeoutOrNull(TIMEOUT_MS) { reader.join() }
                    } finally {
                        // Прерываем блокирующее чтение при отмене или таймауте.
                        if (process.isAlive) process.destroyForcibly()
                    }
                }
            } catch (e: CancellationException) {
                withContext(NonCancellable + Dispatchers.Main) { states.remove(id) }
                throw e
            } catch (e: Exception) {
                finishWithError(id, "Проверка не завершилась", e.message ?: "Ошибка проверки")
                return@withContext -1L
            } finally {
                credsFile?.delete()
            }
            withContext(Dispatchers.Main) {
                val st = states[id] ?: DiagnosticsState()
                if (st.running || st.requested || st.verdict == null) {
                    // Процесс завершился без итога (таймаут, падение).
                    states[id] = st.copy(
                        running = false,
                        requested = false,
                        finishedAtMs = System.currentTimeMillis(),
                        steps = st.steps.map {
                            if (it.state == DiagStepState.RUNNING) it.copy(state = DiagStepState.SKIP, text = "не завершено") else it
                        },
                    )
                }
            }
            val verdict = states[id]?.verdict
            val rtt = verdict?.facts?.get("rtt_ms")?.toLongOrNull()
            if (rtt != null && verdict.severity != DiagSeverity.ERROR) rtt else -1L
        }
    }

    private suspend fun finishWithError(id: String, title: String, text: String) {
        withContext(Dispatchers.Main) {
            val now = System.currentTimeMillis()
            states[id] = DiagnosticsState(
                runId = now,
                trigger = "manual",
                startedAtMs = now,
                finishedAtMs = now,
                verdict = DiagVerdict("config", DiagSeverity.ERROR, title, text, emptyList(), emptyMap()),
            )
        }
    }

    private suspend fun buildProcess(
        context: Context,
        profile: ConnectionProfile,
        rememberCredsFile: (File) -> Unit,
    ): ProcessBuilder {
        val binary = File(context.applicationInfo.nativeLibraryDir, "libclient.so")
        check(binary.exists()) { "Компонент MRTT не найден. Переустановите приложение." }
        require(profile.peer.isNotBlank() && profile.password.isNotBlank()) { "Укажите сервер и пароль профиля." }
        val store = SettingsStore(context)
        val manualPorts = store.manualPortsEnabled.first()
        val dtlsPort = if (manualPorts) store.serverDtlsPort.first() else 56000
        val directPort = if (manualPorts) store.serverDirectPort.first() else 56002
        val rawPort = if (manualPorts) store.serverRawPort.first() else 56003
        val peer = PeerAddress.ensurePort(profile.peer, dtlsPort)
        val turnBindings = TurnBindings(context)
        val binding = turnBindings.forProfile(profile.id, peer)

        val androidId = android.provider.Settings.Secure.getString(
            context.contentResolver, android.provider.Settings.Secure.ANDROID_ID,
        ) ?: "unknown"

        val cmd = buildList {
            add(binary.absolutePath)
            add("-diag")
            addAll(listOf("-peer", peer))
            addAll(listOf("-password", profile.password))
            if (binding == null) {
                val personalMax = turnBindings.providerForProfile(profile.id, peer) == "max"
                if (!personalMax && store.vkTeamsCreds.first()) {
                    addAll(listOf("-vk", SettingsStore.TEAMS_LINK_PLACEHOLDER, "-vk-auth", "teams",
                        "-teams-cache", SettingsStore.teamsCacheFile(context).absolutePath))
                } else {
                    val hash: String
                    val creds: VkTurnCreds
                    if (personalMax) {
                        hash = PersonalMax.TURN_KEY
                        creds = PersonalMax(context).credentials()
                        add("-personal-max")
                    } else {
                        if (!VkAuthWebViewManager.hasVkSessionCookie()) {
                            VkAuthWebViewManager.loginOnly(context).getOrThrow()
                        }
                        hash = VkCallHashGenerator.generateHashes(context, 1).getOrThrow().first()
                        creds = VkAuthWebViewManager.authenticate(context, hash).getOrThrow()
                    }
                    val file = VkAuthWebViewManager.writeCredsFile(context, mapOf(hash to creds), temporary = true)
                    rememberCredsFile(file)
                    addAll(listOf("-vk", hash, "-vk-creds-file", file.absolutePath))
                }
                store.turnHosts.first().trim().takeIf(String::isNotEmpty)?.let { addAll(listOf("-turn", it)) }
            }
            addAll(listOf("-device-id", androidId))
            addAll(listOf("-mode", "rawtun", "-native-srtp", store.nativeSrtpMode.first()))
            addAll(listOf("-obfs", SettingsStore.normalizeObfsMode(store.obfsMode.first())))
            addAll(listOf("-turn-transport", SettingsStore.normalizeTurnTransport(store.turnTransport.first())))
            addAll(listOf("-go-dns", profile.goDns?.let(SettingsStore::profileGoDnsArg) ?: store.globalGoDnsArg()))
            NetworkDns.current(context).takeIf { it.isNotEmpty() }?.let {
                addAll(listOf("-dns-fallback", it.joinToString(",")))
            }
            addAll(listOf("-diag-ports", diagPortsArg(profile.peer, dtlsPort, directPort, rawPort)))
            profile.diagKey.takeIf { it.isNotBlank() }?.let { addAll(listOf("-diag-key", it)) }
        }
        return ProcessBuilder(cmd).directory(context.filesDir).redirectErrorStream(true).apply {
            val env = environment()
            val nativeDir = context.applicationInfo.nativeLibraryDir
            env["LD_LIBRARY_PATH"] = nativeDir
            binding?.applyTo(env, nativeDir)
            if (binding?.hasDnsTunnel == true) {
                val resolvers = profile.mdttDns?.takeIf(String::isNotBlank)?.let(SettingsStore::profileMdttResolvers)
                    ?: store.globalMdttResolvers()
                if (resolvers.isNotBlank()) env["MRTT_DNS_TUNNEL_RESOLVERS"] = resolvers
            }
        }
    }
}
