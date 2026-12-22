//! B44 本地用量历史。
//!
//! `usage_events` 只保存真实模型调用产生的通道、模型、token 或请求数、成功状态与时间，
//! 不保存提示词、回复正文、密钥或任何账号凭据；时间范围统计由 SQLite 原始行重新聚合，
//! 前端切换今天/24h/7天/30天/全部时会得到不同的真实数字，而不是只改文案。

use rusqlite::{params, Connection};
use serde::Serialize;
use std::collections::BTreeMap;
use std::path::PathBuf;
use std::sync::Mutex;

#[derive(Clone, Debug)]
pub struct NewUsageEvent {
    pub channel_id: String,
    pub model: String,
    pub task_id: Option<u64>,
    pub input_tokens: Option<u64>,
    pub output_tokens: Option<u64>,
    pub total_tokens: Option<u64>,
    pub success: bool,
    pub duration_ms: u64,
    pub at_ms: u64,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct UsageChannelSummary {
    pub channel_id: String,
    pub requests: u64,
    pub success: u64,
    pub failed: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub total_tokens: u64,
    pub reported_requests: u64,
    pub last_at_ms: u64,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct UsageModelSummary {
    pub channel_id: String,
    pub model: String,
    pub requests: u64,
    pub failed: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub total_tokens: u64,
    pub reported_requests: u64,
    pub last_at_ms: u64,
}

#[derive(Clone, Debug, Default, Serialize)]
pub struct UsageTaskSummary {
    pub task_id: u64,
    pub requests: u64,
    pub failed: u64,
    pub total_tokens: u64,
    pub models: Vec<String>,
    pub last_at_ms: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct UsagePoint {
    pub at_ms: u64,
    pub label: String,
    pub requests: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub total_tokens: u64,
}

#[derive(Clone, Debug, Serialize)]
pub struct UsageHistory {
    pub range: String,
    pub range_label: String,
    pub start_ms: u64,
    pub end_ms: u64,
    pub requests: u64,
    pub success: u64,
    pub failed: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub total_tokens: u64,
    pub reported_requests: u64,
    pub channels: Vec<UsageChannelSummary>,
    pub models: Vec<UsageModelSummary>,
    pub tasks: Vec<UsageTaskSummary>,
    pub series: Vec<UsagePoint>,
    pub has_data: bool,
    pub source: String,
}

pub struct UsageEventStore {
    path: PathBuf,
    lock: Mutex<()>,
}

fn clean(value: &str) -> String {
    value
        .chars()
        .filter(|ch| !ch.is_control())
        .take(160)
        .collect()
}

impl UsageEventStore {
    pub fn open(path: PathBuf) -> Result<Self, String> {
        let store = Self {
            path,
            lock: Mutex::new(()),
        };
        {
            let _guard = store.lock.lock().map_err(|_| "无法连接用量数据库")?;
            let connection = Connection::open(&store.path).map_err(|_| "无法打开用量数据库")?;
            connection
                .execute_batch(
                    "CREATE TABLE IF NOT EXISTS usage_events(
                        id INTEGER PRIMARY KEY AUTOINCREMENT,
                        channel_id TEXT NOT NULL,
                        model TEXT NOT NULL,
                        task_id INTEGER,
                        input_tokens INTEGER,
                        output_tokens INTEGER,
                        total_tokens INTEGER,
                        success INTEGER NOT NULL,
                        duration_ms INTEGER NOT NULL,
                        at_ms INTEGER NOT NULL
                    );
                    CREATE INDEX IF NOT EXISTS usage_events_at ON usage_events(at_ms);",
                )
                .map_err(|_| "创建用量事件表失败")?;
        }
        Ok(store)
    }

    pub fn record(&self, event: &NewUsageEvent) -> Result<(), String> {
        let _guard = self.lock.lock().map_err(|_| "用量数据库锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "用量数据库不可用")?;
        connection
            .execute(
                "INSERT INTO usage_events(channel_id,model,task_id,input_tokens,output_tokens,total_tokens,success,duration_ms,at_ms)
                 VALUES(?1,?2,?3,?4,?5,?6,?7,?8,?9)",
                params![
                    clean(&event.channel_id),
                    clean(&event.model),
                    event.task_id.map(|value| value as i64),
                    event.input_tokens.map(|value| value as i64),
                    event.output_tokens.map(|value| value as i64),
                    event.total_tokens.map(|value| value as i64),
                    if event.success { 1i64 } else { 0i64 },
                    event.duration_ms.min(i64::MAX as u64) as i64,
                    event.at_ms.min(i64::MAX as u64) as i64,
                ],
            )
            .map_err(|_| "写入用量事件失败")?;
        Ok(())
    }

    /// 任务23：客户端上行读取——按自增 id 增量取未上传事件（离线队列由 SQLite 保留）。
    pub fn events_after(&self, after_id: i64, limit: usize) -> Result<Vec<(i64, NewUsageEvent)>, String> {
        let _guard = self.lock.lock().map_err(|_| "用量数据库锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "用量数据库不可用")?;
        let mut statement = connection.prepare(
            "SELECT id,channel_id,model,task_id,input_tokens,output_tokens,total_tokens,success,duration_ms,at_ms
             FROM usage_events WHERE id>?1 ORDER BY id LIMIT ?2").map_err(|_| "读取用量事件失败")?;
        let rows = statement.query_map(params![after_id, limit.clamp(1, 500) as i64], |row| Ok((row.get::<_, i64>(0)?, NewUsageEvent {
            channel_id: row.get(1)?, model: row.get(2)?, task_id: row.get::<_, Option<i64>>(3)?.map(|value| value.max(0) as u64),
            input_tokens: row.get::<_, Option<i64>>(4)?.map(|value| value.max(0) as u64),
            output_tokens: row.get::<_, Option<i64>>(5)?.map(|value| value.max(0) as u64),
            total_tokens: row.get::<_, Option<i64>>(6)?.map(|value| value.max(0) as u64),
            success: row.get::<_, i64>(7)? != 0, duration_ms: row.get::<_, i64>(8)?.max(0) as u64, at_ms: row.get::<_, i64>(9)?.max(0) as u64,
        }))).map_err(|_| "读取用量事件失败")?;
        rows.collect::<Result<Vec<_>, _>>().map_err(|_| "读取用量事件失败".into())
    }
    pub fn pending_after(&self, after_id: i64) -> Result<u64, String> {
        let _guard = self.lock.lock().map_err(|_| "用量数据库锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "用量数据库不可用")?;
        connection.query_row("SELECT COUNT(*) FROM usage_events WHERE id>?1", params![after_id], |row| row.get::<_, i64>(0))
            .map(|value| value.max(0) as u64).map_err(|_| "读取待上行数量失败".into())
    }

    /// 按时间范围从真实 usage_events 重新聚合。
    pub fn history(&self, range: &str, now_ms: u64) -> Result<UsageHistory, String> {
        let range = match range {
            "today" | "24h" | "7d" | "30d" | "all" => range,
            _ => "today",
        };
        let start_ms = range_start(range, now_ms);
        let _guard = self.lock.lock().map_err(|_| "用量数据库锁不可用")?;
        let connection = Connection::open(&self.path).map_err(|_| "用量数据库不可用")?;
        let mut statement = connection
            .prepare(
                "SELECT channel_id,model,task_id,input_tokens,output_tokens,total_tokens,success,duration_ms,at_ms
                 FROM usage_events WHERE at_ms>=?1 AND at_ms<=?2 ORDER BY at_ms ASC",
            )
            .map_err(|_| "读取用量事件失败")?;
        let rows = statement
            .query_map(params![start_ms as i64, now_ms as i64], |row| {
                let channel_id: String = row.get(0)?;
                let input: Option<i64> = row.get(3)?;
                let output: Option<i64> = row.get(4)?;
                let total: Option<i64> = row.get(5)?;
                let success: i64 = row.get(6)?;
                let at_ms: i64 = row.get(8)?;
                let model: String = row.get(1)?;
                let task_id: Option<i64> = row.get(2)?;
                Ok((
                    channel_id,
                    model,
                    task_id,
                    input.unwrap_or(0).max(0) as u64,
                    output.unwrap_or(0).max(0) as u64,
                    total.unwrap_or(0).max(0) as u64,
                    input.is_some() || output.is_some() || total.is_some(),
                    success != 0,
                    at_ms.max(0) as u64,
                ))
            })
            .map_err(|_| "读取用量事件失败")?;

        let mut channels: BTreeMap<String, UsageChannelSummary> = BTreeMap::new();
        let mut models: BTreeMap<String, UsageModelSummary> = BTreeMap::new();
        let mut tasks: BTreeMap<u64, UsageTaskSummary> = BTreeMap::new();
        let mut series: BTreeMap<i64, UsagePoint> = BTreeMap::new();
        let mut requests = 0u64;
        let mut success = 0u64;
        let mut failed = 0u64;
        let mut input_tokens = 0u64;
        let mut output_tokens = 0u64;
        let mut total_tokens = 0u64;
        let mut reported_requests = 0u64;
        for row in rows {
            let Ok((
                channel_id,
                model,
                task_id,
                input,
                output,
                total,
                reported,
                ok,
                at_ms,
            )) = row
            else {
                continue;
            };
            requests += 1;
            if ok {
                success += 1;
            } else {
                failed += 1;
            }
            if reported {
                reported_requests += 1;
            }
            input_tokens = input_tokens.saturating_add(input);
            output_tokens = output_tokens.saturating_add(output);
            total_tokens = total_tokens.saturating_add(total);
            let channel = channels.entry(channel_id.clone()).or_default();
            channel.channel_id = channel_id;
            channel.requests += 1;
            if ok {
                channel.success += 1;
            } else {
                channel.failed += 1;
            }
            if reported {
                channel.reported_requests += 1;
            }
            channel.input_tokens = channel.input_tokens.saturating_add(input);
            channel.output_tokens = channel.output_tokens.saturating_add(output);
            channel.total_tokens = channel.total_tokens.saturating_add(total);
            channel.last_at_ms = channel.last_at_ms.max(at_ms);
            let mkey = format!("{}/{model}", channel.channel_id);
            let mrow = models.entry(mkey).or_default();
            mrow.channel_id = channel.channel_id.clone();
            mrow.model = model.clone();
            mrow.requests += 1;
            if !ok { mrow.failed += 1; }
            if reported { mrow.reported_requests += 1; }
            mrow.input_tokens = mrow.input_tokens.saturating_add(input);
            mrow.output_tokens = mrow.output_tokens.saturating_add(output);
            mrow.total_tokens = mrow.total_tokens.saturating_add(total);
            mrow.last_at_ms = mrow.last_at_ms.max(at_ms);
            if let Some(tid) = task_id.filter(|v| *v > 0) {
                let trow = tasks.entry(tid as u64).or_default();
                trow.task_id = tid as u64;
                trow.requests += 1;
                if !ok { trow.failed += 1; }
                trow.total_tokens = trow.total_tokens.saturating_add(total);
                if !model.is_empty() && !trow.models.contains(&model) { trow.models.push(model.clone()); }
                trow.last_at_ms = trow.last_at_ms.max(at_ms);
            }
            // 时间轴柱状图：今天/24 小时按小时分桶，其余按天（与 Magpie 用量页一致）
            let hourly = matches!(range, "today" | "24h");
            let bucket = if hourly { hour_start(at_ms) } else { day_start(at_ms) };
            let point = series.entry(bucket).or_insert_with(|| UsagePoint {
                at_ms: bucket.max(0) as u64,
                label: if hourly { hour_label(bucket) } else { day_label(bucket) },
                requests: 0,
                input_tokens: 0,
                output_tokens: 0,
                total_tokens: 0,
            });
            point.requests += 1;
            point.input_tokens = point.input_tokens.saturating_add(input);
            point.output_tokens = point.output_tokens.saturating_add(output);
            point.total_tokens = point.total_tokens.saturating_add(total);
        }
        let mut channels: Vec<UsageChannelSummary> = channels.into_values().collect();
        channels.sort_by(|a, b| {
            b.requests
                .cmp(&a.requests)
                .then_with(|| b.total_tokens.cmp(&a.total_tokens))
        });
        let mut models: Vec<UsageModelSummary> = models.into_values().collect();
        models.sort_by(|a, b| b.total_tokens.cmp(&a.total_tokens).then(b.requests.cmp(&a.requests)));
        let mut tasks: Vec<UsageTaskSummary> = tasks.into_values().collect();
        tasks.sort_by(|a, b| b.total_tokens.cmp(&a.total_tokens).then(b.requests.cmp(&a.requests)));
        Ok(UsageHistory {
            range: range.into(),
            range_label: range_label(range).into(),
            start_ms,
            end_ms: now_ms,
            requests,
            success,
            failed,
            input_tokens,
            output_tokens,
            total_tokens,
            reported_requests,
            channels,
            models,
            tasks,
            series: series.into_values().collect(),
            has_data: requests > 0,
            source: "本机 usage_events · 真实模型调用记录".into(),
        })
    }
}

fn range_label(range: &str) -> &'static str {
    match range {
        "today" => "今天",
        "24h" => "24 小时",
        "7d" => "7 天",
        "30d" => "30 天",
        _ => "全部",
    }
}

fn range_start(range: &str, now_ms: u64) -> u64 {
    match range {
        "today" => local_midnight(now_ms),
        "24h" => now_ms.saturating_sub(24 * 60 * 60 * 1000),
        "7d" => now_ms.saturating_sub(7 * 24 * 60 * 60 * 1000),
        "30d" => now_ms.saturating_sub(30 * 24 * 60 * 60 * 1000),
        _ => 0,
    }
}

fn local_midnight(now_ms: u64) -> u64 {
    use chrono::{Local, TimeZone};
    let Some(now) = Local.timestamp_millis_opt(now_ms.min(i64::MAX as u64) as i64).single() else {
        return now_ms.saturating_sub(24 * 60 * 60 * 1000);
    };
    now.date_naive()
        .and_hms_opt(0, 0, 0)
        .and_then(|value| Local.from_local_datetime(&value).single())
        .map(|value| value.timestamp_millis().max(0) as u64)
        .unwrap_or_else(|| now_ms.saturating_sub(24 * 60 * 60 * 1000))
}

fn day_start(at_ms: u64) -> i64 {
    use chrono::{Local, TimeZone};
    let Some(at) = Local.timestamp_millis_opt(at_ms.min(i64::MAX as u64) as i64).single() else {
        return 0;
    };
    at.date_naive()
        .and_hms_opt(0, 0, 0)
        .and_then(|value| Local.from_local_datetime(&value).single())
        .map(|value| value.timestamp_millis().max(0))
        .unwrap_or(0)
}

fn hour_start(at_ms: u64) -> i64 {
    use chrono::{Local, TimeZone, Timelike};
    let Some(at) = Local.timestamp_millis_opt(at_ms.min(i64::MAX as u64) as i64).single() else {
        return 0;
    };
    at.date_naive()
        .and_hms_opt(at.hour(), 0, 0)
        .and_then(|value| Local.from_local_datetime(&value).single())
        .map(|value| value.timestamp_millis().max(0))
        .unwrap_or(0)
}

fn hour_label(at_ms: i64) -> String {
    use chrono::{Local, TimeZone};
    Local
        .timestamp_millis_opt(at_ms)
        .single()
        .map(|value| value.format("%H:00").to_string())
        .unwrap_or_default()
}

fn day_label(at_ms: i64) -> String {
    use chrono::{Local, TimeZone};
    Local
        .timestamp_millis_opt(at_ms)
        .single()
        .map(|value| value.format("%m-%d").to_string())
        .unwrap_or_default()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn ranges_recompute_from_real_events() {
        let dir = std::env::temp_dir().join(format!(
            "yanban-usage-store-test-{}-{}",
            std::process::id(),
            crate::usage::now_ms()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let store = UsageEventStore::open(dir.join("yanban.db")).unwrap();
        let now = crate::usage::now_ms();
        for (days_ago, tokens) in [(0u64, 10u64), (2, 20), (10, 30), (40, 40)] {
            store
                .record(&NewUsageEvent {
                    channel_id: "magpie".into(),
                    model: "m".into(),
                    task_id: Some(1),
                    input_tokens: Some(tokens),
                    output_tokens: Some(1),
                    total_tokens: Some(tokens + 1),
                    success: true,
                    duration_ms: 100,
                    at_ms: now.saturating_sub(days_ago * 24 * 60 * 60 * 1000 + 60_000),
                })
                .unwrap();
        }
        let today = store.history("today", now).unwrap();
        let week = store.history("7d", now).unwrap();
        let month = store.history("30d", now).unwrap();
        let all = store.history("all", now).unwrap();
        assert_eq!(today.requests, 1);
        assert_eq!(week.requests, 2);
        assert_eq!(month.requests, 3);
        assert_eq!(all.requests, 4);
        assert_eq!(month.total_tokens, 10 + 1 + 20 + 1 + 30 + 1);
        assert_eq!(all.channels.len(), 1);
        assert_eq!(all.series.iter().map(|p| p.input_tokens).sum::<u64>(), 100);
        assert_eq!(all.series.iter().map(|p| p.output_tokens).sum::<u64>(), 4);
        assert!(today.series.iter().all(|p| p.label.ends_with(":00")));
        assert_eq!(all.channels[0].channel_id, "magpie");
        let raw = std::fs::read(dir.join("yanban.db")).unwrap();
        let text = String::from_utf8_lossy(&raw);
        assert!(!text.contains("sk-"));
        let _ = std::fs::remove_dir_all(&dir);
    }

    #[test]
    fn empty_history_is_explicit_not_zero_fake() {
        let dir = std::env::temp_dir().join(format!(
            "yanban-usage-empty-test-{}-{}",
            std::process::id(),
            crate::usage::now_ms()
        ));
        std::fs::create_dir_all(&dir).unwrap();
        let store = UsageEventStore::open(dir.join("yanban.db")).unwrap();
        let history = store.history("today", crate::usage::now_ms()).unwrap();
        assert!(!history.has_data);
        assert_eq!(history.requests, 0);
        assert!(history.channels.is_empty());
        let _ = std::fs::remove_dir_all(&dir);
    }
}
