package com.mrtt.client.ui

import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** The raw-mode port is chosen per server, so a busy 56003 can be replaced at deploy. */
class ServerPortsTest {
    @Test
    fun rawPortMayChangeButNotMatchTheMrttPort() {
        assertFalse(serverPortsClash(listOf(22, 56000, 56002, 56003)))
        assertFalse(serverPortsClash(listOf(22, 56000, 56002, 57003)))
        assertTrue(serverPortsClash(listOf(22, 56000, 56002, 56000)))
        assertTrue(serverPortsClash(listOf(22, 56000, 22, 56003)))
    }

    @Test
    fun tcpAndUdpMaySharePortNumbers() {
        assertFalse(serverPortsClash(listOf(22, 56000, 56000, 22)))
        assertFalse(serverPortsClash(listOf(22, 22, 56003, 56003)))
    }
}
