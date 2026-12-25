package se.alphabeti.forest.companion

import android.content.Context
import android.content.RestrictionsManager
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.util.Log
import com.google.android.managementapi.commands.LocalCommandClientFactory
import com.google.android.managementapi.commands.model.IssueCommandRequest
import org.json.JSONArray
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

const val TAG = "forest-companion"

/**
 * Brings the device in line with the app list Forest wrote into this app's
 * managed configuration: every app that is missing or older is downloaded
 * from Forest, checked against its SHA-256, and handed to Android Device
 * Policy to install as a custom app. Android Device Policy reports the outcome
 * to [StatusService]; Forest learns it from Google's app reports.
 */
object Sync {
    data class Wanted(val pkg: String, val versionCode: Long, val url: String, val sha256: String, val size: Long)

    private val worker = Executors.newSingleThreadExecutor()

    /** Runs a pass on the worker thread; [done] is called afterwards. */
    fun soon(context: Context, done: (() -> Unit)? = null) {
        val app = context.applicationContext
        worker.execute {
            try {
                run(app)
            } catch (e: Exception) {
                Log.e(TAG, "sync failed", e)
            } finally {
                done?.invoke()
            }
        }
    }

    fun wanted(context: Context): List<Wanted> {
        val rm = context.getSystemService(RestrictionsManager::class.java) ?: return emptyList()
        var raw = rm.applicationRestrictions.getString("apps").orEmpty()
        if (BuildConfig.DEBUG && raw.isBlank()) {
            // Debug builds can be given a list by hand (StatusActivity), for
            // devices that are not managed through Google.
            raw = context.getSharedPreferences("debug", Context.MODE_PRIVATE).getString("apps", "").orEmpty()
        }
        if (raw.isBlank()) return emptyList()
        val list = try {
            JSONArray(raw)
        } catch (e: Exception) {
            Log.w(TAG, "the app list from Forest is not valid JSON", e)
            return emptyList()
        }
        return (0 until list.length()).mapNotNull { i ->
            val o = list.optJSONObject(i) ?: return@mapNotNull null
            val pkg = o.optString("package")
            if (pkg.isEmpty() || o.optString("url").isEmpty()) return@mapNotNull null
            Wanted(pkg, o.optLong("version_code"), o.optString("url"), o.optString("sha256").lowercase(), o.optLong("size"))
        }
    }

    /** Debug builds: fetch the hand-given list (see StatusActivity). */
    private fun debugList(context: Context) {
        val prefs = context.getSharedPreferences("debug", Context.MODE_PRIVATE)
        val url = prefs.getString("apps_url", null) ?: return
        runCatching {
            val text = URL(url).readText()
            JSONArray(text)
            prefs.edit().putString("apps", text).commit()
        }.onFailure { Log.w(TAG, "debug app list from $url", it) }
    }

    fun installedVersion(context: Context, pkg: String): Long? = try {
        val info = context.packageManager.getPackageInfo(pkg, 0)
        if (Build.VERSION.SDK_INT >= 28) info.longVersionCode else @Suppress("DEPRECATION") info.versionCode.toLong()
    } catch (_: PackageManager.NameNotFoundException) {
        null
    }

    private fun run(context: Context) {
        if (BuildConfig.DEBUG) debugList(context)
        val status = Status(context)
        val apps = wanted(context)
        status.forget(apps.map { it.pkg }.toSet())
        cleanup(context)
        for (w in apps) {
            val have = installedVersion(context, w.pkg)
            when {
                have == w.versionCode -> {
                    status.set(w, Status.INSTALLED, "")
                    continue
                }
                have != null && have > w.versionCode -> {
                    status.set(w, Status.FAILED, "a newer build ($have) is installed; Android does not install an older one over it")
                    continue
                }
            }
            if (!status.due(w)) continue
            status.attempt(w)
            try {
                install(context, w)
                status.set(w, Status.INSTALLING, "handed to Android Device Policy")
            } catch (e: Exception) {
                Log.w(TAG, "install of ${w.pkg} ${w.versionCode} failed", e)
                status.failed(w, e.message ?: e.toString())
            }
        }
    }

    private fun storage(context: Context): File {
        val client = LocalCommandClientFactory.create(context)
        return client.getInstallCustomAppCommandHelper().customApksStorageDirectory
            ?: throw IOException("Android Device Policy has no folder for custom apps yet; this device may not be fully managed")
    }

    private fun install(context: Context, w: Wanted) {
        val dir = storage(context)
        dir.mkdirs()
        val file = File(dir, "${w.pkg}-${w.versionCode}.apk")
        download(w, file)
        val request = IssueCommandRequest.builder()
            .setInstallCustomApp(
                IssueCommandRequest.InstallCustomApp.builder()
                    .setPackageName(w.pkg)
                    .setPackageUri(Uri.fromFile(file).toString())
                    .build()
            )
            .build()
        try {
            LocalCommandClientFactory.create(context).issueCommand(request).get(2, TimeUnit.MINUTES)
        } catch (e: Exception) {
            file.delete()
            val why = e.cause?.message ?: e.message ?: e.toString()
            if ("clouddpc" in why && "UNIMPLEMENTED" in why) {
                throw IOException("Android Device Policy is not managing this device, so it cannot install apps for Forest. The companion app works on devices enrolled in Android Enterprise as fully managed.", e)
            }
            throw IOException("Android Device Policy did not take the install: $why", e)
        }
        // The file stays until Android Device Policy reports the outcome
        // (StatusService), or a later pass finds it stale.
    }

