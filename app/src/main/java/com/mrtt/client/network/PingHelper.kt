package com.mrtt.client

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.delay
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.sync.Semaphore
import kotlinx.coroutines.sync.withPermit
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.CancellationException
import java.io.BufferedReader
import java.io.InputStreamReader
import java.util.concurrent.atomic.AtomicLong

object PingHelper {
    val pingResults = androidx.compose.runtime.mutableStateMapOf<String, Long>()
    val pingingState = androidx.compose.runtime.mutableStateMapOf<String, Boolean>()
    private val vkPingMutex = kotlinx.coroutines.sync.Mutex()
    private val pingSlots = Semaphore(3)

    /**
     * Executes a ping command via the proxy-turn-vk Go binary in -ping-only mode.
     * Returns the latency in milliseconds, or -1 if it fails or times out.
     */
    suspend fun measurePing(context: android.content.Context, profile: ConnectionProfile, provider: String? = null): Long =
        pingSlots.withPermit { runPing(context, profile, provider) }

    suspend fun measureHttpPing(context: android.content.Context, profile: ConnectionProfile): Long =
        pingSlots.withPermit {
            val store = SettingsStore(context)
            val url = store.httpProbeUrl.first()
            if (TunnelManager.running.value || TunnelManager.isConnecting.value || TunnelManager.isReconnecting.value) {
                val current = store.savedConnection()
                if (TunnelManager.running.value && TunnelManager.connectedProfileId() == profile.id) {
                    return@withPermit TunnelHttpConnection.measure(url)
                }
                if (!TunnelManager.running.value) return@withPermit -1L
                // RAW replies are distributed between workers registered to the same IP.
                if (PeerAddress.host(current.peer).equals(PeerAddress.host(profile.peer), ignoreCase = true)) {
                    return@withPermit -1L
                }
            }
            runPing(context, profile, null, url)
        }

