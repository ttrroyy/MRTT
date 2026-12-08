package com.mrtt.client

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.net.HttpURLConnection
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
    val version: Int = 0,
    internal val hasInvalidMrtt: Boolean = false,
)

object SubscriptionImport {
    internal fun isRemoteURL(text: String): Boolean = text.none(Char::isWhitespace) &&
        (text.startsWith("http://", true) || text.startsWith("https://", true))

    private val mrttURI = Regex("""(?i)(?<![\w./:-])(?:mrttsub|mrtt)://[^\s"',;\]})<>]*""")

    private const val MAX_BODY_BYTES = 2 * 1024 * 1024
    private const val MAX_REDIRECTS = 5

    suspend fun fetch(url: String): Result<ParsedRemoteSubscription> =
        fetch(url) { it.openConnection() as HttpURLConnection }

    internal suspend fun fetch(
        url: String,
        openConnection: (URL) -> HttpURLConnection
    ): Result<ParsedRemoteSubscription> = withContext(Dispatchers.IO) {
        try {
            var target = URL(url.trim())
            repeat(MAX_REDIRECTS + 1) { hop ->
                require(target.protocol == "https" && target.host.isNotBlank() && target.userInfo == null) {
                    "Для подписки нужен HTTPS. Обновите адрес подписки у провайдера."
                }
                val conn = openConnection(target).apply {
                    instanceFollowRedirects = false
                    connectTimeout = 20_000
                    readTimeout = 20_000
                    requestMethod = "GET"
                    setRequestProperty("Accept", "application/json, text/plain, */*")
                    setRequestProperty("User-Agent", "MRTT-Subscription/1.1")
                }
                try {
                    val code = conn.responseCode
                    if (code in listOf(301, 302, 303, 307, 308)) {
                        check(hop < MAX_REDIRECTS) { "Слишком много перенаправлений подписки" }
                        val location = checkNotNull(conn.getHeaderField("Location")) {
                            "В перенаправлении подписки нет адреса"
                        }
                        target = URL(target, location)
                    } else {
                        check(code in 200..299) { "HTTP $code" }
                        check(conn.contentLengthLong <= MAX_BODY_BYTES) { "Подписка слишком большая" }
                        val body = conn.inputStream.use { input ->
                            val buffer = ByteArray(8192)
                            val output = java.io.ByteArrayOutputStream()
                            while (true) {
                                val count = input.read(buffer)
                                if (count == -1) break
                                check(output.size() + count <= MAX_BODY_BYTES) { "Подписка слишком большая" }
                                output.write(buffer, 0, count)
                            }
                            output.toString(Charsets.UTF_8.name())
                        }
                        val parsed = requireNotNull(parsePayload(body)) { "В подписке нет совместимых профилей MRTT" }
                        check(!parsed.hasInvalidMrtt) { "В подписке есть повреждённые профили MRTT. Прежние профили сохранены." }
                        val title = conn.getHeaderField("Profile-Title")?.let { header ->
                            if (header.startsWith("base64:", ignoreCase = true)) {
                                runCatching { Base64.getDecoder().decode(header.substring(7)).toString(Charsets.UTF_8) }.getOrNull()
                            } else header
                        }?.trim()?.takeIf(String::isNotBlank)?.take(100)
                        return@withContext Result.success(parsed.copy(subscriptionName = title ?: parsed.subscriptionName))
                    }
                } finally {
                    conn.disconnect()
                }
            }
            error("Не удалось загрузить подписку")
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
            var invalid = false
            val profiles = listOf("profiles", "servers", "links", "connections", "outbounds").flatMap { key ->
                val array = root.optJSONArray(key) ?: return@flatMap emptyList()
                parseProfileArray(array, allowLegacy = key == "profiles" || key == "servers") { invalid = true }
            }
            if (profiles.isEmpty()) null else ParsedRemoteSubscription(
                profiles = profiles,
                subscriptionName = root.optString("subscriptionName", root.optString("groupName")).ifBlank { null },
                description = root.optString("description", root.optString("info")),
                trafficUsedMb = root.optDouble("trafficUsedMb", root.optDouble("trafficMb", 0.0)),
                trafficLimitMb = root.optDouble("trafficLimitMb", root.optDouble("trafficLimit", 0.0)),
                updatedAt = root.optString("updatedAt", root.optString("updated")),
                version = root.optInt("version", 0),
                hasInvalidMrtt = invalid,
            )
        }.getOrNull() ?: mrttLinks(text)
        text.startsWith("[") -> runCatching {
            val array = JSONArray(text)
            var invalid = false
            val profiles = parseProfileArray(array, allowLegacy = true) { invalid = true }
            if (profiles.isEmpty()) null else ParsedRemoteSubscription(
                profiles = profiles,
                subscriptionName = array.optJSONObject(0)?.optString("groupName")?.ifBlank { null },
                hasInvalidMrtt = invalid,
            )
        }.getOrNull()
        else -> mrttLinks(text)
    }

