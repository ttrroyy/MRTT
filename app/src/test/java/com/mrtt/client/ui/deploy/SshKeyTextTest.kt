package com.mrtt.client.ui

import com.mrtt.client.DeployHostKeys
import com.jcraft.jsch.JSch
import com.jcraft.jsch.KeyPair
import java.io.File
import java.nio.file.Files
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Test

class SshKeyTextTest {
    @Test
    fun replacementHostKeyRequiresMatchingFingerprint() {
        val rejected = DeployHostKeys.Confirmation("example.test", "SHA256:new", "SHA256:old")
        rejected.answer(true, "SHA256:other")
        rejected.answer(true, "SHA256:new")
        assertFalse(rejected.await())
        val accepted = DeployHostKeys.Confirmation("example.test", "SHA256:new", "SHA256:old")
        accepted.answer(true, " SHA256:new ")
        assertTrue(accepted.await())
    }

    private fun sshKeygen(dir: File, type: String, format: String?, passphrase: String): String? {
        val file = File(dir, "k-$type-${format ?: "openssh"}-${passphrase.length}")
        val cmd = mutableListOf("ssh-keygen", "-q", "-t", type, "-N", passphrase, "-f", file.path)
        if (format != null) cmd += listOf("-m", format)
        file.delete()
        File(file.path + ".pub").delete()
        // Ввод закрыт: ssh-keygen ничего не должен спрашивать, иначе тест повиснет.
        val ok = runCatching {
            val emptyInput = File(dir, "stdin").apply { writeText("") }
            val process = ProcessBuilder(cmd).redirectErrorStream(true).redirectInput(emptyInput).start()
            process.inputStream.readBytes()
            process.waitFor(30, java.util.concurrent.TimeUnit.SECONDS) && process.exitValue() == 0
        }.getOrDefault(false)
        return if (ok) file.readText() else null
    }

    private fun assertLoads(key: String, passphrase: String) {
        val pair = KeyPair.load(JSch(), normalizePrivateKey(key).toByteArray(), null)
        if (passphrase.isNotEmpty()) pair.decrypt(passphrase)
        assertFalse(pair.isEncrypted)
    }

    @Test
    fun everyKeyTypeLoadsAsPastedWithCrlfOrOnOneLine() {
        val dir = Files.createTempDirectory("keys").toFile()
        try {
            val first = sshKeygen(dir, "ed25519", null, "")
            assumeTrue("ssh-keygen недоступен", first != null)
            val cases = listOf("rsa" to null, "rsa" to "PEM", "rsa" to "PKCS8", "ecdsa" to null, "ecdsa" to "PEM", "ed25519" to null)
            for ((type, format) in cases) for (pass in listOf("", "secret")) {
                val key = checkNotNull(sshKeygen(dir, type, format, pass)) { "$type $format" }
                assertLoads(key, pass)
                assertLoads("  " + key.replace("\n", "\r\n") + "\r\n", pass)
                if (pass.isEmpty()) assertLoads(key.trim().replace("\n", " "), pass)
            }
        } finally {
            dir.deleteRecursively()
        }
    }
}
