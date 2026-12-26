package com.mrtt.client.ui

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class WinterSnowTest {
    @Test
    fun flakesStayWithinTheAgreedLook() {
        assertEquals(16, snowflakeCount(200f, 200f))
        assertEquals(41, snowflakeCount(360f, 800f))
        assertEquals(60, snowflakeCount(1280f, 800f))
        for (index in 0 until 60) for (seconds in listOf(0f, 1f, 59.5f, 3600f, 86_400f)) {
            val flake = snowflake(index, seconds, 360f, 800f)
            assertTrue("$flake", flake.radius in .8f..1.9f && flake.alpha in 70..180)
            assertTrue("$flake", flake.y in -6f..806f && flake.x in -16f..376f)
        }
    }
}
