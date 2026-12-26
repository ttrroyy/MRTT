package com.mrtt.client

import android.content.Context
import android.webkit.WebSettings
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.withContext
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import okhttp3.Cookie
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONObject
import org.json.JSONArray
import java.io.IOException
import java.net.URLEncoder
import java.util.concurrent.TimeUnit

class VkTokenRejected(message: String) : IllegalStateException(message)

object VkCallHashGenerator {
    private const val VK_CLIENT_ID = "6287487"
    private const val API_VERSION = "5.199"
    private const val CALLS_CACHE_MS = 6 * 60 * 60 * 1000L

    private val callsMutex = Mutex()

    internal fun callsUsable(savedAccount: String?, savedUntil: Long, account: String, now: Long): Boolean =
        account.isNotEmpty() && savedAccount == account && now < savedUntil

    internal suspend fun connectionCredentials(
        context: Context,
        count: Int,
        onProgress: (String) -> Unit,
    ): Map<String, VkTurnCreds> = withContext(Dispatchers.IO) {
        callsMutex.withLock {
            val total = count.coerceIn(1, SettingsStore.MAX_VK_HASHES)
            val account = VkAuthWebViewManager.callCacheAccount().orEmpty()
            val prefs = context.getSharedPreferences(TOKEN_PREFS, Context.MODE_PRIVATE)
            val secrets = SecureStringStore(context)
            val now = System.currentTimeMillis()
            val cached = if (callsUsable(prefs.getString("calls_account", null), prefs.getLong("calls_until", 0), account, now)) {
                runCatching {
                    val json = JSONArray(secrets.decrypt(prefs.getString("calls", null)).orEmpty())
                    List(json.length().coerceAtMost(SettingsStore.MAX_VK_HASHES)) { json.getString(it) }
                        .filter { it.length >= 16 }.distinct()
                }.getOrDefault(emptyList())
            } else emptyList()

            val credentials = linkedMapOf<String, VkTurnCreds>()
            val remaining = cached.toMutableList()
            val created = mutableListOf<String>()
            fun saveCalls(hashes: Collection<String>) {
                if (account.isEmpty() || hashes.isEmpty()) return
                runCatching {
                    val calls = JSONArray(hashes.distinct().take(SettingsStore.MAX_VK_HASHES))
                    prefs.edit().putString("calls_account", accountKeys.current(account))
                        .putString("calls", secrets.encrypt(calls.toString()))
                        .putLong("calls_until", System.currentTimeMillis() + CALLS_CACHE_MS).apply()
                }
            }

            onProgress("VK: звонки 0/$total")
            val token = if (cached.isEmpty()) null else cachedToken(context, account)
                ?: webSession(context)?.first?.also { saveToken(context, account, it) }
            while (credentials.size < total && remaining.isNotEmpty()) {
                val hash = remaining.removeAt(0)
                val turn = token?.let { VkApiJoin.join(context, hash, it) }
                    ?: VkAuthWebViewManager.tryReuseCall(context, hash)
                if (turn != null) {
                    credentials[hash] = turn
                    onProgress("VK: звонки ${credentials.size}/$total")
                }
            }

            val reused = credentials.size
            if (reused < total) {
                val fresh = generateHashes(context, total - reused) { hash ->
                    created.add(hash)
                    saveCalls(credentials.keys + created + cached)
                    onProgress("VK: звонки ${reused + created.size}/$total")
                }.getOrThrow()
                val freshToken = cachedToken(context, account)
                credentials.putAll(VkAuthWebViewManager.authenticateAll(context, fresh, freshToken) { ready ->
                    onProgress("VK: TURN ${reused + ready}/$total")
                })
            }
            saveCalls(credentials.keys + remaining)
            VkAuthWebViewManager.logAuth("VK: повторно использовано звонков $reused/$total", verbose = true)
            credentials
        }
    }

