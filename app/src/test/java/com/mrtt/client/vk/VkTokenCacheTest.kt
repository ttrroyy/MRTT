package com.mrtt.client

import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

/** The VK token is reused between connections, so the VK window does not open on every connect. */
class VkTokenCacheTest {
    @Test
    fun tokenIsReusedOnlyForTheSameAccountUntilItExpires() {
        assertTrue(VkCallHashGenerator.tokenUsable("42", 2_000, "42", 1_000))
        assertFalse(VkCallHashGenerator.tokenUsable("42", 2_000, "43", 1_000))
        assertFalse(VkCallHashGenerator.tokenUsable("42", 2_000, "42", 2_000))
    }

    @Test
    fun renewedSessionStaysTheSameAccount() {
        val keys = VkCallHashGenerator.AccountKeys()
        assertEquals("a", keys.current("a"))
        keys.rename("a", "b")
        keys.rename("b", "c")
        assertEquals("c", keys.current("a"))
        assertEquals("other", keys.current("other"))
        keys.rename("c", "a")
        for (key in listOf("a", "b", "c")) assertEquals("a", keys.current(key))
    }

    @Test
    fun renewedCookiesAreKeptButTheLoginIsNeverDropped() {
        val url = "https://login.vk.ru/?act=web_token".toHttpUrl()
        val renewed = listOf("remixsid=new; Domain=.vk.ru; Path=/; Max-Age=1000", "p=1; Path=/", "s=; Max-Age=0")
        val refused = listOf("remixsid=DELETED; Domain=.vk.ru; Max-Age=0", "remixsid=; Domain=.vk.ru", "p=1; Domain=example.com")
        assertEquals(renewed, VkCallHashGenerator.renewedCookies(url, renewed + refused))
    }

    // proxy-turn-vk-android's scheme: login.vk.ru/?act=web_token answers {"type":"okay","data":{"access_token":…}}.
    @Test
    fun webTokenIsReadFromDataAccessToken() {
        assertEquals("vk1.a.tok", VkCallHashGenerator.webTokenFrom("""{"type":"okay","data":{"access_token":"vk1.a.tok","expires":1}}"""))
        assertNull(VkCallHashGenerator.webTokenFrom("""{"type":"error","error_info":"no session"}"""))
        assertNull(VkCallHashGenerator.webTokenFrom("""{"data":{"access_token":""}}"""))
        assertNull(VkCallHashGenerator.webTokenFrom("<html>"))
    }

    @Test
    fun accountIdFromVkResponseIsNumeric() {
        assertEquals("123456789", VkCallHashGenerator.accountIdFrom("""{"response":[{"id":123456789}]}"""))
        assertEquals("42", VkCallHashGenerator.accountIdFrom("""{"response":[{"id":"42"}]}"""))
        assertNull(VkCallHashGenerator.accountIdFrom("""{"response":[{"id":"session:fingerprint"}]}"""))
        assertNull(VkCallHashGenerator.accountIdFrom("""{"response":[{"id":0}]}"""))
        assertNull(VkCallHashGenerator.accountIdFrom("""{"error":{"error_code":5}}"""))
    }

    @Test
    fun savedCallsRemainEligibleAfterAnHourForTheSameVkAccount() {
        val hour = 60 * 60 * 1_000L
        val expiry = 6 * hour
        assertTrue(VkCallHashGenerator.callsUsable("42", expiry, "42", hour))
        assertFalse(VkCallHashGenerator.callsUsable("42", expiry, "43", hour))
        assertFalse(VkCallHashGenerator.callsUsable("", expiry, "", hour))
        assertFalse(VkCallHashGenerator.callsUsable("42", expiry, "42", expiry))
    }

    @Test
    fun callSessionDataIsSentOnlyToTrustedHttpsHosts() {
        val fallback = "https://calls.okcdn.ru/fb.do"
        assertEquals("https://api.ok.ru/fb.do", VkApiJoin.okEndpoint("https://api.ok.ru/"))
        assertEquals("https://api.ok.ru/fb.do", VkApiJoin.okEndpoint("https://api.ok.ru:443/fb.do"))
        assertEquals(fallback, VkApiJoin.okEndpoint("https://api.ok.ru.example.org/"))
        assertEquals(fallback, VkApiJoin.okEndpoint("http://api.ok.ru/"))
        assertEquals(fallback, VkApiJoin.okEndpoint("https://api.ok.ru:81/"))
        assertEquals(fallback, VkApiJoin.okEndpoint("https://other.example.org@api.ok.ru/"))
    }
}
