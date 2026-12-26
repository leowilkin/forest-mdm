// The Forest companion app for Android Enterprise devices. It installs APKs
// from Forest's app library as custom apps through Google's AMAPI SDK, the
// only way an app outside Google Play reaches a device managed with the
// Android Management API. See docs/platforms/android.md.
//
// Signing works as for the agent, with FOREST_COMPANION_KEYSTORE,
// FOREST_COMPANION_KEYSTORE_PASSWORD, FOREST_COMPANION_KEY_ALIAS and
// FOREST_COMPANION_KEY_PASSWORD. Managed Google Play keeps the key of the
// first upload: later uploads must be signed with it.
plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "se.alphabeti.forest.companion"
    compileSdk = 36

    defaultConfig {
        applicationId = "se.alphabeti.forest.companion"
        minSdk = 24
        targetSdk = 35
        versionCode = (System.getenv("FOREST_ANDROID_VERSION_CODE") ?: "1").toInt()
        versionName = System.getenv("FOREST_ANDROID_VERSION") ?: "0.1.0"
    }

    signingConfigs {
        create("release") {
            val store = System.getenv("FOREST_COMPANION_KEYSTORE")
            if (store != null) {
                storeFile = file(store)
                storePassword = System.getenv("FOREST_COMPANION_KEYSTORE_PASSWORD")
                keyAlias = System.getenv("FOREST_COMPANION_KEY_ALIAS")
                keyPassword = System.getenv("FOREST_COMPANION_KEY_PASSWORD")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = false
            signingConfig = if (System.getenv("FOREST_COMPANION_KEYSTORE") != null) {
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
        checkReleaseBuilds = false
    }
}

kotlin {
    compilerOptions {
        jvmTarget.set(org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17)
    }
}

dependencies {
    // Custom apps need AMAPI SDK 1.6.0 or newer.
    implementation("com.google.android.libraries.enterprise.amapi:amapi:1.11.0")
}
