import Foundation

/// NeoPush iOS Swift SDK (v1)
/// Bridges WebSocket 16-byte binary framing with APNs offline push registration.
public final class NeoPushClient: NSObject {
    private static let magic: UInt8 = 0x9E
    private static let verExt: UInt8 = 0x10
    private static let codecJSON: UInt8 = 0x01

    public struct Message: Codable {
        public let msg_id: String
        public let task_id: String
        public let inbox_seq: Int64
        public let title: String
        public let body: String
        public let deep_link: String?
    }

    private let wsURL: URL
    private let appID: String
    private let deviceID: String
    private var tokenProvider: () async throws -> String
    private var task: URLSessionWebSocketTask?
    private var seq: UInt64 = 1
    private var lastInboxSeq: Int64 = 0
    private var seen = Set<String>()

    public var onMessage: ((Message) -> Void)?

    public init(wsURL: URL, appID: String, deviceID: String, tokenProvider: @escaping () async throws -> String) {
        self.wsURL = wsURL
        self.appID = appID
        self.deviceID = deviceID
        self.tokenProvider = tokenProvider
    }

    public func connect() async throws {
        let token = try await tokenProvider()
        let session = URLSession(configuration: .default)
        let ws = session.webSocketTask(with: wsURL)
        self.task = ws
        ws.resume()

        let authPayload: [String: Any] = [
            "app_id": appID,
            "token": token,
            "device_id": deviceID,
            "platform": "ios",
            "last_inbox_seq": lastInboxSeq
        ]
        try await sendFrame(cmd: 0x01, jsonObject: authPayload)
        receiveLoop()
    }

    public func sendReceipt(msgID: String, taskID: String, eventType: String) async throws {
        try await sendFrame(cmd: 0x0E, jsonObject: [
            "msg_id": msgID,
            "task_id": taskID,
            "event_type": eventType,
            "timestamp_ms": Int64(Date().timeIntervalSince1970 * 1000)
        ])
    }

    public func disconnect() {
        task?.cancel(with: .normalClosure, reason: nil)
        task = nil
    }

    private func receiveLoop() {
        task?.receive { [weak self] result in
            guard let self else { return }
            if case .success(.data(let data)) = result {
                self.handleFrame(data)
                self.receiveLoop()
            }
        }
    }

    private func handleFrame(_ data: Data) {
        guard data.count >= 16, data[0] == Self.magic else { return }
        let extLen = Int(data[1] & 0x0F) * 4
        let cmd = data[3]
        let bodyLen = Int(data.subdata(in: 4..<8).withUnsafeBytes { $0.load(as: UInt32.self).bigEndian })
        guard data.count >= 16 + extLen + bodyLen else { return }
        let body = data.subdata(in: (16 + extLen)..<(16 + extLen + bodyLen))

        if cmd == 0x05, let msg = try? JSONDecoder().decode(Message.self, from: body) {
            if msg.inbox_seq > lastInboxSeq { lastInboxSeq = msg.inbox_seq }
            Task { try? await sendFrame(cmd: 0x06, jsonObject: ["msg_ids": [msg.msg_id], "max_inbox_seq": lastInboxSeq]) }
            if seen.insert(msg.msg_id).inserted {
                onMessage?(msg)
            }
        }
    }

    private func sendFrame(cmd: UInt8, jsonObject: Any?) async throws {
        let body = jsonObject != nil ? try JSONSerialization.data(withJSONObject: jsonObject!) : Data()
        var frame = Data(capacity: 16 + body.count)
        frame.append(Self.magic)
        frame.append(Self.verExt)
        frame.append(Self.codecJSON)
        frame.append(cmd)
        var bodyLenBE = UInt32(body.count).bigEndian
        frame.append(Data(bytes: &bodyLenBE, count: 4))
        var seqBE = seq.bigEndian
        seq += 1
        frame.append(Data(bytes: &seqBE, count: 8))
        frame.append(body)
        try await task?.send(.data(frame))
    }
}
