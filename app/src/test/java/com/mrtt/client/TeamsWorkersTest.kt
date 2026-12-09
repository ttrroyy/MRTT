package com.mrtt.client

import org.junit.Assert.assertEquals
import org.junit.Test

class TeamsWorkersTest {
    @Test
    fun roundsToWholeGroupsWithinLimits() {
        assertEquals(10, SettingsStore.teamsWorkers(0))
        assertEquals(10, SettingsStore.teamsWorkers(19))
        assertEquals(40, SettingsStore.teamsWorkers(40))
        assertEquals(100, SettingsStore.teamsWorkers(110))
        assertEquals(100, SettingsStore.TEAMS_MAX_WORKERS)
    }
}
