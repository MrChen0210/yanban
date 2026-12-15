package cn.yanban.app

import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.os.Build
import android.provider.Settings
import androidx.core.content.FileProvider
import app.tauri.annotation.Command
import app.tauri.annotation.InvokeArg
import app.tauri.annotation.TauriPlugin
import app.tauri.plugin.Invoke
import app.tauri.plugin.Plugin
import java.io.File

@InvokeArg
class UpdateInstall { var path: String = ""; var version: String = "" }

// Platform adapter only. Rust has already checked the signed manifest and APK hash.
@TauriPlugin
class UpdatePlugin(private val host: Activity) : Plugin(host) {
    @Command
    fun install(invoke: Invoke) {
        try {
            val args = invoke.parseArgs(UpdateInstall::class.java)
            val source = File(args.path).canonicalFile
            require(source.isFile && source.path.startsWith(host.applicationInfo.dataDir + File.separator))
            if (Build.VERSION.SDK_INT >= 26 && !host.packageManager.canRequestPackageInstalls()) {
                host.startActivity(Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + host.packageName)))
                invoke.reject("请在系统中允许研伴安装更新，然后重试")
                return
            }
            val info = host.packageManager.getPackageArchiveInfo(source.path, 0)
            require(info?.packageName == host.packageName && info.versionName == args.version)
            // Retain one previous APK in app-private storage. Android may require uninstall/
            // reinstall for a downgrade; do not claim rollback until the OS confirms it.
            File(host.applicationInfo.sourceDir).copyTo(File(source.parentFile, "previous.apk"), overwrite = true)
            val output = File(host.cacheDir, "updates/candidate.apk")
            output.parentFile?.mkdirs()
            source.copyTo(output, overwrite = true)
            val uri = FileProvider.getUriForFile(host, host.packageName + ".fileprovider", output)
            host.startActivity(Intent(Intent.ACTION_VIEW).setDataAndType(uri, "application/vnd.android.package-archive")
                .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION))
            // The OS owns installation consent. Rust confirms the compiled version on next launch.
            invoke.resolve()
        } catch (_: Exception) { invoke.reject("无法打开系统更新安装器") }
    }
}
