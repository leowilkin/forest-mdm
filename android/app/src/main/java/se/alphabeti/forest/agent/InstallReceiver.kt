package se.alphabeti.forest.agent

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller

/** PackageInstaller's answer to an install the agent started. */
class InstallReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val appId = intent.getStringExtra(EXTRA_APP) ?: return
        val versionId = intent.getStringExtra(EXTRA_VERSION) ?: return
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        val message = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE) ?: ""
        when (status) {
            PackageInstaller.STATUS_SUCCESS -> {
                Apps.report(context, appId, versionId, Apps.INSTALLED)
                State(context).lastFacts = 0 // send the software list with the new version
                // A kiosk waiting for this app can open it now.
                if (intent.getStringExtra(EXTRA_PACKAGE) in Kiosk.packages(context)) HomeActivity.refresh(context)
            }
            PackageInstaller.STATUS_PENDING_USER_ACTION ->
                Apps.report(context, appId, versionId, Apps.FAILED,
                    "Android asked for someone to confirm the install, which means the Forest agent is not device owner on this device.")
            PackageInstaller.STATUS_FAILURE_CONFLICT ->
                Apps.report(context, appId, versionId, Apps.FAILED,
                    "Android refused the update: the app on the device is signed with a different certificate, or is newer. ($message)")
            PackageInstaller.STATUS_FAILURE_INCOMPATIBLE ->
                Apps.report(context, appId, versionId, Apps.FAILED,
                    "Android says the app is not compatible with this device (its Android version or processor). ($message)")
            PackageInstaller.STATUS_FAILURE_STORAGE ->
                Apps.report(context, appId, versionId, Apps.FAILED, "The device does not have enough free storage. ($message)")
            else -> Apps.report(context, appId, versionId, Apps.FAILED, "Android could not install the app: $message")
        }
        AgentService.wake(context)
    }

    companion object {
        const val EXTRA_APP = "forest_app"
        const val EXTRA_VERSION = "forest_version"
        const val EXTRA_PACKAGE = "forest_package"
    }
}
