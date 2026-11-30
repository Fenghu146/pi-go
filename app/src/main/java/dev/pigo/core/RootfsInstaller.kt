package dev.pigo.core

import android.content.Context
import android.net.Uri
import android.os.StatFs
import android.provider.OpenableColumns
import com.github.luben.zstd.ZstdInputStream
import org.apache.commons.compress.archivers.tar.TarArchiveInputStream
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.nio.file.Files
import java.nio.file.LinkOption
import java.nio.file.Path
import java.security.MessageDigest

/**
 * Sideloaded rootfs install: verify, then unpack, one layer at a time.
 *
 * The user picks core and extra with the system file picker (SAF), so the app
 * needs no storage permission at all. Each layer is copied to a temp file while
 * its sha256 is computed, verified against the manifest (or the pinned
 * constants when no manifest was supplied), unpacked streamingly and only then
 * deleted — that keeps the disk peak at one archive plus its contents.
 */
object RootfsInstaller {

    /** Space precheck. One archive + its unpacked layer must fit. */
    const val PREFLIGHT_BYTES = 1_200_000_000L

    const val CORE_NAME = "pigo-rootfs-core-0.1.0-arm64.tar.zst"
    const val EXTRA_NAME = "pigo-rootfs-extra-0.1.0-arm64.tar.zst"
    const val MANIFEST_NAME = "pigo-rootfs-0.1.0-manifest.json"

    private const val CORE_BYTES = 97_143_929L
    private const val CORE_SHA = "786e2f7220d46fa3a984b47dc207904925fcdae44fc3311ee0fa1b0fa78982e7"
    private const val EXTRA_BYTES = 106_486_545L
    private const val EXTRA_SHA = "19b6f1a4a9188b609a44d4e2540951cf576317421081be475c845c6d687a414c"

    class VerifyError(message: String) : IOException(message)

    fun rootfsDir(ctx: Context): File = File(ctx.filesDir, "rootfs")

    fun workspaceDir(ctx: Context): File = File(ctx.filesDir, "workspace")

    fun installedVersion(ctx: Context): String? {
        val marker = File(rootfsDir(ctx), ".pigo-version")
        return if (marker.exists()) marker.readText().trim().ifEmpty { null } else null
    }

    fun isInstalled(ctx: Context): Boolean = installedVersion(ctx) != null

    fun availableBytes(ctx: Context): Long = StatFs(ctx.filesDir.absolutePath).availableBytes

    data class Result(val version: String, val topLevel: List<String>)

    /** Expected values for one layer, from the manifest when present. */
    private data class Expect(val name: String, val bytes: Long, val sha256: String)

    private data class Picked(val uri: Uri, val name: String, val bytes: Long)

    fun install(ctx: Context, uris: List<Uri>, log: (String) -> Unit): Result {
        if (uris.isEmpty()) throw VerifyError("没有选择文件")
        val picked = uris.map { describe(ctx, it) }
        log("已选择 " + picked.joinToString("、") { it.name })

        val manifest = picked.firstOrNull { it.name.endsWith(".json") }
        val expects = manifest?.let { readManifest(ctx, it) }
            ?: listOf(Expect(CORE_NAME, CORE_BYTES, CORE_SHA), Expect(EXTRA_NAME, EXTRA_BYTES, EXTRA_SHA))

        val available = availableBytes(ctx)
        log("可用空间 ${available / (1 shl 20)} MiB（预检要求 ${PREFLIGHT_BYTES / (1 shl 20)} MiB）")
        if (available < PREFLIGHT_BYTES) {
            throw VerifyError("空间不足：需要至少 ${PREFLIGHT_BYTES / (1 shl 20)} MiB，当前 ${available / (1 shl 20)} MiB")
        }

        val root = rootfsDir(ctx)
        if (root.exists()) root.deleteRecursively()
        if (!root.mkdirs()) throw IOException("无法创建 ${root.absolutePath}")

        for (expect in expects) {
            val layer = match(picked, expect.name)
            log("开始处理 ${expect.name}")
            val archive = copyAndHash(ctx, layer, root, log)
            try {
                verify(archive, expect, layer.name)
                log("校验通过 ${expect.name}")
                unpack(archive, root, log)
                log("解压完成 ${expect.name}")
            } finally {
                archive.delete()
                log("已删除临时包 ${expect.name}")
            }
        }

        val version = "0.1.0"
        File(root, ".pigo-version").writeText(version)
        val top = (root.listFiles() ?: emptyArray())
            .filter { !it.name.startsWith(".") }
            .sortedBy { it.name }
            .map { it.name + if (it.isDirectory) "/" else "" }
        log("rootfs 顶层：" + top.joinToString(" "))
        return Result(version, top)
    }

