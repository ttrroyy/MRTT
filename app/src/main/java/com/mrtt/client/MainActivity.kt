package com.mrtt.client

import com.mrtt.client.ui.DeploymentStatusButton
import com.mrtt.client.ui.SshHostConfirmation

import androidx.compose.runtime.saveable.rememberSaveableStateHolder
import androidx.compose.ui.draw.drawWithCache
import androidx.compose.foundation.selection.selectable
import androidx.compose.ui.draw.clip
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.ui.semantics.Role
import com.mrtt.client.ui.mrttGlass

import com.mrtt.client.ui.rememberQrScanner

import android.Manifest
import android.annotation.SuppressLint
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.PowerManager
import android.provider.Settings
import android.util.Log
import android.view.HapticFeedbackConstants
import android.widget.Toast
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import kotlinx.coroutines.launch
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Cloud
import androidx.compose.material.icons.filled.FilterList
import androidx.compose.material.icons.filled.ImportExport
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.Person
import androidx.compose.material.icons.filled.PowerSettingsNew
import androidx.compose.material.icons.filled.QrCodeScanner
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.Terminal
import androidx.compose.material.icons.filled.VpnKey
import androidx.compose.material.icons.outlined.Cloud
import androidx.compose.material.icons.outlined.FilterList
import androidx.compose.material.icons.outlined.Person
import androidx.compose.material.icons.outlined.PowerSettingsNew
import androidx.compose.material.icons.outlined.Terminal
import androidx.compose.material.icons.outlined.VpnKey
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.text.rememberTextMeasurer
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.text.font.FontWeight
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.compose.ui.platform.LocalContext
import com.mrtt.client.ui.AppUpdateDialog
import com.mrtt.client.ui.MrttProfiles
import com.mrtt.client.ui.ProfileListState
import com.mrtt.client.ui.LogsTab
import com.mrtt.client.ui.SettingsTab
import com.mrtt.client.ui.rememberTransportDetails
import com.mrtt.client.ui.MrttQuickSettings
import com.mrtt.client.ui.ServersTab
import com.mrtt.client.ui.ExceptionsTab
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.combine

class MainActivity : ComponentActivity() {

