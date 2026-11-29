import NetworkExtension
import Svoycore
import os.log

final class PacketTunnelProvider: NEPacketTunnelProvider, SvoycoreHostProtocol {
    private var tunnel: SvoycoreTunnel?
    private var startCompletion: ((Error?) -> Void)?
    private var reading = false
    private let lock = NSLock()
    private let log = OSLog(subsystem: "info.codix.svoy", category: "tunnel")

    override func startTunnel(options: [String: NSObject]?, completionHandler: @escaping (Error?) -> Void) {
        let proto = protocolConfiguration as? NETunnelProviderProtocol
        guard let state = proto?.providerConfiguration?["state"] as? String
                ?? UserDefaults(suiteName: "group.info.codix.svoy")?.string(forKey: "state") else {
            completionHandler(NSError(domain: "Svoy", code: 1, userInfo: [NSLocalizedDescriptionKey: "Устройство не активировано"]))
            return
        }
        var err: NSError?
        guard let t = SvoycoreNewTunnel(state, self, &err) else {
            completionHandler(err ?? NSError(domain: "Svoy", code: 2))
            return
        }
        tunnel = t
        lock.lock(); startCompletion = completionHandler; lock.unlock()
        t.start()
        // If no server answers, tell iOS instead of hanging in "connecting" forever.
        DispatchQueue.global().asyncAfter(deadline: .now() + 40) { [weak self] in
            self?.finishStart(NSError(domain: "Svoy", code: 3, userInfo: [NSLocalizedDescriptionKey: "Ни один сервер не отвечает"]))
        }
    }

    private func finishStart(_ error: Error?) {
        lock.lock(); let c = startCompletion; startCompletion = nil; lock.unlock()
        c?(error)
    }

    override func stopTunnel(with reason: NEProviderStopReason, completionHandler: @escaping () -> Void) {
        tunnel?.stop()
        completionHandler()
    }

    override func handleAppMessage(_ messageData: Data, completionHandler: ((Data?) -> Void)?) {
        completionHandler?((tunnel?.status() ?? "{}").data(using: .utf8))
    }

    // MARK: SvoycoreHost

    func configure(_ ip4: String?, ip6: String?, mtu: Int, dns: String?) -> String {
        let s = NEPacketTunnelNetworkSettings(tunnelRemoteAddress: "10.77.0.1")
        let v4 = NEIPv4Settings(addresses: [ip4 ?? "10.77.0.2"], subnetMasks: ["255.255.255.0"])
        v4.includedRoutes = [NEIPv4Route.default()]
        s.ipv4Settings = v4
        if let ip6 = ip6, !ip6.isEmpty {
            let v6 = NEIPv6Settings(addresses: [ip6], networkPrefixLengths: [64])
            v6.includedRoutes = [NEIPv6Route.default()]
            s.ipv6Settings = v6
        }
        let d = NEDNSSettings(servers: [dns ?? "10.77.0.1"])
        d.matchDomains = [""]
        s.dnsSettings = d
        s.mtu = NSNumber(value: mtu > 0 ? mtu : 1380)
        let sem = DispatchSemaphore(value: 0)
        var text = ""
        setTunnelNetworkSettings(s) { e in
            text = e?.localizedDescription ?? ""
            sem.signal()
        }
        sem.wait()
        if text.isEmpty {
            startReading()
            finishStart(nil)
        }
        return text
    }

    func tunFD() -> Int { -1 }

    func writePacket(_ p: Data?) {
        guard let p = p, let first = p.first else { return }
        let proto = (first >> 4) == 6 ? AF_INET6 : AF_INET
        packetFlow.writePackets([p], withProtocols: [NSNumber(value: proto)])
    }

    func protect(_ fd: Int) -> Bool { true }

    func event(_ msg: String?) {
        os_log("%{public}@", log: log, type: .info, msg ?? "")
    }

    private func startReading() {
        lock.lock()
        if reading { lock.unlock(); return }
        reading = true
        lock.unlock()
        readLoop()
    }

    private func readLoop() {
        packetFlow.readPackets { [weak self] packets, _ in
            guard let self = self, let t = self.tunnel else { return }
            for p in packets { t.inputPacket(p) }
            self.readLoop()
        }
    }
}
