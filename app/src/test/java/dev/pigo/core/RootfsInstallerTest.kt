package dev.pigo.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Assume.assumeTrue
import org.junit.Test
import java.io.File
import java.nio.file.Files

/**
 * Guards the unpack contract: symlinks and execute bits survive, and hostile
 * member names are rejected. Runs on the JVM (CI: Linux). The POSIX-specific
 * assertions are skipped where the filesystem cannot represent them (Windows).
 */
class RootfsInstallerTest {

    private fun fixture(name: String): File {
        val url = javaClass.classLoader?.getResource(name) ?: error("fixture $name missing")
        return File(url.toURI())
    }

    private fun tempRoot(): File = Files.createTempDirectory("pigo-unpack").toFile().apply { deleteOnExit() }

    private fun posix(): Boolean = File.separatorChar == '/'

    @Test
    fun unpacksDirectoriesAndFiles() {
        val out = tempRoot()
        RootfsInstaller.unpack(fixture("plain.tar.gz"), out) {}
        assertEquals("hello pigo\n", File(out, "nested/file.txt").readText())
        assertTrue(File(out, "bin/run.sh").isFile)
    }

    @Test
    fun preservesSymlinkTarget() {
        assumeTrue("symlink creation needs POSIX or developer mode", posix())
        val out = tempRoot()
        RootfsInstaller.unpack(fixture("good.tar.gz"), out) {}
        val link = File(out, "link").toPath()
        assertTrue("expected a symlink at link", Files.isSymbolicLink(link))
        assertEquals("nested/file.txt", Files.readSymbolicLink(link).toString())
    }

    @Test
    fun keepsExecutableBit() {
        assumeTrue("POSIX permissions only", posix())
        val out = tempRoot()
        RootfsInstaller.unpack(fixture("good.tar.gz"), out) {}
        assertTrue("bin/run.sh should be executable", Files.isExecutable(File(out, "bin/run.sh").toPath()))
        assertFalse("nested/file.txt should not be executable", Files.isExecutable(File(out, "nested/file.txt").toPath()))
    }

    @Test
    fun rejectsPathTraversal() {
        val out = tempRoot()
        try {
            RootfsInstaller.unpack(fixture("evil.tar.gz"), out) {}
            fail("expected the traversal member to be rejected")
        } catch (e: RootfsInstaller.VerifyError) {
            assertTrue("message should say rejected: ${e.message}", e.message?.contains("拒绝") == true)
        }
        assertFalse("nothing may be written outside the root", File(out.parentFile, "escape.txt").exists())
    }
}
