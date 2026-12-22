//! Built-in WebView2 browser window + real CDP tool commands, and the external
//! browser extension bridge commands. No fabricated installation states.
//!
//! B36–B39: the right-side panel owns one real child WebView2 (with its own CDP
//! target) per tab, persisted in SQLite. Bookmarks/history/downloads are real
//! rows; zoom/adapt mode is applied to the actual WebView.

use crate::Services;
use serde_json::{json, Value};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex};
use std::time::Duration;
use tauri::webview::WebviewBuilder;
use tauri::{AppHandle, Emitter, LogicalPosition, LogicalSize, Manager, WebviewUrl, WebviewWindow, WebviewWindowBuilder};
use yanban_core as core;
use yanban_core::browser_store::{BrowserStore, BrowserTab};
use yanban_core::settings::Store;

#[derive(Clone)]
struct PanelTab {
    id: String,
    label: String,
    url: String,
    title: String,
    zoom: u32,
    adapt_mode: String,
    order: i64,
    port: u16,
    created: bool,
}

struct PanelState {
    open: bool,
    tabs: Vec<PanelTab>,
    active: Option<String>,
    next_id: u64,
    agent_paused: bool,
    agent_tab: Option<String>,
    bounds: Option<(f64, f64, f64, f64)>,
    visible: bool,
}

impl Default for PanelState {
    fn default() -> Self {
        Self {
            open: false,
            tabs: Vec::new(),
            active: None,
            next_id: 0,
            agent_paused: false,
            agent_tab: None,
            bounds: None,
            visible: false,
        }
    }
}

#[derive(Default)]
struct BrowserState {
    port: Option<u16>,
    last_url: String,
    last_title: String,
    panel: Option<PanelState>,
}

pub struct BrowserController {
    app: AppHandle,
    settings: Arc<Store>,
    data_dir: PathBuf,
    state: Mutex<BrowserState>,
    store: Arc<BrowserStore>,
}

fn free_port() -> Result<u16, String> {
    let listener = std::net::TcpListener::bind(("127.0.0.1", 0)).map_err(|_| "无法分配内置浏览器调试端口")?;
    listener.local_addr().map(|address| address.port()).map_err(|_| "无法读取内置浏览器调试端口".to_string())
}

fn debug_port() -> Result<u16, String> {
    if let Ok(value) = std::env::var("YANBAN_BROWSER_DEBUG_PORT") {
        if let Ok(port) = value.parse::<u16>() {
            if port >= 1024 {
                return Ok(port);
            }
        }
    }
    free_port()
}

fn now_ms() -> u64 {
    core::task6::now_ms()
}

fn file_name_from_url(url: &str) -> String {
    let path = url.split(['?', '#']).next().unwrap_or(url);
    let name = path.rsplit('/').find(|part| !part.is_empty()).unwrap_or("download.bin");
    let cleaned: String = name.chars().filter(|ch| !matches!(ch, '\\' | '/' | ':' | '*' | '?' | '"' | '<' | '>' | '|')).collect();
    if cleaned.is_empty() { "download.bin".into() } else { cleaned.chars().take(180).collect() }
}

fn system_download_dir(data_dir: &Path) -> PathBuf {
    std::env::var_os("USERPROFILE")
        .map(PathBuf::from)
        .map(|home| home.join("Downloads"))
        .filter(|path| path.is_dir())
        .unwrap_or_else(|| data_dir.join("downloads"))
}

fn challenge_page(url: &str, text: &str) -> bool {
    let lower = format!("{} {}", url.to_ascii_lowercase(), text.to_ascii_lowercase());
    ["验证码", "扫码", "二次验证", "两步验证", "2fa", "验证身份", "人机验证", "captcha", "login", "signin"]
        .iter()
        .any(|needle| lower.contains(needle))
}

impl BrowserController {
    pub fn new(app: AppHandle, settings: Arc<Store>, data_dir: PathBuf) -> Arc<Self> {
        let store = Arc::new(BrowserStore::open(data_dir.join("yanban.db")).unwrap_or_else(|_| {
            BrowserStore::open(std::env::temp_dir().join("yanban-browser-fallback.db")).expect("browser store")
        }));
        Arc::new(Self { app, settings, data_dir, state: Mutex::new(BrowserState::default()), store })
    }

    pub fn enabled(&self) -> Result<bool, String> {
        Ok(self.settings.get()?.browser_plugin)
    }

    fn ensure_enabled(&self) -> Result<(), String> {
        if !self.enabled()? {
            return Err("浏览器插件已关闭，内置浏览器工具不可用。请在 设置 → 浏览器 Beta 中开启。".into());
        }
        Ok(())
    }

    fn existing(&self) -> Option<WebviewWindow> {
        self.app.get_webview_window("browser")
    }

    fn ensure_window(&self, url: Option<&str>) -> Result<u16, String> {
        self.ensure_enabled()?;
        if let Some(window) = self.existing() {
            let port = self.state.lock().ok().and_then(|state| state.port);
            if let Some(port) = port {
                if url.is_some() {
                    let parsed = parse_url(url.unwrap())?;
                    window.navigate(parsed).map_err(|error| format!("内置浏览器导航失败：{error}"))?;
                }
                return Ok(port);
            }
        }
        let initial = url.unwrap_or("about:blank");
        let parsed = parse_url(initial)?;
        let port = debug_port()?;
        let builder = WebviewWindowBuilder::new(&self.app, "browser", WebviewUrl::External(parsed))
            .title("研伴浏览器")
            .inner_size(1120.0, 760.0)
            .min_inner_size(720.0, 480.0)
            .data_directory(self.data_dir.join("browser-webview-v1"))
            .additional_browser_args(&format!(
                "--remote-debugging-address=127.0.0.1 --remote-debugging-port={port} --disable-features=msWebOOUI,msPdfOOUI,msSmartScreenProtection"
            ))
            .visible(true);
        builder.build().map_err(|error| format!("创建内置浏览器窗口失败：{error}"))?;
        if let Ok(mut state) = self.state.lock() {
            state.port = Some(port);
        }
        Ok(port)
    }

    pub fn status(&self) -> Value {
        let enabled = self.enabled().unwrap_or(false);
        let window = self.existing();
        let state = self.state.lock().ok();
        json!({
            "enabled": enabled,
            "open": window.is_some(),
            "port": state.as_ref().and_then(|state| state.port),
            "url": state.as_ref().map(|state| state.last_url.clone()).unwrap_or_default(),
            "title": state.as_ref().map(|state| state.last_title.clone()).unwrap_or_default(),
            "engine": "WebView2",
            "protocol": "CDP",
            "panel_open": state.as_ref().and_then(|state| state.panel.as_ref()).map(|panel| panel.open).unwrap_or(false)
        })
    }

