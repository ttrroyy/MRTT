package com.mrtt.client

import android.content.Context
import android.util.Log
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Deferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.async
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.withTimeoutOrNull
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import java.io.File
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

/**
 * Правила обхода VPN: IP / CIDR / wildcard IP / домены.
 * На выходе — AllowedIPs = 0.0.0.0/0 минус исключённые префиксы.
 *
 * Примеры строк:
 *   1.2.3.4
 *   10.0.0.0/8
 *   111.222.*.*
 *   ozon.ru
 *   *.ozon.ru   (резолвит ozon.ru и www.ozon.ru)
 *
 * Домены резолвятся несколькими DNS (настройка + CF/Google), иначе браузер
 * может получить другие A-записи и сайт всё равно пойдёт через VPN.
 */
object BypassRoutes {
    private const val TAG = "BypassRoutes"
    /** Макс. число правил (доменов/IP/CIDR) в списке обхода. */
    const val MAX_RULES = 100_000
    /** Макс. число IP/сетей-дыр после DNS (несколько A на домен). */
    private const val MAX_EXCLUDE_PREFIXES = 400
    /** Лимит префиксов AllowedIPs после вычитания. Больше → Binder/TransactionTooLarge. */
    private const val MAX_ALLOWED_PREFIXES = 2000
    /**
     * Android 13+: сколько сетей передаём через excludeRoute. Число наше, с запасом до предела
     * Binder (около 1 МБ на вызов); при отказе RawTunVpnService уменьшает его вдвое.
     */
    internal const val MAX_NATIVE_EXCLUDES = 4096
    /** Записей одной категории GeoIP/GeoSite. */
    private const val MAX_GEO_ENTRIES = 65_536
    private const val MAX_PARALLEL_DNS = 24
    /** Новых доменов за одно построение: больше адресов в маршруты всё равно не поместится. */
    private const val MAX_LOOKUPS_PER_BUILD = 2000
    /** Сколько подключение ждёт DNS; остальные домены дорезолвятся в фоне к следующему разу. */
    const val CONNECT_DNS_WAIT_MS = 6_000L
    const val EDIT_DNS_WAIT_MS = 30_000L

    private val resolveCache = ConcurrentHashMap<String, Pair<Long, Set<Ipv4Cidr>>>()
    private const val RESOLVE_TTL_MS = 15 * 60 * 1000L
    private const val DISK_CACHE = "bypass-dns.tsv"
    private const val DISK_TTL_MS = 7 * 24 * 60 * 60 * 1000L
    private val lookups = ConcurrentHashMap<String, Deferred<Set<Ipv4Cidr>>>()
    @OptIn(ExperimentalCoroutinesApi::class)
    private val lookupScope = CoroutineScope(SupervisorJob() + Dispatchers.IO.limitedParallelism(MAX_PARALLEL_DNS))
    /** Когда у домена в последний раз не нашлось адреса. */
    private val failedAt = ConcurrentHashMap<String, Long>()
    private val diskLock = Any()
    private var diskLoaded = false

    data class BuildResult(
        val allowedIps: String,
        val excludeCount: Int,
        val unresolved: List<String>,
        val truncated: Boolean,
        /** Краткие строки «host → ip, ip» для подсказки в UI. */
        val resolvedPreview: List<String> = emptyList(),
        val geoErrors: List<String> = emptyList(),
        /** Не пусто — маршрут 0.0.0.0/0 с исключениями через excludeRoute (Android 13+). */
        val excluded: List<Ipv4Cidr> = emptyList(),
        /** Адреса, которые остаются в туннеле, хотя попали в сеть из GeoIP (DNS туннеля). */
        val kept: List<Ipv4Cidr> = emptyList(),
        /** Доменов, чьи адреса ещё определяются. */
        val pending: Int = 0,
    ) {
        /** Что из списка не применилось; null — применилось всё. */
        fun problems(): String? = buildList {
            addAll(geoErrors.take(2))
            if (unresolved.isNotEmpty()) add("Не резолвится: ${unresolved.take(2).joinToString()}" +
                if (unresolved.size > 2) " и ещё ${unresolved.size - 2}" else "")
            if (truncated) add("Список урезан — слишком много адресов")
            if (pending > 0) add("Ещё не определены адреса: $pending. Они добавятся при следующих подключениях, " +
                "до $MAX_LOOKUPS_PER_BUILD доменов за раз")
        }.joinToString("\n").ifEmpty { null }
    }

