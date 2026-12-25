package se.alphabeti.forest.agent

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Notification
import android.content.Context
import android.os.Build
import org.json.JSONObject

/** Carries out a command from the console. Returns the result to report. */
object Commands {
    /** What to do after the result has reached the server. */
    enum class After { NOTHING, REBOOT, WIPE, LEAVE }

    class Outcome(val result: JSONObject, val after: After = After.NOTHING)

    fun run(context: Context, cmd: JSONObject): Outcome {
        val id = cmd.getString("id")
        fun ok() = JSONObject().put("id", id).put("ok", true)
        fun fail(msg: String) = JSONObject().put("id", id).put("ok", false).put("error", msg)
        val dpm = Device.dpm(context)
        return try {
            when (cmd.getString("type")) {
                "refresh" -> {
                    State(context).apply { lastFacts = 0; softwareHash = "" }
                    Outcome(ok())
                }
                "lock" -> {
                    dpm.lockNow()
                    Outcome(ok())
                }
                // The next three report success first and act once the server has it.
                "restart" -> Outcome(ok(), After.REBOOT)
                "wipe" -> Outcome(ok(), After.WIPE)
                "unenroll" -> Outcome(ok(), After.LEAVE)
                "message" -> {
                    val text = cmd.optJSONObject("payload")?.optString("text") ?: ""
                    if (text.isEmpty()) Outcome(fail("the message is empty"))
                    else {
                        notify(context, text)
                        Outcome(ok())
                    }
                }
                else -> Outcome(fail("the Android agent cannot do \"${cmd.getString("type")}\""))
            }
        } catch (e: Exception) {
            Outcome(fail(e.message ?: e.toString()))
        }
    }

    /** Runs what a command left for after its result was reported. */
    fun after(context: Context, what: After) {
        val dpm = Device.dpm(context)
        val admin = AdminReceiver.component(context)
        when (what) {
            After.NOTHING -> {}
            After.REBOOT -> dpm.reboot(admin)
            After.WIPE -> if (Build.VERSION.SDK_INT >= 34) dpm.wipeDevice(0) else dpm.wipeData(0)
            After.LEAVE -> leave(context)
        }
    }

    /**
     * Stops managing the device: lifts the kiosk and restrictions, then gives
     * up device ownership. Installed apps stay.
     */
    fun leave(context: Context) {
        val st = State(context)
        runCatching { Policies.apply(context, org.json.JSONArray()) }
        st.clear()
        // Deprecated for new designs, and still the only way a device owner can step down.
        @Suppress("DEPRECATION")
        runCatching { Device.dpm(context).clearDeviceOwnerApp(context.packageName) }
        AgentService.stop(context)
    }

    private fun notify(context: Context, text: String) {
        val nm = context.getSystemService(NotificationManager::class.java)
        val builder = if (Build.VERSION.SDK_INT >= 26) {
            nm.createNotificationChannel(NotificationChannel("messages", "Messages from IT", NotificationManager.IMPORTANCE_HIGH))
            Notification.Builder(context, "messages")
        } else {
            @Suppress("DEPRECATION")
            Notification.Builder(context).setPriority(Notification.PRIORITY_HIGH)
        }
        val n = builder.setSmallIcon(R.drawable.ic_forest)
            .setContentTitle("Message from your organization")
            .setContentText(text)
            .setStyle(Notification.BigTextStyle().bigText(text))
            .build()
        nm.notify((System.currentTimeMillis() % Int.MAX_VALUE).toInt(), n)
    }
}
