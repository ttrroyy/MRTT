package com.mrtt.client

import android.webkit.WebView
import androidx.webkit.WebViewCompat
import androidx.webkit.WebViewFeature
import org.json.JSONObject
import java.net.URI

internal object VkAuthBridge {
    private const val NAME = "MrttVkAuth"
    private val callHosts = setOf("vk.com", "vk.ru", "m.vk.com", "m.vk.ru")
    private val hosts = callHosts + setOf("id.vk.com", "id.vk.ru", "login.vk.com", "login.vk.ru",
        "oauth.vk.com", "oauth.vk.ru", "connect.vk.com", "connect.vk.ru")
    private val originRules = hosts.mapTo(mutableSetOf()) { "https://$it" }

    private fun httpsUri(url: String?): URI? = runCatching { URI(url.orEmpty()) }.getOrNull()?.takeIf {
        it.scheme.equals("https", ignoreCase = true) && it.host != null && it.rawUserInfo == null &&
            it.port in listOf(-1, 443)
    }

    fun isVkPage(url: String?): Boolean = httpsUri(url)?.host?.lowercase() in hosts

    fun isCallPage(url: String?): Boolean = httpsUri(url)?.let {
        it.host.lowercase() in callHosts && (it.path == "/call" || it.path.startsWith("/call/"))
    } == true

    // VK сам возвращает на blank.html того домена, где запросили доступ.
    fun isTokenCallback(url: String?): Boolean = httpsUri(url)?.let {
        it.host.lowercase() in setOf("oauth.vk.ru", "oauth.vk.com") && it.path == "/blank.html"
    } == true

    /** Ошибка .ru, после которой доступа не будет. blank.html не в счёт: доступ бывает в адресе и при 405. */
    fun isRuAccessFailure(url: String?, status: Int): Boolean = !isTokenCallback(url) && isVkPage(url) &&
        httpsUri(url)?.let {
            it.host.lowercase().endsWith(".vk.ru") &&
                (status == 405 || it.host.equals("oauth.vk.ru", ignoreCase = true) && it.path == "/authorize")
        } == true

    /** Страница .ru открылась без доступа, и это не отказ пользователя: пора пробовать .com. */
    fun isEmptyRuCallback(url: String?): Boolean = isTokenCallback(url) &&
        httpsUri(url)?.host.equals("oauth.vk.ru", ignoreCase = true) &&
        !url.orEmpty().contains("access_token=") && !url.orEmpty().contains("access_denied")

    fun canReceive(source: String, currentUrl: String?, isMainFrame: Boolean): Boolean =
        isMainFrame && isVkPage(source) &&
            httpsUri(source)?.host.equals(httpsUri(currentUrl)?.host, ignoreCase = true)

    fun supported(): Boolean = WebViewFeature.isFeatureSupported(WebViewFeature.WEB_MESSAGE_LISTENER)

    fun attach(view: WebView, receive: (WebView, String, JSONObject) -> Unit) {
        if (!supported()) return
        WebViewCompat.addWebMessageListener(view, NAME, originRules) { webView, message, origin, mainFrame, _ ->
            if (!canReceive(origin.toString(), webView.url, mainFrame)) return@addWebMessageListener
            val data = runCatching { message.data }.getOrNull()?.takeIf { it.length <= 16_384 }
                ?: return@addWebMessageListener
            val json = runCatching { JSONObject(data) }.getOrNull() ?: return@addWebMessageListener
            receive(webView, json.optString("type"), json)
        }
    }

    fun detach(view: WebView) {
        if (supported()) WebViewCompat.removeWebMessageListener(view, NAME)
    }

    fun turnCredentials(obj: JSONObject): VkTurnCreds? {
        val user = obj.optString("username")
        val password = obj.optString("credential")
        if (user.isBlank() || password.isBlank() || user.length > 512 || password.length > 512) return null
        val urls = obj.optJSONArray("urls") ?: return null
        val turn = (0 until urls.length()).asSequence().map { urls.optString(it).trim() }
            .filter(::isTurnAddress).distinct().take(8).toList()
        return turn.takeIf { it.isNotEmpty() }?.let { VkTurnCreds(user, password, it) }
    }

    private fun isTurnAddress(value: String): Boolean {
        val scheme = value.substringBefore(':').lowercase()
        val endpoint = if (scheme == "turn" || scheme == "turns") value.substringAfter(':') else value
        val address = runCatching { URI("turn://$endpoint") }.getOrNull() ?: return false
        return address.host != null && (address.port == -1 || address.port in 1..65535) &&
            address.rawUserInfo == null && address.rawPath.isNullOrEmpty() && address.rawFragment == null &&
            address.rawQuery in listOf(null, "transport=udp", "transport=tcp")
    }
}
