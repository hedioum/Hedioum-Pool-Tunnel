package com.hedioum.app

import android.annotation.SuppressLint
import android.app.PendingIntent
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService

/** The switch in the quick settings. Runs in the tunnel's process, where the state is at hand. */
class TunnelTile : TileService() {
    override fun onStartListening() {
        shown = this
        update()
    }

    override fun onStopListening() {
        shown = null
    }

    private fun update() {
        val tile = qsTile ?: return
        tile.state = if (TunnelService.on) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        if (Build.VERSION.SDK_INT >= 29) {
            tile.subtitle = if (TunnelService.on) Lang.wrap(this).getString(TunnelService.stateText()) else null
        }
        tile.updateTile()
    }

    override fun onClick() {
        val service = Intent(this, TunnelService::class.java)
        when {
            TunnelService.on -> startService(service.setAction(TunnelService.STOP))
            VpnService.prepare(this) == null -> startForegroundService(service)
            else -> openApp() // Android asks for the permission only from a window
        }
    }

    @SuppressLint("StartActivityAndCollapseDeprecated")
    private fun openApp() {
        val app = Intent(this, MainActivity::class.java).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        if (Build.VERSION.SDK_INT >= 34) {
            startActivityAndCollapse(PendingIntent.getActivity(this, 0, app, PendingIntent.FLAG_IMMUTABLE))
        } else {
            @Suppress("DEPRECATION")
            startActivityAndCollapse(app)
        }
    }

    companion object {
        private var shown: TunnelTile? = null

        /** On the main thread, like everything here. */
        fun refresh() = shown?.update()
    }
}
