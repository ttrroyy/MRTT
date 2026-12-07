import java.io.File
import java.util.Properties
import org.gradle.api.tasks.Exec

fun resolveBashExecutable(): String {
    val os = System.getProperty("os.name").orEmpty().lowercase()
    if (!os.contains("win")) return "bash"
    val candidates = buildList {
        System.getenv("MRTT_BASH")?.takeIf { it.isNotBlank() }?.let { add(File(it)) }
        System.getenv("ProgramFiles")?.let {
            add(File(it, "Git/bin/bash.exe"))
            add(File(it, "Git/usr/bin/bash.exe"))
        }
        System.getenv("ProgramFiles(x86)")?.let {
            add(File(it, "Git/bin/bash.exe"))
        }
        System.getenv("LOCALAPPDATA")?.let {
            add(File(it, "Programs/Git/bin/bash.exe"))
        }
        System.getenv("PATH")
            ?.split(File.pathSeparatorChar)
            ?.filter { it.isNotBlank() }
            ?.forEach { dir ->
                val normalized = dir.lowercase().replace('/', '\\')
                if (!normalized.endsWith("\\system32") && !normalized.contains("\\windowsapps")) {
                    add(File(dir, "bash.exe"))
                }
            }
    }
    return candidates.firstOrNull { it.isFile }?.absolutePath ?: "bash"
}

val bashExecutable = resolveBashExecutable()

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
}

