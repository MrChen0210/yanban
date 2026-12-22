# VoxCPM2 语音推理引擎（随包目录）

本目录存放官方 llama.cpp-omni 源码构建的 `voxcpm2-cli.exe` 及运行所需动态库。
应用启动时 `voice_engine::find_cli` 会按「环境变量 `YANBAN_VOXCPM2_CLI` → 应用数据目录
`voice-models` / `voice-engine` → 程序目录 / 程序目录 `voice-engine`」真实查找；安装包
通过 `tauri.conf.json` 的 `voice-engine/*` resources 与 `apps/yanban-setup` 载荷一并安装到
安装目录 `voice-engine/`。

## 文件清单

| 文件 | 字节 |
| --- | ---: |
| voxcpm2-cli.exe | 269312 |
| ggml-base.dll | 640000 |
| ggml-cpu.dll | 889344 |
| ggml.dll | 67072 |
| llama-common.dll | 3604480 |
| llama.dll | 2509824 |

## 来源与授权

- `voxcpm2-cli.exe` 由任务18C 从官方 llama.cpp-omni 源码（https://github.com/tc-mb/llama.cpp-omni ）Release 配置构建，未修改推理行为；构建时仅为 MSVC/Windows 补齐上游 `llama-mmap.h` 的 `<string>` 与 `llama-moe-slot.cpp` 的 Windows `iovec/pread` 分支。
- llama.cpp-omni 及其 GGML 组件遵循上游 MIT 许可；随包分发保留上游版权与许可声明。VoxCPM2 模型权重不在此目录、不塞安装包，由用户在应用内按需下载并校验 SHA256。
- 若引擎缺失，应用如实回退 Windows 系统语音（SAPI）并在界面标注，绝不冒充 VoxCPM2。
