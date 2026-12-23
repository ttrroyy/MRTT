package com.mrtt.client

import android.content.Context
import android.util.AtomicFile
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.io.File
import java.io.InputStream
import java.net.URL
import java.nio.ByteBuffer
import java.util.concurrent.TimeUnit

/** Скачанные списки рекламных доменов. На диске лежат готовые хеши, а не исходный текст. */
internal class AdLists(context: Context) {
    class Source(val id: String, val title: String, val url: String)
    class Domains(val blocked: DomainSet, val allowed: DomainSet)

    private val app = context.applicationContext
    private val root = File(app.filesDir, "adlists")
    private val preferences = app.getSharedPreferences("adlists", Context.MODE_PRIVATE)

    private fun file(id: String) = File(root, "$id.bin")

    fun installed(id: String) = file(id).isFile
    fun ruleCount(id: String) = preferences.getInt("count:$id", 0)
    fun updatedAt(id: String) = preferences.getLong("time:$id", 0L)

    fun read(config: DnsRulesConfig): List<Domains> = sources(config).filter { it.id in config.lists && installed(it.id) }
        .mapNotNull { source -> runCatching { decode(file(source.id).readBytes()) }.getOrNull() }

    /** Качает выбранные списки: отсутствующие и старые, с [force] — все. Возвращает названия неудачных. */
    suspend fun update(force: Boolean): List<String> = withContext(Dispatchers.IO) {
        updating.withLock {
            val config = DnsRules.load(app)
            val now = System.currentTimeMillis()
            var changed = false
            val failed = mutableListOf<String>()
            for (source in sources(config)) {
                if (source.id !in config.lists) continue
                if (!force && installed(source.id) && now - updatedAt(source.id) in 0..MAX_AGE_MS) continue
                try {
                    download(source)
                    changed = true
                } catch (e: kotlinx.coroutines.CancellationException) { throw e }
                catch (_: Exception) { failed += source.title }
            }
            if (changed) DnsRules.listsChanged(app)
            failed
        }
    }

    fun remove(id: String) {
        AtomicFile(file(id)).delete()
        preferences.edit().remove("count:$id").remove("time:$id").apply()
    }

    private suspend fun download(source: Source) {
        val connect = TunnelHttpConnection.route(MAX_BYTES)
        var target = URL(source.url)
        repeat(6) {
            require(target.protocol == "https" && target.userInfo == null) { "Нужна ссылка https://" }
            val connection = connect(target).apply {
                instanceFollowRedirects = false
                connectTimeout = 12_000
                readTimeout = 45_000
            }
            try {
                val status = connection.responseCode
                if (status in setOf(301, 302, 303, 307, 308)) {
                    target = URL(target, checkNotNull(connection.getHeaderField("Location")))
                    return@repeat
                }
                check(status == 200) { "HTTP $status" }
                val expected = if (connection.contentEncoding == null) connection.contentLengthLong else -1L
                val limited = LimitedStream(connection.inputStream, MAX_BYTES.toLong())
                val job = currentCoroutineContext()
                val domains = limited.use { parse(it.bufferedReader().lineSequence().onEach { job.ensureActive() }) }
                check(expected < 0 || limited.total == expected) { "Список загрузился не полностью" }
                check(domains.blocked.size > 0) { "В списке нет доменов" }
                root.mkdirs()
                val atomic = AtomicFile(file(source.id))
                val output = atomic.startWrite()
                try {
                    output.write(encode(domains))
                    atomic.finishWrite(output)
                } catch (e: Exception) {
                    atomic.failWrite(output)
                    throw e
                }
                preferences.edit().putInt("count:${source.id}", domains.blocked.size)
                    .putLong("time:${source.id}", System.currentTimeMillis()).apply()
                return
            } finally {
                connection.disconnect()
            }
        }
        error("Слишком много перенаправлений")
    }

    private class LimitedStream(private val source: InputStream, private val limit: Long) : InputStream() {
        var total = 0L
            private set

        private fun count(read: Int) {
            if (read > 0) total += read
            if (total > limit) throw java.io.IOException("Список слишком большой")
        }
        override fun read(): Int = source.read().also { if (it >= 0) count(1) }
        override fun read(b: ByteArray, off: Int, len: Int): Int = source.read(b, off, len).also(::count)
        override fun close() = source.close()
    }

