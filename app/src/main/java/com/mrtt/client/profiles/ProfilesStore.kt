package com.mrtt.client

import android.content.Context
import androidx.datastore.preferences.core.stringPreferencesKey
import androidx.datastore.preferences.core.intPreferencesKey
import androidx.datastore.preferences.core.booleanPreferencesKey
import androidx.datastore.preferences.core.edit
import androidx.datastore.preferences.core.MutablePreferences
import androidx.datastore.preferences.core.Preferences
import androidx.datastore.preferences.core.emptyPreferences
import androidx.datastore.preferences.preferencesDataStore
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.catch
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.withContext
import java.security.MessageDigest
import java.util.Base64
import java.util.UUID
import org.json.JSONArray
import org.json.JSONObject

data class ConnectionProfile(
    val id: String,
    val name: String,
    val peer: String,
    val vkHashes: String,
    val workersPerHash: Int,
    val listenPort: Int,
    val password: String,
    val trafficMb: Double = 0.0,
    val groupId: String = "",
    val useGlobalHashes: Boolean = vkHashes.isBlank(),
    /** Ключ диагностики сервера (dk= из ссылки бота), пусто — нет. */
    val diagKey: String = "",
    /**
     * Как достучаться до сервера за серверной привязкой без прямого доступа к VPS:
     * JSON {"pin": отпечаток сертификата API, "dns": домен DNS-туннеля, "dk": ключ DNS-туннеля}.
     */
    val serverAccess: String = "",
    @Transient internal val importedBinding: String? = null,
    /** DNS для VK в этом профиле (аргумент -go-dns); пусто — как в настройках, null — не менять сохранённое. */
    val goDns: String? = null,
    /** DNS-серверы MDTT в этом профиле (operator, yandex, google, cloudflare, custom:IP,…); пусто — как в настройках. */
    val mdttDns: String? = null,
    @Transient internal val subscriptionItemId: String? = null,
)

internal fun ConnectionProfile.subscriptionIdentity(): String {
    val parts = if (subscriptionItemId != null) {
        listOf("id", subscriptionItemId)
    } else {
        listOf("connection", peer, password, vkHashes, workersPerHash, listenPort, useGlobalHashes,
            serverAccess, importedBinding.orEmpty(), goDns.orEmpty(), mdttDns.orEmpty())
    }
    val digest = MessageDigest.getInstance("SHA-256").digest(JSONArray(parts).toString().toByteArray(Charsets.UTF_8))
    return Base64.getUrlEncoder().withoutPadding().encodeToString(digest)
}

data class ProfileGroup(
    val id: String,
    val name: String
)

data class ProfileSubscription(
    val id: String,
    val name: String,
    val url: String,
    val description: String = "",
    val groupId: String = "",
    val trafficLimitMb: Double = 0.0,
    val remoteTrafficUsedMb: Double = 0.0,
    val remoteUpdatedAt: String = "",
    val lastSyncAt: Long = 0L,
    val lastSyncError: String = ""
)

class ProfilesStore(context: Context) {
    private val appContext = context.applicationContext
    private val settings = SettingsStore(appContext)

