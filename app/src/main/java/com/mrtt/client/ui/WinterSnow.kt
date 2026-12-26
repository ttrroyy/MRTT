package com.mrtt.client.ui

import android.animation.ValueAnimator
import android.os.PowerManager
import androidx.compose.foundation.layout.Spacer
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameMillis
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.repeatOnLifecycle
import kotlin.math.sin
import kotlinx.coroutines.delay

/** Место снежинки в dp, радиус в dp и непрозрачность 0–255. */
internal data class Snowflake(val x: Float, val y: Float, val radius: Float, val alpha: Int)

internal fun snowflakeCount(widthDp: Float, heightDp: Float): Int = (widthDp * heightDp / 7000f).toInt().coerceIn(16, 60)

/** Доли золотого сечения раскладывают снежинки ровно без таблицы случайных чисел; место зависит только от времени. */
internal fun snowflake(index: Int, seconds: Float, widthDp: Float, heightDp: Float): Snowflake {
    fun part(step: Double) = ((index + 1) * step % 1.0).toFloat()
    val near = part(.7548776662)
    val path = heightDp + 12f
    val y = (part(.5698402910) * path + seconds * (9f + near * 20f)) % path - 6f
    val sway = sin(seconds * (.25f + part(.4142135624) * .4f) + index) * (6f + near * 10f)
    return Snowflake(part(.6180339887) * widthDp + sway, y, .8f + near * 1.1f, 70 + (near * 110f).toInt())
}

/**
 * Снег палитры «Зима» поверх экрана. Касаний не принимает, TalkBack его не видит. В фоне остановлен; при выключенных
 * анимациях и в энергосбережении снежинки стоят на месте.
 */
@Composable
internal fun WinterSnow(modifier: Modifier = Modifier) {
    val lifecycle = LocalLifecycleOwner.current.lifecycle
    val power = LocalContext.current.getSystemService(PowerManager::class.java)
    var seconds by remember { mutableFloatStateOf(0f) }
    LaunchedEffect(lifecycle) {
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            var last = 0L
            var checked = 0L
            while (true) {
                val now = withFrameMillis { it }
                if (now - checked >= 2_000L) { // энергосбережение могут включить и при открытом приложении
                    checked = now
                    if (power?.isPowerSaveMode == true || !ValueAnimator.areAnimatorsEnabled()) {
                        last = 0L
                        checked = 0L
                        delay(2_000)
                        continue
                    }
                }
                if (last != 0L) seconds += (now - last).coerceIn(0L, 100L) / 1000f
                last = now
                delay(25) // со следующим кадром экрана выходит около 30 кадров в секунду
            }
        }
    }
    Spacer(modifier.drawBehind {
        val unit = 1.dp.toPx()
        val width = size.width / unit
        val height = size.height / unit
        if (width <= 0f || height <= 0f) return@drawBehind
        repeat(snowflakeCount(width, height)) {
            val flake = snowflake(it, seconds, width, height)
            drawCircle(Color(225, 232, 255, flake.alpha), flake.radius * unit, Offset(flake.x * unit, flake.y * unit))
        }
    })
}