    private val batteryLauncher = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        // Диалог оптимизации батареи закрыт — VPN-разрешение запрашиваем только при подключении.
    }

    private val notificationLauncher = registerForActivityResult(ActivityResultContracts.RequestPermission()) {
        checkAndRequestBattery()
    }

    /**
     * VPN consent живёт на Activity, а не во вкладке Settings:
     * иначе при auto-switch на «Логи» launcher снимается и после «Разрешить» старт зависает.
     */
    @Volatile
    private var pendingAfterVpnGranted: (() -> Unit)? = null

    private val vpnPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) {
        val cont = pendingAfterVpnGranted
        pendingAfterVpnGranted = null
        if (cont == null) return@registerForActivityResult
        if (android.net.VpnService.prepare(this) == null) {
            cont()
        } else {
            TunnelManager.cancelConnectingIfNeeded()
            Toast.makeText(this, "VPN-разрешение не выдано", Toast.LENGTH_SHORT).show()
        }
    }

    fun prepareVpnThen(onGranted: () -> Unit) {
        val vpnIntent = android.net.VpnService.prepare(this)
        if (vpnIntent != null) {
            pendingAfterVpnGranted = onGranted
            vpnPermissionLauncher.launch(vpnIntent)
        } else {
            onGranted()
        }
    }

    companion object {
        var activeActivities = 0
        var isForeground: Boolean
            get() = activeActivities > 0
            set(value) {}

        // Статическая ссылка на текущую Activity
        var currentActivity: MainActivity? = null

        // URI файла, ожидающего импорта
        val pendingFileUri = mutableStateOf<Uri?>(null)
        val pendingProfileLink = mutableStateOf<String?>(null)

    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
        handleIncomingIntent(intent)
    }

    private fun handleIncomingIntent(intent: Intent?) {
        when (intent?.action) {
            AppShortcuts.ACTION_START_TUNNEL, AppShortcuts.ACTION_STOP_TUNNEL -> {
                val start = intent.action == AppShortcuts.ACTION_START_TUNNEL
                val label = if (start) R.string.shortcut_start_long else R.string.shortcut_stop_long
                android.app.AlertDialog.Builder(this)
                    .setMessage(label)
                    .setNegativeButton(android.R.string.cancel, null)
                    .setPositiveButton(android.R.string.ok) { _, _ ->
                        if (start) startTunnelFromShortcut() else TunnelControl.stop(applicationContext)
                    }.show()
            }
            Intent.ACTION_VIEW -> {
                val uri = intent.data
                if (uri != null) {
                    if (uri.scheme in setOf("mrtt", "mrttsub")) {
                        pendingProfileLink.value = uri.toString()
                    } else {
                        pendingFileUri.value = uri
                    }
                }
            }
        }
    }

    private fun startTunnelFromShortcut() {
        if (TunnelManager.running.value || TunnelManager.isConnecting.value) return
        prepareVpnThen { TunnelControl.startFromSavedSettings(applicationContext) }
    }

    override fun onStart() {
        super.onStart()
        activeActivities++
        currentActivity = this
        ManlCaptchaWebViewManager.checkAndShowPendingCaptcha(this)
        VkAuthWebViewManager.checkAndShowPendingAuth(this)
    }

    override fun onStop() {
        super.onStop()
        activeActivities--
        if (currentActivity == this) {
            currentActivity = null
        }
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()

        checkAndRequestNotifications()

        handleIncomingIntent(intent)

        setContent {
            val settingsStore = remember { SettingsStore(this) }
            val themeMode by settingsStore.themeMode.collectAsStateWithLifecycle(initialValue = "system")
            val isDynamicColor by settingsStore.isDynamicColor.collectAsStateWithLifecycle(initialValue = false)
            val themePalette by settingsStore.themePalette.collectAsStateWithLifecycle(initialValue = "mrtt")
            val scope = rememberCoroutineScope()

            MRTTTheme(themeMode = themeMode, dynamicColor = isDynamicColor, themePalette = themePalette) {
                MainScreen(
                    settingsStore = settingsStore,
                    themeMode = themeMode,
                    onThemeChange = { mode ->
                        scope.launch {
                            settingsStore.saveThemeMode(mode)
                        }
                    },
                )
            }
        }
    }

    private fun checkAndRequestNotifications() {
        NotificationHelper.ensureTunnelChannel(this)
        if (Build.VERSION.SDK_INT >= 33) {
            if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED) {
                notificationLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            } else {
                checkAndRequestBattery()
            }
        } else {
            checkAndRequestBattery()
        }
    }

    fun requestNotificationPermissionIfNeeded() {
        if (Build.VERSION.SDK_INT >= 33 &&
            ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            notificationLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
        }
    }

    fun openNotificationSettings() {
        NotificationHelper.openAppNotificationSettings(this)
    }

    private fun checkAndRequestBattery() {
        val pm = getSystemService(POWER_SERVICE) as PowerManager
        // Спрашиваем один раз: MIUI/HyperOS открывают страницу батареи и продолжают
        // отвечать false даже при «Нет ограничений», и каждый вход через ярлык или
        // уведомление снова кидал в настройки.
        val prefs = getSharedPreferences("mrtt_prompts", MODE_PRIVATE)
        if (!pm.isIgnoringBatteryOptimizations(packageName) && !prefs.getBoolean("battery_asked", false)) {
            prefs.edit().putBoolean("battery_asked", true).apply()
            try {
                val intent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS).apply {
                    data = Uri.parse("package:$packageName")
                }
                batteryLauncher.launch(intent)
            } catch (_: Exception) {
                // Не удалось показать диалог — пропускаем.
            }
        }
    }
}

// ═══ Навигация ═══

