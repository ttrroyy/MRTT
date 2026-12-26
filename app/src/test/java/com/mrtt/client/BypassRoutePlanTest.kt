package com.mrtt.client

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class BypassRoutePlanTest {
    private fun ip(value: Long, prefix: Int = 32) = Ipv4Cidr(value, prefix)
    private fun covers(routes: List<Ipv4Cidr>, address: Long) = routes.any { it.contains(ip(address)) }

    /** Разрозненные адреса: дополнение к каждому дробит всё пространство. */
    private val scattered = (1L..3000L).map { ip(it * 1_000_003L) }

    @Test
    fun smallListKeepsTheOldRoutes() {
        val hole = ip(0x01020304)
        val plan = BypassRoutes.planRoutes(listOf(hole), emptyList(), native = true)
        assertTrue(plan.excluded.isEmpty())
        assertFalse(plan.truncated)
        assertFalse(covers(plan.allowed, hole.network))
        assertTrue(covers(plan.allowed, hole.network + 1) && covers(plan.allowed, 0xFFFFFFFFL))
    }

    @Test
    fun largeListGoesToTheSystemWhole() {
        val plan = BypassRoutes.planRoutes(scattered, emptyList(), native = true)
        assertEquals(listOf(Ipv4Cidr.ALL), plan.allowed)
        assertEquals(scattered.toSet(), plan.excluded.toSet())
        assertFalse(plan.truncated)
    }

    @Test
    fun oldAndroidDropsExtraHolesNotTunnelRoutes() {
        val plan = BypassRoutes.planRoutes(scattered, emptyList(), native = false)
        assertTrue(plan.truncated && plan.applied in 1 until scattered.size && plan.allowed.size <= 2000)
        scattered.forEachIndexed { index, hole -> assertEquals(index >= plan.applied, covers(plan.allowed, hole.network)) }
        assertTrue(covers(plan.allowed, 0xFFFFFFFFL))
    }

    @Test
    fun ownRulesComeBeforeGeoAndGeoIsCollapsed() {
        val own = ip(0x01020304)
        val geo = (0L until 5000L).map { ip(0x20000000L + it * 0x10000L * 2, 24) } + ip(0x0A000000, 9) + ip(0x0A800000, 9)
        val plan = BypassRoutes.planRoutes(listOf(own), geo, native = true)
        assertTrue(plan.truncated)
        assertEquals(BypassRoutes.MAX_NATIVE_EXCLUDES, plan.excluded.size)
        assertEquals(listOf(own, ip(0x0A000000, 8)), plan.excluded.take(2))
    }

    @Test
    fun tunnelDnsInsideGeoNetworkStaysInTheTunnel() {
        val dns = ip(0x4D580808)
        val network = ip(0x4D580000, 18)
        assertEquals(listOf(dns), BypassRoutes.planRoutes(emptyList(), listOf(network), true, listOf(dns)).kept)
        // Пользователь сам исключил сеть с этим DNS.
        assertTrue(BypassRoutes.planRoutes(listOf(network), listOf(network), true, listOf(dns)).kept.isEmpty())
    }

    @Test
    fun wholeSpaceExcludedFallsBackToFullTunnel() {
        assertEquals(listOf(Ipv4Cidr.ALL), BypassRoutes.planRoutes(listOf(Ipv4Cidr.ALL), emptyList(), true).allowed)
    }

    @Test
    fun serverListOnlyThroughTheTunnel() {
        val include = listOf(ip(0x01020300, 24), ip(0x01020340, 26), ip(0x05060708))
        val plan = BypassRoutes.planPanelRoutes(include, listOf(ip(0x01020304)), listOf(ip(0x09000000, 8)), native = true)
        for (inside in listOf(0x01020303L, 0x01020305L, 0x010203FFL, 0x05060708L)) assertTrue(covers(plan.allowed, inside))
        for (outside in listOf(0x01020304L, 0x01020400L, 0x05060709L, 0x08080808L)) assertFalse(covers(plan.allowed, outside))
        assertTrue(plan.excluded.isEmpty() && !plan.truncated)
    }

    @Test
    fun serverListKeepsTheTunnelDns() {
        val dns = ip(0x01010101)
        val inside = ip(0x05060708)
        val include = listOf(ip(0x05060700, 24))
        fun kept(explicit: List<Ipv4Cidr>, geo: List<Ipv4Cidr>) =
            BypassRoutes.planPanelRoutes(include, explicit, geo, native = true, protected = listOf(dns, inside)).kept
        assertEquals(listOf(dns), kept(emptyList(), emptyList()))
        assertEquals(listOf(dns), kept(emptyList(), listOf(ip(0x01000000, 8))))
        // Адрес DNS исключён самим списком.
        assertTrue(kept(listOf(ip(0x01010100, 24)), emptyList()).isEmpty())
    }

    @Test
    fun refusalIsAnAnswerButGarbageIsNot() {
        fun reply(id: Int, flags: Int) = ByteArray(12).also {
            it[0] = (id shr 8).toByte(); it[1] = id.toByte(); it[2] = (flags shr 8).toByte(); it[3] = flags.toByte()
        }
        assertEquals(emptySet<Ipv4Cidr>(), AppDnsResolver.parseDnsARecords(reply(7, 0x8183), 12, 7))
        assertEquals(null, AppDnsResolver.parseDnsARecords(reply(8, 0x8180), 12, 7))
        assertEquals(null, AppDnsResolver.parseDnsARecords(reply(7, 0x0100), 12, 7))
        assertEquals(null, AppDnsResolver.parseDnsARecords(ByteArray(5), 5, 7))
    }

    @Test
    fun serverListThatCannotBeUsedMeansFullTunnel() {
        val hole = ip(0x01020304)
        // Список недоступен, целиком исключён или не помещается: исключения при этом остаются.
        for (include in listOf(emptyList(), listOf(hole), scattered)) {
            val plan = BypassRoutes.planPanelRoutes(include, listOf(hole), emptyList(), native = true)
            assertTrue(covers(plan.allowed, 0x08080808L))
            assertFalse(covers(plan.allowed, hole.network))
        }
        assertEquals(listOf(Ipv4Cidr.ALL), BypassRoutes.planPanelRoutes(emptyList(), emptyList(), emptyList(), true).allowed)
    }

    @Test
    fun serverAddressRanges() {
        assertEquals(listOf("192.0.2.1/32", "192.0.2.2/31", "192.0.2.4/31"), BypassRoutes.expandRange("192.0.2.1-192.0.2.5"))
        for (rule in listOf("my-site.example", "geoip:ru", "192.0.2.0/24", "192.0.2.1")) {
            assertEquals(listOf(rule), BypassRoutes.expandRange(rule))
        }
    }

    @Test
    fun everyProblemOfTheListIsReported() {
        val whole = BypassRoutes.BuildResult("0.0.0.0/0", 0, emptyList(), false)
        assertEquals(null, whole.problems())
        val text = whole.copy(unresolved = listOf("a.example", "b.example", "c.example"), pending = 3000).problems().orEmpty()
        assertTrue(text, "a.example, b.example и ещё 1" in text && "3000" in text)
    }

    @Test
    fun everyFailedSiteIsAskedAgain() {
        val hosts = List(2001) { "site$it.example" }
        val attempts = hashMapOf<String, Long>()
        val passes = (1L..4L).map { time ->
            BypassRoutes.lookupOrder(hosts) { attempts[it] ?: 0L }.take(2000).onEach { attempts[it] = time }
        }
        assertEquals(hosts.take(2000), passes[0])
        for (pass in 1..3) {
            assertEquals("pass $pass", (hosts - passes[pass - 1].toSet()).single(), passes[pass].first())
        }
        assertEquals(hosts.toSet(), passes.take(2).flatten().toSet())
        assertEquals(hosts.toSet(), passes.drop(2).flatten().toSet())
    }

    @Test
    fun readyListsAreValidDomains() {
        for (preset in RuDomainLists.presets) {
            assertTrue(preset.domains.isNotEmpty())
            assertEquals(preset.domains, BypassRoutes.parseRules(preset.domains.joinToString("\n")))
        }
    }
}
