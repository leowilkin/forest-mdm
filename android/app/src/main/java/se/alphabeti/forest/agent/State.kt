package se.alphabeti.forest.agent

import android.content.Context
import android.content.SharedPreferences
import org.json.JSONArray
import org.json.JSONObject
import java.util.UUID

/**
 * Everything the agent keeps between runs. Stored in device-protected storage
 * so the agent can reach the server after a reboot before anyone unlocks the
 * device.
 */
class State(context: Context) {
    private val prefs: SharedPreferences =
        context.createDeviceProtectedStorageContext().getSharedPreferences("forest", Context.MODE_PRIVATE)

    var server: String
        get() = prefs.getString("server", "") ?: ""
        set(v) = prefs.edit().putString("server", v.trimEnd('/')).apply()

    /** The enrollment token from the QR code; forgotten once enrolled. */
    var token: String
        get() = prefs.getString("token", "") ?: ""
        set(v) = prefs.edit().putString("token", v).apply()

    val installId: String
        get() {
            prefs.getString("install_id", null)?.let { return it }
            val id = UUID.randomUUID().toString()
            prefs.edit().putString("install_id", id).apply()
            return id
        }

    /** A new install id, after the server lost track of an enrollment that never finished. */
    fun resetInstallId() = prefs.edit().remove("install_id").apply()

    /** What the agent last ran into, for the status screen. Empty when all is well. */
    var problem: String
        get() = prefs.getString("problem", "") ?: ""
        set(v) = prefs.edit().putString("problem", v).apply()

    var lastContact: Long
        get() = prefs.getLong("last_contact", 0)
        set(v) = prefs.edit().putLong("last_contact", v).apply()

    var secret: String
        get() = prefs.getString("secret", "") ?: ""
        set(v) = prefs.edit().putString("secret", v).apply()

    var deviceId: String
        get() = prefs.getString("device_id", "") ?: ""
        set(v) = prefs.edit().putString("device_id", v).apply()

    var policyHash: String
        get() = prefs.getString("policy_hash", "") ?: ""
        set(v) = prefs.edit().putString("policy_hash", v).apply()

    /** The policies last received, highest priority first. */
    var policies: JSONArray
        get() = JSONArray(prefs.getString("policies", null) ?: "[]")
        set(v) = prefs.edit().putString("policies", v.toString()).apply()

    /** The library apps last received. */
    var apps: JSONArray
        get() = JSONArray(prefs.getString("apps", null) ?: "[]")
        set(v) = prefs.edit().putString("apps", v.toString()).apply()

    var softwareHash: String
        get() = prefs.getString("software_hash", "") ?: ""
        set(v) = prefs.edit().putString("software_hash", v).apply()

    var lastFacts: Long
        get() = prefs.getLong("last_facts", 0)
        set(v) = prefs.edit().putLong("last_facts", v).apply()

    /** Per app: where its install stands, see Apps. */
    var appProgress: JSONObject
        get() = JSONObject(prefs.getString("app_progress", null) ?: "{}")
        set(v) = prefs.edit().putString("app_progress", v.toString()).apply()

    /** Reports not yet acknowledged by the server, keyed by app or policy id. */
    var pendingAppReports: JSONObject
        get() = JSONObject(prefs.getString("app_reports", null) ?: "{}")
        set(v) = prefs.edit().putString("app_reports", v.toString()).apply()

    var pendingPolicyReports: JSONObject
        get() = JSONObject(prefs.getString("policy_reports", null) ?: "{}")
        set(v) = prefs.edit().putString("policy_reports", v.toString()).apply()

    var pendingResults: JSONArray
        get() = JSONArray(prefs.getString("results", null) ?: "[]")
        set(v) = prefs.edit().putString("results", v.toString()).apply()

    val enrolled: Boolean get() = secret.isNotEmpty()

    fun clear() = prefs.edit().clear().apply()

    companion object {
        private val lock = Any()

        /** Read-modify-write of one JSON value, safe across threads. */
        fun <T> locked(block: () -> T): T = synchronized(lock) { block() }
    }
}
