package com.mrtt.client

import org.json.JSONArray
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class UpdateReleaseTest {
    @Test
    fun newerReleaseIsSelectedBeforeItsApkIsUploaded() {
        val releases = JSONArray("""
            [
              {"tag_name":"v1.8","html_url":"https://example.test/1.8",
               "assets":[{"name":"arm64-v8a.apk","browser_download_url":"https://example.test/old.apk"}]},
              {"tag_name":"v1.9","html_url":"https://example.test/1.9","assets":[]}
            ]
        """.trimIndent())
        val selected = requireNotNull(selectPublishedRelease(releases, false, arrayOf("arm64-v8a")))
        assertEquals("v1.9", selected.versionTag)
        assertEquals("https://example.test/1.9", selected.releaseUrl)
        assertNull(selected.downloadUrl)
    }
}
