package se.alphabeti.forest.agent

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import org.json.JSONObject
import java.io.File
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.security.MessageDigest

/**
 * Keeps the library apps the server lists installed at the version it lists.
 * Installs go through PackageInstaller, which a device owner may use without
 * asking anyone. Android itself checks the signature and refuses downgrades;
 * the agent reports those refusals instead of retrying them every minute.
 */
object Apps {
    const val INSTALLING = "installing"
    const val INSTALLED = "installed"
    const val FAILED = "failed"

    /** How long a failed version waits before the next try. */
    private const val RETRY_MS = 60 * 60 * 1000L

    /** An install that never reported back is given up after this long. */
    private const val STALE_MS = 30 * 60 * 1000L

    fun report(context: Context, appId: String, versionId: String, status: String, detail: String = "") {
        State.locked {
            val st = State(context)
            val r = st.pendingAppReports
            r.put(appId, JSONObject().put("id", appId).put("version_id", versionId).put("status", status).put("detail", detail))
            st.pendingAppReports = r
            val p = st.appProgress
            p.put(appId, JSONObject().put("version_id", versionId).put("status", status).put("at", System.currentTimeMillis()))
            st.appProgress = p
        }
    }

    /** Goes through the apps and starts what is due. Runs on the agent thread. */
    fun reconcile(context: Context) {
        val st = State(context)
        val apps = st.apps
        for (i in 0 until apps.length()) {
            val a = apps.getJSONObject(i)
            runCatching { one(context, st, a) }.onFailure {
                report(context, a.getString("id"), a.getString("version_id"), FAILED, it.message ?: it.toString())
            }
        }
    }

    private fun one(context: Context, st: State, a: JSONObject) {
        val id = a.getString("id")
        val versionId = a.getString("version_id")
        val pkg = a.getString("package")
        val code = a.getLong("version_code")
        val installed = Device.installedVersion(context, pkg)
        val progress = st.appProgress.optJSONObject(id)
        val sameVersion = progress?.optString("version_id") == versionId
        val status = if (sameVersion) progress!!.optString("status") else ""
        val at = progress?.optLong("at") ?: 0L
        val now = System.currentTimeMillis()

        if (installed == code) {
            if (status != INSTALLED) report(context, id, versionId, INSTALLED)
            return
        }
        if (installed != null && installed > code) {
            if (status != FAILED) {
                report(context, id, versionId, FAILED,
                    "the device has a newer build of this app (version code $installed) and Android cannot go back to $code. Upload a build with a higher versionCode, or remove the app from the device first.")
            }
            return
        }
        when (status) {
            INSTALLING -> if (now - at < STALE_MS) return
            FAILED -> if (now - at < RETRY_MS) return
        }
        val minSdk = a.optInt("min_sdk", 0)
        if (minSdk > Build.VERSION.SDK_INT) {
            if (status != FAILED) {
                report(context, id, versionId, FAILED,
                    "the app needs Android API level $minSdk and this device runs ${Build.VERSION.SDK_INT} (Android ${Build.VERSION.RELEASE}).")
            }
            return
        }
        report(context, id, versionId, INSTALLING)
        val file = download(context, a)
        try {
            install(context, file, id, versionId, pkg)
        } finally {
            file.delete()
        }
    }

    private fun download(context: Context, a: JSONObject): File {
        val dir = File(context.cacheDir, "apps").apply { mkdirs() }
        dir.listFiles()?.forEach { it.delete() }
        val file = File(dir, a.getString("version_id") + ".apk")
        val url = URL(a.getString("url"))
        if (!BuildConfig.DEBUG && url.protocol != "https") throw IOException("the download link must start with https:// (this build does not use plain HTTP)")
        val conn = url.openConnection() as HttpURLConnection
        conn.connectTimeout = 20_000
        conn.readTimeout = 60_000
        try {
            if (conn.responseCode != 200) error("the download failed with HTTP ${conn.responseCode}")
            val md = MessageDigest.getInstance("SHA-256")
            conn.inputStream.use { input ->
                file.outputStream().use { out ->
                    val buf = ByteArray(64 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n < 0) break
                        md.update(buf, 0, n)
                        out.write(buf, 0, n)
                    }
                }
            }
            val sum = md.digest().joinToString("") { "%02x".format(it) }
            if (sum != a.getString("sha256")) {
                file.delete()
                error("the downloaded file does not match the library's checksum; it was damaged on the way")
            }
        } finally {
            conn.disconnect()
        }
        return file
    }

    private fun install(context: Context, file: File, appId: String, versionId: String, pkg: String) {
        val installer = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL)
        params.setAppPackageName(pkg)
        params.setSize(file.length())
        if (Build.VERSION.SDK_INT >= 31) {
            params.setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_NOT_REQUIRED)
        }
        val sessionId = installer.createSession(params)
        installer.openSession(sessionId).use { session ->
            session.openWrite("app.apk", 0, file.length()).use { out ->
                file.inputStream().use { it.copyTo(out) }
                session.fsync(out)
            }
            val intent = Intent(context, InstallReceiver::class.java)
                .putExtra(InstallReceiver.EXTRA_APP, appId)
                .putExtra(InstallReceiver.EXTRA_VERSION, versionId)
                .putExtra(InstallReceiver.EXTRA_PACKAGE, pkg)
            var flags = PendingIntent.FLAG_UPDATE_CURRENT
            if (Build.VERSION.SDK_INT >= 31) flags = flags or PendingIntent.FLAG_MUTABLE
            val pi = PendingIntent.getBroadcast(context, sessionId, intent, flags)
            session.commit(pi.intentSender)
        }
    }
}
