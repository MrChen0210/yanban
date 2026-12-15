//! P1 platform bridge; shared Rust owns policy and state transitions.
use crate::Services;
use serde_json::{json, Value};
use tauri::Manager;
use yanban_core::productivity as p;
fn root(s: &Services) -> Result<std::path::PathBuf, String> {
    let r = crate::updates::data_dir(&s.app)?.join("sandbox");
    std::fs::create_dir_all(&r).map_err(|_| "沙箱不可写")?;
    Ok(r)
}
fn text<'a>(v: &'a Value, k: &str) -> Result<&'a str, String> {
    v[k].as_str().ok_or_else(|| format!("缺少{k}"))
}
fn num(v: &Value, k: &str) -> Result<u64, String> {
    v[k].as_u64().ok_or_else(|| format!("缺少{k}"))
}
#[tauri::command]
pub fn p1_state(s: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(
        json!({"state":s.p1.get()?,"recovered":s.p1.recovered,"sandbox":root(&s)?.to_string_lossy(),"sop":p::sop(),"platform":std::env::consts::OS,"image_channel_available":false}),
    )
}
#[tauri::command]
pub async fn p1_action(
    action: String,
    value: Value,
    s: tauri::State<'_, Services>,
) -> Result<Value, String> {
    let result = match action.as_str() {
        "search" => s.session.search_body(text(&value, "query")?),
        "branch" => Ok(serde_json::to_value(s.session.branch(
            num(&value, "task_id")?,
            num(&value, "message_index")? as usize,
        )?)
        .unwrap()),
        "auto_name" => {
            Ok(serde_json::to_value(s.session.auto_name(num(&value, "task_id")?)?).unwrap())
        }
        "star" => {
            let id = num(&value, "task_id")?;
            let i = num(&value, "message_index")? as usize;
            let t = s.session.thread(id)?;
            let m = t.messages.get(i).ok_or("消息不存在")?;
            s.p1.update(|v| {
                if let Some(index) = v
                    .stars
                    .iter()
                    .position(|a| a.task_id == id && a.message_index == i)
                {
                    v.stars.remove(index);
                } else {
                    v.stars.push(p::Star {
                        task_id: id,
                        message_index: i,
                        sha256: yanban_core::skills::hash(m.text.as_bytes()),
                        excerpt: m.text.chars().take(160).collect(),
                        at_ms: p::now(),
                    });
                }
                v.log("star", &id.to_string(), "updated");
                Ok(json!(v.stars))
            })
        }
        "sop_team" => {
            let id = text(&value, "id")?;
            let team = yanban_core::teams::builtin_teams()
                .into_iter()
                .find(|t| {
                    t.id == if id == "delivery" {
                        "development"
                    } else {
                        "research"
                    }
                })
                .ok_or("SOP专家团不存在")?;
            let catalog = yanban_core::ecosystem::EcosystemStore::from_snapshot(s.eco.snapshot()?)?;
            Ok(json!(s.session.start_team(
                team,
                text(&value, "goal")?.to_string(),
                &catalog
            )?))
        }
        "template_save" => {
            let name = text(&value, "name")?.to_string();
            let body = text(&value, "body")?.to_string();
            s.p1.update(|v| {
                let key = format!("template-{}", p::now());
                v.templates.push(p::Template {
                    id: key,
                    name,
                    body,
                });
                v.log("template_save", "template", "saved");
                Ok(json!(v.templates))
            })
        }
        "template_render" => {
            let vars: std::collections::BTreeMap<String, String> =
                serde_json::from_value(value["vars"].clone()).map_err(|_| "变量须为JSON对象")?;
            let state = s.p1.get()?;
            let t = state
                .templates
                .iter()
                .find(|t| Some(t.id.as_str()) == value["id"].as_str())
                .ok_or("模板不存在")?;
            Ok(json!(p::render_template(&t.body, &vars)?))
        }
        "preview" => p::preview(&root(&s)?, text(&value, "path")?),
        "stage" => s.p1.update(|v| {
            Ok(json!(p::stage(
                v,
                &root(&s)?,
                text(&value, "path")?,
                text(&value, "proposed")?
            )?))
        }),
        "hunk" => s.p1.update(|v| {
            let c = v
                .changes
                .iter_mut()
                .find(|c| Some(c.id.as_str()) == value["id"].as_str())
                .ok_or("Diff不存在")?;
            if c.applied {
                return Err("Diff已提交".into());
            }
            let h = c
                .hunks
                .get_mut(num(&value, "hunk")? as usize)
                .ok_or("差异段不存在")?;
            h.accepted = Some(value["accept"].as_bool().ok_or("请选择接受/拒绝")?);
            Ok(json!(c))
        }),
        "apply" => {
            s.p1.update(|v| Ok(json!(p::apply(v, &root(&s)?, text(&value, "id")?)?)))
        }
        "rollback" => s.p1.update(|v| {
            p::rollback(v, &root(&s)?, text(&value, "id")?)?;
            Ok(json!({"restored":true}))
        }),
        "plan_create" => s.p1.update(|v| {
            let plan = p::new_plan(
                text(&value, "title")?,
                text(&value, "lines")?,
                text(&value, "mode")?,
            )?;
            v.plans.push(plan.clone());
            v.log("plan_create", &plan.id, "saved");
            Ok(json!(plan))
        }),
        "plan_save_dag" => s.p1.update(|v| {
            let mut plan: p::Plan =
                serde_json::from_value(value.clone()).map_err(|_| "DAG格式错误")?;
            p::validate_plan(&plan)?;
            if let Some(old) = v.plans.iter().find(|p| p.id == plan.id) {
                if old.active || old.steps.iter().any(|s| s.task_id.is_some()) {
                    return Err("已有执行记录的DAG不可替换；请重规划或新建".into());
                }
                plan.revision = old.revision + 1;
            }
            for step in &mut plan.steps {
                step.state = "pending".into();
                step.task_id = None;
                step.approved = false;
                step.result.clear();
            }
            plan.active = false;
            v.plans.retain(|p| p.id != plan.id);
            v.plans.push(plan.clone());
            Ok(json!(plan))
        }),
        "plan_start" | "plan_pause" | "plan_approve" | "plan_replan" => s.p1.update(|v| {
            let plan = v
                .plans
                .iter_mut()
                .find(|p| Some(p.id.as_str()) == value["id"].as_str())
                .ok_or("计划不存在")?;
            match action.as_str() {
                "plan_start" => plan.active = true,
                "plan_pause" => plan.active = false,
                "plan_approve" => {
                    let step = plan
                        .steps
                        .iter_mut()
                        .find(|s| Some(s.id.as_str()) == value["step"].as_str())
                        .ok_or("确认步骤不存在")?;
                    step.approved = true;
                }
                _ => p::replan(plan, text(&value, "lines")?)?,
            };
            plan.updated_at_ms = p::now();
            let out = json!(plan);
            let id = plan.id.clone();
            v.log(&action, &id, "saved");
            Ok(out)
        }),
        "knowledge_chunks" => Ok(json!(yanban_core::knowledge::chunks(
            &s.eco.snapshot()?.library
        )?)),
        "knowledge_search" => Ok(json!(yanban_core::knowledge::retrieve(
            &s.eco.snapshot()?.library,
            text(&value, "query")?,
            8,
            value["hierarchical"].as_bool().unwrap_or(true)
        )?)),
        "research" => Ok(json!(
            yanban_core::knowledge::research(text(&value, "query")?).await?
        )),
        "translate_prompt" => Ok(json!(yanban_core::knowledge::translation_prompt(
            text(&value, "text")?,
            text(&value, "target")?
        )?)),
        "image_generate" => {
            Err("当前通道目录没有经过验证的图像生成能力，未发起请求或生成占位图片".into())
        }
        "estimate" => Ok(
            json!({"estimated_tokens":p::estimate(text(&value,"text")?),"source":"本地字数启发式估算，非来源tokenizer"}),
        ),
        "options" => {
            let v: p::Options = serde_json::from_value(value).map_err(|_| "系统设置格式错误")?;
            v.validate()?;
            s.p1.update(|state| {
                state.options = v;
                state.log("options", "local", "saved");
                Ok(json!(state.options))
            })
        }
        "terminal" => {
            let r = p::terminal(&root(&s)?, text(&value, "command")?).await;
            s.p1.log(
                "terminal",
                "sandbox",
                if r.is_ok() {
                    "completed"
                } else {
                    "rejected_or_failed"
                },
            );
            r
        }
        "session_export" => {
            let t = s.session.thread(num(&value, "task_id")?)?;
            Ok(json!({"markdown":p::export_thread(&t),"json":t}))
        }
        "config_export" => Ok(
            json!({"schema_version":1,"settings":s.executor.models.settings.get()?.portable(),"options":s.p1.get()?.options,"templates":s.p1.get()?.templates}),
        ),
        "config_import" => {
            let mut prefs: yanban_core::settings::Settings =
                serde_json::from_value(value["settings"].clone()).map_err(|_| "设置数据无效")?;
            prefs = prefs.portable();
            prefs.revision = s.executor.models.settings.get()?.revision;
            let options: p::Options =
                serde_json::from_value(value["options"].clone()).map_err(|_| "P1设置无效")?;
            let templates: Vec<p::Template> =
                serde_json::from_value(value["templates"].clone()).map_err(|_| "模板无效")?;
            let mut check = s.p1.get()?;
            check.options = options.clone();
            check.templates = templates.clone();
            check.validate()?;
            s.executor.models.settings.save(prefs)?;
            s.p1.update(|v| {
                v.options = options;
                v.templates = templates;
                v.log("config_import", "portable", "saved");
                Ok(json!({"imported":true}))
            })
        }
        "backup" => p::backup(&crate::updates::data_dir(&s.app)?),
        "restore_stage" => {
            p::stage_restore(&crate::updates::data_dir(&s.app)?, &value)?;
            Ok(
                json!({"restart_required":true,"message":"备份已校验，重新启动后恢复；当前数据保留"}),
            )
        }
        "diagnostics" => {
            let snap = s.session.snapshot()?;
            Ok(
                json!({"schema_version":1,"version":yanban_core::VERSION,"os":std::env::consts::OS,"counts":snap.counts,"tasks":snap.tasks.len(),"p1_recovered_from_backup":s.p1.recovered,"proxy_configured":!s.p1.get()?.options.proxy.is_empty(),"audit_events":s.p1.get()?.audit.len(),"telemetry":false,"generated_at_ms":p::now()}),
            )
        }
        _ => Err("未知P1操作".into()),
    };
    if result.is_err() {
        s.p1.log(&action, "request", "failed_or_rejected");
    }
    result
}
pub fn start(app: tauri::AppHandle) {
    tauri::async_runtime::spawn(async move {
        loop {
            tokio::time::sleep(std::time::Duration::from_secs(1)).await;
            let s = app.state::<Services>();
            let Ok(snapshot) = s.session.snapshot() else {
                continue;
            };
            let Ok(current) = s.p1.get() else {
                continue;
            };
            if !current
                .plans
                .iter()
                .any(|p| p.active || p.steps.iter().any(|t| t.state == "running"))
            {
                continue;
            }
            let _ = s.p1.update(|v| {
                for plan in &mut v.plans {
                    for step in &mut plan.steps {
                        if step.state == "running" {
                            if let Some(task) =
                                snapshot.tasks.iter().find(|t| Some(t.id) == step.task_id)
                            {
                                if ["done", "failed", "interrupted", "paused"]
                                    .contains(&task.state.as_str())
                                {
                                    step.state = if task.state == "done" {
                                        "done"
                                    } else {
                                        "failed"
                                    }
                                    .into();
                                    step.result = task.state_label.clone();
                                }
                            } else {
                                step.state = "failed".into();
                                step.result = "任务记录缺失，等待重规划".into();
                            }
                        }
                    }
                    for key in p::ready(plan) {
                        let step = plan.steps.iter_mut().find(|t| t.id == key).unwrap();
                        let prompt = format!(
                            "工作流：{}\n步骤：{}\n{}",
                            plan.title, step.title, step.prompt
                        );
                        match s
                            .executor
                            .submit_plan(prompt, format!("{}:{}", plan.id, step.id))
                        {
                            Ok(id) => {
                                step.task_id = Some(id);
                                step.state = "running".into();
                            }
                            Err(_) => {
                                step.state = "failed".into();
                                step.result = "模型配置或任务提交失败".into();
                            }
                        }
                    }
                    if plan.steps.iter().all(|s| s.state == "done") {
                        plan.active = false;
                    }
                }
                Ok(())
            });
        }
    });
}

