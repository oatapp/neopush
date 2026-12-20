package dev.neopush.sdk

import java.nio.ByteBuffer
import java.nio.ByteOrder
import java.util.concurrent.atomic.AtomicLong

/**
 * NeoPush Android Kotlin SDK (v1)
 * Implements 16-byte NeoPush binary framing (JSON codec) for WebSocket long connections
 * alongside FCM / HMS / MiPush offline token registration.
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
    const val CMD_REVOKE: Byte = 0x0D
    const val CMD_RECEIPT: Byte = 0x0E

    private val seqGen = AtomicLong(1)

    data class Frame(val cmd: Byte, val seqId: Long, val body: ByteArray)

    fun encode(cmd: Byte, bodyJson: String = ""): ByteArray {
        val body = bodyJson.toByteArray(Charsets.UTF_8)
        val buf = ByteBuffer.allocate(16 + body.size).order(ByteOrder.BIG_ENDIAN)
        buf.put(MAGIC)
        buf.put(VER_EXT)
        buf.put(CODEC_JSON)
        buf.put(cmd)
        buf.putInt(body.size)
        buf.putLong(seqGen.getAndIncrement())
        buf.put(body)
        return buf.array()
    }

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
