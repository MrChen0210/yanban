//! Local plugin registry. A plugin is a validated manifest that contributes one
//! or more skills to the real skill library; removing it really removes those
//! skills from the task tool set. No plugin code is executed.
use crate::skills::{Skill, valid_id};
use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PluginSkillManifest {
    pub name: String,
    #[serde(default)]
    pub description: String,
    pub instructions: String,
    #[serde(default)]
    pub original_name: String,
    #[serde(default)]
    pub category: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PluginManifest {
    pub schema_version: u32,
    pub id: String,
    pub name: String,
    pub version: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub author: String,
    #[serde(default)]
    pub category: String,
    pub skills: Vec<PluginSkillManifest>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct PluginRecord {
    pub id: String,
    pub name: String,
    pub version: String,
    pub description: String,
    pub author: String,
    pub category: String,
    pub skill_ids: Vec<String>,
    pub installed_at_ms: u64,
}

#[derive(Debug, Clone, Serialize)]
pub struct PluginView {
    pub plugins: Vec<PluginRecord>,
    pub registry_path: String,
}

pub struct PluginStore {
    directory: PathBuf,
    plugins: Vec<PluginRecord>,
}

impl PluginStore {
    pub fn open(directory: PathBuf) -> Result<Self, String> {
        std::fs::create_dir_all(&directory).map_err(|_| "创建插件注册表目录失败")?;
        let path = directory.join("registry.json");
        let plugins = if path.exists() {
            let bytes = std::fs::read(&path).map_err(|_| "读取插件注册表失败")?;
            if bytes.len() > 4 * 1024 * 1024 {
                return Err("插件注册表超限".into());
            }
            serde_json::from_slice::<Vec<PluginRecord>>(&bytes).map_err(|_| "插件注册表格式无效")?
        } else {
            Vec::new()
        };
        Ok(Self { directory, plugins })
    }

    pub fn view(&self) -> PluginView {
        PluginView {
            plugins: self.plugins.clone(),
            registry_path: self.directory.join("registry.json").display().to_string(),
        }
    }

    fn save(&self) -> Result<(), String> {
        let bytes = serde_json::to_vec_pretty(&self.plugins).map_err(|_| "插件注册表编码失败")?;
        let temp = self.directory.join("registry.tmp");
        std::fs::write(&temp, bytes).map_err(|_| "写入插件注册表失败")?;
        std::fs::rename(temp, self.directory.join("registry.json")).map_err(|_| "提交插件注册表失败".into())
    }

    pub fn validate_manifest(manifest: &PluginManifest) -> Result<(), String> {
        if manifest.schema_version != 1 {
            return Err("插件 manifest 版本必须是 1".into());
        }
        if !valid_id(&manifest.id) || manifest.id.len() > 64 {
            return Err("插件 ID 需为 1–64 位小写字母、数字或短横线".into());
        }
        if manifest.name.trim().is_empty() || manifest.name.len() > 160 {
            return Err("插件名称不能为空且最长 160 字节".into());
        }
        semver::Version::parse(&manifest.version).map_err(|_| "插件版本需为语义化版本")?;
        if manifest.skills.is_empty() || manifest.skills.len() > 32 {
            return Err("插件需包含 1–32 个技能".into());
        }
        for skill in &manifest.skills {
            if skill.name.trim().is_empty() || skill.name.len() > 160 || skill.instructions.trim().is_empty() || skill.instructions.len() > 48 * 1024 {
                return Err("插件技能名称或正文无效".into());
            }
        }
        Ok(())
    }

    /// Convert a validated manifest into real skills. The plugin id is embedded
    /// in each skill id so removal can find them deterministically.
    pub fn skills_from_manifest(manifest: &PluginManifest) -> Result<Vec<Skill>, String> {
        Self::validate_manifest(manifest)?;
        let mut skills = Vec::new();
        for (index, item) in manifest.skills.iter().enumerate() {
            let raw_id = format!("plugin-{}-{}", manifest.id, index + 1);
            let id = if raw_id.len() > 80 { raw_id[..80].trim_end_matches('-').to_string() } else { raw_id };
            skills.push(Skill {
                id,
                name: item.name.clone(),
                description: if item.description.trim().is_empty() { item.name.clone() } else { item.description.clone() },
                version: manifest.version.clone(),
                trigger: format!("安装插件「{}」后，在适合该技能的任务中使用", manifest.name),
                category: if item.category.trim().is_empty() { "插件".into() } else { item.category.clone() },
                instructions: item.instructions.clone(),
                original_name: item.original_name.clone(),
                license: format!("插件「{}」· {}", manifest.name, if manifest.author.is_empty() { "作者未提供" } else { &manifest.author }),
                scripts: vec![],
                resources: vec![],
                builtin: false,
            });
            let skill = skills.pop().unwrap();
            skills.push(skill);
        }
        Ok(skills)
    }

    pub fn record_install(&mut self, manifest: &PluginManifest, skill_ids: Vec<String>, now: u64) -> Result<PluginRecord, String> {
        if self.plugins.iter().any(|plugin| plugin.id == manifest.id) {
            return Err("插件 ID 已安装，请先移除旧版本".into());
        }
        let record = PluginRecord {
            id: manifest.id.clone(),
            name: manifest.name.clone(),
            version: manifest.version.clone(),
            description: manifest.description.clone(),
            author: manifest.author.clone(),
            category: manifest.category.clone(),
            skill_ids,
            installed_at_ms: now,
        };
        self.plugins.push(record.clone());
        self.save()?;
        Ok(record)
    }

    pub fn remove(&mut self, id: &str) -> Result<PluginRecord, String> {
        let index = self.plugins.iter().position(|plugin| plugin.id == id).ok_or("找不到插件")?;
        let record = self.plugins.remove(index);
        self.save()?;
        Ok(record)
    }

    pub fn manifest_from_bytes(name: &str, bytes: &[u8]) -> Result<PluginManifest, String> {
        if bytes.len() > 2 * 1024 * 1024 {
            return Err("插件 manifest 超过 2 MiB".into());
        }
        let lower = name.to_lowercase();
        if lower.ends_with(".zip") {
            let files = crate::skill_store::unzip(bytes)?;
            let manifest = files.get("plugin.json").or_else(|| files.get("PLUGIN.json")).ok_or("ZIP 内缺少 plugin.json")?;
            return serde_json::from_slice(manifest).map_err(|_| "plugin.json 格式无效".to_string());
        }
        if !lower.ends_with(".json") {
            return Err("上传插件请选择 .json manifest 或包含 plugin.json 的 .zip".into());
        }
        serde_json::from_slice(bytes).map_err(|_| "插件 manifest 需为有效 JSON".to_string())
    }

    pub fn plugin_dir(&self, id: &str) -> PathBuf {
        self.directory.join("packages").join(id)
    }

    pub fn archive_manifest(&self, id: &str, manifest: &PluginManifest) -> Result<(), String> {
        let dir = self.plugin_dir(id);
        std::fs::create_dir_all(&dir).map_err(|_| "创建插件目录失败")?;
        let bytes = serde_json::to_vec_pretty(manifest).map_err(|_| "插件 manifest 编码失败")?;
        std::fs::write(dir.join("plugin.json"), bytes).map_err(|_| "保存插件 manifest 失败".to_string())
    }

    pub fn remove_archive(&self, id: &str) {
        let dir = self.plugin_dir(id);
        if dir.exists() {
            let _ = std::fs::remove_dir_all(dir);
        }
    }
}

pub fn manifest_path(directory: &Path) -> PathBuf {
    directory.join("registry.json")
}
