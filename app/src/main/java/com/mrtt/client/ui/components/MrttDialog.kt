package com.mrtt.client.ui

import android.os.Build
import android.view.ViewGroup
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.ProvideTextStyle
import androidx.compose.material3.Surface
import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.luminance
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.unit.dp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat

@Composable
internal fun MrttMenu(expanded: Boolean, onDismissRequest: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    DropdownMenu(expanded = expanded, onDismissRequest = onDismissRequest, shape = MaterialTheme.shapes.large,
        containerColor = MaterialTheme.colorScheme.surfaceContainer, tonalElevation = 0.dp, content = content)
}

/**
 * Окно на весь экран, содержимое не заходит под системные кнопки, вырез и клавиатуру.
 *
 * С usePlatformDefaultWidth = false Compose меряет содержимое по высоте всего экрана, а окно
 * Android оставляет между системными панелями: низ содержимого уходит за его край. Здесь размер
 * задаёт само окно, а отступы приходят через WindowInsets.
 */
@Composable
internal fun FullScreenDialog(onDismissRequest: () -> Unit, content: @Composable ColumnScope.() -> Unit) {
    Dialog(onDismissRequest, properties = DialogProperties(decorFitsSystemWindows = false)) {
        val light = MaterialTheme.colorScheme.background.luminance() > .5f
        val window = (LocalView.current.parent as? DialogWindowProvider)?.window
        SideEffect {
            window?.run {
                setLayout(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) attributes = attributes.apply { fitInsetsTypes = 0 }
                // Окно закрашивает и место под системными панелями: значки должны быть видны на фоне.
                WindowCompat.getInsetsController(this, decorView).run {
                    isAppearanceLightStatusBars = light
                    isAppearanceLightNavigationBars = light
                }
            }
        }
        Surface(Modifier.fillMaxSize(), color = MaterialTheme.colorScheme.background, contentColor = MaterialTheme.colorScheme.onBackground) {
            Column(Modifier.fillMaxSize().safeDrawingPadding(), content = content)
        }
    }
}

@Composable
internal fun MrttDialog(
    onDismissRequest: () -> Unit,
    title: @Composable () -> Unit,
    text: @Composable () -> Unit,
    confirmButton: @Composable RowScope.() -> Unit,
    dismissButton: @Composable RowScope.() -> Unit = {},
) {
    val theme = MaterialTheme.colorScheme
    // Высота экрана в targetSdk 35 включает системные панели.
    val bars = WindowInsets.systemBars.let { insets -> with(LocalDensity.current) { (insets.getTop(this) + insets.getBottom(this)).toDp() } }
    val maxHeight = (LocalConfiguration.current.screenHeightDp.dp - 40.dp - bars).coerceAtLeast(160.dp)
    Dialog(onDismissRequest, properties = DialogProperties(usePlatformDefaultWidth = false)) {
        Surface(
            modifier = Modifier.widthIn(max = 480.dp).fillMaxWidth(.92f).heightIn(max = maxHeight),
            shape = MaterialTheme.shapes.extraLarge,
            color = theme.surfaceContainer,
            contentColor = theme.onSurface,
            border = BorderStroke(1.dp, theme.outlineVariant),
        ) {
            Column(Modifier.padding(horizontal = 18.dp, vertical = 16.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                ProvideTextStyle(MaterialTheme.typography.titleMedium) { title() }
                Column(Modifier.weight(1f, fill = false).verticalScroll(rememberScrollState())) {
                    ProvideTextStyle(MaterialTheme.typography.bodyMedium) { text() }
                }
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp, androidx.compose.ui.Alignment.End)) {
                    dismissButton()
                    confirmButton()
                }
            }
        }
    }
}
