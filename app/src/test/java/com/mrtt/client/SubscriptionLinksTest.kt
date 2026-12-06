package com.mrtt.client

import java.security.MessageDigest
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec
import org.junit.Assert.*
import org.junit.Test

class SubscriptionLinksTest {
    private fun link(query: String): String {
        val key = MessageDigest.getInstance("SHA-256").digest("mrtt-chiper-key".toByteArray())
        val nonce = ByteArray(12) { (it + 3).toByte() }
        val cipher = Cipher.getInstance("AES/GCM/NoPadding")
        cipher.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, nonce))
        return "mrtt://" + Base64.getUrlEncoder().withoutPadding().encodeToString(nonce + cipher.doFinal(query.toByteArray()))
    }

    // Any subscription is accepted: only MRTT links are imported, the rest is skipped.
    @Test
    fun mixedSubscriptionKeepsOnlyMrttProfiles() {
        val mrtt = link("connect?v=2&host=vpn.example&peer=46000&password=example")
        val text = "vless://uuid@1.2.3.4:443?type=tcp#VLESS\r\nhysteria2://pw@5.6.7.8:443#HY2\n$mrtt\n\n"
        val parsed = SubscriptionImport.mrttLinks(text)!!
        assertEquals(1, parsed.profiles.size)
        assertEquals("example", parsed.profiles[0].password)
        assertNull(SubscriptionImport.mrttLinks("vless://uuid@1.2.3.4:443#only-foreign"))
    }
}
