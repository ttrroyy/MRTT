package com.mrtt.client

import org.junit.Assert.assertFalse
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
}
