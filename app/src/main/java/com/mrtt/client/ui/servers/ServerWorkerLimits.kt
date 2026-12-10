// SPDX-License-Identifier: GPL-3.0-only
package com.mrtt.client.ui

import android.content.Context
import com.mrtt.client.ManagedServer
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject

internal data class WorkerLimitState(val defaults: Map<String, String> = emptyMap())

private suspend fun limitsRequest(context: Context, server: ManagedServer, request: JSONObject): String =
    withContext(Dispatchers.IO) {
        ManagedServerSSH.connect(context, server).use { ssh ->
            val payload = request.toString().toByteArray()
            try { ssh.runRoot("/usr/local/bin/mrtt-server --worker-limits", payload) } finally { payload.fill(0) }
        }
    }

internal suspend fun loadWorkerLimits(context: Context, server: ManagedServer, passwords: List<String>): WorkerLimitState {
    val reply = JSONObject(limitsRequest(context, server, JSONObject().put("op", "get").put("passwords", JSONArray(passwords))))
    val defaults = reply.optJSONArray("defaults") ?: JSONArray()
    return WorkerLimitState(passwords.indices.associate { passwords[it] to defaults.optString(it) })
}

internal suspend fun setConfigDefaultProvider(context: Context, server: ManagedServer, password: String, provider: String) {
    limitsRequest(context, server, JSONObject().put("op", "default").put("password", password).put("provider", provider))
}
