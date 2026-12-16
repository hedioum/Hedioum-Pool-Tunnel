package com.hedioum.app

import android.Manifest
import android.annotation.SuppressLint
import android.app.Activity
import android.content.ClipData
import android.content.ClipDescription
import android.content.ClipboardManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.net.Uri
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import android.os.IBinder
import android.os.Parcel
import android.os.PersistableBundle
import android.os.PowerManager
import android.provider.Settings
import android.view.WindowManager
import androidx.core.content.FileProvider
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.EncodeHintType
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import com.google.zxing.qrcode.QRCodeWriter
import com.journeyapps.barcodescanner.CaptureActivity
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import java.io.ByteArrayOutputStream
import kotlin.concurrent.thread

/** The window, and what only Android can do for it. The pages talk to the service themselves. */
class MainActivity : FlutterActivity() {
    private var binder: IBinder? = null
    private val service = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, b: IBinder?) {
            binder = b
        }

        override fun onServiceDisconnected(name: ComponentName?) {
            binder = null
        }
    }

    /** Waits for another screen: the permission, the camera, a file. */
    private class Waiting(val result: MethodChannel.Result, val then: (Intent?) -> Any?)

    private val waiting = mutableMapOf<Int, Waiting>()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        bindService(Intent(this, TunnelService::class.java), service, Context.BIND_AUTO_CREATE)
    }

    override fun onDestroy() {
        unbindService(service)
        super.onDestroy()
    }

    /**
     * Pictures of every screen from made-up data (lib/shots.dart), only when adb asked for
     * them: `adb shell setprop debug.hedioum.shots 1`. No app can set that property, so no
     * app can make this window show made-up screens; and arguments from an intent are never
     * passed on.
     */
    private val shots: Boolean by lazy {
        runCatching {
            ProcessBuilder("getprop", "debug.hedioum.shots").start().inputStream.bufferedReader().readText().trim() == "1"
        }.getOrDefault(false)
    }

    override fun getDartEntrypointArgs(): List<String>? {
        if (!shots) return null
        val dir = getExternalFilesDir("shots") ?: return null // adb pulls it from Android/data
        return listOf("--shots", dir.path, "--shots-name", "android-api${Build.VERSION.SDK_INT}")
    }

    override fun configureFlutterEngine(engine: FlutterEngine) {
        super.configureFlutterEngine(engine)
        MethodChannel(engine.dartExecutor.binaryMessenger, "hedioum").setMethodCallHandler { call, result ->
            try {
                handle(call, result)
            } catch (e: Exception) {
                result.error("android", e.message ?: e.toString(), null)
            }
        }
    }

    /** The phone, and what Android logged when the service died. An app sees only its own log. */
    private fun crash(): String {
        val log = ProcessBuilder(
            "logcat", "-d", "-v", "time", "-b", "main,crash",
            "DEBUG:V", "libc:F", "AndroidRuntime:E", "linker:W", "*:S",
        ).redirectErrorStream(true).start()
        return "${Build.MANUFACTURER} ${Build.MODEL}, Android ${Build.VERSION.RELEASE}, ${Build.SUPPORTED_ABIS.joinToString()}\n" +
            log.inputStream.bufferedReader().readText().takeLast(20_000)
    }

    private fun handle(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "socket" -> result.success(noBackupFilesDir.resolve("state/service.sock").path)
            "shots_done" -> {
                result.success(null)
                if (shots) finishAndRemoveTask()
            }
            "connect" -> connect(result)
            "system" -> result.success(system())
            "crash" -> thread {
                val text = runCatching(::crash).getOrElse { it.toString() }
                runOnUiThread { result.success(text) }
            }
            "language" -> {
                getSharedPreferences("app", MODE_PRIVATE).edit().putString("language", call.arguments as String).apply()
                Lang.save(this, call.arguments as String)
                result.success(null)
            }
            "copy" -> {
                copy(call.arguments as String)
                result.success(null)
            }
            "window" -> {
                flag(WindowManager.LayoutParams.FLAG_SECURE, call.argument<Boolean>("secret") == true)
                flag(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON, call.argument<Boolean>("awake") == true)
                result.success(null)
            }
            "scan" -> open(SCAN, scanner(call.arguments as String), result) { it?.getStringExtra("SCAN_RESULT") }
            "picture" -> open(PICTURE, pick("image/*"), result) { i -> i?.data?.let(::readQR) ?: "" }
            "qr" -> result.success(qr(call.arguments as String))
            "file" -> open(FILE, pick("*/*"), result) { i ->
                i?.data?.let { u ->
                    contentResolver.openInputStream(u)!!.use { s ->
                        val b = ByteArray(MAX_FILE + 1)
                        var n = 0
                        while (n < b.size) n += s.read(b, n, b.size - n).also { if (it < 0) return@use b.decodeToString(0, n) }
                        error("the file is too large")
                    }
                }
            }
            "save" -> {
                val text = call.argument<String>("text")!!
                val to = Intent(Intent.ACTION_CREATE_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("text/plain")
                    .putExtra(Intent.EXTRA_TITLE, call.argument<String>("name"))
                open(SAVE, to, result) { i ->
                    i?.data?.let { u -> contentResolver.openOutputStream(u, "wt")!!.use { it.write(text.toByteArray()) } } != null
                }
            }
            "apps" -> thread {
                val all = apps()
                runOnUiThread { result.success(all) }
            }
            "vpn_settings" -> {
                startActivity(Intent(Settings.ACTION_VPN_SETTINGS))
                result.success(null)
            }
            "install_update" -> result.success(installUpdate())
            "battery" -> {
                @SuppressLint("BatteryLife") // a tunnel that sleeps with the phone is of no use
                val ask = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS, Uri.parse("package:$packageName"))
                startActivity(ask)
                result.success(null)
            }
            else -> result.notImplemented()
        }
    }

    // MARK: connecting

    /** Asks for the VPN permission if needed, then starts the service, which connects. */
    private fun connect(result: MethodChannel.Result) {
        val ask = VpnService.prepare(this)
        if (ask != null) {
            return open(VPN, ask, result) { if (it != null && VpnService.prepare(this) == null) start() else false }
        }
        result.success(start())
    }

    private fun start(): Boolean {
        startForegroundService(Intent(this, TunnelService::class.java))
        val note = Manifest.permission.POST_NOTIFICATIONS
        if (Build.VERSION.SDK_INT >= 33 && checkSelfPermission(note) != PackageManager.PERMISSION_GRANTED) {
            requestPermissions(arrayOf(note), NOTE) // it works without, only unseen
        }
        return true
    }

    private fun system(): Map<String, Any?> {
        val prefs = getSharedPreferences("app", MODE_PRIVATE)
        prefs.getString("language", null)?.let { Lang.save(this, it) } // chosen before the file existed
        var always = false
        var lockdown = false
        val ask = Parcel.obtain()
        val answer = Parcel.obtain()
        try {
            if (binder?.transact(TunnelService.ASK_ALWAYS_ON, ask, answer, 0) == true) {
                always = answer.readInt() != 0
                lockdown = answer.readInt() != 0
            }
        } finally {
            ask.recycle()
            answer.recycle()
        }
        return mapOf(
            "language" to prefs.getString("language", null),
            "always_on" to always,
            "lockdown" to lockdown,
            "battery_free" to getSystemService(PowerManager::class.java).isIgnoringBatteryOptimizations(packageName),
        )
    }

    private fun flag(flag: Int, on: Boolean) = if (on) window.addFlags(flag) else window.clearFlags(flag)

    private fun copy(text: String) {
        val clip = ClipData.newPlainText("", text)
        // Keeps the text out of the preview Android shows after copying.
        clip.description.extras = PersistableBundle().apply {
            putBoolean(if (Build.VERSION.SDK_INT >= 33) ClipDescription.EXTRA_IS_SENSITIVE else "android.content.extra.IS_SENSITIVE", true)
        }
        getSystemService(ClipboardManager::class.java).setPrimaryClip(clip)
    }

    // MARK: updates

    /**
     * Opens Android's installer for the release that the service downloaded and verified
     * against the signed manifest; it writes the file only after that. "started", "missing"
     * when there is no verified file, or "permission" when the user must first let this app
     * install applications (the settings page is open then).
     */
    private fun installUpdate(): String {
        val apk = filesDir.resolve(UPDATES).resolve(UPDATE_FILE)
        if (!apk.isFile || packageManager.getPackageArchiveInfo(apk.path, 0)?.packageName != packageName) return "missing"
        if (!packageManager.canRequestPackageInstalls()) {
            startActivity(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:$packageName")))
            return "permission"
        }
        val uri = FileProvider.getUriForFile(this, "$packageName.update", apk)
        startActivity(
            Intent(Intent.ACTION_VIEW).setDataAndType(uri, "application/vnd.android.package-archive")
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION),
        )
        return "started"
    }

    // MARK: QR codes

    private fun scanner(prompt: String) = Intent(this, CaptureActivity::class.java)
        .setAction("com.google.zxing.client.android.SCAN")
        .putExtra("SCAN_FORMATS", "QR_CODE")
        .putExtra("PROMPT_MESSAGE", prompt)
        .putExtra("BEEP_ENABLED", false)
        .putExtra("SCAN_ORIENTATION_LOCKED", false)

    /** One line per row, a 1 for each dark module. */
    private fun qr(text: String): String {
        val m = QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, 0, 0, mapOf(EncodeHintType.MARGIN to 0))
        return (0 until m.height).joinToString("\n") { y -> (0 until m.width).joinToString("") { x -> if (m.get(x, y)) "1" else "0" } }
    }

    private fun readQR(u: Uri): String {
        val size = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        contentResolver.openInputStream(u)!!.use { BitmapFactory.decodeStream(it, null, size) }
        val o = BitmapFactory.Options()
        while (maxOf(size.outWidth, size.outHeight) / o.inSampleSize.coerceAtLeast(1) > 1600) o.inSampleSize = o.inSampleSize.coerceAtLeast(1) * 2
        val b = contentResolver.openInputStream(u)!!.use { BitmapFactory.decodeStream(it, null, o) } ?: return ""
        val px = IntArray(b.width * b.height)
        b.getPixels(px, 0, b.width, 0, 0, b.width, b.height)
        val source = RGBLuminanceSource(b.width, b.height, px)
        for (s in listOf(source, source.invert())) {
            runCatching {
                return QRCodeReader().decode(BinaryBitmap(HybridBinarizer(s)), mapOf(DecodeHintType.TRY_HARDER to true)).text
            }
        }
        return ""
    }

    // MARK: applications

    private fun apps(): List<Map<String, Any>> {
        val pm = packageManager
        val start = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
        return pm.queryIntentActivities(start, 0).map { it.activityInfo.applicationInfo }.distinctBy { it.packageName }
            .filter { it.packageName != packageName }
            .map { a ->
                val icon = Bitmap.createBitmap(ICON, ICON, Bitmap.Config.ARGB_8888)
                pm.getApplicationIcon(a).run {
                    setBounds(0, 0, ICON, ICON)
                    draw(Canvas(icon))
                }
                val png = ByteArrayOutputStream().also { icon.compress(Bitmap.CompressFormat.PNG, 100, it) }.toByteArray()
                mapOf("id" to a.packageName, "name" to pm.getApplicationLabel(a).toString(), "icon" to png)
            }
    }

    // MARK: other screens

    private fun pick(type: String) = Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType(type)

    @Suppress("DEPRECATION") // Flutter's activity has no newer way
    private fun open(code: Int, screen: Intent, result: MethodChannel.Result, then: (Intent?) -> Any?) {
        waiting.remove(code)?.result?.success(null)
        waiting[code] = Waiting(result, then)
        startActivityForResult(screen, code)
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(code: Int, outcome: Int, data: Intent?) {
        val w = waiting.remove(code)
        if (w == null) {
            @Suppress("DEPRECATION")
            return super.onActivityResult(code, outcome, data)
        }
        if (outcome != Activity.RESULT_OK) return w.result.success(if (code == VPN) false else null)
        try {
            w.result.success(w.then(data ?: Intent()))
        } catch (e: Exception) {
            w.result.error("android", e.message ?: e.toString(), null)
        }
    }

    private companion object {
        const val VPN = 1
        const val SCAN = 2
        const val PICTURE = 3
        const val FILE = 4
        const val SAVE = 5
        const val NOTE = 6
        const val MAX_FILE = 32 shl 10
        const val ICON = 96
    }
}