    /* ---------------- panel state ---------------- */

    fn restore_tabs(&self) -> Result<Vec<PanelTab>, String> {
        if !self.settings.get().map(|prefs| prefs.browser_restore_tabs).unwrap_or(true) {
            return Ok(Vec::new());
        }
        let saved = self.store.tabs_list()?;
        Ok(saved
            .into_iter()
            .enumerate()
            .map(|(index, tab)| PanelTab {
                id: tab.id,
                label: format!("tab-{index}"),
                url: tab.url,
                title: tab.title,
                zoom: tab.zoom,
                adapt_mode: tab.adapt_mode,
                order: tab.order,
                port: 0,
                created: false,
            })
            .collect())
    }

    fn ensure_panel(&self) -> Result<(), String> {
        let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
        if state.panel.is_some() {
            return Ok(());
        }
        let tabs = self.restore_tabs()?;
        let mut panel = PanelState { tabs, ..Default::default() };
        if panel.tabs.is_empty() {
            let tab = PanelTab { id: format!("tab-{}", now_ms()), label: "tab-0".into(), url: String::new(), title: "新标签页".into(), zoom: 100, adapt_mode: "adaptive".into(), order: 0, port: 0, created: false };
            panel.tabs.push(tab);
        }
        panel.next_id = panel.tabs.len() as u64;
        panel.active = panel.tabs.first().map(|tab| tab.id.clone());
        state.panel = Some(panel);
        Ok(())
    }

    fn apply_tab_zoom(&self, tab: &PanelTab) -> Result<(), String> {
        let Some(webview) = self.app.get_webview(&format!("browser-{}", tab.id)) else { return Ok(()) };
        let bounds_width = self.state.lock().ok().and_then(|state| state.panel.as_ref().and_then(|panel| panel.bounds)).map(|(_, _, w, _)| w).unwrap_or(820.0);
        let scale = if tab.adapt_mode == "desktop" {
            (bounds_width / 1280.0).clamp(0.20, 1.0) * (tab.zoom as f64 / 100.0)
        } else {
            tab.zoom as f64 / 100.0
        };
        webview.set_zoom(scale).map_err(|error| format!("设置页面缩放失败：{error}"))?;
        Ok(())
    }

    fn position_webview(&self, tab: &PanelTab, visible: bool) -> Result<(), String> {
        let Some(webview) = self.app.get_webview(&format!("browser-{}", tab.id)) else { return Ok(()) };
        let bounds = self.state.lock().ok().and_then(|state| state.panel.as_ref().and_then(|panel| panel.bounds));
        if let Some((x, y, w, h)) = bounds {
            webview.set_position(LogicalPosition::new(x, y)).map_err(|error| format!("定位浏览器页面失败：{error}"))?;
            webview.set_size(LogicalSize::new(w.max(80.0), h.max(80.0))).map_err(|error| format!("调整浏览器页面大小失败：{error}"))?;
        }
        if visible { webview.show().map_err(|error| format!("显示浏览器页面失败：{error}"))?; }
        else { webview.hide().map_err(|error| format!("隐藏浏览器页面失败：{error}"))?; }
        self.apply_tab_zoom(tab)?;
        Ok(())
    }

    fn hide_panel_webviews(&self) {
        let ids: Vec<String> = self
            .state
            .lock()
            .ok()
            .and_then(|state| state.panel.as_ref().map(|panel| panel.tabs.iter().filter(|tab| tab.created).map(|tab| tab.id.clone()).collect()))
            .unwrap_or_default();
        for id in ids {
            if let Some(webview) = self.app.get_webview(&format!("browser-{id}")) {
                let _ = webview.hide();
            }
        }
    }

    fn show_active_webview(&self) {
        let tab = {
            let state = self.state.lock().ok();
            state
                .and_then(|state| state.panel.as_ref().and_then(|panel| {
                    let active = panel.active.clone()?;
                    panel.tabs.iter().find(|tab| tab.id == active).cloned()
                }))
        };
        if let Some(tab) = tab {
            if tab.created && !tab.url.is_empty() {
                let _ = self.position_webview(&tab, true);
            }
        }
    }

    pub async fn panel_open(&self, open: bool) -> Result<Value, String> {
        self.ensure_panel()?;
        {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            if let Some(panel) = state.panel.as_mut() {
                panel.open = open;
                panel.visible = open;
            }
        }
        if open {
            let tab = self.active_panel_tab()?;
            if !tab.url.is_empty() {
                if !tab.created {
                    self.panel_navigate(Some(tab.id), &tab.url).await?;
                } else {
                    self.show_active_webview();
                }
            }
        } else {
            self.hide_panel_webviews();
        }
        self.panel_state()
    }

    pub fn panel_bounds(&self, x: f64, y: f64, width: f64, height: f64, visible: bool) -> Result<Value, String> {
        let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
        let Some(panel) = state.panel.as_mut() else { return Err("浏览器面板尚未初始化".into()); };
        panel.bounds = Some((x, y, width, height));
        panel.visible = visible;
        let active = panel.active.clone();
        let tab = active.and_then(|id| panel.tabs.iter().find(|tab| tab.id == id)).cloned();
        drop(state);
        if let Some(tab) = tab {
            if tab.created {
                self.position_webview(&tab, visible && !tab.url.is_empty())?;
            }
        }
        Ok(json!({"ok": true}))
    }

    pub fn panel_state(&self) -> Result<Value, String> {
        self.ensure_panel()?;
        let state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
        let panel = state.panel.as_ref().ok_or("浏览器面板尚未初始化")?;
        let active = panel.active.clone();
        let mut tabs = Vec::new();
        for tab in &panel.tabs {
            let is_active = active.as_deref() == Some(tab.id.as_str());
            tabs.push(json!({
                "id": tab.id,
                "label": tab.label,
                "url": tab.url,
                "title": tab.title,
                "zoom": tab.zoom,
                "adapt_mode": tab.adapt_mode,
                "order": tab.order,
                "port": tab.port,
                "agent": panel.agent_tab.as_deref() == Some(tab.id.as_str()) && !panel.agent_paused,
                "active": is_active
            }));
        }
        Ok(json!({
            "open": panel.open,
            "active": active,
            "tabs": tabs,
            "agent_paused": panel.agent_paused,
            "agent_tab": panel.agent_tab,
            "bookmarks": self.store.bookmarks_list()?,
            "history_count": self.store.history_list("", 500)?.len(),
            "downloads": self.store.downloads_list()?,
            "no_incognito_notice": "本版浏览器不提供隐身模式，访问与下载会记录在本机历史中。"
        }))
    }

