package com.mrtt.client

import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.DataInputStream
import java.io.IOException
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Socket
import java.net.URI
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

/** Отправляет готовый запрос DNS серверам UDP, TCP, TLS или DoH, мимо VPN. */
internal object DnsForwarder {
    private const val UDP_TIMEOUT_MS = 1_800
    private const val TCP_TIMEOUT_MS = 3_000
    private const val COOLDOWN_MS = 30_000L
    private val messageType = "application/dns-message".toMediaType()
    private val http = OkHttpClient.Builder().connectTimeout(3, TimeUnit.SECONDS).callTimeout(5, TimeUnit.SECONDS).build()
    private val failedUntil = ConcurrentHashMap<String, Long>()

    /** Адреса серверов из параметра вида -go-dns. */
    fun servers(arg: String): List<String> = when {
        arg.startsWith("custom:", ignoreCase = true) || arg.startsWith("doh:", ignoreCase = true) -> arg.substringAfter(':')
        else -> SettingsStore.mdttResolversFor(arg.lowercase())
    }.split(',').filter(String::isNotBlank)

    /** Ответ первого сервера, который справился. */
    fun exchange(servers: List<String>, query: ByteArray): ByteArray {
        var refused: ByteArray? = null
        var error: Exception? = null
        val now = System.nanoTime() / 1_000_000
        for (server in servers.sortedBy { (failedUntil[it] ?: now) > now }) {
            try {
                val reply = ask(server, query)
                if (!DnsPackets.isReplyTo(query, reply)) throw IOException("Чужой ответ DNS")
                val code = reply[3].toInt() and 15
                if (code == 2 || code == 5) { // SERVFAIL, REFUSED: может ответить следующий
                    refused = reply
                    continue
                }
                failedUntil.remove(server)
                return reply
            } catch (e: Exception) {
                failedUntil[server] = now + COOLDOWN_MS
                error = e
            }
        }
        return refused ?: throw IOException("DNS не отвечает", error)
    }

    private fun ask(server: String, query: ByteArray): ByteArray {
        if (server.startsWith("https://", ignoreCase = true)) return askHttps(server, query)
        val uri = URI(when {
            "://" in server -> server
            server.count { it == ':' } > 1 && !server.startsWith("[") -> "udp://[$server]"
            else -> "udp://$server"
        })
        val host = checkNotNull(uri.host) { "Непригодный адрес DNS" }.trim('[', ']')
        val scheme = uri.scheme.lowercase()
        val port = if (uri.port > 0) uri.port else if (scheme == "tls") 853 else 53
        val address = InetSocketAddress(InetAddress.getByName(host), port)
        if (scheme != "udp") return askTcp(address, query, host.takeIf { scheme == "tls" })
        val reply = askUdp(address, query)
        val truncated = reply.size > 2 && reply[2].toInt() and 2 != 0
        return if (truncated) runCatching { askTcp(address, query, null) }.getOrDefault(reply) else reply
    }

    private fun askUdp(address: InetSocketAddress, query: ByteArray): ByteArray {
        DatagramSocket().use { socket ->
            socket.connect(address)
            socket.send(DatagramPacket(query, query.size))
            val packet = DatagramPacket(ByteArray(65_535), 65_535)
            val deadline = System.nanoTime() + UDP_TIMEOUT_MS * 1_000_000L
            var left = UDP_TIMEOUT_MS.toLong()
            while (left > 0) {
                socket.soTimeout = left.toInt()
                packet.length = packet.data.size
                socket.receive(packet)
                val reply = packet.data.copyOf(packet.length)
                if (DnsPackets.isReplyTo(query, reply)) return reply
                left = (deadline - System.nanoTime()) / 1_000_000
            }
        }
        throw IOException("DNS молчит")
    }

    private fun askTcp(address: InetSocketAddress, query: ByteArray, tlsName: String?): ByteArray = Socket().use { plain ->
        plain.connect(address, TCP_TIMEOUT_MS)
        plain.soTimeout = TCP_TIMEOUT_MS
        val socket = if (tlsName == null) plain else {
            val secure = (SSLSocketFactory.getDefault() as SSLSocketFactory).createSocket(plain, tlsName, address.port, true) as SSLSocket
            secure.sslParameters = secure.sslParameters.apply { endpointIdentificationAlgorithm = "HTTPS" }
            secure.startHandshake()
            secure
        }
        socket.getOutputStream().apply {
            write(byteArrayOf((query.size shr 8).toByte(), query.size.toByte()) + query)
            flush()
        }
        val input = DataInputStream(socket.getInputStream())
        ByteArray(input.readUnsignedShort()).also(input::readFully)
    }

    private fun askHttps(url: String, query: ByteArray): ByteArray {
        val request = Request.Builder().url(url).header("Accept", "application/dns-message")
            .post(query.toRequestBody(messageType)).build()
        http.newCall(request).execute().use { response ->
            if (!response.isSuccessful) throw IOException("HTTP ${response.code}")
            val body = response.body ?: throw IOException("Пустой ответ DNS")
            // Длину сервер может и не назвать, поэтому считается прочитанное.
            if (body.source().request(65_536)) throw IOException("Слишком большой ответ DNS")
            return body.bytes()
        }
    }
}
