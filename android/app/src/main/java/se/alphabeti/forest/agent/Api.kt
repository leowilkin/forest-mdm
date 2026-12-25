package se.alphabeti.forest.agent

import org.json.JSONObject
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL

/** An answer from the server that is not a 200. */
class ServerError(val status: Int, val code: String, message: String) : IOException(message)

/** The agent protocol: the same JSON the computer agent speaks (internal/agentd/wire). */
class Api(private val state: State) {
    fun enroll(body: JSONObject): JSONObject = post("/agent/v1/enroll", body, auth = false, readTimeout = 30_000)

    fun checkin(body: JSONObject, waitSeconds: Int): JSONObject =
        post("/agent/v1/checkin", body, auth = true, readTimeout = (waitSeconds + 25) * 1000)

    private fun post(path: String, body: JSONObject, auth: Boolean, readTimeout: Int): JSONObject {
        val url = URL(state.server + path)
        if (!BuildConfig.DEBUG && url.protocol != "https") throw IOException("the Forest server address must start with https:// (this build does not use plain HTTP)")
        val conn = url.openConnection() as HttpURLConnection
        try {
            conn.requestMethod = "POST"
            conn.connectTimeout = 20_000
            conn.readTimeout = readTimeout
            conn.doOutput = true
            conn.setRequestProperty("Content-Type", "application/json")
            conn.setRequestProperty("User-Agent", "forest-agent-android")
            if (auth) {
                conn.setRequestProperty("Authorization", "Bearer " + state.secret)
                conn.setRequestProperty("X-Forest-Install", state.installId)
            }
            conn.outputStream.use { it.write(body.toString().toByteArray()) }
            val status = conn.responseCode
            val stream = if (status in 200..299) conn.inputStream else conn.errorStream
            val text = stream?.use { s -> s.readBytes().toString(Charsets.UTF_8) } ?: ""
            if (status != 200) {
                val err = runCatching { JSONObject(text) }.getOrNull()
                throw ServerError(status, err?.optString("error") ?: "", err?.optString("message") ?: "HTTP $status")
            }
            return JSONObject(text)
        } finally {
            conn.disconnect()
        }
    }

    companion object {
        const val UNENROLLED = "unenrolled"
        const val ALREADY_ENROLLED = "already_enrolled"
        const val MAX_WAIT = 50
    }
}