    companion object {
        private val Context.dataStore by preferencesDataStore("profiles")
        private const val IDS_KEY = "profiles_ids"
        private fun localInSubscriptionKey(id: String) = booleanPreferencesKey("profile_local_in_subscription_$id")
        private fun idsKey() = stringPreferencesKey(IDS_KEY)

        private fun nameKey(id: String) = stringPreferencesKey("profile_name_$id")
        private fun peerKey(id: String) = stringPreferencesKey("profile_peer_$id")
        private fun hashesKey(id: String) = stringPreferencesKey("profile_hashes_$id")
        private fun workersKey(id: String) = intPreferencesKey("profile_workers_$id")
        private fun portKey(id: String) = intPreferencesKey("profile_port_$id")
        private fun passKey(id: String) = stringPreferencesKey("profile_pass_enc_$id")
        private fun useGlobalHashesKey(id: String) = booleanPreferencesKey("profile_use_global_hashes_$id")
        private fun trafficKey(id: String) = androidx.datastore.preferences.core.doublePreferencesKey("profile_traffic_$id")
        private fun groupIdKey(id: String) = stringPreferencesKey("profile_group_id_$id")
        private fun diagKeyKey(id: String) = stringPreferencesKey("profile_diag_key_enc_$id")
        private fun serverAccessKey(id: String) = stringPreferencesKey("profile_server_access_enc_$id")
        private fun goDnsKey(id: String) = stringPreferencesKey("profile_go_dns_$id")
        private fun mdttDnsKey(id: String) = stringPreferencesKey("profile_mdtt_dns_$id")
        private fun bindingKey(id: String) = stringPreferencesKey("profile_turn_binding_enc_$id")
        private fun subItemIdentityKey(id: String) = stringPreferencesKey("profile_subscription_identity_$id")

        private const val GROUPS_IDS_KEY = "groups_ids"
        private fun groupsIdsKey() = stringPreferencesKey(GROUPS_IDS_KEY)
        private fun groupNameKey(id: String) = stringPreferencesKey("group_name_$id")

        private const val SUBSCRIPTIONS_IDS_KEY = "subscriptions_ids"
        private fun subscriptionsIdsKey() = stringPreferencesKey(SUBSCRIPTIONS_IDS_KEY)
        private fun subNameKey(id: String) = stringPreferencesKey("sub_name_$id")
        private fun subUrlKey(id: String) = stringPreferencesKey("sub_url_$id")
        private fun subDescKey(id: String) = stringPreferencesKey("sub_desc_$id")
        private fun subGroupIdKey(id: String) = stringPreferencesKey("sub_group_id_$id")
        private fun subTrafficLimitKey(id: String) = androidx.datastore.preferences.core.doublePreferencesKey("sub_traffic_limit_$id")
        private fun subRemoteTrafficKey(id: String) = androidx.datastore.preferences.core.doublePreferencesKey("sub_remote_traffic_$id")
        private fun subRemoteUpdatedKey(id: String) = stringPreferencesKey("sub_remote_updated_$id")
        private fun subLastSyncKey(id: String) = androidx.datastore.preferences.core.longPreferencesKey("sub_last_sync_$id")
        private fun subLastErrorKey(id: String) = stringPreferencesKey("sub_last_error_$id")
    }

    private val dataStore = appContext.dataStore
    private val secureStore = SecureStringStore(appContext)

