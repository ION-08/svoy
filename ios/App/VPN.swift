import Foundation
import NetworkExtension
import UIKit
import Svoycore

struct ServerInfo: Codable, Identifiable, Hashable {
    var name: String
    var ip: String
    var country: String
    var city: String?
    var lat: Double?
    var lon: Double?
    var id: String { name }
}

struct CoreInfo: Codable {
    var device_id: Int?
    var mode: String?
    var server: String?
    var config_version: Int?
    var servers: [ServerInfo]?
    var error: String?
}

struct GeoIP: Equatable {
    var ip: String
    var country: String
    var city: String
    var flag: String
}

struct TunnelStatus: Codable {
    var state: String?
    var server: String?
    var since: String?
    var carriers: Int?
    var rtt_ms: Int?
    var bytes_up: UInt64?
    var bytes_down: UInt64?
    var error: String?
    var server_errors: [String: String]?
}

@MainActor
final class VPN: ObservableObject {
    static let group = "group.info.codix.svoy"
    private let defaults = UserDefaults.standard

    @Published var stateJSON: String?
    @Published var info = CoreInfo()
    @Published var status: NEVPNStatus = .invalid
    @Published var tunnel = TunnelStatus()
    @Published var pings: [String: Int] = [:]
    @Published var autoConnect = true
    @Published var lastError: String?
    @Published var speedDown: Double = 0
    @Published var speedUp: Double = 0
    @Published var realIP: GeoIP?      // without the tunnel
    @Published var exitIP: GeoIP?      // through the tunnel
    private var lastStatus: NEVPNStatus = .invalid

    private var manager: NETunnelProviderManager?
    private var timer: Timer?
    private var lastBytes: (Date, UInt64, UInt64)?

    var activated: Bool { stateJSON != nil }
    var servers: [ServerInfo] { info.servers ?? [] }
    var mode: String { info.mode ?? "smart" }