    internal data class RoutePlan(
        val allowed: List<Ipv4Cidr>,
        val excluded: List<Ipv4Cidr>,
        val kept: List<Ipv4Cidr>,
        val applied: Int,
        val truncated: Boolean,
    )

    /**
     * Маршруты без [explicit] (правила пользователя, идут первыми) и [geo] (категории GeoIP).
     * Пока дополнение помещается в [MAX_ALLOWED_PREFIXES], работает как раньше; иначе на
     * Android 13+ ([native]) исключения передаются системе, а ниже список урезается.
     */
    internal fun planRoutes(
        explicit: Collection<Ipv4Cidr>, geo: Collection<Ipv4Cidr>, native: Boolean, protected: Collection<Ipv4Cidr> = emptyList(),
    ): RoutePlan {
        val own = explicit.map { it.networkCidr() }.distinct()
        // Крупные сети вперёд: если не поместится всё, потеряется меньше адресов.
        val wide = collapse(geo).sortedWith(compareBy<Ipv4Cidr> { it.prefixLen }.thenBy { it.network })
        val holes = (own + wide).distinct()
        val kept = protected.filter { ip -> own.none { it.contains(ip) } && wide.any { it.contains(ip) } }.distinct()
        val whole = complementCidrs(holes)
        if (whole.isEmpty()) return RoutePlan(listOf(Ipv4Cidr.ALL), emptyList(), emptyList(), 0, true)
        if (whole.size <= MAX_ALLOWED_PREFIXES) return RoutePlan(whole, emptyList(), kept, holes.size, false)
        if (native) {
            val all = collapse(holes)
            if (all.size <= MAX_NATIVE_EXCLUDES) return RoutePlan(listOf(Ipv4Cidr.ALL), all, kept, holes.size, false)
            return RoutePlan(listOf(Ipv4Cidr.ALL), holes.take(MAX_NATIVE_EXCLUDES), kept, MAX_NATIVE_EXCLUDES, true)
        }
        var lo = 0
        var hi = holes.size
        var best = listOf(Ipv4Cidr.ALL)
        var applied = 0
        while (lo <= hi) {
            val mid = (lo + hi) / 2
            val candidate = complementCidrs(holes.take(mid))
            if (candidate.size <= MAX_ALLOWED_PREFIXES) {
                best = candidate
                applied = mid
                lo = mid + 1
            } else {
                hi = mid - 1
            }
        }
        return RoutePlan(best, emptyList(), kept, applied, true)
    }

    fun parseRules(raw: String): List<String> {
        return raw.lineSequence()
            .map { it.substringBefore('#').trim() }
            .map { normalizeRuleInput(it) }
            .filter { it.isNotEmpty() }
            .distinct()
            .toList()
    }

    /** Обрезает список до [MAX_RULES] (сохранение / импорт). */
    fun limitRules(rules: List<String>): List<String> = rules.take(MAX_RULES)

    /** https://whoer.net/ru → whoer.net */
    fun normalizeRuleInput(raw: String): String {
        var s = raw.trim()
        if (s.isEmpty()) return s
        if (s.startsWith("http://", ignoreCase = true) || s.startsWith("https://", ignoreCase = true)) {
            s = runCatching {
                android.net.Uri.parse(s).host?.trim().orEmpty()
            }.getOrDefault("")
            if (s.isEmpty()) return raw.trim()
        } else if ('/' in s && parseCidr(s) == null) {
            s = s.substringBefore('/').trim()
        }
        return s.trim().trimEnd('.')
    }

