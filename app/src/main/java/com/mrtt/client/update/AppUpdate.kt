package com.mrtt.client

import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import android.util.Log
import androidx.core.content.FileProvider
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileOutputStream
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

const val UPDATE_CHECK_NEVER = -1
const val DEFAULT_UPDATE_CHECK_INTERVAL_HOURS = 12

private const val UPDATE_LOG_TAG = "MRTT"
private const val GITHUB_RELEASES_URL = "https://api.github.com/repos/ttrroyy/MRTT/releases?per_page=30"
private const val GITHUB_LATEST_RELEASE_URL = "https://api.github.com/repos/ttrroyy/MRTT/releases/latest"
private const val GITHUB_LATEST_RELEASE_WEB_URL = "https://github.com/ttrroyy/MRTT/releases/latest"
private const val GITHUB_RELEASE_TAG_URL_PREFIX = "https://github.com/ttrroyy/MRTT/releases/tag/"
private const val GITHUB_RELEASE_BY_TAG_URL_PREFIX = "https://api.github.com/repos/ttrroyy/MRTT/releases/tags/"
private const val GITHUB_TAGS_URL = "https://api.github.com/repos/ttrroyy/MRTT/tags?per_page=100"
private const val GITHUB_TAG_TREE_URL_PREFIX = "https://github.com/ttrroyy/MRTT/tree/"
private const val GITHUB_API_RATE_LIMIT_FALLBACK_MS = 30L * 60L * 1000L
private const val EXPECTED_APK_PACKAGE = "app.mrtt"
private const val MAX_CHECKSUM_BYTES = 64 * 1024
private val VERSION_NUMBER_REGEX = Regex("\\d+(?:\\.\\d+)*")

@Volatile
private var githubApiCooldownUntilMs = 0L
private val apkSha256ByUrl = ConcurrentHashMap<String, String>()
private val checksumAssetByApkUrl = ConcurrentHashMap<String, Pair<String, String>>()

fun updateIntervalHoursToMillis(hours: Int): Long? = when {
    hours <= 0 -> null
    else -> hours * 60L * 60L * 1000L
}

data class AppReleaseInfo(
    val versionTag: String,
    val releaseUrl: String,
    val source: RemoteVersionSource,
    val downloadUrl: String? = null,
    val releaseNotes: String = "",
    val isPrerelease: Boolean = false,
    val sha256: String? = null,
)

enum class RemoteVersionSource {
    Release,
    Tag
}

internal suspend fun checkPublishedMRTTRelease(includePrerelease: Boolean): AppReleaseInfo? =
    withContext(Dispatchers.IO) { fetchLatestReleaseFromList(includePrerelease) }

suspend fun fetchLatestReleaseInfo(
    localVersion: String? = null,
    includePrerelease: Boolean = false,
): AppReleaseInfo? = withContext(Dispatchers.IO) {
    if (BuildConfig.APPLICATION_ID.startsWith("app.mrtt")) return@withContext null
    // Сначала API — там есть assets/.apk. Веб-редирект раньше брался первым и
    // возвращал версию без downloadUrl → в UI всегда «В браузере».
    var latestRelease = fetchReleaseFromLatestEndpoint(includePrerelease)
        ?: fetchLatestReleaseFromList(includePrerelease)
        ?: fetchReleaseFromLatestWebRedirect(includePrerelease)

    if (latestRelease != null &&
        latestRelease.source == RemoteVersionSource.Release &&
        latestRelease.downloadUrl.isNullOrBlank()
    ) {
        latestRelease = enrichReleaseWithAssets(latestRelease) ?: latestRelease
    }

    val latestTag = if (includePrerelease) null else fetchLatestTagFromList()

    when {
        latestRelease == null -> latestTag
        latestTag == null -> latestRelease
        isNewerVersion(latestRelease.versionTag, latestTag.versionTag, includePrerelease) -> latestTag
        else -> latestRelease
    }
}