    init() {
        stateJSON = defaults.string(forKey: "state")
        autoConnect = defaults.object(forKey: "auto") as? Bool ?? true
        reloadInfo()
        Task { await loadManager() }
        NotificationCenter.default.addObserver(forName: .NEVPNStatusDidChange, object: nil, queue: .main) { [weak self] _ in
            Task { @MainActor in
                guard let self = self else { return }
                self.status = self.manager?.connection.status ?? .invalid
                self.statusChanged()
            }
        }
        timer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
            Task { @MainActor in self?.poll() }
        }
        Task { await refreshConfig(); await ping(); await updateIP() }
    }

    private func statusChanged() {
        guard status != lastStatus else { return }
        lastStatus = status
        if status == .connected || status == .disconnected {
            Task { try? await Task.sleep(nanoseconds: 1_500_000_000); await updateIP() }
        }
        if status == .disconnected { exitIP = nil }
    }

    /// Looks up the public IP the internet currently sees.
    func updateIP() async {
        guard let g = await VPN.lookup() else { return }
        if status == .connected { exitIP = g } else { realIP = g }
    }

    nonisolated static func lookup() async -> GeoIP? {
        let cfg = URLSessionConfiguration.ephemeral
        cfg.timeoutIntervalForRequest = 6
        let session = URLSession(configuration: cfg)
        for u in ["https://ipwho.is/?lang=ru", "https://ipapi.co/json/"] {
            guard let url = URL(string: u),
                  let (d, _) = try? await session.data(from: url),
                  let j = try? JSONSerialization.jsonObject(with: d) as? [String: Any] else { continue }
            let ip = j["ip"] as? String ?? ""
            if ip.isEmpty { continue }
            let cc = (j["country_code"] as? String ?? "").uppercased()
            let country = Places.table[cc]?.2 ?? (j["country"] as? String ?? j["country_name"] as? String ?? cc)
            let city = j["city"] as? String ?? ""
            return GeoIP(ip: ip, country: country, city: city, flag: Places.flag(cc))
        }
        return nil
    }

    private func reloadInfo() {
        guard let s = stateJSON, let d = SvoycoreInfo(s).data(using: .utf8),
              let i = try? JSONDecoder().decode(CoreInfo.self, from: d) else { info = CoreInfo(); return }
        info = i
    }

    private func save(_ s: String) {
        stateJSON = s
        defaults.set(s, forKey: "state")
        reloadInfo()
    }

    // MARK: activation & config

    func activate(code: String) async throws {
        let name = UIDevice.current.name
        let result: String = try await Task.detached {
            var err: NSError?
            let s = SvoycoreActivate(code, name, "ios", &err)
            if let err = err { throw err }
            return s
        }.value
        save(result)
        try await installManager()
        connect()
        await ping()
    }

    func refreshConfig() async {
        guard let s = stateJSON else { return }
        let r: String? = await Task.detached {
            var err: NSError?
            let n = SvoycoreRefresh(s, &err)
            return err == nil ? n : nil
        }.value
        if let r = r, r != s {
            save(r)
            try? await installManager()
        }
    }

    func ping() async {
        guard let s = stateJSON else { return }
        let r = await Task.detached { SvoycorePing(s) }.value
        if let d = r.data(using: .utf8), let p = try? JSONDecoder().decode([String: Int].self, from: d) { pings = p }
    }

    func setMode(_ mode: String, server: String = "") {
        guard let s = stateJSON else { return }
        var err: NSError?
        let n = SvoycoreSetMode(s, mode, server, &err)
        guard err == nil else { return }
        save(n)
        Task {
            try? await installManager()
            if status == .connected || status == .connecting || status == .reasserting {
                manager?.connection.stopVPNTunnel()
                try? await Task.sleep(nanoseconds: 1_200_000_000)
                connect()
            }
        }
    }

    func logout() {
        disconnect()
        defaults.removeObject(forKey: "state")
        stateJSON = nil
        info = CoreInfo()
        Task { try? await manager?.removeFromPreferences(); manager = nil }
    }

    // MARK: VPN profile

    private func loadManager() async {
        let all = (try? await NETunnelProviderManager.loadAllFromPreferences()) ?? []
        manager = all.first
        status = manager?.connection.status ?? .invalid
        if manager != nil, activated { try? await installManager() }
    }

    func installManager() async throws {
        let m = manager ?? NETunnelProviderManager()
        let p = NETunnelProviderProtocol()
        p.providerBundleIdentifier = "info.codix.svoy.tunnel"
        p.serverAddress = "Свой"
        p.providerConfiguration = ["state": stateJSON ?? ""]
        p.includeAllNetworks = true          // nothing bypasses the tunnel
        p.excludeLocalNetworks = true        // printers, AirPlay keep working
        p.disconnectOnSleep = false
        m.protocolConfiguration = p
        m.localizedDescription = "Свой"
        m.isEnabled = true
        let rule = NEOnDemandRuleConnect()
        rule.interfaceTypeMatch = .any
        m.onDemandRules = [rule]
        m.isOnDemandEnabled = autoConnect
        try await m.saveToPreferences()
        try await m.loadFromPreferences()
        manager = m
    }

    func connect() {
        Task {
            do {
                if manager == nil { try await installManager() }
                if !autoConnect { autoConnect = true; defaults.set(true, forKey: "auto"); try await installManager() }
                try manager?.connection.startVPNTunnel()
                lastError = nil
            } catch {
                lastError = error.localizedDescription
            }
        }
    }

    func disconnect() {
        Task {
            autoConnect = false
            defaults.set(false, forKey: "auto")
            if let m = manager {
                m.isOnDemandEnabled = false
                try? await m.saveToPreferences()
                m.connection.stopVPNTunnel()
            }
        }
    }

    // MARK: status

    private func poll() {
        status = manager?.connection.status ?? .invalid
        guard status == .connected || status == .connecting || status == .reasserting,
              let session = manager?.connection as? NETunnelProviderSession else {
            tunnel = TunnelStatus(); speedDown = 0; speedUp = 0; lastBytes = nil
            return
        }
        try? session.sendProviderMessage(Data("status".utf8)) { [weak self] data in
            guard let data = data, let st = try? JSONDecoder().decode(TunnelStatus.self, from: data) else { return }
            Task { @MainActor in
                guard let self = self else { return }
                let now = Date(), dn = st.bytes_down ?? 0, up = st.bytes_up ?? 0
                if let (t, d0, u0) = self.lastBytes {
                    let dt = now.timeIntervalSince(t)
                    if dt > 0.3 {
                        self.speedDown = Double(dn > d0 ? dn - d0 : 0) / dt
                        self.speedUp = Double(up > u0 ? up - u0 : 0) / dt
                    }
                }
                self.lastBytes = (now, dn, up)
                self.tunnel = st
            }
        }
    }
}