    fun buildAllowedIps(
        rawRules: String, context: Context, waitMs: Long = CONNECT_DNS_WAIT_MS, protectedIps: List<String> = emptyList(),
    ): BuildResult = runBlocking(Dispatchers.IO) {
        val rules = limitRules(parseRules(rawRules))
        if (rules.isEmpty()) return@runBlocking BuildResult("0.0.0.0/0", 0, emptyList(), false)
        val app = context.applicationContext
        val goDnsArg = SettingsStore(app).resolveGoDnsArg()
        loadDiskCache(app)

        val explicit = linkedSetOf<Ipv4Cidr>()
        val geo = ArrayList<Ipv4Cidr>()
        val unresolved = mutableListOf<String>()
        val geoErrors = mutableListOf<String>()
        val domains = LinkedHashMap<String, List<String>>()
        val databases = GeoDatabases(app)
        for (rule in rules) {
            val kind = GeoDatabases.kindOf(rule)
            if (kind != null) {
                try {
                    val entries = databases.entries(rule, MAX_GEO_ENTRIES, truncate = true)
                    if (kind == GeoKind.IP) entries.mapNotNullTo(geo) { entry -> parseCidr(entry)?.takeIf { it.prefixLen > 0 } }
                    else domains[rule] = entries.flatMap { domainLookupHosts(it).orEmpty() }
                } catch (e: CancellationException) {
                    throw e
                } catch (e: Exception) {
                    geoErrors += "$rule — " + (e.message ?: "Ошибка чтения геобазы")
                }
                continue
            }
            val address = parseRule(rule)
            if (address != null) explicit += address
            else domainLookupHosts(rule)?.let { domains[rule] = it } ?: unresolved.add(rule)
        }

        // Сначала домены, вписанные руками, потом категории GeoSite.
        val ordered = domains.entries.sortedBy { GeoDatabases.kindOf(it.key) != null }
        val hosts = ordered.flatMapTo(linkedSetOf<String>()) { it.value }
        val pending = resolveMany(app, goDnsArg, hosts, waitMs)
        val resolvedPreview = mutableListOf<String>()
        for ((rule, names) in ordered) {
            val found = names.flatMapTo(linkedSetOf<Ipv4Cidr>()) { resolveCache["$goDnsArg|$it"]?.second.orEmpty() }
            explicit += found
            if (found.isEmpty()) {
                if (names.none { it in pending }) unresolved += rule
            } else if (resolvedPreview.size < 4) {
                resolvedPreview += "$rule → ${found.take(4).joinToString()}"
            }
        }

        val native = android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.TIRAMISU
        val plan = planRoutes(explicit, geo, native, protectedIps.mapNotNull(::parseCidr))
        Log.d(TAG, "bypass explicit=${explicit.size} geo=${geo.size} applied=${plan.applied} allowed=${plan.allowed.size} " +
            "excluded=${plan.excluded.size} unresolved=${unresolved.size} pending=${pending.size} truncated=${plan.truncated}")
        BuildResult(
            allowedIps = plan.allowed.joinToString(", "),
            excludeCount = plan.applied,
            unresolved = unresolved,
            truncated = plan.truncated,
            resolvedPreview = resolvedPreview,
            geoErrors = geoErrors,
            excluded = plan.excluded,
            kept = plan.kept,
            pending = pending.size,
        )
    }

    /**
     * Обновляет кэш адресов [hosts], ожидая не дольше [waitMs]. Возвращает домены без адресов,
     * чей ответ ещё не пришёл: запрос продолжается в фоне и попадёт в кэш.
     */
    private suspend fun resolveMany(app: Context, goDnsArg: String, hosts: Set<String>, waitMs: Long): Set<String> {
        val now = System.currentTimeMillis()
        // Неудачи доменов из прежнего списка больше не нужны.
        failedAt.keys.retainAll(hosts.mapTo(hashSetOf<String>()) { "$goDnsArg|$it" })
        val stale = lookupOrder(hosts.filter { host ->
            resolveCache["$goDnsArg|$host"]?.let { now - it.first < RESOLVE_TTL_MS } != true
        }) { host -> "$goDnsArg|$host".let { key -> failedAt[key] ?: resolveCache[key]?.first ?: 0L } }
        val jobs = stale.take(MAX_LOOKUPS_PER_BUILD).associateWith { host ->
            val key = "$goDnsArg|$host"
            lookups.computeIfAbsent(key) {
                lookupScope.async {
                    try {
                        resolveHosts(goDnsArg, listOf(host)).also {
                            if (it.isEmpty()) failedAt.put(key, System.currentTimeMillis()) else failedAt.remove(key)
                        }
                    } finally { lookups.remove(key) }
                }
            }
        }
        withTimeoutOrNull(waitMs) { jobs.values.joinAll() }
        if (jobs.isNotEmpty()) lookupScope.launch {
            jobs.values.joinAll()
            saveDiskCache(app)
        }
        val skipped = stale.drop(MAX_LOOKUPS_PER_BUILD)
        return (jobs.filterValues { !it.isCompleted }.keys + skipped)
            .filterTo(hashSetOf<String>()) { "$goDnsArg|$it".let { key -> resolveCache[key] == null && failedAt[key] == null } }
    }