    suspend fun generateHashes(context: Context, count: Int = 1, onCreated: (String) -> Unit = {}): Result<List<String>> = withContext(Dispatchers.IO) {
        if (!VkAuthWebViewManager.hasVkSessionCookie()) {
            return@withContext Result.failure(IllegalStateException("Сначала войдите в аккаунт VK"))
        }

        // The token is kept between connections: asking VK for it each time opened the VK window on every connect.
        val account = VkAuthWebViewManager.callCacheAccount().orEmpty()
        val cached = cachedToken(context, account)
        var token = cached ?: obtainAccessToken(context)?.also { saveToken(context, account, it) }
            ?: return@withContext Result.failure(
                IllegalStateException("Не удалось получить токен VK. Перелогиньтесь в аккаунт VK.")
            )
        var refreshed = cached == null

        val hashes = mutableListOf<String>()
        val total = count.coerceIn(1, SettingsStore.MAX_VK_HASHES)
        repeat(total) { index ->
            if (index > 0) delay(2_000)
            val joinLink = try {
                startCall(token)
            } catch (error: VkTokenRejected) {
                // A kept token VK no longer accepts: take a fresh one once and repeat this call.
                forgetToken(context)
                if (refreshed) throw error
                refreshed = true
                token = obtainAccessToken(context)?.also { saveToken(context, account, it) }
                    ?: return@withContext Result.failure(
                        IllegalStateException("Не удалось получить токен VK. Перелогиньтесь в аккаунт VK.")
                    )
                try {
                    startCall(token)
                } catch (rejected: VkTokenRejected) {
                    forgetToken(context)
                    throw rejected
                }
            }
                ?: return@withContext Result.failure(
                    IllegalStateException("Не удалось создать звонок VK (${index + 1}/$total)")
                )
            val hash = stripVkUrlStatic(joinLink)
            if (hash.length < 16 || hash in hashes) {
                return@withContext Result.failure(
                    IllegalStateException("VK вернул некорректную ссылку на звонок")
                )
            }
            hashes.add(hash)
            onCreated(hash)
        }
        Result.success(hashes)
    }

    private const val TOKEN_PREFS = "vk_call_token"
    // shortcut: a fixed lifetime instead of VK's expires_in; a rejected token is replaced once above.
    private const val TOKEN_LIFETIME_MS = 12 * 60 * 60 * 1000L

    internal fun tokenUsable(savedAccount: String, savedUntil: Long, account: String, now: Long): Boolean =
        savedAccount == account && now < savedUntil

    /** Without VK's user id an account is known by its session, and VK renews that one: the new key stands for the old. */
    internal class AccountKeys {
        private val renamed = HashMap<String, String>()

        @Synchronized
        fun rename(old: String, new: String) {
            if (old == new) return
            renamed.remove(new) // no cycles
            renamed[old] = new
        }

        @Synchronized
        fun current(account: String): String {
            var key = account
            while (true) key = renamed[key] ?: return key
        }
    }

    private val accountKeys = AccountKeys()

    private fun renameAccount(context: Context, old: String, new: String) {
        accountKeys.rename(old, new)
        val prefs = context.getSharedPreferences(TOKEN_PREFS, Context.MODE_PRIVATE)
        val edit = prefs.edit()
        for (name in listOf("account", "calls_account")) if (prefs.getString(name, null) == old) edit.putString(name, new)
        edit.apply()
    }

    private fun cachedToken(context: Context, account: String): String? {
        val prefs = context.getSharedPreferences(TOKEN_PREFS, Context.MODE_PRIVATE)
        val saved = prefs.getString("token", null)?.takeIf { it.isNotBlank() } ?: return null
        if (!saved.startsWith("v1:")) { // versions up to 2.6 kept it unencrypted
            forgetToken(context)
            return null
        }
        if (!tokenUsable(prefs.getString("account", null).orEmpty(), prefs.getLong("until", 0),
                accountKeys.current(account), System.currentTimeMillis())) return null
        return SecureStringStore(context).decrypt(saved)?.takeIf { it.isNotBlank() }
    }

