buildscript {
    // AGP 8.10 asks for an older Kotlin runtime than the Kotlin plugin
    // brings; use the plugin's, so one Kotlin version is in the build.
    configurations.classpath {
        resolutionStrategy.eachDependency {
            if (requested.group == "org.jetbrains.kotlin" && requested.name in setOf("kotlin-stdlib", "kotlin-reflect")) {
                useVersion(if (requested.name == "kotlin-reflect") "2.1.0" else "2.2.20")
            }
        }
    }
}

plugins {
    id("com.android.application") version "8.10.1" apply false
    id("org.jetbrains.kotlin.android") version "2.2.20" apply false
}
