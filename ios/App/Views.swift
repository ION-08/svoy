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

struct Pin: Identifiable { let id = 1; let c: CLLocationCoordinate2D }

struct HomeView: View {
    @EnvironmentObject var vpn: VPN
    @State private var region = MKCoordinateRegion(center: .init(latitude: 46, longitude: 60), span: .init(latitudeDelta: 30, longitudeDelta: 30))
    @State private var showServers = false
    @State private var showSettings = false
    @State private var pulse = false

    var phase: String {
        switch vpn.status {
        case .connected: return vpn.tunnel.state == "reconnecting" ? "busy" : (vpn.tunnel.state == "error" ? "err" : "on")
        case .connecting, .reasserting: return "busy"
        case .disconnecting: return "busy"
        default: return "off"
        }
    }
    var current: ServerInfo? {
        let s = vpn.servers
        return s.first { $0.name == vpn.tunnel.server } ?? s.first { $0.name == vpn.info.server } ?? s.first
    }
    var tint: Color { ["on": .acc, "busy": .warn, "err": .bad][phase] ?? Color(white: 0.45) }

    var body: some View {
        ZStack {
            Color.bg.ignoresSafeArea()
            Map(coordinateRegion: $region, interactionModes: [], annotationItems: current.map { [Pin(c: Places.coord($0))] } ?? []) { p in
                MapAnnotation(coordinate: p.c) {
                    ZStack {
                        Circle().stroke(tint, lineWidth: 2).frame(width: 90, height: 90)
                            .scaleEffect(pulse ? 1.6 : 0.3).opacity(phase == "off" ? 0 : (pulse ? 0 : 0.9))
                        Circle().fill(.white).frame(width: 14, height: 14)
                            .overlay(Circle().stroke(tint, lineWidth: 7)).shadow(color: tint, radius: phase == "on" ? 14 : 0)
                    }
                }
            }
            .ignoresSafeArea()
            .saturation(0.2).brightness(-0.12)
            LinearGradient(colors: [phase == "on" ? Color(red: 0.05, green: 0.23, blue: 0.19).opacity(0.95) : Color.bg.opacity(0.9), .clear, .clear, Color.bg],
                           startPoint: .top, endPoint: .bottom).ignoresSafeArea().allowsHitTesting(false)

            VStack(spacing: 0) {
                header.padding(.top, 8)
                Spacer()
                bottom
            }
        }
        .onAppear { center(); withAnimation(.easeOut(duration: 2.2).repeatForever(autoreverses: false)) { pulse = true } }
        .onChange(of: current?.name) { _ in center() }
        .sheet(isPresented: $showServers) { ServersSheet().environmentObject(vpn) }
        .sheet(isPresented: $showSettings) { SettingsSheet().environmentObject(vpn) }
    }

    func center() {
        guard let c = current else { return }
        let co = Places.coord(c)
        withAnimation(.easeInOut(duration: 1.2)) {
            region = MKCoordinateRegion(center: .init(latitude: co.latitude - 3, longitude: co.longitude), span: .init(latitudeDelta: 22, longitudeDelta: 22))
        }
    }

    var header: some View {
        VStack(spacing: 6) {
            if let c = current {
                HStack(spacing: 10) {
                    Text(Places.flag(Places.cc(c))).font(.system(size: 34))
                    Text(Places.country(c)).font(.system(size: 30, weight: .bold))
                }
                Text([c.name, c.city ?? ""].filter { !$0.isEmpty }.joined(separator: " · ")
                     + (phase == "on" && (vpn.tunnel.rtt_ms ?? 0) > 0 ? " · \(vpn.tunnel.rtt_ms!) мс" : ""))
                    .foregroundColor(Color(white: 0.8)).font(.subheadline)
            }
        }
    }

    var stateText: String {
        switch phase {
        case "on": return "Защищено"
        case "busy": return vpn.status == .connecting ? "Подключение…" : "Восстанавливаем связь…"
        case "err": return "Нет связи"
        default: return "Не защищено"
        }
    }

