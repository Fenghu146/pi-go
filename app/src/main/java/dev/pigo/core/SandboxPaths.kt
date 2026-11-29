package dev.pigo.core

import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.nio.file.LinkOption
import java.nio.file.Path
import java.nio.file.Paths

/**
 * Host-side half of Pi-go's path contract.
 *
 * Mirrors api/internal/pathguard: the same rules are enforced twice so neither
 * the Kotlin importer nor the Go control plane can be tricked into leaving an
 * allowed root. Rules: no NUL, no control characters, no Unicode format
 * characters (zero-width / bidi / U+2028 / U+2029), no `..`, absolute paths
 * only, and every symlink hop must stay inside the root.
 */
object SandboxPaths {

    const val MAX_DEPTH = 64

    class Rejected(message: String) : IOException(message)

    /** Lexical check: returns the cleaned absolute path under [roots]. */
    fun clean(path: String, vararg roots: String): String {
        if (path.isEmpty()) throw Rejected("empty path")
        if (path.indexOf('\u0000') >= 0) throw Rejected("NUL byte in path")
        path.forEach { ch ->
            if (ch.code < 0x20 || ch.code == 0x7f) throw Rejected("control character in path")
            if (Character.getType(ch) == Character.FORMAT.toInt()) throw Rejected("format character in path")
            if (ch == '\u2028' || ch == '\u2029') throw Rejected("line separator in path")
        }
        if (!path.startsWith("/")) throw Rejected("path must be absolute")
        val segments = path.split('/').filter { it.isNotEmpty() && it != "." }
        if (segments.size > MAX_DEPTH) throw Rejected("path too deep")
        if (segments.any { it == ".." }) throw Rejected("path escapes root: $path")
        if (segments.any { it.contains('\\') }) throw Rejected("invalid segment in $path")
        val normalized = "/" + segments.joinToString("/")
        if (!underAny(normalized, roots)) throw Rejected("path escapes root: $path")
        return normalized
    }

    /**
     * Filesystem check: walks each segment with NOFOLLOW_LINKS, follows
     * symlinks only when their target stays inside [roots], rejects dangling
     * links, and re-verifies the canonical result.
     */
    fun resolve(path: String, vararg roots: String): String {
        val cleaned = clean(path, *roots)
        val canonical = walk(Paths.get(cleaned), roots.toList(), 0)
        if (!underAny(canonical, roots)) {
            throw Rejected("symlink escapes root: $path -> $canonical")
        }
        return canonical
    }

    private fun walk(start: Path, roots: List<String>, depth: Int): String {
        if (depth > MAX_DEPTH) throw Rejected("too many symlink hops")
        var current: Path = Paths.get("/")
        for (segment in start.toString().split('/').filter { it.isNotEmpty() }) {
            current = current.resolve(segment)
            val attrs = try {
                Files.readAttributes(
                    current, java.nio.file.attribute.BasicFileAttributes::class.java,
                    LinkOption.NOFOLLOW_LINKS,
                )
            } catch (missing: java.nio.file.NoSuchFileException) {
                // Missing tail is fine for writes as long as it is lexical-safe.
                val tail = current.toString()
                if (!underAny(tail, roots.toTypedArray())) throw Rejected("path escapes root: $tail")
                return tail
            }
            if (!attrs.isSymbolicLink) continue
            val target = Files.readSymbolicLink(current)
            val resolvedTarget = if (target.isAbsolute) target.normalize()
            else current.parent.resolve(target).normalize()
            if (!Files.exists(resolvedTarget, LinkOption.NOFOLLOW_LINKS)) {
                throw Rejected("symlink target missing: $current -> $resolvedTarget")
            }
            current = Paths.get(walk(resolvedTarget, roots, depth + 1))
        }
        return current.toString()
    }

    fun underAny(path: String, roots: Collection<String>): Boolean =
        roots.any { root ->
            val cleanRoot = root.trimEnd('/').ifEmpty { "/" }
            path == cleanRoot || path.startsWith("$cleanRoot/")
        }

    private fun underAny(path: String, roots: Array<out String>): Boolean =
        underAny(path, roots.toList())

    /** Copies [source] into [inbox] under a unique name; returns the new file. */
    fun inboxTarget(inbox: String, displayName: String): File {
        val safe = displayName.replace(Regex("[^A-Za-z0-9._-]"), "_").take(96).ifEmpty { "file" }
        val dir = File(inbox)
        if (!dir.exists() && !dir.mkdirs()) throw Rejected("cannot create inbox: $inbox")
        var candidate = File(dir, safe)
        var index = 1
        while (candidate.exists()) {
            val dot = safe.lastIndexOf('.')
            val stem = if (dot > 0) safe.substring(0, dot) else safe
            val ext = if (dot > 0) safe.substring(dot) else ""
            candidate = File(dir, "$stem-$index$ext")
            index++
        }
        return candidate
    }
}
