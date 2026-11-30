package dev.pigo

import android.app.Activity
import android.annotation.SuppressLint
import android.net.Uri
import android.os.Build
import android.os.Bundle
import android.view.WindowInsets
import android.webkit.WebView
import android.webkit.WebViewClient

/**
 * Pi-go's Android side is a shell: it hosts the control plane's own web UI in a
 * WebView, keeps the sandbox process alive from a foreground service, and runs
 * the first-run wizard. It does not implement chat, message rendering or the
 * agent protocol — all of that lives in the Go control plane so the same UI can
 * also be opened from a browser on the phone.
 *
 * The sandbox host (proot launch, rootfs install, service) is not wired yet;
 * see docs/install.md.
 */
class MainActivity : Activity() {

    private lateinit var web: WebView

    @SuppressLint("SetJavaScriptEnabled")
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)

        web = WebView(this)
        web.settings.apply {
            javaScriptEnabled = true
            domStorageEnabled = true
            allowFileAccess = false
            allowContentAccess = false
        }
        web.webViewClient = WebViewClient()
        // targetSdk 36 draws edge-to-edge by default; keep the web UI clear of the
        // status and navigation bars instead of letting the header sit under them.
        setContentView(web)
        applySystemBarInsets(findViewById(android.R.id.content))
        web.loadUrl(controlUrl())
    }

    private fun applySystemBarInsets(view: android.view.View) {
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

    override fun onDestroy() {
        web.destroy()
        super.onDestroy()
    }

    /**
     * The host service starts the control plane and hands the local token to this
     * activity. Without a token the UI still loads; write actions will fail with
     * 503 no_token until the sandbox is running.
     */
    private fun controlUrl(): String {
        val base = "http://127.0.0.1:8787/"
        val token = intent?.getStringExtra(EXTRA_TOKEN).orEmpty()
        return if (token.isEmpty()) base else base + "#token=" + Uri.encode(token)
    }

    companion object {
        const val EXTRA_TOKEN = "dev.pigo.CONTROL_TOKEN"
    }
}