fun isNewerVersion(local: String, remote: String, includePrerelease: Boolean = false): Boolean {
    val localParsed = parseVersionTag(local)
    val remoteParsed = parseVersionTag(remote)
    if (remoteParsed.core.isEmpty()) return false
    if (localParsed.core.isEmpty()) return true

    val maxLen = maxOf(localParsed.core.size, remoteParsed.core.size)
    for (i in 0 until maxLen) {
        val localPart = localParsed.core.getOrElse(i) { 0 }
        val remotePart = remoteParsed.core.getOrElse(i) { 0 }
        if (remotePart > localPart) return true
        if (remotePart < localPart) return false
    }

    val localPre = localParsed.prerelease
    val remotePre = remoteParsed.prerelease
    if (localPre == null && remotePre == null) return false
    if (localPre == null && remotePre != null) return includePrerelease
    if (localPre != null && remotePre == null) return true
    return comparePrerelease(remotePre!!, localPre!!) > 0
}

private data class ParsedVersionTag(
    val core: List<Int>,
    val prerelease: String?,
)

private fun parseVersionTag(version: String): ParsedVersionTag {
    val normalized = normalizeVersionTag(version).removePrefix("v").removePrefix("V")
    val coreMatch = VERSION_NUMBER_REGEX.find(normalized)?.value ?: return ParsedVersionTag(emptyList(), null)
    val core = coreMatch.split('.').mapNotNull { it.toIntOrNull() }
    val suffix = normalized
        .removePrefix(coreMatch)
        .trim()
        .trimStart('-')
        .takeIf { it.isNotEmpty() }
    return ParsedVersionTag(core, suffix)
}

private fun comparePrerelease(remote: String, local: String): Int {
    val remoteNums = Regex("\\d+").findAll(remote).map { it.value.toInt() }.toList()
    val localNums = Regex("\\d+").findAll(local).map { it.value.toInt() }.toList()
    val max = maxOf(remoteNums.size, localNums.size)
    for (i in 0 until max) {
        val r = remoteNums.getOrElse(i) { 0 }
        val l = localNums.getOrElse(i) { 0 }
        if (r != l) return r.compareTo(l)
    }
    return remote.compareTo(local, ignoreCase = true)
}

private fun fetchLatestReleaseFromList(includePrerelease: Boolean): AppReleaseInfo? {
    val response = fetchGitHubApi(GITHUB_RELEASES_URL) ?: return null
    val releases = try {
        JSONArray(response)
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: failed to parse releases list", e)
        return null
    }

    var bestRelease: AppReleaseInfo? = null
    for (i in 0 until releases.length()) {
        val json = releases.optJSONObject(i) ?: continue
        if (json.optBoolean("draft")) continue
        if (!includePrerelease && json.optBoolean("prerelease")) continue
        val release = json.toAppReleaseInfo() ?: continue
        if (release.versionTag.contains("-legacy", ignoreCase = true)) continue
        if (bestRelease == null || isNewerVersion(bestRelease.versionTag, release.versionTag, includePrerelease)) {
            bestRelease = release
        }
    }
    return bestRelease
}

private fun fetchLatestTagFromList(): AppReleaseInfo? {
    val response = fetchGitHubApi(GITHUB_TAGS_URL) ?: return null
    val tags = try {
        JSONArray(response)
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: failed to parse tags list", e)
        return null
    }

    var bestTag: AppReleaseInfo? = null
    for (i in 0 until tags.length()) {
        val json = tags.optJSONObject(i) ?: continue
        val tagName = normalizeVersionTag(json.optString("name"))
        if (tagName.isBlank()) continue
        val tag = AppReleaseInfo(
            versionTag = tagName,
            releaseUrl = "$GITHUB_TAG_TREE_URL_PREFIX$tagName",
            source = RemoteVersionSource.Tag,
            downloadUrl = null
        )
        if (bestTag == null || isNewerVersion(bestTag.versionTag, tag.versionTag)) {
            bestTag = tag
        }
    }
    return bestTag
}

private fun fetchReleaseFromLatestEndpoint(includePrerelease: Boolean): AppReleaseInfo? {
    val response = fetchGitHubApi(GITHUB_LATEST_RELEASE_URL) ?: return null
    val json = try {
        JSONObject(response)
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: failed to parse latest release", e)
        return null
    }
    if (!includePrerelease && json.optBoolean("prerelease")) return null
    return json.toAppReleaseInfo()
}

