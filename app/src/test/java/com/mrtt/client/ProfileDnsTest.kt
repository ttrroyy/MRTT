package com.mrtt.client

import com.mrtt.client.ui.profileDnsChoice
import com.mrtt.client.ui.profileDnsValue
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** A profile chooses its own VK DNS and MDTT resolvers; empty keeps the settings. */
class ProfileDnsTest {
    @Test
    fun profileGoDnsBecomesTheGoDnsArgument() {
        assertNull(SettingsStore.profileGoDnsArg(""))
        assertEquals("operator", SettingsStore.profileGoDnsArg("operator"))
        assertEquals("custom:9.9.9.9,1.1.1.1", SettingsStore.profileGoDnsArg("custom:9.9.9.9, 1.1.1.1"))
        assertNull(SettingsStore.profileGoDnsArg("custom:not-an-ip"))
        assertNull(SettingsStore.profileGoDnsArg("evil"))
    }

    @Test
    fun profileMdttDnsBecomesResolvers() {
        assertEquals("", SettingsStore.profileMdttResolvers("operator"))
        assertEquals("77.88.8.8,77.88.8.1", SettingsStore.profileMdttResolvers("yandex"))
        assertEquals("8.8.8.8", SettingsStore.profileMdttResolvers("custom:8.8.8.8"))
        assertEquals("1.1.1.1,1.0.0.1", SettingsStore.mdttResolversFor("cloudflare"))
    }

    @Test
    fun editorRoundTrip() {
        assertEquals("custom" to "9.9.9.9", profileDnsChoice("custom:9.9.9.9"))
        assertEquals("yandex" to "", profileDnsChoice("yandex"))
        assertEquals("custom:9.9.9.9", profileDnsValue("custom", " 9.9.9.9 "))
        assertEquals("", profileDnsValue("custom", "nope"))
        assertEquals("", profileDnsValue("", ""))
    }

    @Test
    fun newDefaultsAndCustomResolverTransports() {
        assertEquals("operator", SettingsStore.normalizeGoDnsPreset(null))
        assertEquals("unified", SettingsStore.normalizeObfsMode(null))
        assertEquals("audio", SettingsStore.normalizeObfsMode("audio"))
        val addresses = "udp://9.9.9.9:53,tls://dns.google,https://dns.google/dns-query"
        val profile = profileDnsValue("custom", addresses)
        assertEquals("custom:$addresses", SettingsStore.profileGoDnsArg(profile))
        assertEquals(addresses, SettingsStore.profileMdttResolvers(profile))
        assertEquals("custom" to "https://dns.google/dns-query", profileDnsChoice("doh:https://dns.google/dns-query"))
    }

    @Test
    fun extraPresetsTravelAsAddresses() {
        for ((id, dns) in SettingsStore.EXTRA_DNS) {
            assertEquals(id, SettingsStore.normalizeGoDnsPreset(id))
            assertEquals(dns.arg, profileDnsValue(id, ""))
            assertEquals(id to "", profileDnsChoice(dns.arg))
            assertEquals(dns.arg, SettingsStore.profileGoDnsArg(dns.arg))
            assertEquals(dns.arg, SettingsStore.profileGoDnsArg(id))
            assertEquals(dns.servers.joinToString(","), SettingsStore.mdttResolversFor(id))
            assertEquals(dns.title, SettingsStore.goDnsDisplayFromArg(dns.arg).title)
            assertEquals(dns.isDoh, SettingsStore.isDohGoDnsPreset(id))
        }
    }

    @Test
    fun conversationGoneIsRecognizedInEverySpelling() {
        for (message in listOf("not.found.conversation", "Conversation not found", "conversation_gone"))
            assertEquals(true, isConversationGone("300", message))
        assertEquals(true, isConversationGone("951", "expired"))
        assertEquals(false, isConversationGone("300", "permission denied"))
    }
}