    private fun download(w: Wanted, file: File) {
        val url = URL(w.url)
        if (!BuildConfig.DEBUG && url.protocol != "https") throw IOException("the download link must start with https:// (this build does not use plain HTTP)")
        val conn = url.openConnection() as HttpURLConnection
        conn.connectTimeout = 30_000
        conn.readTimeout = 60_000
        try {
            if (conn.responseCode != 200) throw IOException("Forest answered ${conn.responseCode} for the download")
            val digest = MessageDigest.getInstance("SHA-256")
            var total = 0L
            conn.inputStream.use { input ->
                file.outputStream().use { out ->
                    val buf = ByteArray(64 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        total += n
                        if (w.size > 0 && total > w.size) throw IOException("the download is larger than Forest said")
                        digest.update(buf, 0, n)
                        out.write(buf, 0, n)
                    }
                }
            }
            val sum = digest.digest().joinToString("") { "%02x".format(it) }
            if ((w.size > 0 && total != w.size) || (w.sha256.isNotEmpty() && sum != w.sha256)) {
                throw IOException("the download does not match the app in Forest (size or SHA-256 differ)")
            }
        } catch (e: Exception) {
            file.delete()
            throw e
        } finally {
            conn.disconnect()
        }
    }

    /** Removes downloads older than a day that nobody reported on. */
    private fun cleanup(context: Context) {
        val dir = runCatching { storage(context) }.getOrNull() ?: return
        val old = System.currentTimeMillis() - TimeUnit.DAYS.toMillis(1)
        dir.listFiles()?.filter { it.isFile && it.lastModified() < old }?.forEach { it.delete() }
    }
}

/**
 * What the companion knows about each app, for the status screen and for
 * spacing out retries. Forest does not read this: it follows Google's reports.
 */
class Status(context: Context) {
    companion object {
        const val INSTALLED = "installed"
        const val INSTALLING = "installing"
        const val FAILED = "failed"
        private const val MAX_WAIT = 6 * 60 * 60_000L
        private const val FIRST_WAIT = 15 * 60_000L
        private const val INSTALL_WAIT = 10 * 60_000L
    }

    private val prefs = context.getSharedPreferences("status", Context.MODE_PRIVATE)

    fun all(): Map<String, JSONObject> = prefs.all.mapNotNull { (k, v) ->
        runCatching { k to JSONObject(v as String) }.getOrNull()
    }.toMap()

    private fun get(pkg: String) = prefs.getString(pkg, null)?.let { runCatching { JSONObject(it) }.getOrNull() } ?: JSONObject()

    private fun put(pkg: String, o: JSONObject) = prefs.edit().putString(pkg, o.toString()).apply()

    fun forget(keep: Set<String>) {
        val e = prefs.edit()
        prefs.all.keys.filter { it !in keep }.forEach { e.remove(it) }
        e.apply()
    }

    fun set(w: Sync.Wanted, state: String, detail: String) {
        val o = get(w.pkg)
        if (o.optLong("version_code") != w.versionCode) o.put("failures", 0)
        o.put("version_code", w.versionCode).put("state", state).put("detail", detail)
        put(w.pkg, o)
    }

    fun attempt(w: Sync.Wanted) {
        val o = get(w.pkg)
        if (o.optLong("version_code") != w.versionCode) o.put("failures", 0)
        put(w.pkg, o.put("version_code", w.versionCode).put("tried_at", System.currentTimeMillis()))
    }

    fun failed(w: Sync.Wanted, detail: String) {
        val o = get(w.pkg)
        o.put("version_code", w.versionCode).put("state", FAILED).put("detail", detail).put("failures", o.optInt("failures") + 1)
        put(w.pkg, o)
    }

    /** Records an outcome Android Device Policy reported for a package. */
    fun reported(pkg: String, ok: Boolean, detail: String) {
        val o = get(pkg)
        if (o.length() == 0) return
        if (ok) {
            o.put("state", INSTALLING).put("detail", "installed by Android Device Policy; checking")
        } else {
            o.put("state", FAILED).put("detail", detail).put("failures", o.optInt("failures") + 1)
        }
        put(pkg, o)
    }

    /** Whether it is time to try this version again. */
    fun due(w: Sync.Wanted): Boolean {
        val o = get(w.pkg)
        if (o.optLong("version_code") != w.versionCode) return true
        val since = System.currentTimeMillis() - o.optLong("tried_at")
        return when (o.optString("state")) {
            INSTALLING -> since > INSTALL_WAIT
            FAILED -> since > minOf(FIRST_WAIT shl minOf(o.optInt("failures"), 5), MAX_WAIT)
            else -> true
        }
    }
}
