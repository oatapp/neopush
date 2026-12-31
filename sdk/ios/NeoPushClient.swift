import Foundation
#if canImport(UIKit)
import UIKit
#endif

/// Collected iOS / iPadOS / macOS runtime environment telemetry sent automatically during AUTH_REQ.
public struct NeoPushEnvironment: Sendable {
    public let osName: String
    public let osVersion: String
    public let deviceModel: String
    public let appVersion: String
    public let sdkVersion: String
    public let locale: String
    public let timezone: String
    public let userAgent: String
    public let envMeta: [String: String]

    public static let currentSDKVersion = "ios-1.1.0"

    public static func collect(appVersion: String? = nil, extraMeta: [String: String] = [:]) -> NeoPushEnvironment {
        var sysinfo = utsname()
        uname(&sysinfo)
        let model = withUnsafePointer(to: &sysinfo.machine) {
            $0.withMemoryRebound(to: CChar.self, capacity: 1) { String(cString: $0) }
        }

        let proc = ProcessInfo.processInfo.operatingSystemVersion
        let osVer = proc.patchVersion > 0
            ? "\(proc.majorVersion).\(proc.minorVersion).\(proc.patchVersion)"
            : "\(proc.majorVersion).\(proc.minorVersion)"

        var osName = "iOS"
        #if os(iOS)
        #if canImport(UIKit)
        osName = UIDevice.current.userInterfaceIdiom == .pad ? "iPadOS" : "iOS"
        #else
        osName = "iOS"
        #endif
        #elseif os(macOS)
        osName = "macOS"
        #elseif os(tvOS)
        osName = "tvOS"
        #elseif os(watchOS)
        osName = "watchOS"
        #endif

        let bundleVersion = appVersion
            ?? (Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String)
            ?? ""
        let locale = Locale.current.identifier.replacingOccurrences(of: "_", with: "-")
        let timezone = TimeZone.current.identifier
        let ua = "NeoPush-iOS/\(currentSDKVersion) (\(model); \(osName) \(osVer))"

        var meta = extraMeta
        if let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String, !build.isEmpty {
            meta["app_build"] = build
        }
        return NeoPushEnvironment(
            osName: osName,
            osVersion: osVer,
            deviceModel: model,
            appVersion: bundleVersion,
            sdkVersion: currentSDKVersion,
            locale: locale,
            timezone: timezone,
            userAgent: ua,
            envMeta: meta
        )
    }
}

/// NeoPush iOS Swift SDK (v1.1)
/// Self-contained WebSocket 16-byte binary client:
/// - Auto-generates & persists deviceID in UserDefaults.
/// - Auto-collects OS version, hardware model, app version, locale, timezone, and UA.
/// - Handles heartbeat PING, SYNC_REQ catch-up, Full Jitter reconnect, RECONNECT/KICK/REVOKE/SUB.
/// - Syncs APNs device tokens, DND preferences, and metadata over DEVICE_UPDATE_REQ (0x10).
public final class NeoPushClient: NSObject {
    private static let magic: UInt8 = 0x9E
    private static let verExt: UInt8 = 0x10
    private static let codecJSON: UInt8 = 0x01

    private enum Cmd: UInt8 {
        case authReq = 0x01
        case authResp = 0x02
        case ping = 0x03
        case push = 0x05
        case pushAck = 0x06
        case syncReq = 0x07
        case syncResp = 0x08
        case subReq = 0x09
        case subResp = 0x0A
        case reconnect = 0x0B
        case kick = 0x0C
        case revoke = 0x0D
        case receipt = 0x0E
        case deviceUpdateReq = 0x10
        case deviceUpdateResp = 0x11
    }

    public struct Message: Codable {
        public let msg_id: String
        public let task_id: String
        public let inbox_seq: Int64
        public let title: String
        public let body: String
        public let collapse_key: String?
        public let deep_link: String?
        public let image_url: String?
        public let extra: [String: String]?
        public let source: String?
    }

    public struct DeviceUpdateError: Error {
        public let message: String
    }

    public let deviceID: String
    private let wsURL: URL
    private let appID: String
    private let appVersion: String?
    private let extraMeta: [String: String]
    private var tokenProvider: (String) async throws -> String

