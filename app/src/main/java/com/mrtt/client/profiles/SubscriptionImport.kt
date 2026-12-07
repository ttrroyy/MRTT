package com.mrtt.client

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.util.Base64
import java.util.UUID

data class ParsedRemoteSubscription(
    val profiles: List<ConnectionProfile>,
    val subscriptionName: String? = null,
    val description: String = "",
    val trafficUsedMb: Double = 0.0,
    val trafficLimitMb: Double = 0.0,
    val updatedAt: String = "",
    val version: Int = 0
)

object SubscriptionImport {
    private const val MAX_RESPONSE_BYTES = 2 * 1024 * 1024 // 2 MB

    internal fun isRemoteURL(text: String): Boolean = text.none(Char::isWhitespace) &&
        (text.startsWith("http://", true) || text.startsWith("https://", true))

    private fun readBoundedUtf8(input: InputStream, maxBytes: Int): String {
        val buffer = ByteArray(8192)
        val out = ByteArrayOutputStream()
        var total = 0
        while (true) {
            val read = input.read(buffer)
            if (read == -1) break
            total += read
            if (total > maxBytes) {
                throw IllegalStateException("Ответ подписки превышает лимит ${maxBytes / (1024 * 1024)} МБ")
            }
            out.write(buffer, 0, read)
        }
        return out.toByteArray().toString(Charsets.UTF_8)
    }

    private fun isValidPeer(peer: String): Boolean {
        if (peer.isBlank() || peer.length > 256 || peer.any { it.isWhitespace() || it.isISOControl() }) return false
        val withPort = if (PeerAddress.hasExplicitPort(peer)) {
            val explicitPort = PeerAddress.port(peer) ?: return false
            if (explicitPort !in 1..65535) return false
            peer
        } else {
            val bare = peer.removeSurrounding("[", "]")
            if (bare.isEmpty()) return false
            val formatted = if (':' in bare) "[$bare]" else bare
            "$formatted:56000"
        }
        return runCatching {
            val uri = URI("udp://$withPort")
            !uri.host.isNullOrBlank() &&
                uri.port in 1..65535 &&
                uri.rawUserInfo == null &&
                uri.rawPath.isNullOrEmpty() &&
                uri.rawQuery == null &&
                uri.rawFragment == null
        }.getOrDefault(false)
    }

    private val mrttURI = Regex("""(?i)(?<![\w./:-])(?:mrttsub|mrtt)://[a-z0-9+/_-]+={0,2}(?=$|[\s"',;\]})<>])""")

    suspend fun fetch(url: String): Result<ParsedRemoteSubscription> = withContext(Dispatchers.IO) {
        try {
            val trimmed = url.trim()
            if (!isRemoteURL(trimmed)) {
                return@withContext Result.failure(IllegalArgumentException("Адрес подписки должен начинаться с http:// или https://"))
            }
            val conn = (URL(trimmed).openConnection() as HttpURLConnection).apply {
                connectTimeout = 20_000
                readTimeout = 20_000
                requestMethod = "GET"
                setRequestProperty("Accept", "application/json, text/plain, */*")
                setRequestProperty("User-Agent", "MRTT-Subscription/1.1")
            }
            val parsed = try {
                val code = conn.responseCode
                if (code !in 200..299) {
                    return@withContext Result.failure(IllegalStateException("HTTP $code"))
                }
                val contentLength = conn.contentLengthLong
                if (contentLength > MAX_RESPONSE_BYTES) {
                    return@withContext Result.failure(
                        IllegalStateException("Ответ подписки превышает лимит ${MAX_RESPONSE_BYTES / (1024 * 1024)} МБ")
                    )
                }
                val body = conn.inputStream.use { readBoundedUtf8(it, MAX_RESPONSE_BYTES) }
                val result = parsePayload(body)
                    ?: return@withContext Result.failure(IllegalArgumentException("В подписке нет совместимых профилей MRTT"))
                val title = conn.getHeaderField("Profile-Title")?.let { header ->
                    if (header.startsWith("base64:", ignoreCase = true)) {
                        runCatching { Base64.getDecoder().decode(header.substring(7)).toString(Charsets.UTF_8) }.getOrNull()
                    } else header
                }?.trim()?.takeIf(String::isNotBlank)?.take(100)
                result.copy(subscriptionName = title ?: result.subscriptionName)
            } finally {
                conn.disconnect()
            }
            Result.success(parsed)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.failure(e)
        }
    }

    fun parsePayload(rawText: String): ParsedRemoteSubscription? {
        val text = rawText.trim().removePrefix("\uFEFF").trim()
        parseDocument(text)?.let { return it }
        val encoded = text.filterNot(Char::isWhitespace)
        val bytes = runCatching { Base64.getDecoder().decode(encoded) }.getOrNull()
            ?: runCatching { Base64.getUrlDecoder().decode(encoded) }.getOrNull()
            ?: return null
        return parseDocument(bytes.toString(Charsets.UTF_8).trim().removePrefix("\uFEFF").trim())
    }