private data class NavItem(
    val id: Int,
    val label: String,
    val selectedIcon: ImageVector,
    val unselectedIcon: ImageVector,
)

private val navItems = listOf(
    NavItem(0, "Подкл.", Icons.Filled.PowerSettingsNew, Icons.Outlined.PowerSettingsNew),
    NavItem(2, "Профили", Icons.Filled.Person, Icons.Outlined.Person),
    NavItem(5, "Транспорт", Icons.Filled.VpnKey, Icons.Outlined.VpnKey),
    NavItem(1, "Серверы", Icons.Filled.Cloud, Icons.Outlined.Cloud),
    NavItem(4, "Логи", Icons.Filled.Terminal, Icons.Outlined.Terminal),
    NavItem(3, "Маршрут", Icons.Filled.FilterList, Icons.Outlined.FilterList),
)

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun MainScreen(
    settingsStore: SettingsStore,
    themeMode: String = "system",
    onThemeChange: (String) -> Unit = {},
) {
    val unreadErrors by TunnelManager.unreadErrorCount.collectAsStateWithLifecycle()
    val tunnelRunning by TunnelManager.running.collectAsStateWithLifecycle()
    val openAppSettingsRequest by TunnelManager.openAppSettingsRequest.collectAsStateWithLifecycle()
    val view = LocalView.current
    val context = LocalContext.current
    val density = LocalDensity.current
    val scope = rememberCoroutineScope()
    var selectedTab by rememberSaveable { mutableIntStateOf(0) }
    var showQuickSettings by rememberSaveable { mutableStateOf(false) }
    var handledSettingsRequest by rememberSaveable { mutableLongStateOf(0L) }
    val tabStateHolder = rememberSaveableStateHolder()
    val transportState by settingsStore.transportScreenState.collectAsStateWithLifecycle<SettingsStore.TransportScreenState?>(null)
    val vkTeamsCreds by settingsStore.vkTeamsCreds.collectAsStateWithLifecycle(initialValue = true)
    val serversStore = remember(context) { ServersStore(context) }
    val servers by serversStore.servers.collectAsStateWithLifecycle<List<ManagedServer>?>(null)
    val profilesStore = remember(context) { ProfilesStore(context) }
    val profileList by remember(profilesStore, settingsStore) {
        combine(profilesStore.profiles, profilesStore.groups, profilesStore.subscriptions, settingsStore.currentProfileId) {
            profiles, groups, subscriptions, active -> ProfileListState(profiles, groups, subscriptions, active)
        }
    }.collectAsStateWithLifecycle<ProfileListState?>(null)
    val hideProfileAddress by settingsStore.hideProfileAddress.collectAsStateWithLifecycle(initialValue = true)
    LaunchedEffect(serversStore) { serversStore.migrateLegacyServerIfNeeded() }
    val currentTransport = transportState
    val transportDetails = if (currentTransport != null) {
        val (profileId, endpoint) = currentTransport
        rememberTransportDetails(profileId, endpoint)
    } else null
    val updateCheckIntervalHours by settingsStore.updateCheckIntervalHours.collectAsStateWithLifecycle(
        initialValue = DEFAULT_UPDATE_CHECK_INTERVAL_HOURS
    )
    val includeBetaUpdates by settingsStore.includeBetaUpdates.collectAsStateWithLifecycle(initialValue = false)
    val interfaceRole by settingsStore.interfaceRole.collectAsStateWithLifecycle(initialValue = "admin")
    val isAdminInterface = interfaceRole == "admin"
    val autoSwitchToLogs by settingsStore.autoSwitchToLogs.collectAsStateWithLifecycle<Boolean?>(initialValue = null)
    var pendingSwitchToLogs by remember { mutableStateOf(false) }
    val activeNavItems = remember(isAdminInterface) {
        navItems.filter { isAdminInterface || it.id != 1 }
    }
    var pendingRelease by remember { mutableStateOf<AppReleaseInfo?>(null) }
    var checkingUpdate by remember { mutableStateOf(false) }
    val currentVersion = remember { "v${BuildConfig.VERSION_NAME.removePrefix("v")}" }
    val safeBottomInset = with(density) { WindowInsets.safeDrawing.getBottom(density).toDp() }
    val navOverlayReserve = safeBottomInset + 81.dp

    LaunchedEffect(selectedTab) {
        if (selectedTab == 4) TunnelManager.clearUnreadErrors()
    }

    LaunchedEffect(pendingSwitchToLogs, autoSwitchToLogs) {
        val openLogs = autoSwitchToLogs ?: return@LaunchedEffect
        if (pendingSwitchToLogs) {
            pendingSwitchToLogs = false
            if (openLogs) selectedTab = 4
        }
    }

    LaunchedEffect(activeNavItems, selectedTab) {
        if (activeNavItems.none { it.id == selectedTab }) {
            selectedTab = activeNavItems.firstOrNull()?.id ?: 0
        }
    }

    LaunchedEffect(openAppSettingsRequest) {
        if (openAppSettingsRequest > handledSettingsRequest) {
            handledSettingsRequest = openAppSettingsRequest
            showQuickSettings = true
        }
    }

    val pendingFileUri = MainActivity.pendingFileUri.value
    val pendingProfileLink = MainActivity.pendingProfileLink.value
    LaunchedEffect(pendingFileUri, pendingProfileLink) {
        if (pendingFileUri != null || pendingProfileLink != null) {
            selectedTab = 2
        }
    }

    var requestCreateProfile by remember { mutableStateOf(false) }
    var pendingQrText by remember { mutableStateOf<String?>(null) }
    val scanQr = rememberQrScanner { contents ->
        pendingQrText = contents
        selectedTab = 2
    }

    LaunchedEffect(context) {
        GeoDatabases(context).installMissingDefaults()
    }

    // Автообновление использует текущий сетевой путь MRTT.
    LaunchedEffect(Unit) {
        val intervalHours = settingsStore.subscriptionAutoRefreshHours.first()
        if (intervalHours == SettingsStore.SUB_AUTO_REFRESH_NEVER) return@LaunchedEffect

        val profilesStore = ProfilesStore(context)
        val result = runCatching {
            profilesStore.autoRefreshSubscriptionsIfDue(intervalHours)
        }.getOrElse {
            Log.w("MRTT", "Subscription auto-refresh failed: ${it.message}")
            null
        } ?: return@LaunchedEffect

        if (result.refreshedOk == 0 && result.failed == 0) return@LaunchedEffect

        Log.i(
            "MRTT",
            "Subscription auto-refresh: ok=${result.refreshedOk} fail=${result.failed} skipped=${result.skippedFresh}"
        )
        when {
            result.failed > 0 && result.refreshedOk == 0 -> {
                Toast.makeText(
                    context,
                    "Не удалось обновить подписки",
                    Toast.LENGTH_SHORT
                ).show()
            }
            result.failed > 0 -> {
                Toast.makeText(
                    context,
                    "Подписки: обновлено ${result.refreshedOk}, ошибок ${result.failed}",
                    Toast.LENGTH_SHORT
                ).show()
            }
            result.refreshedOk > 0 -> {
                Toast.makeText(
                    context,
                    "Подписки обновлены (${result.refreshedOk})",
                    Toast.LENGTH_SHORT
                ).show()
            }
        }
    }

    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val cachedVersion by settingsStore.updateLatestVersion.collectAsStateWithLifecycle(initialValue = "")
    val updateAvailable = cachedVersion.isNotBlank() && isNewerVersion(currentVersion, cachedVersion, includeBetaUpdates)
    LaunchedEffect(lifecycle, updateCheckIntervalHours, includeBetaUpdates) {
        if (BuildConfig.DEBUG || updateCheckIntervalHours == UPDATE_CHECK_NEVER) return@LaunchedEffect
        val cooldown = updateIntervalHoursToMillis(updateCheckIntervalHours) ?: 12L * 60L * 60L * 1000L
        lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            val now = System.currentTimeMillis()
            if (checkingUpdate || now - settingsStore.updateLastCheckAt.first() in 0 until cooldown) {
                return@repeatOnLifecycle
            }
            settingsStore.saveUpdateState(now, settingsStore.updateLatestVersion.first(), "")
            val release = fetchLatestReleaseInfo(currentVersion, includeBetaUpdates)
            settingsStore.saveUpdateState(
                now, release?.versionTag ?: settingsStore.updateLatestVersion.first(),
                if (release == null) "Не удалось проверить" else "",
            )
        }
    }

    Box(modifier = Modifier.fillMaxSize()) {
        AppBackdrop(modifier = Modifier.matchParentSize())

        Scaffold(
            contentWindowInsets = WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal),
            containerColor = Color.Transparent,
            contentColor = MaterialTheme.colorScheme.onBackground,
            topBar = {
                Row(
                    modifier = Modifier.fillMaxWidth().statusBarsPadding().padding(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        Text("MRTT", fontWeight = FontWeight.Bold, style = MaterialTheme.typography.titleLarge, color = MaterialTheme.colorScheme.primary)
                        Text(currentVersion, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
                    }
                    DeploymentStatusButton()
                    IconButton(modifier = Modifier.size(38.dp), enabled = !checkingUpdate, onClick = {
                        checkingUpdate = true
                        scope.launch {
                            try {
                                val release = checkPublishedMRTTRelease(includeBetaUpdates)
                                val cached = settingsStore.updateLatestVersion.first()
                                settingsStore.saveUpdateState(System.currentTimeMillis(), release?.versionTag ?: cached,
                                    if (release == null) "Не удалось проверить" else "")
                                if (release != null && isNewerVersion(currentVersion, release.versionTag, includeBetaUpdates)) {
                                    pendingRelease = release
                                } else {
                                    val message = if (release == null) "Не удалось проверить обновления" else "Обновлений нет"
                                    Toast.makeText(context, message, Toast.LENGTH_SHORT).show()
                                }
                            } finally { checkingUpdate = false }
                        }
                    }) {
                        Box {
                            Icon(Icons.Filled.Refresh, contentDescription = "Проверить обновления",
                                tint = MaterialTheme.colorScheme.onSurface)
                            if (updateAvailable) Badge(
                                Modifier.align(Alignment.TopEnd).offset(x = 3.dp, y = (-3).dp),
                                containerColor = Color.White,
                            )
                        }
                    }
                    IconButton(modifier = Modifier.size(38.dp), onClick = {
                        selectedTab = 2
                        requestCreateProfile = true
                    }) {
                        Icon(Icons.Filled.ImportExport, contentDescription = "Импорт конфигурации", tint = MaterialTheme.colorScheme.onSurface)
                    }
                    IconButton(modifier = Modifier.size(38.dp), onClick = scanQr) {
                        Icon(Icons.Filled.QrCodeScanner, contentDescription = "Сканировать QR-код", tint = MaterialTheme.colorScheme.onSurface)
                    }
                    IconButton(modifier = Modifier.size(38.dp), onClick = { showQuickSettings = true }) {
                        Icon(Icons.Filled.Settings, contentDescription = "Настройки", tint = MaterialTheme.colorScheme.onSurface)
                    }
                }
            },
        ) { padding ->
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(padding)
                    .consumeWindowInsets(padding)
            ) {
                Box(Modifier.fillMaxSize().padding(bottom = navOverlayReserve)) {
                    tabStateHolder.SaveableStateProvider(selectedTab) {
                    when (selectedTab) {
                        0 -> ConnectionHome(
                            settingsStore = settingsStore,
                            openProfiles = { selectedTab = 2 },
                            onConnectRequested = { pendingSwitchToLogs = true },
                        )
                        5 -> if (currentTransport != null && transportDetails != null) {
                            SettingsTab(settingsStore, currentTransport, transportDetails, vkTeamsCreds)
                        }
                        1 -> ServersTab(serversStore, servers)
                        2 -> MrttProfiles(
                            state = profileList,
                            store = profilesStore,
                            hideAddress = hideProfileAddress,
                            scanQr = scanQr,
                            file = MainActivity.pendingFileUri.value,
                            onFileHandled = { MainActivity.pendingFileUri.value = null },
                            requestImport = requestCreateProfile,
                            onImportHandled = { requestCreateProfile = false },
                            link = pendingProfileLink ?: pendingQrText,
                            onLinkHandled = {
                                if (pendingProfileLink != null) MainActivity.pendingProfileLink.value = null
                                else pendingQrText = null
                            },
                        )
                        3 -> ExceptionsTab()
                        4 -> LogsTab()
                    }
                    }
                }

                ProxyNavigationBar(
                    navItems = activeNavItems,
                    selectedTab = selectedTab,
                    unreadErrors = unreadErrors,
                    tunnelRunning = tunnelRunning,
                    onTabSelected = { visualIndex ->
                        val tabId = activeNavItems.getOrNull(visualIndex)?.id ?: return@ProxyNavigationBar
                        if (selectedTab != tabId) {
                            view.performHapticFeedback(HapticFeedbackConstants.CLOCK_TICK)
                            selectedTab = tabId
                            if (tabId == 4) TunnelManager.clearUnreadErrors()
                        }
                    },
                    modifier = Modifier.align(Alignment.BottomCenter)
                )
            }
        }

    }

    if (showQuickSettings) MrttQuickSettings(settingsStore, themeMode, onThemeChange) { showQuickSettings = false }
    SshHostConfirmation()

    pendingRelease?.let { release ->
        AppUpdateDialog(
            release = release,
            onPostpone = {
                pendingRelease = null
                Toast.makeText(context, "Обновление отложено на 24 часа.", Toast.LENGTH_SHORT).show()
                scope.launch {
                    val now = System.currentTimeMillis()
                    settingsStore.saveUpdatePostpone(
                        version = release.versionTag,
                        until = now + 24L * 60L * 60L * 1000L
                    )
                }
            },
            onUpdate = {
                pendingRelease = null
                scope.launch {
                    openReleaseUrl(context, release.releaseUrl)
                }
            }
        )
    }

}