    private fun saveToken(context: Context, account: String, token: String) {
        val encrypted = runCatching { SecureStringStore(context).encrypt(token) }.getOrNull() ?: return forgetToken(context)
        context.getSharedPreferences(TOKEN_PREFS, Context.MODE_PRIVATE).edit()
            .putString("token", encrypted).putString("account", accountKeys.current(account))
            .putLong("until", System.currentTimeMillis() + TOKEN_LIFETIME_MS).apply()
    }

    fun forgetToken(context: Context) {
        context.getSharedPreferences(TOKEN_PREFS, Context.MODE_PRIVATE).edit()
            .remove("token").remove("account").remove("until").apply()
    }

    // As proxy-turn-vk-android: the web token by cookies without windows, then the OAuth chain, the window last.
    private suspend fun obtainAccessToken(context: Context): String? {
        webSession(context)?.first?.let { return it }
        obtainAccessTokenViaHttp(context)?.let { return it }
        return VkAuthWebViewManager.obtainAccessToken(context).getOrNull()
    }

    private val accountInfoClient by lazy {
        OkHttpClient.Builder().followRedirects(false).callTimeout(5, TimeUnit.SECONDS).build()
    }

    internal suspend fun resolveAccountId(context: Context): String? = withContext(Dispatchers.IO) {
        VkAuthWebViewManager.accountId()?.let { return@withContext it }
        val account = VkAuthWebViewManager.callCacheAccount() ?: return@withContext null
        fun fetchId(token: String): String? {
            val request = Request.Builder()
                .url("https://api.vk.ru/method/users.get?v=$API_VERSION")
                .post(okhttp3.FormBody.Builder().add("access_token", token).build())
                .build()
            return try {
                accountInfoClient.newCall(request).execute().use { response ->
                    if (response.isSuccessful) accountIdFrom(response.body?.string().orEmpty()) else null
                }
            } catch (_: IOException) {
                null
            }
        }
        val id = cachedToken(context, account)?.let(::fetchId)
            ?: webSession(context)?.first?.let(::fetchId)
        if (VkAuthWebViewManager.callCacheAccount() == accountKeys.current(account)) id else VkAuthWebViewManager.accountId()
    }

    internal fun accountIdFrom(body: String): String? =
        runCatching { JSONObject(body) }.getOrNull()?.optJSONArray("response")?.optJSONObject(0)
            ?.optString("id")?.takeIf { id -> id.all { it in '0'..'9' } && (id.toLongOrNull() ?: 0) > 0 }

    /** The token of VK's web version, as vk.com itself gets it: POST login.<domain>/?act=web_token with the session cookies. */
    internal suspend fun webSession(context: Context): Pair<String, String>? = withContext(Dispatchers.IO) {
        val ua = WebSettings.getDefaultUserAgent(context)
        val cm = android.webkit.CookieManager.getInstance()
        val session = VkAuthWebViewManager.buildVkCookieHeader()
        val client = OkHttpClient.Builder()
            .followRedirects(false)
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(8, TimeUnit.SECONDS)
            .build()
        for (domain in listOf("vk.ru", "vk.com")) {
            val cookies = cm.getCookie("https://login.$domain/").orEmpty()
            if (cookies.isBlank() || cookies.length > 16_384 || '\r' in cookies || '\n' in cookies) continue
            val form = okhttp3.FormBody.Builder()
                .add("version", "1")
                .add("app_id", VK_CLIENT_ID)
                .add("access_token", "")
                .build()
            val request = Request.Builder()
                .url("https://login.$domain/?act=web_token")
                .header("Cookie", cookies)
                .header("User-Agent", ua)
                .header("Origin", "https://$domain")
                .header("Referer", "https://$domain/")
                .post(form)
                .build()
            var renewed = emptyList<String>()
            val body = try {
                client.newCall(request).execute().use {
                    renewed = renewedCookies(request.url, it.headers("Set-Cookie"))
                    if (it.isSuccessful) it.body?.string().orEmpty() else ""
                }
            } catch (_: IOException) {
                continue
            }
            val token = webTokenFrom(body)
            if (token != null) {
                keepCookies(context, session, listOf(request.url to renewed))
                val current = cm.getCookie("https://login.$domain/")?.takeIf { it.isNotBlank() && it.length <= 16_384 }
                return@withContext token to (current ?: cookies)
            }
        }
        null
    }

