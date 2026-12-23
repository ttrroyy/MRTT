package com.mrtt.client

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import android.system.ErrnoException
import android.system.Os
import android.system.OsConstants
import android.system.StructPollfd
import android.util.Log
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Semaphore
import java.io.FileDescriptor
import java.io.FileInputStream
import java.io.FileOutputStream
import kotlin.concurrent.thread

/** Включает и выключает [LocalDnsVpnService] по настройкам и состоянию туннеля. */
internal object LocalDns {
    val active = MutableStateFlow(false)

    fun wanted(context: Context): Boolean {
        val config = DnsRules.load(context)
        // VPN в Android один: пока работает туннель, правила выполняет ядро.
        return config.withoutVpn && config.active &&
            !TunnelManager.running.value && !TunnelManager.isConnecting.value
    }

    /** Вызывать из главного потока. */
    fun sync(context: Context) {
        val app = context.applicationContext
        if (!wanted(app)) {
            LocalDnsVpnService.instance?.shutdown()
            return
        }
        if (LocalDnsVpnService.instance != null) return
        // Без разрешения (или с чужим VPN) не включаемся: диалог показывает экран настроек.
        if (runCatching { VpnService.prepare(app) }.getOrElse { return } != null) return
        // Из фона Android может не дать запустить сервис: тогда он включится при открытии приложения.
        runCatching { ContextCompat.startForegroundService(app, Intent(app, LocalDnsVpnService::class.java)) }
            .onFailure { Log.w("LocalDns", "start refused: $it") }
    }
}

/**
 * Блокировка рекламы и отдельный DNS без подключения к серверу. В этот VPN
 * уходят только запросы к его же адресу DNS, остальной трафик идёт как обычно.
 */
