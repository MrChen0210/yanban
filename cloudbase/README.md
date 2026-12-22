# 研伴 CloudBase 账号与同步部署说明

本目录是任务 12 的云端源码，环境目标为腾讯云 CloudBase `horizontal-louse`（上海地域 ap-shanghai，体验版）。代码已在仓库内，**云函数部署、小程序真机扫码、另一台电脑同步、验证邮件真实送达需要在平台侧完成后才算验证通过**。本机无 tcb CLI、无平台登录凭据时不会假装部署成功。

## 1. 目录结构

```
cloudbase/
  functions/
    yanbanAuth/           # Node 云函数（桌面 HTTP 触发器 + 小程序 callFunction）
      index.js
      lib/
        service.js        # 账号/微信 scene/资料/邮箱/记忆同步全部业务逻辑
        cloud_store.js    # CloudBase 数据库与云存储适配
        hasher.js         # Argon2id 哈希/校验（hash-wasm）
        mailer.js         # SMTP 验证邮件（未配置则明确报错）
        util.js
      test/               # 云函数本地测试（node --test，不依赖云环境）
  miniprogram/            # 小程序确认页源码（AppID/环境 ID 为占位配置）
```

## 2. 数据库集合与索引

在 CloudBase 控制台 → 数据库创建以下集合（权限均设为「仅管理端可读写」，客户端不可直接访问）：

| 集合 | 用途 | 建议索引 |
|---|---|---|
| `yanban_users` | 用户表：openid / 账号 / 密码哈希 / 昵称 / 头像引用 / 邮箱验证状态 / 手机号脱敏 / memory_revision | `account` 唯一（稀疏）、`openid` 唯一（稀疏） |
| `yanban_sessions` | 会话令牌：access/refresh 的 SHA-256 哈希、过期时间 | `refresh_hash` 唯一、`access_expires_at_ms` |
| `yanban_login_scenes` | 微信扫码 scene 状态机 | `expires_at_ms`、`status` |
| `yanban_email_tokens` | 邮箱变更验证令牌（仅存哈希） | `expires_at_ms` |
| `yanban_memories` | 云端记忆（与本地 memories 同构） | `userId + sync_id` 唯一、`userId + revision` |

安全规则（每个集合）：

```json
{
  "read": false,
  "write": false
}
```

所有访问必须经云函数（云函数使用管理端权限）。云存储规则建议同样禁止客户端直读：

```json
{
  "read": false,
  "write": false
}
```

头像存储路径：`avatars/<userId>/avatar.<png|jpg>`，由云函数 `avatar_upload` 写入，用户表只保存 `fileID`（`avatar_ref`）与 SHA-256（`avatar_hash`）。

## 3. 环境变量（云函数配置）

在 CloudBase 控制台 → 云函数 → `yanbanAuth` → 函数配置 → 环境变量填写：

| 变量 | 说明 | 必需 |
|---|---|---|
| `PUBLIC_BASE_URL` | 验证邮件链接前缀，例如 `https://horizontal-louse.service.tcloudbase.com` | 邮件功能必需 |
| `SMTP_HOST` / `SMTP_PORT` | SMTP 服务器与端口（465/587） | 邮件功能必需 |
| `SMTP_USER` / `SMTP_PASSWORD` | SMTP 账号与授权码 | 邮件功能必需 |
| `SMTP_FROM` | 发件人地址 | 邮件功能必需 |
| `SMTP_SECURE` | `true` 使用 TLS（默认 true） | 可选 |

未配置 SMTP 时 `email_request` 返回 `EMAIL_NOT_CONFIGURED`，界面会明确提示「验证邮件发送失败：邮件服务未配置」，不会假装已发送。

> 小程序码生成使用 `cloud.openapi.wxacode.getUnlimited`，要求小程序已绑定当前 CloudBase 环境并在微信侧开通相应权限；若生成失败，云函数返回 `qr_error`，桌面端在二维码区如实显示错误原因。

## 4. 部署命令（平台侧由小白执行）

