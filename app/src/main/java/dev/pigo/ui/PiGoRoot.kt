package dev.pigo.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Button
import androidx.compose.material3.Divider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.unit.dp
import dev.pigo.core.ControlClient
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONObject

enum class Tab(val label: String) {
    Sessions("会话"),
    Chat("聊天"),
    Terminal("终端"),
    Logs("日志"),
    Settings("设置"),
}

/**
 * Five-page shell: sessions -> chat -> terminal, plus logs and settings.
 * Screens below are skeletons over a working control-plane client; the
 * sandbox host (proot launch, foreground service, rootfs install) is not
 * implemented in this snapshot. See docs/install.md.
 */
@Composable
fun PiGoRoot() {
    val client = remember { ControlClient() }
    var tab by rememberSaveable { mutableStateOf(Tab.Sessions) }
    var activeSession by remember { mutableStateOf("") }

    MaterialTheme {
        Scaffold(
            bottomBar = {
                NavigationBar {
                    Tab.entries.forEach { item ->
                        NavigationBarItem(
                            selected = tab == item,
                            onClick = { tab = item },
                            icon = { Text(item.label.take(1)) },
                            label = { Text(item.label) },
                        )
                    }
                }
            },
        ) { padding ->
            Column(Modifier.fillMaxSize().padding(padding)) {
                when (tab) {
                    Tab.Sessions -> SessionsScreen(
                        client = client,
                        onOpen = { id -> activeSession = id; tab = Tab.Chat },
                    )
                    Tab.Chat -> ChatScreen(client, activeSession)
                    Tab.Terminal -> Placeholder(
                        "终端",
                        "TODO: WebView + xterm.js attached to tmux (GET /api/term).\n" +
                            "The tmux session name is `pigo`; the control plane answers the " +
                            "terminal capability probes through a real pty.",
                    )
                    Tab.Logs -> LogsScreen(client)
                    Tab.Settings -> SettingsScreen(client)
                }
            }
        }
    }
}

@Composable
private fun SessionsScreen(client: ControlClient, onOpen: (String) -> Unit) {
    var rows by remember { mutableStateOf<List<Pair<String, String>>>(emptyList()) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()

    suspend fun refresh() = withContext(Dispatchers.IO) {
        client.sessions().fold(
            onSuccess = { raw ->
                val list = JSONObject(raw).optJSONArray("sessions")
                val parsed = buildList {
                    for (i in 0 until (list?.length() ?: 0)) {
                        val s = list!!.getJSONObject(i)
                        add(s.optString("id") to "${s.optString("name")} · ${s.optString("state")}")
                    }
                }
                rows = parsed
                error = null
            },
            onFailure = { error = it.message ?: it.toString() },
        )
        Unit
    }

    androidx.compose.runtime.LaunchedEffect(Unit) { refresh() }

    Column(Modifier.fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("Pi-go", style = MaterialTheme.typography.headlineSmall)
        Text(
            "PRoot 不是安全沙箱。这里是会话列表：每个会话 = 一个独立工作目录 + 独立 git 仓库。",
            style = MaterialTheme.typography.bodySmall,
        )
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Button(onClick = { scope.launch { refresh() } }) { Text("刷新") }
            Button(onClick = { /* TODO: create-session sheet (agent/model/permission) */ }) {
                Text("新建（TODO）")
            }
        }
        error?.let { Text("控制面不可达：$it", color = MaterialTheme.colorScheme.error) }
        if (rows.isEmpty() && error == null) {
            Text("还没有会话。控制面在 127.0.0.1:8787。", style = MaterialTheme.typography.bodyMedium)
        }
        LazyColumn(Modifier.fillMaxSize()) {
            items(rows) { (id, label) ->
                Column(Modifier.fillMaxSize().padding(vertical = 8.dp)) {
                    Button(onClick = { onOpen(id) }, enabled = id.isNotEmpty()) { Text(label) }
                    Text(id, style = MaterialTheme.typography.labelSmall)
                    Divider()
                }
            }
        }
    }
}

@Composable
private fun ChatScreen(client: ControlClient, sessionId: String) {
    Column(Modifier.fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("聊天", style = MaterialTheme.typography.headlineSmall)
        if (sessionId.isEmpty()) {
            Text("先在会话列表选择一个会话。")
        } else {
            Text("session: $sessionId", style = MaterialTheme.typography.labelSmall)
        }
        Text(
            "TODO: 事件流（WebSocket /api/sessions/{id}/events）+ 工具卡片 + 输入框/插话/中断。\n" +
                "适配器层已在 Go 侧实现：HeadlessAdapter / PtyAdapter / PiRPCAdapter，" +
                "UI 只消费归一化事件，不需要知道传输方式。",
            style = MaterialTheme.typography.bodyMedium,
        )
        var draft by remember { mutableStateOf("") }
        OutlinedTextField(
            value = draft,
            onValueChange = { draft = it },
            label = { Text("消息（TODO: 发送）") },
            modifier = Modifier.fillMaxSize(),
        )
    }
}

@Composable
private fun LogsScreen(client: ControlClient) {
    var text by remember { mutableStateOf("读取中…") }
    val scope = rememberCoroutineScope()
    androidx.compose.runtime.LaunchedEffect(Unit) {
        withContext(Dispatchers.IO) {
            text = client.logs("sshd", 200).getOrElse { "日志不可用：${it.message}" }
        }
    }
    Column(Modifier.fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("日志", style = MaterialTheme.typography.headlineSmall)
        Button(onClick = {
            scope.launch {
                withContext(Dispatchers.IO) {
                    text = client.logs("sshd", 200).getOrElse { "日志不可用：${it.message}" }
                }
            }
        }) { Text("刷新 sshd 日志") }
        Text(
            text.take(20_000),
            style = MaterialTheme.typography.bodySmall,
            modifier = Modifier.fillMaxSize().verticalScroll(rememberScrollState()),
        )
    }
}

@Composable
private fun SettingsScreen(client: ControlClient) {
    var status by remember { mutableStateOf("") }
    val scope = rememberCoroutineScope()
    Column(
        Modifier.fillMaxSize().padding(16.dp).verticalScroll(rememberScrollState()),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text("设置", style = MaterialTheme.typography.headlineSmall)
        Button(onClick = {
            scope.launch {
                withContext(Dispatchers.IO) {
                    status = client.status().getOrElse { "控制面不可达：${it.message}" }
                }
            }
        }) { Text("读取 /api/status") }
        Text(status.take(8000), style = MaterialTheme.typography.bodySmall)
        Divider()
        Text(
            """
            TODO（本快照未实现）：
            • 首次向导：下载 rootfs core/extra、sha256 校验、解压
            • PRoot 启动器 + 前台服务 + WakeLock + BootReceiver + AlarmManager 兜底
            • 终端页 WebView(xterm.js) 接入 /api/term
            • 插件：来源输入框 + 已装列表 + 启用/停用 + 更新（POST /api/plugins/action）
            • 模型/权限档：每会话绑定（POST /api/sessions/{id}）
            • adb 三条保活命令引导（只展示，不代执行）
            """.trimIndent(),
            style = MaterialTheme.typography.bodySmall,
        )
    }
}

@Composable
private fun Placeholder(title: String, body: String) {
    Column(Modifier.fillMaxSize().padding(16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Text(title, style = MaterialTheme.typography.headlineSmall)
        Text(body, style = MaterialTheme.typography.bodyMedium)
    }
}
