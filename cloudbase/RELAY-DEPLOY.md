# 研伴 1.3.7 助理配对云端中继部署说明

本目录的 `functions/yanbanAuth` 已新增 5 个信箱中继 action：`relay_ping`、`relay_put`、`relay_poll`、`relay_ack`、`relay_claim`。桌面端与助理端都主动通过 HTTPS 连接同一个云函数地址：

```
https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth
```

中继只保存 Noise 端到端加密后的密文字节（`data` 字段），不保存配对码、密钥或明文，帧 10 分钟过期。配对码与端到端加密逻辑仍在桌面端与助理端的 `pairing/wire.rs` 中，云函数只做信箱转发。

## 1. 需要新增的数据库集合

在 CloudBase 控制台 → 数据库 → 新建集合：

| 集合 | 用途 | 建议索引 |
|---|---|---|
| `yanban_relay_frames` | 中继密文帧 + 在线状态（`kind: "frame" \| "presence"`） | `box + kind + from + expire_at_ms`、`expire_at_ms` |

集合权限设置为：

```json
{
  "read": false,
  "write": false
}
```

所有读写都通过云函数管理端完成，客户端不能直连数据库。建议同时给 `expire_at_ms` 配置 TTL 或定时清理（云函数每次 `relay_ping` / `relay_poll` / `relay_claim` 也会顺手清理过期文档）。

## 2. 部署云函数（由小白执行，本任务不实际部署）

```powershell
cd D:\Projects\yanban-latest\cloudbase\functions\yanbanAuth
npm test
npm install --omit=dev
tcb login
tcb functions:deploy yanbanAuth -e horizontal-louse
```

如果 HTTP 触发器尚未创建，在控制台「云函数 → yanbanAuth → 触发管理 → 创建 HTTP 触发器」，路径填 `/yanbanAuth`，并确认最终访问地址与上面一致（以控制台显示为准）。

## 3. 环境变量

中继功能不需要新增环境变量，也不需要登录态；它只接受 32 位十六进制信箱标识（由配对密钥 HMAC 派生）和密文字符串。

## 4. 桌面端配置

- 默认云端地址已内置在桌面端（`pairing/cloud.rs::DEFAULT_RELAY`）。
- 可用环境变量 `YANBAN_RELAY`（运行时）或编译期 `YANBAN_DEFAULT_RELAY` 覆盖默认中继地址。
- 配对页默认选「跨设备中继」并预填云端地址；同机仍可切到「本机直连」走 `127.0.0.1:3472` 备选。
- 助理端调用 `pair` 工具时，把接入指令里的「连接地址」填到 `relay` 参数即可。

## 5. 验证

```powershell
cd cloudbase\functions\yanbanAuth
npm test
```

本地测试覆盖：密文存取、端隔离、ack 删除、在线状态、10 分钟过期与非法参数拒绝。
