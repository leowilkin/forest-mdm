// The Forest agent for Android: a device-owner app with no dependencies
// beyond the Kotlin standard library, so it builds from a small, auditable
// set of artifacts.
//
// Signing: set FOREST_ANDROID_KEYSTORE, FOREST_ANDROID_KEYSTORE_PASSWORD,
// FOREST_ANDROID_KEY_ALIAS and FOREST_ANDROID_KEY_PASSWORD to sign the
// release build with your key. Devices provisioned with one key only accept
// updates of the agent signed with the same key. Without them the release
// build is signed with the debug key, which is fine for a test device.
plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "se.alphabeti.forest.agent"
    compileSdk = 36

    defaultConfig {
        applicationId = "se.alphabeti.forest.agent"
        minSdk = 24
        targetSdk = 35
        versionCode = (System.getenv("FOREST_ANDROID_VERSION_CODE") ?: "1").toInt()
        versionName = System.getenv("FOREST_ANDROID_VERSION") ?: "0.1.0"
    }

    signingConfigs {
        create("release") {
            val store = System.getenv("FOREST_ANDROID_KEYSTORE")
            if (store != null) {
                storeFile = file(store)
                storePassword = System.getenv("FOREST_ANDROID_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("FOREST_ANDROID_KEY_ALIAS")
                keyPassword = System.getenv("FOREST_ANDROID_KEY_PASSWORD")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = if (System.getenv("FOREST_ANDROID_KEYSTORE") != null) {
                signingConfigs.getByName("release")
            } else {
                signingConfigs.getByName("debug")
            }
        }
    }

    buildFeatures {
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    lint {
        // Lint downloads its own artifacts; the build stays offline without it.
        checkReleaseBuilds = false
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
    }
}