```powershell
# 安装并登录 CloudBase CLI（本机当前未安装）
npm i -g @cloudbase/cli
tcb login

# 在函数目录安装依赖后再部署
cd cloudbase/functions/yanbanAuth
npm install --omit=dev
tcb functions:deploy yanbanAuth -e horizontal-louse

# 如需以 CLI 创建 HTTP 触发器（也可在控制台操作）
tcb service:create -e horizontal-louse -n yanbanAuth --path /yanbanAuth --function yanbanAuth
```

若 CLI 版本参数有差异，以控制台「云函数 → 触发管理 → 创建 HTTP 触发器」为准。

## 5. HTTP 触发器地址格式

桌面端读取环境变量 `YANBAN_AUTH_ENDPOINT`（或数据目录下 `auth-endpoint.txt` 的第一行）：

```
https://horizontal-louse.service.tcloudbase.com/yanbanAuth
```

控制台会给出类似 `https://<envId>-<随机串>.ap-shanghai.app.tcloudbase.com/yanbanAuth` 的地址，**以控制台显示的实际地址为准**。桌面端请求格式：

```http
POST <YANBAN_AUTH_ENDPOINT>
Content-Type: application/json
Authorization: Bearer <access_token>   # 受保护接口

{ "action": "register", "account": "user01", "password": "********", "nickname": "研伴用户" }
```

返回统一为 `{ "ok": true, "data": {...} }` 或 `{ "ok": false, "error": { "code": "...", "message": "..." } }`。桌面端据 code 区分：账号不存在、密码错误、二维码过期、二维码已用、未部署（HTTP 404）、网络不可达等。

## 6. 小程序绑定与配置

1. 微信公众平台 → 小程序「佳之阳」（改名「研伴AI助手」审核中）→ 开发管理 → 开发设置，取得 AppID。
2. CloudBase 控制台 → 环境 `horizontal-louse` → 概览 → 绑定小程序，选择该 AppID。
3. 用微信开发者工具打开 `cloudbase/miniprogram`：
   - 把 `project.config.json` 中的 `appid` 占位 `wxYOUR_APPID_HERE` 替换为真实 AppID；
   - 把 `app.js` 中的 `YOUR_CLOUD_ENV_ID` 替换为 `horizontal-louse`；
   - 确认 `cloudfunctionRoot` 指向已部署的 `yanbanAuth`；
   - 编译后真机扫码验证。小程序码页面为 `pages/confirm/confirm`，scene 由云函数 `wechat_scene_create` 生成。

**不要**把假 AppID 写进仓库冒充可用；仓库只保留占位配置。

## 7. 云函数本地测试

```powershell
cd cloudbase/functions/yanbanAuth
npm install --no-audit --no-fund
npm test
```

覆盖：Argon2id 注册/登录、令牌只存哈希与 refresh 轮换、scene 状态机（待确认/已确认/已用/过期）、记忆增量与冲突、同步字段白名单、邮箱验证状态机。

## 8. 桌面端配置

启动研伴前设置：

```powershell
$env:YANBAN_AUTH_ENDPOINT = "https://horizontal-louse.service.tcloudbase.com/yanbanAuth"
```

未设置或地址不可达时，登录弹窗、微信二维码区、资料同步都会显示真实错误原因；不会出现假成功。登录成功后 refresh token 只经 Windows DPAPI 保存到本机凭据文件，access token 仅驻留内存。

## 9. 平台侧仍需完成的步骤（未验证项对照）

- [ ] 创建上述 5 个集合与索引，并应用安全规则。
- [ ] 在云函数目录 `npm install --omit=dev` 后部署 `yanbanAuth` 到 `horizontal-louse`。
- [ ] 创建 HTTP 触发器并把实际地址填入桌面端 `YANBAN_AUTH_ENDPOINT`。
- [ ] 绑定小程序 AppID 到 `horizontal-louse`，替换小程序占位配置，真机扫码验证。
- [ ] 配置 SMTP 环境变量并真实收一封验证邮件。
- [ ] 用第二台电脑登录同一账号，验证资料/记忆同步。
