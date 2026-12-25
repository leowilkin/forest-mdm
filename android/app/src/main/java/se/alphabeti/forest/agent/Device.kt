package se.alphabeti.forest.agent

import android.Manifest
import android.app.ActivityManager
import android.app.KeyguardManager
import android.app.admin.DevicePolicyManager
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.ApplicationInfo
import android.content.pm.PackageInfo
import android.content.pm.PackageManager
import android.os.BatteryManager
import android.os.Build
import android.os.Environment
import android.os.StatFs
import android.os.SystemClock
import android.provider.Settings
import org.json.JSONArray
import org.json.JSONObject
import java.net.NetworkInterface
import java.security.MessageDigest

/** What the agent reads from and does to the device as its owner. */
object Device {
    fun dpm(context: Context) = context.getSystemService(DevicePolicyManager::class.java)!!

    fun isOwner(context: Context) = dpm(context).isDeviceOwnerApp(context.packageName)

    /** The device owner may grant its own runtime permissions. */
    fun grantOwnPermissions(context: Context) {
        if (!isOwner(context)) return
        val perms = mutableListOf(Manifest.permission.READ_PHONE_STATE)
        if (Build.VERSION.SDK_INT >= 33) perms += Manifest.permission.POST_NOTIFICATIONS
        for (p in perms) {
            runCatching {
                dpm(context).setPermissionGrantState(
                    AdminReceiver.component(context), context.packageName, p,
                    DevicePolicyManager.PERMISSION_GRANT_STATE_GRANTED,
                )
            }
        }
    }

    fun name(context: Context): String =
        Settings.Global.getString(context.contentResolver, Settings.Global.DEVICE_NAME)
            ?: "${Build.MANUFACTURER} ${Build.MODEL}"

    @Suppress("DEPRECATION")
    fun serial(): String = runCatching {
        if (Build.VERSION.SDK_INT >= 26) Build.getSerial() else Build.SERIAL
    }.getOrNull()?.takeIf { it.isNotEmpty() && it != Build.UNKNOWN } ?: ""

    fun agentVersion(context: Context): String =
        runCatching { context.packageManager.getPackageInfo(context.packageName, 0).versionName }.getOrNull() ?: ""

    fun facts(context: Context): JSONObject {
        val f = JSONObject()
        f.put("hostname", name(context))
        f.put("os_name", "Android")
        f.put("os_version", Build.VERSION.RELEASE)
        f.put("os_build", Build.DISPLAY)
        System.getProperty("os.version")?.let { f.put("kernel", it) }
        Build.SUPPORTED_ABIS.firstOrNull()?.let { f.put("arch", it) }
        f.put("cpu_cores", Runtime.getRuntime().availableProcessors())
        val mem = ActivityManager.MemoryInfo()
        context.getSystemService(ActivityManager::class.java)?.getMemoryInfo(mem)
        if (mem.totalMem > 0) f.put("memory_bytes", mem.totalMem)
        runCatching {
            val st = StatFs(Environment.getDataDirectory().path)
            f.put("disk_total_bytes", st.totalBytes)
            f.put("disk_free_bytes", st.availableBytes)
        }
        battery(context)?.let { f.put("battery_percent", it) }
        val dpm = dpm(context)
        f.put("disk_encrypted", dpm.storageEncryptionStatus.let {
            it == DevicePolicyManager.ENCRYPTION_STATUS_ACTIVE ||
                it == DevicePolicyManager.ENCRYPTION_STATUS_ACTIVE_PER_USER ||
                it == DevicePolicyManager.ENCRYPTION_STATUS_ACTIVE_DEFAULT_KEY
        })
        context.getSystemService(KeyguardManager::class.java)?.let { f.put("passcode_set", it.isDeviceSecure) }
        f.put("supervised", isOwner(context))
        if (isOwner(context)) {
            val timeout = dpm.getMaximumTimeToLock(AdminReceiver.component(context))
            f.put("screen_lock", timeout > 0)
            f.put("auto_updates", dpm.systemUpdatePolicy?.policyType == android.app.admin.SystemUpdatePolicy.TYPE_INSTALL_AUTOMATIC)
        }
        f.put("uptime_seconds", SystemClock.elapsedRealtime() / 1000)
        addresses()?.let { f.put("ip_addresses", it) }
        f.put("agent_version", agentVersion(context))
        f.put("extra", JSONObject().apply {
            put("android_sdk", Build.VERSION.SDK_INT)
            if (Build.VERSION.SDK_INT >= 23) put("security_patch", Build.VERSION.SECURITY_PATCH)
            put("manufacturer", Build.MANUFACTURER)
            put("model", Build.MODEL)
        })
        return f
    }

    private fun battery(context: Context): Int? {
        val i = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED)) ?: return null
        val level = i.getIntExtra(BatteryManager.EXTRA_LEVEL, -1)
        val scale = i.getIntExtra(BatteryManager.EXTRA_SCALE, -1)
        return if (level >= 0 && scale > 0) level * 100 / scale else null
    }

    private fun addresses(): JSONArray? = runCatching {
        val out = JSONArray()
        for (ni in NetworkInterface.getNetworkInterfaces()) {
            if (ni.isLoopback || !ni.isUp) continue
            for (a in ni.inetAddresses) {
                val h = a.hostAddress ?: continue
                if (!h.contains('%')) out.put(h)
            }
        }
        out
    }.getOrNull()

    /** Apps people can see: anything with a launcher entry, and every app that is not part of the system. */
    @Suppress("DEPRECATION")
    fun software(context: Context): JSONArray {
        val pm = context.packageManager
        val launchable = pm.queryIntentActivities(
            Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER), 0,
        ).map { it.activityInfo.packageName }.toSet()
        val out = JSONArray()
        val pkgs: List<PackageInfo> = pm.getInstalledPackages(0)
        for (p in pkgs.sortedBy { it.packageName }) {
            val ai = p.applicationInfo ?: continue
            val system = ai.flags and ApplicationInfo.FLAG_SYSTEM != 0
            if (system && p.packageName !in launchable) continue
            out.put(JSONObject().apply {
                put("name", pm.getApplicationLabel(ai).toString())
                put("version", p.versionName ?: versionCode(p).toString())
                put("source", if (system) "system" else "apk")
                put("bundle_id", p.packageName)
            })
        }
        return out
    }

    @Suppress("DEPRECATION")
    fun versionCode(p: PackageInfo): Long = if (Build.VERSION.SDK_INT >= 28) p.longVersionCode else p.versionCode.toLong()

    /** The installed version code of a package, or null. */
    fun installedVersion(context: Context, pkg: String): Long? = try {
        versionCode(context.packageManager.getPackageInfo(pkg, 0))
    } catch (_: PackageManager.NameNotFoundException) {
        null
    }

    fun sha256(s: String): String =
        MessageDigest.getInstance("SHA-256").digest(s.toByteArray()).joinToString("") { "%02x".format(it) }
}
