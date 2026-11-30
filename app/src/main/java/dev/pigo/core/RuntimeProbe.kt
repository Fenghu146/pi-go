package dev.pigo.core

import android.content.Context
import java.io.File

/**
 * Verifies that this app's own process may execute a binary from its data dir.
 *
 * `run-as` runs in the `runas_app` SELinux domain, which is NOT the app's
 * `untrusted_app` domain, so an adb-side probe does not prove anything about
 * execution from inside the app. This runs the probe from the app process and
 * records the exact failure class, because proot depends on it.
 */
object RuntimeProbe {

    private const val TAG = "PigoProbe"

    data class Outcome(val ok: Boolean, val detail: String)

    fun cached(ctx: Context): String? {
        val f = File(ctx.filesDir, ".runtime-probe")
        return if (f.exists()) f.readText().trim().ifEmpty { null } else null
    }

    fun run(ctx: Context, probe: File = File(ctx.filesDir, "probe")): Outcome {
        val domain = runCatching {
            File("/proc/self/attr/current").readText().trim()
        }.getOrDefault("unknown")

        if (!probe.exists()) {
            return record(ctx, false, "probe-missing", "probe file not found: ${probe.absolutePath}", domain)
        }
        probe.setExecutable(true, false)

        val outcome = try {
            val process = ProcessBuilder(probe.absolutePath).redirectErrorStream(true).start()
            val output = process.inputStream.bufferedReader().readText().trim()
            val code = process.waitFor()
            if (code == PROBE_OK) {
                record(ctx, true, "ok", "exit=$code domain=$domain", domain)
            } else {
                record(ctx, false, "bad-exit", "exit=$code output=$output domain=$domain", domain)
            }
        } catch (e: Exception) {
            // Classify: the message of an IOException on POSIX is the errno text.
            val text = (e.message ?: e.toString())
            val kind = when {
                text.contains("EACCES", true) || text.contains("Permission denied", true) -> "EACCES"
                text.contains("ENOENT", true) || text.contains("No such file", true) -> "ENOENT"
                text.contains("ENOTDIR", true) || text.contains("Not a directory", true) -> "ENOTDIR"
                text.contains("EPERM", true) || text.contains("Operation not permitted", true) -> "EPERM"
                else -> e.javaClass.simpleName
            }
            record(ctx, false, kind, "$kind: $text (domain=$domain)", domain)
        }
        return outcome
    }

    private fun record(ctx: Context, ok: Boolean, kind: String, detail: String, domain: String): Outcome {
        val line = "${java.text.SimpleDateFormat("yyyy-MM-dd HH:mm:ss", java.util.Locale.US).format(java.util.Date())} " +
            "ok=$ok kind=$kind $detail"
        runCatching { File(ctx.filesDir, ".runtime-probe").writeText(line) }
        android.util.Log.i(TAG, line)
        RootfsInstaller.log(ctx, "运行时自检：$kind — $detail")
        return Outcome(ok, detail)
    }

    /** Human-readable advice shown when the probe fails. */
    fun advice(kind: String): String = when (kind) {
        "EACCES", "EPERM" ->
            "本机禁止执行应用目录内的二进制（SELinux 域限制）。proot 后端在本机不可用；" +
                "可选：把 targetSdk 降到 28（Termux 的做法），或改用需要 root 的 chroot 后端。"
        "ENOENT" ->
            "找不到探针或它的解释器。若探针是动态链接二进制，先换成静态版本再判定。"
        "ENOTDIR" ->
            "路径中间某一段不是目录，检查 files/ 目录是否被替换。"
        "probe-missing" -> "探针文件不存在，先把它放进 files/probe。"
        else -> "未分类失败：$kind。"
    }

    const val PROBE_OK = 42
}
