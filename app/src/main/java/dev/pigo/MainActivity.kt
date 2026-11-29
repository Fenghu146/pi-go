package dev.pigo

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import dev.pigo.ui.PiGoRoot

/**
 * Single activity shell. The sandbox host (proot launcher + foreground
 * service) is not wired yet: see ui/SettingsScreen and docs/install.md.
 */
class MainActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        setContent { PiGoRoot() }
    }
}