    /** What VK changed in the session by its answer, except for dropping the login itself: a refusal must not unlink the account. */
    internal fun renewedCookies(url: HttpUrl, headers: List<String>, now: Long = System.currentTimeMillis()): List<String> =
        headers.filter { header ->
            val cookie = Cookie.parse(url, header)
            cookie != null && (cookie.name != "remixsid" ||
                cookie.value.isNotBlank() && cookie.value != "DELETED" && cookie.expiresAt > now)
        }

    /** These requests go past the WebView, so its cookies are renewed by hand; [session] tells that the account is still the same. */
    private fun keepCookies(context: Context, session: String, answers: List<Pair<HttpUrl, List<String>>>) {
        if (answers.all { it.second.isEmpty() } || VkAuthWebViewManager.buildVkCookieHeader() != session) return
        val account = VkAuthWebViewManager.callCacheAccount()
        val cm = android.webkit.CookieManager.getInstance()
        for ((url, headers) in answers) headers.forEach { cm.setCookie(url.toString(), it) }
        cm.flush()
        val renewed = VkAuthWebViewManager.callCacheAccount()
        if (account != null && renewed != null) renameAccount(context, account, renewed)
    }

    internal fun webTokenFrom(body: String): String? =
        runCatching { JSONObject(body) }.getOrNull()?.optJSONObject("data")?.optString("access_token")?.takeIf { it.isNotBlank() }

    private data class HttpHop(val token: String? = null, val nextUrl: String? = null)

    private fun obtainAccessTokenViaHttp(context: Context): String? {
        val ruCookies = android.webkit.CookieManager.getInstance().getCookie("https://oauth.vk.ru/").orEmpty()
        val token = try {
            obtainAccessTokenViaHttp(context, "oauth.vk.ru", ruCookies)
        } catch (_: IOException) {
            null // .ru недоступен: остаётся .com
        }
        return token ?: obtainAccessTokenViaHttp(context, "oauth.vk.com", VkAuthWebViewManager.buildVkCookieHeader())
    }

