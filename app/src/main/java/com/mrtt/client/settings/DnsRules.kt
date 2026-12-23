package com.mrtt.client

import android.content.Context
import android.net.ConnectivityManager
import android.os.Build
import android.system.OsConstants
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.net.IDN
import java.net.InetAddress
import java.net.InetSocketAddress
import java.util.concurrent.ConcurrentHashMap

internal enum class AdBlockApps { ALL, ONLY, EXCEPT }

/** Блокировка рекламы по доменам и отдельный DNS для доменов и приложений. */
internal data class DnsRulesConfig(
    val adBlock: Boolean = false,
    val lists: Set<String> = setOf("adguard"),
    /** Свои списки: id → адрес. */
    val customLists: Map<String, String> = emptyMap(),
    val blocked: List<String> = emptyList(),
    val allowed: List<String> = emptyList(),
    val appMode: AdBlockApps = AdBlockApps.ALL,
    val apps: Set<String> = emptySet(),
    /** Домен → DNS в том же виде, что у профиля. */
    val domainDns: Map<String, String> = emptyMap(),
    /** Пакет приложения → DNS. */
    val appDns: Map<String, String> = emptyMap(),
    /** Правила работают и без подключения к серверу (LocalDnsVpnService). */
    val withoutVpn: Boolean = false,
    /** Обычный DNS для работы без подключения. */
    val plainDns: String = "operator",
) {
    val active get() = adBlock || domainDns.isNotEmpty() || appDns.isNotEmpty()

    /** Ответы разным приложениям могут отличаться. */
    val perApp get() = adBlock && appMode != AdBlockApps.ALL || appDns.isNotEmpty()

    fun toJson(): String = JSONObject()
        .put("adBlock", adBlock).put("lists", JSONArray(lists)).put("customLists", JSONObject(customLists))
        .put("blocked", JSONArray(blocked)).put("allowed", JSONArray(allowed))
        .put("appMode", appMode.name).put("apps", JSONArray(apps))
        .put("domainDns", JSONObject(domainDns)).put("appDns", JSONObject(appDns))
        .put("withoutVpn", withoutVpn).put("plainDns", plainDns).toString()

    companion object {
        fun fromJson(raw: String?): DnsRulesConfig {
            val json = raw?.let { runCatching { JSONObject(it) }.getOrNull() } ?: return DnsRulesConfig()
            fun strings(name: String) = json.optJSONArray(name)?.let { array -> List(array.length()) { array.getString(it) } }
            fun map(name: String) = json.optJSONObject(name)?.let { item -> item.keys().asSequence().associateWith(item::getString) }.orEmpty()
            return DnsRulesConfig(
                adBlock = json.optBoolean("adBlock"),
                lists = strings("lists")?.toSet() ?: DnsRulesConfig().lists,
                customLists = map("customLists"),
                blocked = strings("blocked").orEmpty(),
                allowed = strings("allowed").orEmpty(),
                appMode = AdBlockApps.entries.find { it.name == json.optString("appMode") } ?: AdBlockApps.ALL,
                apps = strings("apps").orEmpty().toSet(),
                domainDns = map("domainDns"),
                appDns = map("appDns"),
                withoutVpn = json.optBoolean("withoutVpn"),
                plainDns = json.optString("plainDns", "operator"),
            )
        }
    }
}

internal sealed interface DnsDecision {
    data object Pass : DnsDecision
    data object Block : DnsDecision
    /** [arg] — сервер в виде параметра -go-dns ядра. */
    data class Server(val arg: String) : DnsDecision
}

/** Домены вместе с поддоменами. Хранит только хеши: списки бывают на сотни тысяч строк. */
internal class DomainSet private constructor(private val hashes: LongArray) {
    val size get() = hashes.size

    /** Длина самого точного совпавшего правила; 0 — совпадений нет. */
    fun match(domain: String): Int {
        if (hashes.isEmpty()) return 0
        var hash = SEED
        var found = 0
        for (i in domain.lastIndex downTo 0) {
            if (domain[i] == '.' && hashes.binarySearch(hash) >= 0) found = domain.length - i - 1
            hash = (hash xor domain[i].code.toLong()) * PRIME
        }
        return if (hashes.binarySearch(hash) >= 0) domain.length else found
    }

    fun toArray(): LongArray = hashes

    companion object {
        private const val SEED = -3750763034362895579L
        private const val PRIME = 1099511628211L

        fun hash(domain: String): Long {
            var hash = SEED
            for (i in domain.lastIndex downTo 0) hash = (hash xor domain[i].code.toLong()) * PRIME
            return hash
        }

        fun ofDomains(domains: Collection<String>) = ofHashes(LongArray(domains.size).also { array ->
            domains.forEachIndexed { index, domain -> array[index] = hash(domain) }
        })

        fun ofHashes(values: LongArray): DomainSet {
            values.sort()
            var count = 0
            for (value in values) if (count == 0 || values[count - 1] != value) values[count++] = value
            return DomainSet(if (count == values.size) values else values.copyOf(count))
        }
    }
}

