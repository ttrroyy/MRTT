package com.mrtt.client

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class TunnelLogTest {
    @Test
    fun portsAreNotVkErrorCodes() {
        assertTrue(TunnelManager.isVkCallGone("VK call is unavailable (error_code=9000)"))
        assertTrue(TunnelManager.isVkCallGone("map[error_code:9000]"))
        assertTrue(TunnelManager.isVkCallGone("error: Call not found"))
        assertFalse(TunnelManager.isVkCallGone("dial udp 127.0.0.1:9000: i/o timeout"))
        assertFalse(TunnelManager.isVkCallGone("read udp 10.0.0.2:59000: connection refused"))
        assertFalse(TunnelManager.isVkCallGone("error_code=90001"))
    }

    @Test
    fun logLimitKeepsErrors() {
        val lines = List(150) { LogEntry("line$it", "line", priority = 50) } +
            List(50) { LogEntry("error$it", "error", priority = 99, isError = true) }
        val kept = TunnelManager.limitLogEntries(lines)
        assertEquals(100, kept.size)
        assertEquals(40, kept.count { it.isError })
        assertEquals(lines.take(10), TunnelManager.limitLogEntries(lines.take(10)))
    }
}
