package com.mrtt.client.ui

import android.net.Uri
import android.view.ViewGroup
import android.webkit.CookieManager
import android.webkit.WebResourceError
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebSettings
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.FrameLayout
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.safeDrawingPadding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.Alignment
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import com.mrtt.client.ManagedServer
import com.mrtt.client.PersonalMax
import com.mrtt.client.createAuthWebView
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withContext
import org.json.JSONObject
import kotlin.coroutines.resume

private const val MAX_WEB = "https://web.max.ru"
private val groupIdPattern = Regex("-?[0-9]{1,63}")
private val accountIdPattern = Regex("[A-Za-z0-9_-]{1,64}")

@Composable
internal fun MaxOwnerDialog(server: ManagedServer? = null, existingId: String? = null,
    onSaved: suspend (String) -> Unit = {}, onClose: () -> Unit) {
    val context = LocalContext.current
    val background = MaterialTheme.colorScheme.background.toArgb()
    val pageScheme = if (MaterialTheme.colorScheme.background.luminance() < .5f) "dark" else "light"
    var account by remember { mutableStateOf(existingId ?: "max-owner") }
    var opened by remember { mutableStateOf(server == null) }
    var busy by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf("") }
    var view by remember { mutableStateOf<WebView?>(null) }
    val owner = LocalLifecycleOwner.current
    var status by remember { mutableStateOf("Ожидание входа. Войдите в свой аккаунт MAX.") }
    var failure by remember { mutableStateOf(false) }
    var loadError by remember { mutableStateOf<String?>(null) }
    var saved by remember { mutableStateOf(false) }
    var pageReady by remember { mutableStateOf(false) }
    var retry by remember { mutableIntStateOf(0) }
    val currentOnSaved by rememberUpdatedState(onSaved)
    DisposableEffect(view, owner) {
        val browser = view
        val observer = androidx.lifecycle.LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_START) browser?.onResume()
            if (event == Lifecycle.Event.ON_STOP) browser?.onPause()
        }
        owner.lifecycle.addObserver(observer)
        onDispose { owner.lifecycle.removeObserver(observer) }
    }
    LaunchedEffect(view, retry, pageReady, loadError) {
        if (view == null || pageReady || loadError != null) return@LaunchedEffect
        owner.lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            delay(30_000)
            loadError = "Форма входа MAX не загрузилась."
        }
    }
    LaunchedEffect(view, retry, loadError) {
        val browser = view ?: return@LaunchedEffect
        if (loadError != null) return@LaunchedEffect
        owner.lifecycle.repeatOnLifecycle(Lifecycle.State.RESUMED) {
            while (!saved && !failure) {
                val response = kotlinx.coroutines.withTimeoutOrNull(4000) { suspendCancellableCoroutine<String?> { waiter ->
                    browser.evaluateJavascript(readMAXSession) { if (waiter.isActive) waiter.resume(it) }
                } }
                val session = runCatching { JSONObject(response.orEmpty()) }.getOrNull()
                if (session != null) {
                    if (session.optBoolean("ready")) pageReady = true
                    val token = session.optString("token")
                    val device = session.optString("device")
                    val chat = maxGroupFromUrl(session.optString("url"))
                    // Группы MAX имеют отрицательный ID, личные чаты — положительный.
                    // Раньше привязывался первый открытый чат: написал кому-то в этом
                    // окне — и привязка указывала на личную переписку вместо группы.
                    val group = chat?.takeIf { it.startsWith("-") }
                    if (token.length in 32..8192 && token.none(Char::isWhitespace)) {
                         status = if (existingId != null) "Откройте группу в MAX, чтобы обновить привязку."
                         else "Вход выполнен. Создайте группу в MAX или откройте существующую."
                        if (chat != null && group == null) status = "Это личный чат. Для привязки откройте группу."
                        if (group != null && device.length in 4..128 && device.none(Char::isWhitespace)) {
                            busy = true
                            status = "Группа найдена — сохраняем привязку…"
                            val agent = JSONObject().put("deviceType", "WEB").put("pushDeviceType", "WEBPUSH")
                                .put("appVersion", "26.10.3").put("deviceName", "Android WebView")
                                .put("osVersion", android.os.Build.VERSION.RELEASE)
                            for ((key, field) in listOf("headerUserAgent" to "agent", "locale" to "locale",
                                "deviceLocale" to "locale", "screen" to "screen", "timezone" to "zone")) {
                                agent.put(key, session.optString(field))
                            }
                            val body = JSONObject().put("transport", "web").put("group_id", group)
                                .put("token", token).put("device_id", device).put("user_agent", agent).toString().toByteArray()
                            try {
                                withContext(Dispatchers.IO) {
                                    if (server == null) PersonalMax(context).bind(JSONObject(body.toString(Charsets.UTF_8)))
                                    else ManagedServerSSH.connect(context, server).use { it.runRoot(providerImportCommand(account), body) }
                                }
                                currentOnSaved(account)
                                saved = true
                                // Страница — живой клиент MAX с той же сессией: оставленная
                                // открытой, она спорила бы с привязкой за токен, а переписка
                                // в ней шла бы уже в сессии туннеля.
                                browser.loadUrl("about:blank")
                                status = "Токен и группа привязаны. MAX готов к подключению."
                            } catch (e: CancellationException) { throw e }
                            catch (_: Exception) {
                                failure = true
                                status = if (server == null) "Не удалось сохранить привязку MAX на телефоне."
                                    else "Не удалось сохранить привязку. Проверьте SSH и обновите сервер MRTT."
                            } finally {
                                body.fill(0)
                                busy = false
                            }
                        }
                    }
                }
                if (!saved && !failure) delay(1500)
            }
        }
    }
    if (opened) {
        Dialog(onDismissRequest = { if (!busy) onClose() }, properties = DialogProperties(usePlatformDefaultWidth = false)) {
            Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background, contentColor = MaterialTheme.colorScheme.onBackground) {
                Column(Modifier.fillMaxSize().safeDrawingPadding().imePadding()) {
                    Row(Modifier.fillMaxWidth().padding(start = 16.dp, end = 4.dp),
                        horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                        Text("Привязка MAX", style = MaterialTheme.typography.titleMedium)
                        IconButton(onClick = onClose, enabled = !busy) { Icon(Icons.Filled.Close, "Закрыть") }
                    }
                    Text(if (saved) status else loadError ?: if (pageReady) status else "Загружаем MAX…",
                        Modifier.padding(horizontal = 16.dp, vertical = 8.dp), style = MaterialTheme.typography.bodySmall,
                        color = if (!saved && (failure || loadError != null)) MaterialTheme.colorScheme.error else MaterialTheme.colorScheme.onSurfaceVariant)
                    Box(Modifier.fillMaxWidth().weight(1f), contentAlignment = Alignment.Center) {
                        AndroidView(factory = { ctx ->
                            val browser = createAuthWebView(ctx, pageScheme == "dark", background).apply {
                                settings.javaScriptEnabled = true
                                settings.domStorageEnabled = true
                                settings.javaScriptCanOpenWindowsAutomatically = false
                                settings.setSupportMultipleWindows(false)
                                settings.useWideViewPort = true
                                settings.loadWithOverviewMode = true
                                settings.allowFileAccess = false
                                settings.allowContentAccess = false
                                settings.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
                                val cookies = CookieManager.getInstance()
                                cookies.setAcceptCookie(true)
                                cookies.setAcceptThirdPartyCookies(this, false)
                                webViewClient = object : WebViewClient() {
                                    override fun shouldOverrideUrlLoading(v: WebView, r: WebResourceRequest): Boolean {
                                        if (allowedMAXPage(r.url) || r.url.toString() == "about:blank") return false
                                        if (r.isForMainFrame && !pageReady) loadError = "MAX перенаправил на неподдерживаемую страницу."
                                        return true
                                    }

                                    override fun onPageStarted(v: WebView, url: String, favicon: android.graphics.Bitmap?) {
                                        pageReady = false
                                    }

                                    override fun onPageFinished(v: WebView, url: String) {
                                        if (Uri.parse(url).host == "web.max.ru") {
                                            v.evaluateJavascript(maxPageTheme(pageScheme), null)
                                        }
                                    }

                                    override fun onReceivedError(v: WebView, r: WebResourceRequest, error: WebResourceError) {
                                        if (r.isForMainFrame || !pageReady && isMAXScript(r.url)) {
                                            loadError = "Не удалось загрузить MAX. Проверьте подключение к интернету."
                                        }
                                    }

                                    override fun onReceivedHttpError(v: WebView, r: WebResourceRequest, response: WebResourceResponse) {
                                        if (r.isForMainFrame || !pageReady && isMAXScript(r.url)) {
                                            loadError = "MAX не загрузился (HTTP ${response.statusCode})."
                                        }
                                    }
                                }
                            }
                            FrameLayout(ctx).apply {
                                descendantFocusability = ViewGroup.FOCUS_AFTER_DESCENDANTS
                                addView(browser, FrameLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT))
                                view = browser
                                post {
                                    if (view === browser) {
                                        browser.requestFocus()
                                        browser.loadUrl(MAX_WEB)
                                    }
                                }
                            }
                        }, modifier = Modifier.fillMaxSize(), onReset = null, onRelease = { container ->
                            val browser = container.getChildAt(0) as WebView
                            view = null
                            browser.stopLoading()
                            container.removeView(browser)
                            browser.destroy()
                        })
                        if (!saved && ((!pageReady && loadError == null && !failure) || busy)) CircularProgressIndicator()
                    }
                    if (saved) {
                        Button(
                            onClick = onClose,
                            modifier = Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 12.dp, bottom = 24.dp),
                        ) { Text("Готово") }
                    } else if (failure || loadError != null) TextButton(onClick = {
                        if (loadError != null) {
                            pageReady = false
                            loadError = null
                            view?.loadUrl(MAX_WEB, mapOf("Cache-Control" to "no-cache"))
                        }
                        failure = false
                        retry++
                    }) { Text("Повторить") }
                }
            }
        }
        return
    }
    MrttDialog(
        onDismissRequest = { if (!busy) onClose() },
        title = { Text("Привязка MAX") },
        text = {
            Column {
                if (!opened) {
                    if (existingId == null) OutlinedTextField(account, { account = it.take(64) },
                        label = { Text("ID аккаунта на VPS") }, singleLine = true, shape = MaterialTheme.shapes.small)
                    Text("Войдите в свой аккаунт. Сессия будет сохранена на VPS по SSH. При первой настройке служба MRTT перезапустится.")
                }
                if (message.isNotEmpty()) Text(message)
            }
        },
        confirmButton = {
            TextButton(
                enabled = accountIdPattern.matches(account), onClick = { opened = true },
            ) { Text("Открыть MAX") }
        },
        dismissButton = { TextButton(enabled = !busy, onClick = onClose) { Text("Закрыть") } },
    )
}

