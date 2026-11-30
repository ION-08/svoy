package info.codix.svoy

import android.app.Activity
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.*
import androidx.compose.animation.animateContentSize
import androidx.compose.foundation.*
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.draw.scale
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardCapitalization
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.lifecycleScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject
import svoycore.Svoycore
import java.time.Instant

val Acc = Color(0xFF4F8CFF)
val Acc2 = Color(0xFF5B5BF5)
val Ok = Color(0xFF33D48C)
val Mute = Color(0xFF8B95A7)
val Warn = Color(0xFFF5B453)
val Bad = Color(0xFFF2665B)
val Card = Color(0xFF1A1F2B)

data class Srv(val name: String, val ip: String, val country: String, val city: String)

object Places {
    val names = mapOf("KZ" to "Казахстан", "RU" to "Россия", "DE" to "Германия", "NL" to "Нидерланды", "FI" to "Финляндия",
        "TR" to "Турция", "AE" to "ОАЭ", "AM" to "Армения", "GE" to "Грузия", "UZ" to "Узбекистан", "KG" to "Киргизия",
        "PL" to "Польша", "FR" to "Франция", "GB" to "Великобритания", "SE" to "Швеция", "EE" to "Эстония", "US" to "США")
    fun cc(s: Srv) = s.country.ifEmpty { "KZ" }
    fun country(s: Srv) = names[cc(s)] ?: cc(s)
    fun flag(cc: String) = cc.uppercase().map { String(Character.toChars(0x1F1E6 + (it - 'A'))) }.joinToString("")
}

class MainActivity : ComponentActivity() {
    private lateinit var store: Store
    private var stateJson by mutableStateOf<String?>(null)
    private var info by mutableStateOf(JSONObject())
    private var status by mutableStateOf(JSONObject())
    private var pings by mutableStateOf(mapOf<String, Int>())
    private var running by mutableStateOf(false)
    private var speedDown by mutableStateOf(0.0)
    private var lastBytes: Triple<Long, Long, Long>? = null
    private var pendingStart = false
    data class Geo(val ip: String, val country: String, val city: String, val flag: String)
    private var realIP by mutableStateOf<Geo?>(null)
    private var exitIP by mutableStateOf<Geo?>(null)
    private var lastPhase = ""

    private suspend fun lookupIP(): Geo? = withContext(Dispatchers.IO) {
        for (u in listOf("https://ipwho.is/?lang=ru", "https://ipapi.co/json/")) {
            try {
                val c = java.net.URL(u).openConnection() as java.net.HttpURLConnection
                c.connectTimeout = 6000; c.readTimeout = 6000
                val j = JSONObject(c.inputStream.bufferedReader().readText())
                val ip = j.optString("ip"); if (ip.isEmpty()) continue
                val cc = j.optString("country_code").uppercase()
                val country = Places.names[cc] ?: j.optString("country", j.optString("country_name", cc))
                return@withContext Geo(ip, country, j.optString("city"), if (cc.length == 2) Places.flag(cc) else "")
            } catch (_: Exception) {}
        }
        null
    }
    private suspend fun updateIP() {
        val g = lookupIP() ?: return
        if (phase == "on") exitIP = g else realIP = g
    }