    private fun obtainAccessTokenViaHttp(context: Context, oauthHost: String, cookieHeader: String): String? {
        if (cookieHeader.isBlank()) return null
        val session = VkAuthWebViewManager.buildVkCookieHeader()
        val answers = mutableListOf<Pair<HttpUrl, List<String>>>()

        val client = OkHttpClient.Builder()
            .followRedirects(false)
            .connectTimeout(20, TimeUnit.SECONDS)
            .readTimeout(20, TimeUnit.SECONDS)
            .build()
        val ua = WebSettings.getDefaultUserAgent(context)
        var url = authorizeUrl(oauthHost).toHttpUrl()

        // Без non-local return из use/let/repeat — иначе ART VerifyError на части устройств.
        for (step in 0 until 12) {
            val request = Request.Builder()
                .url(url)
                .header("Cookie", cookieHeader.takeIf { url.host == oauthHost }
                    ?: android.webkit.CookieManager.getInstance().getCookie(url.toString()).orEmpty())
                .header("User-Agent", ua)
                .header("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
                .get()
                .build()

            val hop = client.newCall(request).execute().use { response ->
                answers += request.url to renewedCookies(request.url, response.headers("Set-Cookie"))
                parseAuthorizeResponse(response)
            }

            val token = hop.token
            if (token != null) {
                keepCookies(context, session, answers)
                return token
            }
            val next = hop.nextUrl
            if (next.isNullOrBlank()) return null
            url = url.resolve(next)?.takeIf(::isVkAuthUrl) ?: return null
        }
        return null
    }

    private fun isVkAuthUrl(url: HttpUrl): Boolean =
        url.isHttps && url.port == 443 && url.username.isEmpty() && url.password.isEmpty() &&
            url.host in setOf("oauth.vk.com", "oauth.vk.ru", "login.vk.com", "login.vk.ru", "id.vk.com", "id.vk.ru",
                "vk.com", "vk.ru", "m.vk.com", "m.vk.ru")

    internal fun extractRedirectToken(base: HttpUrl, target: String): String? {
        val url = base.resolve(target) ?: return null
        if (!isVkAuthUrl(url) || !VkAuthBridge.isTokenCallback(url.toString())) return null
        return extractAccessToken(url.toString())
    }

    private fun parseAuthorizeResponse(response: okhttp3.Response): HttpHop {
        val location = response.header("Location").orEmpty()
        val fromLocation = extractRedirectToken(response.request.url, location)
        if (fromLocation != null) return HttpHop(token = fromLocation)

        if (location.isNotBlank()) return HttpHop(nextUrl = location)
        if (!response.isSuccessful) return HttpHop()

        val body = response.body?.string().orEmpty()
        val href = Regex("""location\.href\s*=\s*["']([^"']+)["']""")
            .find(body)?.groupValues?.getOrNull(1)
            .orEmpty()
        val fromHref = extractRedirectToken(response.request.url, href)
        if (fromHref != null) return HttpHop(token = fromHref)

        val grantUrl = Regex("""(https://login\.vk\.(?:ru|com)/\?act=grant_access[^"'\\s<]+)""")
            .find(body)?.groupValues?.getOrNull(1)
            ?.replace("&amp;", "&")
        return HttpHop(nextUrl = grantUrl)
    }

    internal fun authorizeUrl(oauthHost: String): String {
        val redirect = URLEncoder.encode("https://$oauthHost/blank.html", Charsets.UTF_8.name())
        return "https://$oauthHost/authorize" +
            "?client_id=$VK_CLIENT_ID" +
            "&display=mobile" +
            "&redirect_uri=$redirect" +
            "&response_type=token" +
            "&scope=messages" +
            "&state=wdtt" +
            "&v=$API_VERSION"
    }

    internal fun extractAccessToken(url: String): String? {
        if (!url.contains("access_token=")) return null
        val part = when {
            url.contains('#') -> url.substringAfter('#')
            url.contains('?') -> url.substringAfter('?')
            else -> url
        }
        return part.split('&')
            .firstOrNull { it.startsWith("access_token=") }
            ?.substringAfter("access_token=")
            ?.takeIf { it.isNotBlank() }
    }

    private fun startCall(accessToken: String): String? {
        val url = HttpUrl.Builder()
            .scheme("https")
            .host("api.vk.ru")
            .addPathSegments("method/calls.start")
            .addQueryParameter("access_token", accessToken)
            .addQueryParameter("v", API_VERSION)
            .build()

        val client = OkHttpClient.Builder()
            .connectTimeout(20, TimeUnit.SECONDS)
            .readTimeout(20, TimeUnit.SECONDS)
            .build()

        val body = client.newCall(Request.Builder().url(url).get().build()).execute().use { response ->
            response.body?.string().orEmpty()
        }
        if (body.isBlank()) return null
        val json = JSONObject(body)
        if (json.has("error")) {
            val err = json.getJSONObject("error")
            val message = err.optString("error_msg", "VK API error")
            // 5: the token is expired or revoked.
            if (err.optInt("error_code") == 5) throw VkTokenRejected(message)
            throw IllegalStateException(message)
        }
        return json.optJSONObject("response")?.optString("join_link")?.takeIf { it.isNotBlank() }
    }
}