    /**
     * Очередь запросов DNS: сначала домены, о которых ещё не спрашивали, затем те, кого спрашивали
     * раньше других. Так за несколько построений очередь доходит до каждого. Время берётся один
     * раз: фоновые запросы меняют его прямо во время сортировки.
     */
    internal fun lookupOrder(hosts: List<String>, lastAttempt: (String) -> Long): List<String> =
        hosts.map { it to lastAttempt(it) }.sortedBy { it.second }.map { it.first }

    private fun loadDiskCache(app: Context) = synchronized(diskLock) {
        if (diskLoaded) return@synchronized
        diskLoaded = true
        runCatching {
            val file = File(app.cacheDir, DISK_CACHE)
            if (!file.isFile) return@runCatching
            val now = System.currentTimeMillis()
            file.forEachLine { line ->
                val (key, time, addresses) = line.split('\t').takeIf { it.size == 3 } ?: return@forEachLine
                val at = time.toLongOrNull()?.takeIf { now - it in 0..DISK_TTL_MS } ?: return@forEachLine
                val cidrs = addresses.split(',').mapNotNullTo(linkedSetOf<Ipv4Cidr>()) { parseCidr(it) }
                if (cidrs.isNotEmpty()) resolveCache.putIfAbsent(key, at to cidrs)
            }
        }.onFailure { Log.w(TAG, "bypass DNS cache not read: ${it.message}") }
        Unit
    }

    private fun saveDiskCache(app: Context) = synchronized(diskLock) {
        runCatching {
            val oldest = System.currentTimeMillis() - DISK_TTL_MS
            resolveCache.entries.removeAll { it.value.first <= oldest }
            val text = resolveCache.entries.filter { '\t' !in it.key && '\n' !in it.key }
                .joinToString("\n") { (key, value) -> "$key\t${value.first}\t${value.second.joinToString(",")}" }
            val temp = File(app.cacheDir, "$DISK_CACHE.tmp")
            temp.writeText(text)
            check(temp.renameTo(File(app.cacheDir, DISK_CACHE)))
        }.onFailure { Log.w(TAG, "bypass DNS cache not saved: ${it.message}") }
        Unit
    }

    internal suspend fun panelAllowedIps(routing: org.json.JSONObject, context: Context): String? =
        kotlinx.coroutines.withContext(Dispatchers.IO) {
            fun values(key: String): List<String> {
                val items = routing.optJSONArray(key) ?: return emptyList()
                return (0 until items.length()).map(items::getString)
            }
            val databases = GeoDatabases(context)
            val domains = values("domains").flatMap { rule ->
                if (GeoDatabases.kindOf(rule) == GeoKind.SITE) databases.entries(rule, 64) else listOf(rule)
            }
            val ips = values("ips").flatMap { rule ->
                if (GeoDatabases.kindOf(rule) == GeoKind.IP) databases.entries(rule, MAX_EXCLUDE_PREFIXES) else listOf(rule)
            }
            if (domains.isEmpty() && ips.isEmpty()) return@withContext null
            val dns = SettingsStore(context).resolveGoDnsArg()
            val domainCidrs = domains.flatMap { host ->
                resolveHosts(dns, domainLookupHosts(host) ?: listOf(host)).also {
                    check(it.isNotEmpty()) { "App routing: не удалось разрешить домен $host" }
                }
            }
            val ipCidrs = ips.flatMap { rule ->
                if ('-' in rule) {
                    val start = requireNotNull(parseIpv4(rule.substringBefore('-')))
                    val end = requireNotNull(parseIpv4(rule.substringAfter('-')))
                    require(start <= end)
                    rangeToCidrs(start, end)
                } else {
                    listOf(requireNotNull(parseCidr(rule)))
                }
            }
            val include = mutableListOf<Ipv4Cidr>()
            val exclude = mutableListOf<Ipv4Cidr>()
            val domainsOnly = routing.optString("domains_mode") == "tunnel"
            val ipsOnly = routing.optString("ips_mode") == "tunnel"
            (if (domainsOnly) include else exclude).addAll(domainCidrs)
            (if (ipsOnly) include else exclude).addAll(ipCidrs)
            val allowed = if (domainsOnly || ipsOnly) {
                var routes = mergeCidrs(include)
                for (hole in exclude.distinct()) {
                    routes = routes.flatMap { it.subtract(hole) }
                    require(routes.size <= MAX_ALLOWED_PREFIXES) { "App routing: слишком много маршрутов" }
                }
                routes
            } else {
                complementCidrs(exclude)
            }
            check(allowed.isNotEmpty() && allowed.size <= MAX_ALLOWED_PREFIXES) {
                "App routing: нет допустимых маршрутов или превышен лимит"
            }
            allowed.joinToString(", ")
        }