private fun fetchReleaseFromLatestWebRedirect(includePrerelease: Boolean): AppReleaseInfo? {
    var conn: HttpURLConnection? = null
    return try {
        conn = URL(GITHUB_LATEST_RELEASE_WEB_URL).openConnection() as HttpURLConnection
        applyNoCacheHeaders(conn)
        conn.instanceFollowRedirects = false
        conn.requestMethod = "GET"
        conn.setRequestProperty("Accept", "text/html,*/*")
        conn.setRequestProperty("User-Agent", "MRTTAndroid/${BuildConfig.VERSION_NAME}")
        conn.connectTimeout = 8_000
        conn.readTimeout = 8_000

        val responseCode = conn.responseCode
        val location = conn.getHeaderField("Location")
        if (!location.isNullOrBlank()) {
            val releaseUrl = URL(URL(GITHUB_LATEST_RELEASE_WEB_URL), location).toString()
            val versionTag = extractTagFromReleaseUrl(releaseUrl)
            if (!versionTag.isNullOrBlank()) {
                return AppReleaseInfo(versionTag, releaseUrl, RemoteVersionSource.Release, null)
            }
        }

        if (responseCode in 200..299) {
            val response = conn.inputStream.bufferedReader().use { it.readText() }
            val versionTag = Regex("/releases/tag/([^\"?#<]+)").find(response)?.groupValues?.getOrNull(1)
            if (!versionTag.isNullOrBlank()) {
                return AppReleaseInfo(versionTag, "$GITHUB_RELEASE_TAG_URL_PREFIX$versionTag", RemoteVersionSource.Release, null)
            }
        }

        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: GitHub web fallback returned $responseCode")
        null
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: GitHub web fallback failed", e)
        null
    } finally {
        conn?.disconnect()
    }
}

private fun fetchGitHubApi(url: String): String? {
    val now = System.currentTimeMillis()
    if (now < githubApiCooldownUntilMs) return null
    return fetchHttpText(
        url = url,
        sourceLabel = "GitHub API",
        accept = "application/vnd.github+json",
        isGitHubApi = true
    )
}

private fun fetchHttpText(
    url: String,
    sourceLabel: String,
    accept: String,
    isGitHubApi: Boolean = false
): String? {
    var conn: HttpURLConnection? = null
    return try {
        conn = URL(url).openConnection() as HttpURLConnection
        applyNoCacheHeaders(conn)
        conn.requestMethod = "GET"
        conn.setRequestProperty("Accept", accept)
        if (isGitHubApi) {
            conn.setRequestProperty("X-GitHub-Api-Version", "2022-11-28")
        }
        conn.setRequestProperty("User-Agent", "MRTTAndroid/${BuildConfig.VERSION_NAME}")
        conn.connectTimeout = 8_000
        conn.readTimeout = 8_000

        val responseCode = conn.responseCode
        val stream = if (responseCode in 200..299) conn.inputStream else conn.errorStream
        val response = stream?.bufferedReader()?.use { it.readText() }.orEmpty()

        if (responseCode in 200..299) {
            if (isGitHubApi) githubApiCooldownUntilMs = 0L
            response
        } else {
            if (isGitHubApi) noteGitHubApiCooldown(conn, responseCode, response)
            Log.w(
                UPDATE_LOG_TAG,
                "[WARN] Update check: $sourceLabel returned $responseCode ${response.take(300)}"
            )
            null
        }
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: $sourceLabel request failed", e)
        null
    } finally {
        conn?.disconnect()
    }
}

private fun applyNoCacheHeaders(conn: HttpURLConnection) {
    conn.useCaches = false
    conn.setRequestProperty("Cache-Control", "no-cache, no-store, max-age=0")
    conn.setRequestProperty("Pragma", "no-cache")
    conn.setRequestProperty("Expires", "0")
}

private fun noteGitHubApiCooldown(conn: HttpURLConnection, responseCode: Int, response: String) {
    if (responseCode != HttpURLConnection.HTTP_FORBIDDEN && responseCode != 429) return
    val now = System.currentTimeMillis()
    val retryAfterUntil = conn.getHeaderField("Retry-After")?.trim()?.toLongOrNull()?.takeIf { it > 0L }?.let { now + it * 1000L }
    val rateLimitResetUntil = conn.getHeaderField("X-RateLimit-Reset")?.trim()?.toLongOrNull()?.takeIf { it > 0L }?.let { it * 1000L }
    val fallbackUntil = now + if (response.contains("rate limit", ignoreCase = true)) GITHUB_API_RATE_LIMIT_FALLBACK_MS else 5L * 60L * 1000L
    val cooldownUntil = listOfNotNull(retryAfterUntil, rateLimitResetUntil).filter { it > now }.minOrNull() ?: fallbackUntil
    if (cooldownUntil > githubApiCooldownUntilMs) {
        githubApiCooldownUntilMs = cooldownUntil
        Log.w(
            UPDATE_LOG_TAG,
            "[WARN] Update check: GitHub API cooldown ${(cooldownUntil - now) / 1000}s after HTTP $responseCode"
        )
    }
}

