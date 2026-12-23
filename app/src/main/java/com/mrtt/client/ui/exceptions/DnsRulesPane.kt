package com.mrtt.client.ui

import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.mrtt.client.AdBlockApps
import com.mrtt.client.AdLists
import com.mrtt.client.DnsRules
import com.mrtt.client.DnsRulesConfig
import com.mrtt.client.LocalDns
import com.mrtt.client.MainActivity
import com.mrtt.client.NetworkDns
import com.mrtt.client.SettingsStore
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.launch
import java.util.UUID

private enum class DnsRulesDialog { Blocked, Allowed, Apps, CustomList, DomainDns, AppDns, PlainDns }

/** Блокировка рекламы и отдельный DNS (правила — DnsRules). */
@Composable
internal fun DnsRulesPane(apps: List<AppItem>, onBack: () -> Unit) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val config by remember { DnsRules.load(context); DnsRules.config }.collectAsStateWithLifecycle()
    val localActive by LocalDns.active.collectAsStateWithLifecycle()
    val lists = remember { AdLists(context) }
    var listsVersion by remember { mutableIntStateOf(0) }
    var updating by remember { mutableStateOf(false) }
    var note by remember { mutableStateOf<String?>(null) }
    var dialog by remember { mutableStateOf<DnsRulesDialog?>(null) }
    val privateDns = remember(config) { NetworkDns.strictPrivateDns(context) }
    val muted = MaterialTheme.colorScheme.onSurfaceVariant

    fun change(update: (DnsRulesConfig) -> DnsRulesConfig) {
        scope.launch { DnsRules.update(context, update) }
    }

    fun refreshLists(force: Boolean) {
        if (updating) return
        updating = true
        note = null
        scope.launch {
            try {
                val failed = lists.update(force)
                note = if (failed.isEmpty()) null else "Не удалось загрузить: ${failed.joinToString()}"
            } catch (e: CancellationException) { throw e }
            catch (e: Exception) { note = "Ошибка: ${e.message}" }
            finally {
                updating = false
                listsVersion++
            }
        }
    }

    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp, vertical = 8.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            IconButton(onClick = onBack) { Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "Назад к маршрутам") }
            Text("Реклама и DNS", style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.SemiBold)
        }
        if (privateDns != null && config.active) {
            Text("В Android включён «Персональный DNS» ($privateDns). Пока он задан вручную, правила ниже не действуют: " +
                "поставьте в настройках сети «Автоматически» или «Выключен».",
                style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.error)
        }

        AppSectionCard(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            RuleSwitch("Блокировать рекламу", "Не открывает домены рекламы и слежки. Работает в режиме VPN", config.adBlock) { on ->
                scope.launch {
                    DnsRules.update(context) { it.copy(adBlock = on) }
                    if (on) refreshLists(false)
                }
            }
            if (config.adBlock) {
                key(listsVersion) {
                    AdLists.sources(config).forEach { source ->
                        val custom = source.id in config.customLists
                        Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                            Checkbox(checked = source.id in config.lists, enabled = !updating, onCheckedChange = { on ->
                                scope.launch {
                                    DnsRules.update(context) { it.copy(lists = if (on) it.lists + source.id else it.lists - source.id) }
                                    if (on) refreshLists(false)
                                }
                            })
                            Column(Modifier.weight(1f)) {
                                Text(source.title, maxLines = 1, overflow = TextOverflow.Ellipsis)
                                Text(if (lists.installed(source.id)) "${lists.ruleCount(source.id)} доменов" else "Не загружен",
                                    style = MaterialTheme.typography.labelMedium, color = muted)
                            }
                            if (custom) RemoveButton(enabled = !updating) {
                                scope.launch {
                                    DnsRules.update(context) { it.copy(lists = it.lists - source.id, customLists = it.customLists - source.id) }
                                    lists.remove(source.id)
                                }
                            }
                        }
                    }
                }
                if (updating) LinearProgressIndicator(Modifier.fillMaxWidth())
                note?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.error) }
                Row {
                    TextButton(onClick = { refreshLists(true) }, enabled = !updating) { Text("Обновить") }
                    TextButton(onClick = { dialog = DnsRulesDialog.CustomList }, enabled = !updating) { Text("Свой список") }
                }
                HorizontalDivider()
                TextButton(onClick = { dialog = DnsRulesDialog.Blocked }) { Text("Блокировать ещё: ${config.blocked.size}") }
                TextButton(onClick = { dialog = DnsRulesDialog.Allowed }) { Text("Никогда не блокировать: ${config.allowed.size}") }
                if (DnsRules.appsSupported) {
                    MrttChoice("Для приложений", config.appMode.name, listOf(
                        AdBlockApps.ALL.name to "Для всех",
                        AdBlockApps.ONLY.name to "Только для выбранных",
                        AdBlockApps.EXCEPT.name to "Кроме выбранных",
                    )) { mode -> change { it.copy(appMode = AdBlockApps.valueOf(mode)) } }
                    if (config.appMode != AdBlockApps.ALL) {
                        TextButton(onClick = { dialog = DnsRulesDialog.Apps }) { Text("Выбрано приложений: ${config.apps.size}") }
                    }
                }
            }
        }

        AppSectionCard(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("DNS для сайтов", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
            Text("Домен и его поддомены спрашиваются у выбранного сервера", style = MaterialTheme.typography.bodyMedium, color = muted)
            config.domainDns.forEach { (domain, dns) ->
                RuleRow(domain, dnsTitle(dns)) { change { it.copy(domainDns = it.domainDns - domain) } }
            }
            TextButton(onClick = { dialog = DnsRulesDialog.DomainDns }) { Text("Добавить сайт") }
        }

        if (DnsRules.appsSupported) AppSectionCard(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Text("DNS для приложений", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
            Text("Правило для сайта важнее правила для приложения", style = MaterialTheme.typography.bodyMedium, color = muted)
            config.appDns.forEach { (name, dns) ->
                RuleRow(apps.find { it.packageName == name }?.name ?: name, dnsTitle(dns)) { change { it.copy(appDns = it.appDns - name) } }
            }
            TextButton(onClick = { dialog = DnsRulesDialog.AppDns }) { Text("Добавить приложение") }
        }

        AppSectionCard(verticalArrangement = Arrangement.spacedBy(4.dp)) {
            RuleSwitch("Работать без подключения", when {
                localActive -> "Сейчас работает: через сервер ничего не идёт"
                config.withoutVpn && !config.active -> "Включите блокировку или добавьте правило DNS"
                config.withoutVpn -> "Включится, когда MRTT отключён и нет другого VPN"
                else -> "Те же правила, когда MRTT отключён. Android покажет значок VPN"
            }, config.withoutVpn) { on ->
                val activity = context as? MainActivity ?: MainActivity.currentActivity
                if (!on) change { it.copy(withoutVpn = false) }
                else if (activity != null) activity.prepareVpnThen { change { it.copy(withoutVpn = true) } }
            }
            if (config.withoutVpn) {
                TextButton(onClick = { dialog = DnsRulesDialog.PlainDns }) { Text("Обычный DNS: ${dnsTitle(config.plainDns)}") }
            }
        }
    }

    val close = { dialog = null }
    when (dialog) {
        null -> Unit
        DnsRulesDialog.Blocked -> DomainListDialog("Блокировать ещё", config.blocked, close) { domains -> change { it.copy(blocked = domains) } }
        DnsRulesDialog.Allowed -> DomainListDialog("Никогда не блокировать", config.allowed, close) { domains -> change { it.copy(allowed = domains) } }
        DnsRulesDialog.Apps -> AppPickerDialog(apps, config.apps, close) { selected -> change { it.copy(apps = selected) } }
        DnsRulesDialog.CustomList -> CustomListDialog(close) { url ->
            val id = UUID.randomUUID().toString()
            scope.launch {
                DnsRules.update(context) { it.copy(customLists = it.customLists + (id to url), lists = it.lists + id) }
                refreshLists(false)
            }
        }
        DnsRulesDialog.DomainDns -> DnsRuleDialog("DNS для сайта", close, target = { value, onChange ->
            OutlinedTextField(value, onChange, label = { Text("Домен") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        }, normalize = DnsRules::normalizeDomain) { domain, dns -> change { it.copy(domainDns = it.domainDns + (domain to dns)) } }
        DnsRulesDialog.AppDns -> DnsRuleDialog("DNS для приложения", close, target = { value, onChange ->
            AppList(apps, setOf(value), Modifier.heightIn(max = 260.dp), onChange)
        }, normalize = { it.takeIf(String::isNotEmpty) }) { name, dns -> change { it.copy(appDns = it.appDns + (name to dns)) } }
        DnsRulesDialog.PlainDns -> DnsRuleDialog("Обычный DNS", close, initial = config.plainDns, operator = true,
            target = { _, _ -> }, normalize = { it }) { _, dns -> change { it.copy(plainDns = dns) } }
    }
}

private fun dnsTitle(code: String): String = dnsOptions.firstOrNull { it.first == code }?.second ?: code.substringAfter(':')

@Composable
private fun RuleSwitch(title: String, summary: String, value: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
        Column(Modifier.weight(1f)) {
            Text(title, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
            Text(summary, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Switch(checked = value, onCheckedChange = onChange)
    }
}

@Composable
private fun RemoveButton(enabled: Boolean = true, onClick: () -> Unit) {
    IconButton(onClick = onClick, enabled = enabled) { Icon(Icons.Default.Close, contentDescription = "Удалить", modifier = Modifier.size(18.dp)) }
}

@Composable
private fun RuleRow(title: String, summary: String, onRemove: () -> Unit) {
    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f)) {
            Text(title, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text(summary, style = MaterialTheme.typography.labelMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        RemoveButton(onClick = onRemove)
    }
}

@Composable
private fun DomainListDialog(title: String, domains: List<String>, onClose: () -> Unit, onSave: (List<String>) -> Unit) {
    var input by remember { mutableStateOf(domains.joinToString("\n")) }
    val lines = input.split('\n', ',', ' ').filter(String::isNotBlank)
    val bad = lines.firstOrNull { DnsRules.normalizeDomain(it) == null }
    MrttDialog(onDismissRequest = onClose, title = { Text(title) }, text = {
        OutlinedTextField(input, { input = it.take(200_000) }, label = { Text("Домены, по одному на строку") },
            supportingText = { Text(if (bad == null) "Поддомены входят сами" else "Не похоже на домен: ${bad.take(60)}") },
            isError = bad != null, minLines = 4, maxLines = 10, modifier = Modifier.fillMaxWidth())
    }, confirmButton = {
        Button(enabled = bad == null, onClick = {
            onSave(lines.mapNotNull(DnsRules::normalizeDomain).distinct())
            onClose()
        }) { Text("Сохранить") }
    }, dismissButton = { TextButton(onClick = onClose) { Text("Отмена") } })
}

@Composable
private fun CustomListDialog(onClose: () -> Unit, onAdd: (String) -> Unit) {
    var url by remember { mutableStateOf("") }
    val valid = url.trim().startsWith("https://", ignoreCase = true) &&
        runCatching { java.net.URI(url.trim()).host != null }.getOrDefault(false)
    MrttDialog(onDismissRequest = onClose, title = { Text("Свой список") }, text = {
        OutlinedTextField(url, { url = it.take(1000) }, label = { Text("Ссылка https://") }, singleLine = true,
            supportingText = { Text("Формат AdGuard, hosts или по домену на строку") }, modifier = Modifier.fillMaxWidth())
    }, confirmButton = {
        Button(enabled = valid, onClick = { onAdd(url.trim()); onClose() }) { Text("Добавить") }
    }, dismissButton = { TextButton(onClick = onClose) { Text("Отмена") } })
}

@Composable
private fun AppPickerDialog(apps: List<AppItem>, selected: Set<String>, onClose: () -> Unit, onSave: (Set<String>) -> Unit) {
    var chosen by remember { mutableStateOf(selected) }
    MrttDialog(onDismissRequest = onClose, title = { Text("Приложения") }, text = {
        AppList(apps, chosen, Modifier.heightIn(max = 420.dp)) { chosen = if (it in chosen) chosen - it else chosen + it }
    }, confirmButton = {
        Button(onClick = { onSave(chosen); onClose() }) { Text("Сохранить") }
    }, dismissButton = { TextButton(onClick = onClose) { Text("Отмена") } })
}

/** Приложения с поиском; системные видны только по поиску. */
@Composable
private fun AppList(apps: List<AppItem>, selected: Set<String>, modifier: Modifier, onClick: (String) -> Unit) {
    var query by remember { mutableStateOf("") }
    val initial = remember { selected }
    val shown = remember(apps, query) {
        apps.filter { app ->
            if (query.isBlank()) !app.isSystem || app.packageName in initial
            else app.name.contains(query, ignoreCase = true) || app.packageName.contains(query, ignoreCase = true)
        }.sortedByDescending { it.packageName in initial }
    }
    Column {
        OutlinedTextField(query, { query = it }, label = { Text("Поиск") }, singleLine = true, modifier = Modifier.fillMaxWidth())
        LazyColumn(modifier) {
            items(shown, key = { it.packageName }) { app -> AppRow(app, app.packageName in selected) { onClick(app.packageName) } }
        }
    }
}

/** Выбор цели правила и сервера DNS для неё. */
@Composable
private fun DnsRuleDialog(
    title: String,
    onClose: () -> Unit,
    initial: String = "yandex",
    operator: Boolean = false,
    target: @Composable (String, (String) -> Unit) -> Unit,
    normalize: (String) -> String?,
    onSave: (String, String) -> Unit,
) {
    var value by remember { mutableStateOf("") }
    var preset by remember { mutableStateOf(if (dnsOptions.any { it.first == initial }) initial else "custom") }
    var custom by remember { mutableStateOf(if (preset == "custom") initial.substringAfter(':') else "") }
    val address = SettingsStore.normalizeCustomDns(custom)
    val key = normalize(value)
    MrttDialog(onDismissRequest = onClose, title = { Text(title) }, text = {
        target(value) { value = it }
        MrttChoice("Сервер DNS", preset, dnsOptions.filter { operator || it.first != "operator" }) { preset = it }
        if (preset == "custom") {
            OutlinedTextField(custom, { custom = it.take(2048) }, label = { Text("Адреса DNS") },
                supportingText = { Text("IP, udp://, tcp://, tls:// или https://. Несколько адресов через запятую.") },
                modifier = Modifier.fillMaxWidth())
        }
    }, confirmButton = {
        Button(enabled = key != null && (preset != "custom" || address.isNotBlank()), onClick = {
            onSave(checkNotNull(key), if (preset == "custom") "custom:$address" else preset)
            onClose()
        }) { Text("Сохранить") }
    }, dismissButton = { TextButton(onClick = onClose) { Text("Отмена") } })
}
