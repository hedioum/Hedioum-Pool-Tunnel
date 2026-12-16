import java.util.Properties

plugins {
    id("com.android.application")
    // The Flutter Gradle Plugin must be applied after the Android and Kotlin Gradle plugins.
    id("dev.flutter.flutter-gradle-plugin")
}

// The release key, so that the system installer accepts the app's own updates: every
// APK of a release must carry the same signature as the installed one. It comes from the
// environment (CI: see docs/UPDATES.md) or from android/key.properties (storeFile,
// storePassword, keyAlias, keyPassword), which git ignores. Without it, release builds
// keep the debug key: fine for testing, never for a release.
val releaseKey: Map<String, String>? = run {
    val file = rootProject.file("key.properties")
    val props = Properties()
    if (file.isFile) file.inputStream().use { props.load(it) }
    fun value(env: String, prop: String) = System.getenv(env)?.takeIf { it.isNotEmpty() } ?: props.getProperty(prop)?.takeIf { it.isNotEmpty() }
    val key = mapOf(
        "storeFile" to value("ANDROID_KEYSTORE_FILE", "storeFile"),
        "storePassword" to value("ANDROID_KEYSTORE_PASSWORD", "storePassword"),
        "keyAlias" to value("ANDROID_KEY_ALIAS", "keyAlias"),
        "keyPassword" to value("ANDROID_KEY_PASSWORD", "keyPassword"),
    )
    if (key.values.all { it != null }) key.mapValues { it.value!! } else null
}

android {
    namespace = "com.hedioum.app"
    compileSdk = flutter.compileSdkVersion
    ndkVersion = flutter.ndkVersion

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    defaultConfig {
        applicationId = "com.hedioum.app"
        minSdk = 28
        targetSdk = flutter.targetSdkVersion
        // Uses the version code from pubspec.yaml. When using split APKs, 1000 * ABI_VERSION
        // is added automatically by Flutter. (https://developer.android.com/studio/build/configure-apk-splits#configure-APK-versions)
        // You can force using the value of versionCode by specifying the `-P force-version-code-ignoring-abi=true`
        // flag during build.
        versionCode = flutter.versionCode
        versionName = flutter.versionName
    }

    packaging {
        // The app is passed around as a file, so a small download matters more than the copy
        // Android then unpacks at install time.
        jniLibs.useLegacyPackaging = true
    }

    signingConfigs {
        releaseKey?.let { key ->
            create("release") {
                storeFile = rootProject.file(key.getValue("storeFile"))
                storePassword = key.getValue("storePassword")
                keyAlias = key.getValue("keyAlias")
                keyPassword = key.getValue("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            signingConfig = if (releaseKey != null) {
                signingConfigs.getByName("release")
            } else {
                logger.warn("No release key: this release build is signed with the debug key and cannot update a released app.")
                signingConfigs.getByName("debug")
            }
        }
    }
}

kotlin {
    compilerOptions {
        jvmTarget = org.jetbrains.kotlin.gradle.dsl.JvmTarget.JVM_17
    }
}

dependencies {
    // Reads and draws QR codes without Google's services.
    implementation("com.journeyapps:zxing-android-embedded:4.3.0")
}

flutter {
    source = "../.."
}
