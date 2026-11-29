package info.codix.svoy

import android.content.Context

class Store(ctx: Context) {
    private val p = ctx.getSharedPreferences("svoy", Context.MODE_PRIVATE)
    var state: String?
        get() = p.getString("state", null)
        set(v) { p.edit().apply { if (v == null) remove("state") else putString("state", v) }.apply() }
    var auto: Boolean
        get() = p.getBoolean("auto", true)
        set(v) { p.edit().putBoolean("auto", v).apply() }
}
