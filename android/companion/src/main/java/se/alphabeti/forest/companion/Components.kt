package se.alphabeti.forest.companion

import android.app.Activity
import android.app.Application
import android.app.job.JobInfo
import android.app.job.JobParameters
import android.app.job.JobScheduler
import android.app.job.JobService
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.Build
import android.os.Bundle
import android.util.Log
import android.widget.ScrollView
import android.widget.TextView
import com.google.android.managementapi.commands.CommandListener
import com.google.android.managementapi.commands.model.Command
import java.io.File
import java.text.DateFormat
import java.util.Date
import java.util.concurrent.TimeUnit

/**
 * Starts a pass when the app list changes (Android announces that only to
 * running apps, so the receiver is registered here) and keeps a periodic job
 * as the safety net.
 */
class CompanionApp : Application() {
    override fun onCreate() {
        super.onCreate()
        val changed = object : BroadcastReceiver() {
            override fun onReceive(context: Context, intent: Intent) = Sync.soon(context)
        }
        val filter = IntentFilter(Intent.ACTION_APPLICATION_RESTRICTIONS_CHANGED)
        if (Build.VERSION.SDK_INT >= 33) registerReceiver(changed, filter, RECEIVER_NOT_EXPORTED)
        else registerReceiver(changed, filter)
        SyncJob.schedule(this)
        Sync.soon(this)
    }
}

/** Boot and app updates: make sure the periodic job is there. */
class Triggers : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        SyncJob.schedule(context)
        val pending = goAsync()
        Sync.soon(context) { pending.finish() }
    }
}

class SyncJob : JobService() {
    companion object {
        private const val ID = 1

        fun schedule(context: Context) {
            val js = context.getSystemService(JobScheduler::class.java) ?: return
            if (js.getPendingJob(ID) != null) return
            js.schedule(
                JobInfo.Builder(ID, ComponentName(context, SyncJob::class.java))
                    .setPeriodic(TimeUnit.MINUTES.toMillis(15))
                    .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
                    .setPersisted(true)
                    .build()
            )
        }
    }

    override fun onStartJob(params: JobParameters): Boolean {
        Sync.soon(this) { jobFinished(params, false) }
        return true
    }

    override fun onStopJob(params: JobParameters) = true
}

/**
 * Android Device Policy reports here how each install ended. The companion
 * holds the COMPANION_APP role, which is how Android Device Policy finds this
 * service (the meta-data in the manifest).
 */
class StatusService : com.google.android.managementapi.notification.NotificationReceiverService() {
    override fun getCommandListener(): CommandListener = object : CommandListener {
        override fun onCommandStatusChanged(command: Command) = onStatus(command)
    }

    private fun onStatus(command: Command) {
        val s = runCatching { command.status.installCustomAppStatus() }.getOrNull() ?: return
        val pkg = s.packageName.orEmpty()
        val ok = s.operationStatus.name == "STATUS_SUCCESS"
        val detail = buildString {
            append(s.operationStatus.name.removePrefix("STATUS_").lowercase().replace('_', ' '))
            if (!s.statusMessage.isNullOrBlank()) append(": ").append(s.statusMessage)
        }
        Log.i(TAG, "install of $pkg: $detail")
        Status(this).reported(pkg, ok, detail)
        s.storagePath?.takeIf { it.isNotEmpty() }?.let { runCatching { File(it).delete() } }
        Sync.soon(this) // the next app, or a check that this one is in place
    }
}

/** What the companion is doing, for whoever holds the device. */
class StatusActivity : Activity() {
    private lateinit var text: TextView

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        text = TextView(this).apply { setPadding(48, 48, 48, 48); textSize = 16f }
        setContentView(ScrollView(this).apply { addView(text) })
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        setIntent(intent)
    }

    override fun onResume() {
        // Debug builds only: `--es forest_apps_url <url>` names a JSON list
        // that stands in for the managed configuration Forest writes on a
        // managed device.
        if (BuildConfig.DEBUG) intent?.getStringExtra("forest_apps_url")?.let {
            getSharedPreferences("debug", MODE_PRIVATE).edit().putString("apps_url", it).apply()
        }
        super.onResume()
        Sync.soon(this) { runOnUiThread { render() } }
        render()
    }

    private fun render() {
        val wanted = Sync.wanted(this)
        val status = Status(this).all()
        text.text = buildString {
            append("Forest apps\n\n")
            if (wanted.isEmpty()) {
                append("Forest has not asked for any apps on this device. Apps from the Forest app library appear here once a policy lists them.\n")
            }
            for (w in wanted) {
                val s = status[w.pkg]
                val have = Sync.installedVersion(this@StatusActivity, w.pkg)
                append(w.pkg).append('\n')
                append("  wanted build ").append(w.versionCode)
                append(", installed ").append(have?.toString() ?: "none").append('\n')
                if (s != null) {
                    append("  ").append(s.optString("state"))
                    s.optString("detail").takeIf { it.isNotEmpty() }?.let { append(": ").append(it) }
                    append('\n')
                    s.optLong("tried_at").takeIf { it > 0 }?.let {
                        append("  last try ").append(DateFormat.getDateTimeInstance().format(Date(it))).append('\n')
                    }
                }
                append('\n')
            }
        }
    }
}