private fun enrichReleaseWithAssets(info: AppReleaseInfo): AppReleaseInfo? {
    val tag = normalizeVersionTag(info.versionTag).ifBlank { return null }
    val response = fetchGitHubApi("$GITHUB_RELEASE_BY_TAG_URL_PREFIX$tag")
        ?: fetchGitHubApi("$GITHUB_RELEASE_BY_TAG_URL_PREFIX${tag.removePrefix("v")}")
        ?: return null
    val json = try {
        JSONObject(response)
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Update check: failed to enrich release assets for $tag", e)
        return null
    }
    return json.toAppReleaseInfo()?.copy(
        releaseUrl = info.releaseUrl.ifBlank { json.optString("html_url").trim() }
    )
}

private data class SelectedApkAsset(
    val name: String,
    val url: String,
    val sha256: String? = null,
    val checksumUrl: String? = null,
)

private fun parseSha256Digest(raw: String?): String? {
    val s = raw?.trim()?.lowercase(Locale.US) ?: return null
    val hex = if (s.startsWith("sha256:")) s.removePrefix("sha256:") else s
    return hex.takeIf { it.length == 64 && it.all { c -> c in '0'..'9' || c in 'a'..'f' } }
}

private fun pickApkAsset(assets: JSONArray): SelectedApkAsset? {
    data class ApkAsset(val name: String, val url: String, val sha256: String?)
    data class TextAsset(val name: String, val url: String)
    val apks = mutableListOf<ApkAsset>()
    val checksumAssets = mutableListOf<TextAsset>()
    for (i in 0 until assets.length()) {
        val asset = assets.optJSONObject(i) ?: continue
        val name = asset.optString("name")
        val url = asset.optString("browser_download_url").trim()
        if (name.isBlank() || url.isBlank()) continue
        if (name.endsWith(".apk", ignoreCase = true)) {
            val digest = parseSha256Digest(asset.optString("digest"))
            apks += ApkAsset(name, url, digest)
        } else if (
            name.endsWith(".sha256", ignoreCase = true) ||
            name.endsWith(".sha256sum", ignoreCase = true) ||
            name.endsWith(".sha256.txt", ignoreCase = true) ||
            name.equals("sha256sums.txt", ignoreCase = true) ||
            name.equals("checksums.txt", ignoreCase = true) ||
            name.equals("SHA256SUMS", ignoreCase = true)
        ) {
            checksumAssets += TextAsset(name, url)
        }
    }
    if (apks.isEmpty()) return null
    val chosen = apks.firstOrNull { it.name.contains("universal", ignoreCase = true) }
        ?: apks.firstOrNull { it.name.contains("arm64", ignoreCase = true) }
        ?: apks.first()
    val matchingChecksumUrl = checksumAssets.firstOrNull {
        it.name.equals("${chosen.name}.sha256", ignoreCase = true) ||
            it.name.equals("${chosen.name}.sha256sum", ignoreCase = true) ||
            it.name.equals("${chosen.name}.sha256.txt", ignoreCase = true)
    }?.url ?: checksumAssets.firstOrNull {
        it.name.equals("sha256sums.txt", ignoreCase = true) ||
            it.name.equals("checksums.txt", ignoreCase = true) ||
            it.name.equals("SHA256SUMS", ignoreCase = true)
    }?.url
    chosen.sha256?.let { apkSha256ByUrl[chosen.url] = it }
    if (chosen.sha256 == null && matchingChecksumUrl != null) {
        checksumAssetByApkUrl[chosen.url] = chosen.name to matchingChecksumUrl
    }
    return SelectedApkAsset(chosen.name, chosen.url, chosen.sha256, matchingChecksumUrl)
}

