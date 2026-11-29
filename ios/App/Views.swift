import SwiftUI
import MapKit
import NetworkExtension

extension Color {
    static let bg = Color(red: 0.06, green: 0.075, blue: 0.105)
    static let panel = Color(red: 0.086, green: 0.106, blue: 0.145)
    static let panel2 = Color(red: 0.114, green: 0.137, blue: 0.188)
    static let acc = Color(red: 0.176, green: 0.831, blue: 0.655)
    static let acc2 = Color(red: 0.059, green: 0.624, blue: 0.498)
    static let mute = Color(red: 0.545, green: 0.584, blue: 0.655)
    static let warn = Color(red: 0.96, green: 0.71, blue: 0.33)
    static let bad = Color(red: 0.95, green: 0.4, blue: 0.36)
}

enum Places {
    static let table: [String: (Double, Double, String)] = [
        "KZ": (43.25, 76.9, "Казахстан"), "RU": (55.75, 37.6, "Россия"), "DE": (50.11, 8.68, "Германия"),
        "NL": (52.37, 4.9, "Нидерланды"), "FI": (60.17, 24.94, "Финляндия"), "SE": (59.33, 18.07, "Швеция"),
        "EE": (59.44, 24.75, "Эстония"), "LV": (56.95, 24.1, "Латвия"), "PL": (52.23, 21.0, "Польша"),
        "FR": (48.86, 2.35, "Франция"), "GB": (51.5, -0.12, "Великобритания"), "TR": (41.0, 28.97, "Турция"),
        "AE": (25.2, 55.27, "ОАЭ"), "AM": (40.18, 44.5, "Армения"), "GE": (41.7, 44.8, "Грузия"),
        "UZ": (41.3, 69.24, "Узбекистан"), "KG": (42.87, 74.6, "Киргизия"), "AT": (48.2, 16.37, "Австрия"),
        "CH": (47.37, 8.54, "Швейцария"), "RS": (44.8, 20.46, "Сербия"), "US": (40.7, -74.0, "США"),
    ]
    static func cc(_ s: ServerInfo) -> String { s.country.isEmpty ? "KZ" : s.country }
    static func coord(_ s: ServerInfo) -> CLLocationCoordinate2D {
        if let la = s.lat, let lo = s.lon, la != 0 || lo != 0 { return .init(latitude: la, longitude: lo) }
        let p = table[cc(s)] ?? (43.25, 76.9, "")
        return .init(latitude: p.0, longitude: p.1)
    }
    static func country(_ s: ServerInfo) -> String { table[cc(s)]?.2 ?? cc(s) }
    static func flag(_ cc: String) -> String {
        cc.uppercased().unicodeScalars.compactMap { UnicodeScalar(127397 + $0.value) }.map(String.init).joined()
    }
}

func fmtBytes(_ n: UInt64) -> String {
    var v = Double(n); let u = ["Б", "КБ", "МБ", "ГБ", "ТБ"]; var i = 0
    while v >= 1024 && i < 4 { v /= 1024; i += 1 }
    return i == 0 ? "\(Int(v)) Б" : String(format: v < 10 ? "%.1f %@" : "%.0f %@", v, u[i])
}
func fmtRate(_ n: Double) -> String { n >= 1_048_576 ? String(format: "%.1f МБ/с", n / 1_048_576) : "\(Int(n / 1024)) КБ/с" }
func fmtDur(_ s: TimeInterval) -> String {
    let s = Int(max(0, s)); let d = s / 86400, h = s % 86400 / 3600, m = s % 3600 / 60
    if d > 0 { return "\(d) д \(h) ч" }; if h > 0 { return "\(h) ч \(m) мин" }; if m > 0 { return "\(m) мин" }
    return "\(s) сек"
}

struct RootView: View {
    @EnvironmentObject var vpn: VPN
    var body: some View {
        if vpn.activated { HomeView() } else { ActivationView() }
    }
}

// MARK: - Activation

