# 编排器机制来源与许可证声明

研伴的多 Agent 编排器（Run → Task → Dispatch、一句话拆解 DAG、并行派发、
验收标准与汇总报告）在机制层面参考了以下开源项目，均为 Rust 重实现，未复制其源代码：

- **agency-orchestrator**（jnMetaCode/agency-orchestrator）
  - 项目地址：https://github.com/jnMetaCode/agency-orchestrator
  - 许可证：Apache License 2.0
  - 参考内容：一句话自动组队、DAG 并行派发、验收标准交付机制。
- **agency-agents-zh**（专家库数据包）
  - 项目地址：https://github.com/MrChen0210/agency-agents-zh
  - 许可证：MIT License（原始英文版作者 Michael Sitarzewski，中文本地化 jnMetaCode）
  - 声明文件：`crates/yanban-core/data/agency-agents-zh/LICENSE`
  - 专家模板中的经历、工具和服务描述不构成当前环境的事实或授权；运行时只依据实际输入和已接通工具工作。

本项目自身代码为 PolyForm Noncommercial License 1.0.0（`PolyForm-Noncommercial-1.0.0`，见根目录 `LICENSE` 与工作区 `Cargo.toml` 的 workspace license）。