private fun JSONObject.toAppReleaseInfo(): AppReleaseInfo? {
    val versionTag = normalizeVersionTag(optString("tag_name"))
    val releaseUrl = optString("html_url").trim()
    if (versionTag.isBlank() || releaseUrl.isBlank()) return null

    val assets = optJSONArray("assets")
    val selected = if (assets != null) pickApkAsset(assets) else null

    return AppReleaseInfo(
        versionTag,
        releaseUrl,
        RemoteVersionSource.Release,
        selected?.url,
        releaseNotes = optString("body").trim(),
        isPrerelease = optBoolean("prerelease"),
        sha256 = selected?.sha256,
    )
}

private fun normalizeVersionTag(version: String): String {
    val trimmed = version.trim()
    if (trimmed.isBlank()) return ""
    return if (trimmed.startsWith("v", ignoreCase = true)) trimmed else "v$trimmed"
}

private fun extractTagFromReleaseUrl(releaseUrl: String): String? {
    val marker = "/releases/tag/"
    val index = releaseUrl.indexOf(marker)
    if (index < 0) return null
    return releaseUrl.substring(index + marker.length)
        .substringBefore("?")
        .substringBefore("#")
        .substringBefore("/")
        .takeIf { it.isNotBlank() }
        ?.let(::normalizeVersionTag)
}

sealed class DownloadState {
    object Idle : DownloadState()
    data class Downloading(val progress: Float) : DownloadState()
    data class Finished(val file: File) : DownloadState()
    data class Error(val message: String) : DownloadState()
}

private fun fetchSha256FromChecksumAsset(checksumUrl: String, apkFileName: String): String? {
    var conn: HttpURLConnection? = null
    return try {
        conn = URL(checksumUrl).openConnection() as HttpURLConnection
        applyNoCacheHeaders(conn)
        conn.requestMethod = "GET"
        conn.connectTimeout = 10_000
        conn.readTimeout = 10_000
        conn.setRequestProperty("User-Agent", "MRTTAndroid/${BuildConfig.VERSION_NAME}")
        conn.instanceFollowRedirects = true
        if (conn.responseCode !in 200..299) return null
        val contentLength = conn.contentLengthLong
        if (contentLength > MAX_CHECKSUM_BYTES) return null
        val buffer = ByteArray(4096)
        val out = ByteArrayOutputStream()
        var total = 0
        conn.inputStream.use { input ->
            while (true) {
                val read = input.read(buffer)
                if (read == -1) break
                total += read
                if (total > MAX_CHECKSUM_BYTES) return null
                out.write(buffer, 0, read)
            }
        }
        val text = out.toByteArray().toString(Charsets.UTF_8)
        parseSha256FromText(text, apkFileName)
    } catch (e: Exception) {
        Log.w(UPDATE_LOG_TAG, "[WARN] Failed to fetch APK checksum from $checksumUrl", e)
        null
    } finally {
        conn?.disconnect()
    }
}

private fun parseSha256FromText(text: String, apkFileName: String): String? {
    val lines = text.lineSequence().map { it.trim() }.filter { it.isNotEmpty() }.toList()
    if (lines.isEmpty()) return null
    val hexRegex = Regex("""\b([0-9a-fA-F]{64})\b""")
    // Prefer a line explicitly mentioning the APK filename
    val namedLine = lines.firstOrNull { it.contains(apkFileName, ignoreCase = true) }
    if (namedLine != null) {
        return hexRegex.find(namedLine)?.groupValues?.get(1)?.lowercase(Locale.US)
    }
    // Single-hash file (e.g., <apk>.sha256)
    if (lines.size == 1) {
        return hexRegex.find(lines.first())?.groupValues?.get(1)?.lowercase(Locale.US)
    }
    return null
}

private fun verifyDownloadedApk(context: Context, apkFile: File): Boolean {
    if (!apkFile.isFile || apkFile.length() == 0L) return false
    val pm = context.packageManager
    val pkgInfo = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
        pm.getPackageArchiveInfo(apkFile.absolutePath, PackageManager.PackageInfoFlags.of(0))
    } else {
        @Suppress("DEPRECATION")
        pm.getPackageArchiveInfo(apkFile.absolutePath, 0)
    } ?: return false
    val pkgName = pkgInfo.packageName ?: return false
    return pkgName == EXPECTED_APK_PACKAGE || pkgName == context.packageName
}

