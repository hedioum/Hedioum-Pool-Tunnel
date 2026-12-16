package com.hedioum.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.LinkProperties
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import android.os.Binder
import android.os.Build
import android.os.Handler
import android.os.IBinder
import android.os.Looper
import android.os.Parcel
import org.json.JSONArray
import org.json.JSONObject
import java.net.Inet4Address
import java.io.File
import kotlin.concurrent.thread

/**
 * Does for the Go library what only an Android service may do: it opens the TUN, follows
 * the phone's network and shows the notification. Everything else is decided in Go.
 *
 * The window binds to it to reach the library's socket; a connection keeps it alive
 * without the window.
 */
class TunnelService : VpnService() {
    private val main = Handler(Looper.getMainLooper())
    private var foreground = false

    override fun onCreate() {
        super.onCreate()
        current = this
        getSystemService(NotificationManager::class.java).createNotificationChannel(
            NotificationChannel(CHANNEL, Lang.wrap(this).getString(R.string.channel), NotificationManager.IMPORTANCE_LOW).apply { setShowBadge(false) }
        )
        if (!started) {
            started = true
            startCore()
        }
    }

    private fun startCore() {
        val error = Core.start(noBackupFilesDir.resolve("state").path, StateKey.get(this), filesDir.resolve(UPDATES).path)
        if (error != "\"\"") android.util.Log.e("hedioum", "core: $error")
        Core.about("Android ${Build.VERSION.RELEASE} (API ${Build.VERSION.SDK_INT}), ${Build.MANUFACTURER} ${Build.MODEL}")
        followNetwork()
        // The process has one library and, over time, several services: ask for the current one.
        thread(name = "core") {
            while (true) {
                val call = JSONObject(Core.next())
                call.optJSONObject("tun")?.let { Core.answer(runCatching { current?.open(it) }.getOrNull() ?: -1) }
                call.optJSONObject("state")?.let { s -> main.post { current?.show(s) } }
            }
        }
    }

