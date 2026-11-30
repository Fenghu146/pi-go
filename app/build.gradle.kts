plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "dev.pigo"
    compileSdk = 36

    defaultConfig {
        applicationId = "dev.pigo"
        minSdk = 29
        targetSdk = 36
        versionCode = 1
        versionName = "0.1.0"
        // Default rootfs base URL; the wizard's sideload path does not need it.
        // Override at build time with -Ppigo.rootfsUrl=...
        buildConfigField("String", "ROOTFS_URL", "\"${project.findProperty("pigo.rootfsUrl") ?: ""}\"")
    }

    buildFeatures {
        buildConfig = true
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    kotlinOptions {
        jvmTarget = "17"
    }

    packaging {
        resources.excludes += setOf("/META-INF/{AL2.0,LGPL2.1}", "/META-INF/DEPENDENCIES")
    }
}

dependencies {
    // The UI is served by the Go control plane and rendered in a WebView, so
    // there is no Compose/UI toolkit here on purpose. Kotlin only needs the
    // host-side client (wizard/health) and the rootfs unpacker.
    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("org.apache.commons:commons-compress:1.27.1")
    implementation("com.github.luben:zstd-jni:1.5.7-3")

    testImplementation("junit:junit:4.13.2")
}
