package com.mrtt.client.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Update
import androidx.compose.material.icons.filled.Close
import androidx.compose.material3.IconButton
import androidx.compose.material3.Button
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.Dispatchers
import com.mrtt.client.DownloadState
import com.mrtt.client.downloadUpdate
import com.mrtt.client.installApk
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import com.mrtt.client.AppReleaseInfo
import com.mrtt.client.RemoteVersionSource

@Composable
internal fun AppUpdateDialog(
    release: AppReleaseInfo,
    onClose: () -> Unit,
    onPostpone: () -> Unit,
    onUpdate: () -> Unit
) {
    val isTagOnly = release.source == RemoteVersionSource.Tag
    val title = if (isTagOnly) "Найден новый tag" else "Доступно обновление"
    
    val downloads by DownloadTasks.entries.collectAsStateWithLifecycle()
    val updateTitle = "Обновление ${release.versionTag}"
    val currentDownload = downloads[DownloadTasks.UPDATE]
    val downloadState = currentDownload?.takeIf {
        it.title == updateTitle || it.state is DownloadState.Downloading || it.state == DownloadState.Cancelling
    }?.state ?: DownloadState.Idle
    val context = LocalContext.current
    
    val description = if (isTagOnly) {
        "На GitHub обнаружен более новый tag ${release.versionTag}. Похоже, опубликованный release ещё не догнал его."
    } else {
        "Вышла новая версия приложения ${release.versionTag}. Можно скачать и установить обновление автоматически."
    }

    Dialog(
        onDismissRequest = onClose,
        properties = DialogProperties(
            usePlatformDefaultWidth = false,
            dismissOnBackPress = true,
            dismissOnClickOutside = false
        )
    ) {
        Surface(
            shape = RoundedCornerShape(28.dp),
            color = MaterialTheme.colorScheme.surface,
            contentColor = MaterialTheme.colorScheme.onSurface,
            tonalElevation = 8.dp,
            modifier = Modifier.fillMaxWidth(0.92f)
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 22.dp, vertical = 20.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp)
            ) {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Icon(
                        imageVector = Icons.Default.Update,
                        contentDescription = null,
                        tint = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.size(20.dp)
                    )
                    Column(Modifier.weight(1f).padding(start = 10.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        Text(
                            text = title,
                            style = MaterialTheme.typography.titleMedium,
                            fontWeight = FontWeight.Bold,
                            color = MaterialTheme.colorScheme.primary
                        )
                        Text(
                            text = release.versionTag,
                            style = MaterialTheme.typography.bodyMedium,
                            fontWeight = FontWeight.SemiBold,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                    IconButton(onClick = onClose) { Icon(Icons.Filled.Close, "Закрыть окно") }
                }

                Text(
                    text = description,
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    lineHeight = 20.sp
                )

                if (release.releaseNotes.isNotBlank()) {
                    Text(
                        text = release.releaseNotes,
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurface,
                        lineHeight = 18.sp,
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(max = 180.dp)
                            .verticalScroll(rememberScrollState()),
                    )
                }

                if (release.isPrerelease) {
                    Text(
                        text = "Предрелиз (beta)",
                        style = MaterialTheme.typography.labelMedium,
                        color = MaterialTheme.colorScheme.tertiary,
                    )
                }

                HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant.copy(alpha = 0.35f))

                when (val state = downloadState) {
                    DownloadState.Idle, DownloadState.Cancelled, is DownloadState.Error -> {
                        if (state == DownloadState.Cancelled) Text("Загрузка отменена", style = MaterialTheme.typography.bodySmall)
                        if (state is DownloadState.Error) {
                            Text("Ошибка загрузки: ${state.message}", color = MaterialTheme.colorScheme.error, style = MaterialTheme.typography.bodySmall)
                        }
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.spacedBy(12.dp)
                        ) {
                            OutlinedButton(
                                onClick = onPostpone,
                                modifier = Modifier
                                    .weight(1f)
                                    .height(50.dp),
                                shape = RoundedCornerShape(22.dp)
                            ) {
                                Text("Позже", fontWeight = FontWeight.SemiBold)
                            }
        
                            Button(
                                onClick = {
                                    if (release.downloadUrl != null && !isTagOnly) {
                                        DownloadTasks.start(DownloadTasks.UPDATE, updateTitle) { progress ->
                                            var file: java.io.File? = null
                                            downloadUpdate(context.applicationContext, release.downloadUrl, release.versionTag)
                                                .flowOn(Dispatchers.IO).collect { result ->
                                                    when (result) {
                                                        is DownloadState.Downloading -> progress(result.progress)
                                                        is DownloadState.Finished -> file = result.file
                                                        is DownloadState.Error -> error(result.message)
                                                        else -> Unit
                                                    }
                                                }
                                            checkNotNull(file)
                                        }
                                    } else {
                                        onUpdate() // Fallback to browser
                                    }
                                },
                                modifier = Modifier
                                    .weight(1f)
                                    .height(50.dp),
                                shape = RoundedCornerShape(22.dp)
                            ) {
                                Text(if (release.downloadUrl != null && !isTagOnly) "Скачать" else "В браузере", fontWeight = FontWeight.Bold)
                            }
                        }
                    }
                    is DownloadState.Downloading -> DownloadProgress(currentDownload?.title ?: updateTitle, state.progress) {
                        DownloadTasks.stop(DownloadTasks.UPDATE)
                    }
                    DownloadState.Cancelling -> Text("Отмена загрузки…", style = MaterialTheme.typography.bodySmall)
                    is DownloadState.Finished -> {
                        Button(onClick = {
                            state.file?.let { installApk(context, it) }
                            onClose()
                        }) { Text("Установить") }
                    }
                }
            }
        }
    }
}
