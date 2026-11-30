package dev.pigo

import android.app.Activity
import android.annotation.SuppressLint
import android.content.Intent
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.text.method.ScrollingMovementMethod
import android.view.Gravity
import android.view.View
import android.view.WindowInsets
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import dev.pigo.core.RootfsInstaller

/**
 * Pi-go's Android side is a shell: it imports the rootfs, hosts the control
 * plane's own web UI in a WebView and (next slice) keeps the sandbox alive.
 * It does not implement chat, message rendering or the agent protocol.
 */
class MainActivity : Activity() {

    private var web: WebView? = null
    private var status: TextView? = null

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (RootfsInstaller.isInstalled(this)) showShell() else showWizard()
    }

    /* ---------------- first-run wizard ---------------- */

    private fun showWizard() {
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(20), dp(28), dp(20), dp(20))
            setBackgroundColor(Color.parseColor("#0f1115"))
        }
        root.addView(text("pi-go", 26f, "#e6e6e6"))
        root.addView(text("首次设置：导入 rootfs", 16f, "#8b93a1").apply { setPadding(0, dp(6), 0, dp(18)) })
        root.addView(
            text(
                "选择 core 与 extra 两个包（可多选，也可连 manifest.json 一起选）。\n" +
                    "应用不申请任何存储权限，文件由系统选择器提供。\n" +
                    "校验通过才解压；任一项不符会显示期望值与实际值。",
                13f, "#8b93a1",
            ).apply { setPadding(0, 0, 0, dp(16)) },
        )

        val pick = Button(this).apply {
            text = "从本地导入"
            setOnClickListener { pickFiles() }
        }
        root.addView(pick)

        val log = TextView(this).apply {
            setTextColor(Color.parseColor("#8b93a1"))
            textSize = 12f
            setPadding(0, dp(16), 0, 0)
            movementMethod = ScrollingMovementMethod()
            text = "可用空间 ${RootfsInstaller.availableBytes(this@MainActivity) / (1 shl 20)} MiB（预检要求 1144 MiB）"
        }
        status = log
        val scroller = ScrollView(this).apply { addView(log) }
        root.addView(scroller, LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f))

        setContentView(root)
        applySystemBarInsets(findViewById(android.R.id.content))
    }

    private fun pickFiles() {
        val intent = Intent(Intent.ACTION_OPEN_DOCUMENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = "*/*"
            putExtra(Intent.EXTRA_ALLOW_MULTIPLE, true)
        }
        @Suppress("DEPRECATION")
        startActivityForResult(intent, REQ_PICK)
    }

    @Deprecated("startActivityForResult kept to avoid an androidx dependency")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode != REQ_PICK || resultCode != RESULT_OK) return
        val uris = ArrayList<Uri>()
        data?.clipData?.let { cd -> for (i in 0 until cd.itemCount) uris += cd.getItemAt(i).uri }
        data?.data?.let { uris += it }
        if (uris.isEmpty()) {
            log("没有拿到文件")
            return
        }
        runInstall(uris)
    }

    private fun runInstall(uris: List<Uri>) {
        log("开始导入 ${uris.size} 个文件…")
        Thread {
            try {
                val started = System.currentTimeMillis()
                val result = RootfsInstaller.install(this, uris) { line -> runOnUiThread { log(line) } }
                val secs = (System.currentTimeMillis() - started) / 1000
                runOnUiThread {
                    log("完成，用时 ${secs}s，版 ${result.version}")
                    log("rootfs 顶层： " + result.topLevel.joinToString(" "))
                    log("可用空间 ${RootfsInstaller.availableBytes(this) / (1 shl 20)} MiB")
                    showContinue()
                }
            } catch (e: Exception) {
                runOnUiThread {
                    log("失败：" + (e.message ?: e.toString()))
                    log("停止在这一步，没有重试。")
                }
            }
        }.start()
    }

    private fun showContinue() {
        val root = findViewById<View>(android.R.id.content) as LinearLayout
        root.addView(
            Button(this).apply {
                text = "继续"
                setOnClickListener { showShell() }
            },
        )
    }

    /* ---------------- main shell ---------------- */

    @SuppressLint("SetJavaScriptEnabled")
    private fun showShell() {
        val view = WebView(this)
        view.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
        }
        view.webViewClient = WebViewClient()
        web = view
        setContentView(view)
        applySystemBarInsets(findViewById(android.R.id.content))
        view.loadUrl(controlUrl())
    }

    private fun applySystemBarInsets(view: View) {
        view.setOnApplyWindowInsetsListener { v, insets ->
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                val bars = insets.getInsets(WindowInsets.Type.systemBars() or WindowInsets.Type.ime())
                v.setPadding(bars.left, bars.top, bars.right, bars.bottom)
            } else {
                @Suppress("DEPRECATION")
                v.setPadding(
                    insets.systemWindowInsetLeft,
                    insets.systemWindowInsetTop,
                    insets.systemWindowInsetRight,
                    insets.systemWindowInsetBottom,
                )
            }
            insets
        }
        view.requestApplyInsets()
    }

    private fun controlUrl(): String {
        val base = "http://127.0.0.1:8787/"
        val token = intent?.getStringExtra(EXTRA_TOKEN).orEmpty()
        return if (token.isEmpty()) base else base + "#token=" + Uri.encode(token)
    }

    override fun onDestroy() {
        web?.destroy()
        super.onDestroy()
    }

    private fun log(line: String) {
        val tv = status ?: return
        tv.text = line + "\n" + tv.text
    }

    private fun text(value: String, size: Float, color: String): TextView = TextView(this).apply {
        text = value
        textSize = size
        setTextColor(Color.parseColor(color))
        gravity = Gravity.START
    }

    private fun dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()

    companion object {
        const val EXTRA_TOKEN = "dev.pigo.CONTROL_TOKEN"
        private const val REQ_PICK = 1001
    }
}