    /** Правило-адрес (IP, подсеть, маска со звёздочкой), а не домен: для счётчиков на экране «Маршрут». */
    fun isAddressRule(rule: String): Boolean = GeoDatabases.kindOf(rule) == GeoKind.IP || parseRule(rule.trim()) != null

    private fun parseRule(rule: String): List<Ipv4Cidr>? {
        parseCidr(rule)?.let { return listOf(it) }
        parseIpWildcard(rule)?.let { return listOf(it) }
        return null
    }

    /** Домен или *.domain → список хостов для DNS. */
    private fun domainLookupHosts(rule: String): List<String>? {
        var host = normalizeRuleInput(rule).lowercase(Locale.US)
        if (host.startsWith("*.")) {
            host = host.removePrefix("*.")
            if (!isDomainName(host)) return null
            // Явный wildcard: apex + www
            return listOf(host, "www.$host")
        }
        if (!isDomainName(host)) return null
        // Только то, что написал пользователь — иначе www.* раздувает AllowedIPs
        return listOf(host)
    }

    private val DOMAIN_LABEL = Regex("^[a-z0-9]([a-z0-9-]*[a-z0-9])?$")

    private fun isDomainName(host: String): Boolean {
        if (host.length !in 1..253) return false
        if (host.startsWith(".") || host.endsWith(".") || ".." in host) return false
        if (!host.contains('.')) return false
        val labels = host.split('.')
        if (labels.any { it.isEmpty() || it.length > 63 }) return false
        if (labels.any { !it.matches(DOMAIN_LABEL) }) return false
        val tld = labels.last()
        return tld.any { it.isLetter() }
    }

    private fun resolveHosts(goDnsArg: String, hosts: List<String>): Set<Ipv4Cidr> {
        val now = System.currentTimeMillis()
        val out = linkedSetOf<Ipv4Cidr>()
        for (host in hosts) {
            val cacheKey = "$goDnsArg|$host"
            val cached = resolveCache[cacheKey]
            if (cached != null && now - cached.first < RESOLVE_TTL_MS && cached.second.isNotEmpty()) {
                out.addAll(cached.second)
                continue
            }
            val addrs = runCatching {
                AppDnsResolver.lookupAForBypass(goDnsArg, host)
            }.getOrElse {
                Log.w(TAG, "bypass DNS resolve failed for $host: ${it.message}")
                emptySet()
            }
            val effective = if (addrs.isNotEmpty()) {
                addrs
            } else {
                // при сбое DNS (часто при уже поднятом VPN) оставляем прошлые IP
                val stale = cached?.second.orEmpty()
                if (stale.isEmpty()) {
                    Log.w(TAG, "bypass DNS empty for $host, no stale cache")
                } else {
                    Log.w(TAG, "bypass DNS empty for $host, keep ${stale.size} stale IP(s)")
                }
                stale
            }
            if (effective.isNotEmpty()) {
                resolveCache[cacheKey] = now to effective
                out.addAll(effective)
            }
        }
        return out
    }

    private fun parseCidr(raw: String): Ipv4Cidr? {
        val s = raw.trim()
        val slash = s.indexOf('/')
        if (slash < 0) {
            val ip = parseIpv4(s) ?: return null
            return Ipv4Cidr(ip, 32)
        }
        val ip = parseIpv4(s.substring(0, slash)) ?: return null
        val prefix = s.substring(slash + 1).toIntOrNull() ?: return null
        if (prefix !in 0..32) return null
        return Ipv4Cidr(ip, prefix).networkCidr()
    }