    private val vpnPerm = registerForActivityResult(ActivityResultContracts.StartActivityForResult()) {
        if (it.resultCode == Activity.RESULT_OK && pendingStart) SvoyVpnService.start(this)
        pendingStart = false
    }
    private val notifPerm = registerForActivityResult(ActivityResultContracts.RequestPermission()) {}

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = Store(this)
        stateJson = store.state
        reloadInfo()
        if (Build.VERSION.SDK_INT >= 33) notifPerm.launch(android.Manifest.permission.POST_NOTIFICATIONS)
        setContent { MaterialTheme(colorScheme = darkColorScheme(primary = Acc)) { Root() } }
        lifecycleScope.launch {
            refreshConfig(); ping(); updateIP()
            while (true) {
                poll()
                val p = phase
                if (p != lastPhase) {
                    lastPhase = p
                    if (p == "off") exitIP = null
                    if (p == "on" || p == "off") launch { delay(1500); updateIP() }
                }
                delay(1000)
            }
        }
    }

    private fun reloadInfo() {
        info = stateJson?.let { JSONObject(Svoycore.info(it)) } ?: JSONObject()
    }
    private fun save(s: String?) { store.state = s; stateJson = s; reloadInfo() }

    val servers: List<Srv>
        get() {
            val a = info.optJSONArray("servers") ?: return emptyList()
            return (0 until a.length()).map { a.getJSONObject(it) }.map {
                Srv(it.optString("name"), it.optString("ip"), it.optString("country"), it.optString("city"))
            }
        }
    val mode get() = info.optString("mode").ifEmpty { "smart" }

    private fun poll() {
        val t = SvoyVpnService.tunnel
        running = t != null
        if (t == null) { status = JSONObject(); speedDown = 0.0; lastBytes = null; return }
        val st = JSONObject(t.status())
        val now = System.currentTimeMillis(); val dn = st.optLong("bytes_down"); val up = st.optLong("bytes_up")
        lastBytes?.let { (t0, d0, _) -> val dt = (now - t0) / 1000.0; if (dt > 0.3) speedDown = (dn - d0).coerceAtLeast(0) / dt }
        lastBytes = Triple(now, dn, up)
        status = st
    }

    private suspend fun refreshConfig() {
        val s = stateJson ?: return
        val n = withContext(Dispatchers.IO) { runCatching { Svoycore.refresh(s) }.getOrNull() }
        if (n != null && n != s) { save(n); if (running) restart() }
    }
    private suspend fun ping() {
        val s = stateJson ?: return
        val r = withContext(Dispatchers.IO) { Svoycore.ping(s) }
        val o = JSONObject(r); pings = o.keys().asSequence().associateWith { o.getInt(it) }
    }

    fun connect() {
        val i = VpnService.prepare(this)
        if (i != null) { pendingStart = true; vpnPerm.launch(i) } else SvoyVpnService.start(this)
        store.auto = true
    }
    fun disconnect() { SvoyVpnService.stop(this); store.auto = false }
    private fun restart() { lifecycleScope.launch { disconnect(); delay(1200); connect() } }

    fun setMode(m: String, server: String = "") {
        val s = stateJson ?: return
        runCatching { Svoycore.setMode(s, m, server) }.getOrNull()?.let { save(it); if (running) restart() }
    }

    @Composable
    fun Root() {
        Box(Modifier.fillMaxSize().background(Brush.verticalGradient(listOf(Color(0xFF121724), Color(0xFF090B13))))) {
            if (stateJson == null) Activation() else Home()
        }
    }

    @Composable
    fun Activation() {
        var code by remember { mutableStateOf("") }
        var busy by remember { mutableStateOf(false) }
        var err by remember { mutableStateOf<String?>(null) }
        val scope = rememberCoroutineScope()
        Column(Modifier.fillMaxSize().padding(28.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center) {
            Logo(92.dp)
            Spacer(Modifier.height(18.dp))
            Text("Добро пожаловать", fontSize = 28.sp, fontWeight = FontWeight.Bold, color = Color.White)
            Text("Введите код приглашения — его даёт тот, кто вас пригласил.", color = Mute, textAlign = TextAlign.Center, modifier = Modifier.padding(top = 8.dp))
            OutlinedTextField(code, { code = it.trim() }, singleLine = true, placeholder = { Text("КОД") },
                textStyle = LocalTextStyle.current.copy(fontSize = 22.sp, textAlign = TextAlign.Center, fontFamily = FontFamily.Monospace),
                keyboardOptions = KeyboardOptions(capitalization = KeyboardCapitalization.None, autoCorrectEnabled = false, keyboardType = KeyboardType.Ascii),
                modifier = Modifier.fillMaxWidth().padding(top = 24.dp))
            Button(onClick = {
                busy = true; err = null
                scope.launch {
                    val r = withContext(Dispatchers.IO) { runCatching { Svoycore.activate(code, Build.MODEL, "android") } }
                    r.onSuccess { save(it); connect(); ping() }.onFailure { err = it.message }
                    busy = false
                }
            }, enabled = !busy, modifier = Modifier.fillMaxWidth().padding(top = 14.dp).height(54.dp),
                colors = ButtonDefaults.buttonColors(containerColor = Acc, contentColor = Color.White), shape = RoundedCornerShape(14.dp)) {
                Text(if (busy) "Проверяем код…" else "Активировать", fontWeight = FontWeight.SemiBold, fontSize = 16.sp)
            }
            err?.let { Text(it, color = Bad, textAlign = TextAlign.Center, modifier = Modifier.padding(top = 12.dp)) }
        }
    }

    @Composable
    fun Logo(size: androidx.compose.ui.unit.Dp) {
        Box(Modifier.size(size).clip(RoundedCornerShape(size / 4)).background(Brush.linearGradient(listOf(Color(0xFF34D399), Color(0xFF0F766E)))),
            contentAlignment = Alignment.Center) {
            Icon(Icons.Filled.Home, null, tint = Color.White, modifier = Modifier.size(size * 0.6f))
        }
    }

    @Composable
    fun Home() {
        var tab by remember { mutableStateOf(0) }
        Box(Modifier.fillMaxSize().systemBarsPadding()) {
            Box(Modifier.fillMaxSize().padding(bottom = 88.dp)) {
                when (tab) { 0 -> VpnTab { tab = 1 }; 1 -> ServersTab { tab = 0 }; else -> SettingsTab() }
            }
            Row(Modifier.align(Alignment.BottomCenter).padding(horizontal = 24.dp, vertical = 12.dp).fillMaxWidth().clip(CircleShape)
                .background(Color(0xE61A1F2B)).border(1.dp, Color.White.copy(alpha = 0.08f), CircleShape).padding(6.dp)) {
                listOf(Triple(Icons.Filled.Shield, "VPN", 0), Triple(Icons.Filled.Public, "Серверы", 1), Triple(Icons.Filled.Settings, "Настройки", 2)).forEach { (ic, t, i) ->
                    val on = tab == i
                    Column(Modifier.weight(1f).clip(CircleShape).background(if (on) Color.White.copy(alpha = 0.10f) else Color.Transparent)
                        .clickable { tab = i }.padding(vertical = 8.dp), horizontalAlignment = Alignment.CenterHorizontally) {
                        Icon(ic, null, tint = if (on) Acc else Color(0xFFBBBBBB))
                        Text(t, fontSize = 11.sp, color = if (on) Acc else Color(0xFFBBBBBB))
                    }
                }
            }
        }
    }

    private val phase: String get() {
        if (!running) return "off"
        return when (status.optString("state")) { "connected" -> "on"; "error" -> "err"; else -> "busy" }
    }
    private fun tint(p: String) = when (p) { "on" -> Ok; "busy" -> Warn; "err" -> Bad; else -> Color(0xFF7A7A7A) }
    private val current: Srv? get() {
        val s = servers; val name = status.optString("server")
        return s.firstOrNull { it.name == name } ?: s.firstOrNull { it.name == info.optString("server") } ?: s.firstOrNull()
    }

    @Composable
    fun VpnTab(openServers: () -> Unit) {
        var now by remember { mutableStateOf(System.currentTimeMillis()) }
        LaunchedEffect(Unit) { while (true) { now = System.currentTimeMillis(); delay(1000) } }
        val p = phase; val tint = tint(p)
        val elapsed = runCatching {
            if (p != "on") "00:00:00" else {
                val s = ((now - Instant.parse(status.optString("since")).toEpochMilli()) / 1000).coerceAtLeast(0)
                "%02d:%02d:%02d".format(s / 3600, s % 3600 / 60, s % 60)
            }
        }.getOrDefault("00:00:00")
        Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).animateContentSize(), horizontalAlignment = Alignment.CenterHorizontally) {
            Text(elapsed, fontSize = 40.sp, fontWeight = FontWeight.SemiBold, color = if (p == "on") Color.White else Color(0xFF808080), modifier = Modifier.padding(top = 20.dp))
            Spacer(Modifier.height(20.dp))
            PowerButton(p, tint)
            Spacer(Modifier.height(18.dp))
            Row(verticalAlignment = Alignment.CenterVertically) {
                Icon(if (p == "on") Icons.Filled.Lock else Icons.Filled.LockOpen, null, tint = tint, modifier = Modifier.size(16.dp))
                Spacer(Modifier.width(6.dp))
                Text(when (p) { "on" -> "Защищено"; "busy" -> "Устанавливаем защиту…"; "err" -> "Нет связи — интернет заблокирован"; else -> "Не защищено" },
                    color = tint, fontWeight = FontWeight.SemiBold)
            }
            val err = SvoyVpnService.lastError ?: if (p == "err" || p == "busy") status.optString("error").ifEmpty { null } else null
            err?.let {
                Text(ru(it), color = Color(0xFFF2CCCC), fontSize = 13.sp, modifier = Modifier.padding(top = 12.dp).fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp)).background(Color(0x993D1418)).padding(12.dp))
            }
            Spacer(Modifier.height(20.dp))
            IpCard(p)
            Spacer(Modifier.height(14.dp))
            ServerCard(p, openServers)
            Spacer(Modifier.height(16.dp))
        }
    }

    @Composable
    fun PowerButton(p: String, tint: Color) {
        val inf = rememberInfiniteTransition(label = "spin")
        val angle by inf.animateFloat(0f, 360f, infiniteRepeatable(tween(1000, easing = LinearEasing)), label = "a")
        Box(Modifier.size(220.dp).clip(CircleShape)
            .background(Brush.radialGradient(listOf(Color(0xFF212838), Color(0xFF121621))))
            .clickable { if (running) disconnect() else connect() }, contentAlignment = Alignment.Center) {
            Canvas(Modifier.size(196.dp)) {
                drawCircle(tint.copy(alpha = if (p == "off") 0.25f else 1f), style = Stroke(5.dp.toPx()))
                if (p == "busy") rotate(angle) { drawArc(Color.White, -90f, 90f, false, style = Stroke(5.dp.toPx(), cap = StrokeCap.Round)) }
            }
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                Icon(Icons.Filled.Home, null, tint = tint, modifier = Modifier.size(24.dp))
                Icon(Icons.Filled.PowerSettingsNew, null, tint = Color.White, modifier = Modifier.size(56.dp))
                Text(when (p) { "on", "err" -> "Отключить"; "busy" -> "Подключение…"; else -> "Подключить" }, color = Color(0xFFDDDDDD))
            }
        }
    }

    @Composable
    fun IpCard(p: String) {
        val c = current
        val prot = if (p == "on" && exitIP != null) exitIP else c?.let { Geo(it.ip, Places.country(it), it.city.ifEmpty { it.name }, Places.flag(Places.cc(it))) }
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(24.dp)).background(Card.copy(alpha = 0.92f))
            .border(1.dp, Color.White.copy(alpha = 0.07f), RoundedCornerShape(24.dp)).padding(16.dp)) {
            IpRow(Icons.Filled.Person, "Ваш IP", realIP, Color(0xFF9AA3B2))
            Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(start = 14.dp, top = 2.dp, bottom = 2.dp)) {
                Icon(Icons.Filled.ArrowDownward, null, tint = if (p == "on") Ok else Color(0xFF555B66), modifier = Modifier.size(16.dp))
            }
            IpRow(if (p == "on") Icons.Filled.Shield else Icons.Filled.GppMaybe, if (p == "on") "Защищённый IP" else "Будет через", prot, if (p == "on") Ok else Color(0xFF9AA3B2))
        }
    }

    @Composable
    fun IpRow(ic: androidx.compose.ui.graphics.vector.ImageVector, title: String, g: Geo?, color: Color) {
        Row(verticalAlignment = Alignment.CenterVertically, modifier = Modifier.padding(vertical = 4.dp)) {
            Icon(ic, null, tint = color, modifier = Modifier.size(22.dp))
            Spacer(Modifier.width(12.dp))
            Column(Modifier.weight(1f)) {
                Text(title, fontSize = 12.sp, color = Mute)
                Text(g?.ip ?: "определяем…", fontFamily = FontFamily.Monospace, fontWeight = FontWeight.SemiBold, color = Color.White, maxLines = 1)
            }
            if (g != null) Column(horizontalAlignment = Alignment.End) {
                Text("${g.flag} ${g.country}", fontWeight = FontWeight.SemiBold, color = Color.White, maxLines = 1)
                if (g.city.isNotEmpty()) Text(g.city, fontSize = 12.sp, color = Mute, maxLines = 1)
            }
        }
    }

    @Composable
    fun ServerCard(p: String, openServers: () -> Unit) {
        val c = current
        Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(24.dp)).background(Card.copy(alpha = 0.92f))
            .border(1.dp, Color.White.copy(alpha = 0.07f), RoundedCornerShape(24.dp)).padding(18.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                if (c != null) {
                    Text(Places.flag(Places.cc(c)), fontSize = 30.sp)
                    Spacer(Modifier.width(10.dp))
                    Column(Modifier.weight(1f)) {
                        Text(Places.country(c), fontSize = 19.sp, fontWeight = FontWeight.Bold, color = Color.White)
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Text(c.city.ifEmpty { c.name }, color = Color(0xFFDDDDDD))
                            Spacer(Modifier.width(8.dp))
                            Text(if (mode == "manual") "• Выбран" else "• Оптимальный", fontSize = 11.sp, color = Acc,
                                modifier = Modifier.clip(CircleShape).background(Acc.copy(alpha = 0.14f)).padding(horizontal = 8.dp, vertical = 2.dp))
                        }
                    }
                } else Spacer(Modifier.weight(1f))
                Text("Сменить ›", color = Color(0xFFDDDDDD), modifier = Modifier.clickable { openServers() })
            }
            Spacer(Modifier.height(12.dp))
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text("Отклик", color = Mute, modifier = Modifier.weight(1f))
                val ms = if (p == "on") status.optInt("rtt_ms") else (c?.let { pings[it.name] } ?: 0)
                if (ms > 0) { Text("$ms мс", color = Color.White); Spacer(Modifier.width(6.dp)); Bars(if (ms < 80) 4 else if (ms < 150) 3 else if (ms < 300) 2 else 1) }
                else Text("—", color = Mute)
            }
            HorizontalDivider(Modifier.padding(vertical = 12.dp), color = Color.White.copy(alpha = 0.08f))
            Row {
                Feature(if (p == "on") Icons.Filled.VisibilityOff else Icons.Filled.Visibility, "РЕАЛЬНЫЙ IP", if (p == "on") "Скрыт" else "Виден")
                Feature(Icons.Filled.VerifiedUser, "ЗАЩИТА", if (p == "on") "Да" else "Нет")
                Feature(Icons.Filled.Lock, "ТРАФИК", if (p == "on") fmtBytes(status.optLong("bytes_down") + status.optLong("bytes_up")) else "—")
            }
        }
    }

    @Composable
    fun RowScope.Feature(ic: androidx.compose.ui.graphics.vector.ImageVector, k: String, v: String) {
        Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
            Icon(ic, null, tint = Acc, modifier = Modifier.size(20.dp))
            Text(k, fontSize = 10.sp, color = Mute, modifier = Modifier.padding(top = 4.dp))
            Text(v, fontSize = 15.sp, fontWeight = FontWeight.SemiBold, color = Color.White)
        }
    }

    @Composable
    fun Bars(level: Int) {
        Row(verticalAlignment = Alignment.Bottom) {
            (1..4).forEach { i -> Box(Modifier.padding(horizontal = 1.dp).width(3.dp).height((4 + i * 3).dp).background(if (i <= level) Acc else Color.White.copy(alpha = 0.15f))) }
        }
    }

    @Composable
    fun ServersTab(done: () -> Unit) {
        LaunchedEffect(Unit) { ping() }
        LazyColumn(Modifier.fillMaxSize().padding(horizontal = 16.dp)) {
            item { Text("Серверы", fontSize = 30.sp, fontWeight = FontWeight.Bold, color = Color.White, modifier = Modifier.padding(vertical = 16.dp)) }
            item {
                RowItem(onClick = { setMode(if (mode == "manual") "smart" else mode); done() }) {
                    Box(Modifier.size(34.dp, 24.dp).clip(RoundedCornerShape(6.dp)).background(Acc), contentAlignment = Alignment.Center) {
                        Icon(Icons.Filled.Bolt, null, tint = Color.Black, modifier = Modifier.size(16.dp))
                    }
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Text("Самый быстрый", color = Color.White)
                        Text(if (mode == "auto") "Авто выбор сервера" else "Умный выбор сервера", fontSize = 12.sp, color = Mute)
                    }
                    if (mode != "manual") Icon(Icons.Filled.Check, null, tint = Acc)
                }
            }
            item { Text("СЕРВЕРЫ (${servers.size})", fontSize = 12.sp, color = Mute, modifier = Modifier.padding(start = 6.dp, top = 18.dp, bottom = 6.dp)) }
            items(servers) { s ->
                RowItem(onClick = { setMode("manual", s.name); if (!running) connect(); done() }) {
                    Text(Places.flag(Places.cc(s)), fontSize = 26.sp)
                    Spacer(Modifier.width(12.dp))
                    Column(Modifier.weight(1f)) {
                        Text(s.name, color = Color.White)
                        Text(Places.country(s) + if (s.city.isNotEmpty()) " · ${s.city}" else "", fontSize = 12.sp, color = Mute)
                    }
                    pings[s.name]?.let { Text(if (it < 0) "нет связи" else "$it мс", fontSize = 12.sp, color = if (it < 0) Bad else Mute) }
                    if (mode == "manual" && info.optString("server") == s.name) { Spacer(Modifier.width(8.dp)); Icon(Icons.Filled.Check, null, tint = Acc) }
                }
            }
        }
    }

    @Composable
    fun RowItem(onClick: () -> Unit, content: @Composable RowScope.() -> Unit) {
        Row(Modifier.fillMaxWidth().padding(vertical = 4.dp).clip(RoundedCornerShape(16.dp)).background(Card.copy(alpha = 0.85f))
            .clickable(onClick = onClick).padding(14.dp), verticalAlignment = Alignment.CenterVertically, content = content)
    }

    @Composable
    fun SettingsTab() {
        val scope = rememberCoroutineScope()
        var confirm by remember { mutableStateOf(false) }
        Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(16.dp)) {
            Text("Настройки", fontSize = 30.sp, fontWeight = FontWeight.Bold, color = Color.White, modifier = Modifier.padding(bottom = 16.dp))
            Text("Выбор сервера", color = Mute, fontSize = 13.sp)
            Row(Modifier.padding(vertical = 8.dp).fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(Card).padding(3.dp)) {
                listOf("auto" to "Авто", "smart" to "Умный", "manual" to "Ручной").forEach { (k, t) ->
                    Text(t, color = if (mode == k) Color(0xFF04251C) else Mute, textAlign = TextAlign.Center, fontWeight = FontWeight.SemiBold,
                        modifier = Modifier.weight(1f).clip(RoundedCornerShape(9.dp)).background(if (mode == k) Acc else Color.Transparent)
                            .clickable { setMode(k, info.optString("server")) }.padding(vertical = 9.dp))
                }
            }
            Text(when (mode) { "auto" -> "При подключении выбирается самый быстрый сервер, при обрыве — переход на другой."
                "manual" -> "Только выбранный сервер, без переключений."
                else -> "Как «Авто», плюс переключение, если текущий сервер стал работать плохо." }, color = Mute, fontSize = 12.sp)
            Spacer(Modifier.height(16.dp))
            Info("Защита от утечек", "всегда")
            Info("Устройство", "№" + info.optInt("device_id"))
            Info("Список серверов", "версия " + info.optInt("config_version"))
            Info("Версия", packageManager.getPackageInfo(packageName, 0).versionName ?: "")
            Spacer(Modifier.height(12.dp))
            Text("Совет: в настройках Android → VPN → «Свой» включите «Постоянная VPN» и «Блокировать соединения без VPN» — тогда защита держится сама даже после перезагрузки.",
                color = Mute, fontSize = 12.sp)
            Spacer(Modifier.height(16.dp))
            OutlinedButton(onClick = { scope.launch { refreshConfig(); ping() } }, modifier = Modifier.fillMaxWidth()) { Text("Обновить список серверов") }
            OutlinedButton(onClick = { confirm = true }, modifier = Modifier.fillMaxWidth().padding(top = 8.dp)) { Text("Выйти из аккаунта", color = Bad) }
        }
        if (confirm) AlertDialog(onDismissRequest = { confirm = false },
            confirmButton = { TextButton({ disconnect(); save(null); confirm = false }) { Text("Выйти", color = Bad) } },
            dismissButton = { TextButton({ confirm = false }) { Text("Отмена") } },
            title = { Text("Выйти?") }, text = { Text("Для повторного входа понадобится новый код.") })
    }

    @Composable
    fun Info(k: String, v: String) {
        Row(Modifier.fillMaxWidth().padding(vertical = 3.dp).clip(RoundedCornerShape(12.dp)).background(Card).padding(14.dp)) {
            Text(k, color = Color.White, modifier = Modifier.weight(1f)); Text(v, color = Mute)
        }
    }
}

fun ru(t: String): String {
    val m = listOf("no server is reachable" to "Ни один сервер не отвечает. Интернет заблокирован, пока связь не восстановится.",
        "timeout" to "сервер не ответил вовремя", "connection refused" to "соединение отклонено", "connection reset" to "соединение сброшено",
        "no progress" to "передача данных зависла", "certificate" to "ошибка сертификата", "unreachable" to "нет доступа к сети")
    for ((k, v) in m) if (t.lowercase().contains(k)) return v
    return t
}

fun fmtBytes(n: Long): String {
    var v = n.toDouble(); val u = listOf("Б", "КБ", "МБ", "ГБ", "ТБ"); var i = 0
    while (v >= 1024 && i < 4) { v /= 1024; i++ }
    return if (i == 0) "${v.toInt()} Б" else String.format(if (v < 10) "%.1f %s" else "%.0f %s", v, u[i])
}