fun downloadUpdate(
    context: Context,
    downloadUrl: String,
    versionTag: String,
    expectedSha256: String? = null,
): Flow<DownloadState> = flow {
    emit(DownloadState.Downloading(0f))
    var conn: HttpURLConnection? = null
    var apkFile: File? = null
    try {
        val updatesDir = File(context.cacheDir, "updates")
        if (!updatesDir.exists()) updatesDir.mkdirs()

        // Clean up old updates
        updatesDir.listFiles()?.forEach { it.delete() }

        val safeTag = versionTag.replace(Regex("[^A-Za-z0-9._-]"), "_")
        val targetFile = File(updatesDir, "MRTT_$safeTag.apk")
        apkFile = targetFile

        conn = URL(downloadUrl).openConnection() as HttpURLConnection
        conn.requestMethod = "GET"
        conn.connectTimeout = 15_000
        conn.readTimeout = 15_000
        conn.setRequestProperty("User-Agent", "MRTTAndroid/${BuildConfig.VERSION_NAME}")
        conn.instanceFollowRedirects = true

        val responseCode = conn.responseCode
        if (responseCode !in 200..299) {
            emit(DownloadState.Error("HTTP $responseCode"))
            return@flow
        }

        val totalBytes = conn.contentLengthLong
        val inputStream = conn.inputStream
        val outputStream = FileOutputStream(targetFile)
        val digest = MessageDigest.getInstance("SHA-256")

        val buffer = ByteArray(8192)
        var bytesRead: Int
        var downloadedBytes = 0L
        var lastEmitTime = 0L

        inputStream.use { input ->
            outputStream.use { output ->
                while (input.read(buffer).also { bytesRead = it } != -1) {
                    if (!currentCoroutineContext().isActive) {
                        targetFile.delete()
                        throw CancellationException("Download cancelled")
                    }
                    output.write(buffer, 0, bytesRead)
                    digest.update(buffer, 0, bytesRead)
                    downloadedBytes += bytesRead

                    val now = System.currentTimeMillis()
                    if (totalBytes > 0 && now - lastEmitTime > 100) {
                        lastEmitTime = now
                        emit(DownloadState.Downloading(downloadedBytes.toFloat() / totalBytes.toFloat()))
                    }
                }
            }
        }

        if (!currentCoroutineContext().isActive) {
            targetFile.delete()
            throw CancellationException("Download cancelled")
        }

        val resolvedChecksum = parseSha256Digest(expectedSha256)
            ?: apkSha256ByUrl[downloadUrl]
            ?: checksumAssetByApkUrl[downloadUrl]?.let { (apkName, checksumUrl) ->
                fetchSha256FromChecksumAsset(checksumUrl, apkName) ?: run {
                    targetFile.delete()
                    emit(DownloadState.Error("Не удалось проверить контрольную сумму APK"))
                    return@flow
                }
            }

        if (resolvedChecksum != null) {
            val actualSha256 = digest.digest().joinToString("") { "%02x".format(it.toInt() and 0xff) }
            if (!actualSha256.equals(resolvedChecksum, ignoreCase = true)) {
                Log.e(UPDATE_LOG_TAG, "APK SHA-256 mismatch: expected=$resolvedChecksum actual=$actualSha256")
                targetFile.delete()
                emit(DownloadState.Error("Контрольная сумма APK не совпадает"))
                return@flow
            }
        }

        if (!verifyDownloadedApk(context, targetFile)) {
            Log.e(UPDATE_LOG_TAG, "Downloaded file is not a valid MRTT APK: ${targetFile.absolutePath}")
            targetFile.delete()
            emit(DownloadState.Error("Загруженный файл не является корректным APK MRTT"))
            return@flow
        }

        emit(DownloadState.Finished(targetFile))
    } catch (e: CancellationException) {
        apkFile?.delete()
        throw e
    } catch (e: Exception) {
        apkFile?.delete()
        emit(DownloadState.Error(e.message ?: "Unknown error"))
    } finally {
        conn?.disconnect()
    }
}

fun installApk(context: Context, apkFile: File) {
    try {
        if (!verifyDownloadedApk(context, apkFile)) {
            Log.e(UPDATE_LOG_TAG, "Refusing to install invalid or mismatched APK: ${apkFile.absolutePath}")
            return
        }
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", apkFile)
        val intent = Intent(Intent.ACTION_VIEW).apply {
            setDataAndType(uri, "application/vnd.android.package-archive")
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION
        }
        context.startActivity(intent)
    } catch (e: Exception) {
        Log.e(UPDATE_LOG_TAG, "Failed to install APK", e)
    }
}
