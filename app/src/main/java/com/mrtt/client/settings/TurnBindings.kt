package com.mrtt.client

import android.content.Context
import android.util.Log
import kotlinx.coroutines.CancellationException
import org.json.JSONObject
import org.json.JSONArray
import java.net.InetSocketAddress
import java.net.URI
import java.security.MessageDigest
import java.security.cert.X509Certificate
import java.util.Base64
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import javax.net.ssl.X509TrustManager
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withContext

internal const val BINDING_PORT = 56002

/** Тот же ключ считает сервер (bindingSecret): привязка аккаунта не меняет ссылку конфига. */
internal fun bindingKey(provider: String, password: String): String =
    Base64.getUrlEncoder().withoutPadding().encodeToString(
        MessageDigest.getInstance("SHA-256").digest("mrtt-turn-binding\u0000$provider\u0000$password".toByteArray()))

/**
 * Первое подключение запоминает сертификат API сервера (как SSH-ключ в TOFU),
 * дальше Go-клиент проверяет TLS по этому отпечатку.
 */
@android.annotation.SuppressLint("CustomX509TrustManager", "TrustAllX509TrustManager")
internal suspend fun serverCertificatePin(host: String, port: Int): String = withContext(Dispatchers.IO) {
    val collect = object : X509TrustManager {
        override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) = Unit
        override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) = Unit
        override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
    }
    val tls = SSLContext.getInstance("TLS").apply { init(null, arrayOf(collect), null) }
    (tls.socketFactory.createSocket() as SSLSocket).use { socket ->
        socket.connect(InetSocketAddress(host, port), 8_000)
        socket.soTimeout = 8_000
        socket.startHandshake()
        "sha256/" + Base64.getEncoder().encodeToString(
            MessageDigest.getInstance("SHA-256").digest(socket.session.peerCertificates.first().encoded))
    }
}

internal class TurnBindingConfig private constructor(
    val provider: String,
    val peer: String,
    val endpoint: String,
    val grant: String,
    val workers: Int,
    val pin: String,
    /** DNS-туннель до сервера привязки, когда VPS напрямую недоступен (белые списки). */
    val dnsDomain: String = "",
    val dnsKey: String = "",
) {
    fun workerCount(requested: Int): Int = requested.coerceIn(1, workers)
    val label: String get() = if (provider == "max") "Серверная привязка MAX" else "Серверная привязка VK"

    val hasDnsTunnel: Boolean get() = dnsDomain.isNotEmpty() && dnsKey.isNotEmpty()

    fun withDnsDomain(domain: String) = TurnBindingConfig(provider, peer, endpoint, grant, workers, pin, domain, dnsKey)

    /** [nativeLibraryDir] — где лежит клиент DNS-туннеля (libmdtt.so). */
    fun applyTo(environment: MutableMap<String, String>, nativeLibraryDir: String) {
        environment["MRTT_BINDING_PROVIDER"] = provider
        environment["MRTT_BINDING_URL"] = endpoint
        environment["MRTT_BINDING_GRANT"] = grant
        if (pin.isNotEmpty()) environment["MRTT_BINDING_PIN"] = pin
        if (dnsDomain.isNotEmpty() && dnsKey.isNotEmpty()) {
            environment["MRTT_BINDING_DNS_DOMAIN"] = dnsDomain
            environment["MRTT_BINDING_DNS_KEY"] = dnsKey
            environment["MRTT_DNS_TUNNEL_BIN"] = "$nativeLibraryDir/libmdtt.so"
        }
    }

    fun encode(): String = JSONObject().put("provider", provider).put("peer", peer).put("url", endpoint)
        .put("grant", grant).put("workers", workers).put("pin", pin).put("dns", dnsDomain).put("dk", dnsKey).toString()

    companion object {
        val DNS_DOMAIN = Regex("""([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}""")

        fun parse(text: String): TurnBindingConfig {
            require(text.length <= 4096)
            val json = JSONObject(text)
            val provider = json.getString("provider")
            val peer = json.getString("peer")
            val endpoint = json.getString("url")
            val grant = json.getString("grant")
            val workers = json.optInt("workers", 20)
            val pin = json.optString("pin")
            val dnsDomain = json.optString("dns")
            val dnsKey = json.optString("dk")
            val url = URI(endpoint)
            val target = URI("udp://$peer")
            require(
                provider in listOf("vk", "max") && workers in 1..100 &&
                    target.host != null && target.port in 1..65535 && target.rawUserInfo == null &&
                    target.rawPath.isNullOrEmpty() && target.rawQuery == null && target.rawFragment == null &&
                    url.scheme == "https" && url.host != null && url.rawUserInfo == null &&
                    url.rawPath == "/api/turn-binding" && url.rawQuery == null && url.rawFragment == null &&
                    grant.matches(Regex("[A-Za-z0-9_-]{43}")) &&
                    (pin.isEmpty() || pin.startsWith("sha256/") && Base64.getDecoder().decode(pin.removePrefix("sha256/")).size == 32) &&
                    (dnsDomain.isEmpty() || dnsDomain.length <= 120 && dnsDomain.matches(DNS_DOMAIN) &&
                        dnsKey.matches(Regex("[A-Za-z0-9+/=_-]{16,128}")))
            )
            return TurnBindingConfig(provider, peer, endpoint, grant, workers, pin, dnsDomain, dnsKey)
        }
    }
}

