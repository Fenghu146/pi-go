package dev.pigo

import android.app.Activity
import android.annotation.SuppressLint
import android.content.Intent
import android.graphics.Color
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.method.ScrollingMovementMethod
import android.view.View
import android.view.WindowInsets
import android.webkit.WebView
import android.webkit.WebViewClient
import android.widget.Button
import android.widget.LinearLayout
import android.widget.ScrollView
import android.widget.TextView
import dev.pigo.core.RootfsInstaller
import dev.pigo.core.RuntimeProbe

/**
 * Pi-go's Android side is a shell: import the rootfs, host the control plane's
 * web UI in a WebView, and (next slice) keep the sandbox alive. No chat,
 * message rendering or agent protocol here.
 */
class MainActivity : Activity() {

    private var web: WebView? = null
    private var status: TextView? = null
    private val handler = Handler(Looper.getMainLooper())
    private var polling = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        // Runs the exec probe from the app process itself: run-as lives in the
        // runas_app domain, so an adb-side probe says nothing about untrusted_app.
        Thread {
            val outcome = RuntimeProbe.run(this)
            if (!outcome.ok) android.util.Log.w("PigoProbe", RuntimeProbe.advice(outcome.detail.substringBefore(':')))
        }.start()
        val debugInbox = BuildConfig.DEBUG && intent?.getBooleanExtra(EXTRA_DEBUG_INBOX, false) == true
        if (RootfsInstaller.isInstalled(this) && !debugInbox) {
            showShell()
        } else {
            showWizard()
            if (debugInbox) startImport(emptyList(), fromInbox = true)
        }
    }

    /* ---------------- first-run wizard ---------------- */

    private fun showWizard() {
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(20), dp(28), dp(20), dp(20))
            setBackgroundColor(Color.parseColor("#0f1115"))
        }
        root.addView(text("pi-go", 26f, "#e6e6e6"))
        root.addView(text("首次设置：导入 rootfs", 16f, "#8b93a1").apply { setPadding(0, dp(6), 0, dp(16)) })
        root.addView(
            text(
                "选择 core 与 extra（可多选，或改用 debug 的 inbox 入口）。\n" +
                    "不申请存储权限，文件由系统选择器提供。\n" +
                    "校验通过才解压；下面会显示每一步，失败也会留在这里。",
                13f, "#8b93a1",
            ).apply { setPadding(0, 0, 0, dp(14)) },
        )

        val pick = Button(this).apply {
            text = "从本地导入"
            setOnClickListener { pickFiles() }
        }
        root.addView(pick)

        if (BuildConfig.DEBUG) {
            root.addView(
                Button(this).apply {
                    text = "从 inbox 导入（debug）"
                    setOnClickListener { startImport(emptyList(), fromInbox = true) }
                },
            )
        }

        val log = TextView(this).apply {
            setTextColor(Color.parseColor("#8b93a1"))
            textSize = 12f
            setPadding(0, dp(14), 0, 0)
            movementMethod = ScrollingMovementMethod()
        }
        status = log
        root.addView(
            ScrollView(this).apply { addView(log) },
            LinearLayout.LayoutParams(LinearLayout.LayoutParams.MATCH_PARENT, 0, 1f),
        )

        setContentView(root)
        applySystemBarInsets(findViewById(android.R.id.content))
        refreshLog()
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
        if (uris.isEmpty()) return
        // Without this the grant dies with the Activity instance.
        for (uri in uris) {
            runCatching {
                contentResolver.takePersistableUriPermission(uri, Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
        }
        startImport(uris, fromInbox = false)
    }

    private fun startImport(uris: List<Uri>, fromInbox: Boolean) {
        RootfsInstaller.clearLog(this)
        val intent = Intent(this, ImportService::class.java).apply {
            putStringArrayListExtra(ImportService.EXTRA_URIS, ArrayList(uris.map { it.toString() }))
            putExtra(ImportService.EXTRA_INBOX, fromInbox)
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) startForegroundService(intent) else startService(intent)
        startPolling()
    }

    private fun startPolling() {
        if (polling) return
        polling = true
        handler.post(pollRunnable)
    }

    private val pollRunnable = object : Runnable {
        override fun run() {
            val text = refreshLog()
            val done = text.contains(ImportService.RESULT_OK) || text.contains(ImportService.RESULT_FAIL)
            if (done) {
                polling = false
                onImportFinished(text)
            } else {
                handler.postDelayed(this, 800)
            }
        }
    }

    private fun onImportFinished(logText: String) {
        val root = findViewById<View>(android.R.id.content) as? LinearLayout ?: return
        if (logText.contains(ImportService.RESULT_OK)) {
            root.addView(Button(this).apply {
                text = "继续"
                setOnClickListener { showShell() }
            })
        } else {
            root.addView(Button(this).apply {
                text = "重新导入"
                setOnClickListener {
                    startActivity(Intent(this@MainActivity, MainActivity::class.java))
                    finish()
                }
            })
        }
    }

    /** Reads files/import.log and shows it; returns the text. */
    private fun refreshLog(): String {
        val file = RootfsInstaller.logFile(this)
        val text = if (file.exists()) file.readText() else ""
        val body = if (text.isBlank()) {
            "可用空间 ${RootfsInstaller.availableBytes(this) shr 20} MiB（预检要求 ${RootfsInstaller.PREFLIGHT_BYTES shr 20} MiB）"
        } else {
            text.trimEnd()
        }
        status?.text = body
        return text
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
        view.webViewClient = object : WebViewClient() {
            override fun onReceivedError(
                view: WebView?,
                request: android.webkit.WebResourceRequest?,
                error: android.webkit.WebResourceError?,
            ) {
                // The control plane lives inside the sandbox and is not running
                // until slice 2. Without this the user has no way back to the
                // wizard, because the settings entry is inside that web UI.
                if (request?.isForMainFrame == true) runOnUiThread { showOffline() }
            }
        }
        view.addJavascriptInterface(HostBridge(), "PigoHost")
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
        handler.removeCallbacks(pollRunnable)
        web?.destroy()
        super.onDestroy()
    }

    /* ---------------- settings bridge ---------------- */

    /** Exposed to the control plane's settings page as window.PigoHost. */
    inner class HostBridge {
        @android.webkit.JavascriptInterface
        fun rootfsVersion(): String = RootfsInstaller.installedVersion(this@MainActivity) ?: "未安装"

        @android.webkit.JavascriptInterface
        fun reimportRootfs() {
            runOnUiThread { confirmReimport() }
        }
    }

    private fun confirmReimport() {
        val current = RootfsInstaller.installedVersion(this) ?: "未安装"
        android.app.AlertDialog.Builder(this)
            .setTitle("重新导入 rootfs")
            .setMessage(
                "将替换当前 rootfs（版本 $current → ${RootfsInstaller.VERSION}）。\n\n" +
                    "沙箱内已安装的软件会丢失；工作区文件（/workspace）保留。\n" +
                    "新版本全部校验通过后才切换，失败会保留当前版本可用。",
            )
            .setPositiveButton("继续") { _, _ -> showWizard() }
            .setNegativeButton("取消", null)
            .show()
    }

    private fun showOffline() {
        val root = LinearLayout(this).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(dp(20), dp(28), dp(20), dp(20))
            setBackgroundColor(Color.parseColor("#0f1115"))
        }
        root.addView(text("pi-go", 26f, "#e6e6e6"))
        root.addView(text("控制面未运行", 16f, "#ff6b6b").apply { setPadding(0, dp(6), 0, dp(14)) })
        root.addView(
            text(
                "沙箱启动器还没实现（切片 2）。当前 rootfs：${RootfsInstaller.installedVersion(this) ?: "未安装"}",
                13f, "#8b93a1",
            ).apply { setPadding(0, 0, 0, dp(16)) },
        )
        root.addView(Button(this).apply {
            text = "重新导入 rootfs"
            setOnClickListener { confirmReimport() }
        })
        root.addView(Button(this).apply {
            text = "重试连接"
            setOnClickListener { showShell() }
        })
        setContentView(root)
        applySystemBarInsets(findViewById(android.R.id.content))
    }

    private fun text(value: String, size: Float, color: String): TextView = TextView(this).apply {
        text = value
        textSize = size
        setTextColor(Color.parseColor(color))
    }

    private fun dp(v: Int): Int = (v * resources.displayMetrics.density).toInt()

    companion object {
        const val EXTRA_TOKEN = "dev.pigo.CONTROL_TOKEN"
        private const val REQ_PICK = 1001
        const val EXTRA_DEBUG_INBOX = "dev.pigo.DEBUG_INBOX"
    }
}
