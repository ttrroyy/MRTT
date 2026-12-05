package com.mrtt.client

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

    // proxy-turn-vk-android's scheme: login.vk.ru/?act=web_token answers {"type":"okay","data":{"access_token":…}}.
    @Test
    fun webTokenIsReadFromDataAccessToken() {
        assertEquals("vk1.a.tok", VkCallHashGenerator.webTokenFrom("""{"type":"okay","data":{"access_token":"vk1.a.tok","expires":1}}"""))
        assertNull(VkCallHashGenerator.webTokenFrom("""{"type":"error","error_info":"no session"}"""))
        assertNull(VkCallHashGenerator.webTokenFrom("""{"data":{"access_token":""}}"""))
        assertNull(VkCallHashGenerator.webTokenFrom("<html>"))
    }
}