/** Правила, готовые к проверке доменов. */
internal class CompiledDnsRules(
    val config: DnsRulesConfig,
    private val listBlocked: DomainSet,
    private val listAllowed: DomainSet,
) {
    private val blocked = DomainSet.ofDomains(config.blocked)
    private val allowed = DomainSet.ofDomains(config.allowed)

    /** [owners] — пакеты приложения, которое спрашивает; пусто, если неизвестно. */
    fun decide(domain: String, owners: () -> List<String>): DnsDecision {
        val packages by lazy(LazyThreadSafetyMode.NONE, owners)
        if (config.adBlock && isAd(domain)) {
            val applies = when (config.appMode) {
                AdBlockApps.ALL -> true
                AdBlockApps.ONLY -> packages.any { it in config.apps }
                AdBlockApps.EXCEPT -> packages.none { it in config.apps }
            }
            if (applies) return DnsDecision.Block
        }
        val server = serverFor(domain)
            ?: if (config.appDns.isEmpty()) null else packages.firstNotNullOfOrNull(config.appDns::get)
        return server?.let { SettingsStore.profileGoDnsArg(it) }?.let { DnsDecision.Server(it) } ?: DnsDecision.Pass
    }

    private fun isAd(domain: String): Boolean {
        // Отказ на этот домен просит Firefox не включать свой DoH в обход правил.
        if (domain == "use-application-dns.net") return true
        val own = blocked.match(domain)
        val exception = allowed.match(domain)
        if (own > 0 || exception > 0) return own > exception
        return listAllowed.match(domain) == 0 && listBlocked.match(domain) > 0
    }

    private fun serverFor(domain: String): String? {
        if (config.domainDns.isEmpty()) return null
        var suffix = domain
        while (true) {
            config.domainDns[suffix]?.let { return it }
            val dot = suffix.indexOf('.')
            if (dot < 0) return null
            suffix = suffix.substring(dot + 1)
        }
    }
}

internal object DnsRules {
    val config = MutableStateFlow(DnsRulesConfig())

    private val lock = Mutex()
    @Volatile private var loaded = false
    @Volatile private var compiled: CompiledDnsRules? = null
    private val packagesByUid = ConcurrentHashMap<Int, List<String>>()

    /** Определить приложение по его запросу Android позволяет с версии 10. */
    val appsSupported get() = Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q

    private fun preferences(context: Context) =
        context.applicationContext.getSharedPreferences("dns_rules", Context.MODE_PRIVATE)

    fun load(context: Context): DnsRulesConfig {
        if (!loaded) synchronized(this) {
            if (!loaded) {
                config.value = DnsRulesConfig.fromJson(preferences(context).getString("config", null))
                loaded = true
            }
        }
        return config.value
    }

    suspend fun update(context: Context, change: (DnsRulesConfig) -> DnsRulesConfig) {
        lock.withLock {
            val updated = change(load(context))
            preferences(context).edit().putString("config", updated.toJson()).apply()
            config.value = updated
            compiled = null
        }
        apply(context)
    }

    /** Списки перекачаны: правила надо собрать заново. */
    suspend fun listsChanged(context: Context) {
        lock.withLock { compiled = null }
        apply(context)
    }

    private suspend fun apply(context: Context) {
        packagesByUid.clear()
        TunnelManager.refreshDnsRules(context)
        withContext(Dispatchers.Main) { LocalDns.sync(context) }
    }

    suspend fun current(context: Context): CompiledDnsRules = compiled ?: lock.withLock {
        compiled ?: withContext(Dispatchers.IO) {
            val config = load(context)
            val lists = if (config.adBlock) AdLists(context).read(config) else emptyList()
            fun merge(parts: List<DomainSet>): DomainSet = parts.singleOrNull()
                ?: DomainSet.ofHashes(LongArray(parts.sumOf { it.size }).also { all ->
                    var at = 0
                    for (part in parts) { part.toArray().copyInto(all, at); at += part.size }
                })
            CompiledDnsRules(config, merge(lists.map { it.blocked }), merge(lists.map { it.allowed })).also { compiled = it }
        }
    }

    /** Режим ядра для команды DNS_RULES (go_client/dns_rules.go). */
    fun coreMode(context: Context): Int {
        val config = load(context)
        return when {
            // Системный DNS с заданным сервером правила не видят, мешать ему нельзя.
            !config.active || NetworkDns.strictPrivateDns(context) != null -> 0
            config.perApp && appsSupported -> 2
            else -> 1
        }
    }

    /** Ответ на строку ядра DNS_ASK|id|адрес|порт|адрес DNS|порт|домен. */
    suspend fun answer(context: Context, line: String): String {
        val fields = line.split('|')
        if (fields.size != 7) return "pass"
        val decision = current(context).decide(fields[6]) {
            owners(context, fields[2], fields[3].toInt(), fields[4], fields[5].toInt())
        }
        return when (decision) {
            DnsDecision.Pass -> "pass"
            DnsDecision.Block -> "block"
            is DnsDecision.Server -> "dns|${decision.arg}"
        }
    }

    /** Пакеты приложения, открывшего UDP-сокет. Спрашивать может только активный VPN. */
    fun owners(context: Context, localIp: String, localPort: Int, remoteIp: String, remotePort: Int): List<String> {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.Q) return emptyList()
        val manager = context.getSystemService(ConnectivityManager::class.java) ?: return emptyList()
        val uid = runCatching {
            manager.getConnectionOwnerUid(OsConstants.IPPROTO_UDP,
                InetSocketAddress(InetAddress.getByName(localIp), localPort),
                InetSocketAddress(InetAddress.getByName(remoteIp), remotePort))
        }.getOrDefault(-1)
        if (uid < 0) return emptyList()
        return packagesByUid.getOrPut(uid) { context.packageManager.getPackagesForUid(uid)?.toList().orEmpty() }
    }

    /** Домен из ввода: можно вставить ссылку, «*.домен» или кириллицу. null — не домен. */
    fun normalizeDomain(raw: String): String? {
        val host = raw.trim().substringAfter("://").substringBefore('/').substringBefore(':')
            .removePrefix("*.").trim('.')
        val ascii = runCatching { IDN.toASCII(host) }.getOrNull()?.lowercase() ?: return null
        return ascii.takeIf { AdLists.isDomain(it) }
    }
}
