package dev.pigo.core

import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.util.concurrent.TimeUnit

/**
 * Thin client for the Go control plane on 127.0.0.1:8787.
 *
 * Reads need no token; writes (and the event socket) carry the token the host
 * writes into the sandbox at /run/pigo/token. The sandbox itself is started by
 * the host service, which is still a skeleton (docs/install.md).
 */
class ControlClient(
    private val token: String = "",
    private val base: String = "http://127.0.0.1:8787",
) {
    private val http = OkHttpClient.Builder()
        .connectTimeout(3, TimeUnit.SECONDS)
        .readTimeout(20, TimeUnit.SECONDS)
        .build()

    private val json = "application/json; charset=utf-8".toMediaType()

    fun status(): Result<String> = get("/api/status")

    fun sessions(): Result<String> = get("/api/sessions")

    fun logs(unit: String, tail: Int = 200): Result<String> =
        get("/api/logs?name=$unit&tail=$tail")

    fun exec(cmd: String, cwd: String? = null): Result<String> {
        val body = buildString {
            append("{\"cmd\":").append(quote(cmd))
            if (cwd != null) append(",\"cwd\":").append(quote(cwd))
            append("}")
        }.toRequestBody(json)
        return call(Request.Builder().url("$base/api/exec").post(body))
    }

    fun createSession(name: String, agent: String, model: String, permission: String): Result<String> {
        val body = """{"name":${quote(name)},"agent":${quote(agent)},
            "model":${quote(model)},"permission":${quote(permission)}}"""
            .toRequestBody(json)
        return call(Request.Builder().url("$base/api/sessions").post(body))
    }

    private fun get(path: String): Result<String> =
        call(Request.Builder().url(base + path).get())

    private fun call(builder: Request.Builder): Result<String> {
        if (token.isNotEmpty()) builder.header("X-Pigo-Token", token)
        return try {
            http.newCall(builder.build()).execute().use { resp ->
                val text = resp.body?.string().orEmpty()
                if (resp.isSuccessful) Result.success(text)
                else Result.failure(IllegalStateException("HTTP ${resp.code}: $text"))
            }
        } catch (e: Exception) {
            Result.failure(e)
        }
    }

    private fun quote(value: String): String = buildString {
        append('"')
        value.forEach { c ->
            when (c) {
                '"' -> append("\\\"")
                '\\' -> append("\\\\")
                '\n' -> append("\\n")
                '\r' -> append("\\r")
                '\t' -> append("\\t")
                else -> if (c.code < 0x20) append("\\u%04x".format(c.code)) else append(c)
            }
        }
        append('"')
    }
}
