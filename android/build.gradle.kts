buildscript {
    // AGP 8.10 asks for an older Kotlin runtime than the Kotlin plugin
    // brings; use the plugin's, so one Kotlin version is in the build.
    configurations.classpath {
        resolutionStrategy.eachDependency {
            if (requested.group == "org.jetbrains.kotlin" && requested.name in setOf("kotlin-stdlib", "kotlin-reflect")) {
                useVersion("2.4.21")
            }
        }
    }
}

plugins {
    id("com.android.application") version "8.10.1" apply false
    // 2.4: the AMAPI SDK (companion app) is built with Kotlin 2.4.
    id("org.jetbrains.kotlin.android") version "2.4.21" apply false
}
