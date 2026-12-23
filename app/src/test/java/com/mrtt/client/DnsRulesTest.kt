package com.mrtt.client

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.DatagramPacket
import java.net.DatagramSocket
import java.net.InetAddress
import kotlin.concurrent.thread

class DnsRulesTest {
    private val nobody = { emptyList<String>() }

    private fun rules(config: DnsRulesConfig, vararg lines: String): CompiledDnsRules {
        val lists = AdLists.parse(lines.asSequence())
        return CompiledDnsRules(config, lists.blocked, lists.allowed)
    }

    @Test fun listLinesBecomeDomains() {
        assertEquals("ads.example.com" to false, AdLists.parseLine("||Ads.example.com^"))
        assertEquals("ads.example.com" to false, AdLists.parseLine("||ads.example.com^\$important"))
        assertEquals("ok.example.com" to true, AdLists.parseLine("@@||ok.example.com^|"))
        assertEquals("ads.example.com" to false, AdLists.parseLine("0.0.0.0 ads.example.com # comment"))
        assertEquals("ads.example.com" to false, AdLists.parseLine("ads.example.com"))
        for (line in listOf("", "! title", "# c", "[Adblock Plus]", "/ads[0-9]/", "||ads.*.com^", "||ads.example.com",
            "||a.example.com^\$dnstype=AAAA", "127.0.0.1 localhost", "0.0.0.0 0.0.0.0", ".bbelements.com^", "example.com##.ad")) {
            assertNull(line, AdLists.parseLine(line))
        }
    }

    @Test fun subdomainsMatchButNeighboursDoNot() {
        val set = DomainSet.ofDomains(listOf("example.com", "a.b.example.org", "example.com"))
        assertEquals(2, set.size)
        assertEquals("example.com".length, set.match("example.com"))
        assertEquals("example.com".length, set.match("x.y.example.com"))
        assertEquals(0, set.match("notexample.com"))
        assertEquals(0, set.match("b.example.org"))
        assertEquals(0, set.match("com"))
    }

    @Test fun compiledListSurvivesStorage() {
        val lists = AdLists.parse(sequenceOf("||a.example.com^", "||b.example.com^", "@@||ok.a.example.com^"))
        val restored = AdLists.decode(AdLists.encode(lists))
        assertArrayEquals(lists.blocked.toArray(), restored.blocked.toArray())
        assertArrayEquals(lists.allowed.toArray(), restored.allowed.toArray())
    }

    @Test fun ownRulesOutrankListsAndTheExactOneWins() {
        val rules = rules(DnsRulesConfig(adBlock = true, blocked = listOf("ads.good.example.com", "own.example.net"),
            allowed = listOf("good.example.com")), "||example.com^", "@@||fine.example.com^")
        fun blocked(domain: String) = rules.decide(domain, nobody) == DnsDecision.Block
        assertTrue(blocked("x.example.com"))
        assertFalse(blocked("fine.example.com"))
        assertFalse(blocked("a.good.example.com"))
        assertTrue(blocked("ads.good.example.com"))
        assertTrue(blocked("own.example.net"))
        assertFalse(blocked("example.org"))
        assertTrue(blocked("use-application-dns.net"))
        assertEquals(DnsDecision.Pass, rules(DnsRulesConfig(), "||example.com^").decide("example.com", nobody))
    }

    @Test fun blockingDependsOnTheApplication() {
        val only = rules(DnsRulesConfig(adBlock = true, appMode = AdBlockApps.ONLY, apps = setOf("browser")), "||example.com^")
        assertEquals(DnsDecision.Block, only.decide("example.com") { listOf("browser") })
        assertEquals(DnsDecision.Pass, only.decide("example.com") { listOf("game") })
        assertEquals(DnsDecision.Pass, only.decide("example.com", nobody))
        val except = rules(DnsRulesConfig(adBlock = true, appMode = AdBlockApps.EXCEPT, apps = setOf("browser")), "||example.com^")
        assertEquals(DnsDecision.Pass, except.decide("example.com") { listOf("browser") })
        assertEquals(DnsDecision.Block, except.decide("example.com") { listOf("game") })
    }

    @Test fun domainServerOutranksApplicationServer() {
        val rules = rules(DnsRulesConfig(domainDns = mapOf("example.com" to "google", "in.example.com" to "custom:192.0.2.1"),
            appDns = mapOf("game" to "quad9")))
        assertEquals(DnsDecision.Server("google"), rules.decide("www.example.com") { listOf("game") })
        assertEquals(DnsDecision.Server("custom:192.0.2.1"), rules.decide("a.in.example.com", nobody))
        assertEquals(DnsDecision.Server("custom:9.9.9.9,149.112.112.112"), rules.decide("example.org") { listOf("game") })
        assertEquals(DnsDecision.Pass, rules.decide("example.org") { listOf("browser") })
    }