struct ActivationView: View {
    @EnvironmentObject var vpn: VPN
    @State private var code = ""
    @State private var busy = false
    @State private var error: String?
    var body: some View {
        ZStack {
            Color.bg.ignoresSafeArea()
            VStack(spacing: 14) {
                Spacer()
                HouseLogo().frame(width: 92, height: 92)
                Text("Добро пожаловать").font(.system(size: 28, weight: .bold))
                Text("Введите код приглашения — его даёт тот, кто вас пригласил.")
                    .foregroundColor(.mute).multilineTextAlignment(.center).padding(.horizontal, 30)
                TextField("КОД", text: $code)
                    .textInputAutocapitalization(.characters).autocorrectionDisabled()
                    .font(.system(size: 22, weight: .semibold, design: .monospaced))
                    .multilineTextAlignment(.center)
                    .padding(16).background(Color.panel).cornerRadius(14)
                    .overlay(RoundedRectangle(cornerRadius: 14).stroke(Color.white.opacity(0.08)))
                    .padding(.horizontal, 28).padding(.top, 14)
                Button { go() } label: {
                    Text(busy ? "Проверяем код…" : "Активировать").fontWeight(.semibold)
                        .frame(maxWidth: .infinity).padding(16)
                        .background(LinearGradient(colors: [.acc, .acc2], startPoint: .topLeading, endPoint: .bottomTrailing))
                        .foregroundColor(Color(red: 0.02, green: 0.15, blue: 0.11)).cornerRadius(14)
                }.disabled(busy).padding(.horizontal, 28)
                if let e = error { Text(e).foregroundColor(.bad).font(.footnote).multilineTextAlignment(.center).padding(.horizontal, 28) }
                Spacer(); Spacer()
            }
        }
    }
    func go() {
        busy = true; error = nil
        Task {
            do { try await vpn.activate(code: code) } catch { self.error = error.localizedDescription }
            busy = false
        }
    }
}

struct HouseLogo: View {
    var body: some View {
        ZStack {
            RoundedRectangle(cornerRadius: 24, style: .continuous)
                .fill(LinearGradient(colors: [Color(red: 0.2, green: 0.83, blue: 0.6), Color(red: 0.06, green: 0.46, blue: 0.43)], startPoint: .topLeading, endPoint: .bottomTrailing))
            Image(systemName: "house.fill").font(.system(size: 44, weight: .semibold)).foregroundColor(.white)
        }.shadow(color: .acc.opacity(0.35), radius: 18, y: 8)
    }
}

// MARK: - Home

enum Tab { case vpn, servers, settings }

struct HomeView: View {
    @EnvironmentObject var vpn: VPN
    @State private var tab: Tab = .vpn
    var body: some View {
        ZStack(alignment: .bottom) {
            BackgroundView()
            Group {
                switch tab {
                case .vpn: VPNScreen(openServers: { tab = .servers })
                case .servers: ServersScreen(done: { tab = .vpn })
                case .settings: SettingsScreen()
                }
            }
            .padding(.bottom, 92)
            TabBar(tab: $tab).padding(.horizontal, 18).padding(.bottom, 6)
        }
    }
}

struct BackgroundView: View {
    @EnvironmentObject var vpn: VPN
    var body: some View {
        ZStack {
            LinearGradient(colors: [Color(red: 0.03, green: 0.16, blue: 0.13), Color(red: 0.02, green: 0.09, blue: 0.08), Color(red: 0.015, green: 0.05, blue: 0.05)],
                           startPoint: .top, endPoint: .bottom)
            // faint globe
            Circle().stroke(Color.white.opacity(0.04), lineWidth: 1).frame(width: 520, height: 520).offset(x: 140, y: -120)
            ForEach(0..<6) { i in
                Ellipse().stroke(Color.white.opacity(0.03), lineWidth: 1)
                    .frame(width: CGFloat(520 - i * 80), height: 520).offset(x: 140, y: -120)
            }
            Circle().fill(Color.acc.opacity(vpn.status == .connected ? 0.16 : 0.06)).frame(width: 360, height: 360)
                .blur(radius: 90).offset(y: -170)
        }.ignoresSafeArea()
    }
}

struct TabBar: View {
    @Binding var tab: Tab
    var body: some View {
        HStack(spacing: 0) {
            item(.vpn, "bolt.shield.fill", "VPN")
            item(.servers, "globe.europe.africa.fill", "Серверы")
            item(.settings, "gearshape.fill", "Настройки")
        }
        .padding(8)
        .background(.ultraThinMaterial.opacity(0.9))
        .background(Color(red: 0.05, green: 0.16, blue: 0.14).opacity(0.85))
        .clipShape(Capsule())
        .overlay(Capsule().stroke(Color.acc.opacity(0.18), lineWidth: 1))
        .shadow(color: .black.opacity(0.4), radius: 20, y: 10)
    }
    func item(_ t: Tab, _ icon: String, _ title: String) -> some View {
        Button { withAnimation(.spring(response: 0.35, dampingFraction: 0.85)) { tab = t } } label: {
            VStack(spacing: 4) {
                Image(systemName: icon).font(.system(size: 19, weight: .semibold))
                Text(title).font(.system(size: 11, weight: .medium))
            }
            .foregroundColor(tab == t ? .acc : Color(white: 0.75))
            .frame(maxWidth: .infinity).padding(.vertical, 10)
            .background(tab == t ? Capsule().fill(Color.acc.opacity(0.14)) : nil)
            .overlay(tab == t ? Capsule().stroke(Color.acc.opacity(0.5), lineWidth: 1) : nil)
        }
    }
}