private fun allowedMAXPage(uri: Uri): Boolean = uri.scheme == "https" && uri.userInfo == null &&
    uri.port in listOf(-1, 443) && uri.host?.let { host ->
        host == "web.max.ru" || host == "vk.com" || host.endsWith(".vk.com") || host == "vk.ru" || host.endsWith(".vk.ru")
    } == true

private fun isMAXScript(uri: Uri): Boolean = uri.host == "web.max.ru" && uri.path.orEmpty().endsWith(".js")

private fun maxPageTheme(scheme: String) = """
    (() => {
        if (location.origin !== '$MAX_WEB') return;
        const root = document.documentElement;
        root.style.colorScheme = '$scheme';
        try {
            const theme = JSON.parse(localStorage.getItem('__oneme_theme') || '{}');
            if (theme.colorScheme !== '$scheme') {
                theme.colorScheme = '$scheme';
                localStorage.setItem('__oneme_theme', JSON.stringify(theme));
            }
        } catch (_) {}
        root.dataset.colorScheme = '$scheme';
    })()
""".trimIndent()

private fun maxGroupFromUrl(url: String): String? {
    val uri = Uri.parse(url)
    if (!allowedMAXPage(uri) || uri.host != "web.max.ru") return null
    val segments = uri.pathSegments
    val path = if (segments.firstOrNull() in listOf("chat", "chats", "c")) segments.getOrNull(1) else segments.firstOrNull()
    return (listOf(path) + listOf("chat_id", "chatId", "chat", "chat_id_str").map { uri.getQueryParameter(it) })
        .firstOrNull { it != null && groupIdPattern.matches(it) }
}