#[tauri::command]
pub async fn p1_platform(
    action: String,
    enabled: bool,
    s: tauri::State<'_, Services>,
) -> Result<Value, String> {
    #[cfg(windows)]
    {
        match action.as_str() {
            "voice" => {
                #[link(name = "user32")]
                unsafe extern "system" {
                    fn keybd_event(key: u8, scan: u8, flags: u32, extra: usize);
                }
                unsafe {
                    keybd_event(0x5b, 0, 0, 0);
                    keybd_event(0x48, 0, 0, 0);
                    keybd_event(0x48, 0, 2, 0);
                    keybd_event(0x5b, 0, 2, 0);
                }
                return Ok(
                    json!({"requested":true,"method":"Windows Win+H；需系统语音服务和麦克风权限"}),
                );
            }
            "autostart" => {
                let mut cmd = tokio::process::Command::new("reg.exe");
                cmd.creation_flags(0x08000000).kill_on_drop(true);
                let key = r"HKCU\Software\Microsoft\Windows\CurrentVersion\Run";
                if enabled {
                    let path = std::env::current_exe().map_err(|_| "程序路径不可读")?;
                    cmd.args([
                        "add",
                        key,
                        "/v",
                        "Yanban",
                        "/t",
                        "REG_SZ",
                        "/d",
                        &format!("\"{}\"", path.display()),
                        "/f",
                    ]);
                } else {
                    cmd.args(["delete", key, "/v", "Yanban", "/f"]);
                }
                let r = tokio::time::timeout(std::time::Duration::from_secs(8), cmd.output())
                    .await
                    .map_err(|_| "自启设置超时")?
                    .map_err(|_| "自启设置失败")?;
                if !r.status.success() && enabled {
                    return Err("Windows未接受开机自启设置".into());
                }
                s.p1.update(|v| {
                    v.options.autostart = enabled;
                    v.log(
                        "autostart",
                        "current_user",
                        if enabled { "enabled" } else { "disabled" },
                    );
                    Ok(())
                })?;
                return Ok(json!({"enabled":enabled,"scope":"当前Windows用户"}));
            }
            "shortcut" => {
                s.p1.update(|v| {
                    v.options.shortcut = enabled;
                    Ok(())
                })?;
                return Ok(
                    json!({"enabled":enabled,"shortcut":"Ctrl+Alt+Y","registered":HOTKEY.load(std::sync::atomic::Ordering::Relaxed)}),
                );
            }
            "notification" => {
                let mut cmd = tokio::process::Command::new("powershell.exe");
                cmd.creation_flags(0x08000000).kill_on_drop(true).args(["-NoProfile","-NonInteractive","-Command",r#"Add-Type -AssemblyName System.Windows.Forms;Add-Type -AssemblyName System.Drawing;$n=New-Object System.Windows.Forms.NotifyIcon;$n.Icon=[System.Drawing.SystemIcons]::Information;$n.Visible=$true;$n.ShowBalloonTip(3000,'研伴','任务已完成，请回到研伴查看。',[System.Windows.Forms.ToolTipIcon]::Info);Start-Sleep -Seconds 4;$n.Dispose()"#]);
                let r = tokio::time::timeout(std::time::Duration::from_secs(8), cmd.output())
                    .await
                    .map_err(|_| "系统通知超时")?
                    .map_err(|_| "系统通知不可用")?;
                if !r.status.success() {
                    return Err("系统通知调用失败".into());
                }
                return Ok(json!({"requested":true,"displayed":"由系统通知设置决定"}));
            }
            _ => return Err("未知系统操作".into()),
        }
    }
    #[cfg(not(windows))]
    {
        let _ = (action, enabled, s);
        Err("此平台需系统权限/平台适配，当前构建未提供该系统操作".into())
    }
}
#[cfg(windows)]
static HOTKEY: std::sync::atomic::AtomicBool = std::sync::atomic::AtomicBool::new(false);
pub fn start_webhook(app: tauri::AppHandle) {
    #[cfg(windows)]
    {
        let handle = app.clone();
        std::thread::spawn(move || {
            #[repr(C)]
            struct Msg {
                hwnd: isize,
                message: u32,
                wparam: usize,
                lparam: isize,
                time: u32,
                point: [i32; 2],
                private: u32,
            }
            #[link(name = "user32")]
            unsafe extern "system" {
                fn RegisterHotKey(h: isize, id: i32, modifiers: u32, key: u32) -> i32;
                fn GetMessageW(m: *mut Msg, h: isize, min: u32, max: u32) -> i32;
            }
            unsafe {
                if RegisterHotKey(0, 0x5942, 0x0001 | 0x0002 | 0x4000, 0x59) == 0 {
                    return;
                }
                HOTKEY.store(true, std::sync::atomic::Ordering::Relaxed);
                let mut msg: Msg = std::mem::zeroed();
                while GetMessageW(&mut msg, 0, 0, 0) > 0 {
                    if msg.message == 0x312
                        && handle
                            .state::<Services>()
                            .p1
                            .get()
                            .is_ok_and(|s| s.options.shortcut)
                    {
                        if let Some(w) = handle.get_webview_window("main") {
                            let _ = w.unminimize();
                            let _ = w.show();
                            let _ = w.set_focus();
                        }
                    }
                }
            }
        });
    }
    tauri::async_runtime::spawn(async move {
        let port = std::env::var("YANBAN_WEBHOOK_PORT")
            .ok()
            .and_then(|v| v.parse::<u16>().ok())
            .unwrap_or(3481);
        let key_path = match crate::updates::data_dir(&app) {
            Ok(p) => p.join("p1-webhook.key"),
            Err(_) => return,
        };
        let key = if key_path.exists() {
            match std::fs::read_to_string(&key_path) {
                Ok(k) => k,
                Err(_) => return,
            }
        } else {
            let Ok(k) = p::random_key() else {
                return;
            };
            if std::fs::write(&key_path, &k).is_err() {
                return;
            }
            k
        };
        if key.len() != 64 {
            return;
        }
        let listener =
            match tokio::net::TcpListener::bind((std::net::Ipv4Addr::LOCALHOST, port)).await {
                Ok(l) => l,
                Err(_) => {
                    app.state::<Services>()
                        .p1
                        .log("webhook", "loopback", "port_unavailable");
                    return;
                }
            };
        loop {
            let Ok((mut socket, _)) = listener.accept().await else {
                continue;
            };
            use tokio::io::{AsyncReadExt, AsyncWriteExt};
            let result = tokio::time::timeout(std::time::Duration::from_secs(5), async {
                let mut bytes = vec![];
                let mut b = [0u8; 2048];
                let mut total = None;
                loop {
                    let n = socket.read(&mut b).await.map_err(|_| "read")?;
                    if n == 0 {
                        return Err("eof");
                    }
                    bytes.extend_from_slice(&b[..n]);
                    if bytes.len() > 40000 {
                        return Err("size");
                    }
                    if let Some(end) = bytes.windows(4).position(|w| w == b"\r\n\r\n") {
                        let header = std::str::from_utf8(&bytes[..end]).map_err(|_| "header")?;
                        let len = header
                            .lines()
                            .find_map(|l| {
                                l.to_ascii_lowercase()
                                    .strip_prefix("content-length:")
                                    .and_then(|s| s.trim().parse::<usize>().ok())
                            })
                            .ok_or("length")?;
                        if len > 32768 {
                            return Err("size");
                        }
                        total = Some(end + 4 + len);
                    }
                    if total.is_some_and(|n| bytes.len() >= n) {
                        break;
                    }
                }
                let end = bytes
                    .windows(4)
                    .position(|w| w == b"\r\n\r\n")
                    .ok_or("header")?;
                let head = std::str::from_utf8(&bytes[..end]).map_err(|_| "header")?;
                if !head.starts_with("POST /v1/trigger HTTP/1.1\r\n") {
                    return Err("path");
                }
                let header = |name: &str| {
                    head.lines()
                        .find_map(|l| {
                            l.split_once(':')
                                .filter(|(k, _)| k.eq_ignore_ascii_case(name))
                                .map(|(_, v)| v.trim().to_string())
                        })
                        .ok_or("auth")
                };
                let stamp = header("X-Yanban-Time")?;
                let nonce = header("X-Yanban-Nonce")?;
                let signature = header("X-Yanban-Signature")?;
                let body = &bytes[end + 4..total.unwrap()];
                let state = app.state::<Services>();
                p::verify_webhook(&key, &stamp, &nonce, &signature, body, &state.p1)
                    .map_err(|_| "signature")?;
                let v: Value = serde_json::from_slice(body).map_err(|_| "json")?;
                let id = v["plan_id"].as_str().ok_or("plan")?;
                state
                    .p1
                    .update(|s| {
                        let plan = s
                            .plans
                            .iter_mut()
                            .find(|p| p.id == id)
                            .ok_or("计划不存在")?;
                        plan.active = true;
                        s.log("webhook", id, "accepted");
                        Ok(())
                    })
                    .map_err(|_| "plan")?;
                Ok::<_, &str>(())
            })
            .await;
            let ok = matches!(result, Ok(Ok(())));
            let body = if ok {
                r#"{"accepted":true}"#
            } else {
                r#"{"accepted":false,"error":"request_rejected"}"#
            };
            let response=format!("HTTP/1.1 {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",if ok{"202 Accepted"}else{"403 Forbidden"},body.len(),body);
            let _ = tokio::time::timeout(
                std::time::Duration::from_secs(2),
                socket.write_all(response.as_bytes()),
            )
            .await;
        }
    });
}
