package com.mrtt.client

import org.junit.Assert.*
import org.junit.Test

class ProfileTurnBindingsTest {
    @Test
    fun vkCreatesOnlyEnoughCallsForSelectedWorkers() {
        assertEquals(1, SettingsStore.vkCallCount(1))
        assertEquals(1, SettingsStore.vkCallCount(10))
        assertEquals(2, SettingsStore.vkCallCount(11))
        assertEquals(9, SettingsStore.vkCallCount(90))
        assertEquals(10, SettingsStore.vkCallCount(100))
        assertEquals(100, SettingsStore.VK_ACCOUNT_MAX_WORKERS)
    }

    @Test
    fun bindingKeyMatchesServerDerivation() {
        // Тот же вектор проверяет server/binding_owner_test.go.
        assertEquals("4zicLEvdPHwTvSca36INz4Hxmu3TobRKMdo8t888fz4", bindingKey("max", "client-password"))
    }

    private fun grant(provider: String): TurnBindingConfig = TurnBindingConfig.parse(
        """{"provider":"$provider","peer":"vpn.example:56000","url":"https://vpn.example/api/turn-binding","grant":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}""",
    )

    @Test
    fun switchingToOwnAccountPreservesBothImportedGrantsAndProvider() {
        val imported = ProfileTurnBindings("max", listOf(grant("vk"), grant("max")), defaultTunnel = true)
        val profile = requireNotNull(LegacyMrttLink.importProfile(LegacyMrttLink.shareProfile("VPN", "password", imported)))
        val options = ProfileTurnBindings.parse(requireNotNull(profile.importedBinding))
        assertTrue(options.serverSelected)
        val own = ProfileTurnBindings.parse(options.copy(serverSelected = false).encode())
        assertFalse(own.serverSelected)
        assertEquals("max", own.selected)
        assertEquals(listOf("vk", "max"), own.grants.map { it.provider })
        assertTrue(own.defaultTunnel)
        val server = ProfileTurnBindings.parse(own.copy(serverSelected = true).encode())
        assertTrue(server.serverSelected)
        assertEquals(options.active.grant, server.active.grant)
    }

    @Test
    fun oldBindingDefaultsToServerAccount() {
        assertTrue(ProfileTurnBindings.parse(grant("vk").encode()).serverSelected)
    }

    @Test
    fun refreshedAccessUpdatesDerivedGrantAndPreservesManualGrant() {
        val oldPin = "sha256/AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
        val newPin = "sha256/BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA="
        val before = ConnectionProfile("id", "VPN", "vpn.example:56000", "", 1, 9000, "client-password",
            serverAccess = """{"bp":8443,"pin":"$oldPin","dns":"old.example","dk":"old-secret-123456"}""")
        val derived = TurnBindingConfig.parse(
            """{"provider":"max","peer":"vpn.example:56000","url":"https://vpn.example:8443/api/turn-binding",
                "grant":"${bindingKey("max", before.password)}","pin":"$oldPin","dns":"old.example","dk":"old-secret-123456"}""",
        )
        val legacy = ProfileTurnBindings("vk", listOf(grant("vk"), derived), serverSelected = false, derivedProviders = null)
        val updated = before.copy(
            serverAccess = """{"bp":9443,"pin":"$newPin","dns":"new.example","dk":"new-secret-123456"}""",
        )
        val result = ProfileTurnBindings.parse(legacy.encode()).withUpdatedServerAccess(before, updated)
        assertEquals(setOf("max"), result.derivedProviders)
        assertEquals(legacy.active.encode(), result.active.encode())
        assertFalse(result.serverSelected)
        val refreshed = result.grants.last()
        assertEquals(newPin, refreshed.pin)
        assertEquals("new.example", refreshed.dnsDomain)
        assertEquals("new-secret-123456", refreshed.dnsKey)
        assertEquals("https://vpn.example:9443/api/turn-binding", refreshed.endpoint)
        assertEquals(derived.grant, refreshed.grant)
        val explicit = legacy.copy(derivedProviders = emptySet())
        assertSame(explicit, explicit.withUpdatedServerAccess(before, updated))
    }

    @Test
    fun serverGrantKeepsLegacyWorkerFieldButUsesClientWorkerCount() {
        val max = grant("max")
        val saved = TurnBindingConfig.parse(max.encode())
        assertEquals(20, saved.workers)
        assertEquals(7, saved.workerCount(7))
        assertEquals(100, saved.workerCount(100))
        assertEquals(100, grant("vk").workerCount(101))
        assertEquals(1, grant("vk").workerCount(0))
    }
}
