package dev.pigo.core

import android.content.Context
import android.net.Uri
import android.os.Build
import android.os.StatFs
import android.provider.OpenableColumns
import android.util.Log
import org.apache.commons.compress.archivers.tar.TarArchiveInputStream
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.io.InputStream
import java.nio.file.Files
import java.nio.file.Path
import java.nio.file.Paths
import java.security.MessageDigest
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import java.util.zip.GZIPInputStream

/**
 * Sideloaded rootfs install: verify, then unpack, one layer at a time.
 *
 * Archives are gzip, decompressed with java.util.zip — no native library, so
 * this works on bionic (see AGENTS.md: zstd-jni crashed the import here).
 * Layers are identified by size and sha256, never by file name: SAF display
 * names get rewritten ("(1)", cloud providers use virtual names).
 */
object RootfsInstaller {

    private const val TAG = "PigoImport"

    const val PREFLIGHT_BYTES = 1_500_000_000L
    const val VERSION = "0.1.1"

    private const val CORE_NAME = "pigo-rootfs-core-0.1.1-arm64.tar.gz"
    private const val CORE_BYTES = 123_331_494L
    private const val CORE_SHA = "a9be357f4374416000772daba69c1c40a320b3e0d6d2b89214772aa33c0a3ade"
    private const val EXTRA_NAME = "pigo-rootfs-extra-0.1.1-arm64.tar.gz"
    private const val EXTRA_BYTES = 155_831_887L
    private const val EXTRA_SHA = "a37de752751303a68c97d9fe79bb0e6ecc7aad5e17c55cb2dd3acd900ace129d"

    class VerifyError(message: String) : IOException(message)

    data class Result(val version: String, val topLevel: List<String>, val seconds: Long)

    data class Expect(val layer: String, val name: String, val bytes: Long, val sha256: String)

    private data class Candidate(val uri: Uri?, val file: File?, val name: String, val bytes: Long)

    /* ---------------- paths / state ---------------- */

    fun rootfsDir(ctx: Context): File = File(ctx.filesDir, "rootfs")
    fun workspaceDir(ctx: Context): File = File(ctx.filesDir, "workspace")
    fun inboxDir(ctx: Context): File = File(ctx.filesDir, "inbox")
    fun logFile(ctx: Context): File = File(ctx.filesDir, "import.log")

    fun installedVersion(ctx: Context): String? {
        val marker = File(rootfsDir(ctx), ".pigo-version")
        return if (marker.exists()) marker.readText().trim().ifEmpty { null } else null
    }

    fun isInstalled(ctx: Context): Boolean = installedVersion(ctx) != null

    fun availableBytes(ctx: Context): Long = StatFs(ctx.filesDir.absolutePath).availableBytes

    fun topLevel(ctx: Context): List<String> =
        (rootfsDir(ctx).listFiles() ?: emptyArray())
            .filter { !it.name.startsWith(".") }
            .sortedBy { it.name }
            .map { it.name + if (it.isDirectory) "/" else "" }

    /** Appends one line to import.log (and logcat) with a timestamp. */
    fun log(ctx: Context, line: String) {
        Log.i(TAG, line)
        val stamp = SimpleDateFormat("HH:mm:ss", Locale.US).format(Date())
        runCatching { logFile(ctx).appendText("$stamp $line\n") }
    }

    fun clearLog(ctx: Context) {
        runCatching { logFile(ctx).writeText("") }
    }

    /* ---------------- install ---------------- */

    fun expectLayers(): List<Expect> = listOf(
        Expect("core", CORE_NAME, CORE_BYTES, CORE_SHA),
        Expect("extra", EXTRA_NAME, EXTRA_BYTES, EXTRA_SHA),
    )

    /** Reads layer expectations from a manifest when the user supplied one. */
    fun expectsFromManifest(ctx: Context, uri: Uri): List<Expect> {
        val text = ctx.contentResolver.openInputStream(uri)?.use { it.readBytes().toString(Charsets.UTF_8) }
            ?: throw VerifyError("无法读取 manifest")
        val json = org.json.JSONObject(text)
        val names = json.optJSONArray("layers")?.let { arr -> (0 until arr.length()).map { arr.getString(it) } }
            ?: listOf("core", "extra")
        return names.map { key ->
            val o = json.getJSONObject(key)
            Expect(key, o.getString("file"), o.getLong("bytes"), o.getString("sha256"))
        }
    }

    fun install(ctx: Context, uris: List<Uri>, log: (String) -> Unit = { log(ctx, it) }): Result =
        installCandidates(ctx, uris.map { describe(ctx, it) }, log)