    fn save_tab(&self, tab: &PanelTab) -> Result<(), String> {
        self.store.tab_upsert(&BrowserTab {
            id: tab.id.clone(),
            url: tab.url.clone(),
            title: tab.title.clone(),
            zoom: tab.zoom,
            adapt_mode: tab.adapt_mode.clone(),
            order: tab.order,
            updated_at_ms: now_ms(),
        })
    }

    fn ensure_tab_webview(&self, tab: &mut PanelTab) -> Result<(), String> {
        if tab.created {
            return Ok(());
        }
        let window = self.app.get_window("main").ok_or("主窗口不可用")?;
        if tab.port == 0 {
            tab.port = debug_port()?;
        }
        let url = tauri::Url::parse(if tab.url.is_empty() { "about:blank" } else { &tab.url }).map_err(|_| "网址格式无效")?;
        let label = format!("browser-{}", tab.id);
        let (x, y, w, h) = self
            .state
            .lock()
            .ok()
            .and_then(|state| state.panel.as_ref().and_then(|panel| panel.bounds))
            .unwrap_or((340.0, 120.0, 820.0, 640.0));
        let builder = WebviewBuilder::new(label.clone(), WebviewUrl::External(url))
            .data_directory(self.data_dir.join("browser-panel-v1").join(&label))
            .additional_browser_args(&format!(
                "--remote-debugging-address=127.0.0.1 --remote-debugging-port={} --disable-features=msWebOOUI,msPdfOOUI,msSmartScreenProtection",
                tab.port
            ));
        let webview = window
            .add_child(builder, LogicalPosition::new(x, y), LogicalSize::new(w.max(80.0), h.max(80.0)))
            .map_err(|error| format!("创建浏览器标签失败：{error}"))?;
        let _ = webview.hide();
        tab.created = true;
        Ok(())
    }

    pub async fn panel_tab_create(&self, url: Option<String>) -> Result<Value, String> {
        self.ensure_panel()?;
        let (id, order) = {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            let panel = state.panel.as_mut().ok_or("浏览器面板尚未初始化")?;
            panel.next_id += 1;
            let id = format!("tab-{}-{}", now_ms(), panel.next_id);
            let order = panel.tabs.len() as i64;
            let mut tab = PanelTab { id: id.clone(), label: format!("tab-{}", panel.next_id), url: String::new(), title: "新标签页".into(), zoom: 100, adapt_mode: "adaptive".into(), order, port: 0, created: false };
            if let Some(target) = url.clone() {
                let resolved = core::browser::resolve_address(&target);
                tab.url = resolved.clone();
                tab.title = core::browser::display_host(&resolved);
            }
            panel.tabs.push(tab);
            panel.active = Some(id.clone());
            (id, order)
        };
        if let Some(target) = url {
            let resolved = core::browser::resolve_address(&target);
            return self.panel_navigate(Some(id), &resolved).await;
        }
        let _ = order;
        self.panel_state()
    }

    pub async fn panel_tab_select(&self, id: &str) -> Result<Value, String> {
        self.ensure_panel()?;
        self.hide_panel_webviews();
        {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            let panel = state.panel.as_mut().ok_or("浏览器面板尚未初始化")?;
            if !panel.tabs.iter().any(|tab| tab.id == id) {
                return Err("浏览器标签不存在".into());
            }
            panel.active = Some(id.to_string());
        }
        let tab = self.state.lock().ok().and_then(|state| state.panel.as_ref().and_then(|panel| panel.tabs.iter().find(|tab| tab.id == id).cloned()));
        if let Some(tab) = tab {
            if tab.created && !tab.url.is_empty() {
                self.position_webview(&tab, true)?;
            } else if !tab.url.is_empty() {
                return self.panel_navigate(Some(tab.id), &tab.url).await;
            }
        }
        self.panel_state()
    }

    pub async fn panel_tab_close(&self, id: &str) -> Result<Value, String> {
        self.ensure_panel()?;
        if let Some(webview) = self.app.get_webview(&format!("browser-{id}")) {
            let _ = webview.close();
        }
        self.store.tab_delete(id)?;
        {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            let panel = state.panel.as_mut().ok_or("浏览器面板尚未初始化")?;
            panel.tabs.retain(|tab| tab.id != id);
            if panel.agent_tab.as_deref() == Some(id) {
                panel.agent_tab = None;
            }
            if panel.tabs.is_empty() {
                panel.next_id += 1;
                panel.tabs.push(PanelTab { id: format!("tab-{}-{}", now_ms(), panel.next_id), label: format!("tab-{}", panel.next_id), url: String::new(), title: "新标签页".into(), zoom: 100, adapt_mode: "adaptive".into(), order: 0, port: 0, created: false });
            }
            if panel.active.as_deref() == Some(id) || panel.active.is_none() {
                panel.active = panel.tabs.first().map(|tab| tab.id.clone());
            }
        }
        self.panel_state()
    }

    pub async fn panel_navigate(&self, tab_id: Option<String>, input: &str) -> Result<Value, String> {
        self.ensure_panel()?;
        let resolved = core::browser::resolve_address(input);
        if !(resolved.starts_with("http://") || resolved.starts_with("https://")) {
            return Err("请输入网址或搜索关键词".into());
        }
        let mut tab = {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            let panel = state.panel.as_mut().ok_or("浏览器面板尚未初始化")?;
            let id = tab_id.or_else(|| panel.active.clone()).ok_or("没有可用的浏览器标签")?;
            panel.active = Some(id.clone());
            let tab = panel.tabs.iter_mut().find(|tab| tab.id == id).ok_or("浏览器标签不存在")?;
            tab.url = resolved.clone();
            tab.title = core::browser::display_host(&resolved);
            tab.clone()
        };
        self.ensure_tab_webview(&mut tab)?;
        let page = tokio::time::timeout(Duration::from_secs(30), core::browser::navigate(tab.port, &resolved))
            .await
            .map_err(|_| "打开页面超时")??;
        tab.url = page["url"].as_str().unwrap_or(&resolved).to_string();
        tab.title = page["title"].as_str().unwrap_or(&tab.title).to_string();
        {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            if let Some(panel) = state.panel.as_mut() {
                if let Some(stored) = panel.tabs.iter_mut().find(|stored| stored.id == tab.id) {
                    stored.url = tab.url.clone();
                    stored.title = tab.title.clone();
                    stored.created = true;
                    stored.port = tab.port;
                }
            }
        }
        self.save_tab(&tab)?;
        self.store.history_record(&tab.url, &tab.title, now_ms())?;
        let _ = self.app.emit("yanban://browser/tab", json!({"tab_id": tab.id, "url": tab.url, "title": tab.title}));
        let _ = self.position_webview(&tab, true);
        Ok(json!({"ok": true, "id": tab.id, "url": tab.url, "title": tab.title, "text": page["text"]}))
    }

