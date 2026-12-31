package dev.neopush.sdk

import android.content.Context
import android.os.Build
import org.json.JSONArray
import org.json.JSONObject
import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.Locale
import java.util.TimeZone
import java.util.UUID
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.Executors
import java.util.concurrent.ScheduledExecutorService
import java.util.concurrent.ScheduledFuture
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicBoolean
import java.util.concurrent.atomic.AtomicLong
import kotlin.math.min
import kotlin.random.Random

/**
 * NeoPush Android Kotlin SDK (v1.1)
 * Implements 16-byte NeoPush binary framing (JSON codec), automatic environment telemetry
 * collection, persistent deviceId management, and self-contained offline token / DND updates
 * over the authenticated WebSocket session (CMD_DEVICE_UPDATE_REQ 0x10).
 */
object NeoPushProtocol {
    const val MAGIC: Byte = 0x9E.toByte()
    const val VER_EXT: Byte = 0x10
    const val CODEC_JSON: Byte = 0x01

    const val CMD_AUTH_REQ: Byte = 0x01
    const val CMD_AUTH_RESP: Byte = 0x02
    const val CMD_PING: Byte = 0x03
    const val CMD_PONG: Byte = 0x04
    const val CMD_PUSH: Byte = 0x05
    const val CMD_PUSH_ACK: Byte = 0x06
    const val CMD_SYNC_REQ: Byte = 0x07
    const val CMD_SYNC_RESP: Byte = 0x08
    const val CMD_SUB_REQ: Byte = 0x09
    const val CMD_SUB_RESP: Byte = 0x0A
    const val CMD_RECONNECT: Byte = 0x0B
    const val CMD_KICK: Byte = 0x0C
    const val CMD_REVOKE: Byte = 0x0D
    const val CMD_RECEIPT: Byte = 0x0E
    const val CMD_ERROR: Byte = 0x0F
    const val CMD_DEVICE_UPDATE_REQ: Byte = 0x10
    const val CMD_DEVICE_UPDATE_RESP: Byte = 0x11

    private val seqGen = AtomicLong(1)

    data class Frame(val cmd: Byte, val seqId: Long, val body: ByteArray)

    fun encodeWithSeq(cmd: Byte, bodyJson: String = ""): Pair<Long, ByteArray> {
        val seq = seqGen.getAndIncrement()
        val body = bodyJson.toByteArray(Charsets.UTF_8)
        val buf = ByteBuffer.allocate(16 + body.size).order(ByteOrder.BIG_ENDIAN)
        buf.put(MAGIC)
        buf.put(VER_EXT)
        buf.put(CODEC_JSON)
        buf.put(cmd)
        buf.putInt(body.size)
        buf.putLong(seq)
        buf.put(body)
        return seq to buf.array()
    }

    fun encode(cmd: Byte, bodyJson: String = ""): ByteArray = encodeWithSeq(cmd, bodyJson).second

    fun decode(raw: ByteArray): Frame? {
        if (raw.size < 16 || raw[0] != MAGIC) return null
        val buf = ByteBuffer.wrap(raw).order(ByteOrder.BIG_ENDIAN)
        buf.get() // magic
        val extLen = (buf.get().toInt() and 0x0F) * 4
        buf.get() // flags
        val cmd = buf.get()
        val bodyLen = buf.int
        val seqId = buf.long
        if (raw.size < 16 + extLen + bodyLen) return null
        val body = raw.copyOfRange(16 + extLen, 16 + extLen + bodyLen)
        return Frame(cmd = cmd, seqId = seqId, body = body)
    }
}

