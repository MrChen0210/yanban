import java.io.File
import org.apache.tools.ant.taskdefs.condition.Os
import org.gradle.api.DefaultTask
import org.gradle.api.GradleException
import org.gradle.api.logging.LogLevel
import org.gradle.api.tasks.Input
import org.gradle.api.tasks.TaskAction
import javax.inject.Inject
import org.gradle.process.ExecOperations

abstract class BuildTask : DefaultTask() {
    @get:Inject
    abstract val execOperations: ExecOperations

    @Input
    var rootDirRel: String? = null
    @Input
    var projectDir: String? = null
    @Input
    var target: String? = null
    @Input
    var release: Boolean? = null

    @TaskAction
    fun assemble() {
        val executable = """node""";
        try {
            runTauriCli(executable)
        } catch (e: Exception) {
            if (Os.isFamily(Os.FAMILY_WINDOWS)) {
                // Try different Windows-specific extensions
                val fallbacks = listOf(
                    "$executable.exe",
                    "$executable.cmd",
                    "$executable.bat",
                )

                var lastException: Exception = e
                for (fallback in fallbacks) {
                    try {
                        runTauriCli(fallback)
                        return
                    } catch (fallbackException: Exception) {
                        lastException = fallbackException
                    }
                }
                throw lastException
            } else {
                throw e;
            }
        }
    }

    /**
     * Resolve the @tauri-apps/cli `tauri.js` entrypoint dynamically instead of
     * relying on a machine-specific absolute path. Order:
     *   a) YANBAN_TAURI_CLI_JS (explicit override),
     *   b) local node_modules walking up from the project dir (<= 6 levels),
     *   c) npx cache (_npx), newest first,
     *   d) global npm install locations.
     * Throws a clear GradleException when nothing is found.
     */
    fun resolveTauriCli(): File {
        // (a) explicit override
        val env = System.getenv("YANBAN_TAURI_CLI_JS")
        if (!env.isNullOrBlank()) {
            val f = File(env)
            if (f.isFile) return f
        }

        // (b) local node_modules up the tree from the project directory
        val base = try {
            File(projectDir ?: ".", rootDirRel ?: ".")
        } catch (e: Exception) {
            File(".")
        }
        var dir: File? = base.absoluteFile
        var levels = 0
        while (dir != null && levels <= 6) {
            val candidate = File(dir, "node_modules/@tauri-apps/cli/tauri.js")
            if (candidate.isFile) return candidate
            dir = dir.parentFile
            levels++
        }

        // (c) npx cache directories
        val home = System.getProperty("user.home")
        val localAppData = System.getenv("LOCALAPPDATA")
        val appData = System.getenv("APPDATA")
        val npxRoots = listOfNotNull(
            localAppData?.let { File(it, "npm-cache/_npx") },
            appData?.let { File(it, "npm-cache/_npx") },
            home?.let { File(it, ".npm/_npx") },
        )
        val npxHits = mutableListOf<File>()
        for (root in npxRoots) {
            if (root.isDirectory) {
                root.listFiles()?.forEach { sub ->
                    val candidate = File(sub, "node_modules/@tauri-apps/cli/tauri.js")
                    if (candidate.isFile) npxHits.add(candidate)
                }
            }
        }
        if (npxHits.isNotEmpty()) {
            return npxHits.maxByOrNull { it.lastModified() }!!
        }

        // (d) global npm install locations
        val globalCandidates = listOfNotNull(
            appData?.let { File(it, "npm/node_modules/@tauri-apps/cli/tauri.js") },
            home?.let { File(it, ".npm-global/lib/node_modules/@tauri-apps/cli/tauri.js") },
            File("/usr/local/lib/node_modules/@tauri-apps/cli/tauri.js"),
            File("/usr/lib/node_modules/@tauri-apps/cli/tauri.js"),
        )
        globalCandidates.firstOrNull { it.isFile }?.let { return it }

        // (e) fail with an actionable message
        throw GradleException(
            "找不到 @tauri-apps/cli 的 tauri.js。请设置环境变量 YANBAN_TAURI_CLI_JS " +
                "指向该文件，或运行 `npm install -g @tauri-apps/cli@2.13.1` 后重试。"
        )
    }

    fun runTauriCli(executable: String) {
        val rootDirRel = rootDirRel ?: throw GradleException("rootDirRel cannot be null")
        val target = target ?: throw GradleException("target cannot be null")
        val release = release ?: throw GradleException("release cannot be null")
        val cli = resolveTauriCli()
        val args = listOf(cli.absolutePath, "android", "android-studio-script")

        execOperations.exec {
            workingDir(File(projectDir, rootDirRel))
            executable(executable)
            args(args)
            if (logger.isEnabled(LogLevel.DEBUG)) {
                args("-vv")
            } else if (logger.isEnabled(LogLevel.INFO)) {
                args("-v")
            }
            if (release) {
                args("--release")
            }
            args(listOf("--target", target))
        }.assertNormalExitValue()
    }
}