    private var task: URLSessionWebSocketTask?
    private var heartbeatTask: Task<Void, Never>?
    private var reconnectTask: Task<Void, Never>?
    private var seq: UInt64 = 1
    private var lastInboxSeq: Int64 = 0
    private var retryAttempt = 0
    private var closed = false
    private var authenticated = false
    private var seen = Set<String>()
    private var seenOrder = [String]()
    private var pendingRequests = [UInt64: CheckedContinuation<[String: Any], Error>]()

    private let tokenDefaultsKey: String
    private var cachedAPNsToken: String? {
        didSet { UserDefaults.standard.set(cachedAPNsToken, forKey: tokenDefaultsKey) }
    }

    public var onMessage: ((Message) -> Void)?
    public var onRevoke: ((String, String) -> Void)?
    public var onStatusChange: ((Bool) -> Void)?

    public init(
        wsURL: URL,
        appID: String,
        deviceID: String? = nil,
        appVersion: String? = nil,
        envMeta: [String: String] = [:],
        tokenProvider: @escaping (String) async throws -> String
    ) {
        self.wsURL = wsURL
        self.appID = appID
        self.deviceID = deviceID ?? Self.loadOrCreateDeviceID(appID: appID)
        self.appVersion = appVersion
        self.extraMeta = envMeta
        self.tokenProvider = tokenProvider
        self.tokenDefaultsKey = "dev.neopush.apns_token.\(appID)"
        self.cachedAPNsToken = UserDefaults.standard.string(forKey: self.tokenDefaultsKey)
    }

    /// Convenience initializer matching v1.0 signature.
    public convenience init(
        wsURL: URL,
        appID: String,
        deviceID: String,
        tokenProvider: @escaping () async throws -> String
    ) {
        self.init(wsURL: wsURL, appID: appID, deviceID: deviceID, tokenProvider: { _ in try await tokenProvider() })
    }

    private static func loadOrCreateDeviceID(appID: String) -> String {
        let key = "dev.neopush.device_id.\(appID)"
        if let existing = UserDefaults.standard.string(forKey: key), !existing.isEmpty {
            return existing
        }
        let created = "ios-\(UUID().uuidString.lowercased())"
        UserDefaults.standard.set(created, forKey: key)
        return created
    }

    public func connect() async throws {
        closed = false
        authenticated = false
        reconnectTask?.cancel()
        reconnectTask = nil

        let token = try await tokenProvider(deviceID)
        if closed { return }

        let env = NeoPushEnvironment.collect(appVersion: appVersion, extraMeta: extraMeta)
        let session = URLSession(configuration: .default)
        let ws = session.webSocketTask(with: wsURL)
        self.task = ws
        ws.resume()

        var authPayload: [String: Any] = [
            "app_id": appID,
            "token": token,
            "device_id": deviceID,
            "platform": "ios",
            "last_inbox_seq": lastInboxSeq,
            "locale": env.locale,
            "timezone": env.timezone,
            "app_version": env.appVersion,
            "os_name": env.osName,
            "os_version": env.osVersion,
            "device_model": env.deviceModel,
            "sdk_version": env.sdkVersion,
            "user_agent": env.userAgent
        ]
        if !env.envMeta.isEmpty {
            authPayload["env_meta"] = env.envMeta
        }
        if let apnsToken = cachedAPNsToken, !apnsToken.isEmpty {
            authPayload["vendor"] = "apns"
            authPayload["push_token"] = apnsToken
        }
        try await sendFrame(cmd: .authReq, jsonObject: authPayload)
        receiveLoop(for: ws)
    }

    /// Cache the APNs device token from `application(_:didRegisterForRemoteNotificationsWithDeviceToken:)`
    /// and sync it immediately over the authenticated WebSocket session if connected.
    public func registerAPNsDeviceToken(_ tokenData: Data) async throws {
        let hex = tokenData.map { String(format: "%02x", $0) }.joined()
        self.cachedAPNsToken = hex
        guard authenticated else { return }
        try await updateDevice([
            "vendor": "apns",
            "push_token": hex
        ])
    }