internal fun providerImportCommand(id: String): String = """
    set -eu
    umask 077
    test -x /usr/local/bin/mrtt-server
    systemctl is-active --quiet mrtt
    exec 9>/run/lock/mrtt-max-owner
    flock -x 9
    restart=0
    test -f /etc/mrtt/turn-bindings.json && test -d /etc/mrtt/max-accounts || restart=1
    install -d -m 0700 /etc/mrtt/max-accounts
    if [ ! -e /etc/mrtt/max.key ]; then
        key=${'$'}(mktemp /etc/mrtt/.max-key.XXXXXXXX)
        trap 'rm -f -- "${'$'}key"' EXIT
        openssl rand -base64 32 > "${'$'}key"
        mv -T -- "${'$'}key" /etc/mrtt/max.key
    fi
    /usr/local/bin/mrtt-server --provider-accounts-dir /etc/mrtt/max-accounts \
        --provider-key-file /etc/mrtt/max.key --provider-import '$id'
    if [ ! -e /etc/mrtt/turn-bindings.json ]; then
        registry=${'$'}(mktemp /etc/mrtt/.bindings.XXXXXXXX)
        printf '%s\n' '{"grants":{}}' > "${'$'}registry"
        mv -T -- "${'$'}registry" /etc/mrtt/turn-bindings.json
    fi
    if [ "${'$'}restart" = 1 ]; then systemctl restart mrtt; fi
    systemctl is-active --quiet mrtt
""".trimIndent().also { require(accountIdPattern.matches(id)) }

