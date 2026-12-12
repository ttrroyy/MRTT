package com.mrtt.client.ui

import android.graphics.BitmapFactory
import androidx.compose.foundation.Image
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.produceState
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.unit.dp
import com.mrtt.client.PeerAddress
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.net.HttpURLConnection
import java.net.InetAddress
import java.net.URL
import java.util.Locale
import java.util.concurrent.ConcurrentHashMap

internal suspend fun lookupServerCountry(address: String): String = withContext(Dispatchers.IO) {
    val host = PeerAddress.host(address.trim()).removeSurrounding("[", "]")
    val literal = host.matches(Regex("[0-9]+(?:[.][0-9]+){3}")) ||
        ':' in host && host.matches(Regex("[0-9a-fA-F:.]+"))
    if (!literal) return@withContext ""
    try {
        val ip = InetAddress.getByName(host)
        if (ip.isAnyLocalAddress || ip.isLoopbackAddress || ip.isLinkLocalAddress ||
            ip.isSiteLocalAddress || ip.isMulticastAddress) return@withContext ""
        URL("https://ipapi.co/$host/country/").readRegionAsset { connection ->
            connection.inputStream.use { input ->
                val first = input.read()
                val second = input.read()
                if (first !in 65..90 || second !in 65..90) "" else "${first.toChar()}${second.toChar()}"
            }
        }.takeIf { it in Locale.getISOCountries() }.orEmpty()
    } catch (e: CancellationException) { throw e }
    catch (_: Exception) { "" }
}

private fun <T> URL.readRegionAsset(read: (HttpURLConnection) -> T): T {
    val connection = (openConnection() as HttpURLConnection).apply {
        connectTimeout = 2_500
        readTimeout = 2_500
        instanceFollowRedirects = false
    }
    try {
        check(connection.responseCode == 200)
        return read(connection)
    } finally { connection.disconnect() }
}

private val flagCache = ConcurrentHashMap<String, ImageBitmap>()

@Composable
internal fun ServerCountryFlag(country: String) {
    if (country !in Locale.getISOCountries()) return
    val flag by produceState<ImageBitmap?>(flagCache[country], country) {
        if (value == null) value = withContext(Dispatchers.IO) {
            try {
                URL("https://flagcdn.com/32x24/${country.lowercase(Locale.ROOT)}.png").readRegionAsset { connection ->
                    connection.inputStream.use { BitmapFactory.decodeStream(it)?.asImageBitmap() }
                }?.also { flagCache[country] = it }
            } catch (e: CancellationException) { throw e }
            catch (_: Exception) { null }
        }
    }
    flag?.let {
        Image(it, Locale("", country).displayCountry, Modifier.size(20.dp, 15.dp).clip(RoundedCornerShape(2.dp)),
            contentScale = ContentScale.FillBounds)
    }
}