    pub async fn panel_back(&self) -> Result<Value, String> {
        self.panel_history_action("back").await
    }

    pub async fn panel_forward(&self) -> Result<Value, String> {
        self.panel_history_action("forward").await
    }

    async fn panel_history_action(&self, direction: &str) -> Result<Value, String> {
        let tab = self.active_panel_tab()?;
        if !tab.created { return Ok(json!({"ok": false, "reason": "新标签页没有历史记录"})); }
        let result = if direction == "back" { core::browser::go_back(tab.port).await? } else { core::browser::go_forward(tab.port).await? };
        if result["ok"].as_bool() == Some(true) {
            self.update_tab_meta(tab.id.as_str(), result["url"].as_str().unwrap_or(""), result["title"].as_str().unwrap_or(""))?;
        }
        Ok(result)
    }

    pub async fn panel_reload(&self) -> Result<Value, String> {
        let tab = self.active_panel_tab()?;
        if !tab.created { return Ok(json!({"ok": false, "reason": "新标签页无需刷新"})); }
        let result = core::browser::reload(tab.port, false).await?;
        self.update_tab_meta(tab.id.as_str(), result["url"].as_str().unwrap_or(""), result["title"].as_str().unwrap_or(""))?;
        Ok(result)
    }

    pub async fn panel_stop(&self) -> Result<Value, String> {
        let tab = self.active_panel_tab()?;
        if tab.created { core::browser::stop_loading(tab.port).await?; }
        Ok(json!({"ok": true}))
    }

    fn active_panel_tab(&self) -> Result<PanelTab, String> {
        self.ensure_panel()?;
        let state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
        let panel = state.panel.as_ref().ok_or("浏览器面板尚未初始化")?;
        let active = panel.active.clone().ok_or("没有可用的浏览器标签")?;
        panel.tabs.iter().find(|tab| tab.id == active).cloned().ok_or("浏览器标签不存在".into())
    }

    fn update_tab_meta(&self, id: &str, url: &str, title: &str) -> Result<(), String> {
        let cloned = {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            state.panel.as_mut().and_then(|panel| {
                panel.tabs.iter_mut().find(|tab| tab.id == id).map(|tab| {
                    if !url.is_empty() { tab.url = url.into(); }
                    if !title.is_empty() { tab.title = title.into(); }
                    tab.clone()
                })
            })
        };
        if let Some(cloned) = cloned {
            let _ = self.save_tab(&cloned);
            let _ = self.store.history_record(&cloned.url, &cloned.title, now_ms());
            let _ = self.app.emit("yanban://browser/tab", json!({"tab_id": cloned.id, "url": cloned.url, "title": cloned.title}));
        }
        Ok(())
    }

    pub fn panel_tab_zoom(&self, tab_id: Option<String>, zoom: u32) -> Result<Value, String> {
        let zoom = zoom.clamp(50, 200);
        let tab = {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            let panel = state.panel.as_mut().ok_or("浏览器面板尚未初始化")?;
            let id = tab_id.or_else(|| panel.active.clone()).ok_or("没有可用的浏览器标签")?;
            let tab = panel.tabs.iter_mut().find(|tab| tab.id == id).ok_or("浏览器标签不存在")?;
            tab.zoom = zoom;
            tab.clone()
        };
        self.save_tab(&tab)?;
        if tab.created { self.apply_tab_zoom(&tab)?; }
        self.panel_state()
    }

    pub fn panel_tab_adapt(&self, tab_id: Option<String>, mode: &str) -> Result<Value, String> {
        if !["adaptive", "desktop"].contains(&mode) {
            return Err("页面适配模式无效".into());
        }
        let tab = {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            let panel = state.panel.as_mut().ok_or("浏览器面板尚未初始化")?;
            let id = tab_id.or_else(|| panel.active.clone()).ok_or("没有可用的浏览器标签")?;
            let tab = panel.tabs.iter_mut().find(|tab| tab.id == id).ok_or("浏览器标签不存在")?;
            tab.adapt_mode = mode.into();
            tab.clone()
        };
        self.save_tab(&tab)?;
        if tab.created { self.apply_tab_zoom(&tab)?; }
        self.panel_state()
    }

    pub async fn panel_find(&self, query: &str, direction: i32) -> Result<Value, String> {
        let tab = self.active_panel_tab()?;
        if !tab.created || tab.url.is_empty() {
            return Ok(json!({"count": 0, "index": 0, "newtab": true}));
        }
        let query_json = serde_json::to_string(query).map_err(|_| "查找文本编码失败")?;
        let script = format!(
            "(() => {{ if(!window.__ybFind) window.__ybFind={{marks:[],idx:-1,q:''}}; const st=window.__ybFind; document.querySelectorAll('mark[data-yb-find]').forEach(m=>m.replaceWith(document.createTextNode(m.textContent))); document.body.normalize(); const q={query_json}; st.q=q; st.marks=[]; st.idx=-1; if(!q) return {{count:0,index:0}}; const walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT); const nodes=[]; while(walker.nextNode()) nodes.push(walker.currentNode); const lower=q.toLowerCase(); nodes.forEach(node=>{{ const text=node.nodeValue||''; const lt=text.toLowerCase(); let pos=0, idx; if(lt.indexOf(lower)===-1) return; const frag=document.createDocumentFragment(); while((idx=lt.indexOf(lower,pos))!==-1){{ frag.appendChild(document.createTextNode(text.slice(pos,idx))); const mark=document.createElement('mark'); mark.setAttribute('data-yb-find','1'); mark.textContent=text.slice(idx,idx+q.length); frag.appendChild(mark); st.marks.push(mark); pos=idx+q.length; }} frag.appendChild(document.createTextNode(text.slice(pos))); node.parentNode.replaceChild(frag,node); }}); if(st.marks.length){{ st.idx=0; st.marks[0].scrollIntoView({{block:'center'}}); }} return {{count:st.marks.length,index:st.marks.length?1:0}}; }})()"
        );
        let mut result = core::browser::evaluate(tab.port, &script).await?;
        if direction != 0 && result["count"].as_u64().unwrap_or(0) > 0 {
            let script = format!("(() => {{ const st=window.__ybFind||{{}}; if(!st.marks||!st.marks.length) return {{count:0,index:0}}; st.marks.forEach(m=>m.classList.remove('cur')); st.idx=(st.idx+{})%st.marks.length; if(st.idx<0) st.idx+=st.marks.length; st.marks[st.idx].classList.add('cur'); st.marks[st.idx].scrollIntoView({{block:'center'}}); return {{count:st.marks.length,index:st.idx+1}}; }})()", direction);
            result = core::browser::evaluate(tab.port, &script).await?;
        } else if result["count"].as_u64().unwrap_or(0) > 0 {
            let _ = core::browser::evaluate(tab.port, "(() => { const st=window.__ybFind||{}; if(st.marks&&st.marks.length){st.marks.forEach(m=>m.classList.remove('cur')); st.marks[0].classList.add('cur'); st.idx=0;} return true; })()").await;
        }
        Ok(result)
    }

