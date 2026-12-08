package com.mrtt.client

import java.net.URI
import java.net.URLDecoder
import java.net.URLEncoder
import java.security.SecureRandom
import java.security.MessageDigest
import java.util.Base64
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

internal object LegacyMrttLink {
    const val SCHEME = "mrtt://"
    const val SUBSCRIPTION_SCHEME = "mrttsub://"
    private val formatKey = SecretKeySpec(
        MessageDigest.getInstance("SHA-256").digest("mrtt-chiper-key".toByteArray(Charsets.UTF_8)),
        "AES",
    )

    fun importProfile(link: String): ConnectionProfile? {
        val text = link.trim()
        if (!text.startsWith(SCHEME, ignoreCase = true) || text.length > 16_384) return null
        return runCatching {
            val decoded = decrypt(text.drop(SCHEME.length))
            val query = decoded.removePrefix("connect?").replace("&amp;", "&")
            val fields = mutableMapOf<String, String>()
            for (field in query.split('&', ';')) {
                val separator = field.indexOf('=')
                require(separator > 0)
                val key = decode(field.substring(0, separator))
                val value = decode(field.substring(separator + 1))
                require(fields.put(key, value) == null)
            }
            val version = fields["v"]
            require(version == "2" || version == "3")
            val host = fields.getValue("host").removeSurrounding("[", "]")
            val port = fields.getValue("peer").toInt()
            val displayHost = if (':' in host) "[$host]" else host
            val address = URI("udp://$displayHost:$port")
            require(address.host != null && address.port in 1..65535 && address.rawUserInfo == null &&
                address.rawPath.isNullOrEmpty() && address.rawQuery == null && address.rawFragment == null)
            val password = fields["password"].orEmpty()
            require(password.length <= 256 &&
                password.none { it.isISOControl() || it == '|' })
            val binding = if (version == "3") {
                require(password.isNotBlank())
                fields.getValue("binding").also { require(ProfileTurnBindings.parse(it).active.peer == "$displayHost:$port") }
            } else null
            ConnectionProfile(
                id = UUID.randomUUID().toString(),
                name = fields["name"]?.takeIf { it.isNotBlank() }?.take(100) ?: "MRTT $host",
                peer = "$displayHost:$port",
                vkHashes = "",
                workersPerHash = fields["workers"]?.toIntOrNull()?.coerceIn(1, 100) ?: 9,
                listenPort = fields["client"]?.toIntOrNull()?.takeIf { it in 1..65535 } ?: 9000,
                password = password,
                diagKey = fields["dk"].orEmpty().take(512),
                serverAccess = fields["sa"].orEmpty().take(2048).takeIf { runCatching { org.json.JSONObject(it) }.isSuccess }.orEmpty(),
                importedBinding = binding,
            )
        }.getOrNull()
    }

    fun shareProfile(name: String, password: String, binding: ProfileTurnBindings): String =
        shareProfile(ConnectionProfile("", name, binding.active.peer, "", binding.active.workers, 9000, password), binding)

    fun shareProfile(profile: ConnectionProfile, binding: ProfileTurnBindings? = null): String {
        require(binding == null || binding.active.peer == profile.peer)
        val address = URI("udp://${profile.peer}")
        val fields = linkedMapOf("v" to if (binding == null) "2" else "3", "name" to profile.name.take(100),
            "host" to requireNotNull(address.host), "peer" to address.port.toString(), "password" to profile.password,
            "client" to profile.listenPort.toString(), "workers" to profile.workersPerHash.toString())
        if (profile.diagKey.isNotBlank()) fields["dk"] = profile.diagKey
        if (profile.serverAccess.isNotBlank()) fields["sa"] = profile.serverAccess
        if (binding != null) fields["binding"] = binding.encode()
        val query = fields.entries.joinToString("&") { (key, value) -> "$key=${URLEncoder.encode(value, "UTF-8")}" }
        return (SCHEME + encrypt("connect?$query")).also { require(importProfile(it) != null) }
    }

    fun shareSubscription(name: String, links: List<Pair<String, String>>): String {
        require(links.size in 1..1000)
        val entries = org.json.JSONArray()
        links.forEach { (label, link) -> entries.put(org.json.JSONObject().put("name", label.take(100)).put("link", link)) }
        return (SUBSCRIPTION_SCHEME + encrypt(org.json.JSONObject().put("v", 1).put("name", name.take(100))
            .put("links", entries).toString())).also { require(it.length <= 512_000) }
    }

    fun importSubscription(link: String): ParsedRemoteSubscription? {
        val text = link.trim()
        if (!text.startsWith(SUBSCRIPTION_SCHEME, ignoreCase = true) || text.length > 512_000) return null
        return runCatching {
            val document = org.json.JSONObject(decrypt(text.drop(SUBSCRIPTION_SCHEME.length)))
            require(document.getInt("v") == 1)
            val entries = document.getJSONArray("links")
            require(entries.length() in 1..1000)
            val profiles = (0 until entries.length()).map { index ->
                val item = entries.getJSONObject(index)
                val profile = requireNotNull(importProfile(item.optString("link")))
                profile.copy(name = item.optString("name").take(100).ifBlank { profile.name })
            }
            require(profiles.isNotEmpty())
            ParsedRemoteSubscription(profiles = profiles, subscriptionName = document.optString("name").take(100))
        }.getOrNull()
    }

    private fun decrypt(payload: String): String {
        val envelope = runCatching { Base64.getUrlDecoder().decode(payload) }
            .getOrElse { Base64.getDecoder().decode(payload) }
        require(envelope.size >= 28)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.DECRYPT_MODE, formatKey, GCMParameterSpec(128, envelope, 0, 12))
        return cipher.doFinal(envelope, 12, envelope.size - 12).toString(Charsets.UTF_8)
    }

    private fun encrypt(payload: String): String {
        val nonce = ByteArray(12).also(SecureRandom()::nextBytes)
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, formatKey, GCMParameterSpec(128, nonce))
        return Base64.getUrlEncoder().withoutPadding().encodeToString(nonce + cipher.doFinal(payload.toByteArray(Charsets.UTF_8)))
    }

    private fun decode(value: String): String = URLDecoder.decode(value, Charsets.UTF_8.name())
}
