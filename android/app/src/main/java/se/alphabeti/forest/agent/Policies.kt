package se.alphabeti.forest.agent

import android.app.admin.DevicePolicyManager
import android.app.admin.SystemUpdatePolicy
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.os.Build
import android.os.UserManager
import android.util.Log
import org.json.JSONArray
import org.json.JSONObject

/**
 * Applies the policy set. Policies arrive highest priority first; for every
 * setting the first policy that has it wins, as on the server. A setting no
 * policy has any more is put back to Android's default.
 */
object Policies {
    /** restrictions.<key> to the user restriction that enforces it. */
    private val restrictions = mapOf(
        "factory_reset" to UserManager.DISALLOW_FACTORY_RESET,
        "add_accounts" to UserManager.DISALLOW_MODIFY_ACCOUNTS,
        "usb_storage" to UserManager.DISALLOW_USB_FILE_TRANSFER,
        "unknown_sources" to UserManager.DISALLOW_INSTALL_UNKNOWN_SOURCES,
        "developer_options" to UserManager.DISALLOW_DEBUGGING_FEATURES,
        "bluetooth" to UserManager.DISALLOW_BLUETOOTH,
        "tethering" to UserManager.DISALLOW_CONFIG_TETHERING,
    )

    /** Applies everything and returns a report per policy. */
    fun apply(context: Context, policies: JSONArray): JSONObject {
        val dpm = Device.dpm(context)
        val admin = AdminReceiver.component(context)
        val notes = mutableMapOf<String, MutableList<String>>() // policy id -> problems
        val failed = mutableSetOf<String>()

        // The winning policy for each setting.
        fun winner(section: String, key: String? = null): Pair<String, Any>? {
            for (i in 0 until policies.length()) {
                val p = policies.getJSONObject(i)
                val settings = p.optJSONArray("settings") ?: JSONArray()
                val name = if (key == null) section else "$section.$key"
                if (!(0 until settings.length()).any { settings.getString(it) == name }) continue
                val spec = p.optJSONObject("spec") ?: continue
                val v = spec.opt(section) ?: continue
                if (key == null) return p.getString("id") to v
                val inner = (v as? JSONObject)?.opt(key) ?: continue
                if (inner == JSONObject.NULL) continue
                return p.getString("id") to inner
            }
            return null
        }

        fun guard(policy: String?, what: String, block: () -> Unit) {
            try {
                block()
            } catch (e: Exception) {
                if (policy != null) {
                    failed += policy
                    if (e !is PartialFailure) notes.getOrPut(policy) { mutableListOf() } += "$what: ${e.message ?: e}"
                } else {
                    Log.w("forest", "lifting $what failed", e)
                }
            }
        }

        // Passcode.
        val pass = winner("passcode")
        guard(pass?.first, "passcode") { passcode(context, dpm, admin, pass?.second as? JSONObject, pass?.first, notes) }

        // Screen lock.
        val lock = winner("screen_lock")
        guard(lock?.first, "screen lock") {
            val minutes = (lock?.second as? JSONObject)?.optInt("max_idle_minutes", 0) ?: 0
            dpm.setMaximumTimeToLock(admin, minutes * 60_000L)
        }

        // System updates.
        val upd = winner("os_updates")
        guard(upd?.first, "system updates") {
            val auto = (upd?.second as? JSONObject)?.optBoolean("auto_install", false) ?: false
            dpm.setSystemUpdatePolicy(admin, if (auto) SystemUpdatePolicy.createAutomaticInstallPolicy() else null)
        }

        // Restrictions: false turns the feature off; true or no policy leaves it on.
        val camera = winner("restrictions", "camera")
        guard(camera?.first, "camera") { dpm.setCameraDisabled(admin, camera?.second == false) }
        val shots = winner("restrictions", "screenshots")
        guard(shots?.first, "screenshots") { dpm.setScreenCaptureDisabled(admin, shots?.second == false) }
        for ((key, restriction) in restrictions) {
            val w = winner("restrictions", key)
            guard(w?.first, key.replace('_', ' ')) {
                if (w?.second == false) dpm.addUserRestriction(admin, restriction)
                else dpm.clearUserRestriction(admin, restriction)
            }
        }

        // Kiosk.
        val kiosk = winner("kiosk")
        guard(kiosk?.first, "kiosk") { Kiosk.apply(context, kiosk?.second as? JSONObject) }

        val out = JSONObject()
        for (i in 0 until policies.length()) {
            val p = policies.getJSONObject(i)
            val id = p.getString("id")
            out.put(id, JSONObject().put("id", id).put("version", p.optInt("version"))
                .put("ok", id !in failed).put("detail", notes[id]?.joinToString("; ") ?: ""))
        }
        return out
    }

