package com.mrtt.client

import android.net.LocalSocket
import android.net.LocalSocketAddress
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import org.json.JSONObject
import java.io.DataInputStream
import java.io.EOFException
import java.io.IOException
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URL

internal class TunnelHttpConnection(url: URL, private val probe: Boolean = false, private val limit: Int = 0,
    private val tunnelSocket: String? = TunnelManager.serviceHttpSocket) : HttpURLConnection(url) {
    private var socket: LocalSocket? = null
    private var input: InputStream? = null
    private var response: JSONObject? = null

    override fun connect() {
        if (connected) return
        val path = checkNotNull(tunnelSocket) { "HTTP через MRTT ещё недоступен" }
        val channel = LocalSocket()
        socket = channel
        try {
            channel.connect(LocalSocketAddress(path, LocalSocketAddress.Namespace.FILESYSTEM))
            // Go limits the probe to 5s. Give the local socket time to deliver the result.
            channel.soTimeout = if (probe) 5_400 else 48_000
            val request = JSONObject().put("url", url.toExternalForm()).put("probe", probe).put("limit", limit)
            if (!probe) request.put("accept", getRequestProperty("Accept").orEmpty())
                .put("agent", getRequestProperty("User-Agent").orEmpty())
            channel.outputStream.write((request.toString() + "\n").toByteArray(Charsets.UTF_8))
            val stream = channel.inputStream.buffered()
            val header = java.io.ByteArrayOutputStream()
            while (true) {
                val value = stream.read()
                check(value != -1) { "Туннель закрыл HTTP-запрос" }
                if (value == 10) break
                check(header.size() < 24_576) { "Некорректный ответ MRTT" }
                header.write(value)
            }
            val metadata = JSONObject(header.toString(Charsets.UTF_8.name()))
            val error = metadata.optString("error")
            check(error.isEmpty()) { "HTTP-запрос через MRTT завершился ошибкой" }
            input = TunnelResponseBody(DataInputStream(stream))
            response = metadata
            connected = true
        } catch (e: Exception) {
            disconnect()
            throw e
        }
    }

    override fun getResponseCode(): Int {
        connect()
        return checkNotNull(response).getInt("code")
    }

    override fun getInputStream(): InputStream {
        connect()
        return checkNotNull(input)
    }

    override fun getHeaderField(name: String): String? {
        connect()
        val headers = response?.optJSONObject("headers") ?: return null
        val matching = headers.keys().asSequence().firstOrNull { it.equals(name, ignoreCase = true) } ?: return null
        return headers.optJSONArray(matching)?.optString(0)?.takeIf(String::isNotEmpty)
    }

    override fun getContentLengthLong(): Long = getHeaderField("Content-Length")?.toLongOrNull() ?: -1L
    override fun usingProxy(): Boolean = true

    override fun disconnect() {
        runCatching { socket?.close() }
        socket = null
        response = null
        input = null
        connected = false
    }

    companion object {
        internal fun route(limit: Int = 0): (URL) -> HttpURLConnection {
            val tunnel = TunnelManager.running.value || TunnelManager.isReconnecting.value
            val socket = TunnelManager.serviceHttpSocket
            return { url ->
                if (tunnel) TunnelHttpConnection(url, limit = limit, tunnelSocket = socket)
                else url.openConnection() as HttpURLConnection
            }
        }

        internal suspend fun measure(target: String): Long = withContext(Dispatchers.IO) {
            val url = try { URL(target) } catch (_: java.net.MalformedURLException) { return@withContext -1L }
            val readyDeadline = android.os.SystemClock.elapsedRealtime() + 45_000
            while (TunnelManager.running.value || TunnelManager.isConnecting.value || TunnelManager.isReconnecting.value) {
                val socket = TunnelManager.serviceHttpSocket
                if (socket != null && java.io.File(socket).exists() && TunnelManager.running.value) {
                    val connection = TunnelHttpConnection(url, probe = true, tunnelSocket = socket)
                    try {
                        if (connection.responseCode in 100..599) {
                            return@withContext connection.response?.optLong("milliseconds", -1L) ?: -1L
                        }
                        return@withContext -1L
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: IOException) {
                        if (e is java.net.SocketTimeoutException) {
                            android.util.Log.w("TunnelHttpConnection", "Active tunnel HTTP probe timed out")
                            return@withContext -1L
                        }
                    } catch (e: Exception) {
                        android.util.Log.d("TunnelHttpConnection", "Active tunnel probe failed: ${e.javaClass.simpleName}")
                        return@withContext -1L
                    } finally {
                        connection.disconnect()
                    }
                }
                if (android.os.SystemClock.elapsedRealtime() >= readyDeadline) {
                    android.util.Log.w("TunnelHttpConnection", "Active tunnel HTTP socket did not become ready")
                    return@withContext -1L
                }
                delay(40)
            }
            -1L
        }
    }
}

private class TunnelResponseBody(private val input: DataInputStream) : InputStream() {
    private var remaining = 0
    private var finished = false
    private val byte = ByteArray(1)

    override fun read(): Int {
        if (read(byte, 0, 1) < 0) return -1
        return byte[0].toInt() and 255
    }

    override fun read(buffer: ByteArray, offset: Int, length: Int): Int {
        if (length == 0) return 0
        if (finished) return -1
        if (remaining == 0) {
            remaining = input.readInt()
            if (remaining == 0) {
                finished = true
                return -1
            }
            if (remaining !in 1..16_384) throw IOException("Некорректный блок HTTP MRTT")
        }
        val count = input.read(buffer, offset, minOf(length, remaining))
        if (count < 0) throw EOFException("MRTT оборвал загрузку")
        remaining -= count
        return count
    }

    override fun close() = input.close()
}
