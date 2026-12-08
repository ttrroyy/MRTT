package com.mrtt.client.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.horizontalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.NetworkCheck
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Edit
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.Button
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.text.PlatformTextStyle
import com.mrtt.client.PeerAddress
import com.mrtt.client.ConnectionProfile
import com.mrtt.client.ProfilesStore
import android.widget.Toast
import org.json.JSONObject
import java.net.HttpURLConnection
import java.net.URL
import java.net.URLEncoder
import java.security.MessageDigest
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec
import com.mrtt.client.SettingsStore
import kotlinx.coroutines.launch
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.first
import org.json.JSONArray
import java.util.zip.ZipInputStream
import java.util.zip.ZipOutputStream
import java.util.zip.ZipEntry
import com.mrtt.client.ProfileGroup
import com.mrtt.client.ProfileSubscription
import java.util.UUID
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.material.icons.filled.MoreVert
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.size
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.foundation.BorderStroke
import androidx.compose.material.icons.filled.QrCodeScanner
import androidx.compose.material3.ButtonDefaults
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.material.icons.filled.FileOpen
import androidx.compose.material.icons.filled.ContentCopy
import androidx.compose.material3.IconButton
import androidx.compose.material.icons.filled.Info
import androidx.compose.material3.FilterChip
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.material.SwipeToDismiss
import androidx.compose.material.DismissValue
import androidx.compose.material.DismissDirection
import androidx.compose.material.ExperimentalMaterialApi
import androidx.compose.material.icons.filled.Download
import androidx.compose.material.icons.filled.Folder
import androidx.compose.material.icons.filled.Share
import androidx.compose.material.icons.filled.RssFeed
import androidx.compose.material.rememberDismissState
import androidx.compose.foundation.gestures.detectDragGesturesAfterLongPress
import androidx.compose.foundation.layout.imePadding
import androidx.compose.material.icons.filled.SignalCellularAlt
import androidx.compose.material.icons.filled.Sort
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.platform.LocalDensity

