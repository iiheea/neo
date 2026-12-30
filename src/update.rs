use crate::{
    app::RainApp,
    kernels::{transfer, verify},
};
use serde_json::Value;
use std::{
    fs,
    path::{Path, PathBuf},
    process::Command,
    sync::{
        Arc,
        atomic::{AtomicU8, Ordering},
    },
    thread::JoinHandle,
};
pub(crate) const REPO: &str = "iiheea/neo";
const LIMIT: u64 = 256 * 1024 * 1024;
#[derive(Clone)]
pub struct Release {
    version: String,
    url: String,
    digest: String,
    size: u64,
}
pub(crate) fn version(s: &str) -> Option<[u32; 3]> {
    let mut values = [0; 3];
    let mut parts = s.strip_prefix('v').unwrap_or(s).split('.');
    for value in &mut values {
        let part = parts.next()?;
        *value = part.parse().ok()?;
        if part != value.to_string() {
            return None;
        }
    }
    if parts.next().is_some() {
        return None;
    }
    Some(values)
}
fn release(j: &Value) -> Result<Option<Release>, String> {
    if j["draft"] != false || j["prerelease"] != false {
        return Err("版本尚未正式发布".into());
    }
    let tag = j["tag_name"].as_str().ok_or("缺少版本")?;
    if version(tag).ok_or("版本格式无效")? <= version(env!("CARGO_PKG_VERSION")).unwrap() {
        return Ok(None);
    }
    let v = tag.trim_start_matches('v');
    let name = format!("Rain-setup-{v}.exe");
    let url = format!("https://github.com/{REPO}/releases/download/{tag}/{name}");
    let mut assets = j["assets"]
        .as_array()
        .ok_or("缺少安装资源")?
        .iter()
        .filter(|a| a["name"] == name);
    let asset = assets.next().ok_or("本次发布没有 Windows 安装包")?;
    if assets.next().is_some() || asset["browser_download_url"] != url {
        return Err("安装包来源或数量不符".into());
    }
    let size = asset["size"]
        .as_u64()
        .filter(|s| (1024..=LIMIT).contains(s))
        .ok_or("安装包大小异常")?;
    let digest = asset["digest"]
        .as_str()
        .and_then(|s| s.strip_prefix("sha256:"))
        .filter(|s| s.len() == 64 && s.bytes().all(|b| b.is_ascii_hexdigit()))
        .ok_or("发布页缺少有效校验值")?
        .to_ascii_lowercase();
    Ok(Some(Release {
        version: v.into(),
        url,
        digest,
        size,
    }))
}

pub enum ResultState {
    Current,
    Available(Release),
    Ready(Release, PathBuf),
}
pub struct Update {
    task: Option<JoinHandle<Result<ResultState, String>>>,
    stop: Arc<AtomicU8>,
    pub result: Option<ResultState>,
    downloading: bool,
}
impl Drop for Update {
    fn drop(&mut self) {
        self.stop.store(2, Ordering::Release);
        if let Some(t) = self.task.take() {
            let _ = t.join();
        }
    }
}
fn check(dir: &Path, stop: &AtomicU8, proxy: Option<u16>) -> Result<Option<Release>, String> {
    let metadata = dir.join("rain-release.json");
    transfer(
        &format!("https://api.github.com/repos/{REPO}/releases/latest"),
        &metadata,
        false,
        4 * 1024 * 1024,
        stop,
        proxy,
        |_| {},
    )?;
    let data = fs::read(&metadata).map_err(|_| "读取版本失败")?;
    release(&serde_json::from_slice(&data).map_err(|_| "版本信息无效")?)
}
fn download(
    r: &Release,
    dir: &Path,
    stop: &AtomicU8,
    proxy: Option<u16>,
) -> Result<PathBuf, String> {
    let file = dir.join(format!("Rain-setup-{}.exe", r.version));
    let part = file.with_extension("part");
    if fs::metadata(&part).is_ok_and(|m| m.len() > r.size) {
        fs::remove_file(&part).map_err(|_| "缓存重置失败")?;
    }
    if !fs::metadata(&part).is_ok_and(|m| m.len() == r.size) {
        transfer(&r.url, &part, true, r.size, stop, proxy, |_| {})?;
    }
    if fs::metadata(&part).map_or(0, |m| m.len()) != r.size {
        return Err("下载中断，重试可继续".into());
    }
    if let Err(e) = verify(&part, &r.digest, stop) {
        if stop.load(Ordering::Acquire) == 0 {
            let _ = fs::remove_file(&part);
        }
        return Err(e);
    }
    fs::rename(&part, &file).map_err(|_| "无法保存安装包")?;
    Ok(file)
}
impl Update {
    pub fn button(&self) -> (&'static str, String) {
        if self.task.is_some() {
            return (
                if self.downloading {
                    "下载中"
                } else {
                    "检查中"
                },
                "Windows".into(),
            );
        }
        match &self.result {
            Some(ResultState::Ready(r, _)) => ("安装更新", format!("{} 已校验", r.version)),
            Some(ResultState::Available(r)) => ("下载更新", format!("发现 {}", r.version)),
            Some(ResultState::Current) => ("重新检查", "已是最新版本".into()),
            _ => ("检查更新", "Windows".into()),
        }
    }
}

