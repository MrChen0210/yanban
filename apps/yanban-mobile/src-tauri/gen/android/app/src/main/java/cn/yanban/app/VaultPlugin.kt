package cn.yanban.app

import android.app.Activity
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import app.tauri.annotation.Command
import app.tauri.annotation.InvokeArg
import app.tauri.annotation.TauriPlugin
import app.tauri.plugin.Invoke
import app.tauri.plugin.JSObject
import app.tauri.plugin.Plugin
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

@InvokeArg
class VaultWrite { var data: String = "" }
@InvokeArg
class SourceUrl { var url: String = "" }

// Platform glue only: schema, channel validation and all requests remain in Rust.
@TauriPlugin
class VaultPlugin(private val host: Activity) : Plugin(host) {
    @Command
    fun openUrl(invoke: Invoke) {
        try {
            val url = invoke.parseArgs(SourceUrl::class.java).url
            val uri = android.net.Uri.parse(url)
            if (uri.scheme != "https" || uri.host.isNullOrEmpty() || uri.userInfo != null) { invoke.reject("原文地址无效"); return }
            host.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, uri))
            invoke.resolve()
        } catch (_: Exception) { invoke.reject("无法打开系统浏览器") }
    }
    @Synchronized private fun key(alias: String): SecretKey {
        val store = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }
        (store.getKey(alias, null) as? SecretKey)?.let { return it }
        return KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, "AndroidKeyStore").apply {
            init(KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE).build())
        }.generateKey()
    }
    @Command
    fun read(invoke: Invoke) = readVault(invoke, "yanban-vault-v1", "yanban.channels.v1")
    @Command
    fun readPairing(invoke: Invoke) = readVault(invoke, "yanban-pairing-v1", "yanban.pairing.v1")
    @Command
    fun readAssistant(invoke: Invoke) = readVault(invoke, "yanban-assistant-v1", "yanban.assistant.v1")
    private fun readVault(invoke: Invoke, store: String, alias: String) {
        try {
            val prefs = host.getSharedPreferences(store, Activity.MODE_PRIVATE)
            val ciphertext = prefs.getString("ciphertext", null)
            val data = if (ciphertext == null) "" else {
                val iv = Base64.decode(prefs.getString("iv", ""), Base64.NO_WRAP)
                Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.DECRYPT_MODE, key(alias), GCMParameterSpec(128, iv)) }
                    .doFinal(Base64.decode(ciphertext, Base64.NO_WRAP)).toString(Charsets.UTF_8)
            }
            val result = JSObject()
            result.put("data", data)
            invoke.resolve(result)
        } catch (_: Exception) { invoke.reject("无法解锁系统凭据存储") }
    }
    @Command
    fun write(invoke: Invoke) = writeVault(invoke, "yanban-vault-v1", "yanban.channels.v1")
    @Command
    fun writePairing(invoke: Invoke) = writeVault(invoke, "yanban-pairing-v1", "yanban.pairing.v1")
    @Command
    fun writeAssistant(invoke: Invoke) = writeVault(invoke, "yanban-assistant-v1", "yanban.assistant.v1")
    private fun writeVault(invoke: Invoke, store: String, alias: String) {
        try {
            val data = invoke.parseArgs(VaultWrite::class.java).data
            val cipher = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key(alias)) }
            val encrypted = cipher.doFinal(data.toByteArray(Charsets.UTF_8))
            val ok = host.getSharedPreferences(store, Activity.MODE_PRIVATE).edit()
                .putString("iv", Base64.encodeToString(cipher.iv, Base64.NO_WRAP))
                .putString("ciphertext", Base64.encodeToString(encrypted, Base64.NO_WRAP)).commit()
            if (ok) invoke.resolve() else invoke.reject("凭据保存失败")
        } catch (_: Exception) { invoke.reject("凭据保存失败") }
    }
}
