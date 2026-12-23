package com.mrtt.client

/** Запрос DNS из пакета IPv4/UDP. [end] — конец вопроса в сообщении. */
internal class DnsQuestion(val packet: ByteArray, val domain: String, val end: Int) {
    val message get() = packet.copyOfRange(DnsPackets.HEADERS, packet.size)
    val fromPort get() = packet.u16(20)
    val fromIp get() = packet.ip(12)
    val toIp get() = packet.ip(16)
}

private fun ByteArray.u8(at: Int) = this[at].toInt() and 0xff
private fun ByteArray.u16(at: Int) = (u8(at) shl 8) or u8(at + 1)
private fun ByteArray.put16(at: Int, value: Int) {
    this[at] = (value shr 8).toByte()
    this[at + 1] = value.toByte()
}
private fun ByteArray.ip(at: Int) = (at until at + 4).joinToString(".") { u8(it).toString() }

/** Разбор и сборка пакетов DNS для работы без ядра; то же для туннеля — go_client/dns_rules.go. */
internal object DnsPackets {
    const val HEADERS = 28
    const val SERVFAIL = 2
    const val NXDOMAIN = 3
    private const val TYPE_OPT = 41

    fun parse(packet: ByteArray): DnsQuestion? {
        if (packet.size < HEADERS + 17 || packet.u8(0) != 0x45 || packet.u8(9) != 17 ||
            packet.u16(6) and 0x3fff != 0 || packet.u16(22) != 53 ||
            packet.u16(2) != packet.size || packet.u16(24) != packet.size - 20) return null
        if (packet.u8(HEADERS + 2) and 0xf8 != 0 || packet.u16(HEADERS + 4) != 1) return null
        val name = StringBuilder()
        var at = HEADERS + 12
        while (true) {
            if (at >= packet.size) return null
            val size = packet.u8(at++)
            if (size == 0) break
            if (size > 63 || at + size > packet.size || name.length + size > 253) return null
            if (name.isNotEmpty()) name.append('.')
            for (i in at until at + size) name.append(packet.u8(i).toChar().lowercaseChar())
            at += size
        }
        if (at + 4 > packet.size) return null
        return DnsQuestion(packet, name.toString(), at + 4 - HEADERS)
    }

    /** Ответ без записей с кодом [code]. */
    fun refusal(question: DnsQuestion, code: Int): ByteArray {
        val reply = question.packet.copyOfRange(HEADERS, HEADERS + question.end)
        reply[2] = (0x80 or (reply.u8(2) and 1)).toByte()
        reply[3] = (0x80 or code).toByte()
        reply.fill(0, 6, 12)
        return reply
    }

    fun isReplyTo(query: ByteArray, reply: ByteArray) =
        reply.size >= 12 && reply[0] == query[0] && reply[1] == query[1] && reply.u8(2) and 0x80 != 0

    /** Пакет с ответом от имени того сервера, которого спросили. */
    fun reply(question: DnsQuestion, message: ByteArray): ByteArray {
        val query = question.packet
        val packet = ByteArray(HEADERS + message.size)
        packet[0] = 0x45
        packet.put16(2, packet.size)
        packet[6] = 0x40
        packet[8] = 64
        packet[9] = 17
        query.copyInto(packet, 12, 16, 20)
        query.copyInto(packet, 16, 12, 16)
        query.copyInto(packet, 20, 22, 24)
        query.copyInto(packet, 22, 20, 22)
        packet.put16(24, 8 + message.size)
        message.copyInto(packet, HEADERS)
        var sum = 0
        for (i in 0 until 20 step 2) sum += packet.u16(i)
        sum = (sum and 0xffff) + (sum ushr 16)
        sum = (sum and 0xffff) + (sum ushr 16)
        packet.put16(10, sum.inv() and 0xffff)
        return packet // Нулевая сумма UDP в IPv4 означает «не считалась».
    }

    /** Кэш DNS в Android общий на все приложения: ответ по правилам для одного нельзя хранить. */
    fun clearTtl(message: ByteArray) {
        if (message.size < 12) return
        fun skipName(start: Int): Int {
            var at = start
            while (at < message.size) {
                val size = message.u8(at)
                if (size == 0) return at + 1
                if (size >= 0xc0) return at + 2
                at += 1 + size
            }
            return message.size + 1
        }
        var at = 12
        repeat(message.u16(4)) {
            at = skipName(at) + 4
            if (at > message.size) return
        }
        repeat(message.u16(6) + message.u16(8) + message.u16(10)) {
            at = skipName(at)
            if (at + 10 > message.size) return
            if (message.u16(at) != TYPE_OPT) message.fill(0, at + 4, at + 8)
            at += 10 + message.u16(at + 8)
        }
    }
}