impl RainApp {
    pub fn update_action(&mut self, ctx: &egui::Context) {
        if self.update_job.as_ref().is_some_and(|u| u.task.is_some()) {
            return;
        }
        if let Some(ResultState::Ready(r, path)) =
            self.update_job.as_ref().and_then(|u| u.result.as_ref())
        {
            if self.download.as_ref().is_some_and(|d| d.running)
                || self.stopping.is_some()
                || self.launching.is_some()
            {
                self.notice("请等待进行中的任务完成", true);
                return;
            }
            if verify(path, &r.digest, &AtomicU8::new(0)).is_err() {
                self.update_job = None;
                self.problem("安装包校验失败");
                return;
            }
            if Command::new(path).arg("/NORESTART").spawn().is_err() {
                self.problem("安装器未能启动");
                return;
            }
            crate::tray::quit();
            ctx.send_viewport_cmd(egui::ViewportCommand::Close);
            return;
        }
        let wanted = match self.update_job.as_ref().and_then(|u| u.result.as_ref()) {
            Some(ResultState::Available(r)) => Some(r.clone()),
            _ => None,
        };
        let downloading = wanted.is_some();
        let dir = self.path.with_file_name("app-update");
        let proxy = self.core.as_ref().map(|c| c.http);
        let stop = Arc::new(AtomicU8::new(0));
        let flag = stop.clone();
        let ctx = ctx.clone();
        let task = std::thread::spawn(move || {
            let result = (|| {
                fs::create_dir_all(&dir).map_err(|_| "无法创建升级目录")?;
                match wanted {
                    None => Ok(check(&dir, &flag, proxy)?
                        .map_or(ResultState::Current, ResultState::Available)),
                    Some(r) => {
                        let path = download(&r, &dir, &flag, proxy)?;
                        Ok(ResultState::Ready(r, path))
                    }
                }
            })();
            ctx.request_repaint();
            result
        });
        self.update_job = Some(Update {
            task: Some(task),
            stop,
            result: None,
            downloading,
        });
    }

    pub fn update_poll(&mut self, ctx: &egui::Context) {
        let Some(u) = self.update_job.as_mut() else {
            return;
        };
        let Some(t) = &u.task else { return };
        if !t.is_finished() {
            ctx.request_repaint_after(std::time::Duration::from_millis(240));
            return;
        }
        match u
            .task
            .take()
            .unwrap()
            .join()
            .unwrap_or_else(|_| Err("更新任务异常".into()))
        {
            Ok(r) => {
                u.result = Some(r);
            }
            Err(e) => {
                self.notice("软件更新失败，请查看日志", true);
                self.log(3, format!("软件更新：{e}"))
            }
        }
    }
}
#[cfg(test)]
#[test]
fn pinned_release() {
    let current = env!("CARGO_PKG_VERSION");
    let [major, minor, patch] = version(current).unwrap();
    let next = format!("{major}.{minor}.{}", patch + 1);
    let name = format!("Rain-setup-{next}.exe");
    let mut j = serde_json::json!({
        "draft":false, "prerelease":false, "tag_name":format!("v{next}"),
        "assets":[{
            "name":name, "size":4096,
            "digest":format!("sha256:{}", "a".repeat(64)),
            "browser_download_url":format!("https://github.com/iiheea/neo/releases/download/v{next}/{name}")
        }]
    });
    assert_eq!(release(&j).unwrap().unwrap().version, next);
    j["tag_name"] = format!("v{current}").into();
    assert!(release(&j).unwrap().is_none());
    j["tag_name"] = format!("v{next}").into();
    j["assets"][0]["browser_download_url"] =
        format!("https://github.com/other/neo/releases/download/v{next}/{name}").into();
    assert!(release(&j).is_err());
    j["assets"][0]["browser_download_url"] = "https://example.org/Rain.exe".into();
    assert!(release(&j).is_err());
    j["tag_name"] = "v0.3.1".into();
    assert!(release(&j).unwrap().is_none());
    j["tag_name"] = format!("v{next}-beta").into();
    assert!(release(&j).is_err());
}