    val profiles: Flow<List<ConnectionProfile>> = dataStore.data
        .catch { emit(emptyPreferences()) }
        .map { prefs ->
            val idsRaw = prefs[idsKey()] ?: ""
            if (idsRaw.isBlank()) return@map emptyList()
            val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }
            ids.mapNotNull { readProfile(prefs, it) }
        }
        .distinctUntilChanged()
        .flowOn(Dispatchers.IO)

    val groups: Flow<List<ProfileGroup>> = dataStore.data
        .catch { emit(emptyPreferences()) }
        .map { prefs ->
            val idsRaw = prefs[groupsIdsKey()] ?: ""
            if (idsRaw.isBlank()) return@map emptyList()
            val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }
            val list = mutableListOf<ProfileGroup>()
            for (id in ids) {
                val name = prefs[groupNameKey(id)] ?: ""
                list.add(ProfileGroup(id, name))
            }
            list
        }

    val subscriptions: Flow<List<ProfileSubscription>> = dataStore.data
        .catch { emit(emptyPreferences()) }
        .map { prefs ->
            val idsRaw = prefs[subscriptionsIdsKey()] ?: ""
            if (idsRaw.isBlank()) return@map emptyList()
            val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }
            ids.mapNotNull { id ->
                val name = prefs[subNameKey(id)] ?: return@mapNotNull null
                val url = prefs[subUrlKey(id)] ?: ""
                ProfileSubscription(
                    id = id,
                    name = name,
                    url = url,
                    description = prefs[subDescKey(id)] ?: "",
                    groupId = prefs[subGroupIdKey(id)] ?: "",
                    trafficLimitMb = prefs[subTrafficLimitKey(id)] ?: 0.0,
                    remoteTrafficUsedMb = prefs[subRemoteTrafficKey(id)] ?: 0.0,
                    remoteUpdatedAt = prefs[subRemoteUpdatedKey(id)] ?: "",
                    lastSyncAt = prefs[subLastSyncKey(id)] ?: 0L,
                    lastSyncError = prefs[subLastErrorKey(id)] ?: ""
                )
        }
    }

    private fun writeSubscription(prefs: MutablePreferences, sub: ProfileSubscription) {
        val idsRaw = prefs[subscriptionsIdsKey()] ?: ""
        val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
        if (!ids.contains(sub.id)) ids.add(sub.id)
        prefs[subscriptionsIdsKey()] = ids.joinToString(",")
        prefs[subNameKey(sub.id)] = sub.name
        prefs[subUrlKey(sub.id)] = sub.url
        prefs[subDescKey(sub.id)] = sub.description
        prefs[subGroupIdKey(sub.id)] = sub.groupId
        prefs[subTrafficLimitKey(sub.id)] = sub.trafficLimitMb
        prefs[subRemoteTrafficKey(sub.id)] = sub.remoteTrafficUsedMb
        prefs[subRemoteUpdatedKey(sub.id)] = sub.remoteUpdatedAt
        prefs[subLastSyncKey(sub.id)] = sub.lastSyncAt
        prefs[subLastErrorKey(sub.id)] = sub.lastSyncError
    }

    suspend fun deleteSubscription(id: String) = withContext(Dispatchers.IO) {
        val removed = mutableListOf<String>()
        dataStore.edit { prefs ->
            val groupId = prefs[subGroupIdKey(id)].orEmpty()
            if (groupId.isNotBlank()) {
                for (member in (prefs[idsKey()] ?: "").split(',').filter { prefs[groupIdKey(it)] == groupId }) {
                    if (prefs[localInSubscriptionKey(member)] == true) {
                        prefs[groupIdKey(member)] = ""
                        prefs.remove(localInSubscriptionKey(member))
                    } else {
                        removed += member
                        removeProfile(prefs, member)
                    }
                }
                prefs[groupsIdsKey()] = (prefs[groupsIdsKey()] ?: "").split(',').filterNot { it == groupId }.joinToString(",")
                prefs.remove(groupNameKey(groupId))
            }
            removeSubscriptionMetadata(prefs, id)
        }
        removed.forEach { settings.clearCurrentProfile(it) }
    }

    suspend fun getSubscriptionOnce(id: String): ProfileSubscription? {
        val prefs = dataStore.data.first()
        val name = prefs[subNameKey(id)] ?: return null
        return ProfileSubscription(
            id = id,
            name = name,
            url = prefs[subUrlKey(id)] ?: "",
            description = prefs[subDescKey(id)] ?: "",
            groupId = prefs[subGroupIdKey(id)] ?: "",
            trafficLimitMb = prefs[subTrafficLimitKey(id)] ?: 0.0,
            remoteTrafficUsedMb = prefs[subRemoteTrafficKey(id)] ?: 0.0,
            remoteUpdatedAt = prefs[subRemoteUpdatedKey(id)] ?: "",
            lastSyncAt = prefs[subLastSyncKey(id)] ?: 0L,
            lastSyncError = prefs[subLastErrorKey(id)] ?: ""
        )
    }

    suspend fun addSubscription(url: String): Result<ProfileSubscription> = withContext(Dispatchers.IO) {
        val trimmedUrl = url.trim()
        if (trimmedUrl.isEmpty()) return@withContext Result.failure(IllegalArgumentException("Укажите адрес подписки"))

        try {
            subscriptions.first().firstOrNull { it.url == trimmedUrl }?.let {
                refreshSubscription(it.id).getOrThrow()
                return@withContext Result.success(getSubscriptionOnce(it.id) ?: it)
            }
            val parsed = SubscriptionImport.fetch(trimmedUrl).getOrThrow()
            val groupName = parsed.subscriptionName?.trim()?.takeIf { it.isNotEmpty() }
                ?: java.net.URI(trimmedUrl).host ?: "Подписка MRTT"
            val groupId = UUID.randomUUID().toString()
            val id = UUID.randomUUID().toString()
            val sub = ProfileSubscription(
                id = id,
                name = groupName,
                url = trimmedUrl,
                description = parsed.description,
                groupId = groupId,
                trafficLimitMb = parsed.trafficLimitMb,
                remoteTrafficUsedMb = parsed.trafficUsedMb,
                remoteUpdatedAt = parsed.updatedAt,
                lastSyncAt = System.currentTimeMillis(),
                lastSyncError = ""
            )
            syncSubscriptionProfiles(sub, parsed.profiles, expected = null)
            Result.success(sub)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            Result.failure(e)
        }
    }

    suspend fun addEmbeddedSubscription(parsed: ParsedRemoteSubscription): ProfileSubscription = withContext(Dispatchers.IO) {
        val subscription = ProfileSubscription(
            id = UUID.randomUUID().toString(),
            name = parsed.subscriptionName?.trim()?.takeIf(String::isNotEmpty) ?: "Подписка MRTT",
            url = "",
            description = parsed.description,
            groupId = UUID.randomUUID().toString(),
            lastSyncAt = System.currentTimeMillis(),
        )
        syncSubscriptionProfiles(subscription, parsed.profiles, expected = null)
        subscription
    }

    suspend fun refreshSubscription(id: String): Result<Int> = withContext(Dispatchers.IO) {
        val sub = getSubscriptionOnce(id) ?: return@withContext Result.failure(IllegalStateException("Подписка не найдена"))
        if (sub.url.isBlank()) return@withContext Result.failure(IllegalStateException("Адрес подписки пуст"))

        try {
            val parsed = SubscriptionImport.fetch(sub.url).getOrThrow()
            val groupName = parsed.subscriptionName?.trim()?.takeIf { it.isNotEmpty() } ?: sub.name
            val groupId = sub.groupId.ifBlank { UUID.randomUUID().toString() }
            syncSubscriptionProfiles(
                sub.copy(
                    name = groupName,
                    description = parsed.description.ifBlank { sub.description },
                    groupId = groupId,
                    trafficLimitMb = parsed.trafficLimitMb,
                    remoteTrafficUsedMb = parsed.trafficUsedMb,
                    remoteUpdatedAt = parsed.updatedAt,
                    lastSyncAt = System.currentTimeMillis(),
                    lastSyncError = ""
                ),
                parsed.profiles,
                expected = sub
            )
            Result.success(parsed.profiles.size)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            dataStore.edit { prefs ->
                if (prefs[subUrlKey(id)] == sub.url && (prefs[subLastSyncKey(id)] ?: 0L) == sub.lastSyncAt) {
                    prefs[subLastErrorKey(id)] = e.message ?: "Ошибка"
                }
            }
            Result.failure(e)
        }
    }

    private suspend fun syncSubscriptionProfiles(
        sub: ProfileSubscription, incoming: List<ConnectionProfile>, expected: ProfileSubscription?
    ) {
        val removed = mutableListOf<String>()
        val synced = mutableListOf<ConnectionProfile>()
        dataStore.edit { prefs ->
            if (expected == null) {
                val ids = (prefs[subscriptionsIdsKey()] ?: "").split(',')
                check(sub.url.isEmpty() || ids.none { prefs[subUrlKey(it)] == sub.url }) { "Подписка уже добавлена" }
            } else {
                check(prefs[subUrlKey(sub.id)] == expected.url &&
                    prefs[subGroupIdKey(sub.id)].orEmpty() == expected.groupId &&
                    (prefs[subLastSyncKey(sub.id)] ?: 0L) == expected.lastSyncAt) { "Подписка изменилась во время обновления" }
            }
            val stored = (prefs[idsKey()] ?: "").split(',')
                .filter { prefs[groupIdKey(it)] == sub.groupId && prefs[localInSubscriptionKey(it)] != true }
                .mapNotNull { readProfile(prefs, it) }
            val remaining = stored.mapTo(mutableSetOf()) { it.id }
            val savedIdentities = stored.associate { it.id to secureStore.decrypt(prefs[subItemIdentityKey(it.id)].orEmpty()) }
            val previousByIdentity = stored.associateBy {
                savedIdentities[it.id] ?: it.copy(
                    importedBinding = secureStore.decrypt(prefs[bindingKey(it.id)].orEmpty())
                ).subscriptionIdentity()
            }
            val variants = incoming.map { it.subscriptionIdentity() to it }.distinctBy { it.first }
            val matched = variants.mapNotNullTo(mutableSetOf()) { previousByIdentity[it.first]?.id }
            // Migrate old subscriptions after reserving exact matches, regardless of feed order.
            val legacyByEndpoint = stored.filter { it.id !in matched && savedIdentities[it.id] == null }
                .groupBy { it.peer to it.password }.mapValues { ArrayDeque(it.value) }
            for ((identity, profile) in variants) {
                val previous = previousByIdentity[identity]?.id
                    ?: legacyByEndpoint[profile.peer to profile.password]?.removeFirstOrNull()?.id
                if (previous != null) remaining.remove(previous)
                val updated = profile.copy(
                    id = previous ?: UUID.randomUUID().toString(),
                    groupId = sub.groupId,
                    trafficMb = previous?.let { prefs[trafficKey(it)] } ?: profile.trafficMb
                )
                writeProfile(prefs, updated)
                prefs[subItemIdentityKey(updated.id)] = secureStore.encrypt(identity)
                synced += updated
            }
            remaining.forEach { removeProfile(prefs, it) }
            removed += remaining
            writeGroup(prefs, ProfileGroup(sub.groupId, sub.name))
            writeSubscription(prefs, sub)
        }
        removed.forEach { settings.clearCurrentProfile(it) }
        val active = settings.currentProfileId.first()
        for (profile in synced) {
            if (profile.serverAccess.isNotBlank()) runCatching { TurnBindings(appContext).adoptServerAccess(profile.id) }
            if (profile.id == active && !TunnelManager.running.value && !TunnelManager.isConnecting.value &&
                !TunnelManager.isReconnecting.value) {
                applyProfile(appContext, profile.id)
            }
        }
    }

    data class SubscriptionAutoRefreshResult(
        val refreshedOk: Int,
        val failed: Int,
        val skippedFresh: Int,
    )

    /**
     * Тихое автообновление: только «устаревшие» по интервалу, либо все при [SettingsStore.SUB_AUTO_REFRESH_EVERY_OPEN].
     * Не трогает свежие подписки. При активном соединении запросы идут через MRTT.
     */
    suspend fun autoRefreshSubscriptionsIfDue(intervalHours: Int): SubscriptionAutoRefreshResult =
        withContext(Dispatchers.IO) {
            if (intervalHours == SettingsStore.SUB_AUTO_REFRESH_NEVER) {
                return@withContext SubscriptionAutoRefreshResult(0, 0, 0)
            }
            val all = subscriptions.first().filter { it.url.isNotBlank() }
            if (all.isEmpty()) return@withContext SubscriptionAutoRefreshResult(0, 0, 0)

            val now = System.currentTimeMillis()
            val due = if (intervalHours == SettingsStore.SUB_AUTO_REFRESH_EVERY_OPEN) {
                all
            } else {
                val minAgeMs = intervalHours.coerceAtLeast(1) * 60L * 60L * 1000L
                all.filter { now - it.lastSyncAt >= minAgeMs }
            }
            val skipped = all.size - due.size
            var ok = 0
            var fail = 0
            due.forEach { sub ->
                if (refreshSubscription(sub.id).isSuccess) ok++ else fail++
            }
            SubscriptionAutoRefreshResult(ok, fail, skipped)
        }

    suspend fun isSubscriptionGroup(groupId: String): Boolean {
        if (groupId.isBlank()) return false
        return subscriptions.first().any { it.groupId == groupId }
    }

    private suspend fun clearSubscriptionMetadata(id: String) = withContext(Dispatchers.IO) {
        dataStore.edit { prefs -> removeSubscriptionMetadata(prefs, id) }
    }

    private fun removeSubscriptionMetadata(prefs: MutablePreferences, id: String) {
        val idsRaw = prefs[subscriptionsIdsKey()] ?: ""
        val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
        ids.remove(id)
        prefs[subscriptionsIdsKey()] = ids.joinToString(",")
        prefs.remove(subNameKey(id))
        prefs.remove(subUrlKey(id))
        prefs.remove(subDescKey(id))
        prefs.remove(subGroupIdKey(id))
        prefs.remove(subTrafficLimitKey(id))
        prefs.remove(subRemoteTrafficKey(id))
        prefs.remove(subRemoteUpdatedKey(id))
        prefs.remove(subLastSyncKey(id))
        prefs.remove(subLastErrorKey(id))
    }

    internal suspend fun encryptedBinding(id: String): String? = dataStore.data.first()[bindingKey(id)]

    internal fun transportBindingChanges(id: String) = dataStore.data
        .map { it[bindingKey(id)] to it[serverAccessKey(id)] }
        .distinctUntilChanged()

    internal suspend fun updateBinding(id: String, encrypted: String?) {
        dataStore.edit { prefs ->
            check(prefs[nameKey(id)] != null) { "Профиль не найден" }
            if (encrypted == null) prefs.remove(bindingKey(id)) else prefs[bindingKey(id)] = encrypted
        }
    }

    internal suspend fun initDerivedBinding(profile: ConnectionProfile, encrypted: String) {
        dataStore.edit { prefs ->
            val current = readProfile(prefs, profile.id) ?: return@edit
            if (prefs[bindingKey(profile.id)] == null && current.peer == profile.peer &&
                current.password == profile.password && current.serverAccess == profile.serverAccess) {
                prefs[bindingKey(profile.id)] = encrypted
            }
        }
    }

    suspend fun saveProfile(profile: ConnectionProfile, fromSubscriptionSync: Boolean = false) = withContext(Dispatchers.IO) {
        if (!fromSubscriptionSync && profile.groupId.isNotBlank() && isSubscriptionGroup(profile.groupId)) {
            val existing = getProfileOnce(profile.id)
            if (existing == null || existing.groupId != profile.groupId) {
                throw IllegalArgumentException("В папку подписки нельзя добавлять профили вручную")
            }
        }
        dataStore.edit { prefs ->
            val previous = readProfile(prefs, profile.id)
            val updated = if (previous != null && previous.peer != profile.peer && profile.importedBinding == null) {
                profile.copy(
                    serverAccess = profile.serverAccess.takeUnless { it == previous.serverAccess }.orEmpty(),
                    diagKey = profile.diagKey.takeUnless { it == previous.diagKey }.orEmpty(),
                )
            } else profile
            writeProfile(prefs, updated)
        }
        // Ссылка с MDTT: сразу сервис по умолчанию и серверная привязка, без ручной настройки.
        if (profile.serverAccess.isNotBlank()) runCatching { TurnBindings(appContext).adoptServerAccess(profile.id) }
    }

    private fun writeProfile(prefs: MutablePreferences, profile: ConnectionProfile) {
        var binding = profile.importedBinding?.let {
            val options = ProfileTurnBindings.parse(it)
            require(options.active.peer == profile.peer)
            secureStore.encrypt(options.copy(derivedProviders = emptySet()).encode())
        }
        val previous = readProfile(prefs, profile.id)
        if (previous != null && (previous.peer != profile.peer || previous.password != profile.password)) {
            prefs.remove(bindingKey(profile.id))
            prefs.remove(serverAccessKey(profile.id))
        } else if (binding == null && previous != null && profile.serverAccess.isNotBlank() &&
            previous.serverAccess != profile.serverAccess) {
            val stored = secureStore.decrypt(prefs[bindingKey(profile.id)])?.let(ProfileTurnBindings::parse)
            val updated = stored?.withUpdatedServerAccess(previous, profile)
            if (updated != null && updated !== stored) binding = secureStore.encrypt(updated.encode())
        }
        val idsRaw = prefs[idsKey()] ?: ""
        val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
        if (!ids.contains(profile.id)) ids.add(profile.id)
        prefs[idsKey()] = ids.joinToString(",")

        prefs[nameKey(profile.id)] = profile.name
        prefs[peerKey(profile.id)] = profile.peer
        prefs[hashesKey(profile.id)] = profile.vkHashes
        prefs[workersKey(profile.id)] = profile.workersPerHash
        prefs[portKey(profile.id)] = profile.listenPort
        prefs[passKey(profile.id)] = secureStore.encrypt(profile.password)
        prefs[trafficKey(profile.id)] = profile.trafficMb
        prefs[groupIdKey(profile.id)] = profile.groupId
        prefs[useGlobalHashesKey(profile.id)] = profile.useGlobalHashes
        if (binding != null) prefs[bindingKey(profile.id)] = binding
        if (profile.diagKey.isBlank()) {
            prefs.remove(diagKeyKey(profile.id))
        } else {
            prefs[diagKeyKey(profile.id)] = secureStore.encrypt(profile.diagKey)
        }
        // Пустое значение не стирает сохранённое: формы правки профиля его не знают.
        if (profile.serverAccess.isNotBlank()) prefs[serverAccessKey(profile.id)] = secureStore.encrypt(profile.serverAccess)
        // null — форма не знает DNS профиля (импорт, подписка): сохранённый выбор остаётся.
        profile.goDns?.let { if (it.isBlank()) prefs.remove(goDnsKey(profile.id)) else prefs[goDnsKey(profile.id)] = it }
        profile.mdttDns?.let { if (it.isBlank()) prefs.remove(mdttDnsKey(profile.id)) else prefs[mdttDnsKey(profile.id)] = it }
    }

    internal suspend fun followBindingDomain(profileId: String, source: TurnBindingConfig, domain: String) {
        dataStore.edit { prefs ->
            val profile = readProfile(prefs, profileId) ?: return@edit
            val encrypted = prefs[bindingKey(profileId)] ?: return@edit
            val options = secureStore.decrypt(encrypted)?.let(ProfileTurnBindings::parse) ?: return@edit
            val current = options.grants.firstOrNull { it.provider == source.provider } ?: return@edit
            if (current.encode() != source.encode() || !current.hasDnsTunnel || current.dnsDomain == domain) return@edit
            if (source.provider in options.managedProviders(profile)) {
                val access = JSONObject(profile.serverAccess).put("dns", domain).toString()
                writeProfile(prefs, profile.copy(serverAccess = access))
            } else {
                val moved = options.copy(grants = options.grants.map { if (it === current) it.withDnsDomain(domain) else it })
                prefs[bindingKey(profileId)] = secureStore.encrypt(moved.encode())
            }
        }
    }

    suspend fun saveGroup(group: ProfileGroup) = withContext(Dispatchers.IO) {
        dataStore.edit { prefs -> writeGroup(prefs, group) }
    }

    private fun writeGroup(prefs: MutablePreferences, group: ProfileGroup) {
        val idsRaw = prefs[groupsIdsKey()] ?: ""
        val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
        if (!ids.contains(group.id)) ids.add(group.id)
        prefs[groupsIdsKey()] = ids.joinToString(",")
        prefs[groupNameKey(group.id)] = group.name
    }

    suspend fun deleteProfile(id: String) = withContext(Dispatchers.IO) {
        dataStore.edit { prefs -> removeProfile(prefs, id) }
        settings.clearCurrentProfile(id)
    }

    private fun removeProfile(prefs: MutablePreferences, id: String) {
        val idsRaw = prefs[idsKey()] ?: ""
        val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
        ids.remove(id)
        prefs[idsKey()] = ids.joinToString(",")
        prefs.remove(nameKey(id))
        prefs.remove(peerKey(id))
        prefs.remove(hashesKey(id))
        prefs.remove(workersKey(id))
        prefs.remove(portKey(id))
        prefs.remove(passKey(id))
        prefs.remove(useGlobalHashesKey(id))
        prefs.remove(trafficKey(id))
        prefs.remove(groupIdKey(id))
        prefs.remove(localInSubscriptionKey(id))
        prefs.remove(diagKeyKey(id))
        prefs.remove(serverAccessKey(id))
        prefs.remove(goDnsKey(id))
        prefs.remove(mdttDnsKey(id))
        prefs.remove(bindingKey(id))
        prefs.remove(subItemIdentityKey(id))
    }

    suspend fun findGroupByName(name: String): ProfileGroup? {
        val trimmed = name.trim()
        if (trimmed.isEmpty()) return null
        return groups.first().find { it.name.equals(trimmed, ignoreCase = true) }
    }

    suspend fun deleteProfilesInGroup(groupId: String) = withContext(Dispatchers.IO) {
        if (groupId.isBlank()) return@withContext
        val toDelete = profiles.first().filter { it.groupId == groupId }
        if (toDelete.isEmpty()) return@withContext
        toDelete.forEach { deleteProfile(it.id) }
    }

    /** Папка с таким именем переиспользуется с сохранением существующих профилей. */
    suspend fun resolveGroupIdForImport(groupName: String, fromSubscription: Boolean = false): String = withContext(Dispatchers.IO) {
        val trimmed = groupName.trim()
        if (trimmed.isEmpty()) return@withContext ""
        val existing = findGroupByName(trimmed)
        if (existing != null) {
            if (!fromSubscription && isSubscriptionGroup(existing.id)) {
                throw IllegalArgumentException("Папка «$trimmed» — подписка, добавлять профили вручную нельзя")
            }
            return@withContext existing.id
        }
        val newId = UUID.randomUUID().toString()
        saveGroup(ProfileGroup(newId, trimmed))
        newId
    }

    suspend fun importProfilesToGroup(groupName: String, profiles: List<ConnectionProfile>, fromSubscription: Boolean = false) = withContext(Dispatchers.IO) {
        val groupId = resolveGroupIdForImport(groupName, fromSubscription)
        for (p in profiles) {
            saveProfile(p.copy(id = UUID.randomUUID().toString(), groupId = groupId), fromSubscriptionSync = fromSubscription)
        }
    }

    suspend fun removeLocalGroup(id: String) = withContext(Dispatchers.IO) {
        dataStore.edit { prefs ->
            if (id.isBlank() || (prefs[subscriptionsIdsKey()] ?: "").split(',').any { prefs[subGroupIdKey(it)] == id }) {
                return@edit
            }
            for (member in (prefs[idsKey()] ?: "").split(',').filter { prefs[groupIdKey(it)] == id }) {
                prefs[groupIdKey(member)] = ""
            }
            prefs[groupsIdsKey()] = (prefs[groupsIdsKey()] ?: "").split(',').filterNot { it == id }.joinToString(",")
            prefs.remove(groupNameKey(id))
        }
    }

    suspend fun moveLocalProfile(id: String, destination: String): Boolean {
        var moved = false
        dataStore.edit { prefs ->
            val current = prefs[groupIdKey(id)] ?: return@edit
            if (current == destination || (destination.isNotBlank() && prefs[groupNameKey(destination)] == null)) return@edit
            val subscriptionIds = (prefs[subscriptionsIdsKey()] ?: "").split(',')
            val subscriptionGroups = subscriptionIds.associateBy { prefs[subGroupIdKey(it)].orEmpty() }
            val sourceSubscription = subscriptionGroups[current]
            if (sourceSubscription != null && !prefs[subUrlKey(sourceSubscription)].isNullOrBlank() &&
                prefs[localInSubscriptionKey(id)] != true) return@edit
            prefs[groupIdKey(id)] = destination
            if (destination.isNotBlank() && destination in subscriptionGroups) prefs[localInSubscriptionKey(id)] = true
            else prefs.remove(localInSubscriptionKey(id))
            moved = true
        }
        return moved
    }

    suspend fun deleteGroup(id: String) = withContext(Dispatchers.IO) {
        subscriptions.first().find { it.groupId == id }?.let { clearSubscriptionMetadata(it.id) }
        deleteProfilesInGroup(id)
        dataStore.edit { prefs ->
            val idsRaw = prefs[groupsIdsKey()] ?: ""
            val ids = idsRaw.split(',').map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
            ids.remove(id)
            prefs[groupsIdsKey()] = ids.joinToString(",")
            prefs.remove(groupNameKey(id))
        }
    }

    suspend fun createProfile(name: String, peer: String, vkHashes: String, workers: Int, listenPort: Int, password: String, groupId: String = ""): ConnectionProfile {
        val id = UUID.randomUUID().toString()
        val p = ConnectionProfile(id, name, peer, vkHashes, workers, listenPort, password, 0.0, groupId)
        saveProfile(p)
        return p
    }

    suspend fun getProfileOnce(id: String): ConnectionProfile? = readProfile(dataStore.data.first(), id)

    private fun readProfile(prefs: Preferences, id: String): ConnectionProfile? {
        val name = prefs[nameKey(id)] ?: return null
        val peer = prefs[peerKey(id)] ?: ""
        val hashes = prefs[hashesKey(id)] ?: ""
        val workers = prefs[workersKey(id)] ?: 9
        val port = prefs[portKey(id)] ?: 9000
        val enc = prefs[passKey(id)] ?: ""
        val pass = secureStore.decrypt(enc) ?: ""
        val traffic = prefs[trafficKey(id)] ?: 0.0
        val groupId = prefs[groupIdKey(id)] ?: ""
        val useGlobal = prefs[useGlobalHashesKey(id)] ?: hashes.isBlank()
        val diagKey = secureStore.decrypt(prefs[diagKeyKey(id)] ?: "") ?: ""
        val access = secureStore.decrypt(prefs[serverAccessKey(id)] ?: "") ?: ""
        return ConnectionProfile(id, name, peer, hashes, workers, port, pass, traffic, groupId, useGlobal, diagKey, access,
            goDns = prefs[goDnsKey(id)] ?: "", mdttDns = prefs[mdttDnsKey(id)] ?: "")
    }

    suspend fun incrementProfileTraffic(id: String, additionalTrafficMb: Double) = withContext(Dispatchers.IO) {
        if (id.isBlank() || additionalTrafficMb <= 0.0) return@withContext
        dataStore.edit { prefs ->
            val key = trafficKey(id)
            val current = prefs[key] ?: 0.0
            prefs[key] = current + additionalTrafficMb
        }
    }

    suspend fun reorderProfiles(newOrderForSubset: List<String>) = withContext(Dispatchers.IO) {
        dataStore.edit { prefs ->
            val actualIdsRaw = prefs[stringPreferencesKey("profiles_ids")] ?: ""
            val actualIds = actualIdsRaw.split(",").map { it.trim() }.filter { it.isNotEmpty() }.toMutableList()
            
            val subsetIndices = actualIds.mapIndexedNotNull { index, id -> if (newOrderForSubset.contains(id)) index else null }.sorted()
            if (subsetIndices.size == newOrderForSubset.size) {
                for (i in subsetIndices.indices) {
                    actualIds[subsetIndices[i]] = newOrderForSubset[i]
                }
                prefs[stringPreferencesKey("profiles_ids")] = actualIds.joinToString(",")
            } else if (actualIds.isEmpty() || newOrderForSubset.containsAll(actualIds)) {
                prefs[stringPreferencesKey("profiles_ids")] = newOrderForSubset.joinToString(",")
            }
        }
    }

    // Apply profile: save to SettingsStore
    suspend fun applyProfile(context: Context, id: String) {
        val p = getProfileOnce(id) ?: return
        // save to settings
        val finalHashes = if (p.useGlobalHashes) {
            val global = settings.globalVkHashes.first()
            global.ifEmpty { p.vkHashes }
        } else {
            p.vkHashes
        }
        val manualPorts = settings.manualPortsEnabled.first()
        val serverDtlsPort = if (manualPorts) settings.serverDtlsPort.first() else 56000
        val peerWithPort = PeerAddress.ensurePort(p.peer, serverDtlsPort)
        val defaultTunnel = encryptedBinding(id)?.let(secureStore::decrypt)?.let {
            ProfileTurnBindings.parse(it).defaultTunnel
        } == true
        settings.selectProfile(p, peerWithPort, finalHashes, defaultTunnel)
        if (getProfileOnce(id) == null) settings.clearCurrentProfile(id)
    }
}
