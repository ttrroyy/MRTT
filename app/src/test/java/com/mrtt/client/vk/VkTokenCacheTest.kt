package com.mrtt.client

import org.junit.Assert.assertFalse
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
}