struct VPNScreen: View {
    @EnvironmentObject var vpn: VPN
    var openServers: () -> Void
    @State private var spin = false
    @State private var now = Date()
    let tick = Timer.publish(every: 1, on: .main, in: .common).autoconnect()

    var phase: String {
        switch vpn.status {
        case .connected: return vpn.tunnel.state == "reconnecting" ? "busy" : (vpn.tunnel.state == "error" ? "err" : "on")
        case .connecting, .reasserting, .disconnecting: return "busy"
        default: return "off"
        }
    }
    var current: ServerInfo? {
        let s = vpn.servers
        return s.first { $0.name == vpn.tunnel.server } ?? s.first { $0.name == vpn.info.server } ?? s.first
    }
    var tint: Color { ["on": .acc, "busy": .warn, "err": .bad][phase] ?? Color(white: 0.5) }
    var elapsed: String {
        guard phase == "on", let s = vpn.tunnel.since, let d = ISO8601DateFormatter().date(from: s) else { return "00:00:00" }
        let t = Int(max(0, now.timeIntervalSince(d)))
        return String(format: "%02d:%02d:%02d", t / 3600, t % 3600 / 60, t % 60)
    }

    var body: some View {
        ScrollView(showsIndicators: false) {
            VStack(spacing: 22) {
                Text(elapsed).font(.system(size: 44, weight: .bold, design: .rounded)).monospacedDigit()
                    .foregroundColor(phase == "on" ? .white : Color(white: 0.55)).padding(.top, 18)
                powerButton
                statusLine
                if let e = errorText {
                    Text(e).font(.footnote).foregroundColor(Color(red: 0.95, green: 0.8, blue: 0.8))
                        .padding(12).frame(maxWidth: .infinity, alignment: .leading)
                        .background(Color(red: 0.25, green: 0.08, blue: 0.1).opacity(0.7)).cornerRadius(14)
                }
                serverCard
            }
            .padding(.horizontal, 20).padding(.bottom, 20)
        }
        .onReceive(tick) { now = $0 }
        .onAppear { spin = true }
    }

    var powerButton: some View {
        Button {
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
            if vpn.status == .disconnected || vpn.status == .invalid { vpn.connect() } else { vpn.disconnect() }
        } label: {
            ZStack {
                Circle().fill(RadialGradient(colors: [Color(red: 0.06, green: 0.2, blue: 0.17), Color(red: 0.03, green: 0.11, blue: 0.1)], center: .center, startRadius: 10, endRadius: 130))
                    .frame(width: 236, height: 236)
                Circle().stroke(Color.white.opacity(0.06), lineWidth: 1).frame(width: 236, height: 236)
                Circle().stroke(tint.opacity(phase == "off" ? 0.25 : 1), lineWidth: 5).frame(width: 212, height: 212)
                    .shadow(color: tint.opacity(phase == "on" ? 0.9 : 0), radius: 16)
                if phase == "busy" {
                    Circle().trim(from: 0, to: 0.25).stroke(Color.white, style: StrokeStyle(lineWidth: 5, lineCap: .round))
                        .frame(width: 212, height: 212).rotationEffect(.degrees(spin ? 360 : 0))
                        .animation(.linear(duration: 1).repeatForever(autoreverses: false), value: spin)
                }
                Circle().stroke(Color.white.opacity(0.05), lineWidth: 1).frame(width: 170, height: 170)
                VStack(spacing: 10) {
                    Image(systemName: "house.fill").font(.system(size: 22, weight: .bold)).foregroundColor(tint.opacity(0.9))
                    Image(systemName: "power").font(.system(size: 52, weight: .medium)).foregroundColor(.white)
                    Text(buttonTitle).font(.system(size: 15, weight: .medium)).foregroundColor(Color(white: 0.85))
                }
            }
        }.buttonStyle(.plain)
    }

    var buttonTitle: String {
        switch phase { case "on": return "Отключить"; case "busy": return "Подключение…"; case "err": return "Отключить"; default: return "Подключить" }
    }

    var statusLine: some View {
        HStack(spacing: 6) {
            Image(systemName: phase == "on" ? "lock.fill" : "lock.open.fill")
            Text(["on": "Защищено", "busy": "Устанавливаем защиту…", "err": "Нет связи — интернет заблокирован"][phase] ?? "Не защищено")
                .fontWeight(.semibold)
        }.foregroundColor(tint).font(.subheadline)
    }