@Composable
private fun ProxyNavigationBar(
    navItems: List<NavItem>,
    selectedTab: Int,
    unreadErrors: Int,
    tunnelRunning: Boolean,
    onTabSelected: (Int) -> Unit,
    modifier: Modifier = Modifier
) {
    val colors = MaterialTheme.colorScheme
    val unselectedColor = colors.onSurfaceVariant
    val shellShape = RoundedCornerShape(28.dp)
    val tabShape = RoundedCornerShape(24.dp)
    val selectedIndex = navItems.indexOfFirst { it.id == selectedTab }.coerceAtLeast(0)
    val position = animateFloatAsState(selectedIndex.toFloat(), tween(180), label = "tab highlight")
    val textMeasurer = rememberTextMeasurer()
    Box(
        modifier = modifier
            .fillMaxWidth()
            .windowInsetsPadding(WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom))
            .padding(horizontal = 12.dp, vertical = 10.dp)
    ) {
        Surface(
            shape = shellShape,
            color = Color.Transparent,
            tonalElevation = 0.dp,
            modifier = Modifier.fillMaxWidth().mrttGlass(shellShape)
        ) {
            BoxWithConstraints(Modifier.fillMaxWidth().height(66.dp).padding(4.dp)) {
                val cell = maxWidth / navItems.size
                val labelStyle = MaterialTheme.typography.labelSmall.copy(fontSize = 10.sp, fontWeight = FontWeight.SemiBold)
                val density = LocalDensity.current
                val rtl = androidx.compose.ui.platform.LocalLayoutDirection.current == androidx.compose.ui.unit.LayoutDirection.Rtl
                val fontSizes = remember(navItems, labelStyle, cell, density, textMeasurer) {
                    val available = with(density) { (cell - 6.dp).toPx() }.coerceAtLeast(1f)
                    navItems.associate { item ->
                        val width = textMeasurer.measure(item.label, labelStyle, softWrap = false, maxLines = 1).size.width
                        item.id to (10f * (available / width.coerceAtLeast(1)).coerceAtMost(1f)).sp
                    }
                }
                Box(Modifier.width(cell).fillMaxHeight().graphicsLayer {
                    translationX = cell.toPx() * position.value * if (rtl) -1f else 1f
                }.mrttGlass(tabShape, selected = true))
                Row(
                    modifier = Modifier
                        .fillMaxSize()
                        .selectableGroup()
                ) {
                    navItems.forEachIndexed { index, item ->
                        val selected = item.id == selectedTab
                        val iconColor = if (selected) colors.onSurface else unselectedColor

                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .fillMaxHeight()
                                .clip(tabShape)
                                .selectable(selected, role = Role.Tab, onClick = { onTabSelected(index) }),
                            contentAlignment = Alignment.Center,
                        ) {
                            Column(Modifier.fillMaxSize(), verticalArrangement = Arrangement.Center,
                                horizontalAlignment = Alignment.CenterHorizontally) {
                            Box(contentAlignment = Alignment.TopEnd) {
                                Icon(
                                    // Плоские outlined-иконки; активная вкладка — через цветной контейнер.
                                    imageVector = if (item.id == selectedTab) item.selectedIcon else item.unselectedIcon,
                                    contentDescription = null,
                                    modifier = Modifier.size(22.dp),
                                    tint = iconColor
                                )
                                if (item.id == 4 && unreadErrors > 0) {
                                    Badge(
                                        containerColor = if (tunnelRunning) colors.primary else MRTTColors.warning,
                                        contentColor = colors.onPrimary,
                                        modifier = Modifier.offset(x = 5.dp, y = (-5).dp)
                                    ) {
                                        Text(if (unreadErrors > 99) "99+" else "$unreadErrors")
                                    }
                                }
                            }
                            Spacer(Modifier.height(4.dp))
                            Text(
                                text = item.label,
                                modifier = Modifier.fillMaxWidth().padding(horizontal = 3.dp),
                                textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                                style = MaterialTheme.typography.labelSmall.copy(
                                    fontSize = fontSizes.getValue(item.id),
                                ),
                                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                color = iconColor,
                                maxLines = 1,
                                softWrap = false,
                                overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                            )
                            }
                        }
                    }
                }
            }
        }
    }
}

