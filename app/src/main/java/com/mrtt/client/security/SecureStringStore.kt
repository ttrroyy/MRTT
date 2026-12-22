package com.mrtt.client

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import java.security.KeyStore
import javax.crypto.AEADBadTagException
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

class SecureStringStore(context: Context) {
    private val appContext = context.applicationContext

    companion object {
        private const val KEY_ALIAS = "wdtt.settings.secrets"
        private const val ANDROID_KEYSTORE = "AndroidKeyStore"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"
        private const val GCM_TAG_BITS = 128
        private const val VERSION_PREFIX = "v1:"
        private const val DECRYPT_ATTEMPTS = 3
    }

    private val keyStore: KeyStore by lazy {
        KeyStore.getInstance(ANDROID_KEYSTORE).apply { load(null) }
    }

    fun encrypt(value: String): String {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
        val encrypted = cipher.doFinal(value.toByteArray(Charsets.UTF_8))
        return VERSION_PREFIX +
            Base64.encodeToString(cipher.iv, Base64.NO_WRAP) +
            ":" +
            Base64.encodeToString(encrypted, Base64.NO_WRAP)
    }

    fun decrypt(value: String?): String? {
        if (value.isNullOrBlank() || !value.startsWith(VERSION_PREFIX)) return null
        val payload = value.removePrefix(VERSION_PREFIX)
        val parts = payload.split(":", limit = 2)
        if (parts.size != 2) return null

        // Хранилище ключей Android иногда отказывает на мгновение (занято, только
        // что проснулось). Одна попытка выглядела как пропавшая привязка.
        repeat(DECRYPT_ATTEMPTS) { attempt ->
            runCatching {
                val iv = Base64.decode(parts[0], Base64.NO_WRAP)
                val encrypted = Base64.decode(parts[1], Base64.NO_WRAP)
                // Новый ключ здесь не создаём: он не расшифрует ничего, зато заменил
                // бы прежний, и все сохранённые секреты пропали бы насовсем.
                val key = checkNotNull(existingKey())
                val cipher = Cipher.getInstance(TRANSFORMATION)
                cipher.init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(GCM_TAG_BITS, iv))
                cipher.doFinal(encrypted).toString(Charsets.UTF_8)
            }.onSuccess { return it }
                // Данные зашифрованы другим ключом или испорчены: повтор не поможет.
                .onFailure { if (it is AEADBadTagException || it is IllegalArgumentException) return null }
            if (attempt < DECRYPT_ATTEMPTS - 1) Thread.sleep(40)
        }
        return null
    }

    private fun existingKey(): SecretKey? = keyStore.getKey(KEY_ALIAS, null) as? SecretKey

    private fun getOrCreateKey(): SecretKey {
        synchronized(appContext) {
            val existing = existingKey()
            if (existing != null) return existing

            val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, ANDROID_KEYSTORE)
            val spec = KeyGenParameterSpec.Builder(
                KEY_ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(256)
                .setRandomizedEncryptionRequired(true)
                .build()
            generator.init(spec)
            return generator.generateKey()
        }
    }
}