    var serverCard: some View {
        VStack(alignment: .leading, spacing: 14) {
            HStack {
                if let c = current {
                    Text(Places.flag(Places.cc(c))).font(.system(size: 30))
                        .frame(width: 42, height: 42).background(Circle().fill(Color.white.opacity(0.06)))
                    VStack(alignment: .leading, spacing: 2) {
                        Text(Places.country(c)).font(.system(size: 19, weight: .bold))
                        HStack(spacing: 8) {
                            Text(c.city?.isEmpty == false ? c.city! : c.name).foregroundColor(Color(white: 0.85))
                            HStack(spacing: 4) { Circle().fill(Color.acc).frame(width: 6, height: 6); Text(vpn.mode == "manual" ? "Выбран" : "Оптимальный") }
                                .font(.caption2.weight(.semibold)).foregroundColor(.acc)
                                .padding(.horizontal, 8).padding(.vertical, 3).background(Capsule().fill(Color.acc.opacity(0.14)))
                        }
                    }
                }
                Spacer()
                Button(action: openServers) {
                    HStack(spacing: 4) { Text("Сменить"); Image(systemName: "chevron.right") }.font(.subheadline).foregroundColor(Color(white: 0.85))
                }
            }
            HStack {
                Image(systemName: "mappin.and.ellipse").foregroundColor(.acc)
                Text("IP: ").foregroundColor(.acc) + Text(phase == "on" ? (current?.ip ?? "—") : "—").foregroundColor(Color(white: 0.85))
                Spacer()
                let ms = phase == "on" ? (vpn.tunnel.rtt_ms ?? 0) : (current.flatMap { vpn.pings[$0.name] } ?? 0)
                if ms > 0 {
                    Text("\(ms) мс").font(.caption).foregroundColor(.mute)
                    SignalBars(level: ms < 80 ? 4 : ms < 150 ? 3 : ms < 300 ? 2 : 1)
                }
            }.font(.subheadline)
            Divider().background(Color.white.opacity(0.08))
            HStack(spacing: 0) {
                feature("eye.slash.fill", "РЕАЛЬНЫЙ IP", phase == "on" ? "Скрыт" : "Виден")
                Divider().frame(height: 46).background(Color.white.opacity(0.08))
                feature("checkmark.shield.fill", "ЗАЩИТА", phase == "on" ? "Да" : "Нет")
                Divider().frame(height: 46).background(Color.white.opacity(0.08))
                feature("lock.fill", "ТРАФИК", phase == "on" ? fmtBytes((vpn.tunnel.bytes_down ?? 0) + (vpn.tunnel.bytes_up ?? 0)) : "—")
            }
        }
        .padding(18)
        .background(RoundedRectangle(cornerRadius: 26, style: .continuous).fill(Color(red: 0.04, green: 0.13, blue: 0.11).opacity(0.85)))
        .overlay(RoundedRectangle(cornerRadius: 26, style: .continuous).stroke(Color.acc.opacity(0.16), lineWidth: 1))
    }

    func feature(_ icon: String, _ k: String, _ v: String) -> some View {
        VStack(spacing: 6) {
            Image(systemName: icon).foregroundColor(.acc)
            Text(k).font(.system(size: 10, weight: .medium)).foregroundColor(.mute)
            Text(v).font(.system(size: 15, weight: .semibold)).lineLimit(1).minimumScaleFactor(0.7)
        }.frame(maxWidth: .infinity)
    }

    var errorText: String? {
        if let e = vpn.lastError { return e }
        guard phase == "err" || phase == "busy", let e = vpn.tunnel.error, !e.isEmpty else { return nil }
        var t = ru(e)
        for (k, v) in vpn.tunnel.server_errors ?? [:] { t += "\n• \(k): \(ru(v))" }
        return t
    }
}

struct SignalBars: View {
    var level: Int
    var body: some View {
        HStack(alignment: .bottom, spacing: 2) {
            ForEach(1...4, id: \.self) { i in
                RoundedRectangle(cornerRadius: 1).fill(i <= level ? Color.acc : Color.white.opacity(0.15))
                    .frame(width: 3, height: CGFloat(4 + i * 3))
            }
        }
    }
}

func ru(_ t: String) -> String {
    let m: [(String, String)] = [("no server is reachable", "Ни один сервер не отвечает. Интернет заблокирован, пока связь не восстановится."),
        ("timeout", "сервер не ответил вовремя"), ("connection refused", "соединение отклонено"), ("connection reset", "соединение сброшено"),
        ("no progress", "передача данных зависла"), ("certificate", "ошибка сертификата"), ("unreachable", "нет доступа к сети")]
    for (k, v) in m where t.lowercased().contains(k) { return v }
    return t
}

