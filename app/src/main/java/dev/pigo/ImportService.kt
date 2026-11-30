package dev.pigo

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.os.IBinder
import dev.pigo.core.RootfsInstaller

/**
 * Runs the rootfs import outside the Activity lifecycle, so a rotation or an
 * Activity recreation does not interrupt (or silently hide) a multi-minute
 * unpack. Progress goes to files/import.log, which the wizard tails.
 */
class ImportService : Service() {

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        startForeground(NOTIF_ID, buildNotification())
        val uris = intent?.getStringArrayListExtra(EXTRA_URIS)?.map(Uri::parse).orEmpty()
        val fromInbox = intent?.getBooleanExtra(EXTRA_INBOX, false) ?: false

        Thread {
            try {
                if (fromInbox) {
                    RootfsInstaller.installFromInbox(this) { RootfsInstaller.log(this, it) }
                } else {
                    if (uris.isEmpty()) throw RootfsInstaller.VerifyError("没有收到文件")
                    RootfsInstaller.install(this, uris) { RootfsInstaller.log(this, it) }
                }
                RootfsInstaller.log(this, RESULT_OK)
            } catch (e: Exception) {
                RootfsInstaller.log(this, RESULT_FAIL + (e.message ?: e.toString()))
            } finally {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                    stopForeground(STOP_FOREGROUND_REMOVE)
                } else {
                    @Suppress("DEPRECATION")
                    stopForeground(true)
                }
                stopSelf()
            }
        }.start()
        return START_NOT_STICKY
    }

    private fun buildNotification(): Notification {
        val manager = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            val channel = NotificationChannel(CHANNEL, "rootfs 导入", NotificationManager.IMPORTANCE_LOW)
            manager.createNotificationChannel(channel)
        }
        val builder = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            Notification.Builder(this, CHANNEL)
        } else {
            @Suppress("DEPRECATION")
            Notification.Builder(this)
        }
        return builder
            .setContentTitle("pi-go")
            .setContentText("正在导入 rootfs…")
            .setSmallIcon(android.R.drawable.stat_sys_download)
            .setOngoing(true)
            .build()
    }

    companion object {
        const val EXTRA_URIS = "uris"
        const val EXTRA_INBOX = "inbox"
        const val RESULT_OK = "IMPORT RESULT: OK"
        const val RESULT_FAIL = "IMPORT RESULT: FAIL "
        private const val CHANNEL = "pigo-import"
        private const val NOTIF_ID = 42
    }
}
