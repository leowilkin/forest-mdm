package se.alphabeti.forest.agent

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import android.util.Log
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException

/**
 * The agent: a foreground service that enrolls once and then checks in with
 * the server in a long poll, carrying out what comes back.
 */
class AgentService : Service() {
    @Volatile private var running = false
    private var thread: Thread? = null

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        val nm = getSystemService(NotificationManager::class.java)
        val builder = if (Build.VERSION.SDK_INT >= 26) {
            nm.createNotificationChannel(NotificationChannel("agent", "Device management", NotificationManager.IMPORTANCE_MIN))
            Notification.Builder(this, "agent")
        } else {
            @Suppress("DEPRECATION")
            Notification.Builder(this).setPriority(Notification.PRIORITY_MIN)
        }
        val open = PendingIntent.getActivity(this, 0, Intent(this, HomeActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val n = builder.setSmallIcon(R.drawable.ic_forest)
            .setContentTitle("This device is managed by your organization")
            .setContentIntent(open)
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= 34) {
            startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(1, n)
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        wake(this)
        if (!running) {
            running = true
            thread = Thread({ loop() }, "forest-agent").apply { start() }
        }
        return START_STICKY
    }

    override fun onDestroy() {
        running = false
        thread?.interrupt()
        super.onDestroy()
    }

    private fun loop() {
        val st = State(this)
        val api = Api(st)
        var failures = 0
        while (running) {
            try {
                if (!Device.isOwner(this)) {
                    st.problem = "The Forest agent is not this device's owner. Factory-reset the device and set it up with the QR code from Forest."
                    break
                }
                if (st.server.isEmpty()) {
                    // Setup may still be handing over the address; look again soon.
                    st.problem = "No Forest server address. Set the device up again with the QR code from Forest."
                    pause(30_000)
                    continue
                }
                if (!st.enrolled) enroll(st, api)
                val busy = cycle(st, api)
                st.problem = ""
                st.lastContact = System.currentTimeMillis()
                failures = 0
                if (!busy) pause(60_000)
            } catch (e: ServerError) {
                when {
                    e.code == Api.UNENROLLED -> {
                        // The device was removed in Forest: stop managing it.
                        Log.i(TAG, "the server no longer knows this device; leaving")
                        Commands.leave(this)
                        return
                    }
                    e.code == Api.ALREADY_ENROLLED -> st.resetInstallId()
                    e.status == 403 -> st.problem = "The enrollment code was refused: ${e.message}. Create a new enrollment link in Forest and set the device up again."
                    else -> st.problem = "The Forest server answered: ${e.message}"
                }
                failures++
                pause(backoff(failures))
            } catch (e: IOException) {
                st.problem = "Cannot reach the Forest server: ${e.message}"
                failures++
                pause(backoff(failures))
            } catch (e: InterruptedException) {
                return
            } catch (e: Exception) {
                Log.e(TAG, "check-in failed", e)
                st.problem = "Something went wrong: ${e.message ?: e}"
                failures++
                pause(backoff(failures))
            }
        }
        running = false
        stopSelf()
    }

    /** When a policy applied only in part, try the stored policies again later. */
    @Volatile private var retryPoliciesAt = 0L

    private fun applyPolicies(st: State, pols: JSONArray) {
        val reports = Policies.apply(this, pols)
        State.locked { st.pendingPolicyReports = reports }
        st.lastFacts = 0 // the settings just changed: report them now
        val failed = reports.keys().asSequence().any { !reports.getJSONObject(it).optBoolean("ok", true) }
        retryPoliciesAt = if (failed) System.currentTimeMillis() + 15 * 60_000L else 0L
    }

    private fun backoff(n: Int): Long = minOf(15_000L shl minOf(n, 5), 10 * 60_000L)

    private fun pause(ms: Long) {
        synchronized(wakeLock) { (wakeLock as Object).wait(ms) }
    }

    private fun enroll(st: State, api: Api) {
        if (st.token.isEmpty()) throw ServerError(403, "bad_token", "no enrollment code was given at setup")
        val body = JSONObject()
            .put("token", st.token)
            .put("install_id", st.installId)
            .put("platform", "android")
            .put("hostname", Device.name(this))
            .put("serial", Device.serial())
            .put("model", Build.MODEL)
            .put("manufacturer", Build.MANUFACTURER)
            .put("os_version", Build.VERSION.RELEASE)
            .put("agent_version", Device.agentVersion(this))
        val resp = api.enroll(body)
        st.secret = resp.getString("secret")
        st.deviceId = resp.optString("device_id")
        st.token = ""
    }

    /** One check-in. Returns true when the next one should follow at once. */
    private fun cycle(st: State, api: Api): Boolean {
        Apps.reconcile(this)
        if (retryPoliciesAt in 1..System.currentTimeMillis()) applyPolicies(st, st.policies)
        val req = JSONObject().put("policy_hash", st.policyHash)
        val now = System.currentTimeMillis()
        if (now - st.lastFacts > 60 * 60_000L) {
            req.put("facts", Device.facts(this))
            val sw = Device.software(this)
            val hash = Device.sha256(sw.toString())
            if (hash != st.softwareHash) {
                req.put("software", sw)
                req.put("software_hash_pending", hash)
            }
        }
        val (results, policyReports, appReports) = State.locked {
            Triple(st.pendingResults, st.pendingPolicyReports, st.pendingAppReports)
        }
        if (results.length() > 0) req.put("results", results)
        if (policyReports.length() > 0) req.put("policies", values(policyReports))
        if (appReports.length() > 0) req.put("apps", values(appReports))
        val softwareHash = req.remove("software_hash_pending") as String?
        // While an install is under way, ask back soon so its result goes out
        // quickly; a held long poll cannot be cut short.
        val installing = st.appProgress.let { p -> p.keys().asSequence().any { p.getJSONObject(it).optString("status") == Apps.INSTALLING } }
        val wait = when {
            appReports.length() > 0 || results.length() > 0 -> 0
            installing -> 5
            else -> Api.MAX_WAIT
        }
        req.put("wait_seconds", wait)

        val started = System.currentTimeMillis()
        val resp = api.checkin(req, wait)
        val held = System.currentTimeMillis() - started > 5_000

        // The server has the reports: forget the ones that were sent.
        State.locked {
            if (req.has("facts")) st.lastFacts = now
            if (softwareHash != null) st.softwareHash = softwareHash
            st.pendingResults = JSONArray().also { left ->
                val sent = (0 until results.length()).map { results.getJSONObject(it).getString("id") }.toSet()
                val cur = st.pendingResults
                for (i in 0 until cur.length()) if (cur.getJSONObject(i).getString("id") !in sent) left.put(cur.get(i))
            }
            st.pendingPolicyReports = without(st.pendingPolicyReports, policyReports)
            st.pendingAppReports = without(st.pendingAppReports, appReports)
        }

        var busy = false
        resp.optJSONArray("policies")?.let { pols ->
            busy = true
            st.policies = pols
            st.apps = resp.optJSONArray("apps") ?: JSONArray()
            applyPolicies(st, pols)
        }
        st.policyHash = resp.optString("policy_hash", st.policyHash)

        val cmds = resp.optJSONArray("commands") ?: JSONArray()
        val afters = mutableListOf<Commands.After>()
        for (i in 0 until cmds.length()) {
            busy = true
            val out = Commands.run(this, cmds.getJSONObject(i))
            State.locked { st.pendingResults = st.pendingResults.put(out.result) }
            if (out.after != Commands.After.NOTHING) afters += out.after
        }
        if (afters.isNotEmpty()) {
            // Report before rebooting, wiping or leaving: afterwards there is no one to.
            val final = JSONObject().put("results", st.pendingResults).put("reports_only", true).put("policy_hash", st.policyHash)
            runCatching { api.checkin(final, 0) }
            State.locked { st.pendingResults = JSONArray() }
            for (a in afters) Commands.after(this, a)
        }
        if (busy) Apps.reconcile(this)
        // After a long poll the server held, ask again at once; if it answered
        // straight away with nothing, wait before asking again.
        return busy || held || wait == 0
    }

    private fun values(o: JSONObject): JSONArray {
        val out = JSONArray()
        for (k in o.keys()) out.put(o.get(k))
        return out
    }

    /** cur minus the entries of sent that are unchanged. */
    private fun without(cur: JSONObject, sent: JSONObject): JSONObject {
        val out = JSONObject()
        for (k in cur.keys()) {
            val v = cur.get(k)
            if (sent.has(k) && sent.get(k).toString() == v.toString()) continue
            out.put(k, v)
        }
        return out
    }

    companion object {
        private const val TAG = "ForestAgent"
        private val wakeLock = Any()

        fun start(context: Context) {
            val i = Intent(context, AgentService::class.java)
            if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(i) else context.startService(i)
        }

        fun stop(context: Context) {
            context.stopService(Intent(context, AgentService::class.java))
        }

        /** Ends a pause early, so a new report goes out now. */
        fun wake(context: Context) {
            synchronized(wakeLock) { (wakeLock as Object).notifyAll() }
        }
    }
}