    @Test fun settingsSurviveStorage() {
        val config = DnsRulesConfig(true, setOf("x"), mapOf("x" to "https://example.com/a"), listOf("a.example"), listOf("b.example"),
            AdBlockApps.EXCEPT, setOf("p"), mapOf("d.example" to "google"), mapOf("p" to "yandex"), true, "cloudflare")
        assertEquals(config, DnsRulesConfig.fromJson(config.toJson()))
        assertEquals(DnsRulesConfig(), DnsRulesConfig.fromJson("broken"))
        assertEquals(DnsRulesConfig(), DnsRulesConfig.fromJson(null))
    }

    @Test fun domainInputIsNormalized() {
        assertEquals("example.com", DnsRules.normalizeDomain(" https://Example.com:443/path "))
        assertEquals("example.com", DnsRules.normalizeDomain("*.example.com."))
        assertEquals("xn--e1afmkfd.xn--p1ai", DnsRules.normalizeDomain("пример.рф"))
        assertNull(DnsRules.normalizeDomain("192.0.2.1"))
        assertNull(DnsRules.normalizeDomain("localhost"))
    }

    private fun message(vararg labels: String): ByteArray {
        val name = labels.fold(ByteArray(0)) { all, label -> all + label.length.toByte() + label.toByteArray() }
        return byteArrayOf(1, 2, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0) + name + byteArrayOf(0, 0, 1, 0, 1)
    }

    private fun packet(message: ByteArray): ByteArray {
        val size = 28 + message.size
        val udp = 8 + message.size
        return byteArrayOf(0x45, 0, (size shr 8).toByte(), size.toByte(), 0, 0, 0, 0, 64, 17, 0, 0, 10, 0, 0, 1, 10, 0, 0, 2,
            0x20, 0x10, 0, 53, (udp shr 8).toByte(), udp.toByte(), 0, 0) + message
    }

    private fun answered(query: ByteArray): ByteArray = query.copyOf().also { it[2] = 0x81.toByte(); it[7] = 1 } +
        byteArrayOf(0xc0.toByte(), 12, 0, 1, 0, 1, 0, 0, 1, 44, 0, 4, 192.toByte(), 0, 2, 1)

    @Test fun packetsAreParsedAndAnswered() {
        val question = checkNotNull(DnsPackets.parse(packet(message("Ads", "example", "com"))))
        assertEquals("ads.example.com", question.domain)
        assertEquals("10.0.0.1", question.fromIp)
        assertEquals(0x2010, question.fromPort)
        val reply = DnsPackets.reply(question, DnsPackets.refusal(question, DnsPackets.NXDOMAIN))
        assertArrayEquals(byteArrayOf(10, 0, 0, 2, 10, 0, 0, 1, 0, 53, 0x20, 0x10), reply.copyOfRange(12, 24))
        assertEquals(3, reply[31].toInt() and 15)
        val sum = (0 until 20 step 2).sumOf { ((reply[it].toInt() and 255) shl 8) or (reply[it + 1].toInt() and 255) }
        assertEquals(0xffff, (sum and 0xffff) + (sum shr 16))
        val whole = packet(message("example", "com"))
        for (size in whole.indices) assertNull(DnsPackets.parse(whole.copyOf(size)))
    }

    @Test fun ttlIsCleared() {
        val reply = answered(message("example", "com"))
        for (size in reply.indices) DnsPackets.clearTtl(reply.copyOf(size))
        DnsPackets.clearTtl(reply)
        assertArrayEquals(byteArrayOf(0, 0, 0, 0, 0, 4, 192.toByte(), 0, 2, 1), reply.copyOfRange(reply.size - 10, reply.size))
    }

    @Test fun forwarderSkipsASilentServer() {
        val query = message("example", "com")
        DatagramSocket(0, InetAddress.getByName("127.0.0.1")).use { silent ->
            DatagramSocket(0, InetAddress.getByName("127.0.0.1")).use { server ->
                val worker = thread {
                    val request = DatagramPacket(ByteArray(512), 512)
                    server.receive(request)
                    val reply = answered(request.data.copyOf(request.length))
                    server.send(DatagramPacket(reply, reply.size, request.socketAddress))
                }
                val reply = DnsForwarder.exchange(listOf("127.0.0.1:${silent.localPort}", "udp://127.0.0.1:${server.localPort}"), query)
                assertArrayEquals(answered(query), reply)
                worker.join(5_000)
            }
        }
        assertEquals(listOf("https://dns.google/dns-query"), DnsForwarder.servers("doh-google"))
        assertEquals(listOf("192.0.2.1", "tls://dns.example"), DnsForwarder.servers("custom:192.0.2.1,tls://dns.example"))
    }
}
