package com.mrtt.client.ui

import com.mrtt.client.ui.servers.issueBindingCommand
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class IssueBindingCommandTest {
    // A server without VK/MAX accounts has no /etc/mrtt/max-accounts: saving a subscription with no accounts must not fail.
    @Test
    fun emptyUnbindSucceedsWithoutAccountStore() {
        val process = ProcessBuilder("bash", "-c", issueBindingCommand(noAccounts = true)).redirectErrorStream(true).start()
        val out = process.inputStream.bufferedReader().readText().trim()
        assertEquals(0, process.waitFor())
        assertEquals("{}", out)
    }

    @Test
    fun accountsAlwaysGoToTheServer() {
        assertTrue(issueBindingCommand(noAccounts = false).startsWith("/usr/local/bin/mrtt-server "))
    }
}