    pub async fn panel_snapshot(&self) -> Result<Value, String> {
        let tab = self.active_panel_tab()?;
        if !tab.created || tab.url.is_empty() {
            return Ok(json!({"items": [], "text": "", "newtab": true}));
        }
        let script = "(() => { document.querySelectorAll('[data-yb-snapshot]').forEach(el=>el.removeAttribute('data-yb-snapshot')); const all=Array.from(document.querySelectorAll('a,button,input,textarea,select,[role=button],[contenteditable=true]')).filter(el=>{ const r=el.getBoundingClientRect(); return r.width>0&&r.height>0; }).slice(0,400); const items=all.map((el,i)=>{ const n=i+1; el.setAttribute('data-yb-snapshot',String(n)); const label=(el.innerText||el.getAttribute('aria-label')||el.value||el.title||el.tagName||'').trim().replace(/\\s+/g,' ').slice(0,120); return {id:n,tag:el.tagName.toLowerCase(),label}; }); return {url:location.href,title:document.title,items,text:(document.body?document.body.innerText:'').slice(0,120000)}; })()";
        let value = core::browser::evaluate(tab.port, script).await?;
        let challenge = challenge_page(value["url"].as_str().unwrap_or(""), value["text"].as_str().unwrap_or(""));
        if challenge {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            if let Some(panel) = state.panel.as_mut() {
                panel.agent_paused = true;
                panel.agent_tab = Some(tab.id.clone());
            }
            let _ = self.app.emit("yanban://browser/agent", json!({"paused": true, "tab_id": tab.id, "reason": "页面需要扫码/验证码/二次验证，已停下交接用户"}));
        }
        Ok(json!({"items": value["items"], "text": value["text"], "url": value["url"], "title": value["title"], "handoff": challenge, "message": if challenge { "页面需要扫码/验证码/二次验证，智能体已暂停，请用户接管处理" } else { "" }}))
    }

    pub async fn panel_add_to_chat(&self) -> Result<Value, String> {
        let tab = self.active_panel_tab()?;
        if !tab.created || tab.url.is_empty() {
            return Err("当前是新标签页，没有可添加到对话的页面".into());
        }
        let value = core::browser::evaluate(tab.port, "(() => ({title:document.title,url:location.href,selection:String(window.getSelection?window.getSelection():'')}))()").await?;
        Ok(json!({"title": value["title"], "url": value["url"], "selection": value["selection"]}))
    }

    pub fn agent_takeover(&self) -> Result<Value, String> {
        let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
        if let Some(panel) = state.panel.as_mut() {
            panel.agent_paused = true;
            let _ = self.app.emit("yanban://browser/agent", json!({"paused": true, "tab_id": panel.agent_tab, "reason": "用户已接管"}));
        }
        drop(state);
        self.panel_state()
    }

    pub fn agent_resume(&self) -> Result<Value, String> {
        {
            let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
            if let Some(panel) = state.panel.as_mut() {
                panel.agent_paused = false;
                panel.agent_tab = None;
                let _ = self.app.emit("yanban://browser/agent", json!({"paused": false}));
            }
        }
        self.panel_state()
    }

    fn mark_agent_use(&self) -> Result<(), String> {
        let mut state = self.state.lock().map_err(|_| "浏览器状态锁不可用")?;
        if let Some(panel) = state.panel.as_ref() {
            if panel.agent_paused {
                return Err("用户已接管浏览器，智能体操作已暂停。请在浏览器面板点「交还智能体」后重试。".into());
            }
        }
        if let Some(panel) = state.panel.as_mut() {
            if panel.open {
                panel.agent_tab = panel.active.clone();
                let _ = self.app.emit("yanban://browser/agent", json!({"paused": false, "tab_id": panel.agent_tab}));
            }
        }
        Ok(())
    }

    fn panel_is_open(&self) -> bool {
        self.state.lock().ok().and_then(|state| state.panel.as_ref().map(|panel| panel.open)).unwrap_or(false)
    }

    /* ---------------- bookmarks/history/downloads ---------------- */

    pub fn bookmarks(&self) -> Result<Value, String> {
        Ok(json!({"bookmarks": self.store.bookmarks_list()?}))
    }

    pub fn bookmark_add(&self, url: String, title: String) -> Result<Value, String> {
        let bookmark = self.store.bookmark_add(&url, &title, "", now_ms())?;
        Ok(json!(bookmark))
    }

    pub fn bookmark_remove(&self, id: i64) -> Result<Value, String> {
        Ok(json!({"removed": self.store.bookmark_remove(id)?}))
    }

    pub fn history(&self, query: String, limit: Option<usize>) -> Result<Value, String> {
        Ok(json!({"history": self.store.history_list(&query, limit.unwrap_or(200))?}))
    }

    pub fn history_delete(&self, id: i64) -> Result<Value, String> {
        Ok(json!({"removed": self.store.history_delete(id)?}))
    }

    pub fn history_clear(&self) -> Result<Value, String> {
        Ok(json!({"removed": self.store.history_clear()?}))
    }

    pub fn downloads(&self) -> Result<Value, String> {
        Ok(json!({"downloads": self.store.downloads_list()?}))
    }

    pub fn download_open(&self, id: i64) -> Result<Value, String> {
        let rows = self.store.downloads_list()?;
        let item = rows.into_iter().find(|row| row.id == id).ok_or("下载记录不存在")?;
        if !Path::new(&item.path).exists() {
            return Err("下载文件不存在".into());
        }
        {
            let mut command = std::process::Command::new("cmd");
            command.args(["/C", "start", "", &item.path]);
            #[cfg(windows)]
            {
                use std::os::windows::process::CommandExt;
                command.creation_flags(0x08000000); // CREATE_NO_WINDOW：只隐藏 cmd 本身
            }
            command.spawn()
        }.map_err(|error| format!("打开文件失败：{error}"))?;
        Ok(json!({"opened": true, "path": item.path}))
    }