data class NeoPushEnvironment(
    val osName: String,
    val osVersion: String,
    val deviceModel: String,
    val appVersion: String,
    val sdkVersion: String,
    val locale: String,
    val timezone: String,
    val userAgent: String,
    val envMeta: Map<String, String> = emptyMap(),
) {
    companion object {
        const val SDK_VERSION = "android-1.1.0"

        fun collect(
            context: Context,
            appVersionOverride: String? = null,
            extraMeta: Map<String, String> = emptyMap(),
        ): NeoPushEnvironment {
            val osVer = Build.VERSION.RELEASE ?: Build.VERSION.SDK_INT.toString()
            val model = listOfNotNull(
                Build.MANUFACTURER?.trim()?.takeIf { it.isNotEmpty() },
                Build.MODEL?.trim()?.takeIf { it.isNotEmpty() },
            ).joinToString(" ")
            val pkgInfo = runCatching {
                context.packageManager.getPackageInfo(context.packageName, 0)
            }.getOrNull()
            val appVersion = appVersionOverride ?: pkgInfo?.versionName.orEmpty()
            val locale = Locale.getDefault().toLanguageTag()
            val timezone = TimeZone.getDefault().id
            val ua = "NeoPush-Android/$SDK_VERSION ($model; Android $osVer)"

            val meta = LinkedHashMap<String, String>()
            meta["sdk_int"] = Build.VERSION.SDK_INT.toString()
            if (Build.BRAND.isNotBlank()) meta["brand"] = Build.BRAND
            meta.putAll(extraMeta)

            return NeoPushEnvironment(
                osName = "Android",
                osVersion = osVer,
                deviceModel = model,
                appVersion = appVersion,
                sdkVersion = SDK_VERSION,
                locale = locale,
                timezone = timezone,
                userAgent = ua,
                envMeta = meta,
            )
        }
    }
}

/**
 * Lightweight transport abstraction so apps can plug in OkHttp WebSocket or any binary WS client.
 */
interface NeoPushTransport {
    fun sendBinary(bytes: ByteArray): Boolean
    fun close(code: Int, reason: String)
}

interface NeoPushTransportFactory {
    fun open(
        wsUrl: String,
        onOpen: () -> Unit,
        onBinary: (ByteArray) -> Unit,
        onClosed: () -> Unit,
    ): NeoPushTransport
}

/**
 * Self-contained Android NeoPush client.
 * Usage: call connect() once; use registerPushToken(vendor, token) whenever FCM/HMS/MiPush rotates a token.
 */
