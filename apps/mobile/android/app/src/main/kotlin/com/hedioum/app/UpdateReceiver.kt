package com.hedioum.app

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Installing a new version ends the old one; go on where it was. */
class UpdateReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action == Intent.ACTION_MY_PACKAGE_REPLACED && TunnelService.wanted(context).exists()) {
            context.startForegroundService(Intent(context, TunnelService::class.java))
        }
    }
}