// MARK: - Servers

struct ServersScreen: View {
    @EnvironmentObject var vpn: VPN
    var done: () -> Void
    func dismiss() { done() }
    var body: some View {
        NavigationView {
            List {
                Section {
                    Button { vpn.setMode(vpn.mode == "manual" ? "smart" : vpn.mode); dismiss() } label: {
                        HStack(spacing: 12) {
                            Image(systemName: "bolt.fill").foregroundColor(.black).frame(width: 34, height: 24)
                                .background(LinearGradient(colors: [.acc, .acc2], startPoint: .topLeading, endPoint: .bottomTrailing)).cornerRadius(6)
                            VStack(alignment: .leading) {
                                Text("Самый быстрый").foregroundColor(.white)
                                Text(vpn.mode == "auto" ? "Авто выбор сервера" : "Умный выбор сервера").font(.caption).foregroundColor(.mute)
                            }
                            Spacer()
                            if vpn.mode != "manual" { Image(systemName: "checkmark").foregroundColor(.acc) }
                        }
                    }
                }
                Section("Серверы (\(vpn.servers.count))") {
                    ForEach(vpn.servers) { s in
                        Button { vpn.setMode("manual", server: s.name); if vpn.status == .disconnected { vpn.connect() }; dismiss() } label: {
                            HStack(spacing: 12) {
                                Text(Places.flag(Places.cc(s))).font(.system(size: 26))
                                VStack(alignment: .leading) {
                                    Text(s.name).foregroundColor(.white)
                                    Text(Places.country(s) + (s.city.map { " · " + $0 } ?? "")).font(.caption).foregroundColor(.mute)
                                }
                                Spacer()
                                if let p = vpn.pings[s.name] { Text(p < 0 ? "нет связи" : "\(p) мс").font(.caption).foregroundColor(p < 0 ? .bad : .mute) }
                                if vpn.mode == "manual" && vpn.info.server == s.name { Image(systemName: "checkmark").foregroundColor(.acc) }
                            }
                        }
                    }
                }
            }
            .scrollContentBackground(.hidden)
            .navigationTitle("Серверы")
            .refreshable { await vpn.ping() }
            .task { await vpn.ping() }
        }
    }
}

// MARK: - Settings

struct SettingsScreen: View {
    @EnvironmentObject var vpn: VPN
    func dismiss() {}
    @State private var confirmLogout = false
    var body: some View {
        NavigationView {
            Form {
                Section(footer: Text(modeHint)) {
                    Picker("Выбор сервера", selection: Binding(get: { vpn.mode }, set: { vpn.setMode($0, server: vpn.info.server ?? "") })) {
                        Text("Авто").tag("auto"); Text("Умный").tag("smart"); Text("Ручной").tag("manual")
                    }.pickerStyle(.segmented)
                }
                Section(footer: Text("Пока «Свой» включён, весь трафик идёт только через защищённый канал. Если связь пропала, интернет блокируется, пока она не восстановится.")) {
                    HStack { Text("Защита от утечек"); Spacer(); Text("всегда").foregroundColor(.mute) }
                    HStack { Text("Переподключаться сам"); Spacer(); Text(vpn.autoConnect ? "вкл" : "выкл").foregroundColor(.mute) }
                }
                Section {
                    HStack { Text("Устройство"); Spacer(); Text("№\(vpn.info.device_id ?? 0)").foregroundColor(.mute) }
                    HStack { Text("Список серверов"); Spacer(); Text("версия \(vpn.info.config_version ?? 0)").foregroundColor(.mute) }
                    HStack { Text("Версия"); Spacer(); Text(Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? "").foregroundColor(.mute) }
                    Button("Обновить список серверов") { Task { await vpn.refreshConfig() } }
                }
                Section {
                    Button("Выйти из аккаунта", role: .destructive) { confirmLogout = true }
                }
            }
            .scrollContentBackground(.hidden)
            .navigationTitle("Настройки")
            .confirmationDialog("Выйти? Для повторного входа понадобится новый код.", isPresented: $confirmLogout, titleVisibility: .visible) {
                Button("Выйти", role: .destructive) { vpn.logout(); dismiss() }
            }
        }
    }
    var modeHint: String {
        ["auto": "При подключении выбирается самый быстрый сервер, при обрыве — переход на другой.",
         "smart": "Как «Авто», плюс переключение, если текущий сервер стал работать плохо.",
         "manual": "Только выбранный сервер, без переключений."][vpn.mode] ?? ""
    }
}