    /** Null also means that Android itself started us: always-on VPN, or after a crash. */
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == STOP) {
            thread { Core.request("""{"cmd":"down"}""") }
            return START_NOT_STICKY
        }
        enterForeground()
        thread {
            val r = JSONObject(Core.request("""{"cmd":"up"}"""))
            if (!r.optBoolean("ok")) main.post { leave() } // no server saved
        }
        return START_STICKY
    }

    override fun onBind(intent: Intent?): IBinder? = if (intent?.action == SERVICE_INTERFACE) super.onBind(intent) else window

    /** What the window asks; only an object of this class may ask Android. */
    private val window = object : Binder() {
        override fun onTransact(code: Int, data: Parcel, reply: Parcel?, flags: Int): Boolean {
            if (code != ASK_ALWAYS_ON) return super.onTransact(code, data, reply, flags)
            val knows = Build.VERSION.SDK_INT >= 29
            reply?.writeInt(if (knows && isAlwaysOn) 1 else 0)
            reply?.writeInt(if (knows && isLockdownEnabled) 1 else 0)
            return true
        }
    }

    /** The user switched to another VPN, or took the permission away. */
    override fun onRevoke() {
        thread { Core.request("""{"cmd":"down"}""") }
    }

    override fun onDestroy() {
        if (current === this) current = null
        super.onDestroy()
    }

    private fun open(spec: JSONObject): Int {
        // Also takes the VPN over from another app that had it since.
        if (prepare(this) != null) return -1
        val b = Builder()
            .setSession(state.serverName() ?: getString(R.string.app_name))
            .setMtu(spec.getInt("mtu"))
            .addAddress(spec.getString("address"), 30)
            .addDnsServer(spec.getString("dns"))
            .setConfigureIntent(openApp())
        // No IPv6 address: Android then refuses IPv6 outright, and applications use IPv4.
        for (r in spec.getJSONArray("routes").strings()) b.addRoute(r.substringBefore('/'), r.substringAfter('/').toInt())
        if (Build.VERSION.SDK_INT >= 29) b.setMetered(false)
        val apps = spec.optJSONArray("apps")?.strings().orEmpty()
        val add = { name: String, how: (String) -> Unit ->
            try {
                how(name)
            } catch (_: PackageManager.NameNotFoundException) { // removed since
            }
        }
        if (spec.optString("apps_mode") == "only" && apps.any { it != packageName }) {
            for (a in apps) if (a != packageName) add(a) { b.addAllowedApplication(it) }
        } else {
            b.addDisallowedApplication(packageName) // the tunnel's own connections
            if (spec.optString("apps_mode") == "except") for (a in apps) if (a != packageName) add(a) { b.addDisallowedApplication(it) }
        }
        return b.establish()?.detachFd() ?: -1
    }

    // MARK: network

    /** Follows the best real network; the default one would be our own VPN. */
    private fun followNetwork() {
        val callback = object : ConnectivityManager.NetworkCallback() {
            private var best: Network? = null

            override fun onAvailable(network: Network) {
                best = network
            }

            override fun onLinkPropertiesChanged(network: Network, link: LinkProperties) {
                if (network != best) return
                Core.network(
                    JSONObject()
                        .put("Interface", link.interfaceName ?: "")
                        .put("Address", link.linkAddresses.map { it.address }.filterIsInstance<Inet4Address>().firstOrNull()?.hostAddress ?: "")
                        .put("Router", network.toString())
                        .put("DNS", JSONArray(link.dnsServers.mapNotNull { it.hostAddress }))
                        .toString()
                )
            }

            override fun onLost(network: Network) {
                if (network != best) return
                best = null
                Core.network("{}")
            }
        }
        val real = NetworkRequest.Builder() // without VPNs by default
            .addCapability(NetworkCapabilities.NET_CAPABILITY_INTERNET)
            .build()
        val cm = getSystemService(ConnectivityManager::class.java)
        if (Build.VERSION.SDK_INT >= 31) {
            cm.registerBestMatchingNetworkCallback(real, callback, main)
        } else {
            cm.requestNetwork(real, callback, main)
        }
    }

    // MARK: notification

    private fun show(s: JSONObject) {
        state = s
        TunnelTile.refresh()
        if (on && foreground) {
            getSystemService(NotificationManager::class.java).notify(NOTE, notification())
        } else if (!on && foreground) {
            leave()
        }
    }

    private fun enterForeground() {
        foreground = true
        wanted(this).createNewFile()
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(NOTE, notification(), ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
        } else {
            startForeground(NOTE, notification())
        }
    }

    private fun leave() {
        foreground = false
        wanted(this).delete()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun notification(): Notification = Lang.wrap(this).let { text -> Notification.Builder(this, CHANNEL)
        .setSmallIcon(R.drawable.ic_tunnel)
        .setContentTitle(state.serverName() ?: getString(R.string.app_name))
        .setContentText(text.getString(stateText()))
        .setContentIntent(openApp())
        .setOngoing(true)
        .setCategory(Notification.CATEGORY_SERVICE)
        .setVisibility(Notification.VISIBILITY_SECRET)
        .addAction(
            Notification.Action.Builder(
                null, text.getString(R.string.disconnect),
                PendingIntent.getService(this, 1, Intent(this, TunnelService::class.java).setAction(STOP), PendingIntent.FLAG_IMMUTABLE)
            ).build()
        )
        .build() }

    private fun openApp(): PendingIntent =
        PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)

    companion object {
        const val STOP = "com.hedioum.app.STOP"
        const val ASK_ALWAYS_ON = IBinder.FIRST_CALL_TRANSACTION

        /** As last reported by the library. */
        private var state = JSONObject()
        val on get() = state.optBoolean("locked") || state.optString("state").let { it != "" && it != "disconnected" && it != "error" }

        /** Exists while the user wants the tunnel, so an update of the app can bring it back. */
        fun wanted(context: Context): File = context.noBackupFilesDir.resolve("wanted")

        fun stateText() = when (state.optString("state")) {
            "connected" -> R.string.connected
            "reconnecting" -> R.string.reconnecting
            else -> R.string.connecting
        }

        private const val CHANNEL = "tunnel"
        private const val NOTE = 1
        private var started = false

        @Volatile
        private var current: TunnelService? = null

        private fun JSONArray.strings() = (0 until length()).map { getString(it) }

        private fun JSONObject.serverName(): String? {
            val all = optJSONArray("servers") ?: return null
            return (0 until all.length()).map { all.getJSONObject(it) }.find { it.optString("id") == optString("active") }?.optString("name")
        }
    }
}
