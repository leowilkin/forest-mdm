package se.alphabeti.forest.agent

import android.app.admin.DeviceAdminReceiver
import android.app.admin.DevicePolicyManager
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.PersistableBundle

/** The device admin component Android's provisioning makes device owner. */
class AdminReceiver : DeviceAdminReceiver() {
    // Android 7 to 9 deliver the end of setup here; newer versions use
    // PolicyComplianceActivity.
    override fun onProfileProvisioningComplete(context: Context, intent: Intent) {
        Provisioning.finish(context, intent.adminExtras())
    }

    override fun onEnabled(context: Context, intent: Intent) {
        AgentService.start(context)
    }

    companion object {
        fun component(context: Context) = ComponentName(context, AdminReceiver::class.java)
    }
}

@Suppress("DEPRECATION")
fun Intent.adminExtras(): PersistableBundle? =
    if (Build.VERSION.SDK_INT >= 33) {
        getParcelableExtra(DevicePolicyManager.EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE, PersistableBundle::class.java)
    } else {
        getParcelableExtra(DevicePolicyManager.EXTRA_PROVISIONING_ADMIN_EXTRAS_BUNDLE)
    }

object Provisioning {
    /** Keys of the admin extras bundle in Forest's QR code. */
    const val EXTRA_SERVER = "forest_server"
    const val EXTRA_TOKEN = "forest_token"

    /**
     * Takes the server address and token from the QR code, grants the agent
     * what it needs and starts it. Called once setup has made the app device
     * owner.
     */
    fun finish(context: Context, extras: PersistableBundle?) {
        val state = State(context)
        extras?.getString(EXTRA_SERVER)?.let { if (it.isNotEmpty()) state.server = it }
        extras?.getString(EXTRA_TOKEN)?.let { if (it.isNotEmpty()) state.token = it }
        Device.grantOwnPermissions(context)
        AgentService.start(context)
    }
}