internal data class ProfileTurnBindings(
    val selected: String,
    val grants: List<TurnBindingConfig>,
    val defaultTunnel: Boolean = false,
    val serverSelected: Boolean = true,
) {
    init {
        require(grants.size in 1..2 && grants.map { it.provider }.distinct().size == grants.size)
        require(grants.any { it.provider == selected } && grants.map { it.peer }.distinct().size == 1)
    }

    val active: TurnBindingConfig get() = grants.first { it.provider == selected }

    fun encode(): String = JSONObject().put("selected", selected)
        .put("bindings", JSONArray(grants.map { JSONObject(it.encode()) })).put("default_tunnel", defaultTunnel)
        .put("server_selected", serverSelected).toString()

    companion object {
        fun parse(text: String): ProfileTurnBindings {
            require(text.length <= 8192)
            val json = JSONObject(text)
            val entries = json.optJSONArray("bindings")
            if (entries == null) {
                val single = TurnBindingConfig.parse(text)
                return ProfileTurnBindings(single.provider, listOf(single))
            }
            require(entries.length() in 1..2)
            return ProfileTurnBindings(json.getString("selected"), List(entries.length()) {
                TurnBindingConfig.parse(entries.getJSONObject(it).toString())
            }, json.optBoolean("default_tunnel"), json.optBoolean("server_selected", true))
        }
    }
}

internal class TurnBindings(context: Context) {
    private val app = context.applicationContext
    private val values = context.applicationContext.getSharedPreferences("server_turn_bindings", Context.MODE_PRIVATE)
    private val secrets = SecureStringStore(context)
    private val profiles = ProfilesStore(context)
    private val settings = SettingsStore(context)

    suspend fun providerForProfile(profileId: String, peer: String): String =
        settings.transportProvider(profileId).first() ?: storedOptions(profileId, peer)?.selected ?: "vk"

    suspend fun forProfile(profileId: String, peer: String): TurnBindingConfig? {
        val saved = storedOptions(profileId, peer)
        val provider = settings.transportProvider(profileId).first() ?: saved?.selected ?: "vk"
        if (saved?.serverSelected == true) {
            return checkNotNull(saved.grants.firstOrNull { it.provider == provider }) {
                "В этом профиле нет серверного доступа ${provider.uppercase()}."
            }.also {
                requirePeer(it, peer)
                check(it.hasDnsTunnel) { "Серверная привязка работает через MDTT. Попросите у владельца сервера новую ссылку на конфиг." }
            }
        }
        return if (provider == "max" && PersonalMax(app).group() == null) ownMax(profileId, peer) else null
    }

    fun ownMax(profileId: String, peer: String): TurnBindingConfig? = values.getString("own-max:$profileId", null)?.let {
        val plain = secrets.decrypt(it)
        if (plain == null) {
            Log.w(TAG, "Failed to decrypt own-max binding for profile $profileId")
            return null
        }
        runCatching { TurnBindingConfig.parse(plain) }.getOrNull()?.takeIf { config -> config.peer == peer }
    }

    suspend fun options(profileId: String, peer: String): ProfileTurnBindings? =
        storedOptions(profileId, peer)?.also { requirePeer(it.active, peer) }

    private fun requirePeer(config: TurnBindingConfig, peer: String) {
        check(config.peer == peer) { "У привязки другой адрес или порт подключения." }
    }

    suspend fun storedOptions(profileId: String, peer: String): ProfileTurnBindings? {
        if (profileId.isBlank()) return null
        val encrypted = profiles.encryptedBinding(profileId) ?: values.getString("profile:$profileId", null)
        if (encrypted == null) {
            check(!values.contains(peer)) { "Переимпортируйте прежнюю серверную привязку в этот профиль." }
            return null
        }
        val plain = secrets.decrypt(encrypted)
        if (plain == null) {
            Log.w(TAG, "Failed to decrypt stored binding for profile $profileId")
            return null
        }
        return runCatching { ProfileTurnBindings.parse(plain) }.getOrElse { e ->
            Log.w(TAG, "Failed to parse stored binding for profile $profileId", e)
            null
        }
    }

    suspend fun save(profileId: String, peer: String, text: String, expectedProvider: String): TurnBindingConfig {
        val config = TurnBindingConfig.parse(text)
        require(profileId.isNotBlank() && config.provider == expectedProvider && config.peer == peer)
        val previous = runCatching { options(profileId, peer) }.getOrNull()
        val grants = previous?.grants.orEmpty().filterNot { it.provider == config.provider } + config
        profiles.updateBinding(profileId, secrets.encrypt(ProfileTurnBindings(config.provider, grants, previous?.defaultTunnel == true).encode()))
        values.edit().remove("profile:$profileId").remove(peer).apply()
        return config
    }