private fun openReleaseUrl(context: Context, url: String) {
    try {
        val intent = Intent(Intent.ACTION_VIEW, Uri.parse(url)).apply {
            addCategory(Intent.CATEGORY_BROWSABLE)
        }
        context.startActivity(intent)
    } catch (_: Exception) {
        Toast.makeText(context, "Не удалось открыть ссылку", Toast.LENGTH_SHORT).show()
    }
}

@Composable
private fun AppBackdrop(modifier: Modifier = Modifier) {
    val background = MaterialTheme.colorScheme.background
    Box(modifier.background(background).drawWithCache {
        val shades = if (background.luminance() > 0.5f && size.width > 0f) {
            val colors = listOf(Color(0x1A46465A), Color.Transparent)
            listOf(
                Brush.radialGradient(colors, androidx.compose.ui.geometry.Offset(size.width * .92f, size.height * .10f), size.width * .85f),
                Brush.radialGradient(colors, androidx.compose.ui.geometry.Offset(size.width * .02f, size.height * .48f), size.width * .80f),
                Brush.radialGradient(colors, androidx.compose.ui.geometry.Offset(size.width * .80f, size.height * .95f), size.width * .90f),
            )
        } else emptyList()
        onDrawBehind { shades.forEach { drawRect(it) } }
    })
}