private val readMAXSession = """
    (() => {
        const app = document.getElementById('app') || document.body;
        const ready = !!app && !!app.querySelector('button, input, [role="button"]') && app.innerText.trim().length > 20;
        if (location.origin !== '$MAX_WEB' || !ready) return {ready};
        const parse = value => { try { return JSON.parse(value); } catch { return value; } };
        const auth = parse(localStorage.getItem('__oneme_auth'));
        if (typeof auth?.token !== 'string') return {ready};
        const keys = ['__oneme_device_id', '__oneme_deviceId', 'oneme_device_id', 'deviceId', 'device_id', 'deviceID'];
        const fields = value => [value?.deviceId, value?.device_id, value?.deviceID, value?.device?.id];
        const candidates = [...fields(auth)];
        for (const key of keys) {
            const value = parse(localStorage.getItem(key));
            candidates.push(value, ...fields(value));
        }
        for (const key of Object.keys(localStorage)) {
            if (key.startsWith('__oneme_')) candidates.push(...fields(parse(localStorage.getItem(key))));
        }
        const device = candidates.find(value => typeof value === 'string' && /^[^\s]{4,128}${'$'}/.test(value));
        return {ready, url: location.href, token: auth.token, device, agent: navigator.userAgent, locale: navigator.language,
            screen: screen.width + 'x' + screen.height + ' ' + devicePixelRatio + 'x',
            zone: Intl.DateTimeFormat().resolvedOptions().timeZone};
    })()
""".trimIndent()
