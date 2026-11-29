import SwiftUI

@main
struct SvoyApp: App {
    @StateObject private var vpn = VPN()
    var body: some Scene {
        WindowGroup {
            RootView()
                .environmentObject(vpn)
                .preferredColorScheme(.dark)
        }
    }
}
