package com.mrtt.client

import com.sun.net.httpserver.HttpServer
import kotlinx.coroutines.runBlocking
import java.net.InetSocketAddress
import java.security.MessageDigest
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import org.junit.Assert.*
import org.junit.Test

class SubscriptionLinksTest {
    private fun link(query: String): String {
        val key = MessageDigest.getInstance("SHA-256").digest("mrtt-chiper-key".toByteArray())
        val nonce = ByteArray(12) { (it + 3).toByte() }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, nonce))
        return "mrtt://" + Base64.getUrlEncoder().withoutPadding().encodeToString(nonce + cipher.doFinal(query.toByteArray()))
    }

    // Any subscription is accepted: only MRTT links are imported, the rest is skipped.
    @Test
    fun mixedSubscriptionKeepsOnlyMrttProfiles() {
        val mrtt = link("connect?v=2&host=vpn.example&peer=46000&password=example")
        val text = "vless://uuid@1.2.3.4:443?type=tcp#VLESS\r\nhysteria2://pw@5.6.7.8:443#HY2\n$mrtt\n\n"
        for (payload in listOf(text, Base64.getEncoder().encodeToString(text.toByteArray()),
            Base64.getUrlEncoder().withoutPadding().encodeToString(text.toByteArray()),
            """{"profiles":[{"protocol":"qwdtt","peer":"vpn.example:443","password":"foreign"},"wdtt://ignored",{"uri":"$mrtt"}]}""",
            """{"payload":{"uri":"$mrtt"}}""",
            "proxies:\n  - \"vless://ignored\"\n  - \"$mrtt\"\n",
            """["qwdtt://ignored","$mrtt"]""")) {
            val parsed = SubscriptionImport.parsePayload(payload)!!
            assertEquals(1, parsed.profiles.size)
            assertEquals("example", parsed.profiles[0].password)
        }
        assertNull(SubscriptionImport.parsePayload("vless://uuid@1.2.3.4:443#only-foreign"))
    }

    @Test
    fun remoteSubscriptionIsFetchedAndUsesHeaderTitle() = runBlocking {
        val mrtt = link("connect?v=2&host=vpn.example&peer=56800&password=example")
        val body = Base64.getEncoder().encode("vless://skip\n$mrtt".toByteArray())
        val server = HttpServer.create(InetSocketAddress("127.0.0.1", 0), 0)
        server.createContext("/subscription/mrtt") { exchange ->
            exchange.responseHeaders.add("Profile-Title", "base64:" +
                Base64.getEncoder().encodeToString("Подписка панели".toByteArray()))
            exchange.sendResponseHeaders(200, body.size.toLong())
            exchange.responseBody.use { it.write(body) }
        }
        server.start()
        try {
            val url = "http://127.0.0.1:${server.address.port}/subscription/mrtt"
            assertTrue(SubscriptionImport.isRemoteURL(url))
            val parsed = SubscriptionImport.fetch(url).getOrThrow()
            assertEquals("Подписка панели", parsed.subscriptionName)
            assertEquals("vpn.example:56800", parsed.profiles.single().peer)
        } finally {
            server.stop(0)
        }
    }
}