    pub fn download_folder(&self, id: i64) -> Result<Value, String> {
        let rows = self.store.downloads_list()?;
        let item = rows.into_iter().find(|row| row.id == id).ok_or("下载记录不存在")?;
        let path = Path::new(&item.path);
        if !path.exists() {
            return Err("下载文件不存在".into());
        }
        std::process::Command::new("explorer").args(["/select,", &item.path]).spawn().map_err(|error| format!("打开文件夹失败：{error}"))?;
        Ok(json!({"opened": true, "folder": item.path}))
    }

    pub async fn download_url(&self, url: String) -> Result<Value, String> {
        let url = core::browser::resolve_address(&url);
        let builder = if core::magpie::is_loopback_url(&url) {
            reqwest::Client::builder().no_proxy()
        } else {
            yanban_core::productivity::network(reqwest::Client::builder())
        };
        let client = builder.build().map_err(|_| "创建下载客户端失败")?;
        let response = client.get(&url).send().await.map_err(|error| format!("下载请求失败：{error}"))?;
        if !response.status().is_success() {
            return Err(format!("下载失败：HTTP {}", response.status()));
        }
        let total = response.content_length().unwrap_or(0) as i64;
        let target_dir = system_download_dir(&self.data_dir);
        std::fs::create_dir_all(&target_dir).map_err(|_| "无法创建下载目录")?;
        let mut name = file_name_from_url(&url);
        let mut path = target_dir.join(&name);
        let mut counter = 1;
        while path.exists() {
            let stem = Path::new(&name).file_stem().map(|s| s.to_string_lossy().to_string()).unwrap_or(name.clone());
            let ext = Path::new(&name).extension().map(|s| format!(".{}", s.to_string_lossy())).unwrap_or_default();
            name = format!("{stem} ({counter}){ext}");
            path = target_dir.join(&name);
            counter += 1;
        }
        let id = self.store.download_add(&url, &name, path.to_string_lossy().as_ref(), total, now_ms())?;
        let mut file = std::fs::File::create(&path).map_err(|_| "无法创建下载文件")?;
        let mut received = 0i64;
        let mut stream = response.bytes_stream();
        use futures_util::StreamExt;
        while let Some(chunk) = stream.next().await {
            let chunk = chunk.map_err(|error| format!("下载中断：{error}"))?;
            file.write_all(&chunk).map_err(|_| "写入下载文件失败")?;
            received += chunk.len() as i64;
            self.store.download_update(id, received, total, "running", now_ms())?;
            let _ = self.app.emit("yanban://browser/download", json!({"id": id, "received": received, "total": total, "status": "running", "file_name": name}));
        }
        self.store.download_update(id, received, total, "done", now_ms())?;
        let _ = self.app.emit("yanban://browser/download", json!({"id": id, "received": received, "total": total, "status": "done", "file_name": name}));
        Ok(json!({"id": id, "path": path.to_string_lossy(), "bytes": received, "file_name": name}))
    }

    /* ---------------- task 7 single-window tools ---------------- */

    pub async fn open_url(&self, url: &str) -> Result<Value, String> {
        self.ensure_enabled()?;
        if self.panel_is_open() {
            self.mark_agent_use()?;
            let result = self.panel_navigate(None, url).await?;
            return Ok(result);
        }
        let port = self.ensure_window(Some(url))?;
        let mut last_error = String::new();
        for _ in 0..40 {
            match core::browser::navigate(port, url).await {
                Ok(page) => {
                    if let (Ok(mut state), Some(title)) = (self.state.lock(), page["title"].as_str()) {
                        state.last_url = page["url"].as_str().unwrap_or(url).to_string();
                        state.last_title = title.to_string();
                    }
                    if let Some(window) = self.existing() {
                        let title = page["title"].as_str().unwrap_or("研伴浏览器");
                        let _ = window.set_title(&format!("研伴浏览器 · {title}"));
                        let _ = window.show();
                        let _ = window.unminimize();
                        let _ = window.set_focus();
                    }
                    return Ok(json!({
                        "opened": true,
                        "url": page["url"],
                        "title": page["title"],
                        "text": page["text"],
                        "port": port
                    }));
                }
                Err(error) => {
                    last_error = error;
                    tokio::time::sleep(Duration::from_millis(250)).await;
                }
            }
        }
        Err(format!("内置浏览器打开页面失败：{last_error}"))
    }

    pub async fn read(&self) -> Result<Value, String> {
        self.ensure_enabled()?;
        if self.panel_is_open() {
            self.mark_agent_use()?;
            let snapshot = self.panel_snapshot().await?;
            return Ok(json!({"title": snapshot["title"], "url": snapshot["url"], "text": snapshot["text"], "handoff": snapshot["handoff"], "message": snapshot["message"], "snapshot": snapshot["items"]}));
        }
        let port = self.ensure_window(None)?;
        let page = core::browser::read_page(port).await?;
        if let Ok(mut state) = self.state.lock() {
            state.last_url = page["url"].as_str().unwrap_or_default().to_string();
            state.last_title = page["title"].as_str().unwrap_or_default().to_string();
        }
        Ok(json!({"title": page["title"], "url": page["url"], "text": page["text"], "port": port}))
    }

    pub async fn click(&self, selector: &str) -> Result<Value, String> {
        self.ensure_enabled()?;
        if self.panel_is_open() {
            self.mark_agent_use()?;
            let tab = self.active_panel_tab()?;
            return core::browser::click(tab.port, selector).await;
        }
        let port = self.ensure_window(None)?;
        core::browser::click(port, selector).await
    }

    pub async fn type_text(&self, selector: &str, text: &str) -> Result<Value, String> {
        self.ensure_enabled()?;
        if self.panel_is_open() {
            self.mark_agent_use()?;
            let tab = self.active_panel_tab()?;
            return core::browser::type_text(tab.port, selector, text).await;
        }
        let port = self.ensure_window(None)?;
        core::browser::type_text(port, selector, text).await
    }

    pub async fn screenshot(&self) -> Result<Value, String> {
        self.ensure_enabled()?;
        let path = self.data_dir.join("browser-screenshots").join(format!("browser-{}.png", core::task6::now_ms()));
        if self.panel_is_open() {
            self.mark_agent_use()?;
            let tab = self.active_panel_tab()?;
            return core::browser::screenshot(tab.port, &path).await;
        }
        let port = self.ensure_window(None)?;
        core::browser::screenshot(port, &path).await
    }