android {
    val targetAbis = providers.gradleProperty("targetAbis")
        .orNull
        ?.split(',')
        ?.map { it.trim() }
        ?.filter { it.isNotEmpty() }
        ?.ifEmpty { null }
        ?: listOf("arm64-v8a", "armeabi-v7a", "x86_64")

    namespace = "com.mrtt.client"   
    compileSdk = 35
    
    defaultConfig {
        // Тот же пакет и ключ подписи, что у MRTT 1.0: 1.1 ставится поверх неё.
        applicationId = "app.mrtt"
        minSdk = 28
        targetSdk = 35
        versionCode = 257
        versionName = "1.8"

        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
        vectorDrawables {
            useSupportLibrary = true
        }

    }

    splits {
        abi {
            isEnable = true
            reset()
            include(*targetAbis.toTypedArray())
            isUniversalApk = targetAbis.size > 1
        }
    }

    val localProperties = Properties()
    val localPropertiesFile = rootProject.file("local.properties")
    if (localPropertiesFile.exists()) {
        localProperties.load(localPropertiesFile.inputStream())
    }
    val keyFile = localProperties.getProperty("KEYSTORE_FILE")?.takeIf { it.isNotBlank() }
    val resolvedKeyFile = keyFile?.let { rootDir.resolve(it).normalize() }

    signingConfigs {
        create("release") {
            if (resolvedKeyFile != null) {
                if (resolvedKeyFile.exists()) {
                    storeFile = resolvedKeyFile
                    storePassword = localProperties.getProperty("KEYSTORE_PASSWORD")
                    keyAlias = localProperties.getProperty("KEY_ALIAS")
                    keyPassword = localProperties.getProperty("KEY_PASSWORD")
                } else {
                    println("WARNING: Keystore file not found: $keyFile (resolved: ${resolvedKeyFile.absolutePath})")
                }
            }
            enableV1Signing = true
            enableV2Signing = true
            enableV3Signing = true
        }
    }

    buildTypes {
        getByName("debug") {
            applicationIdSuffix = ".debug"
        }
        getByName("release") {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(
                getDefaultProguardFile("proguard-android-optimize.txt"),
                "proguard-rules.pro"
            )
            val previewSigning = providers.gradleProperty("mrttPreviewSigning").orNull == "true"
            if (previewSigning) {
                applicationIdSuffix = ".preview"
                signingConfig = signingConfigs.getByName("debug")
            } else if (resolvedKeyFile != null && resolvedKeyFile.exists()) {
                signingConfig = signingConfigs.getByName("release")
                println("✅ Signing config applied: ${resolvedKeyFile.absolutePath}")
            }
        }
    }

    packaging {
        jniLibs {
            useLegacyPackaging = true
            excludes += "lib/x86/**"
        }
        resources {
            excludes += "/META-INF/{AL2.0,LGPL2.1}"
            excludes += "/META-INF/INDEX.LIST"
            excludes += "/META-INF/DEPENDENCIES"
            excludes += "DebugProbesKt.bin"
        }
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    lint {
        checkReleaseBuilds = false
        abortOnError = false
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    sourceSets {
        getByName("main") {
            jniLibs.setSrcDirs(listOf("src/main/jniLibs"))
        }
    }
}

tasks.register<Exec>("buildNativeLibs") {
    group = "build"
    description = "Build Go client binaries for Android ABIs and copy them into app/src/main/jniLibs"
    workingDir = rootDir
    commandLine(bashExecutable, "scripts/build-native-libs.sh")
    environment(
        "TARGET_ABIS",
        providers.gradleProperty("targetAbis").orNull?.replace(',', ' ')
            ?: "arm64-v8a armeabi-v7a x86_64",
    )
}

val linuxServerTasks = listOf("amd64", "arm64", "arm").map { arch ->
    val asset = if (arch == "arm") "server-linux-armv7" else "server-linux-$arch"
    tasks.register<Exec>("buildServerAsset_$arch") {
        workingDir = rootDir
        environment("GOOS", "linux")
        environment("GOARCH", arch)
        environment("CGO_ENABLED", "0")
        if (arch == "arm") environment("GOARM", "7")
        commandLine("go", "build", "-mod=readonly", "-trimpath", "-o",
            rootDir.resolve("app/src/main/assets/$asset").absolutePath, "./server")
    }
}

val cascadeClientTasks = listOf("amd64", "arm64", "arm").map { arch ->
    val asset = if (arch == "arm") "cascade-linux-armv7" else "cascade-linux-$arch"
    tasks.register<Exec>("buildCascadeAsset_$arch") {
        workingDir = rootDir.resolve("go_client")
        environment("GOOS", "linux")
        environment("GOARCH", arch)
        environment("CGO_ENABLED", "0")
        if (arch == "arm") environment("GOARM", "7")
        commandLine("go", "build", "-mod=readonly", "-trimpath", "-ldflags=-s -w -checklinkname=0", "-o",
            rootDir.resolve("app/src/main/assets/$asset").absolutePath, ".")
    }
}

tasks.register<Exec>("buildMdtt") {
    group = "build"
    description = "Build MDTT (libmdtt.so and server assets) for TURN over DNS"
    workingDir = rootDir
    commandLine(bashExecutable, "scripts/build-mdtt.sh")
    environment(
        "TARGET_ABIS",
        providers.gradleProperty("targetAbis").orNull?.replace(',', ' ')
            ?: "arm64-v8a armeabi-v7a x86_64",
    )
}

tasks.named("preBuild").configure {
    dependsOn("buildNativeLibs")
    dependsOn("buildMdtt")
    dependsOn(linuxServerTasks)
    dependsOn(cascadeClientTasks)
}

dependencies {
    testImplementation("junit:junit:4.13.2")
    testImplementation("org.json:json:20250107")
    implementation("androidx.core:core-ktx:1.15.0")
    implementation(platform("androidx.compose:compose-bom:2024.12.01"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.ui:ui-graphics")
    implementation("androidx.compose.ui:ui-tooling-preview")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.compose.material:material")
    implementation("androidx.compose.material3:material3")
    implementation("androidx.compose.material:material-icons-extended")
    implementation("androidx.activity:activity-compose:1.9.3")
    implementation("androidx.lifecycle:lifecycle-runtime-ktx:2.8.7")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:2.8.7")
    implementation("androidx.datastore:datastore-preferences:1.1.1")
    implementation("com.github.mwiede:jsch:0.2.26")
    // Ключи ed25519 в JSch на Android работают только с Bouncy Castle.
    implementation("org.bouncycastle:bcprov-jdk18on:1.85")
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")
    implementation("com.google.zxing:core:3.5.3")
    implementation("androidx.webkit:webkit:1.12.1")
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
}