    private fun describe(ctx: Context, uri: Uri): Picked {
        var name = uri.lastPathSegment ?: "unknown"
        var size = -1L
        ctx.contentResolver.query(uri, null, null, null, null)?.use { c ->
            val nameIdx = c.getColumnIndex(OpenableColumns.DISPLAY_NAME)
            val sizeIdx = c.getColumnIndex(OpenableColumns.SIZE)
            if (c.moveToFirst()) {
                if (nameIdx >= 0) c.getString(nameIdx)?.let { name = it }
                if (sizeIdx >= 0 && !c.isNull(sizeIdx)) size = c.getLong(sizeIdx)
            }
        }
        return Picked(uri, name, size)
    }

    private fun match(picked: List<Picked>, want: String): Picked =
        picked.firstOrNull { it.name == want }
            ?: picked.firstOrNull { it.name.contains(want.removeSuffix(".tar.zst")) }
            ?: throw VerifyError("没有找到 $want")

    private fun readManifest(ctx: Context, picked: Picked): List<Expect> {
        val text = ctx.contentResolver.openInputStream(picked.uri)?.use { it.readBytes().toString(Charsets.UTF_8) }
            ?: throw VerifyError("无法读取 manifest")
        val json = org.json.JSONObject(text)
        val out = ArrayList<Expect>()
        for (key in json.optJSONArray("layers")?.let { arr -> (0 until arr.length()).map { arr.getString(it) } }
            ?: listOf("core", "extra")) {
            val o = json.getJSONObject(key)
            out += Expect(o.getString("file"), o.getLong("bytes"), o.getString("sha256"))
        }
        return out
    }

    /** Streams the picked document to a temp file, hashing as it goes. */
    private fun copyAndHash(ctx: Context, picked: Picked, root: File, log: (String) -> Unit): File {
        val tmp = File(root.parentFile, ".incoming-" + picked.name.replace(Regex("[^A-Za-z0-9._-]"), "_"))
        val digest = MessageDigest.getInstance("SHA-256")
        var total = 0L
        ctx.contentResolver.openInputStream(picked.uri)?.use { input ->
            FileOutputStream(tmp).use { out ->
                val buf = ByteArray(1 shl 20)
                while (true) {
                    val n = input.read(buf)
                    if (n <= 0) break
                    digest.update(buf, 0, n)
                    out.write(buf, 0, n)
                    total += n
                }
            }
        } ?: throw VerifyError("无法打开 ${picked.name}")
        log("已复制 ${picked.name}：$total 字节")
        tmp.setLastModified(System.currentTimeMillis())
        return tmp
    }

    private fun verify(archive: File, expect: Expect, pickedName: String) {
        if (archive.length() != expect.bytes) {
            throw VerifyError("${expect.name} 大小不符\nexpected ${expect.bytes}\ngot      ${archive.length()}")
        }
        val digest = MessageDigest.getInstance("SHA-256")
        archive.inputStream().use { input ->
            val buf = ByteArray(1 shl 20)
            while (true) { val n = input.read(buf); if (n <= 0) break; digest.update(buf, 0, n) }
        }
        val got = digest.digest().joinToString("") { "%02x".format(it) }
        if (!got.equals(expect.sha256, ignoreCase = true)) {
            throw VerifyError("${pickedName} sha256 不符\nexpected ${expect.sha256}\ngot      $got")
        }
    }

    /** Streams zstd | tar into [root], rejecting absolute and ".." members. */
    private fun unpack(archive: File, root: File, log: (String) -> Unit) {
        val base: Path = root.toPath().toAbsolutePath().normalize()
        var files = 0
        var dirs = 0
        var links = 0
        ZstdInputStream(archive.inputStream().buffered()).use { zstd ->
            TarArchiveInputStream(zstd).use { tar ->
                while (true) {
                    val entry = tar.nextEntry ?: break
                    val name = entry.name.trim().removePrefix("./")
                    if (name.isEmpty() || name == ".") continue
                    if (name.startsWith("/") || name.split('/').any { it == ".." }) {
                        throw VerifyError("拒绝不安全路径：$name")
                    }
                    val target: Path = base.resolve(name).normalize()
                    if (!target.startsWith(base)) throw VerifyError("拒绝越界路径：$name")

                    when {
                        entry.isSymbolicLink -> {
                            val linkTarget = entry.linkName
                            Files.deleteIfExists(target)
                            target.parent?.let { Files.createDirectories(it) }
                            Files.createSymbolicLink(target, java.nio.file.Paths.get(linkTarget))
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
            // Best effort: a wrong mode is not worth failing the install over.
        }
    }

    fun topLevel(ctx: Context): List<String> =
        (rootfsDir(ctx).listFiles() ?: emptyArray())
            .filter { !it.name.startsWith(".") }
            .sortedBy { it.name }
            .map { it.name + if (it.isDirectory) "/" else "" }

    @Suppress("unused")
    private fun existsNoFollow(p: Path): Boolean = Files.exists(p, LinkOption.NOFOLLOW_LINKS)
}