    private suspend fun runPing(context: android.content.Context, profile: ConnectionProfile, provider: String?,
        httpUrl: String? = null): Long = withContext(Dispatchers.IO) {
        android.util.Log.d("PingHelper", "=== Starting ping for profile: ${profile.id} peer=${profile.peer} ===")
        var process: Process? = null
        var credsFile: java.io.File? = null
        try {
            val binaryPath = context.applicationInfo.nativeLibraryDir + "/libclient.so"
            val binaryFile = java.io.File(binaryPath)
            if (!binaryFile.exists()) {
                android.util.Log.e("PingHelper", "Binary not found at $binaryPath")
                return@withContext -1L
            }
            android.util.Log.d("PingHelper", "Binary exists: ${binaryFile.canExecute()}")

            val store = SettingsStore(context)
            val manualPorts = store.manualPortsEnabled.first()
            val defaultPort = if (manualPorts) store.serverDtlsPort.first() else 56000
            val peerWithPort = PeerAddress.ensurePort(profile.peer, defaultPort)
            val bindings = TurnBindings(context)
            val binding = if (provider == null) bindings.forProfile(profile.id, peerWithPort) else
                bindings.options(profile.id, peerWithPort)?.grants?.firstOrNull { it.provider == provider } ?: return@withContext -1L

            // DNS выбранного в профиле, иначе из настроек (пингуется не обязательно текущий профиль).
            val goDnsArg = profile.goDns?.let(SettingsStore::profileGoDnsArg) ?: store.globalGoDnsArg()
            val cmd = mutableListOf(
                binaryPath,
                "-mode", "rawtun",
                "-native-srtp", store.nativeSrtpMode.first(),
                "-obfs", SettingsStore.normalizeObfsMode(store.obfsMode.first()),
                "-turn-transport", SettingsStore.normalizeTurnTransport(store.turnTransport.first()),
                "-peer", peerWithPort,
                "-password", profile.password,
                "-go-dns", goDnsArg,
            )
            if (httpUrl == null) cmd += "-ping-only"
            else {
                val androidId = android.provider.Settings.Secure.getString(
                    context.contentResolver, android.provider.Settings.Secure.ANDROID_ID) ?: return@withContext -1L
                cmd += listOf("-http-probe", httpUrl, "-device-id", androidId, "-listen", "127.0.0.1:0")
            }
            if (binding == null) {
                store.turnHosts.first().trim().takeIf(String::isNotEmpty)?.let { cmd += listOf("-turn", it) }
            }
            if (binding == null && bindings.providerForProfile(profile.id, peerWithPort) == "max") {
                val creds = PersonalMax(context).credentials()
                val file = VkAuthWebViewManager.writeCredsFile(context, mapOf(PersonalMax.TURN_KEY to creds), temporary = true)
                credsFile = file
                cmd += listOf("-personal-max", "-vk", PersonalMax.TURN_KEY, "-vk-creds-file", file.absolutePath)
            } else if (binding == null && store.vkTeamsCreds.first()) {
                cmd += listOf("-vk", SettingsStore.TEAMS_LINK_PLACEHOLDER, "-vk-auth", "teams",
                    "-teams-cache", SettingsStore.teamsCacheFile(context).absolutePath)
            } else if (binding == null) {
                vkPingMutex.withLock {
                    if (TunnelManager.running.value || TunnelManager.isConnecting.value) return@withContext -1L
                    val hash = VkCallHashGenerator.generateHashes(context, 1).getOrThrow().first()
                    val credentials = VkAuthWebViewManager.authenticate(context, hash).getOrThrow()
                    val file = VkAuthWebViewManager.writeCredsFile(context, mapOf(hash to credentials), temporary = true)
                    credsFile = file
                    cmd += listOf("-vk", hash, "-vk-creds-file", file.absolutePath)
                }
            }
            NetworkDns.current(context).takeIf { it.isNotEmpty() }?.let {
                cmd += listOf("-dns-fallback", it.joinToString(","))
            }

            val processBuilder = ProcessBuilder(cmd)
            processBuilder.directory(context.filesDir)
            processBuilder.redirectErrorStream(true) // Merge stderr into stdout
            val env = processBuilder.environment()
            env["LD_LIBRARY_PATH"] = context.applicationInfo.nativeLibraryDir
            binding?.applyTo(env, context.applicationInfo.nativeLibraryDir)
            if (binding?.hasDnsTunnel == true) (profile.mdttDns?.takeIf(String::isNotBlank)?.let(SettingsStore::profileMdttResolvers)
                    ?: SettingsStore(context).globalMdttResolvers()).takeIf(String::isNotBlank)
                ?.let { env["MRTT_DNS_TUNNEL_RESOLVERS"] = it }

            val pingProcess = processBuilder.start()
            process = pingProcess
            android.util.Log.d("PingHelper", "Process started, reading output...")

            val timeMs = AtomicLong(-1L)
            val probeStartedAt = AtomicLong(0L)

            // Read merged stdout+stderr synchronously (since redirectErrorStream=true)
            val reader = BufferedReader(InputStreamReader(pingProcess.inputStream))
            val readerJob = launch(Dispatchers.IO) {
                try {
                    reader.forEachLine { line ->
                        android.util.Log.d("PingHelper", "OUTPUT: $line")
                        if (line.startsWith("PING_RESULT|")) {
                            val timeStr = line.substringAfter("PING_RESULT|").trim()
                            timeMs.set(timeStr.toLongOrNull() ?: -1L)
                        } else if (line == "PING_READY") {
                            probeStartedAt.compareAndSet(0L, android.os.SystemClock.elapsedRealtime())
                        } else if (line.startsWith("PING_ERROR|")) {
                            android.util.Log.e("PingHelper", "PING_ERROR: $line")
                        }
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    android.util.Log.e("PingHelper", "Error reading output", e)
                }
            }

            val startupDeadline = android.os.SystemClock.elapsedRealtime() + 45_000L
            while (pingProcess.isAlive) {
                val started = probeStartedAt.get()
                // The native probe caps the network request at 5s. Give it a
                // short grace period to return the result and close its worker.
                val deadline = if (started == 0L) startupDeadline else started + 5_400L
                val remaining = deadline - android.os.SystemClock.elapsedRealtime()
                if (remaining <= 0L) break
                delay(minOf(100L, remaining))
            }
            if (pingProcess.isAlive) {
                pingProcess.destroyForcibly()
                readerJob.cancel()
                android.util.Log.e("PingHelper", "Ping process timed out")
            } else {
                withTimeoutOrNull(1_000L) { readerJob.join() }
            }

            val measuredMs = timeMs.get()
            android.util.Log.d("PingHelper", "Process finished: timeMs=$measuredMs")

            if (measuredMs != -1L) {
                return@withContext measuredMs
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            android.util.Log.e("PingHelper", "Exception during ping", e)
        } finally {
            process?.takeIf { it.isAlive }?.destroyForcibly()
            credsFile?.delete()
        }
        return@withContext -1L
    }
}