    var bottom: some View {
        VStack(spacing: 16) {
            Button {
                UIImpactFeedbackGenerator(style: .medium).impactOccurred()
                if vpn.status == .disconnected || vpn.status == .invalid { vpn.connect() } else { vpn.disconnect() }
            } label: {
                ZStack {
                    Circle().fill(phase == "off" ? AnyShapeStyle(LinearGradient(colors: [.acc, .acc2], startPoint: .topLeading, endPoint: .bottomTrailing)) : AnyShapeStyle(Color.panel2))
                        .frame(width: 96, height: 96)
                        .shadow(color: (phase == "off" ? Color.acc2 : tint).opacity(0.5), radius: 20, y: 6)
                    Image(systemName: "power").font(.system(size: 36, weight: .bold))
                        .foregroundColor(phase == "off" ? Color(red: 0.02, green: 0.15, blue: 0.11) : tint)
                }
            }
            HStack(spacing: 6) {
                Image(systemName: phase == "on" ? "lock.fill" : "lock.open.fill")
                Text(stateText).fontWeight(.semibold)
                if phase == "on", let s = vpn.tunnel.since, let d = ISO8601DateFormatter().date(from: s) {
                    Text("· " + fmtDur(Date().timeIntervalSince(d))).foregroundColor(.mute)
                }
            }.foregroundColor(tint)

            if let e = errorText {
                Text(e).font(.footnote).foregroundColor(Color(red: 0.9, green: 0.77, blue: 0.78))
                    .padding(12).frame(maxWidth: .infinity, alignment: .leading)
                    .background(Color(red: 0.16, green: 0.1, blue: 0.12)).cornerRadius(12)
            }

            VStack(spacing: 12) {
                HStack {
                    stat("IP выхода", phase == "on" ? (current?.ip ?? "—") : "—")
                    stat("Отклик", phase == "on" && (vpn.tunnel.rtt_ms ?? 0) > 0 ? "\(vpn.tunnel.rtt_ms!) мс" : "—")
                }
                HStack {
                    stat("↓ Скорость", phase == "on" ? fmtRate(vpn.speedDown) : "—")
                    stat("Всего", vpn.status == .connected ? fmtBytes((vpn.tunnel.bytes_down ?? 0) + (vpn.tunnel.bytes_up ?? 0)) : "—")
                }
            }
            .padding(16).background(Color.panel.opacity(0.92)).cornerRadius(18)

            HStack(spacing: 12) {
                pill("globe", "Серверы") { showServers = true; Task { await vpn.ping() } }
                pill("gearshape.fill", "Настройки") { showSettings = true }
            }
        }
        .padding(.horizontal, 18).padding(.bottom, 10)
    }

    var errorText: String? {
        if let e = vpn.lastError { return e }
        guard phase == "err" || phase == "busy", let e = vpn.tunnel.error, !e.isEmpty else { return nil }
        var t = ru(e)
        for (k, v) in vpn.tunnel.server_errors ?? [:] { t += "\n• \(k): \(ru(v))" }
        return t
    }

    func stat(_ k: String, _ v: String) -> some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(k).font(.caption).foregroundColor(.mute)
            Text(v).font(.system(.body, design: .rounded).weight(.semibold)).monospacedDigit()
        }.frame(maxWidth: .infinity, alignment: .leading)
    }

    func pill(_ icon: String, _ title: String, action: @escaping () -> Void) -> some View {
        Button(action: action) {
            HStack { Image(systemName: icon); Text(title).fontWeight(.semibold) }
                .frame(maxWidth: .infinity).padding(14).background(Color.panel).cornerRadius(14)
                .foregroundColor(.white)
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

struct ServersSheet: View {
    @EnvironmentObject var vpn: VPN
    @Environment(\.dismiss) var dismiss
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
            .navigationTitle("Серверы").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Готово") { dismiss() } } }
        }
    }
}

// MARK: - Settings

struct SettingsSheet: View {
    @EnvironmentObject var vpn: VPN
    @Environment(\.dismiss) var dismiss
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
            .navigationTitle("Настройки").navigationBarTitleDisplayMode(.inline)
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Готово") { dismiss() } } }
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
