package com.hedioum.app

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.ServiceConnection
import android.net.VpnService
import android.os.Bundle
import android.os.IBinder
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel

class MainActivity : FlutterActivity() {
    private val service = object : ServiceConnection {
        override fun onServiceConnected(name: ComponentName?, binder: IBinder?) = Unit
        override fun onServiceDisconnected(name: ComponentName?) = Unit
    }
    private var asked: MethodChannel.Result? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        bindService(Intent(this, TunnelService::class.java), service, Context.BIND_AUTO_CREATE)
    }

    override fun onDestroy() {
        unbindService(service)
        super.onDestroy()
    }

    override fun configureFlutterEngine(engine: FlutterEngine) {
        super.configureFlutterEngine(engine)
        MethodChannel(engine.dartExecutor.binaryMessenger, "hedioum").setMethodCallHandler { call, result ->
            when (call.method) {
                "socket" -> result.success(noBackupFilesDir.resolve("state/service.sock").path)
                "connect" -> connect(result)
                else -> result.notImplemented()
            }
        }
    }

    /** Asks for the VPN permission if needed, then starts the service, which connects. */
    private fun connect(result: MethodChannel.Result) {
        val ask = VpnService.prepare(this)
        if (ask == null) {
            startForegroundService(Intent(this, TunnelService::class.java))
            result.success(true)
            return
        }
        asked?.success(false)
        asked = result
        @Suppress("DEPRECATION")
        startActivityForResult(ask, ASK_VPN)
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(code: Int, outcome: Int, data: Intent?) {
        if (code != ASK_VPN) {
            @Suppress("DEPRECATION")
            return super.onActivityResult(code, outcome, data)
        }
        val result = asked ?: return
        asked = null
        if (outcome == RESULT_OK) connect(result) else result.success(false)
    }

    private companion object {
        const val ASK_VPN = 1
    }
}
