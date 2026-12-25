package se.alphabeti.forest.agent

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent

/** Starts the agent after a reboot and after the agent itself is updated. */
class BootReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        if (Device.isOwner(context)) AgentService.start(context)
    }
}
