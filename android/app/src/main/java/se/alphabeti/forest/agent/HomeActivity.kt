package se.alphabeti.forest.agent

import android.app.Activity
import android.app.ActivityManager
import android.content.Context
import android.content.Intent
import android.graphics.Typeface
import android.os.Build
import android.os.Bundle
import android.view.Gravity
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import java.text.DateFormat
import java.util.Date

/**
 * Two jobs. Without a kiosk policy it is the status screen people find in
 * the app list. With one it is the home screen: it keeps the device in lock
 * task mode and opens the kiosk app, or lists the kiosk apps when there are
 * several.
 */
class HomeActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (BuildConfig.DEBUG) debugSetup()
        AgentService.start(this)
    }

    /**
     * Debug builds only: a device made owner with `adb shell dpm
     * set-device-owner` has no QR code, so the server and token come from
     * `adb shell am start -n <package>/.HomeActivity --es forest_server URL
     * --es forest_token TOKEN`. Release builds ignore these extras.
     */
    private fun debugSetup() {
        val st = State(this)
        if (st.enrolled) return
        intent.getStringExtra(Provisioning.EXTRA_SERVER)?.let { st.server = it }
        intent.getStringExtra(Provisioning.EXTRA_TOKEN)?.let { st.token = it }
        Device.grantOwnPermissions(this)
    }

    override fun onResume() {
        super.onResume()
        val pkgs = Kiosk.packages(this)
        if (pkgs.isNotEmpty() && Device.isOwner(this)) kiosk(pkgs) else status()
    }

    @Suppress("DEPRECATION")
    private fun inLockTask(): Boolean {
        val am = getSystemService(ActivityManager::class.java)
        return if (Build.VERSION.SDK_INT >= 23) am.lockTaskModeState != ActivityManager.LOCK_TASK_MODE_NONE else am.isInLockTaskMode
    }

    private fun kiosk(pkgs: List<String>) {
        if (!inLockTask()) runCatching { startLockTask() }
        val installed = pkgs.filter { packageManager.getLaunchIntentForPackage(it) != null }
        // Open the one app, unless it just closed right after being opened:
        // then offer a button instead of starting it over and over.
        val now = System.currentTimeMillis()
        if (pkgs.size == 1 && installed.size == 1 && now - lastLaunch > 5_000) {
            lastLaunch = now
            startActivity(packageManager.getLaunchIntentForPackage(installed[0])!!.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            return
        }
        val list = column()
        if (installed.isEmpty()) {
            list.addView(text("Getting this device ready…", 22f, bold = true))
            list.addView(text("The app it runs is being installed. This screen moves on by itself.", 16f))
        }
        for (pkg in installed) {
            val label = runCatching { packageManager.getApplicationLabel(packageManager.getApplicationInfo(pkg, 0)).toString() }.getOrDefault(pkg)
            list.addView(Button(this).apply {
                text = label
                textSize = 20f
                setOnClickListener {
                    startActivity(packageManager.getLaunchIntentForPackage(pkg)!!.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }
            })
        }
        show(list)
    }

    private fun status() {
        if (inLockTask() && Device.isOwner(this)) runCatching { stopLockTask() }
        val st = State(this)
        val list = column()
        list.addView(text("Forest", 26f, bold = true))
        if (!Device.isOwner(this)) {
            list.addView(text("This app manages devices for an organization. It is not managing this one.", 16f))
            list.addView(text("To enroll a device, factory-reset it and scan the QR code from Forest on its first screen.", 16f))
            show(list)
            return
        }
        list.addView(text("This device is managed by your organization. It can see the device's settings and installed apps, install and update apps, lock it and erase it. It cannot see your messages, photos or browsing.", 16f))
        list.addView(text("Server: ${st.server.ifEmpty { "not set" }}", 14f))
        if (st.lastContact > 0) {
            list.addView(text("Last contact: " + DateFormat.getDateTimeInstance().format(Date(st.lastContact)), 14f))
        }
        list.addView(text("Agent version: ${Device.agentVersion(this)}", 14f))
        if (st.problem.isNotEmpty()) list.addView(text(st.problem, 16f, bold = true))
        show(list)
    }

    private fun column() = LinearLayout(this).apply {
        orientation = LinearLayout.VERTICAL
        gravity = Gravity.CENTER_HORIZONTAL
        val pad = (24 * resources.displayMetrics.density).toInt()
        setPadding(pad, pad * 2, pad, pad)
    }

    private fun text(s: String, size: Float, bold: Boolean = false) = TextView(this).apply {
        text = s
        textSize = size
        if (bold) setTypeface(typeface, Typeface.BOLD)
        setPadding(0, 0, 0, (12 * resources.displayMetrics.density).toInt())
    }

    private fun show(list: LinearLayout) {
        setContentView(ScrollView(this).apply { addView(list) })
    }

    companion object {
        /** When the kiosk app was last opened from here. */
        private var lastLaunch = 0L

        /** Brings the home screen up to date after the kiosk changed. */
        fun refresh(context: Context) {
            val pkgs = Kiosk.packages(context)
            val i = if (pkgs.isNotEmpty()) Intent(context, HomeActivity::class.java)
            else Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_HOME)
            runCatching { context.startActivity(i.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }
        }
    }
}
