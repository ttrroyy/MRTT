package com.mrtt.client

import android.app.Application
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.launch

class MrttApplication : Application() {
    override fun onCreate() {
        super.onCreate()
        NotificationHelper.ensureTunnelChannel(this)
        DeployManager.init(this)
        AppShortcuts.refreshAsync(this)
        // Правила DNS без подключения уступают место туннелю и возвращаются после него.
        scope.launch {
            combine(TunnelManager.running, TunnelManager.isConnecting) { running, connecting -> running to connecting }
                .distinctUntilChanged().collect { (running, connecting) ->
                    LocalDns.sync(this@MrttApplication)
                    if (running || !connecting) launch(Dispatchers.IO) { refreshAdLists() }
                }
        }
    }

    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    private suspend fun refreshAdLists() {
        if (DnsRules.load(this).adBlock) AdLists(this).update(force = false)
    }
}