    companion object {
        private const val MAX_BYTES = 24 * 1024 * 1024
        private const val MAX_RULES = 1_000_000
        private val MAX_AGE_MS = TimeUnit.DAYS.toMillis(4)
        private val updating = Mutex()
        private val whitespace = Regex("\\s+")

        val builtIn = listOf(
            Source("adguard", "AdGuard", "https://adguardteam.github.io/HostlistsRegistry/assets/filter_1.txt"),
            Source("hagezi-light", "HaGeZi Light", "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/light.txt"),
            Source("hagezi-pro", "HaGeZi Pro", "https://raw.githubusercontent.com/hagezi/dns-blocklists/main/adblock/pro.txt"),
            Source("1hosts-lite", "1Hosts Lite", "https://adguardteam.github.io/HostlistsRegistry/assets/filter_24.txt"),
        )

        fun sources(config: DnsRulesConfig) = builtIn + config.customLists.map { (id, url) ->
            Source(id, url.substringAfter("://"), url)
        }

        fun isDomain(value: String): Boolean {
            if (value.length !in 3..253 || '.' !in value || value.startsWith('.') || value.endsWith('.') || ".." in value) return false
            if (value.any { it !in 'a'..'z' && it !in '0'..'9' && it != '-' && it != '_' && it != '.' }) return false
            return value.substringAfterLast('.').any { it !in '0'..'9' }
        }

        fun parse(lines: Sequence<String>): Domains {
            val blocked = LongList()
            val allowed = LongList()
            for (line in lines) {
                val (domain, allow) = parseLine(line) ?: continue
                (if (allow) allowed else blocked).add(DomainSet.hash(domain))
                check(blocked.size + allowed.size <= MAX_RULES) { "В списке слишком много правил" }
            }
            return Domains(DomainSet.ofHashes(blocked.toArray()), DomainSet.ofHashes(allowed.toArray()))
        }

        /**
         * Строка списка: ||домен^, @@||домен^, «0.0.0.0 домен» или просто домен.
         * Правила, которые нельзя свести к домену, пропускаются. Второе — исключение ли это.
         */
        fun parseLine(raw: String): Pair<String, Boolean>? {
            val line = raw.trim()
            if (line.isEmpty() || line[0] == '!' || line[0] == '#' || line[0] == '[') return null
            val allow = line.startsWith("@@")
            val rule = if (allow) line.substring(2) else line
            val domain = if (rule.startsWith("||")) {
                val modifiers = rule.substringAfter('$', "")
                if (modifiers.isNotEmpty() && modifiers != "important") return null
                val body = rule.substring(2).substringBefore('$').removeSuffix("|")
                if (!body.endsWith('^')) return null
                body.dropLast(1)
            } else {
                if (allow) return null
                // Комментарий отделён пробелом; «сайт##.ad» — правило для страницы, а не домен.
                val parts = rule.split(whitespace).takeWhile { !it.startsWith('#') }
                when {
                    parts.size == 1 -> parts[0]
                    parts[0] == "0.0.0.0" || parts[0] == "127.0.0.1" || parts[0] == "::" || parts[0] == "::1" -> parts[1]
                    else -> return null
                }
            }.lowercase()
            return if (isDomain(domain) && domain != "localhost.localdomain") domain to allow else null
        }

        fun encode(domains: Domains): ByteArray {
            val buffer = ByteBuffer.allocate(8 + 8 * (domains.blocked.size + domains.allowed.size))
            for (set in listOf(domains.blocked, domains.allowed)) {
                buffer.putInt(set.size)
                for (hash in set.toArray()) buffer.putLong(hash)
            }
            return buffer.array()
        }

        fun decode(data: ByteArray): Domains {
            val buffer = ByteBuffer.wrap(data)
            fun next(): DomainSet {
                val size = buffer.getInt()
                require(size >= 0 && size <= buffer.remaining() / 8)
                return DomainSet.ofHashes(LongArray(size) { buffer.getLong() })
            }
            return Domains(next(), next())
        }

        private class LongList {
            private var values = LongArray(1024)
            var size = 0
                private set

            fun add(value: Long) {
                if (size == values.size) values = values.copyOf(size * 2)
                values[size++] = value
            }
            fun toArray() = values.copyOf(size)
        }
    }
}