    fun installFromInbox(ctx: Context, log: (String) -> Unit = { log(ctx, it) }): Result {
        val dir = inboxDir(ctx)
        val files = (dir.listFiles() ?: emptyArray()).filter { it.isFile }
        if (files.isEmpty()) throw VerifyError("inbox 为空：${dir.absolutePath}")
        return installCandidates(ctx, files.map { Candidate(null, it, it.name, it.length()) }, log)
    }

    private fun installCandidates(ctx: Context, all: List<Candidate>, log: (String) -> Unit): Result {
        val started = System.currentTimeMillis()
        clearLog(ctx)
        if (all.isEmpty()) throw VerifyError("没有选择文件")
        log("已选择 ${all.size} 个文件：" + all.joinToString("、") { "${it.name}(${it.bytes}B)" })

        val manifestPick = all.firstOrNull { it.name.endsWith(".json") }
        val expects = manifestPick?.uri?.let { expectsFromManifest(ctx, it) } ?: expectLayers()

        val available = availableBytes(ctx)
        log("可用空间 ${available shr 20} MiB，预检要求 ${PREFLIGHT_BYTES shr 20} MiB")
        if (available < PREFLIGHT_BYTES) {
            throw VerifyError("空间不足：需要 ${PREFLIGHT_BYTES shr 20} MiB，当前 ${available shr 20} MiB")
        }

        // Staged replace: unpack into rootfs.new, swap only after everything
        // verified. The old tree stays usable if anything fails.
        val root = rootfsDir(ctx)
        val staging = File(ctx.filesDir, "rootfs.new")
        val retired = File(ctx.filesDir, "rootfs.old")
        staging.deleteRecursively()
        retired.deleteRecursively()
        if (!staging.mkdirs()) throw IOException("无法创建 ${staging.absolutePath}")
        log("解包到暂存目录 rootfs.new（workspace 不受影响）")

        for (expect in expects) {
            val pick = all.firstOrNull { it.bytes == expect.bytes }
                ?: throw VerifyError("没有找到 ${expect.layer} 层（期望 ${expect.bytes} 字节）。\n" +
                    "expected ${expect.bytes}\ngot      " + all.joinToString(" / ") { "${it.name}=${it.bytes}" })
            log("匹配到 ${expect.layer} 层：${pick.name}")
            val archive = materialize(ctx, pick, log)
            try {
                verify(archive, expect, pick.name, log)
                val t0 = System.currentTimeMillis()
                unpack(archive, staging, log)
                log("${expect.layer} 解压耗时 ${(System.currentTimeMillis() - t0) / 1000}s")
            } finally {
                archive.delete()
                log("已删除临时包 ${pick.name}")
            }
        }

        File(staging, ".pigo-version").writeText(VERSION)
        // Swap only now: old -> rootfs.old, then new -> rootfs. Any failure restores.
        if (root.exists() && !root.renameTo(retired)) throw IOException("无法移走旧 rootfs")
        if (!staging.renameTo(root)) {
            retired.renameTo(root)
            throw IOException("无法启用新 rootfs，已恢复旧版本")
        }
        retired.deleteRecursively()
        log("已切换到新的 rootfs（旧版本已删除，workspace 未动）")
        val top = topLevel(ctx)
        val secs = (System.currentTimeMillis() - started) / 1000
        log("完成：版 $VERSION，用时 ${secs}s，顶层 " + top.joinToString(" "))
        log("剩余空间 ${availableBytes(ctx) shr 20} MiB")
        return Result(VERSION, top, secs)
    }

    private fun describe(ctx: Context, uri: Uri): Candidate {
        var name = uri.lastPathSegment?.substringAfterLast('/') ?: "unknown"
        var size = -1L
        runCatching {
            ctx.contentResolver.query(uri, null, null, null, null)?.use { c ->
                val ni = c.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                val si = c.getColumnIndex(OpenableColumns.SIZE)
                if (c.moveToFirst()) {
                    if (ni >= 0) c.getString(ni)?.let { name = it }
                    if (si >= 0 && !c.isNull(si)) size = c.getLong(si)
                }
            }
        }
        if (size <= 0) {
            // Some providers omit SIZE; read it the expensive way rather than guess.
            size = runCatching { ctx.contentResolver.openInputStream(uri)?.use { countBytes(it) } ?: -1L }
                .getOrDefault(-1L)
        }
        return Candidate(uri, null, name, size)
    }

    private fun countBytes(input: InputStream): Long {
        var total = 0L
        val buf = ByteArray(1 shl 20)
        while (true) { val n = input.read(buf); if (n <= 0) break; total += n }
        return total
    }

