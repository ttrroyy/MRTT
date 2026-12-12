package com.mrtt.client

import com.mrtt.client.ui.ExitState
import com.mrtt.client.ui.ServerExit
import com.mrtt.client.ui.cascadeCandidates
import com.mrtt.client.ui.cascadeRows
import org.junit.Assert.assertEquals
import org.junit.Test

class CascadeSelectionTest {
    private fun node(ip: String) = ManagedServer(
        ip, ip, ip, "", "", false, "", "", "", "22", "", "", adminCertPin = "pin"
    )

    private val entry = node("192.0.2.1")
    private val a = node("192.0.2.2")
    private val b = node("192.0.2.3")
    private val first = ServerExit("aaaaaaaa", "A", a.ip, 2001)
    private val second = ServerExit("bbbbbbbb", "B", b.ip, 2002)
    private val warp = ServerExit("cccccccc", "WARP", b.ip, 2003, kind = "remote-warp")

    @Test fun allCascadesRemainVisibleWithAnyDefault() {
        val proxy = ServerExit("dddddddd", "Proxy", "example.org", 2004, kind = "vless")
        val routes = listOf(first, second, warp)
        val state = ExitState(exits = routes + proxy)
        for (id in listOf("", first.id, second.id, warp.id)) {
            assertEquals(routes, state.copy(defaultExit = id).cascadeRows())
        }
        assertEquals(routes + proxy, state.copy(defaultExit = proxy.id).cascadeRows())
    }

    @Test fun secondNodeIsAvailableEvenIfItsWarpAlreadyExists() {
        val servers = listOf(entry, a, b, b.copy(id = "duplicate"), node("192.0.2.4").copy(adminCertPin = ""))
        assertEquals(listOf(b), cascadeCandidates(entry, servers, listOf(first, warp)))
        assertEquals(emptyList<ManagedServer>(), cascadeCandidates(entry, servers, listOf(first, second)))
    }
}
