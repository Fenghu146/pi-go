import java.util.zip.ZipFile

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.android")
}

android {
    namespace = "dev.pigo"
    compileSdk = 36

    defaultConfig {
        applicationId = "dev.pigo"
        // Must stay <= targetSdk: the runtime-exec decision needs targetSdk 28.
        minSdk = 28
        // 28 on purpose: SELinux refuses execute of app-data files for targetSdk >= 29
        // (untrusted_app), and proot has to execve the guest binaries in files/rootfs.
        // See docs/decisions/targetsdk-28.md.
        targetSdk = 28
        versionCode = 2
        versionName = "0.1.1"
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

    testOptions {
        unitTests.isReturnDefaultValues = true
    }
}

dependencies {
    // The UI is served by the Go control plane and rendered in a WebView. No
    // native-library dependencies here on purpose (see AGENTS.md): rootfs
    // archives are gzip, decompressed with java.util.zip.
    implementation("org.apache.commons:commons-compress:1.27.1")

    testImplementation("junit:junit:4.13.2")
}

/**
 * Lists native libraries shipped inside dependencies. Android cannot load the
 * linux/glibc `.so` files that desktop libraries bundle, so anything printed
 * here needs a real arm64 Android build or a different library.
 */
tasks.register("scanNativeLibs") {
    group = "verification"
    description = "Warn about dependencies that ship .so files"
    doLast {
        configurations.filter { it.isCanBeResolved }.forEach { cfg ->
            runCatching {
                cfg.resolvedConfiguration.resolvedArtifacts.forEach { artifact ->
                    val file = artifact.file
                    if (file.extension == "jar" || file.extension == "aar") {
                        runCatching {
                            ZipFile(file).use { zip ->
                                val natives = zip.entries().asSequence()
                                    .filter { it.name.endsWith(".so") }
                                    .map { it.name }
                                    .take(5)
                                    .toList()
                                if (natives.isNotEmpty()) {
                                    println("warning: ${artifact.moduleVersion.id} ships native libs: $natives")
                                }
                            }
                        }
                    }
                }
            }
        }
        println("scanNativeLibs done")
    }
}