    suspend fun select(profileId: String, peer: String, provider: String): Boolean {
        val options = options(profileId, peer) ?: return false
        if (options.grants.none { it.provider == provider }) return false
        profiles.updateBinding(profileId, secrets.encrypt(options.copy(selected = provider, serverSelected = true).encode()))
        return true
    }

    suspend fun selectSource(profileId: String, peer: String, useServer: Boolean): Boolean {
        val stored = runCatching { storedOptions(profileId, peer) }.getOrNull()
        // Серверная привязка всегда берётся по паролю конфига: старые ключи из ссылок заменяются.
        val saved = if (useServer) derivedOptions(profileId, peer) ?: return false else stored ?: return true
        if (useServer) requirePeer(saved.active, peer)
        profiles.updateBinding(profileId, secrets.encrypt(saved.copy(serverSelected = useServer).encode()))
        return true
    }

    /**
     * Сервис по умолчанию из ссылки применяется при импорте и когда сервер его сменил.
     * Первый импорт ссылки с MDTT ещё включает серверную привязку; уже настроенную не трогает.
     */
    suspend fun adoptServerAccess(profileId: String) {
        val profile = profiles.getProfileOnce(profileId) ?: return
        val access = runCatching { JSONObject(profile.serverAccess) }.getOrNull() ?: return
        access.optString("prov").takeIf { it == "vk" || it == "max" }?.let { settings.adoptServerProvider(profileId, it) }
        if (access.optString("dk").isBlank() || profiles.encryptedBinding(profileId) != null) return
        val options = derivedOptions(profileId, profile.peer) ?: return
        profiles.updateBinding(profileId, secrets.encrypt(options.copy(serverSelected = true).encode()))
    }

    /** Новый домен MDTT от сервера: в данных доступа конфига и в сохранённой привязке. */
    suspend fun followDnsDomain(profileId: String, domain: String) {
        require(domain.length <= 120 && domain.matches(TurnBindingConfig.DNS_DOMAIN))
        val profile = profiles.getProfileOnce(profileId) ?: return
        val access = runCatching { JSONObject(profile.serverAccess) }.getOrNull() ?: return
        if (access.optString("dns") == domain || access.optString("dk").isBlank()) return
        profiles.saveProfile(profile.copy(serverAccess = access.put("dns", domain).toString()))
        val encrypted = profiles.encryptedBinding(profileId) ?: return
        val plain = secrets.decrypt(encrypted) ?: run {
            Log.w(TAG, "Failed to decrypt binding in followDnsDomain for profile $profileId")
            return
        }
        val options = ProfileTurnBindings.parse(plain)
        val moved = options.copy(grants = options.grants.map { if (it.hasDnsTunnel) it.withDnsDomain(domain) else it })
        profiles.updateBinding(profileId, secrets.encrypt(moved.encode()))
    }

    /** Серверная привязка из обычной ссылки конфига: ключ выводится из пароля, сервер решает, какой аккаунт выдать. */
    private suspend fun derivedOptions(profileId: String, peer: String): ProfileTurnBindings? {
        val profile = profiles.getProfileOnce(profileId) ?: return null
        val password = profile.password.takeIf(String::isNotBlank) ?: return null
        val host = PeerAddress.host(peer).removeSurrounding("[", "]")
        val address = if (':' in host) "[$host]" else host
        // Ссылка несёт отпечаток сертификата и DNS-туннель: в белых списках VPS напрямую недоступен.
        val access = runCatching { JSONObject(profile.serverAccess) }.getOrNull()
        val apiPort = access?.optInt("bp", BINDING_PORT)?.takeIf { it in 1..65535 } ?: BINDING_PORT
        val pin = access?.optString("pin")?.takeIf { it.startsWith("sha256/") } ?: serverCertificatePin(host, apiPort)
        val dnsDomain = access?.optString("dns").orEmpty()
        val dnsKey = access?.optString("dk").orEmpty()
        val grants = listOf("vk", "max").map { provider ->
            TurnBindingConfig.parse(JSONObject().put("provider", provider).put("peer", peer)
                .put("url", "https://$address:$apiPort/api/turn-binding").put("grant", bindingKey(provider, password))
                .put("workers", if (provider == "max") PersonalMax.MAX_WORKERS else SettingsStore.VK_ACCOUNT_MAX_WORKERS).put("pin", pin)
                .put("dns", dnsDomain).put("dk", dnsKey).toString())
        }
        val provider = settings.transportProvider(profileId).first() ?: "vk"
        return ProfileTurnBindings(provider, grants, serverSelected = false)
    }

    suspend fun remove(profileId: String, peer: String) {
        check(values.edit().remove("profile:$profileId").remove(peer).commit())
        if (profiles.getProfileOnce(profileId) != null) {
            try {
                profiles.updateBinding(profileId, null)
            } catch (e: CancellationException) {
                throw e
            } catch (e: IllegalStateException) {
                Log.w(TAG, "Profile $profileId already deleted when removing binding", e)
            }
        }
    }

    suspend fun hasBinding(profileId: String, peer: String): Boolean =
        profiles.encryptedBinding(profileId) != null || values.contains("profile:$profileId") || values.contains(peer)

    companion object {
        private const val TAG = "TurnBindings"
    }
}
