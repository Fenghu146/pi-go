package dev.pigo.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.File
import java.nio.file.Files

class SandboxPathsTest {

    @Test
    fun cleanNormalisesInsideRoot() {
        assertEquals("/workspace/a/b", SandboxPaths.clean("/workspace//a/./b/", "/workspace"))
        assertEquals("/workspace", SandboxPaths.clean("/workspace", "/workspace"))
    }

    @Test
    fun cleanRejectsHostileInput() {
        val cases = listOf(
            "", "workspace/x", "/workspace/a\u0000b", "/workspace/../../etc/passwd",
            "/etc/passwd", "/workspace-evil/x", "/workspace/a\u001bb",
            "/workspace/a\u2028b", "/workspace/a\u202eb", "/workspace/a\u200bb",
            "/workspace/a\\b",
        )
        for (case in cases) {
            try {
                SandboxPaths.clean(case, "/workspace")
                fail("accepted hostile path: $case")
            } catch (expected: SandboxPaths.Rejected) {
                // ok
            }
        }
    }

    @Test
    fun resolveFollowsSymlinkInsideRoot() {
        val root = Files.createTempDirectory("pigo").toFile()
        val ws = File(root, "workspace").apply { mkdirs() }
        File(ws, "real").mkdirs()
        File(ws, "real/file").writeText("x")
        Files.createSymbolicLink(File(ws, "link").toPath(), File("real").toPath())
        val got = SandboxPaths.resolve(File(ws, "link/file").path, ws.path)
        assertEquals(File(ws, "real/file").path, got)
    }

    @Test
    fun resolveRejectsEscapingSymlink() {
        val root = Files.createTempDirectory("pigo").toFile()
        val ws = File(root, "workspace").apply { mkdirs() }
        val outside = File(root, "outside").apply { mkdirs() }
        File(outside, "secret").writeText("x")
        Files.createSymbolicLink(File(ws, "escape").toPath(), outside.toPath())
        try {
            SandboxPaths.resolve(File(ws, "escape/secret").path, ws.path)
            fail("followed escaping symlink")
        } catch (expected: SandboxPaths.Rejected) {
            assertTrue(expected.message!!.contains("escapes"))
        }
    }

    @Test
    fun resolveRejectsDanglingSymlink() {
        val ws = Files.createTempDirectory("pigo").toFile()
        Files.createSymbolicLink(File(ws, "dangling").toPath(), File(ws, "gone").toPath())
        try {
            SandboxPaths.resolve(File(ws, "dangling").path, ws.path)
            fail("followed dangling symlink")
        } catch (expected: SandboxPaths.Rejected) {
            assertTrue(expected.message!!.contains("missing"))
        }
    }

    @Test
    fun inboxTargetNeverOverwrites() {
        val inbox = Files.createTempDirectory("pigo-inbox").toFile()
        val first = SandboxPaths.inboxTarget(inbox.path, "note.txt")
        first.writeText("a")
        val second = SandboxPaths.inboxTarget(inbox.path, "note.txt")
        assertEquals("note-1.txt", second.name)
        val weird = SandboxPaths.inboxTarget(inbox.path, "../../etc/passwd")
        assertTrue(weird.parentFile == inbox)
    }
}