class NeoPushClient(
    private val context: Context,
    private val wsUrl: String,
    private val appId: String,
    private val transportFactory: NeoPushTransportFactory,
    private val tokenProvider: (deviceId: String) -> String,
    deviceId: String? = null,
    private val appVersion: String? = null,
    private val extraMeta: Map<String, String> = emptyMap(),
) {
    private val prefs = context.getSharedPreferences("neopush_sdk_$appId", Context.MODE_PRIVATE)
    val deviceId: String = deviceId ?: loadOrCreateDeviceId()

    private val executor: ScheduledExecutorService = Executors.newSingleThreadScheduledExecutor()
    private val closed = AtomicBoolean(false)
    private val authenticated = AtomicBoolean(false)
    private val retryAttempt = AtomicLong(0)
    private val seenIds = LinkedHashMap<String, Unit>(256, 0.75f, false)
    private val pendingUpdateCallbacks = ConcurrentHashMap<Long, (Boolean, String?) -> Unit>()

    @Volatile
    private var transport: NeoPushTransport? = null
    @Volatile
    private var heartbeatFuture: ScheduledFuture<*>? = null
    @Volatile
    private var reconnectFuture: ScheduledFuture<*>? = null
    @Volatile
    private var lastInboxSeq: Long = 0

    /** Invoked on each deduplicated incoming push JSON payload (includes msg_id, task_id, source, title, body, etc.). */
    var onMessage: ((JSONObject) -> Unit)? = null
    var onRevoke: ((msgId: String, reason: String) -> Unit)? = null
    var onStatusChange: ((Boolean) -> Unit)? = null

    private fun loadOrCreateDeviceId(): String {
        val existing = prefs.getString("device_id", null)
        if (!existing.isNullOrBlank()) return existing
        val created = "android-${UUID.randomUUID()}"
        prefs.edit().putString("device_id", created).apply()
        return created
    }

    fun connect() {
        closed.set(false)
        authenticated.set(false)
        reconnectFuture?.cancel(false)

        executor.execute {
            val token = tokenProvider(deviceId)
            if (closed.get()) return@execute
            val env = NeoPushEnvironment.collect(context, appVersion, extraMeta)

            val ws = transportFactory.open(
                wsUrl = wsUrl,
                onOpen = {
                    retryAttempt.set(0)
                    val payload = JSONObject().apply {
                        put("app_id", appId)
                        put("token", token)
                        put("device_id", deviceId)
                        put("platform", "android")
                        put("last_inbox_seq", lastInboxSeq)
                        put("locale", env.locale)
                        put("timezone", env.timezone)
                        put("app_version", env.appVersion)
                        put("os_name", env.osName)
                        put("os_version", env.osVersion)
                        put("device_model", env.deviceModel)
                        put("sdk_version", env.sdkVersion)
                        put("user_agent", env.userAgent)
                        if (env.envMeta.isNotEmpty()) {
                            put("env_meta", JSONObject(env.envMeta))
                        }
                        val cachedVendor = prefs.getString("push_vendor", null)
                        val cachedToken = prefs.getString("push_token", null)
                        if (!cachedVendor.isNullOrBlank() && !cachedToken.isNullOrBlank()) {
                            put("vendor", cachedVendor)
                            put("push_token", cachedToken)
                        }
                    }
                    transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_AUTH_REQ, payload.toString()))
                },
                onBinary = { bytes -> handleFrame(bytes) },
                onClosed = { handleClosed() },
            )
            transport = ws
        }
    }

    /**
     * Cache and automatically register an offline push token (fcm | hms | xiaomi) over the validated WS session.
     */
    fun registerPushToken(
        vendor: String,
        pushToken: String,
        onResult: ((Boolean, String?) -> Unit)? = null,
    ) {
        prefs.edit().putString("push_vendor", vendor).putString("push_token", pushToken).apply()
        if (!authenticated.get()) {
            onResult?.invoke(true, null)
            return
        }
        updateDevice(
            JSONObject().apply {
                put("vendor", vendor)
                put("push_token", pushToken)
            },
            onResult,
        )
    }

    fun clearPushToken(onResult: ((Boolean, String?) -> Unit)? = null) {
        prefs.edit().remove("push_vendor").remove("push_token").apply()
        if (!authenticated.get()) {
            onResult?.invoke(true, null)
            return
        }
        updateDevice(JSONObject().put("clear_push_token", true), onResult)
    }

    fun updateDevice(patch: JSONObject, onResult: ((Boolean, String?) -> Unit)? = null) {
        val (seq, frame) = NeoPushProtocol.encodeWithSeq(NeoPushProtocol.CMD_DEVICE_UPDATE_REQ, patch.toString())
        if (onResult != null) pendingUpdateCallbacks[seq] = onResult
        val sent = transport?.sendBinary(frame) ?: false
        if (!sent) {
            pendingUpdateCallbacks.remove(seq)?.invoke(false, "socket not open")
        }
    }

    fun subscribe(topics: List<String>) {
        val body = JSONObject().put("action", "subscribe").put("topics", JSONArray(topics))
        transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_SUB_REQ, body.toString()))
    }

    fun unsubscribe(topics: List<String>) {
        val body = JSONObject().put("action", "unsubscribe").put("topics", JSONArray(topics))
        transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_SUB_REQ, body.toString()))
    }

    fun reportReceipt(msgId: String, taskId: String, eventType: String) {
        val body = JSONObject()
            .put("msg_id", msgId)
            .put("task_id", taskId)
            .put("event_type", eventType)
            .put("timestamp_ms", System.currentTimeMillis())
        transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_RECEIPT, body.toString()))
    }

    fun disconnect() {
        closed.set(true)
        authenticated.set(false)
        heartbeatFuture?.cancel(false)
        reconnectFuture?.cancel(false)
        failPending("client disconnected")
        transport?.close(1000, "client_disconnect")
        transport = null
        executor.shutdownNow()
    }

    private fun handleClosed(explicitDelayMs: Long? = null) {
        authenticated.set(false)
        heartbeatFuture?.cancel(false)
        failPending("connection closed")
        onStatusChange?.invoke(false)
        if (closed.get()) return

        val delayMs = explicitDelayMs ?: run {
            val attempt = retryAttempt.getAndIncrement().coerceAtMost(5)
            val cap = min(30_000L, 1_000L shl attempt.toInt())
            Random.nextLong(1_000L, cap + 1L)
        }
        reconnectFuture = executor.schedule({ if (!closed.get()) connect() }, delayMs, TimeUnit.MILLISECONDS)
    }

    private fun handleFrame(raw: ByteArray) {
        val frame = NeoPushProtocol.decode(raw) ?: return
        val json = if (frame.body.isNotEmpty()) {
            runCatching { JSONObject(frame.body.toString(Charsets.UTF_8)) }.getOrNull()
        } else {
            null
        }
        when (frame.cmd) {
            NeoPushProtocol.CMD_AUTH_RESP -> {
                if (json?.optBoolean("ok") == true) {
                    authenticated.set(true)
                    onStatusChange?.invoke(true)
                    val hbSec = json.optLong("heartbeat_sec", 30L).coerceAtLeast(5L)
                    heartbeatFuture?.cancel(false)
                    heartbeatFuture = executor.scheduleAtFixedRate(
                        { transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_PING)) },
                        hbSec,
                        hbSec,
                        TimeUnit.SECONDS,
                    )
                    val latest = json.optLong("latest_inbox_seq", 0L)
                    if (latest > lastInboxSeq) {
                        val req = JSONObject().put("last_inbox_seq", lastInboxSeq).put("limit", 50)
                        transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_SYNC_REQ, req.toString()))
                    }
                }
            }
            NeoPushProtocol.CMD_DEVICE_UPDATE_RESP -> {
                val cb = pendingUpdateCallbacks.remove(frame.seqId) ?: return
                cb(json?.optBoolean("ok") == true, json?.optString("error")?.takeIf { it.isNotEmpty() })
            }
            NeoPushProtocol.CMD_PUSH -> if (json != null) deliverOnce(json)
            NeoPushProtocol.CMD_SYNC_RESP -> {
                val msgs = json?.optJSONArray("messages") ?: return
                for (i in 0 until msgs.length()) {
                    msgs.optJSONObject(i)?.let { deliverOnce(it) }
                }
                if (json.optBoolean("has_more")) {
                    val req = JSONObject().put("last_inbox_seq", lastInboxSeq).put("limit", 50)
                    transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_SYNC_REQ, req.toString()))
                }
            }
            NeoPushProtocol.CMD_REVOKE -> {
                val msgId = json?.optString("msg_id").orEmpty()
                if (msgId.isNotEmpty()) onRevoke?.invoke(msgId, json?.optString("reason").orEmpty())
            }
            NeoPushProtocol.CMD_RECONNECT -> {
                val delayMs = json?.optLong("delay_ms", 1_000L) ?: 1_000L
                transport?.close(1000, "server_reconnect")
                handleClosed(delayMs)
            }
            NeoPushProtocol.CMD_KICK -> disconnect()
        }
    }

    private fun deliverOnce(msg: JSONObject) {
        val msgId = msg.optString("msg_id")
        val seq = msg.optLong("inbox_seq", 0L)
        if (seq > lastInboxSeq) lastInboxSeq = seq
        val ack = JSONObject()
            .put("msg_ids", JSONArray().put(msgId))
            .put("max_inbox_seq", lastInboxSeq)
        transport?.sendBinary(NeoPushProtocol.encode(NeoPushProtocol.CMD_PUSH_ACK, ack.toString()))
        synchronized(seenIds) {
            if (seenIds.containsKey(msgId)) return
            seenIds[msgId] = Unit
            if (seenIds.size > 4096) {
                val it = seenIds.entries.iterator()
                if (it.hasNext()) {
                    it.next()
                    it.remove()
                }
            }
        }
        onMessage?.invoke(msg)
    }

    private fun failPending(reason: String) {
        val it = pendingUpdateCallbacks.entries.iterator()
        while (it.hasNext()) {
            val entry = it.next()
            entry.value(false, reason)
            it.remove()
        }
    }
}