    pub async fn call_tool(&self, name: &str, args: Value) -> Result<Value, String> {
        match name {
            "browser_open" => {
                let url = args["url"].as_str().ok_or("browser_open 需要 url 参数")?;
                self.open_url(url).await
            }
            "browser_read" => self.read().await,
            "browser_snapshot" => { self.mark_agent_use()?; self.panel_snapshot().await }
            "browser_click" => {
                if let Some(snapshot) = args["snapshot_id"].as_u64() {
                    let selector = format!("[data-yb-snapshot=\"{snapshot}\"]");
                    self.click(&selector).await
                } else {
                    let selector = args["selector"].as_str().ok_or("browser_click 需要 selector 参数")?;
                    self.click(selector).await
                }
            }
            "browser_type" => {
                let selector = args["selector"].as_str().ok_or("browser_type 需要 selector 参数")?;
                let text = args["text"].as_str().ok_or("browser_type 需要 text 参数")?;
                self.type_text(selector, text).await
            }
            "browser_screenshot" => self.screenshot().await,
            other => Err(format!("未知浏览器工具：{other}")),
        }
    }

    pub fn close(&self) -> Result<Value, String> {
        if let Some(window) = self.existing() {
            window.close().map_err(|error| format!("关闭内置浏览器失败：{error}"))?;
        }
        if let Ok(mut state) = self.state.lock() {
            state.port = None;
            state.last_url.clear();
            state.last_title.clear();
        }
        Ok(json!({"closed": true}))
    }
}

impl crate::agents::BrowserToolHost for BrowserController {
    fn available(&self) -> bool {
        self.enabled().unwrap_or(false)
    }

    fn call_tool<'a>(
        &'a self,
        name: &'a str,
        args: Value,
    ) -> std::pin::Pin<Box<dyn std::future::Future<Output = Result<Value, String>> + Send + 'a>> {
        Box::pin(async move { BrowserController::call_tool(self, name, args).await })
    }
}

fn parse_url(value: &str) -> Result<tauri::Url, String> {
    let url = tauri::Url::parse(value.trim()).map_err(|_| "网址格式无效")?;
    match url.scheme() {
        "http" | "https" | "about" => Ok(url),
        _ => Err("内置浏览器只允许 http/https 网址".into()),
    }
}

#[tauri::command]
pub fn browser_status(services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(services.browser.status())
}

#[tauri::command]
pub async fn browser_open(url: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.open_url(&url).await
}

#[tauri::command]
pub async fn browser_read(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.read().await
}

#[tauri::command]
pub async fn browser_click(selector: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.click(&selector).await
}

#[tauri::command]
pub async fn browser_type(selector: String, text: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.type_text(&selector, &text).await
}

#[tauri::command]
pub async fn browser_screenshot(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.screenshot().await
}

#[tauri::command]
pub async fn browser_close(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.close()
}

#[tauri::command]
pub async fn browser_panel_open(open: bool, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_open(open).await
}

#[tauri::command]
pub fn browser_panel_bounds(x: f64, y: f64, width: f64, height: f64, visible: bool, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_bounds(x, y, width, height, visible)
}

#[tauri::command]
pub fn browser_panel_state(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_state()
}

#[tauri::command]
pub async fn browser_tab_create(url: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_tab_create(url).await
}

#[tauri::command]
pub async fn browser_tab_select(id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_tab_select(&id).await
}

#[tauri::command]
pub async fn browser_tab_close(id: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_tab_close(&id).await
}

#[tauri::command]
pub async fn browser_navigate(input: String, tab_id: Option<String>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_navigate(tab_id, &input).await
}

#[tauri::command]
pub async fn browser_back(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_back().await
}

#[tauri::command]
pub async fn browser_forward(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_forward().await
}

#[tauri::command]
pub async fn browser_reload(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_reload().await
}

#[tauri::command]
pub async fn browser_stop(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_stop().await
}

#[tauri::command]
pub fn browser_tab_zoom(tab_id: Option<String>, zoom: u32, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_tab_zoom(tab_id, zoom)
}

#[tauri::command]
pub fn browser_tab_adapt(tab_id: Option<String>, mode: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_tab_adapt(tab_id, &mode)
}

#[tauri::command]
pub async fn browser_find(query: String, direction: Option<i32>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_find(&query, direction.unwrap_or(0)).await
}

#[tauri::command]
pub async fn browser_snapshot(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_snapshot().await
}

#[tauri::command]
pub async fn browser_add_to_chat(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.panel_add_to_chat().await
}

#[tauri::command]
pub fn browser_agent_takeover(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.agent_takeover()
}

#[tauri::command]
pub fn browser_agent_resume(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.agent_resume()
}

#[tauri::command]
pub fn browser_bookmarks(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.bookmarks()
}

#[tauri::command]
pub fn browser_bookmark_add(url: String, title: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.bookmark_add(url, title)
}

#[tauri::command]
pub fn browser_bookmark_remove(id: i64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.bookmark_remove(id)
}

#[tauri::command]
pub fn browser_history(query: Option<String>, limit: Option<usize>, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.history(query.unwrap_or_default(), limit)
}

#[tauri::command]
pub fn browser_history_delete(id: i64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.history_delete(id)
}

#[tauri::command]
pub fn browser_history_clear(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.history_clear()
}

#[tauri::command]
pub fn browser_downloads(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.downloads()
}

#[tauri::command]
pub fn browser_download_open(id: i64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.download_open(id)
}

#[tauri::command]
pub fn browser_download_folder(id: i64, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.download_folder(id)
}

#[tauri::command]
pub async fn browser_download_url(url: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.browser.download_url(url).await
}

/// Model/tool-facing entry point. It uses the same permission gate as connector
/// tools: supervised asks for write actions, full access does not.
#[tauri::command]
pub async fn browser_tool_call(
    name: String,
    args: Option<Value>,
    task_id: Option<String>,
    services: tauri::State<'_, Services>,
) -> Result<Value, String> {
    let args = args.unwrap_or_else(|| json!({}));
    let task = task_id.unwrap_or_else(|| "browser-tool".into());
    let risk = core::browser::tool_risk(&name);
    services
        .eco
        .connectors
        .permissions
        .authorize(&task, "browser", &name, &args, risk, None)
        .await
        .map_err(|denied| denied.message)?;
    services.browser.call_tool(&name, args).await
}

#[tauri::command]
pub fn extension_status(services: tauri::State<'_, Services>) -> Result<Value, String> {
    Ok(services.extension.status_json())
}

#[tauri::command]
pub fn extension_prepare(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.extension.install()
}