    /// Clear the offline APNs push token over the authenticated session.
    public func clearPushToken() async throws {
        self.cachedAPNsToken = nil
        guard authenticated else { return }
        try await updateDevice(["clear_push_token": true])
    }

    /// Update device metadata, push channel, or DND preferences over CMD_DEVICE_UPDATE_REQ (0x10).
    public func updateDevice(_ fields: [String: Any]) async throws {
        let resp = try await sendRequest(cmd: .deviceUpdateReq, jsonObject: fields)
        if let ok = resp["ok"] as? Bool, ok { return }
        throw DeviceUpdateError(message: (resp["error"] as? String) ?? "device update failed")
    }

    public func subscribe(topics: [String]) async throws {
        try await sendFrame(cmd: .subReq, jsonObject: ["action": "subscribe", "topics": topics])
    }

    public func unsubscribe(topics: [String]) async throws {
        try await sendFrame(cmd: .subReq, jsonObject: ["action": "unsubscribe", "topics": topics])
    }

    public func sendReceipt(msgID: String, taskID: String, eventType: String) async throws {
        try await sendFrame(cmd: .receipt, jsonObject: [
            "msg_id": msgID,
            "task_id": taskID,
            "event_type": eventType,
            "timestamp_ms": Int64(Date().timeIntervalSince1970 * 1000)
        ])
    }

    public func disconnect() {
        closed = true
        authenticated = false
        heartbeatTask?.cancel()
        heartbeatTask = nil
        reconnectTask?.cancel()
        reconnectTask = nil
        failPendingRequests(DeviceUpdateError(message: "client disconnected"))
        task?.cancel(with: .normalClosure, reason: nil)
        task = nil
    }

    private func receiveLoop(for ws: URLSessionWebSocketTask) {
        ws.receive { [weak self] result in
            guard let self, self.task === ws else { return }
            switch result {
            case .success(.data(let data)):
                self.handleFrame(data)
                self.receiveLoop(for: ws)
            case .success:
                self.receiveLoop(for: ws)
            case .failure:
                self.handleDisconnect(for: ws)
            }
        }
    }

    private func handleDisconnect(for ws: URLSessionWebSocketTask, delaySeconds: Double? = nil) {
        guard self.task === ws else { return }
        self.task = nil
        self.authenticated = false
        heartbeatTask?.cancel()
        heartbeatTask = nil
        failPendingRequests(DeviceUpdateError(message: "connection closed"))
        onStatusChange?(false)
        guard !closed else { return }

        let delay: Double
        if let explicit = delaySeconds {
            delay = max(0.2, explicit)
        } else {
            let cap = min(30.0, pow(2.0, Double(retryAttempt)))
            retryAttempt += 1
            delay = max(1.0, Double.random(in: 0...cap))
        }
        reconnectTask = Task { [weak self] in
            try? await Task.sleep(nanoseconds: UInt64(delay * 1_000_000_000))
            guard let self, !self.closed else { return }
            try? await self.connect()
        }
    }

