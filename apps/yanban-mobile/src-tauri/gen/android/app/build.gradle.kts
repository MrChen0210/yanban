import java.util.Properties
import org.jetbrains.kotlin.gradle.dsl.JvmTarget

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
    id("rust")
}

val tauriProperties = Properties().apply {
    val propFile = file("tauri.properties")
    if (propFile.exists()) {
        propFile.inputStream().use { load(it) }
    }
}

android {
    compileSdk = 36
    ndkVersion = "27.0.12077973"
    namespace = "cn.yanban.app"
    // Compress both ABIs in the universal APK. Android extracts the current ABI at install time.
    packaging { jniLibs { useLegacyPackaging = true } }
    // Release APK packaging does not require lint gating; the lint tool jar is not
    // available offline, so skip release lint to keep the build reproducible.
    lint {
        checkReleaseBuilds = false
        abortOnError = false
    }
    signingConfigs.getByName("debug") {
        // Runner-independent debug keystore: prefer YANBAN_DEBUG_KEYSTORE, else the
        // standard per-user Android debug keystore (~/.android/debug.keystore).
        // This is a debug keystore (alias/storepass/keypass unchanged), not a production key.
        storeFile = file(
            System.getenv("YANBAN_DEBUG_KEYSTORE")
                ?: "${System.getProperty("user.home")}/.android/debug.keystore"
        )
    }
    defaultConfig {
        manifestPlaceholders["usesCleartextTraffic"] = "false"
        applicationId = "cn.yanban.app"
        minSdk = 24
        targetSdk = 35
        versionCode = tauriProperties.getProperty("tauri.android.versionCode", "1").toInt()
        versionName = tauriProperties.getProperty("tauri.android.versionName", "1.0")
    }
    buildTypes {
        getByName("debug") {
            manifestPlaceholders["usesCleartextTraffic"] = "true"
            isDebuggable = true
            isJniDebuggable = true
            isMinifyEnabled = false
        }
        getByName("release") {
            // Release signing uses the local debug keystore (no production keystore provisioned).
            signingConfig = signingConfigs.getByName("debug")
            // Keep Tauri WebView bridge intact: default proguard rules are empty, R8 would strip it.
            isMinifyEnabled = false
            proguardFiles(
                *fileTree(".") {
                  include("**/*.pro")
                  exclude("build/**")
                }.files.toTypedArray()
            )
        }
    }
    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_1_8
        targetCompatibility = JavaVersion.VERSION_1_8
    }
    buildFeatures {
        buildConfig = true
    }
}

kotlin {
    compilerOptions {
        jvmTarget = JvmTarget.JVM_1_8
    }
}

rust {
    rootDirRel = "../../../"
}

dependencies {
    implementation("androidx.webkit:webkit:1.14.0")
    implementation("androidx.appcompat:appcompat:1.7.1")
    implementation("androidx.activity:activity-ktx:1.10.1")
    implementation("com.google.android.material:material:1.12.0")
    implementation("androidx.lifecycle:lifecycle-process:2.9.0")
    testImplementation("junit:junit:4.13.2")
    androidTestImplementation("androidx.test.ext:junit:1.1.4")
    androidTestImplementation("androidx.test.espresso:espresso-core:3.5.0")
}

apply(from = file("tauri.build.gradle.kts"))
