package com.mrtt.client

import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class VkAuthBridgeTest {
    @Test
    fun onlyCurrentVkMainFrameCanSendCredentials() {
        val call = "https://vk.com/call/join/test"
        assertTrue(VkAuthBridge.canReceive("https://vk.com", call, true))
        assertTrue(VkAuthBridge.isCallPage(call))
        assertFalse(VkAuthBridge.canReceive("https://vk.com", call, false))
        assertFalse(VkAuthBridge.canReceive("https://m.vk.com", call, true))
        assertFalse(VkAuthBridge.canReceive("https://vk.com", "https://example.test/", true))
        assertFalse(VkAuthBridge.isCallPage("https://vk.com.example.test/call/join/test"))
        assertFalse(VkAuthBridge.isVkPage("http://vk.com/call/join/test"))
    }

    @Test
    fun accessIsTakenFromBothOauthDomains() {
        for (domain in listOf("ru", "com")) {
            val page = "https://oauth.vk.$domain/blank.html"
            assertTrue(VkAuthBridge.isTokenCallback("$page#access_token=tok&expires_in=0"))
            val from = VkCallHashGenerator.authorizeUrl("oauth.vk.$domain").toHttpUrl()
            assertEquals(page, from.queryParameter("redirect_uri"))
            assertEquals("tok", VkCallHashGenerator.extractRedirectToken(from, "$page#access_token=tok&expires_in=0"))
        }
        val base = "https://oauth.vk.ru/authorize".toHttpUrl()
        for (bad in listOf("https://oauth.vk.ru.example.test/blank.html", "http://oauth.vk.ru/blank.html",
            "https://vk.ru/blank.html", "https://oauth.vk.ru/other")) {
            assertFalse(VkAuthBridge.isTokenCallback(bad))
            assertNull(VkCallHashGenerator.extractRedirectToken(base, "$bad#access_token=tok"))
        }
    }

    @Test
    fun comIsTriedOnlyWhenRuGaveNothing() {
        assertTrue(VkAuthBridge.isEmptyRuCallback("https://oauth.vk.ru/blank.html"))
        assertFalse(VkAuthBridge.isEmptyRuCallback("https://oauth.vk.ru/blank.html#access_token=tok"))
        assertFalse(VkAuthBridge.isEmptyRuCallback("https://oauth.vk.ru/blank.html#error=access_denied"))
        assertFalse(VkAuthBridge.isEmptyRuCallback("https://oauth.vk.com/blank.html"))

        assertTrue(VkAuthBridge.isRuAccessFailure("https://oauth.vk.ru/authorize?client_id=1", 401))
        assertTrue(VkAuthBridge.isRuAccessFailure("https://id.vk.ru/auth?app_id=1", 405))
        assertFalse(VkAuthBridge.isRuAccessFailure("https://id.vk.ru/auth?app_id=1", 404))
        assertFalse(VkAuthBridge.isRuAccessFailure("https://oauth.vk.ru/blank.html", 405))
        assertFalse(VkAuthBridge.isRuAccessFailure("https://id.vk.com/auth", 405))
    }
}
