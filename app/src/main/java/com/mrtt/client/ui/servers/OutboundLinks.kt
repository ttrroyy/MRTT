// SPDX-License-Identifier: GPL-3.0-only
package com.mrtt.client.ui

import org.json.JSONArray
import org.json.JSONObject
import java.net.URI
import java.net.URLDecoder
import java.util.UUID

internal data class XrayOutboundLink(val kind: String, val name: String, val host: String, val json: JSONObject)

internal fun parseXrayOutbound(link: String): XrayOutboundLink {
    val uri = runCatching { URI(link.trim()) }.getOrNull() ?: error("Некорректная ссылка исходящего")
    val kind = when (uri.scheme?.lowercase()) {
        "vless" -> "vless"
        "hy2", "hysteria2" -> "hy2"
        else -> error("Ожидается ссылка VLESS, Hysteria 2 или MRTT")
    }
    val host = requireNotNull(uri.host?.removeSurrounding("[", "]")) { "В ссылке отсутствует адрес сервера" }
    val port = if (uri.port == -1) 443 else uri.port
    require(port in 1..65535) { "Некорректный порт" }
    val secret = requireNotNull(uri.userInfo?.takeIf { it.isNotBlank() }) { "В ссылке отсутствуют данные доступа" }
    val query = uri.rawQuery.orEmpty().split('&').filter { '=' in it }.associate {
        it.substringBefore('=') to URLDecoder.decode(it.substringAfter('='), "UTF-8")
    }
    val name = uri.fragment?.trim()?.take(64)?.ifBlank { null } ?: if (kind == "vless") "VLESS" else "Hysteria 2"
    val server = JSONObject().put("address", host).put("port", port)
    val stream = JSONObject()
    val tls = JSONObject().put("serverName", query["sni"].orEmpty().ifBlank { host })
    query["alpn"]?.takeIf { it.isNotBlank() }?.let { tls.put("alpn", JSONArray(it.split(','))) }

    val outbound = if (kind == "hy2") {
        require(query["obfs"].isNullOrBlank() && query["mport"].isNullOrBlank()) {
            "Эта сборка поддерживает Hysteria 2 без obfs и смены портов"
        }
        val pin = query["pinSHA256"]?.replace(":", "")?.lowercase()
        if (pin != null) {
            require(pin.matches(Regex("[0-9a-f]{64}"))) { "Некорректный отпечаток сертификата Hysteria 2" }
            tls.put("pinnedPeerCertSha256", pin)
        }
        require(query["insecure"] != "1" || pin != null) { "Для Hysteria 2 укажите доверенный TLS-сертификат или его SHA-256" }
        if (!tls.has("alpn")) tls.put("alpn", JSONArray().put("h3"))
        stream.put("network", "hysteria").put("security", "tls").put("tlsSettings", tls)
            .put("hysteriaSettings", JSONObject().put("version", 2).put("auth", secret))
        JSONObject().put("protocol", "hysteria").put("settings", server.put("version", 2))
    } else {
        require(runCatching { UUID.fromString(secret).toString().equals(secret, true) }.getOrDefault(false)) {
            "Некорректный UUID в ссылке VLESS"
        }
        val network = query["type"].orEmpty().ifBlank { "raw" }.let { if (it == "tcp") "raw" else it }
        stream.put("network", network)
        val transport = when (network) {
            "raw" -> {
                require(query["headerType"].isNullOrBlank() || query["headerType"] == "none") {
                    "Этот вариант заголовка VLESS пока не поддерживается"
                }
                null
            }
            "ws", "httpupgrade", "xhttp" -> JSONObject().put("path", query["path"].orEmpty().ifBlank { "/" })
                .also { config ->
                    query["host"]?.takeIf { it.isNotBlank() }?.let { config.put("host", it) }
                    if (network == "xhttp") query["mode"]?.let { config.put("mode", it) }
                }
            "grpc" -> JSONObject().put("serviceName", query["serviceName"].orEmpty())
                .put("multiMode", query["mode"] == "multi")
            else -> error("Транспорт VLESS $network пока не поддерживается")
        }
        if (transport != null) stream.put("${network}Settings", transport)
        when (val security = query["security"].orEmpty().ifBlank { "none" }) {
            "none" -> stream.put("security", security)
            "tls" -> {
                query["fp"]?.let { tls.put("fingerprint", it) }
                stream.put("security", security).put("tlsSettings", tls)
            }
            "reality" -> stream.put("security", security).put("realitySettings", JSONObject()
                .put("serverName", query["sni"].orEmpty().ifBlank { host })
                .put("fingerprint", query["fp"].orEmpty().ifBlank { "chrome" })
                .put("publicKey", requireNotNull(query["pbk"]?.takeIf { it.isNotBlank() }) { "Нет ключа REALITY" })
                .put("shortId", query["sid"].orEmpty()).put("spiderX", query["spx"].orEmpty()))
            else -> error("Неизвестный режим TLS в ссылке VLESS")
        }
        val user = JSONObject().put("id", secret)
            .put("encryption", query["encryption"].orEmpty().ifBlank { "none" })
            .put("flow", query["flow"].orEmpty())
        val destinations = JSONArray().put(server.put("users", JSONArray().put(user)))
        JSONObject().put("protocol", "vless").put("settings", JSONObject().put("vnext", destinations))
    }
    return XrayOutboundLink(kind, name, host, outbound.put("streamSettings", stream))
}
