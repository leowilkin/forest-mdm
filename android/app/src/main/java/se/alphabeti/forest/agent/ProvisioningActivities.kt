package se.alphabeti.forest.agent

import android.app.Activity
import android.app.admin.DevicePolicyManager
import android.content.Intent
import android.os.Bundle

/** Android 10+: tells setup that Forest manages the whole device. */
class ProvisioningModeActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        intent.adminExtras()?.let { extras ->
            val state = State(this)
            extras.getString(Provisioning.EXTRA_SERVER)?.let { if (it.isNotEmpty()) state.server = it }
            extras.getString(Provisioning.EXTRA_TOKEN)?.let { if (it.isNotEmpty()) state.token = it }
        }
        val result = Intent().putExtra(
            DevicePolicyManager.EXTRA_PROVISIONING_MODE,
            DevicePolicyManager.PROVISIONING_MODE_FULLY_MANAGED_DEVICE,
        )
        setResult(RESULT_OK, result)
        finish()
    }
}

/** Android 10+: the last step of setup, once the app is device owner. */
class PolicyComplianceActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        Provisioning.finish(this, intent.adminExtras())
        setResult(RESULT_OK)
        finish()
    }
}