    @Suppress("DEPRECATION")
    private fun passcode(
        context: Context, dpm: DevicePolicyManager, admin: android.content.ComponentName,
        p: JSONObject?, policy: String?, notes: MutableMap<String, MutableList<String>>,
    ) {
        val required = p?.optBoolean("required", false) ?: false
        val quality = when {
            !required -> DevicePolicyManager.PASSWORD_QUALITY_UNSPECIFIED
            p!!.optBoolean("require_complex") -> DevicePolicyManager.PASSWORD_QUALITY_COMPLEX
            p.optBoolean("require_alphanumeric") -> DevicePolicyManager.PASSWORD_QUALITY_ALPHANUMERIC
            p.optInt("min_length") > 0 -> DevicePolicyManager.PASSWORD_QUALITY_NUMERIC
            else -> DevicePolicyManager.PASSWORD_QUALITY_SOMETHING
        }
        // Each setter runs on its own so one refusal cannot skip the rest
        // (the wipe limit, history, expiry). Every refusal is reported.
        fun step(what: String, block: () -> Unit) {
            try {
                block()
            } catch (e: Exception) {
                val key = policy ?: "passcode"
                notes.getOrPut(key) { mutableListOf() } += "$what: ${e.message ?: e}"
                if (policy != null) throw PartialFailure()
                Log.w("forest", "clearing passcode rule failed: $what", e)
            }
        }
        val length = if (required) p!!.optInt("min_length") else 0
        val numeric = quality >= DevicePolicyManager.PASSWORD_QUALITY_NUMERIC
        var partial = false
        fun run(what: String, block: () -> Unit) = try { step(what, block) } catch (_: PartialFailure) { partial = true }
        // When relaxing, drop the length before the quality; Android refuses a
        // minimum length while the quality is below numeric.
        if (!numeric) run("minimum length") { dpm.setPasswordMinimumLength(admin, 0) }
        run("quality") { dpm.setPasswordQuality(admin, quality) }
        if (numeric) run("minimum length") { dpm.setPasswordMinimumLength(admin, length) }
        if (quality == DevicePolicyManager.PASSWORD_QUALITY_COMPLEX) run("symbols") { dpm.setPasswordMinimumSymbols(admin, 1) }
        run("expiry") { dpm.setPasswordExpirationTimeout(admin, if (required) p!!.optInt("max_age_days") * 86_400_000L else 0L) }
        run("history") { dpm.setPasswordHistoryLength(admin, if (required) p!!.optInt("history") else 0) }
        run("wipe after failed attempts") { dpm.setMaximumFailedPasswordsForWipe(admin, if (required) p!!.optInt("max_failed_attempts") else 0) }
        if (required && policy != null && !dpm.isActivePasswordSufficient) {
            notes.getOrPut(policy) { mutableListOf() } +=
                "the device's screen lock does not meet the rules yet; the person using it is asked to set a new one"
            runCatching {
                context.startActivity(Intent(DevicePolicyManager.ACTION_SET_NEW_PASSWORD).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
            }
        }
        if (partial) throw PartialFailure()
    }
}

/** A policy applied only in part; the details are already in its notes. */
private class PartialFailure : Exception()

/**
 * Single-app and multi-app kiosk through lock task mode. The agent's
 * HomeActivity becomes the home screen, so the device starts into the kiosk.
 */
object Kiosk {
    private fun prefs(context: Context) =
        context.createDeviceProtectedStorageContext().getSharedPreferences("kiosk", Context.MODE_PRIVATE)

    fun packages(context: Context): List<String> {
        val p = prefs(context).getString("packages", "") ?: ""
        return if (p.isEmpty()) emptyList() else p.split(',')
    }

    /** The home screen entry, enabled only while a kiosk is on. */
    private fun home(context: Context) = android.content.ComponentName(context, "${context.packageName}.KioskHome")

    fun apply(context: Context, spec: JSONObject?) {
        val dpm = Device.dpm(context)
        val admin = AdminReceiver.component(context)
        val pkgs = mutableListOf<String>()
        if (spec != null && spec.optBoolean("enabled")) {
            val apps = spec.optJSONArray("apps") ?: JSONArray()
            for (i in 0 until apps.length()) {
                val id = apps.getJSONObject(i).optString("id")
                if (id.isNotEmpty() && id !in pkgs) pkgs += id
            }
        }
        val before = packages(context)
        prefs(context).edit().putString("packages", pkgs.joinToString(",")).apply()
        val pm = context.packageManager
        if (pkgs.isEmpty()) {
            dpm.setLockTaskPackages(admin, arrayOf())
            dpm.clearPackagePersistentPreferredActivities(admin, context.packageName)
            pm.setComponentEnabledSetting(home(context), PackageManager.COMPONENT_ENABLED_STATE_DISABLED, PackageManager.DONT_KILL_APP)
            if (before.isNotEmpty()) HomeActivity.refresh(context)
            return
        }
        dpm.setLockTaskPackages(admin, (pkgs + context.packageName).toTypedArray())
        if (Build.VERSION.SDK_INT >= 28) {
            // One app: nothing but the app. Several: a home button back to the list.
            val features = if (pkgs.size == 1) DevicePolicyManager.LOCK_TASK_FEATURE_NONE
            else DevicePolicyManager.LOCK_TASK_FEATURE_HOME or DevicePolicyManager.LOCK_TASK_FEATURE_GLOBAL_ACTIONS
            dpm.setLockTaskFeatures(admin, features)
        }
        val home = IntentFilter(Intent.ACTION_MAIN).apply {
            addCategory(Intent.CATEGORY_HOME)
            addCategory(Intent.CATEGORY_DEFAULT)
        }
        pm.setComponentEnabledSetting(home(context), PackageManager.COMPONENT_ENABLED_STATE_ENABLED, PackageManager.DONT_KILL_APP)
        dpm.addPersistentPreferredActivity(admin, home, home(context))
        if (before != pkgs) HomeActivity.refresh(context)
    }
}