    /** MRTT-профили из ссылок в тексте, в том числе в кавычках и списках. */
    internal fun mrttLinks(text: String, onInvalid: () -> Unit = {}): ParsedRemoteSubscription? {
        val profiles = mutableListOf<ConnectionProfile>()
        var name: String? = null
        var invalid = false
        for (match in mrttURI.findAll(text)) {
            val token = match.value
            when {
                token.startsWith(LegacyMrttLink.SUBSCRIPTION_SCHEME, ignoreCase = true) ->
                    LegacyMrttLink.importSubscription(token)?.let { profiles += it.profiles; name = name ?: it.subscriptionName }
                        ?: run { invalid = true }
                token.startsWith(LegacyMrttLink.SCHEME, ignoreCase = true) ->
                    LegacyMrttLink.importProfile(token)?.let(profiles::add) ?: run { invalid = true }
            }
        }
        if (invalid) onInvalid()
        if (profiles.isEmpty()) return null
        return ParsedRemoteSubscription(profiles = profiles, subscriptionName = name ?: profiles.singleOrNull()?.name,
            hasInvalidMrtt = invalid)
    }

    private fun parseProfileArray(array: JSONArray, allowLegacy: Boolean, onInvalid: () -> Unit): List<ConnectionProfile> {
        val list = mutableListOf<ConnectionProfile>()
        for (i in 0 until array.length()) {
            when (val item = array.opt(i)) {
                is String -> mrttLinks(item, onInvalid)?.profiles?.let(list::addAll)
                is JSONObject -> {
                    val link = listOf("link", "uri", "url").firstNotNullOfOrNull { key ->
                        mrttLinks(item.optString(key), onInvalid)
                    }
                    if (link != null) {
                        val id = item.subscriptionItemId()
                        if (id != null && link.profiles.size == 1) {
                            list.add(link.profiles.single().copy(subscriptionItemId = id))
                        } else {
                            list.addAll(link.profiles)
                        }
                    } else {
                        val protocol = item.optString("protocol").ifBlank { item.optString("type") }
                        val explicit = protocol.equals("mrtt", ignoreCase = true)
                        if (explicit ||
                            (protocol.isEmpty() && allowLegacy && !item.has("link") && !item.has("uri") && !item.has("url"))) {
                            val profile = parseProfileObject(item)
                            if (profile != null && (!explicit || profile.password.isNotBlank())) {
                                list.add(profile)
                            } else if (explicit) onInvalid()
                        }
                    }
                }
            }
        }
        return list
    }

    private fun parseProfileObject(jsonObj: JSONObject): ConnectionProfile? {
        val name = jsonObj.optString("name", "Imported")
        val peer = jsonObj.optString("peer", "")
        if (peer.isBlank()) return null
        val hashes = jsonObj.optString("hashes", jsonObj.optString("vkHashes", ""))
        val workers = jsonObj.optInt("workers", jsonObj.optInt("workersPerHash", 9))
        val port = jsonObj.optInt("port", jsonObj.optInt("listenPort", 9000))
        val pass = jsonObj.optString("password", jsonObj.optString("pass", ""))
        val traffic = jsonObj.optDouble("trafficMb", jsonObj.optDouble("trafficUsedMb", 0.0))
        return ConnectionProfile(
            id = UUID.randomUUID().toString(),
            name = name,
            peer = peer,
            vkHashes = hashes,
            workersPerHash = workers,
            listenPort = port,
            password = pass,
            trafficMb = traffic.coerceAtLeast(0.0),
            groupId = "",
            useGlobalHashes = hashes.isBlank(),
            diagKey = jsonObj.optString("diagKey", jsonObj.optString("dk", "")).trim(),
            goDns = jsonObj.opt("goDns") as? String,
            mdttDns = jsonObj.opt("mdttDns") as? String,
            subscriptionItemId = jsonObj.subscriptionItemId()
        )
    }

    private fun JSONObject.subscriptionItemId(): String? = when (val id = opt("id")) {
        is String -> id.takeIf(String::isNotBlank)
        is Number -> id.toString()
        else -> null
    }
}