class LocalDnsVpnService : VpnService() {
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private val slots = Semaphore(64)
    private val writeLock = Any()
    private var output: FileOutputStream? = null
    private var wake: FileDescriptor? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        try {
            showNotification()
            // Не раньше: до показа уведомления останавливать сервис нельзя, Android уронит приложение.
            instance = this
            if (!LocalDns.wanted(this)) shutdown()
            else if (wake == null) open()
        } catch (e: Exception) {
            Log.w(TAG, "start failed", e)
            shutdown()
        }
        return if (wake != null) START_STICKY else START_NOT_STICKY
    }

    private fun showNotification() {
        NotificationHelper.ensureTunnelChannel(this)
        val open = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val notification = NotificationCompat.Builder(this, NotificationHelper.TUNNEL_CHANNEL_ID)
            .setContentTitle("MRTT").setContentText("Фильтр DNS без подключения")
            .setSmallIcon(R.drawable.ic_stat_connected).setContentIntent(open)
            .setOngoing(true).setLocalOnly(true).setSilent(true).setShowWhen(false)
            .setCategory(NotificationCompat.CATEGORY_SERVICE).build()
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else startForeground(NOTIFICATION_ID, notification)
    }

    private fun open() {
        val builder = Builder().setSession("MRTT DNS").setMtu(MTU).setBlocking(true)
            .addAddress(ADDRESS, 32).addDnsServer(DNS_ADDRESS).addRoute(DNS_ADDRESS, 32)
            .allowFamily(OsConstants.AF_INET).allowFamily(OsConstants.AF_INET6)
            .addDisallowedApplication(packageName)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) builder.setMetered(false)
        val tun = checkNotNull(builder.establish()) { "Android не создал VPN" }
        val pipe = Os.pipe()
        val stream = FileOutputStream(tun.fileDescriptor)
        wake = pipe[1]
        synchronized(writeLock) { output = stream }
        LocalDns.active.value = true
        thread(name = "local-dns") {
            try {
                readPackets(tun, pipe[0])
            } catch (e: Exception) {
                Log.w(TAG, "read failed", e)
            } finally {
                // Дескриптор закрывает только этот поток: иначе его номер мог бы занять другой файл.
                synchronized(writeLock) { if (output === stream) output = null }
                runCatching { tun.close() }
                runCatching { Os.close(pipe[0]) }
                ContextCompat.getMainExecutor(this).execute { if (wake === pipe[1]) shutdown() }
            }
        }
    }

    private fun readPackets(tun: ParcelFileDescriptor, stop: FileDescriptor) {
        fun poll(target: FileDescriptor) = StructPollfd().apply { fd = target; events = OsConstants.POLLIN.toShort() }
        val packets = poll(tun.fileDescriptor)
        val stopped = poll(stop)
        val input = FileInputStream(tun.fileDescriptor)
        val buffer = ByteArray(MTU)
        while (true) {
            try {
                Os.poll(arrayOf(packets, stopped), -1)
            } catch (e: ErrnoException) {
                if (e.errno == OsConstants.EINTR) continue
                throw e
            }
            if (stopped.revents.toInt() != 0 || packets.revents.toInt() and OsConstants.POLLIN.inv() != 0) return
            if (packets.revents.toInt() == 0) continue
            val size = input.read(buffer)
            if (size < 0) return
            val question = DnsPackets.parse(buffer.copyOf(size)) ?: continue
            if (!slots.tryAcquire()) continue
            scope.launch {
                try {
                    write(DnsPackets.reply(question, resolve(question)))
                } finally {
                    slots.release()
                }
            }
        }
    }

    private suspend fun resolve(question: DnsQuestion): ByteArray = try {
        val rules = DnsRules.current(this)
        val decision = rules.decide(question.domain) {
            DnsRules.owners(this, question.fromIp, question.fromPort, question.toIp, 53)
        }
        val reply = when (decision) {
            DnsDecision.Block -> DnsPackets.refusal(question, DnsPackets.NXDOMAIN)
            DnsDecision.Pass -> DnsForwarder.exchange(plainServers(rules.config), question.message)
            is DnsDecision.Server -> DnsForwarder.exchange(DnsForwarder.servers(decision.arg), question.message)
        }
        if (reply.size > MTU - DnsPackets.HEADERS) DnsPackets.refusal(question, DnsPackets.SERVFAIL)
        else reply.also { if (rules.config.perApp) DnsPackets.clearTtl(it) }
    } catch (e: kotlinx.coroutines.CancellationException) { throw e }
    catch (_: Exception) { DnsPackets.refusal(question, DnsPackets.SERVFAIL) }

    private fun plainServers(config: DnsRulesConfig): List<String> {
        val arg = SettingsStore.profileGoDnsArg(config.plainDns)
        return (if (arg == null || arg == "operator") NetworkDns.current(this) else DnsForwarder.servers(arg))
            .ifEmpty { DnsForwarder.servers("yandex") }
    }

    private fun write(packet: ByteArray) {
        synchronized(writeLock) { runCatching { output?.write(packet) } }
    }

    /** Чтение останавливает закрытый конец канала; TUN закрывает сам поток чтения. */
    internal fun shutdown() {
        wake?.let { runCatching { Os.close(it) } }
        wake = null
        if (instance === this) {
            instance = null
            LocalDns.active.value = false
        }
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    override fun onRevoke() = ContextCompat.getMainExecutor(this).execute(::shutdown)

    override fun onDestroy() {
        shutdown()
        scope.cancel()
        super.onDestroy()
    }

    companion object {
        private const val TAG = "LocalDnsVpnService"
        private const val NOTIFICATION_ID = 41
        // 198.18.0.0/15 отведена для стендов и в домашних сетях не встречается.
        private const val ADDRESS = "198.18.53.1"
        private const val DNS_ADDRESS = "198.18.53.2"
        /** Через этот интерфейс ходят только ответы DNS: большие уходят одним пакетом. */
        private const val MTU = 9000

        internal var instance: LocalDnsVpnService? = null
            private set
    }
}
