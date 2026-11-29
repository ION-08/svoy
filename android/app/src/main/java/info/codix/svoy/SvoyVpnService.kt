package info.codix.svoy

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import android.util.Log
import svoycore.Host
import svoycore.Svoycore
import svoycore.Tunnel

class SvoyVpnService : VpnService(), Host {
    companion object {
        const val ACTION_START = "info.codix.svoy.START"
        const val ACTION_STOP = "info.codix.svoy.STOP"
        @Volatile var tunnel: Tunnel? = null
        @Volatile var running = false
        @Volatile var lastError: String? = null

        fun start(ctx: Context) {
            val i = Intent(ctx, SvoyVpnService::class.java).setAction(ACTION_START)
            if (Build.VERSION.SDK_INT >= 26) ctx.startForegroundService(i) else ctx.startService(i)
        }
        fun stop(ctx: Context) {
            ctx.startService(Intent(ctx, SvoyVpnService::class.java).setAction(ACTION_STOP))
        }
    }

    private var pfd: ParcelFileDescriptor? = null
    private var fd: Long = -1

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == ACTION_STOP) {
            shutdown()
            stopSelf()
            return START_NOT_STICKY
        }
        foreground()
        if (tunnel == null) {
            val state = Store(this).state
            if (state == null) { lastError = "Устройство не активировано"; stopSelf(); return START_NOT_STICKY }
            try {
                val t = Svoycore.newTunnel(state, this)
                tunnel = t
                running = true
                lastError = null
                t.start()
            } catch (e: Exception) {
                lastError = e.message
                stopSelf()
            }
        }
        return START_STICKY
    }

    private fun foreground() {
        val nm = getSystemService(NotificationManager::class.java)
        if (Build.VERSION.SDK_INT >= 26) {
            nm.createNotificationChannel(NotificationChannel("svoy", "Свой", NotificationManager.IMPORTANCE_LOW))
        }
        val pi = PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
        val n: Notification = (if (Build.VERSION.SDK_INT >= 26) Notification.Builder(this, "svoy") else Notification.Builder(this))
            .setContentTitle("Свой")
            .setContentText("Защита включена")
            .setSmallIcon(android.R.drawable.ic_lock_lock)
            .setContentIntent(pi)
            .setOngoing(true)
            .build()
        if (Build.VERSION.SDK_INT >= 34) startForeground(1, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
        else startForeground(1, n)
    }

    private fun shutdown() {
        running = false
        tunnel?.stop()
        tunnel = null
        try { pfd?.close() } catch (_: Exception) {}
        pfd = null
        stopForeground(true)
    }

    override fun onRevoke() { shutdown(); stopSelf() }
    override fun onDestroy() { shutdown(); super.onDestroy() }

    // ---- svoycore.Host ----

    override fun configure(ip4: String, ip6: String, mtu: Long, dns: String): String {
        return try {
            val b = Builder()
                .setSession("Свой")
                .setMtu(if (mtu > 0) mtu.toInt() else 1380)
                .addAddress(ip4, 24)
                .addRoute("0.0.0.0", 0)
                .addDnsServer(dns)
                .setBlocking(true)
            if (ip6.isNotEmpty()) {
                b.addAddress(ip6, 64)
                b.addRoute("::", 0) // IPv6 also goes into the tunnel: no leaks
            }
            if (Build.VERSION.SDK_INT >= 29) b.setMetered(false)
            val old = pfd
            val p = b.establish() ?: return "Нет разрешения на VPN"
            pfd = p
            fd = p.detachFd().toLong()
            try { old?.close() } catch (_: Exception) {}
            ""
        } catch (e: Exception) {
            e.message ?: "ошибка настройки VPN"
        }
    }

    override fun tunFD(): Long = fd

    override fun writePacket(p: ByteArray?) {}

    override fun protect(fd: Long): Boolean = protect(fd.toInt())

    override fun event(msg: String?) { Log.i("Svoy", msg ?: "") }
}