fn browser_exe(browser: &str) -> Option<PathBuf> {
    let program_files = std::env::var_os("ProgramFiles").map(PathBuf::from);
    let program_files_x86 = std::env::var_os("ProgramFiles(x86)").map(PathBuf::from);
    let local = std::env::var_os("LOCALAPPDATA").map(PathBuf::from);
    let mut candidates = Vec::new();
    match browser {
        "chrome" => {
            if let Some(base) = &program_files { candidates.push(base.join("Google/Chrome/Application/chrome.exe")); }
            if let Some(base) = &program_files_x86 { candidates.push(base.join("Google/Chrome/Application/chrome.exe")); }
            if let Some(base) = &local { candidates.push(base.join("Google/Chrome/Application/chrome.exe")); }
        }
        "edge" => {
            if let Some(base) = &program_files_x86 { candidates.push(base.join("Microsoft/Edge/Application/msedge.exe")); }
            if let Some(base) = &program_files { candidates.push(base.join("Microsoft/Edge/Application/msedge.exe")); }
        }
        "qq" => {
            if let Some(base) = &program_files_x86 { candidates.push(base.join("Tencent/QQBrowser/QQBrowser.exe")); }
            if let Some(base) = &program_files { candidates.push(base.join("Tencent/QQBrowser/QQBrowser.exe")); }
        }
        _ => {}
    }
    candidates.into_iter().find(|path| path.is_file())
}

fn extensions_page(browser: &str) -> &'static str {
    match browser {
        "edge" => "edge://extensions/",
        "qq" => "qqbrowser://extensions/",
        _ => "chrome://extensions/",
    }
}

fn launch_external_browser(browser: &str, url: &str) -> Result<bool, String> {
    if let Some(exe) = browser_exe(browser) {
        std::process::Command::new(exe)
            .arg(url)
            .spawn()
            .map_err(|error| format!("启动外部浏览器失败：{error}"))?;
        return Ok(true);
    }
    let alias = match browser {
        "edge" => "msedge",
        "chrome" => "chrome",
        "qq" => "qqbrowser",
        _ => "",
    };
    if alias.is_empty() {
        return Ok(false);
    }
    let mut where_command = std::process::Command::new("where.exe");
    where_command.arg(alias);
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        where_command.creation_flags(0x08000000); // CREATE_NO_WINDOW
    }
    let located = where_command
        .output()
        .ok()
        .filter(|output| output.status.success())
        .and_then(|output| String::from_utf8_lossy(&output.stdout).lines().next().map(|line| PathBuf::from(line.trim())))
        .filter(|path| path.is_file());
    let Some(exe) = located else { return Ok(false) };
    std::process::Command::new(exe)
        .arg(url)
        .spawn()
        .map(|_| true)
        .map_err(|error| format!("启动外部浏览器失败：{error}"))
}

#[tauri::command]
pub fn extension_install(browser: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let mut info = services.extension.install()?;
    let url = extensions_page(&browser);
    let opened = launch_external_browser(&browser, url).unwrap_or(false);
    info["opened"] = json!(opened);
    info["browser"] = json!(browser);
    info["extensions_url"] = json!(url);
    info["heartbeat_timeout_ms"] = json!(core::extension_bridge::HEARTBEAT_TIMEOUT_MS);
    Ok(info)
}

#[tauri::command]
pub async fn extension_try(browser: String, services: tauri::State<'_, Services>) -> Result<Value, String> {
    let status = services.extension.status_json();
    let row = status["rows"]
        .as_array()
        .and_then(|rows| rows.iter().find(|row| row["id"].as_str() == Some(browser.as_str())))
        .cloned()
        .unwrap_or(Value::Null);
    if row["connected"].as_bool() != Some(true) {
        return Err(format!("{} 扩展尚未连接，无法试用", row["name"].as_str().unwrap_or(&browser)));
    }
    let browser_name = row["name"].as_str().unwrap_or(&browser).to_string();
    let before = row["tab_title"].as_str().unwrap_or_default().to_string();
    let dir = services.data_dir.join("extension-trial");
    std::fs::create_dir_all(&dir).map_err(|_| "无法创建扩展试用目录")?;
    let file = dir.join(format!("yanban-extension-trial-{browser}.html"));
    let html = format!(
        "<!doctype html><html><head><meta charset=\"utf-8\"><title>研伴扩展试用 · {browser_name}</title></head><body style=\"font-family:Microsoft YaHei,sans-serif;padding:36px\"><h1>研伴扩展试用</h1><p>这个页面用于验证 {browser_name} 的研伴扩展心跳与当前标签页标题读取。</p></body></html>"
    );
    std::fs::write(&file, html).map_err(|_| "无法写入扩展试用页面")?;
    let url = format!("file:///{}", file.display().to_string().replace('\\', "/"));
    let started = launch_external_browser(&browser, &url)?;
    if !started {
        return Err(format!("未找到 {browser_name} 浏览器，无法打开试用页面"));
    }
    let begin = core::task6::now_ms();
    let mut title = before.clone();
    for _ in 0..40 {
        tokio::time::sleep(Duration::from_millis(300)).await;
        let current = services.extension.status_json();
        let Some(current_row) = current["rows"].as_array().and_then(|rows| rows.iter().find(|row| row["id"].as_str() == Some(browser.as_str()))) else { continue };
        if current_row["connected"].as_bool() != Some(true) { continue; }
        let seen = current_row["last_seen_ms"].as_u64().unwrap_or(0);
        let current_title = current_row["tab_title"].as_str().unwrap_or_default();
        if seen >= begin && !current_title.is_empty() && (current_title != before || current_title.contains("研伴扩展试用")) {
            title = current_title.to_string();
            break;
        }
    }
    if title.is_empty() {
        return Err(format!("{browser_name} 扩展心跳已连接，但还没有读到当前标签页标题"));
    }
    let snapshot = services.session.submit_local_exchange(
        "读取浏览器当前页面标题",
        &format!("已通过 {browser_name} 扩展读取到当前页面标题：「{title}」"),
        "browser-extension",
        &browser_name,
    )?;
    Ok(json!({
        "started": true,
        "browser": browser,
        "browser_name": browser_name,
        "url": url,
        "title": title,
        "port": status["port"],
        "heartbeat_timeout_ms": core::extension_bridge::HEARTBEAT_TIMEOUT_MS,
        "snapshot": snapshot
    }))
}

#[tauri::command]
pub fn extension_restart(services: tauri::State<'_, Services>) -> Result<Value, String> {
    services.extension.restart()
}

#[tauri::command]
pub fn extension_open_log(services: tauri::State<'_, Services>) -> Result<Value, String> {
    let path = services.extension.log_path();
    if let Some(parent) = path.parent() {
        std::fs::create_dir_all(parent).map_err(|_| "无法创建扩展桥日志目录")?;
    }
    if !path.exists() {
        std::fs::write(&path, b"").map_err(|_| "无法创建扩展桥日志")?;
    }
    std::process::Command::new("notepad.exe")
        .arg(&path)
        .spawn()
        .map_err(|error| format!("打开扩展桥日志失败：{error}"))?;
    Ok(json!({"opened": true, "path": path.display().to_string()}))
}