    /** Copies a picked document to a temp file under filesDir. */
    private fun materialize(ctx: Context, pick: Candidate, log: (String) -> Unit): File {
        if (pick.file != null) {
            log("使用 inbox 文件 ${pick.name}")
            return pick.file
        }
        val uri = pick.uri ?: throw VerifyError("没有可读来源：${pick.name}")
        val tmp = File(ctx.filesDir, ".incoming-" + pick.name.replace(Regex("[^A-Za-z0-9._-]"), "_"))
        var total = 0L
        val input = ctx.contentResolver.openInputStream(uri)
            ?: throw VerifyError("无法打开 ${pick.name}（授权可能已失效）")
        input.use { i -> FileOutputStream(tmp).use { o ->
            val buf = ByteArray(1 shl 20)
            while (true) { val n = i.read(buf); if (n <= 0) break; o.write(buf, 0, n); total += n }
        } }
        log("已复制 ${pick.name}：$total 字节")
        return tmp
    }

    private fun verify(archive: File, expect: Expect, picked: String, log: (String) -> Unit) {
        val size = archive.length()
        if (size != expect.bytes) {
            throw VerifyError("$picked 大小不符\nexpected ${expect.bytes}\ngot      $size")
        }
        val digest = MessageDigest.getInstance("SHA-256")
        archive.inputStream().use { input ->
            val buf = ByteArray(1 shl 20)
            while (true) { val n = input.read(buf); if (n <= 0) break; digest.update(buf, 0, n) }
        }
        val got = digest.digest().joinToString("") { "%02x".format(it) }
        if (!got.equals(expect.sha256, ignoreCase = true)) {
            throw VerifyError("$picked sha256 不符\nexpected ${expect.sha256}\ngot      $got")
        }
        log("${expect.layer} 校验通过 $got")
    }

    /** Streams gzip | tar into [root], rejecting absolute and ".." members. */
    internal fun unpack(archive: File, root: File, log: (String) -> Unit) {
        val base: Path = root.toPath().toAbsolutePath().normalize()
        var files = 0; var dirs = 0; var links = 0
        GZIPInputStream(archive.inputStream().buffered(), 1 shl 20).use { gz ->
            TarArchiveInputStream(gz).use { tar ->
                while (true) {
                    val entry = tar.nextEntry ?: break
                    val name = entry.name.trim().removePrefix("./")
                    if (name.isEmpty() || name == ".") continue
                    if (name.startsWith("/") || name.split('/').any { it == ".." }) {
                        throw VerifyError("拒绝不安全路径：$name")
                    }
                    val target = base.resolve(name).normalize()
                    if (!target.startsWith(base)) throw VerifyError("拒绝越界路径：$name")
                    when {
                        entry.isSymbolicLink -> {
                            Files.deleteIfExists(target)
                            target.parent?.let { Files.createDirectories(it) }
                            Files.createSymbolicLink(target, Paths.get(entry.linkName))
                            links++
                        }
                        entry.isDirectory -> { Files.createDirectories(target); dirs++ }
                        else -> {
                            target.parent?.let { Files.createDirectories(it) }
                            Files.deleteIfExists(target)
                            Files.newOutputStream(target).use { out -> tar.copyTo(out) }
                            applyMode(target, entry.mode)
                            files++
                        }
                    }
                }
            }
        }
        log("解包：$files 文件 / $dirs 目录 / $links 符号链接")
    }

    private fun applyMode(path: Path, mode: Int) {
        if (mode and 0b001_000_000 == 0) return
        try {
            val perms = HashSet<java.nio.file.attribute.PosixFilePermission>()
            val map = listOf(
                0b100_000_000 to java.nio.file.attribute.PosixFilePermission.OWNER_READ,
                0b010_000_000 to java.nio.file.attribute.PosixFilePermission.OWNER_WRITE,
                0b001_000_000 to java.nio.file.attribute.PosixFilePermission.OWNER_EXECUTE,
                0b000_100_000 to java.nio.file.attribute.PosixFilePermission.GROUP_READ,
                0b000_010_000 to java.nio.file.attribute.PosixFilePermission.GROUP_WRITE,
                0b000_001_000 to java.nio.file.attribute.PosixFilePermission.GROUP_EXECUTE,
                0b000_000_100 to java.nio.file.attribute.PosixFilePermission.OTHERS_READ,
                0b000_000_010 to java.nio.file.attribute.PosixFilePermission.OTHERS_WRITE,
                0b000_000_001 to java.nio.file.attribute.PosixFilePermission.OTHERS_EXECUTE,
            )
            for ((bit, perm) in map) if (mode and bit != 0) perms += perm
            Files.setPosixFilePermissions(path, perms)
        } catch (_: Exception) {
            // Best effort: a lost mode bit is not worth failing the install.
        }
    }

    @Suppress("unused")
    private fun isDebug(): Boolean = BuildConfigCompat.DEBUG
}

/** Keeps BuildConfig access in one place so unit tests can compile without it. */
internal object BuildConfigCompat {
    val DEBUG: Boolean
        get() = runCatching { dev.pigo.BuildConfig.DEBUG }.getOrDefault(false)
}