    private fun parseIpWildcard(raw: String): Ipv4Cidr? {
        val parts = raw.trim().split('.')
        if (parts.size != 4) return null
        if (parts.none { it == "*" }) return null
        var network = 0L
        var prefix = 0
        var seenStar = false
        for (i in 0..3) {
            val p = parts[i]
            if (p == "*") {
                seenStar = true
                continue
            }
            if (seenStar) return null
            val o = p.toIntOrNull() ?: return null
            if (o !in 0..255) return null
            network = network or (o.toLong() shl (24 - 8 * i))
            prefix = (i + 1) * 8
        }
        return Ipv4Cidr(network, prefix).networkCidr()
    }

    private fun parseIpv4(s: String): Long? {
        val parts = s.split('.')
        if (parts.size != 4) return null
        var ip = 0L
        for (i in 0..3) {
            val o = parts[i].toIntOrNull() ?: return null
            if (o !in 0..255) return null
            ip = ip or (o.toLong() shl (24 - 8 * i))
        }
        return ip
    }

    /**
     * 0.0.0.0/0 минус [holes] → компактный список CIDR для AllowedIPs.
     * Гораздо меньше префиксов, чем поштучный subtract+split.
     */
    private fun complementCidrs(holes: Collection<Ipv4Cidr>): List<Ipv4Cidr> {
        if (holes.isEmpty()) return listOf(Ipv4Cidr.ALL)
        val merged = mergedRanges(holes)
        val out = ArrayList<Ipv4Cidr>(merged.size * 2 + 2)
        var cursor = 0L
        for ((start, end) in merged) {
            if (cursor < start) {
                out.addAll(rangeToCidrs(cursor, start - 1))
            }
            cursor = end + 1
            if (cursor > 0xFFFF_FFFFL) break
        }
        if (cursor <= 0xFFFF_FFFFL) {
            out.addAll(rangeToCidrs(cursor, 0xFFFF_FFFFL))
        }
        return out
    }

    /** Те же адреса наименьшим числом сетей. */
    private fun collapse(cidrs: Collection<Ipv4Cidr>): List<Ipv4Cidr> =
        mergedRanges(cidrs).flatMap { (start, end) -> rangeToCidrs(start, end) }

    /** Непересекающиеся диапазоны [start, end] по возрастанию. */
    private fun mergedRanges(holes: Collection<Ipv4Cidr>): List<Pair<Long, Long>> {
        val ranges = holes.map { h ->
            val n = h.networkCidr()
            val start = n.network
            val hostBits = 32 - n.prefixLen
            val size = if (hostBits >= 32) 0x1_0000_0000L else (1L shl hostBits)
            start to (start + size - 1)
        }.sortedBy { it.first }

        val merged = ArrayList<Pair<Long, Long>>(ranges.size)
        for ((start, end) in ranges) {
            if (merged.isEmpty() || start > merged.last().second + 1) {
                merged.add(start to end)
            } else {
                val prev = merged.removeAt(merged.lastIndex)
                merged.add(prev.first to maxOf(prev.second, end))
            }
        }
        return merged
    }

    /** Максимальные CIDR, покрывающие включительный диапазон IP. */
    private fun rangeToCidrs(start: Long, end: Long): List<Ipv4Cidr> {
        if (start > end) return emptyList()
        // Полное пространство
        if (start == 0L && end == 0xFFFF_FFFFL) return listOf(Ipv4Cidr.ALL)

        val out = ArrayList<Ipv4Cidr>(8)
        var cur = start
        while (cur <= end) {
            val remaining = end - cur + 1
            // Крупнейший блок-степень-двойки, выровненный по cur и ≤ remaining.
            // Нельзя делать 1L shl 32 — у Long сдвиг маскируется до 6 бит.
            val alignBits = when {
                cur == 0L -> 31
                else -> cur.countTrailingZeroBits().coerceAtMost(31)
            }
            var lenBits = 0
            while (lenBits < alignBits) {
                val nextSize = 1L shl (lenBits + 1)
                if (nextSize > remaining) break
                lenBits++
            }
            val block = 1L shl lenBits
            out.add(Ipv4Cidr(cur, 32 - lenBits))
            cur += block
        }
        return out
    }