@OptIn(ExperimentalMaterial3Api::class, ExperimentalMaterialApi::class)
@Composable
fun ProfilesTab(
    onProfileApplied: () -> Unit = {},
    importFileUri: android.net.Uri? = null,
    onImportHandled: () -> Unit = {},
    requestCreateProfile: Boolean = false,
    onCreateProfileHandled: () -> Unit = {},
    importQrText: String? = null,
    onQrHandled: () -> Unit = {},
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val profilesStore = remember { ProfilesStore(context) }
    val settingsStore = remember { SettingsStore(context) }
    // VK Teams (основной способ) работает без хешей и входа в VK.
    val vkTeamsCreds by settingsStore.vkTeamsCreds.collectAsStateWithLifecycle(initialValue = true)

    val profiles by profilesStore.profiles.collectAsStateWithLifecycle(initialValue = emptyList())
    val groups by profilesStore.groups.collectAsStateWithLifecycle(initialValue = emptyList())
    val subscriptions by profilesStore.subscriptions.collectAsStateWithLifecycle(initialValue = emptyList())

    var showMoreMenu by remember { mutableStateOf(false) }
    var showCreateSheet by remember { mutableStateOf(false) }
    var showExportSheet by remember { mutableStateOf<ConnectionProfile?>(null) }
    val sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = false)
    val snackbarHostState = remember { SnackbarHostState() }
    var groupToExport by remember { mutableStateOf<ProfileGroup?>(null) }
    val globalHashes by settingsStore.globalVkHashes.collectAsStateWithLifecycle(initialValue = "")

    LaunchedEffect(requestCreateProfile) {
        if (requestCreateProfile) {
            showCreateSheet = true
            onCreateProfileHandled()
        }
    }

    val pingResults = com.mrtt.client.PingHelper.pingResults
    val pingingState = com.mrtt.client.PingHelper.pingingState
    val pingJobs = remember { mutableMapOf<String, Job>() }

    fun pingProfile(profile: ConnectionProfile) {
        if (pingingState[profile.id] == true) return
        pingingState[profile.id] = true
        pingJobs[profile.id] = scope.launch {
            try {
                // Resolve effective hashes: use global if profile says so
                val effectiveHashes = if (profile.useGlobalHashes) globalHashes.ifEmpty { profile.vkHashes } else profile.vkHashes
                val profileWithHashes = profile.copy(vkHashes = effectiveHashes)
                val result = com.mrtt.client.PingHelper.measurePing(context, profileWithHashes)
                pingResults[profile.id] = result
            } finally {
                pingingState[profile.id] = false
                pingJobs.remove(profile.id)
            }
        }
    }

    // Проверка соединения отдельного профиля (кнопка на карточке). Лист с
    // подробностями открывается сразу и обновляется по ходу проверки.
    var diagProfileId by rememberSaveable { mutableStateOf<String?>(null) }

    fun checkProfile(profile: ConnectionProfile) {
        diagProfileId = profile.id
        if (com.mrtt.client.ProfileDiagnostics.isRunning(profile.id)) return
        val effectiveHashes = if (profile.useGlobalHashes) globalHashes.ifEmpty { profile.vkHashes } else profile.vkHashes
        // Не rememberCoroutineScope: уход с вкладки не должен обрывать проверку.
        com.mrtt.client.TunnelManager.scope.launch {
            val rtt = com.mrtt.client.ProfileDiagnostics.run(context, profile, effectiveHashes)
            withContext(Dispatchers.Main) { pingResults[profile.id] = rtt }
        }
    }

    fun pingAllProfiles(list: List<ConnectionProfile>) {
        list.forEach { pingProfile(it) }
    }

    fun cancelPings() {
        pingJobs.values.toList().forEach { it.cancel() }
        pingJobs.clear()
        profiles.forEach { pingingState[it.id] = false }
    }

    val exportZipLauncher = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/zip")) { uri ->
        if (uri != null) {
            scope.launch {
                try {
                    withContext(Dispatchers.IO) {
                        val jsonArray = JSONArray()
                        profiles.forEach { p ->
                            val obj = JSONObject()
                            obj.put("protocol", "mrtt")
                            obj.put("id", p.id)
                            obj.put("name", p.name)
                            obj.put("peer", p.peer)
                            obj.put("vkHashes", p.vkHashes)
                            obj.put("workersPerHash", p.workersPerHash)
                            obj.put("listenPort", p.listenPort)
                            obj.put("password", p.password)
                            val groupName = groups.find { it.id == p.groupId }?.name ?: ""
                            obj.put("groupName", groupName)
                            jsonArray.put(obj)
                        }
                        context.contentResolver.openOutputStream(uri)?.use { os ->
                            ZipOutputStream(os).use { zos ->
                                val entry = ZipEntry("profiles.json")
                                zos.putNextEntry(entry)
                                zos.write(jsonArray.toString().toByteArray(Charsets.UTF_8))
                                zos.closeEntry()
                            }
                        }
                    }
                    Toast.makeText(context, "Профили успешно экспортированы", Toast.LENGTH_SHORT).show()
                } catch (e: Exception) {
                    Toast.makeText(context, "Ошибка экспорта: ${e.message}", Toast.LENGTH_LONG).show()
                }
            }
        }
    }

    val exportJsonLauncher = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/json")) { uri ->
        if (uri != null) {
            scope.launch {
                try {
                    withContext(Dispatchers.IO) {
                        val jsonArray = JSONArray()
                        val profilesToExport = if (groupToExport != null) profiles.filter { it.groupId == groupToExport!!.id } else profiles
                        profilesToExport.forEach { p ->
                            val obj = JSONObject()
                            obj.put("id", p.id)
                            obj.put("name", p.name)
                            obj.put("peer", p.peer)
                            obj.put("vkHashes", p.vkHashes)
                            obj.put("workersPerHash", p.workersPerHash)
                            obj.put("listenPort", p.listenPort)
                            obj.put("password", p.password)
                            jsonArray.put(obj)
                        }
                        context.contentResolver.openOutputStream(uri)?.use { os ->
                            val output = if (groupToExport != null) {
                                val rootObj = JSONObject()
                                rootObj.put("subscriptionName", groupToExport!!.name)
                                rootObj.put("profiles", jsonArray)
                                rootObj.toString(4)
                            } else {
                                jsonArray.toString(4)
                            }
                            os.write(output.toByteArray(Charsets.UTF_8))
                        }
                    }
                    Toast.makeText(context, "Папка успешно экспортирована", Toast.LENGTH_SHORT).show()
                } catch (e: Exception) {
                    Toast.makeText(context, "Ошибка экспорта: ${e.message}", Toast.LENGTH_LONG).show()
                } finally {
                    groupToExport = null
                }
            }
        } else {
            groupToExport = null
        }
    }

    val importZipLauncher = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri != null) {
            scope.launch {
                try {
                    var importedCount = 0
                    withContext(Dispatchers.IO) {
                        context.contentResolver.openInputStream(uri)?.use { inputStream ->
                            ZipInputStream(inputStream).use { zis ->
                                var entry = zis.nextEntry
                                while (entry != null) {
                                    if (entry.name.endsWith(".json")) {
                                        val content = zis.bufferedReader(Charsets.UTF_8).readText()
                                        val jsonArray = JSONArray(content)
                                        val localGroupsCache = mutableMapOf<String, String>()

                                        for (i in 0 until jsonArray.length()) {
                                            val obj = jsonArray.getJSONObject(i)
                                            val name = obj.optString("name", "Imported")
                                            val peer = obj.optString("peer", "")
                                            val vkHashes = obj.optString("vkHashes", "")
                                            val workers = obj.optInt("workersPerHash", 9)
                                            val port = obj.optInt("listenPort", 9000)
                                            val pass = obj.optString("password", "")
                                            val groupName = obj.optString("groupName", "")
                                            
                                            val targetGroupId = if (groupName.isNotBlank()) {
                                                localGroupsCache.getOrPut(groupName.trim().lowercase()) {
                                                    profilesStore.resolveGroupIdForImport(groupName)
                                                }
                                            } else {
                                                ""
                                            }
                                            
                                            profilesStore.createProfile(name, peer, vkHashes, workers, port, pass, targetGroupId)
                                            importedCount++
                                        }
                                        break
                                    }
                                    entry = zis.nextEntry
                                }
                            }
                        }
                    }
                    Toast.makeText(context, "Импортировано профилей: $importedCount", Toast.LENGTH_SHORT).show()
                } catch (e: Exception) {
                    Toast.makeText(context, "Ошибка импорта: ${e.message}", Toast.LENGTH_LONG).show()
                }
            }
        }
    }

    val sortByPing by settingsStore.sortProfilesByPing.collectAsStateWithLifecycle(initialValue = false)
    val displayProfiles = remember(profiles, pingResults.toMap(), sortByPing) {
        if (sortByPing) {
            profiles.sortedWith(compareBy<ConnectionProfile> {
                val ping = pingResults[it.id]
                if (ping != null && ping >= 0) ping else Long.MAX_VALUE
            }.thenBy { it.name })
        } else {
            profiles
        }
    }
    val currentPeer by settingsStore.peer.collectAsStateWithLifecycle(initialValue = "")
    val currentHashes by settingsStore.vkHashes.collectAsStateWithLifecycle(initialValue = "")
    val currentWorkers by settingsStore.workersPerHash.collectAsStateWithLifecycle(initialValue = 9)
    val currentPort by settingsStore.listenPort.collectAsStateWithLifecycle(initialValue = 9000)
    val currentPassword by settingsStore.connectionPassword.collectAsStateWithLifecycle(initialValue = "")
    val currentProfileId by settingsStore.currentProfileId.collectAsStateWithLifecycle(initialValue = "")

    var editorVisible by rememberSaveable { mutableStateOf(false) }
    var editingProfileId by rememberSaveable { mutableStateOf<String?>(null) }
    var nameInput by rememberSaveable { mutableStateOf("") }
    var peerInput by rememberSaveable { mutableStateOf("") }
    var hashesInput by rememberSaveable { mutableStateOf("") }
    var workersInput by rememberSaveable { mutableStateOf("9") }
    var portInput by rememberSaveable { mutableStateOf("9000") }
    var passwordInput by rememberSaveable { mutableStateOf("") }
    var useGlobalHashesInput by rememberSaveable { mutableStateOf(true) }
    // DNS профиля: "" — как в настройках; custom — свои IP в отдельном поле.
    var goDnsInput by rememberSaveable { mutableStateOf("") }
    var goDnsCustomInput by rememberSaveable { mutableStateOf("") }
    var mdttDnsInput by rememberSaveable { mutableStateOf("") }
    var mdttDnsCustomInput by rememberSaveable { mutableStateOf("") }
    var showGroupManagement by rememberSaveable { mutableStateOf(false) }
    var showAddSubscriptionDialog by rememberSaveable { mutableStateOf(false) }
    var savingSubscription by remember { mutableStateOf(false) }
    var refreshingSubId by remember { mutableStateOf<String?>(null) }
    var deleteSubTarget by remember { mutableStateOf<ProfileSubscription?>(null) }
    var selectedFilterGroup by rememberSaveable { mutableStateOf<String?>(null) }
    var moveToGroupTarget by rememberSaveable { mutableStateOf<ConnectionProfile?>(null) }
    var deleteTarget by rememberSaveable { mutableStateOf<ConnectionProfile?>(null) }
    var pendingDeletes by remember { mutableStateOf(setOf<String>()) }
    var scannedProfile by remember { mutableStateOf<ConnectionProfile?>(null) }
    var scannedMultipleProfiles by remember { mutableStateOf<ParsedSubscription?>(null) }
    val scanQr = rememberQrScanner { contents ->
        val parsed = parseMultipleConfigs(contents)
        when {
            parsed == null -> Toast.makeText(context, "Неверный формат QR-кода", Toast.LENGTH_LONG).show()
            parsed.profiles.size == 1 -> scannedProfile = parsed.profiles.first()
            else -> scannedMultipleProfiles = parsed
        }
    }
    LaunchedEffect(importQrText) {
        val text = importQrText ?: return@LaunchedEffect
        val parsed = parseMultipleConfigs(text)
        when {
            parsed == null -> Toast.makeText(context, "Неверный формат QR-кода", Toast.LENGTH_LONG).show()
            parsed.profiles.size == 1 -> scannedProfile = parsed.profiles.first()
            else -> scannedMultipleProfiles = parsed
        }
        if (parsed != null && parsed.profiles.all { it.importedBinding == null } && text.trim().startsWith("mrtt://", ignoreCase = true)) {
            Toast.makeText(context, "Профиль MRTT 1.0 импортирован. Для подключения нужно обновить сервер.", Toast.LENGTH_LONG).show()
        }
        onQrHandled()
    }
    var showFormatsInfoDialog by rememberSaveable { mutableStateOf(false) }
    var deviceStatuses by remember { mutableStateOf<Map<String, ProfileDeviceStatus>>(emptyMap()) }
    var unbindTarget by remember { mutableStateOf<ConnectionProfile?>(null) }
    var unbindOnlyCurrent by remember { mutableStateOf(true) }
    val savedServerDtlsPort by settingsStore.serverDtlsPort.collectAsStateWithLifecycle(initialValue = 56000)
    val savedManualPortsEnabled by settingsStore.manualPortsEnabled.collectAsStateWithLifecycle(initialValue = false)

    val subscriptionGroupIds = remember(subscriptions) {
        subscriptions.mapNotNull { it.groupId.takeIf { id -> id.isNotBlank() } }.toSet()
    }
    val isSubscriptionFilter = selectedFilterGroup != null && subscriptionGroupIds.contains(selectedFilterGroup)
    val visibleSubscriptions = remember(subscriptions, selectedFilterGroup) {
        when (selectedFilterGroup) {
            null -> subscriptions
            else -> subscriptions.filter { it.groupId == selectedFilterGroup }
        }
    }

    val visibleProfiles = remember(displayProfiles, pendingDeletes, selectedFilterGroup) {
        displayProfiles.filterNot { pendingDeletes.contains(it.id) }.filter {
            if (selectedFilterGroup == null) true
            else it.groupId == selectedFilterGroup
        }
    }

    val density = LocalDensity.current
    val spacingPx = with(density) { 12.dp.toPx() }

    var draggingList by remember { mutableStateOf(emptyList<ConnectionProfile>()) }
    var isDragging by remember { mutableStateOf(false) }
    var draggedIndex by remember { mutableStateOf<Int?>(null) }
    var dragOffset by remember { mutableStateOf(0f) }
    val itemHeights = remember { mutableMapOf<String, Int>() }

    LaunchedEffect(visibleProfiles, isDragging) {
        if (!isDragging) {
            draggingList = visibleProfiles
        }
    }

    // Лаунчер системного выборщика файлов
    val filePickerLauncher = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.GetContent()
    ) { uri ->
        if (uri != null) {
            try {
                val text = context.contentResolver.openInputStream(uri)?.bufferedReader()?.readText() ?: ""
                val parsed = parseMultipleConfigs(text)
                if (parsed != null) {
                    if (parsed.profiles.size == 1) {
                        scannedProfile = parsed.profiles.first()
                    } else {
                        scannedMultipleProfiles = parsed
                    }
                } else {
                    Toast.makeText(context, "Неверный формат файла", Toast.LENGTH_LONG).show()
                }
            } catch (e: Exception) {
                Toast.makeText(context, "Ошибка чтения файла: ${e.message}", Toast.LENGTH_SHORT).show()
            }
        }
    }

    // Автообработка URI если приложение открыли через файл
    LaunchedEffect(importFileUri) {
        val uri = importFileUri ?: return@LaunchedEffect
        try {
            val text = context.contentResolver.openInputStream(uri)?.bufferedReader()?.readText() ?: ""
            val parsed = parseMultipleConfigs(text)
            if (parsed != null) {
                if (parsed.profiles.size == 1) {
                    scannedProfile = parsed.profiles.first()
                } else {
                    scannedMultipleProfiles = parsed
                }
            } else {
                Toast.makeText(context, "Неверный формат файла", Toast.LENGTH_LONG).show()
            }
        } catch (e: Exception) {
            Toast.makeText(context, "Ошибка чтения файла: ${e.message}", Toast.LENGTH_SHORT).show()
        }
        onImportHandled()
    }

    LaunchedEffect(profiles) {
        val androidId = android.provider.Settings.Secure.getString(context.contentResolver, android.provider.Settings.Secure.ANDROID_ID) ?: "unknown"
        val dtlsPort = if (savedManualPortsEnabled) savedServerDtlsPort else 56000
        while (true) {
            profiles.forEach { profile ->
                if (profile.password.isNotBlank() && profile.peer.isNotBlank()) {
                    launch {
                        val status = fetchProfileStatus(profile.peer, dtlsPort, profile.password, androidId)
                        if (status != null) {
                            deviceStatuses = deviceStatuses + (profile.id to status)
                        } else {
                            deviceStatuses = deviceStatuses + (profile.id to ProfileDeviceStatus(isError = true))
                        }
                    }
                }
            }
            kotlinx.coroutines.delay(8000)
        }
    }

    fun openEditor(profile: ConnectionProfile? = null) {
        editingProfileId = profile?.id
        nameInput = profile?.name ?: ""
        peerInput = profile?.peer ?: currentPeer
        hashesInput = profile?.vkHashes ?: currentHashes
        workersInput = (profile?.workersPerHash ?: currentWorkers).toString()
        portInput = (profile?.listenPort ?: currentPort).toString()
        portInput = (profile?.listenPort ?: currentPort).toString()
        passwordInput = profile?.password ?: currentPassword
        useGlobalHashesInput = profile?.useGlobalHashes ?: true
        profileDnsChoice(profile?.goDns.orEmpty()).let { (choice, custom) -> goDnsInput = choice; goDnsCustomInput = custom }
        profileDnsChoice(profile?.mdttDns.orEmpty()).let { (choice, custom) -> mdttDnsInput = choice; mdttDnsCustomInput = custom }
        editorVisible = true
    }

    fun saveEditor() {
        if (!editorVisible) return
        editorVisible = false
        
        val name = nameInput.trim()
        val peer = peerInput.trim()
        val hashes = hashesInput.trim()
        val workers = workersInput.toIntOrNull()?.coerceIn(1, SettingsStore.MAX_TOTAL_WORKERS) ?: 9
        val port = portInput.toIntOrNull()?.coerceIn(1, 65535) ?: 9000
        val password = passwordInput
        
        if (name.isBlank() || peer.isBlank() || password.isBlank()) {
            editorVisible = true // Revert if validation fails
            return
        }

        val currentEditId = editingProfileId
        val useGlobal = useGlobalHashesInput
        val goDns = profileDnsValue(goDnsInput, goDnsCustomInput)
        val mdttDns = profileDnsValue(mdttDnsInput, mdttDnsCustomInput)
        scope.launch {
            if (currentEditId == null) {
                val p = profilesStore.createProfile(name, peer, hashes, workers, port, password, "")
                profilesStore.saveProfile(p.copy(useGlobalHashes = useGlobal, goDns = goDns, mdttDns = mdttDns))
            } else {
                val existingProfile = profiles.firstOrNull { it.id == currentEditId }
                val existingTraffic = existingProfile?.trafficMb ?: 0.0
                val existingGroupId = existingProfile?.groupId ?: ""
                profilesStore.saveProfile(
                    ConnectionProfile(
                        id = currentEditId,
                        name = name,
                        peer = peer,
                        vkHashes = hashes,
                        workersPerHash = workers,
                        listenPort = port,
                        password = password,
                        trafficMb = existingTraffic,
                        groupId = existingGroupId,
                        useGlobalHashes = useGlobal,
                        // Ключ диагностики привязан к серверу: сменили сервер —
                        // старый ключ больше не подходит.
                        diagKey = existingProfile?.diagKey?.takeIf {
                            PeerAddress.host(existingProfile.peer).equals(PeerAddress.host(peer), ignoreCase = true)
                        } ?: "",
                        goDns = goDns,
                        mdttDns = mdttDns,
                    )
                )
                // Профиль уже выбран: его DNS действуют со следующего подключения.
                if (settingsStore.currentProfileId.first() == currentEditId) settingsStore.saveProfileDns(goDns, mdttDns)
            }
        }
    }

    if (editorVisible) {
        AlertDialog(
            onDismissRequest = { editorVisible = false },
            properties = androidx.compose.ui.window.DialogProperties(decorFitsSystemWindows = false),
            modifier = Modifier.imePadding(),
            title = { Text(if (editingProfileId == null) "Новый профиль" else "Редактировать профиль") },
            text = {
                Column(
                    verticalArrangement = Arrangement.spacedBy(10.dp),
                    modifier = Modifier.verticalScroll(rememberScrollState())
                ) {
                    OutlinedTextField(value = nameInput, onValueChange = { nameInput = it }, label = { Text("Название") }, singleLine = true)
                    OutlinedTextField(value = peerInput, onValueChange = { peerInput = it }, label = { Text("Peer") }, singleLine = true)
                    
                    
                    OutlinedTextField(
                        value = workersInput,
                        onValueChange = { workersInput = it.filter(Char::isDigit) },
                        label = { Text("Потоки") },
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number),
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                    OutlinedTextField(value = passwordInput, onValueChange = { passwordInput = it }, label = { Text("Пароль") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    MrttChoice("DNS", goDnsInput, listOf("" to "Как в настройках", "yandex" to "Яндекс",
                        "cloudflare" to "Cloudflare", "google" to "Google", "operator" to "Оператор", "custom" to "Свой DNS")) { goDnsInput = it }
                    if (goDnsInput == "custom") OutlinedTextField(value = goDnsCustomInput, onValueChange = { goDnsCustomInput = it },
                        label = { Text("IP-адреса DNS через запятую") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    Text("Через этот DNS приложение находит адреса VK.", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                    MrttChoice("DNS для MDTT", mdttDnsInput, listOf("" to "Как в настройках", "operator" to "Оператор",
                        "yandex" to "Яндекс", "google" to "Google", "cloudflare" to "Cloudflare", "custom" to "Свой")) { mdttDnsInput = it }
                    if (mdttDnsInput == "custom") OutlinedTextField(value = mdttDnsCustomInput, onValueChange = { mdttDnsCustomInput = it },
                        label = { Text("IP-адреса DNS через запятую") }, singleLine = true, modifier = Modifier.fillMaxWidth())
                    Text("Через эти DNS-серверы MDTT получает TURN. «Оператор» — DNS вашей сети.", style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant)
                }
            },
            confirmButton = {
                TextButton(onClick = { saveEditor() }) { Text("Сохранить") }
            },
            dismissButton = {
                TextButton(onClick = { editorVisible = false }) { Text("Отмена") }
            }
        )
    }

    if (showAddSubscriptionDialog) {
        AddSubscriptionDialog(
            saving = savingSubscription,
            onDismiss = { if (!savingSubscription) showAddSubscriptionDialog = false },
            onConfirm = { url ->
                savingSubscription = true
                scope.launch {
                    val result = profilesStore.addSubscription(url)
                    savingSubscription = false
                    result.fold(
                        onSuccess = {
                            Toast.makeText(context, "Подписка «${it.name}» добавлена", Toast.LENGTH_SHORT).show()
                            selectedFilterGroup = it.groupId.ifBlank { selectedFilterGroup }
                            showAddSubscriptionDialog = false
                        },
                        onFailure = { e ->
                            Toast.makeText(context, "Ошибка: ${e.message}", Toast.LENGTH_LONG).show()
                        }
                    )
                }
            }
        )
    }

    deleteSubTarget?.let { sub ->
        DeleteSubscriptionDialog(
            sub = sub,
            onDismiss = { deleteSubTarget = null },
            onConfirm = {
                scope.launch {
                    profilesStore.deleteSubscription(sub.id)
                    if (selectedFilterGroup == sub.groupId) selectedFilterGroup = null
                    deleteSubTarget = null
                    Toast.makeText(context, "Подписка удалена", Toast.LENGTH_SHORT).show()
                }
            }
        )
    }

    if (showGroupManagement) {
        GroupManagementDialog(
            groups = groups,
            subscriptionGroupIds = subscriptionGroupIds,
            profilesStore = profilesStore,
            onDismissRequest = { showGroupManagement = false },
            onExportGroup = { group ->
                showGroupManagement = false
                groupToExport = group
                exportJsonLauncher.launch("${group.name}.json")
            }
        )
    }

    if (moveToGroupTarget != null) {
        MoveToGroupDialog(
            profile = moveToGroupTarget!!,
            groups = groups,
            excludedGroupIds = subscriptionGroupIds,
            onDismissRequest = { moveToGroupTarget = null },
            onGroupSelected = { groupId ->
                val target = moveToGroupTarget!!
                scope.launch {
                    try {
                        profilesStore.saveProfile(target.copy(groupId = groupId))
                    } catch (e: Exception) {
                        Toast.makeText(context, e.message ?: "Ошибка", Toast.LENGTH_LONG).show()
                    }
                }
                moveToGroupTarget = null
            }
        )
    }

    if (deleteTarget != null) {
        val target = deleteTarget!!
        AlertDialog(
            onDismissRequest = { deleteTarget = null },
            title = {
                Text(
                    text = "Удалить профиль?",
                    fontWeight = FontWeight.Bold,
                    style = MaterialTheme.typography.titleLarge
                )
            },
            text = {
                Text("Вы действительно хотите удалить профиль «${target.name}»?\n\nЭто действие нельзя будет отменить.")
            },
            confirmButton = {
                Button(
                    onClick = {
                        scope.launch { profilesStore.deleteProfile(target.id) }
                        deleteTarget = null
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error),
                    shape = RoundedCornerShape(12.dp)
                ) {
                    Text("Удалить", color = MaterialTheme.colorScheme.onError)
                }
            },
            dismissButton = {
                TextButton(onClick = { deleteTarget = null }) {
                    Text("Отмена")
                }
            }
        )
    }

    if (unbindTarget != null) {
        val target = unbindTarget!!
        AlertDialog(
            onDismissRequest = { unbindTarget = null },
            title = {
                Text(
                    text = "Отвязать устройство",
                    fontWeight = FontWeight.Bold,
                    style = MaterialTheme.typography.titleLarge
                )
            },
            text = {
                Text(
                    if (unbindOnlyCurrent) "Вы действительно хотите отвязать текущее устройство от этого профиля?"
                    else "Вы действительно хотите сбросить ВСЕ привязанные устройства от этого профиля?\n\nЭто освободит все лимиты подключения."
                )
            },
            confirmButton = {
                Button(
                    onClick = {
                        val androidId = android.provider.Settings.Secure.getString(context.contentResolver, android.provider.Settings.Secure.ANDROID_ID) ?: "unknown"
                        val deviceIdToSend = if (unbindOnlyCurrent) androidId else ""
                        val dtlsPort = if (savedManualPortsEnabled) savedServerDtlsPort else 56000
                        deviceStatuses = deviceStatuses + (target.id to (deviceStatuses[target.id] ?: ProfileDeviceStatus()).copy(isLoading = true))
                        scope.launch {
                            val success = sendUnbindRequest(target.peer, dtlsPort, target.password, deviceIdToSend)
                            if (success) {
                                Toast.makeText(context, if (unbindOnlyCurrent) "Устройство успешно отвязано!" else "Все привязки успешно сброшены!", Toast.LENGTH_SHORT).show()
                                val status = fetchProfileStatus(target.peer, dtlsPort, target.password, androidId)
                                if (status != null) {
                                    deviceStatuses = deviceStatuses + (target.id to status)
                                } else {
                                    deviceStatuses = deviceStatuses + (target.id to ProfileDeviceStatus(isError = true))
                                }
                            } else {
                                Toast.makeText(context, "Не удалось отвязать устройства", Toast.LENGTH_SHORT).show()
                                deviceStatuses = deviceStatuses + (target.id to (deviceStatuses[target.id] ?: ProfileDeviceStatus()).copy(isLoading = false))
                            }
                        }
                        unbindTarget = null
                    },
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.error),
                    shape = RoundedCornerShape(12.dp)
                ) {
                    Text(if (unbindOnlyCurrent) "Отвязать" else "Сбросить", color = MaterialTheme.colorScheme.onError)
                }
            },
            dismissButton = {
                TextButton(onClick = { unbindTarget = null }) {
                    Text("Отмена")
                }
            }
        )
    }

    if (scannedProfile != null) {
        val profile = scannedProfile!!
        AlertDialog(
            onDismissRequest = { scannedProfile = null },
            title = {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Icon(
                        imageVector = Icons.Filled.Download,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.size(24.dp)
                    )
                    Spacer(Modifier.width(8.dp))
                    Text("Импорт профиля", fontWeight = FontWeight.Bold)
                }
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        text = "Найден новый профиль для импорта!",
                        style = MaterialTheme.typography.bodyMedium,
                        fontWeight = FontWeight.SemiBold
                    )
                    
                    Surface(
                        shape = RoundedCornerShape(12.dp),
                        color = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                        modifier = Modifier.fillMaxWidth().padding(vertical = 4.dp)
                    ) {
                        Column(
                            modifier = Modifier.padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            Text("📝 Название: ${profile.name}", style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Medium)
                            Text("🌐 Сервер: ${profile.peer}", style = MaterialTheme.typography.bodyMedium)
                            Text("⚡ Потоков: ${profile.workersPerHash}", style = MaterialTheme.typography.bodyMedium)
                            val hashCount = if (profile.vkHashes.isBlank()) 0 else profile.vkHashes.trim().split(",").count { it.isNotBlank() }
                            Text("🔑 Хешей: $hashCount", style = MaterialTheme.typography.bodyMedium)
                        }
                    }

                    if (!vkTeamsCreds && profile.importedBinding == null && profile.vkHashes.isBlank()) {
                        Surface(
                            shape = RoundedCornerShape(10.dp),
                            color = MaterialTheme.colorScheme.tertiaryContainer.copy(alpha = 0.6f),
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Row(
                                modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp),
                                horizontalArrangement = Arrangement.spacedBy(8.dp),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text("⚠️", style = MaterialTheme.typography.bodyMedium)
                                Text(
                                    text = "Для подключения войдите в VK или добавьте серверную привязку в «Транспорт». ",
                                    style = MaterialTheme.typography.bodySmall,
                                    color = MaterialTheme.colorScheme.onTertiaryContainer
                                )
                            }
                        }
                    }
                    
                    Text(
                        text = "Вы хотите сохранить его в список профилей?",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
            },
            confirmButton = {
                Button(
                    onClick = {
                        scope.launch {
                            profilesStore.saveProfile(profile)
                            if (profile.importedBinding != null || profile.serverAccess.isNotBlank()) {
                                profilesStore.applyProfile(context, profile.id)
                                onProfileApplied()
                            }
                            Toast.makeText(context, "Профиль «${profile.name}» сохранен!", Toast.LENGTH_SHORT).show()
                            scannedProfile = null
                        }
                    },
                    shape = RoundedCornerShape(12.dp)
                ) {
                    Text("Сохранить")
                }
            },
            dismissButton = {
                TextButton(onClick = { scannedProfile = null }) {
                    Text("Отмена")
                }
            }
        )
    }

    if (scannedMultipleProfiles != null) {
        val parsed = scannedMultipleProfiles!!
        val list = parsed.profiles
        var folderNameInput by remember { mutableStateOf(parsed.suggestedName ?: "Новая группа") }
        val importBlocked = groups.find { it.name.equals(folderNameInput.trim(), ignoreCase = true) }
            ?.let { subscriptionGroupIds.contains(it.id) } == true
        AlertDialog(
            onDismissRequest = { scannedMultipleProfiles = null },
            icon = {
                Icon(
                    imageVector = Icons.Filled.Folder,
                    contentDescription = null,
                    tint = MaterialTheme.colorScheme.primary,
                    modifier = Modifier.size(32.dp)
                )
            },
            title = {
                Text(
                    text = "Импорт группы",
                    fontWeight = FontWeight.Bold,
                    textAlign = androidx.compose.ui.text.style.TextAlign.Center
                )
            },
            text = {
                Column(
                    verticalArrangement = Arrangement.spacedBy(16.dp),
                    modifier = Modifier.fillMaxWidth()
                ) {
                    Text(
                        text = "Найдено профилей: ${list.size}",
                        style = MaterialTheme.typography.bodyLarge,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    if (parsed.description.isNotBlank()) {
                        Text(
                            text = parsed.description,
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                    if (parsed.trafficUsedMb > 0 || parsed.trafficLimitMb > 0) {
                        val trafficLine = buildString {
                            if (parsed.trafficUsedMb > 0) append("Трафик: ${parsed.trafficUsedMb} МБ")
                            if (parsed.trafficLimitMb > 0) {
                                if (isNotEmpty()) append(" / ")
                                append("лимит ${parsed.trafficLimitMb} МБ")
                            }
                        }
                        Text(
                            text = trafficLine,
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.primary
                        )
                    }
                    val existingGroup = groups.find { it.name.equals(folderNameInput.trim(), ignoreCase = true) }
                    val isSubscriptionFolder = existingGroup != null && subscriptionGroupIds.contains(existingGroup.id)
                    if (isSubscriptionFolder) {
                        Text(
                            text = "«${existingGroup!!.name}» — папка подписки. Добавлять профили вручную нельзя.",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.error
                        )
                    } else if (existingGroup != null) {
                        Text(
                            text = "Папка «${existingGroup.name}» уже есть — старые профили в ней будут заменены.",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.error
                        )
                    }
                    OutlinedTextField(
                        value = folderNameInput,
                        onValueChange = { folderNameInput = it },
                        label = { Text("Название папки") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                }
            },
            confirmButton = {
                Button(
                    onClick = {
                        scope.launch {
                            val finalName = folderNameInput.trim()
                            if (finalName.isEmpty()) {
                                Toast.makeText(context, "Укажите название папки", Toast.LENGTH_SHORT).show()
                                return@launch
                            }
                            val targetGroup = groups.find { it.name.equals(finalName, ignoreCase = true) }
                            if (targetGroup != null && subscriptionGroupIds.contains(targetGroup.id)) {
                                Toast.makeText(context, "«$finalName» — подписка, импорт запрещён", Toast.LENGTH_LONG).show()
                                return@launch
                            }
                            try {
                                profilesStore.importProfilesToGroup(finalName, list)
                            } catch (e: Exception) {
                                Toast.makeText(context, e.message ?: "Ошибка импорта", Toast.LENGTH_LONG).show()
                                return@launch
                            }
                            val replaced = groups.any { it.name.equals(finalName, ignoreCase = true) }
                            Toast.makeText(
                                context,
                                if (replaced) "Папка «$finalName» заменена (${list.size} проф.)"
                                else "Импортировано профилей: ${list.size}",
                                Toast.LENGTH_SHORT
                            ).show()
                            scannedMultipleProfiles = null
                        }
                    },
                    enabled = !importBlocked,
                    shape = RoundedCornerShape(12.dp)
                ) {
                    Text("Импортировать")
                }
            },
            dismissButton = {
                TextButton(onClick = { scannedMultipleProfiles = null }) {
                    Text("Отмена")
                }
            }
        )
    }

    if (showFormatsInfoDialog) {
        AlertDialog(
            onDismissRequest = { showFormatsInfoDialog = false },
            title = {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    Icon(
                        imageVector = Icons.Default.Info,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.size(24.dp)
                    )
                    Text(
                        "Поддерживаемые форматы",
                        style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.Bold)
                    )
                }
            },
            text = {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .verticalScroll(rememberScrollState()),
                    verticalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Text(
                        "MRTT импортирует профили из ссылок, файлов и QR-кодов.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )

                    // 1. URI ссылки
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("1. Ссылки / QR-коды", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.Bold, color = MaterialTheme.colorScheme.primary)
                        Surface(
                            shape = RoundedCornerShape(12.dp),
                            color = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Text(
                                "mrtt://… — ссылка на конфиг, mrttsub://… — подписка",
                                style = MaterialTheme.typography.bodySmall,
                                modifier = Modifier.padding(12.dp).horizontalScroll(rememberScrollState()),
                                fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace,
                                maxLines = 1
                            )
                        }
                    }

                    // 2. Файлы
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("2. Файлы конфигурации", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.Bold, color = MaterialTheme.colorScheme.primary)
                        Text(
                            "Могут иметь любое расширение. Внутри должна быть конфигурация в виде URI-ссылки или JSON-структуры.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }

                    // 3. JSON структура
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("3. JSON структура", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.Bold, color = MaterialTheme.colorScheme.primary)
                        Text(
                            "Поддерживаются как стандартные ключи, так и альтернативные (pass, vkHashes, workersPerHash, listenPort):",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                        Surface(
                            shape = RoundedCornerShape(12.dp),
                            color = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Text(
                                "{\n" +
                                "  \"name\": \"Имя профиля\",\n" +
                                "  \"peer\": \"IP_сервера\",\n" +
                                "  \"password\": \"пароль\",\n" +
                                "  \"hashes\": \"vk_хеши\",\n" +
                                "  \"workers\": 9,\n" +
                                "  \"port\": 9000\n" +
                                "}",
                                style = MaterialTheme.typography.bodySmall,
                                modifier = Modifier.padding(12.dp).horizontalScroll(rememberScrollState()),
                                fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace
                            )
                        }
                    }

                    // 4. Группы / подписки
                    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                        Text("4. Подписки", style = MaterialTheme.typography.titleSmall, fontWeight = FontWeight.Bold, color = MaterialTheme.colorScheme.primary)
                        Text(
                            "JSON на HTTPS: subscriptionName, description, trafficUsedMb, trafficLimitMb, profiles[]. Добавление: + → Подписка.",
                            style = MaterialTheme.typography.bodyMedium,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                        Surface(
                            shape = RoundedCornerShape(12.dp),
                            color = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                            modifier = Modifier.fillMaxWidth()
                        ) {
                            Text(
                                "{\n" +
                                "  \"subscriptionName\": \"Моя группа\",\n" +
                                "  \"description\": \"Описание для пользователя\",\n" +
                                "  \"trafficUsedMb\": 512.5,\n" +
                                "  \"trafficLimitMb\": 10240,\n" +
                                "  \"updatedAt\": \"2026-06-24\",\n" +
                                "  \"profiles\": [\n" +
                                "    { \"name\": \"Сервер 1\", \"peer\": \"IP:56000\", \"password\": \"...\" }\n" +
                                "  ]\n" +
                                "}",
                                style = MaterialTheme.typography.bodySmall,
                                modifier = Modifier.padding(12.dp).horizontalScroll(rememberScrollState()),
                                fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace
                            )
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(onClick = { showFormatsInfoDialog = false }) {
                    Text("Понятно", fontWeight = FontWeight.Bold)
                }
            },
            shape = RoundedCornerShape(28.dp),
            properties = androidx.compose.ui.window.DialogProperties(usePlatformDefaultWidth = true)
        )
    }

    Box(modifier = Modifier.fillMaxSize()) {
        LazyColumn(
            modifier = Modifier.fillMaxSize(),
            contentPadding = PaddingValues(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 88.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
        item(key = "profiles-header") {
        Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(4.dp),
                modifier = Modifier.weight(1f)
            ) {
                Text(
                    text = "Профили",
                    style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.Bold),
                    color = MaterialTheme.colorScheme.onSurface
                )
                IconButton(
                    onClick = { showFormatsInfoDialog = true },
                    modifier = Modifier.size(24.dp)
                ) {
                    Icon(
                        imageVector = Icons.Filled.Info,
                        contentDescription = "Справка",
                        tint = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.size(16.dp)
                    )
                }
            }
            Row(horizontalArrangement = Arrangement.spacedBy(0.dp)) {

                IconButton(
                    onClick = { pingAllProfiles(profiles) }
                ) {
                    Icon(
                        imageVector = Icons.Filled.SignalCellularAlt,
                        contentDescription = "Проверить пинг",
                        tint = MaterialTheme.colorScheme.primary
                    )
                }

                IconButton(
                    onClick = {
                        scope.launch { settingsStore.saveSortProfilesByPing(!sortByPing) }
                    },
                    modifier = Modifier.background(
                        color = if (sortByPing) MaterialTheme.colorScheme.primaryContainer else Color.Transparent,
                        shape = androidx.compose.foundation.shape.CircleShape
                    )
                ) {
                    Icon(
                        imageVector = Icons.Filled.Sort,
                        contentDescription = "Сортировать по пингу",
                        tint = if (sortByPing) MaterialTheme.colorScheme.onPrimaryContainer else MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }

                Box {
                    IconButton(
                        onClick = { showMoreMenu = true }
                    ) {
                        Icon(
                            imageVector = Icons.Filled.MoreVert,
                            contentDescription = "Дополнительно",
                            tint = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                    DropdownMenu(
                        expanded = showMoreMenu,
                        onDismissRequest = { showMoreMenu = false }
                    ) {
                        DropdownMenuItem(
                            text = { Text("Управление папками") },
                            leadingIcon = {
                                Icon(
                                    Icons.Filled.Folder,
                                    contentDescription = null,
                                    tint = MaterialTheme.colorScheme.primary
                                )
                            },
                            onClick = {
                                showGroupManagement = true
                                showMoreMenu = false
                            }
                        )
                        


                        DropdownMenuItem(
                            text = { Text("Экспорт всех профилей (ZIP)") },
                            onClick = {
                                showMoreMenu = false
                                exportZipLauncher.launch("mrtt_profiles_export.zip")
                            }
                        )
                        DropdownMenuItem(
                            text = { Text("Импорт профилей (ZIP)") },
                            onClick = {
                                showMoreMenu = false
                                importZipLauncher.launch("application/zip")
                            }
                        )
                    }
                }
            }
        }

        if (groups.isNotEmpty()) {
            androidx.compose.foundation.lazy.LazyRow(
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp)
            ) {
                item {
                    FilterChip(
                        selected = selectedFilterGroup == null,
                        onClick = { selectedFilterGroup = null },
                        label = { Text("Все") }
                    )
                }
                item {
                    FilterChip(
                        selected = selectedFilterGroup == "",
                        onClick = { selectedFilterGroup = "" },
                        label = { Text("Без папки") }
                    )
                }
                items(groups) { group ->
                    val isSub = subscriptionGroupIds.contains(group.id)
                    FilterChip(
                        selected = selectedFilterGroup == group.id,
                        onClick = { selectedFilterGroup = group.id },
                        label = {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp)
                            ) {
                                if (isSub) {
                                    Icon(
                                        Icons.Filled.RssFeed,
                                        contentDescription = null,
                                        modifier = Modifier.size(14.dp)
                                    )
                                }
                                Text(group.name)
                            }
                        }
                    )
                }
            }
        }

        visibleSubscriptions.forEach { sub ->
            SubscriptionInfoCard(
                sub = sub,
                isRefreshing = refreshingSubId == sub.id,
                onRefresh = {
                    refreshingSubId = sub.id
                    scope.launch {
                        val result = profilesStore.refreshSubscription(sub.id)
                        refreshingSubId = null
                        result.fold(
                            onSuccess = { count ->
                                Toast.makeText(context, "Обновлено профилей: $count", Toast.LENGTH_SHORT).show()
                            },
                            onFailure = { e ->
                                Toast.makeText(context, "Ошибка: ${e.message}", Toast.LENGTH_LONG).show()
                            }
                        )
                    }
                },
                onDelete = { deleteSubTarget = sub },
                onOpenGroup = if (selectedFilterGroup == null && sub.groupId.isNotBlank()) {
                    { selectedFilterGroup = sub.groupId }
                } else {
                    null
                }
            )
        }
        }
        }

        if (profiles.isEmpty()) item(key = "profiles-empty") {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = 48.dp, horizontal = 16.dp),
                contentAlignment = Alignment.Center
            ) {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Icon(
                        imageVector = Icons.Filled.Folder,
                        contentDescription = null,
                        modifier = Modifier.size(64.dp),
                        tint = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.5f)
                    )
                    Text(
                        text = "Пока нет сохранённых профилей",

                        style = MaterialTheme.typography.titleMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                    )
                    Text(
                        text = "Нажмите + внизу экрана, чтобы добавить профиль",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.7f),
                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                    )
                    
                    Spacer(modifier = Modifier.height(24.dp))
                    
                    Surface(
                        shape = RoundedCornerShape(16.dp),
                        color = MaterialTheme.colorScheme.secondaryContainer.copy(alpha = 0.4f),
                        modifier = Modifier.fillMaxWidth(0.95f)
                    ) {
                        Column(
                            modifier = Modifier.padding(16.dp),
                            verticalArrangement = Arrangement.spacedBy(12.dp),
                            horizontalAlignment = Alignment.CenterHorizontally
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                Icon(
                                    imageVector = Icons.Default.Info,
                                    contentDescription = null,
                                    tint = MaterialTheme.colorScheme.primary,
                                    modifier = Modifier.size(20.dp)
                                )
                                Spacer(modifier = Modifier.width(8.dp))
                                Text(
                                    "Профили подключения",
                                    style = MaterialTheme.typography.titleMedium,
                                    fontWeight = FontWeight.Bold,
                                    color = MaterialTheme.colorScheme.onSecondaryContainer
                                )
                            }
                            
                            Text(
                                "Создайте профиль или импортируйте ссылку, файл или QR-код от владельца сервера.",
                                style = MaterialTheme.typography.bodySmall,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                textAlign = androidx.compose.ui.text.style.TextAlign.Center
                            )

                        }
                    }
                }
            }
        } else if (visibleProfiles.isEmpty()) item(key = "profiles-filter-empty") {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(32.dp),
                contentAlignment = Alignment.Center
            ) {
                Text(
                    text = if (isSubscriptionFilter) {
                        "Профилей пока нет. Нажмите обновить на карточке подписки."
                    } else {
                        "Папка пуста"
                    },
                    style = MaterialTheme.typography.titleMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.6f),
                    textAlign = androidx.compose.ui.text.style.TextAlign.Center
                )
            }
        } else {
            items(draggingList, key = { "profile:${it.id}" }) { profile ->
                    val isActive = profile.id == currentProfileId
                    val hasIssue = profile.peer.isBlank() || profile.password.isBlank()

                    val dismissState = rememberDismissState(
                        confirmStateChange = { value ->
                            if (value == DismissValue.DismissedToStart) {
                                deleteTarget = profile
                            }
                            false
                        }
                    )

                    val isCurrentDragged = draggedIndex != null && draggingList.getOrNull(draggedIndex!!)?.id == profile.id
                    val scale = if (isCurrentDragged) 1.04f else 1.0f
                    val elevation = if (isCurrentDragged) 8.dp else 0.dp

                    SwipeToDismiss(
                    state = dismissState,
                    directions = setOf(DismissDirection.EndToStart),
                    modifier = Modifier
                        .onSizeChanged { size ->
                            itemHeights[profile.id] = size.height
                        }
                        .graphicsLayer {
                            this.translationY = if (isCurrentDragged) dragOffset else 0f
                            this.scaleX = scale
                            this.scaleY = scale
                            this.shadowElevation = elevation.toPx()
                            this.shape = RoundedCornerShape(28.dp)
                            this.clip = isCurrentDragged
                        }
                        .pointerInput(profile.id, sortByPing) {
                            detectDragGesturesAfterLongPress(
                                onDragStart = { offset ->
                                    if (sortByPing) {
                                        Toast.makeText(context, "Отключите сортировку по пингу для ручного перемещения", Toast.LENGTH_SHORT).show()
                                        return@detectDragGesturesAfterLongPress
                                    }
                                    isDragging = true
                                    draggedIndex = draggingList.indexOfFirst { it.id == profile.id }
                                    dragOffset = 0f
                                },
                                onDrag = { change, dragAmount ->
                                    change.consume()
                                    val currentIdx = draggedIndex ?: return@detectDragGesturesAfterLongPress
                                    dragOffset += dragAmount.y

                                    // Swap down
                                    if (dragOffset > 0f && currentIdx < draggingList.size - 1) {
                                        val nextProfile = draggingList[currentIdx + 1]
                                        val nextHeight = itemHeights[nextProfile.id] ?: 0
                                        val swapThreshold = (nextHeight + spacingPx) / 2f
                                        if (dragOffset > swapThreshold) {
                                            val newList = draggingList.toMutableList()
                                            newList[currentIdx] = nextProfile
                                            newList[currentIdx + 1] = profile
                                            draggingList = newList
                                            draggedIndex = currentIdx + 1
                                            dragOffset -= (nextHeight + spacingPx)
                                        }
                                    }
                                    // Swap up
                                    else if (dragOffset < 0f && currentIdx > 0) {
                                        val prevProfile = draggingList[currentIdx - 1]
                                        val prevHeight = itemHeights[prevProfile.id] ?: 0
                                        val swapThreshold = (prevHeight + spacingPx) / 2f
                                        if (dragOffset < -swapThreshold) {
                                            val newList = draggingList.toMutableList()
                                            newList[currentIdx] = prevProfile
                                            newList[currentIdx - 1] = profile
                                            draggingList = newList
                                            draggedIndex = currentIdx - 1
                                            dragOffset += (prevHeight + spacingPx)
                                        }
                                    }
                                },
                                onDragEnd = {
                                    isDragging = false
                                    draggedIndex = null
                                    dragOffset = 0f
                                    scope.launch {
                                        val idsList = draggingList.map { it.id }
                                        profilesStore.reorderProfiles(idsList)
                                    }
                                },
                                onDragCancel = {
                                    isDragging = false
                                    draggedIndex = null
                                    dragOffset = 0f
                                }
                            )
                        },
                    background = {
                        if (dismissState.dismissDirection != null) {
                            Box(
                                modifier = Modifier
                                    .fillMaxSize()
                                    .clip(RoundedCornerShape(28.dp))
                                    .background(MaterialTheme.colorScheme.errorContainer),
                                contentAlignment = Alignment.CenterEnd
                            ) {
                                Icon(
                                    Icons.Filled.Delete,
                                    contentDescription = "Удалить",
                                    tint = MaterialTheme.colorScheme.onErrorContainer,
                                    modifier = Modifier.padding(end = 32.dp).size(28.dp)
                                )
                            }
                        }
                    }
                ) {
                    AppSectionCard(
                        contentPadding = PaddingValues(16.dp),
                        border = if (isActive) BorderStroke(2.dp, MaterialTheme.colorScheme.primary)
                        else if (hasIssue) BorderStroke(1.dp, MaterialTheme.colorScheme.error.copy(alpha = 0.5f))
                        else null,
                        color = if (hasIssue) MaterialTheme.colorScheme.errorContainer.copy(alpha = 0.05f)
                        else null,
                        shadowElevation = if (isActive || hasIssue) 0.dp else null,
                        tonalElevation = if (isActive || hasIssue) 0.dp else null,
                        modifier = Modifier.clickable {
                            scope.launch {
                                profilesStore.applyProfile(context = context, id = profile.id)
                                Toast.makeText(context, "Применено", Toast.LENGTH_SHORT).show()
                                onProfileApplied()
                            }
                        }
                    ) {
                    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.Top
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                                ) {
                                    val flag = getCountryFlag(profile.name)
                                    val displayName = if (flag.isNotEmpty()) "$flag ${profile.name}" else profile.name
                                    Text(
                                        text = displayName,
                                        style = MaterialTheme.typography.titleMedium.copy(
                                            platformStyle = PlatformTextStyle(includeFontPadding = false)
                                        ),
                                        fontWeight = FontWeight.Bold,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f, fill = false)
                                    )
                                }
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                                    modifier = Modifier.fillMaxWidth()
                                ) {
                                    Text(
                                        text = obfuscatePeer(profile.peer),
                                        style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                                        modifier = Modifier.weight(1f, fill = false)
                                    )
                                    val pingMs = pingResults[profile.id]
                                    if (pingMs != null) {
                                        val color = when {
                                            pingMs < 0 -> MaterialTheme.colorScheme.error
                                            pingMs < 700 -> Color(0xFF4CAF50)
                                            pingMs < 1000 -> Color(0xFFFFA000)
                                            else -> MaterialTheme.colorScheme.error
                                        }
                                        Box(modifier = Modifier.size(6.dp).clip(androidx.compose.foundation.shape.CircleShape).background(color))
                                        Text(
                                            text = if (pingMs < 0) "Fail" else "${pingMs}ms",
                                            style = MaterialTheme.typography.labelSmall,
                                            color = color,
                                            maxLines = 1,
                                            softWrap = false
                                        )
                                    }
                                }

                                val status = deviceStatuses[profile.id]
                                if (status != null && !status.isError && !profile.password.isBlank() && !profile.peer.isBlank()) {
                                    Spacer(Modifier.height(8.dp))
                                    Column(
                                        verticalArrangement = Arrangement.spacedBy(4.dp)
                                    ) {
                                        if (status.isLoading) {
                                            Row(
                                                verticalAlignment = Alignment.CenterVertically,
                                                horizontalArrangement = Arrangement.spacedBy(6.dp)
                                            ) {
                                                CircularProgressIndicator(
                                                    modifier = Modifier.size(10.dp),
                                                    strokeWidth = 1.dp,
                                                    color = MaterialTheme.colorScheme.primary
                                                )
                                                Text(
                                                    "Загрузка статуса...",
                                                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 11.sp),
                                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                                )
                                            }
                                        } else {
                                            val isExpired = status.expiresAt > 0L && System.currentTimeMillis() > status.expiresAt * 1000L
                                            if (isExpired) {
                                                Text(
                                                    "⏰ Пароль истёк",
                                                    style = MaterialTheme.typography.bodySmall.copy(fontSize = 11.sp, fontWeight = FontWeight.Bold),
                                                    color = MaterialTheme.colorScheme.error
                                                )
                                            } else {
                                                Row(
                                                    verticalAlignment = Alignment.CenterVertically,
                                                    horizontalArrangement = Arrangement.spacedBy(6.dp)
                                                ) {
                                                    val isFull = status.boundDevices >= status.maxDevices && !status.isCurrentBound
                                                    Surface(
                                                        shape = RoundedCornerShape(6.dp),
                                                        color = if (isFull) MaterialTheme.colorScheme.errorContainer else MaterialTheme.colorScheme.secondaryContainer.copy(alpha = 0.4f),
                                                        contentColor = if (isFull) MaterialTheme.colorScheme.onErrorContainer else MaterialTheme.colorScheme.onSecondaryContainer
                                                    ) {
                                                        Text(
                                                            text = "Устройства: ${status.boundDevices} из ${status.maxDevices}",
                                                            style = MaterialTheme.typography.labelSmall,
                                                            modifier = Modifier.padding(horizontal = 6.dp, vertical = 2.dp)
                                                        )
                                                    }
                                                    if (status.boundDevices > 0 && status.isCurrentBound) {
                                                        Box(
                                                            modifier = Modifier
                                                                .size(20.dp)
                                                                .clip(androidx.compose.foundation.shape.CircleShape)
                                                                .background(MaterialTheme.colorScheme.errorContainer.copy(alpha = 0.2f))
                                                                .clickable {
                                                                    unbindOnlyCurrent = true
                                                                    unbindTarget = profile
                                                                },
                                                            contentAlignment = Alignment.Center
                                                        ) {
                                                            Icon(
                                                                imageVector = Icons.Filled.Delete,
                                                                contentDescription = "Отвязать это устройство",
                                                                tint = MaterialTheme.colorScheme.error,
                                                                modifier = Modifier.size(12.dp)
                                                            )
                                                        }
                                                    }
                                                }
                                            }
                                        }
                                    }
                                }
                            }
                            
                            Spacer(Modifier.width(8.dp))
                            
                            Row(verticalAlignment = Alignment.CenterVertically) {
                                // Полная проверка профиля (как на главной): TURN,
                                // ответ сервера, пароль, порты, крупные пакеты.
                                val checking = com.mrtt.client.ProfileDiagnostics.isRunning(profile.id)
                                androidx.compose.material3.FilledIconButton(
                                    onClick = { checkProfile(profile) },
                                    modifier = Modifier.size(28.dp),
                                    colors = androidx.compose.material3.IconButtonDefaults.filledIconButtonColors(
                                        containerColor = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                                        contentColor = MaterialTheme.colorScheme.primary
                                    ),
                                    enabled = pingingState[profile.id] != true
                                ) {
                                    if (checking || pingingState[profile.id] == true) {
                                        CircularProgressIndicator(
                                            modifier = Modifier.size(14.dp),
                                            strokeWidth = 1.5.dp,
                                            color = MaterialTheme.colorScheme.primary
                                        )
                                    } else {
                                        Icon(
                                            imageVector = Icons.Rounded.NetworkCheck,
                                            contentDescription = "Проверить соединение",
                                            modifier = Modifier.size(16.dp)
                                        )
                                    }
                                }

                                Spacer(Modifier.width(8.dp))

                                androidx.compose.material3.FilledIconButton(
                                    onClick = { moveToGroupTarget = profile },
                                    modifier = Modifier.size(28.dp),
                                    colors = androidx.compose.material3.IconButtonDefaults.filledIconButtonColors(
                                        containerColor = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                                        contentColor = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                ) {
                                    Icon(
                                        Icons.Filled.Folder,
                                        contentDescription = "В папку...",
                                        modifier = Modifier.size(16.dp)
                                    )
                                }

                                Spacer(Modifier.width(8.dp))

                                androidx.compose.material3.FilledIconButton(
                                    onClick = { showExportSheet = profile },
                                    modifier = Modifier.size(28.dp),
                                    colors = androidx.compose.material3.IconButtonDefaults.filledIconButtonColors(
                                        containerColor = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                                        contentColor = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                ) {
                                    Icon(
                                        Icons.Filled.Share,
                                        contentDescription = "Поделиться",
                                        modifier = Modifier.size(16.dp)
                                    )
                                }

                                Spacer(Modifier.width(8.dp))

                                androidx.compose.material3.FilledIconButton(
                                    onClick = { openEditor(profile) },
                                    modifier = Modifier.size(28.dp),
                                    colors = androidx.compose.material3.IconButtonDefaults.filledIconButtonColors(
                                        containerColor = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.5f),
                                        contentColor = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                ) {
                                    Icon(
                                        Icons.Filled.Edit,
                                        contentDescription = "Изменить",
                                        modifier = Modifier.size(16.dp)
                                    )
                                }
                            }
                        }

                        if (hasIssue) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp)
                            ) {
                                val warnings = mutableListOf<String>()
                                if (profile.peer.isBlank()) warnings.add("адрес не указан")
                                if (profile.password.isBlank()) warnings.add("пароль не указан")
                                Surface(
                                    color = MaterialTheme.colorScheme.errorContainer.copy(alpha = 0.5f),
                                    shape = RoundedCornerShape(8.dp)
                                ) {
                                    Text(
                                        text = "⚠️ " + warnings.joinToString(", ").replaceFirstChar { it.uppercase() },
                                        style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.error,
                                        modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp)
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
        }
        if (profiles.isNotEmpty()) item(key = "profiles-footer") {
            Spacer(modifier = Modifier.height(16.dp))
            Text(
                text = "💡 Смахните профиль влево для удаления",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant.copy(alpha = 0.6f),
                textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                modifier = Modifier.fillMaxWidth().padding(bottom = 16.dp)
            )
        }
    }
        
    SnackbarHost(hostState = snackbarHostState, modifier = Modifier.align(Alignment.BottomCenter).padding(bottom = 92.dp))

    if (!isSubscriptionFilter) {
        FloatingActionButton(
            onClick = { showCreateSheet = true },
            modifier = Modifier
                .align(Alignment.BottomEnd)
                .padding(16.dp),
            containerColor = MaterialTheme.colorScheme.primary
        ) {
            Icon(Icons.Filled.Add, contentDescription = "Добавить")
        }
    }
    }

    val isPingingAny = pingingState.values.any { it }
    if (isPingingAny) {
        androidx.compose.ui.window.Dialog(onDismissRequest = { }) {
            Surface(
                shape = RoundedCornerShape(28.dp),
                color = MaterialTheme.colorScheme.surface,
                tonalElevation = 6.dp,
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 24.dp)
            ) {
                Column(
                    modifier = Modifier.padding(24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Box(
                        modifier = Modifier
                            .size(56.dp)
                            .background(
                                color = MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.4f),
                                shape = androidx.compose.foundation.shape.CircleShape
                            ),
                        contentAlignment = Alignment.Center
                    ) {
                        Icon(
                            imageVector = Icons.Filled.SignalCellularAlt,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.primary,
                            modifier = Modifier.size(28.dp)
                        )
                    }
                    
                    Text(
                        text = "Замер задержки",
                        style = MaterialTheme.typography.titleMedium.copy(fontWeight = FontWeight.Bold),
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    
                    Text(
                        text = "Проверяем доступность и измеряем скорость подключения. Это может занять до 20 секунд.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        textAlign = androidx.compose.ui.text.style.TextAlign.Center
                    )
                    
                    androidx.compose.material3.LinearProgressIndicator(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(6.dp)
                            .clip(RoundedCornerShape(3.dp)),
                        color = MaterialTheme.colorScheme.primary,
                        trackColor = MaterialTheme.colorScheme.primaryContainer.copy(alpha = 0.2f)
                    )
                    TextButton(onClick = ::cancelPings) {
                        Text("Отменить")
                    }
                }
            }
        }
    }

    if (showCreateSheet) {
        ModalBottomSheet(
            onDismissRequest = { showCreateSheet = false },
            sheetState = sheetState
        ) {
            Column(modifier = Modifier.padding(bottom = 32.dp)) {
                Text(
                    text = "Добавить",
                    style = MaterialTheme.typography.titleLarge,
                    fontWeight = FontWeight.Bold,
                    modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp)
                )
                Row(
                    modifier = Modifier.fillMaxWidth().clickable {
                        showCreateSheet = false
                        showAddSubscriptionDialog = true
                    }.padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Icon(Icons.Filled.RssFeed, contentDescription = null, tint = MaterialTheme.colorScheme.primary)
                    Column(modifier = Modifier.weight(1f)) {
                        Text("Подписка", style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurface)
                        Text("Профили по адресу JSON на сервере", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth().clickable {
                        showCreateSheet = false
                        openEditor()
                    }.padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Icon(Icons.Filled.Add, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                    Column(modifier = Modifier.weight(1f)) {
                        Text("Вручную", style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurface)
                        Text("Создать новый профиль с нуля", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth().clickable {
                        showCreateSheet = false
                        filePickerLauncher.launch("*/*")
                    }.padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Icon(Icons.Filled.FileOpen, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                    Column(modifier = Modifier.weight(1f)) {
                        Text("Из файла", style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurface)
                        Text("Выбрать файл конфигурации на устройстве", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth().clickable {
                        showCreateSheet = false
                        try {
                            val clipboard = context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as android.content.ClipboardManager
                            val clipData = clipboard.primaryClip
                            if (clipData != null && clipData.itemCount > 0) {
                                val text = clipData.getItemAt(0).text?.toString() ?: ""
                                val parsed = parseMultipleConfigs(text)
                                if (parsed != null) {
                                    if (parsed.profiles.size == 1) {
                                        scannedProfile = parsed.profiles.first()
                                    } else {
                                        scannedMultipleProfiles = parsed
                                    }
                                    Toast.makeText(context, "Конфигурация успешно прочитана!", Toast.LENGTH_SHORT).show()
                                } else {
                                    Toast.makeText(context, "В буфере обмена нет подходящей конфигурации", Toast.LENGTH_LONG).show()
                                }
                            } else {
                                Toast.makeText(context, "Буфер обмена пуст", Toast.LENGTH_SHORT).show()
                            }
                        } catch (e: Exception) {
                            Toast.makeText(context, "Не удалось прочитать буфер: ${e.message}", Toast.LENGTH_SHORT).show()
                        }
                    }.padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Icon(Icons.Filled.ContentCopy, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                    Column(modifier = Modifier.weight(1f)) {
                        Text("Из буфера", style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurface)
                        Text("Вставить скопированную конфигурацию", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
                Row(
                    modifier = Modifier.fillMaxWidth().clickable {
                        showCreateSheet = false
                        scanQr()
                    }.padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(16.dp)
                ) {
                    Icon(Icons.Filled.QrCodeScanner, contentDescription = null, tint = MaterialTheme.colorScheme.onSurfaceVariant)
                    Column(modifier = Modifier.weight(1f)) {
                        Text("Сканировать QR-код", style = MaterialTheme.typography.bodyLarge, color = MaterialTheme.colorScheme.onSurface)
                        Text("Считать профиль с другого устройства", style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                }
            }
        }
    }

    diagProfileId?.let { id ->
        val profile = profiles.firstOrNull { it.id == id }
        if (profile == null) {
            diagProfileId = null
        } else {
            val diagState = com.mrtt.client.ProfileDiagnostics.states[id] ?: com.mrtt.client.DiagnosticsState()
            DiagnosticsSheet(
                state = diagState,
                tunnelActive = true,
                onRun = { checkProfile(profile) },
                onAction = {},
                onCopy = {
                    val clipboard = context.getSystemService(android.content.Context.CLIPBOARD_SERVICE) as android.content.ClipboardManager
                    val report = "Профиль: ${profile.name}\n" + com.mrtt.client.ConnectionDiagnostics.reportText(diagState)
                    clipboard.setPrimaryClip(android.content.ClipData.newPlainText("Проверка профиля", report))
                    Toast.makeText(context, "Отчёт скопирован — паролей и ключей в нём нет", Toast.LENGTH_SHORT).show()
                },
                onDismiss = { diagProfileId = null },
                title = profile.name,
                standalone = true,
            )
        }
    }

    showExportSheet?.let { profile ->
        val exportDtlsPort = if (savedManualPortsEnabled) savedServerDtlsPort else 56000
        ExportProfileSheet(
            profile = profile,
            serverDtlsPort = exportDtlsPort,
            onDismissRequest = { showExportSheet = null }
        )
    }
}


private fun parseQrConfig(rawText: String): ConnectionProfile? {
    val trimmed = rawText.trim()
    if (trimmed.isEmpty()) return null

    // 2. Try JSON (raw or base64)
    var jsonStr = trimmed
    if (!trimmed.startsWith("{")) {
        try {
            val decodedBytes = android.util.Base64.decode(trimmed, android.util.Base64.DEFAULT)
            jsonStr = String(decodedBytes, Charsets.UTF_8).trim()
        } catch (e: Exception) {
            // not base64
        }
    }

    if (jsonStr.startsWith("{")) {
        try {
            val jsonObj = JSONObject(jsonStr)
            val name = jsonObj.optString("name", "QR Профиль")
            val peer = jsonObj.getString("peer")
            val hashes = jsonObj.optString("hashes", jsonObj.optString("vkHashes", ""))
            val workers = jsonObj.optInt("workers", jsonObj.optInt("workersPerHash", 18))
            val port = jsonObj.optInt("port", jsonObj.optInt("listenPort", 9000))
            val pass = jsonObj.optString("password", jsonObj.optString("pass", ""))
            return ConnectionProfile(
                id = UUID.randomUUID().toString(),
                name = name,
                peer = peer,
                vkHashes = hashes,
                workersPerHash = workers,
                listenPort = port,
                password = pass,
                diagKey = jsonObj.optString("diagKey", jsonObj.optString("dk", "")).trim()
            )
        } catch (e: Exception) {
            // invalid json
        }
    }

    return null
}

private data class ParsedSubscription(
    val profiles: List<ConnectionProfile>,
    val suggestedName: String? = null,
    val description: String = "",
    val trafficUsedMb: Double = 0.0,
    val trafficLimitMb: Double = 0.0,
    val updatedAt: String = ""
)

private fun parseMultipleConfigs(rawText: String): ParsedSubscription? {
    val parsed = com.mrtt.client.SubscriptionImport.parsePayload(rawText) ?: run {
        val single = parseQrConfig(rawText) ?: return null
        return ParsedSubscription(profiles = listOf(single), suggestedName = single.name)
    }
    return ParsedSubscription(
        profiles = parsed.profiles,
        suggestedName = parsed.subscriptionName,
        description = parsed.description,
        trafficUsedMb = parsed.trafficUsedMb,
        trafficLimitMb = parsed.trafficLimitMb,
        updatedAt = parsed.updatedAt
    )
}

// ==================== Profile Device Management API Client ====================

data class ProfileDeviceStatus(
    val maxDevices: Int = 1,
    val boundDevices: Int = 0,
    val activeDevices: Int = 0,
    val isCurrentBound: Boolean = false,
    val expiresAt: Long = 0L,
    val isError: Boolean = false,
    val isLoading: Boolean = false
)

private suspend fun fetchProfileStatus(
    peer: String,
    dtlsPort: Int,
    password: String,
    deviceId: String
): ProfileDeviceStatus? = withContext(Dispatchers.IO) {
	var conn: HttpURLConnection? = null
	try {
		val endpoint = "http://${PeerAddress.httpEndpoint(peer, dtlsPort)}"
		val nonce = requestProfileChallenge(endpoint) ?: return@withContext null
		val url = URL("$endpoint/api/profile/status")
		conn = url.openConnection() as HttpURLConnection
		conn.requestMethod = "POST"
		conn.connectTimeout = 4000
		conn.readTimeout = 4000
		conn.useCaches = false
		conn.doOutput = true
		conn.setRequestProperty("Content-Type", "application/x-www-form-urlencoded")
		conn.setRequestProperty("Accept", "application/json")
		val postData = profileProofBody("status", password, deviceId, nonce)
		conn.outputStream.use { it.write(postData.toByteArray(Charsets.UTF_8)) }

        val responseCode = conn.responseCode
        if (responseCode == 200) {
            val text = conn.inputStream.bufferedReader().use { it.readText() }
            val json = JSONObject(text)
            ProfileDeviceStatus(
                maxDevices = json.optInt("max_devices", 1),
                boundDevices = json.optInt("bound_devices", 0),
                activeDevices = json.optInt("active_devices", 0),
                isCurrentBound = json.optBoolean("is_current_bound", false),
                expiresAt = json.optLong("expires_at", 0L)
            )
        } else {
            null
        }
    } catch (e: Exception) {
        e.printStackTrace()
        null
    } finally {
        conn?.disconnect()
    }
}

private suspend fun sendUnbindRequest(
    peer: String,
    dtlsPort: Int,
    password: String,
    deviceId: String
): Boolean = withContext(Dispatchers.IO) {
    var conn: HttpURLConnection? = null
	try {
		val endpoint = "http://${PeerAddress.httpEndpoint(peer, dtlsPort)}"
		val nonce = requestProfileChallenge(endpoint) ?: return@withContext false
		val url = URL("$endpoint/api/profile/unbind")
        conn = url.openConnection() as HttpURLConnection
        conn.requestMethod = "POST"
        conn.connectTimeout = 4000
        conn.readTimeout = 4000
        conn.doOutput = true
        conn.setRequestProperty("Content-Type", "application/x-www-form-urlencoded")

		val postData = profileProofBody("unbind", password, deviceId, nonce)
        conn.outputStream.use { os ->
            os.write(postData.toByteArray(Charsets.UTF_8))
        }

        val responseCode = conn.responseCode
        responseCode == 200
    } catch (e: Exception) {
        e.printStackTrace()
        false
    } finally {
        conn?.disconnect()
	}
}

private fun requestProfileChallenge(endpoint: String): String? {
	var conn: HttpURLConnection? = null
	return try {
		conn = URL("$endpoint/api/profile/challenge").openConnection() as HttpURLConnection
		conn.requestMethod = "POST"
		conn.connectTimeout = 4000
		conn.readTimeout = 4000
		conn.doOutput = true
		conn.outputStream.use { it.write(ByteArray(0)) }
		if (conn.responseCode != 200) null
		else JSONObject(conn.inputStream.bufferedReader().use { it.readText() }).optString("nonce").takeIf { it.isNotBlank() }
	} catch (_: Exception) {
		null
	} finally {
		conn?.disconnect()
	}
}

private fun profileProofBody(action: String, password: String, deviceId: String, nonce: String): String {
	val idHash = MessageDigest.getInstance("SHA-256")
		.digest(("WDTT-PROFILE-ID-v1\u0000" + password).toByteArray(Charsets.UTF_8))
	val keyId = idHash.joinToString("") { "%02x".format(it.toInt() and 0xff) }
	val mac = Mac.getInstance("HmacSHA256")
	mac.init(SecretKeySpec(password.toByteArray(Charsets.UTF_8), "HmacSHA256"))
	val proof = mac.doFinal("$action\n$deviceId\n$nonce".toByteArray(Charsets.UTF_8))
		.joinToString("") { "%02x".format(it.toInt() and 0xff) }
	return "device_id=${URLEncoder.encode(deviceId, "UTF-8")}" +
		"&nonce=${URLEncoder.encode(nonce, "UTF-8")}" +
		"&key_id=$keyId&proof=$proof"
}

fun getCountryFlag(profileName: String): String {
    val name = profileName.lowercase()
    return when {
        name.contains("герман") || name.contains("germany") -> "🇩🇪"
        name.contains("финлянд") || name.contains("finland") -> "🇫🇮"
        name.contains("нидерланд") || name.contains("netherlands") -> "🇳🇱"
        name.contains("сша") || name.contains("usa") || name.contains("америк") -> "🇺🇸"
        name.contains("росси") || name.contains("russia") || name.contains("рф") -> "🇷🇺"
        name.contains("франци") || name.contains("france") -> "🇫🇷"
        name.contains("швеци") || name.contains("sweden") -> "🇸🇪"
        name.contains("англи") || name.contains("великобритани") || name.contains("uk") -> "🇬🇧"
        name.contains("польш") || name.contains("poland") -> "🇵🇱"
        name.contains("турци") || name.contains("turkey") -> "🇹🇷"
        name.contains("канад") || name.contains("canada") -> "🇨🇦"
        name.contains("япони") || name.contains("japan") -> "🇯🇵"
        name.contains("украин") || name.contains("ukraine") -> "🇺🇦"
        name.contains("казахстан") || name.contains("kazakhstan") -> "🇰🇿"
        name.contains("испани") || name.contains("spain") -> "🇪🇸"
        name.contains("итали") || name.contains("italy") -> "🇮🇹"
        else -> ""
    }
}

private fun obfuscatePeer(peer: String): String {
    val ipv4Regex = Regex("^(\\d{1,3}\\.\\d{1,3}\\.)\\d{1,3}\\.\\d{1,3}(:\\d+)?$")
    if (ipv4Regex.matches(peer)) {
        return ipv4Regex.replace(peer, "$1***.***$2")
    }
    return peer
}

/** Значение DNS из профиля для формы: пресет и свои IP отдельно ("custom:1.1.1.1" → "custom" и "1.1.1.1"). */
internal fun profileDnsChoice(value: String): Pair<String, String> =
    if (value.startsWith("custom:", ignoreCase = true)) "custom" to value.substringAfter(':') else value to ""

/** Значение DNS профиля из формы; свой DNS без пригодных IP — как в настройках. */
internal fun profileDnsValue(choice: String, custom: String): String =
    if (choice == "custom") SettingsStore.normalizeGoDnsServers(custom).takeIf(String::isNotBlank)?.let { "custom:$it" }.orEmpty() else choice