    private fun parseDocument(text: String): ParsedRemoteSubscription? = when {
        text.startsWith("{") -> runCatching {
            val root = JSONObject(text)
            val profiles = listOf("profiles", "servers", "links", "connections", "outbounds").flatMap { key ->
                val array = root.optJSONArray(key) ?: return@flatMap emptyList()
                parseProfileArray(array, allowLegacy = key == "profiles" || key == "servers")
            }
            if (profiles.isEmpty()) null else ParsedRemoteSubscription(
                profiles = profiles,
                subscriptionName = root.optString("subscriptionName", root.optString("groupName")).ifBlank { null },
                description = root.optString("description", root.optString("info")),
                trafficUsedMb = root.optDouble("trafficUsedMb", root.optDouble("trafficMb", 0.0)),
                trafficLimitMb = root.optDouble("trafficLimitMb", root.optDouble("trafficLimit", 0.0)),
                updatedAt = root.optString("updatedAt", root.optString("updated")),
                version = root.optInt("version", 0)
            )
        }.getOrNull() ?: mrttLinks(text)
        text.startsWith("[") -> runCatching {
            val array = JSONArray(text)
            val profiles = parseProfileArray(array, allowLegacy = true)
            if (profiles.isEmpty()) null else ParsedRemoteSubscription(
                profiles = profiles,
                subscriptionName = array.optJSONObject(0)?.optString("groupName")?.ifBlank { null }
            )
        }.getOrNull()
        else -> mrttLinks(text)
    }

    /** MRTT-профили из ссылок в тексте, в том числе в кавычках и списках. */
    internal fun mrttLinks(text: String): ParsedRemoteSubscription? {
        val profiles = mutableListOf<ConnectionProfile>()
        var name: String? = null
        for (match in mrttURI.findAll(text)) {
            val token = match.value
            when {
                token.startsWith(LegacyMrttLink.SUBSCRIPTION_SCHEME, ignoreCase = true) ->
                    LegacyMrttLink.importSubscription(token)?.let { profiles += it.profiles; name = name ?: it.subscriptionName }
                token.startsWith(LegacyMrttLink.SCHEME, ignoreCase = true) ->
                    LegacyMrttLink.importProfile(token)?.let(profiles::add)
            }
        }
        if (profiles.isEmpty()) return null
        return ParsedRemoteSubscription(profiles = profiles, subscriptionName = name ?: profiles.singleOrNull()?.name)
    }

    private fun parseProfileArray(array: JSONArray, allowLegacy: Boolean): List<ConnectionProfile> {
        val list = mutableListOf<ConnectionProfile>()
        for (i in 0 until array.length()) {
            when (val item = array.opt(i)) {
                is String -> mrttLinks(item)?.profiles?.let(list::addAll)
                is JSONObject -> {
                    val link = listOf("link", "uri", "url").firstNotNullOfOrNull { key ->
                        mrttLinks(item.optString(key))
                    }
                    if (link != null) {
                        list.addAll(link.profiles)
                    } else {
                        val protocol = item.optString("protocol").ifBlank { item.optString("type") }
                        if (protocol.equals("mrtt", ignoreCase = true) ||
                            (protocol.isEmpty() && allowLegacy && !item.has("link") && !item.has("uri") && !item.has("url"))) {
                            parseProfileObject(item)?.let(list::add)
                        }
                    }
                }
            }
        }
        return list
    }

    private fun parseProfileObject(jsonObj: JSONObject): ConnectionProfile? {
        val name = jsonObj.optString("name", "Imported").trim().ifBlank { "Imported" }.take(100)
        val peer = jsonObj.optString("peer", "").trim()
        if (!isValidPeer(peer)) return null
        val hashes = jsonObj.optString("hashes", jsonObj.optString("vkHashes", ""))
        val workers = jsonObj.optInt("workers", jsonObj.optInt("workersPerHash", 9)).coerceIn(1, 100)
        val port = jsonObj.optInt("port", jsonObj.optInt("listenPort", 9000)).takeIf { it in 1..65535 } ?: 9000
        val pass = jsonObj.optString("password", jsonObj.optString("pass", ""))
        val rawTraffic = jsonObj.optDouble("trafficMb", jsonObj.optDouble("trafficUsedMb", 0.0))
        val traffic = if (rawTraffic.isNaN() || rawTraffic.isInfinite()) 0.0 else rawTraffic.coerceAtLeast(0.0)
        return ConnectionProfile(
            id = UUID.randomUUID().toString(),
            name = name,
            peer = peer,
            vkHashes = hashes,
            workersPerHash = workers,
            listenPort = port,
            password = pass,
            trafficMb = traffic,
            groupId = "",
            useGlobalHashes = hashes.isBlank(),
            diagKey = jsonObj.optString("diagKey", jsonObj.optString("dk", "")).trim()
        )
    }
}