    private fun mergeCidrs(list: List<Ipv4Cidr>): List<Ipv4Cidr> {
        if (list.isEmpty()) return emptyList()
        val sorted = list.map { it.networkCidr() }.distinct().sortedWith(
            compareBy<Ipv4Cidr> { it.prefixLen }.thenBy { it.network }
        )
        // Collapse: remove ranges fully contained in a broader one.
        val kept = mutableListOf<Ipv4Cidr>()
        for (c in sorted.sortedBy { it.prefixLen }) {
            if (kept.any { it.contains(c) }) continue
            kept.removeAll { c.contains(it) }
            kept.add(c)
        }
        // Try pairwise merge of siblings.
        var changed = true
        var cur = kept.sortedWith(compareBy({ it.network }, { it.prefixLen })).toMutableList()
        while (changed) {
            changed = false
            val next = mutableListOf<Ipv4Cidr>()
            var i = 0
            while (i < cur.size) {
                if (i + 1 < cur.size) {
                    val a = cur[i]
                    val b = cur[i + 1]
                    val merged = a.tryMerge(b)
                    if (merged != null) {
                        next.add(merged)
                        i += 2
                        changed = true
                        continue
                    }
                }
                next.add(cur[i])
                i++
            }
            cur = next
        }
        return cur.sortedWith(compareBy({ it.network }, { it.prefixLen }))
    }
}

/** IPv4 CIDR as network address (host bits zeroed) + prefix length. */
data class Ipv4Cidr(val network: Long, val prefixLen: Int) {
    init {
        require(prefixLen in 0..32)
        require(network in 0..0xFFFF_FFFFL)
    }

    fun networkCidr(): Ipv4Cidr = Ipv4Cidr(network and mask(), prefixLen)

    fun mask(): Long = if (prefixLen == 0) 0L else (-1L shl (32 - prefixLen)) and 0xFFFF_FFFFL

    fun contains(other: Ipv4Cidr): Boolean {
        if (prefixLen > other.prefixLen) return false
        return (other.network and mask()) == network
    }

    fun overlaps(other: Ipv4Cidr): Boolean = contains(other) || other.contains(this)

    fun subtract(hole: Ipv4Cidr): List<Ipv4Cidr> {
        val self = networkCidr()
        val h = hole.networkCidr()
        if (!self.overlaps(h)) return listOf(self)
        if (h.contains(self)) return emptyList()
        // Split self until hole is carved out.
        val result = ArrayList<Ipv4Cidr>(8)
        val queue = ArrayDeque<Ipv4Cidr>()
        queue.add(self)
        while (queue.isNotEmpty()) {
            val cur = queue.removeFirst()
            if (!cur.overlaps(h)) {
                result.add(cur)
                continue
            }
            if (h.contains(cur)) continue
            if (cur.prefixLen >= 32) continue
            val (left, right) = cur.split()
            queue.add(left)
            queue.add(right)
        }
        return result
    }

    fun split(): Pair<Ipv4Cidr, Ipv4Cidr> {
        require(prefixLen < 32)
        val bit = 1L shl (31 - prefixLen)
        val left = Ipv4Cidr(network, prefixLen + 1)
        val right = Ipv4Cidr(network or bit, prefixLen + 1)
        return left to right
    }

    fun tryMerge(other: Ipv4Cidr): Ipv4Cidr? {
        if (prefixLen != other.prefixLen || prefixLen == 0) return null
        val parentLen = prefixLen - 1
        val parentMask = if (parentLen == 0) 0L else (-1L shl (32 - parentLen)) and 0xFFFF_FFFFL
        if ((network and parentMask) != (other.network and parentMask)) return null
        val bit = 1L shl (31 - parentLen)
        if ((network xor other.network) != bit) return null
        return Ipv4Cidr(network and parentMask, parentLen)
    }

    override fun toString(): String {
        val a = ((network ushr 24) and 0xff).toInt()
        val b = ((network ushr 16) and 0xff).toInt()
        val c = ((network ushr 8) and 0xff).toInt()
        val d = (network and 0xff).toInt()
        return "$a.$b.$c.$d/$prefixLen"
    }

    companion object {
        val ALL = Ipv4Cidr(0, 0)

        fun fromAddress(bytes: ByteArray): Ipv4Cidr {
            require(bytes.size == 4)
            var ip = 0L
            for (i in 0..3) {
                ip = ip or ((bytes[i].toLong() and 0xff) shl (24 - 8 * i))
            }
            return Ipv4Cidr(ip, 32)
        }
    }
}