    private func handleFrame(_ data: Data) {
        guard data.count >= 16, data[0] == Self.magic else { return }
        let extLen = Int(data[1] & 0x0F) * 4
        let cmdByte = data[3]
        let bodyLen = Int(data.subdata(in: 4..<8).withUnsafeBytes { $0.load(as: UInt32.self).bigEndian })
        let seqID = data.subdata(in: 8..<16).withUnsafeBytes { $0.load(as: UInt64.self).bigEndian }
        guard data.count >= 16 + extLen + bodyLen else { return }
        let body = data.subdata(in: (16 + extLen)..<(16 + extLen + bodyLen))
        let json = (try? JSONSerialization.jsonObject(with: body)) as? [String: Any]

        switch Cmd(rawValue: cmdByte) {
        case .authResp:
            if (json?["ok"] as? Bool) == true {
                retryAttempt = 0
                authenticated = true
                onStatusChange?(true)
                let hbSec = (json?["heartbeat_sec"] as? Int) ?? 30
                startHeartbeat(intervalSeconds: max(5, hbSec))
                let latest = (json?["latest_inbox_seq"] as? NSNumber)?.int64Value ?? 0
                if latest > lastInboxSeq {
                    Task { try? await self.sendFrame(cmd: .syncReq, jsonObject: ["last_inbox_seq": self.lastInboxSeq, "limit": 50]) }
                }
            }
        case .deviceUpdateResp:
            if let cont = pendingRequests.removeValue(forKey: seqID) {
                cont.resume(returning: json ?? ["ok": false, "error": "empty response"])
            }
        case .push:
            if let msg = try? JSONDecoder().decode(Message.self, from: body) {
                deliverOnce(msg)
            }
        case .syncResp:
            if let rawMsgs = json?["messages"] as? [[String: Any]] {
                for item in rawMsgs {
                    if let d = try? JSONSerialization.data(withJSONObject: item),
                       let msg = try? JSONDecoder().decode(Message.self, from: d) {
                        deliverOnce(msg)
                    }
                }
                if (json?["has_more"] as? Bool) == true {
                    Task { try? await self.sendFrame(cmd: .syncReq, jsonObject: ["last_inbox_seq": self.lastInboxSeq, "limit": 50]) }
                }
            }
        case .revoke:
            if let msgID = json?["msg_id"] as? String {
                onRevoke?(msgID, (json?["reason"] as? String) ?? "")
            }
        case .reconnect:
            if let ws = task {
                let delayMS = (json?["delay_ms"] as? Double) ?? 1000
                ws.cancel(with: .normalClosure, reason: nil)
                handleDisconnect(for: ws, delaySeconds: delayMS / 1000.0)
            }
        case .kick:
            disconnect()
        default:
            break
        }
    }

    private func deliverOnce(_ msg: Message) {
        if msg.inbox_seq > lastInboxSeq { lastInboxSeq = msg.inbox_seq }
        Task { try? await sendFrame(cmd: .pushAck, jsonObject: ["msg_ids": [msg.msg_id], "max_inbox_seq": lastInboxSeq]) }
        if seen.insert(msg.msg_id).inserted {
            seenOrder.append(msg.msg_id)
            if seenOrder.count > 4096, let oldest = seenOrder.first {
                seenOrder.removeFirst()
                seen.remove(oldest)
            }
            onMessage?(msg)
        }
    }

    private func startHeartbeat(intervalSeconds: Int) {
        heartbeatTask?.cancel()
        heartbeatTask = Task { [weak self] in
            while let self, !Task.isCancelled, self.authenticated {
                try? await Task.sleep(nanoseconds: UInt64(intervalSeconds) * 1_000_000_000)
                if Task.isCancelled || !self.authenticated { break }
                try? await self.sendFrame(cmd: .ping, jsonObject: nil)
            }
        }
    }

    private func failPendingRequests(_ error: Error) {
        for (_, cont) in pendingRequests {
            cont.resume(throwing: error)
        }
        pendingRequests.removeAll()
    }

    private func sendRequest(cmd: Cmd, jsonObject: [String: Any]) async throws -> [String: Any] {
        let assignedSeq = seq
        return try await withCheckedThrowingContinuation { cont in
            pendingRequests[assignedSeq] = cont
            Task {
                do {
                    try await self.sendFrame(cmd: cmd, jsonObject: jsonObject)
                } catch {
                    if let c = self.pendingRequests.removeValue(forKey: assignedSeq) {
                        c.resume(throwing: error)
                    }
                }
            }
        }
    }

    @discardableResult
    private func sendFrame(cmd: Cmd, jsonObject: Any?) async throws -> UInt64 {
        let body = jsonObject != nil ? try JSONSerialization.data(withJSONObject: jsonObject!) : Data()
        let currentSeq = seq
        seq += 1
        var frame = Data(capacity: 16 + body.count)
        frame.append(Self.magic)
        frame.append(Self.verExt)
        frame.append(Self.codecJSON)
        frame.append(cmd.rawValue)
        var bodyLenBE = UInt32(body.count).bigEndian
        frame.append(Data(bytes: &bodyLenBE, count: 4))
        var seqBE = currentSeq.bigEndian
        frame.append(Data(bytes: &seqBE, count: 8))
        frame.append(body)
        try await task?.send(.data(frame))
        return currentSeq
    }
}
