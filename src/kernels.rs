//! On-demand kernel transfers and atomic replacement. Independent version
//! checks only run after a healthy session, or on an explicit user request.
#[path = "kernel_paths.rs"]
mod paths;
#[path = "kernel_preflight.rs"]
pub(crate) mod preflight;
#[path = "kernel_updates.rs"]
mod updates;
use crate::{app::RainApp, engine::Engine, glass::*};
use egui::{Context, Rect, Ui};
use paths::{Access, Plan};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::{Read, Write},
    os::windows::process::CommandExt,
    path::{Path, PathBuf},
    process::{Command, Stdio},
    sync::{
        Arc,
        atomic::{AtomicU8, Ordering},
        mpsc::{self, Receiver, Sender},
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};
pub(crate) use updates::{Center, Preferences};

const MAX_ARCHIVE: u64 = 128 * 1024 * 1024;
const MAX_EXE: u64 = 256 * 1024 * 1024;
#[derive(Clone, Debug)]
pub(crate) enum State {
    Preparing,
    Via(Access),
    Limited(usize, u64),
    Fallback(String),
    Found(Manifest),
    Downloading(u64, u64),
    Verifying,
    Installing,
    Checked,
    Listed(String),
    Cached(Manifest),
    Installed(String),
    Current(String),
    Paused,
    Failed(String),
    Cancelled,
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Purpose {
    Check { automatic: bool },
    Fetch,
    Install,
}

pub(crate) struct Download {
    pub engine: Engine,
    pub state: State,
    pub running: bool,
    purpose: Purpose,
    cache: PathBuf,
    known: Option<Manifest>,
    access: Option<Access>,
    fallback: Option<String>,
    retry: [u64; 2],
    command: Arc<AtomicU8>,
    halt: Arc<std::sync::atomic::AtomicBool>,
    receiver: Receiver<State>,
    thread: Option<JoinHandle<()>>,
}
impl Drop for Download {
    fn drop(&mut self) {
        // Only an explicit discard clears a checkpoint.
        self.pause();
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
    }
}
impl Download {
    #[cfg(test)]
    pub(crate) fn for_layout(state: State) -> Self {
        Self {
            engine: Engine::Xray,
            running: matches!(
                state,
                State::Preparing | State::Downloading(..) | State::Verifying | State::Installing
            ),
            purpose: if matches!(state, State::Installing) {
                Purpose::Install
            } else {
                Purpose::Fetch
            },
            state,
            known: None,
            access: None,
            fallback: None,
            retry: [0; 2],
            cache: PathBuf::new(),
            command: Arc::new(AtomicU8::new(0)),
            halt: Arc::new(std::sync::atomic::AtomicBool::new(false)),
            receiver: mpsc::channel().1,
            thread: None,
        }
    }
    fn start(
        engine: Engine,
        cache: PathBuf,
        target: PathBuf,
        ctx: Context,
        purpose: Purpose,
        plan: Plan,
        trusted: Option<Manifest>,
    ) -> Self {
        let (tx, receiver) = mpsc::channel();
        let command = Arc::new(AtomicU8::new(0));
        let halt = Arc::new(std::sync::atomic::AtomicBool::new(false));
        let stop = command.clone();
        let cancel = halt.clone();
        let work = cache.clone();
        let thread = std::thread::spawn(move || {
            let result = {
                let mut job = paths::Session {
                    engine,
                    plan,
                    temporary: None,
                    command: &stop,
                    halt: &cancel,
                    tx: &tx,
                    ctx: &ctx,
                };
                run(&mut job, purpose, &work, &target, trusted)
            };
            // The borrowed process and its reservation are gone before the
            // main thread sees Cached, including self-updates.
            let state = match (result, stop.load(Ordering::Acquire)) {
                (Ok(v @ (State::Installed(_) | State::Current(_))), _) => v,
                (_, 2) => State::Cancelled,
                (_, 1) => State::Paused,
                (Ok(v), _) => v,
                (Err(e), _) => State::Failed(e),
            };
            if !matches!(purpose, Purpose::Check { .. })
                && matches!(
                    state,
                    State::Cancelled | State::Installed(_) | State::Current(_)
                )
            {
                clear_cache(&work);
            }
            let _ = tx.send(state);
            ctx.request_repaint();
        });
        Self {
            engine,
            cache,
            state: match purpose {
                Purpose::Install => State::Installing,
                _ => State::Preparing,
            },
            running: true,
            purpose,
            known: None,
            access: None,
            fallback: None,
            retry: [0; 2],
            command,
            halt,
            receiver,
            thread: Some(thread),
        }
    }
    pub(crate) fn installing(&self) -> bool {
        self.running && self.purpose == Purpose::Install
    }
    pub fn pause(&self) {
        let _ = self
            .command
            .compare_exchange(0, 1, Ordering::AcqRel, Ordering::Acquire);
        self.halt.store(true, Ordering::Release);
    }
    pub fn cancel(&self) {
        self.command.store(2, Ordering::Release);
        self.halt.store(true, Ordering::Release);
    }
    pub fn poll(&mut self) -> Option<State> {
        if !self.running {
            return None;
        }
        loop {
            let state = match self.receiver.try_recv() {
                Ok(v) => v,
                Err(mpsc::TryRecvError::Disconnected) if self.thread.is_some() => {
                    State::Failed("更新任务中断，请重试".into())
                }
                Err(_) => return None,
            };
            match state {
                State::Via(access) => self.access = Some(access),
                State::Fallback(reason) => self.fallback = Some(reason),
                State::Limited(i, until) => self.retry[i] = until,
                State::Found(m) => self.known = Some(m),
                State::Preparing
                | State::Downloading(..)
                | State::Verifying
                | State::Installing => self.state = state,
                terminal => {
                    self.running = false;
                    self.state = terminal.clone();
                    return Some(terminal);
                }
            }
        }
    }
}
fn clear_cache(cache: &Path) {
    // Never recursively remove a directory supplied by the profile path.
    if cache.as_os_str().is_empty() {
        return;
    }
    for name in [
        "manifest.json",
        "release.json",
        "archive.zip.part",
        "archive.zip.slice",
        "archive.zip.curl-error",
        "release.curl-error",
    ] {
        let _ = fs::remove_file(cache.join(name));
    }
    let _ = fs::remove_dir(cache);
}
#[derive(Clone, Serialize, Deserialize, PartialEq, Debug)]
pub(crate) struct Manifest {
    version: String,
    url: String,
    #[serde(default)]
    asset: Option<String>,
    size: u64,
    sha256: String,
}
fn stopped(stop: &AtomicU8) -> Result<(), String> {
    if stop.load(Ordering::Acquire) == 0 {
        Ok(())
    } else {
        Err("下载已中止".into())
    }
}
fn curl() -> Command {
    let root = std::env::var_os("SystemRoot").unwrap_or_else(|| "C:/Windows".into());
    let mut c = Command::new(PathBuf::from(root).join("System32/curl.exe"));
    for name in [
        "HTTP_PROXY",
        "HTTPS_PROXY",
        "ALL_PROXY",
        "http_proxy",
        "https_proxy",
        "all_proxy",
    ] {
        c.env_remove(name);
    }
    c.creation_flags(0x08000000).args([
        "-q",
        "--silent",
        "--show-error",
        "--fail",
        "--location",
        "--proto",
        "=https",
        "--proto-redir",
        "=https",
        "--max-redirs",
        "5",
        "--connect-timeout",
        "10",
        "--speed-limit",
        "128",
        "--speed-time",
        "20",
        "--user-agent",
        concat!("Rain/", env!("CARGO_PKG_VERSION")),
    ]);
    c
}
pub(crate) fn transfer(
    url: &str,
    file: &Path,
    resume: bool,
    max: u64,
    stop: &AtomicU8,
    proxy: Option<u16>,
    mut progress: impl FnMut(u64),
) -> Result<(), String> {
    stopped(stop)?;
    let mut command = curl();
    if resume && max > 4 * 1024 * 1024 {
        // Do not strand a multi-megabyte update for half an hour on an
        // unusable link. Keep its actual offset for the other official path.
        command.args(["--speed-limit", "4096", "--speed-time", "18"]);
    }
    if url.starts_with("https://api.github.com/repos/") && url.contains("/releases/assets/") {
        command.args(["--header", "Accept: application/octet-stream"]);
    }
    if let Some(port) = proxy {
        command.args([
            "--proxy",
            &format!("http://127.0.0.1:{port}"),
            "--noproxy",
            "",
        ]);
    }
    #[cfg(test)]
    if url::Url::parse(url).is_ok_and(|u| u.scheme() == "http" && u.host_str() == Some("127.0.0.1"))
    {
        command.args(["--proto", "=http,https", "--proto-redir", "=http,https"]);
    }
    command
        .args([
            "--max-time",
            // A large archive may progress steadily on a slow link. A stall
            // is still caught by the low-speed timeout or explicit cancel.
            if resume || max > 4 * 1024 * 1024 {
                "1800"
            } else {
                "30"
            },
            "--max-filesize",
            &max.to_string(),
            "--output",
        ])
        .arg(file);
    if resume {
        command.args(["--continue-at", "-"]);
    }
    let mut child = command
        .arg(url)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "系统下载组件不可用")?;
    crate::win32::track_child(&mut child)?;
    let mut last = Instant::now() - Duration::from_secs(1);
    let result = loop {
        if stopped(stop).is_err() {
            let _ = child.kill();
            let _ = child.wait();
            break Err("下载已中止".into());
        }
        let length = fs::metadata(file).map_or(0, |m| m.len());
        if length > max {
            let _ = child.kill();
            let _ = child.wait();
            break Err("下载文件超过安全大小".into());
        }
        if last.elapsed() >= Duration::from_millis(250) {
            progress(length);
            last = Instant::now();
        }
        match child.try_wait() {
            Ok(Some(status)) if status.success() => {
                progress(length);
                break Ok(());
            }
            Ok(Some(status)) if resume && status.code() == Some(33) => {
                // A server that does not support Range cannot append to the
                // partial file. Restart cleanly; keep resumable errors intact.
                return transfer(url, file, false, max, stop, proxy, progress);
            }
            Ok(Some(status)) => {
                let code = status.code().unwrap_or(-1);
                let why = match code {
                    6 => "域名解析失败",
                    7 => "连接失败",
                    18 => "传输中断",
                    22 => "下载源拒绝请求",
                    28 => "超时或速度过低",
                    35 | 60 => "安全连接失败",
                    63 => "文件过大",
                    _ => "传输失败",
                };
                break Err(format!("{why}（{code}）"));
            }
            Err(_) => {
                let _ = child.kill();
                let _ = child.wait();
                break Err("下载进程异常".into());
            }
            _ => std::thread::sleep(Duration::from_millis(40)),
        }
    };
    result
}
// Read only the final response's status and range, ignoring any proxy CONNECT
// or redirect headers. Do not retain signed redirect locations on disk.
fn is_range(headers: &[u8], start: u64, end: u64, total: u64) -> bool {
    let mut partial = false;
    let mut range = None;
    for line in headers.split(|&b| b == b'\n') {
        if line.starts_with(b"HTTP/") {
            // HTTP/2 status lines can end at the status code (no reason phrase).
            partial = line
                .split(|b| b.is_ascii_whitespace())
                .filter(|s| !s.is_empty())
                .nth(1)
                == Some(b"206".as_slice());
            range = None;
        } else if let Some(colon) = line.iter().position(|&b| b == b':')
            && line[..colon].eq_ignore_ascii_case(b"content-range")
        {
            if range.is_some() {
                return false;
            }
            range = std::str::from_utf8(&line[colon + 1..]).ok().map(str::trim);
        }
    }
    partial && range == Some(format!("bytes {start}-{end}/{total}").as_str())
}
fn ranged_asset(
    url: &str,
    file: &Path,
    size: u64,
    stop: &AtomicU8,
    proxy: Option<u16>,
    mut progress: impl FnMut(u64),
) -> Result<(), String> {
    const BLOCK: u64 = 4 * 1024 * 1024;
    let part = file.with_extension("slice");
    let result = (|| {
        let mut start = fs::metadata(file).map_or(0, |m| m.len());
        let mut retries = 0;
        while start < size {
            stopped(stop)?;
            let count = (size - start).min(BLOCK);
            let end = start + count - 1;
            let mut command = curl();
            #[cfg(test)]
            if url.starts_with("http://127.0.0.1:") {
                command.args(["--proto", "=http,https"]);
            }
            if let Some(port) = proxy {
                command.args([
                    "--proxy",
                    &format!("http://127.0.0.1:{port}"),
                    "--noproxy",
                    "",
                ]);
            }
            let slice = fs::File::create(&part).map_err(|_| "下载缓存不可写")?;
            drop(slice);
            let mut child = command
                .args([
                    "--header",
                    "Accept: application/octet-stream",
                    "--range",
                    &format!("{start}-{end}"),
                    "--max-time",
                    "240",
                    "--max-filesize",
                    &count.to_string(),
                    "--dump-header",
                    "-",
                    "--output",
                ])
                .arg(&part)
                .arg(url)
                .stdin(Stdio::null())
                .stdout(Stdio::piped())
                .stderr(Stdio::null())
                .spawn()
                .map_err(|_| "系统下载组件不可用")?;
            crate::win32::track_child(&mut child)?;
            let output = child.stdout.take().unwrap();
            let reader = std::thread::spawn(move || {
                let mut headers = Vec::new();
                output.take(65537).read_to_end(&mut headers).is_ok()
                    && headers.len() <= 65536
                    && is_range(&headers, start, end, size)
            });
            let mut last = Instant::now() - Duration::from_secs(1);
            let status = loop {
                if stopped(stop).is_err() {
                    let _ = child.kill();
                    break child.wait();
                }
                match child.try_wait() {
                    Ok(Some(s)) => break Ok(s),
                    Err(e) => {
                        let _ = child.kill();
                        let _ = child.wait();
                        break Err(e);
                    }
                    Ok(None) => {}
                }
                if last.elapsed() >= Duration::from_millis(250) {
                    progress(start + fs::metadata(&part).map_or(0, |m| m.len().min(count)));
                    last = Instant::now();
                }
                std::thread::sleep(Duration::from_millis(40));
            };
            let valid = reader.join().unwrap_or(false);
            let len = fs::metadata(&part).map_or(0, |m| m.len());
            if valid && (1..=count).contains(&len) {
                let mut dest = fs::OpenOptions::new()
                    .create(true)
                    .append(true)
                    .open(file)
                    .map_err(|_| "无法继续写入内核缓存")?;
                if dest.metadata().map_err(|_| "内核缓存不可读")?.len() != start {
                    return Err("下载缓存已变化".into());
                }
                let mut src = fs::File::open(&part).map_err(|_| "分段数据不可读")?;
                let written = std::io::copy(&mut src, &mut dest).map_err(|_| "分段保存失败")?;
                dest.sync_all().map_err(|_| "分段保存失败")?;
                if written != len {
                    return Err("分段数据不完整".into());
                }
                start += written;
                progress(start);
            }
            stopped(stop)?;
            let code = status.ok().and_then(|s| s.code()).unwrap_or(-1);
            if valid && len == count && code == 0 {
                retries = 0;
                continue;
            }
            if matches!(code, 6 | 7 | 18 | 28 | 52 | 55 | 56) && retries < 2 && start < size {
                retries += 1;
                continue;
            }
            return Err(format!("内核分段响应无效（{code}）"));
        }
        Ok(())
    })();
    let _ = fs::remove_file(part);
    result
}
fn checkpoint(cache: &Path, m: &Manifest) -> Result<(), String> {
    fs::create_dir_all(cache).map_err(|_| "下载缓存不可写")?;
    let file = cache.join("manifest.json");
    // The local checkpoint only identifies the partial body. Never treat it
    // as release authority: always check the current official metadata first.
    let previous = fs::read(&file)
        .ok()
        .and_then(|b| serde_json::from_slice::<Manifest>(&b).ok());
    let part = cache.join("archive.zip.part");
    if previous.is_none_or(|old| {
        old.url != m.url || old.size != m.size || old.sha256 != m.sha256 || old.version != m.version
    }) && part.exists()
    {
        fs::remove_file(part).map_err(|_| "无法重置旧版下载缓存")?;
    }
    fs::write(
        file,
        serde_json::to_vec(&m).map_err(|_| "版本信息保存失败")?,
    )
    .map_err(|_| "无法保存断点信息")?;
    Ok(())
}

#[cfg(test)]
fn manifest(
    engine: Engine,
    cache: &Path,
    stop: &AtomicU8,
    proxy: Option<u16>,
) -> Result<Manifest, String> {
    let m = paths::read_release(engine, proxy, stop).map_err(|e| e.text)?;
    checkpoint(cache, &m)?;
    Ok(m)
}
fn asset_name(engine: Engine, tag: &str) -> String {
    let arm = cfg!(target_arch = "aarch64");
    let arch = if arm { "arm64" } else { "amd64" };
    match engine {
        Engine::Xray => if arm {
            "Xray-windows-arm64-v8a.zip"
        } else {
            "Xray-windows-64.zip"
        }
        .to_owned(),
        Engine::SingBox => format!(
            "sing-box-{}-windows-{arch}.zip",
            tag.trim_start_matches('v')
        ),
    }
}
fn release_manifest(engine: Engine, value: &serde_json::Value) -> Result<Manifest, String> {
    if value["draft"] != false || value["prerelease"] != false {
        return Err("未取得稳定内核版本".into());
    }
    let tag = value["tag_name"]
        .as_str()
        .filter(|v| crate::update::version(v).is_some())
        .ok_or("内核版本号无效")?;
    let name = asset_name(engine, tag);
    let mut assets = value["assets"]
        .as_array()
        .ok_or("版本缺少下载资源")?
        .iter()
        .filter(|a| a["name"] == name);
    let asset = assets.next().ok_or("没有适配此 Windows 架构的内核")?;
    let url = format!(
        "https://github.com/{}/releases/download/{tag}/{name}",
        engine.repo()
    );
    if assets.next().is_some() || asset["browser_download_url"] != url {
        return Err("内核下载来源或数量不符".into());
    }
    let sha256 = asset["digest"]
        .as_str()
        .and_then(|v| v.strip_prefix("sha256:"))
        .filter(|s| s.len() == 64 && s.bytes().all(|c| c.is_ascii_hexdigit()))
        .ok_or("官方资源缺少 SHA256 校验，已停止安装")?
        .to_ascii_lowercase();
    let size = asset["size"]
        .as_u64()
        .filter(|n| (1..=MAX_ARCHIVE).contains(n))
        .ok_or("内核压缩包大小无效")?;
    Ok(Manifest {
        version: tag.to_owned(),
        asset: asset["id"].as_u64().filter(|id| *id > 0).map(|id| {
            format!(
                "https://api.github.com/repos/{}/releases/assets/{id}",
                engine.repo()
            )
        }),
        url,
        sha256,
        size,
    })
}
pub(crate) fn parse_version(engine: Engine, output: &str) -> Option<String> {
    // Do not mistake the platform, Go toolchain, build date or another
    // kernel's successful version command for the requested executable.
    let mut parts = output.lines().next()?.split_whitespace();
    let name = parts.next()?;
    if !name.eq_ignore_ascii_case(engine.label()) {
        return None;
    }
    match engine {
        Engine::SingBox if parts.next()? != "version" => return None,
        _ => {}
    }
    let raw = parts.next()?;
    crate::update::version(raw)?;
    Some(raw.trim_start_matches('v').to_owned())
}

fn binary_version(engine: Engine, path: &Path, stop: &AtomicU8) -> Result<String, String> {
    stopped(stop)?;
    let mut child = Command::new(path)
        .arg("version")
        .creation_flags(0x08000000)
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| "内核无法运行")?;
    crate::win32::track_child(&mut child)?;
    let out = child.stdout.take().unwrap();
    let reader = std::thread::spawn(move || {
        let mut bytes = Vec::new();
        out.take(8193).read_to_end(&mut bytes).map(|_| bytes)
    });
    let start = Instant::now();
    let result = loop {
        if stopped(stop).is_err() || start.elapsed() > Duration::from_secs(5) {
            break Err("版本读取中止或超时");
        }
        match child.try_wait() {
            Ok(Some(s)) if s.success() => break Ok(()),
            Ok(Some(_)) => break Err("内核自检失败"),
            Err(_) => break Err("内核自检异常"),
            Ok(None) => std::thread::sleep(Duration::from_millis(20)),
        }
    };
    if result.is_err() {
        let _ = child.kill();
        let _ = child.wait();
    }
    let output = reader
        .join()
        .map_err(|_| "版本读取中断")?
        .map_err(|_| "版本读取失败")?;
    result?;
    if output.len() > 8192 {
        return Err("内核版本输出过长".into());
    }
    parse_version(
        engine,
        std::str::from_utf8(&output).map_err(|_| "内核版本编码无效")?,
    )
    .ok_or_else(|| "内核名称或版本不符".into())
}

type Stamp = Option<(u64, std::time::SystemTime)>;
const VERSION_UNKNOWN: &str = "版本未识别";

// A transient version-read failure must not acquire the same stamp as a
// successful read. Keeping its stamp empty makes the next refresh retry it.
fn read_versions(
    old: &[Stamp; Engine::ALL.len()],
    stamps: &mut [Stamp; Engine::ALL.len()],
    versions: &mut [Option<String>; Engine::ALL.len()],
    retry: [bool; Engine::ALL.len()],
    mut read: impl FnMut(Engine) -> Result<String, String>,
) {
    for engine in Engine::ALL {
        let i = engine.id();
        if stamps[i] == old[i] && !retry[i] {
            continue;
        }
        versions[i] = stamps[i].and_then(|_| match read(engine) {
            Ok(version) => Some(version),
            Err(_) => {
                stamps[i] = None;
                Some(VERSION_UNKNOWN.to_owned())
            }
        });
    }
}

#[derive(Default)]
pub(crate) struct Inventory {
    next_check: Option<Instant>,
    stamps: [Stamp; Engine::ALL.len()],
    versions: [Option<String>; Engine::ALL.len()],
    reading: Option<
        JoinHandle<(
            [Stamp; Engine::ALL.len()],
            [Option<String>; Engine::ALL.len()],
        )>,
    >,
}
impl Inventory {
    pub(crate) fn refresh(&mut self, ctx: &Context) {
        if self.reading.as_ref().is_some_and(|job| job.is_finished()) {
            if let Ok((stamps, versions)) = self.reading.take().unwrap().join() {
                self.stamps = stamps;
                self.versions = versions;
                if self
                    .versions
                    .iter()
                    .any(|version| version.as_deref() == Some(VERSION_UNKNOWN))
                {
                    self.next_check = Some(Instant::now() + Duration::from_secs(10));
                }
            }
        }
        if self.reading.is_some() {
            ctx.request_repaint_after(Duration::from_millis(100));
            return;
        }
        if self.next_check.is_some_and(|t| t > Instant::now()) {
            return;
        }
        self.next_check = Some(Instant::now() + Duration::from_secs(2));
        let stamps = Engine::ALL.map(|engine| {
            let m = fs::metadata(crate::core::binary(engine.file())).ok()?;
            Some((m.len(), m.modified().ok()?))
        });
        let old = self.stamps;
        let unknown = Engine::ALL
            .iter()
            .any(|engine| self.versions[engine.id()].as_deref() == Some(VERSION_UNKNOWN));
        if stamps == old && !unknown {
            return;
        }
        let mut versions = self.versions.clone();
        let notify = ctx.clone();
        for (i, stamp) in stamps.iter().enumerate() {
            if *stamp != old[i] {
                self.versions[i] = None;
                versions[i] = None;
            }
        }
        let retry = Engine::ALL.map(|engine| {
            let i = engine.id();
            stamps[i] == old[i] && versions[i].as_deref() == Some(VERSION_UNKNOWN)
        });
        ctx.request_repaint_after(Duration::from_millis(100));
        self.reading = Some(std::thread::spawn(move || {
            let mut stamps = stamps;
            read_versions(&old, &mut stamps, &mut versions, retry, |engine| {
                let _hold = Running::reserve(engine);
                binary_version(
                    engine,
                    &crate::core::binary(engine.file()),
                    &AtomicU8::new(0),
                )
            });
            notify.request_repaint();
            (stamps, versions)
        }));
    }
    pub(crate) fn get(&self, engine: Engine) -> Option<&str> {
        self.versions[engine.id()].as_deref()
    }
}
// A backup probe can pick a different binary while a download is in flight.
// Close the gap between validation, launch and publication with a guard that
// travels with the actual process, including after a switch.
static IN_USE: std::sync::Mutex<[usize; Engine::ALL.len()]> =
    std::sync::Mutex::new([0; Engine::ALL.len()]);
// These tests intentionally exercise opposite sides of the process-wide
// Xray use guard. Do not let the loopback test lock the rotation fixture.
#[cfg(test)]
pub(crate) static XRAY_FIXTURE: std::sync::Mutex<()> = std::sync::Mutex::new(());
pub(crate) struct Running(pub(crate) Engine);
impl Running {
    pub fn reserve(engine: Engine) -> Self {
        IN_USE.lock().unwrap()[engine.id()] += 1;
        Self(engine)
    }
}
impl Drop for Running {
    fn drop(&mut self) {
        IN_USE.lock().unwrap()[self.0.id()] -= 1;
    }
}
fn in_use(engine: Engine) -> bool {
    IN_USE.lock().unwrap()[engine.id()] != 0
}
fn publish(
    engine: Engine,
    staging: &Path,
    target: &Path,
    stop: &AtomicU8,
    candidate: &str,
    previous: Option<&str>,
) -> Result<(), String> {
    use windows_sys::Win32::Foundation::{
        ERROR_ACCESS_DENIED, ERROR_LOCK_VIOLATION, ERROR_SHARING_VIOLATION, ERROR_USER_MAPPED_FILE,
    };
    // A reader may still have the old Windows image open. Keep the backup,
    // never unlink the destination, and never sleep with the launch lock held.
    let mut delays = [180, 500, 1350].into_iter();
    loop {
        stopped(stop)?;
        verify(staging, candidate, stop).map_err(|_| "待安装文件校验失败，请重新更新")?;
        if let Some(digest) = previous {
            verify(target, digest, stop).map_err(|_| "原内核已变化或无法读取，请重新检查")?;
        } else if target.try_exists().map_err(|_| "无法确认内核文件状态")? {
            return Err("已有其他版本，请重新检查".into());
        }
        let result = {
            let count = IN_USE.lock().unwrap();
            stopped(stop)?;
            if count[engine.id()] != 0 {
                return Err("内核正在使用，已保留原版本".into());
            }
            fs::rename(staging, target)
        };
        let Err(error) = result else { return Ok(()) };
        if !matches!(
            error.raw_os_error().map(|e| e as u32),
            Some(
                ERROR_ACCESS_DENIED
                    | ERROR_SHARING_VIOLATION
                    | ERROR_LOCK_VIOLATION
                    | ERROR_USER_MAPPED_FILE
            )
        ) {
            return Err(format!("无法安装内核：{error}"));
        }
        let Some(delay) = delays.next() else {
            return Err("文件占用或无权限，处理后点继续".into());
        };
        let until = Instant::now() + Duration::from_millis(delay);
        while let Some(left) = until.checked_duration_since(Instant::now()) {
            stopped(stop)?;
            std::thread::sleep(left.min(Duration::from_millis(40)));
        }
    }
}
fn commit_binary(
    engine: Engine,
    target: &Path,
    staging: &Path,
    stop: &AtomicU8,
    candidate: &str,
) -> Result<(), String> {
    stopped(stop)?;
    if !target.try_exists().map_err(|_| "无法确认内核文件状态")? {
        return publish(engine, staging, target, stop, candidate, None);
    }
    let backup = target.parent().ok_or("内核目录无效")?.join("backups");
    fs::create_dir_all(&backup).map_err(|_| "无法创建内核备份目录")?;
    let prefix = format!("{}-", engine.file());
    let old = backup.join(format!(
        "{prefix}{}.exe",
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_nanos()
    ));
    // Never rename the old kernel away first. A crash or sharing violation
    // must always leave a complete executable at the original path.
    let mut previous = fs::File::open(target).map_err(|_| "无法读取原内核")?;
    let mut output = fs::File::create_new(&old).map_err(|_| "无法创建内核备份")?;
    let result = (|| {
        let mut hash = Sha256::new();
        let mut buf = [0u8; 65536];
        loop {
            stopped(stop)?;
            let len = previous.read(&mut buf).map_err(|_| "读取原内核失败")?;
            if len == 0 {
                break;
            }
            output
                .write_all(&buf[..len])
                .map_err(|_| "写入内核备份失败")?;
            hash.update(&buf[..len]);
        }
        drop(previous);
        output.sync_all().map_err(|_| "写入内核备份失败")?;
        drop(output);
        let digest = format!("{:x}", hash.finalize());
        verify(&old, &digest, stop)?;
        publish(engine, staging, target, stop, candidate, Some(&digest))
    })();
    if let Err(e) = result {
        let _ = fs::remove_file(old);
        return Err(e);
    }
    let mut saved: Vec<_> = fs::read_dir(&backup)
        .into_iter()
        .flatten()
        .filter_map(Result::ok)
        .filter_map(|e| {
            let name = e.file_name();
            let time = name
                .to_str()?
                .strip_prefix(&prefix)?
                .strip_suffix(".exe")?
                .parse::<u128>()
                .ok()?;
            e.file_type().ok()?.is_file().then_some((time, e.path()))
        })
        .collect();
    saved.sort_by_key(|e| e.0);
    let excess = saved.len().saturating_sub(5);
    for (_, file) in saved.into_iter().take(excess) {
        let _ = fs::remove_file(file);
    }
    Ok(())
}
pub fn verify(file: &Path, expected: &str, stop: &AtomicU8) -> Result<(), String> {
    let mut file = fs::File::open(file).map_err(|_| "下载文件不可用")?;
    let mut h = Sha256::new();
    let mut bytes = [0u8; 65536];
    loop {
        stopped(stop)?;
        let n = file.read(&mut bytes).map_err(|_| "下载文件读取失败")?;
        if n == 0 {
            break;
        }
        h.update(&bytes[..n]);
    }
    if format!("{:x}", h.finalize()).eq_ignore_ascii_case(expected) {
        Ok(())
    } else {
        Err("SHA256 校验失败，旧内核已保留".into())
    }
}
fn extract(
    archive: &Path,
    staging: &Path,
    engine: Engine,
    stop: &AtomicU8,
) -> Result<String, String> {
    let file = fs::File::open(archive).map_err(|_| "压缩包不可用")?;
    let mut zip = zip::ZipArchive::new(file).map_err(|_| "压缩包无效")?;
    let expected = format!("{}.exe", engine.file());
    let mut found = None;
    for i in 0..zip.len() {
        let entry = zip.by_index(i).map_err(|_| "压缩包目录无效")?;
        let name = entry.name().replace(char::from(92), "/");
        if name
            .rsplit('/')
            .next()
            .is_some_and(|name| name.eq_ignore_ascii_case(&expected))
        {
            if found.replace(i).is_some() {
                return Err("压缩包存在重复内核".into());
            }
        }
    }
    let mut entry = zip
        .by_index(found.ok_or("压缩包没有目标内核")?)
        .map_err(|_| "内核文件无效")?;
    if entry.size() == 0 || entry.size() > MAX_EXE {
        return Err("内核文件大小无效".into());
    }
    let mut out = fs::File::create_new(staging).map_err(|_| "安装目录不可写或暂存文件已存在")?;
    let mut bytes = [0u8; 65536];
    let mut total = 0u64;
    let mut hash = Sha256::new();
    loop {
        stopped(stop)?;
        let n = entry.read(&mut bytes).map_err(|_| "内核解压失败")?;
        if n == 0 {
            break;
        }
        total += n as u64;
        if total > MAX_EXE {
            return Err("内核文件过大".into());
        }
        out.write_all(&bytes[..n]).map_err(|_| "内核写入失败")?;
        hash.update(&bytes[..n]);
    }
    out.sync_all().map_err(|_| "内核写入失败")?;
    drop(out);
    let mut f = fs::File::open(staging).map_err(|_| "无法校验内核")?;
    let mut magic = [0u8; 2];
    f.read_exact(&mut magic).map_err(|_| "内核格式无效")?;
    if magic != *b"MZ" {
        return Err("内核不是 Windows 可执行文件".into());
    }
    Ok(format!("{:x}", hash.finalize()))
}
fn installed(
    engine: Engine,
    target: &Path,
    m: &Manifest,
    stop: &AtomicU8,
) -> Result<Option<String>, String> {
    stopped(stop)?;
    let wanted = crate::update::version(&m.version).ok_or("内核版本号无效")?;
    if target.is_file() {
        let _hold = Running::reserve(engine);
        if let Ok(v) = binary_version(engine, target, stop)
            && crate::update::version(&v).is_some_and(|local| local >= wanted)
        {
            return Ok(Some(v));
        }
    }
    stopped(stop)?;
    Ok(None)
}
fn verified(cache: &Path, m: &Manifest, stop: &AtomicU8) -> Result<PathBuf, String> {
    let archive = cache.join("archive.zip.part");
    if fs::metadata(&archive).map_or(0, |f| f.len()) != m.size {
        return Err("下载未完成，可继续重试".into());
    }
    if let Err(e) = verify(&archive, &m.sha256, stop) {
        if stopped(stop).is_ok() {
            let _ = fs::remove_file(&archive);
        }
        return Err(e);
    }
    Ok(archive)
}
fn run(
    job: &mut paths::Session<'_>,
    purpose: Purpose,
    cache: &Path,
    target: &Path,
    trusted: Option<Manifest>,
) -> Result<State, String> {
    let engine = job.engine;
    if purpose == Purpose::Install {
        let m = trusted.ok_or("请重新获取官方版本信息")?;
        return install_cached(engine, cache, target, job.command, &m);
    }
    if matches!(purpose, Purpose::Check { automatic: true }) {
        return job.version().map(State::Listed);
    }
    let m = match trusted {
        Some(m) => m,
        None => {
            let m = job.check()?;
            job.emit(State::Found(m.clone()));
            m
        }
    };
    if matches!(purpose, Purpose::Check { .. }) {
        return Ok(State::Checked);
    }
    if let Some(v) = installed(engine, target, &m, job.command)? {
        return Ok(State::Current(v));
    }
    checkpoint(cache, &m)?;
    job.archive(cache, &m)?;
    job.emit(State::Verifying);
    verified(cache, &m, job.command)?;
    Ok(State::Cached(m))
}

// Only authenticated metadata from this process reaches this point.
// Revalidate after any wait, including a switch or an idle TUN teardown.
fn install_cached(
    engine: Engine,
    cache: &Path,
    target: &Path,
    stop: &AtomicU8,
    m: &Manifest,
) -> Result<State, String> {
    if let Some(v) = installed(engine, target, m, stop)? {
        return Ok(State::Current(v));
    }
    let wanted = crate::update::version(&m.version).ok_or("内核版本号无效")?;
    let archive = verified(cache, m, stop)?;
    let parent = target.parent().ok_or("安装目录无效")?;
    fs::create_dir_all(parent).map_err(|_| "安装目录不可写")?;
    let target = parent
        .canonicalize()
        .map_err(|_| "安装目录不可用")?
        .join(target.file_name().ok_or("内核文件名无效")?);
    let nonce = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_nanos();
    let staging = target.with_extension(format!("{}.{nonce}.new.exe", std::process::id()));
    let result = (|| {
        let candidate = extract(&archive, &staging, engine, stop)?;
        stopped(stop)?;
        let actual = binary_version(engine, &staging, stop)?;
        if crate::update::version(&actual) != Some(wanted) {
            return Err("新内核版本与发布信息不符，已保留旧内核".into());
        }
        preflight::check(engine, &staging, stop)?;
        commit_binary(engine, &target, &staging, stop, &candidate)?;
        Ok(State::Installed(actual))
    })();
    let _ = fs::remove_file(staging);
    result
}

#[cfg(test)]
fn install_release(
    engine: Engine,
    cache: &Path,
    target: &Path,
    stop: &AtomicU8,
    tx: &Sender<State>,
    ctx: &Context,
    proxy: Option<u16>,
    m: Manifest,
) -> Result<State, String> {
    let halt = std::sync::atomic::AtomicBool::new(false);
    let plan = Plan {
        active: proxy,
        system: proxy.is_none(),
        ..Plan::empty()
    };
    let mut job = paths::Session {
        engine,
        plan,
        command: stop,
        halt: &halt,
        temporary: None,
        tx,
        ctx,
    };
    match run(&mut job, Purpose::Fetch, cache, target, Some(m))? {
        State::Cached(m) => install_cached(engine, cache, target, stop, &m),
        state => Ok(state),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn failed_version_read_is_retried_after_its_stamp_is_not_cached() {
        let stamp = Some((7, std::time::UNIX_EPOCH));
        let old = [None, None];
        let mut stamps = [stamp, None];
        let mut versions = [None, None];
        let mut calls = Vec::new();
        read_versions(&old, &mut stamps, &mut versions, [false, false], |engine| {
            calls.push(engine);
            Err("temporarily busy".into())
        });
        assert_eq!(calls, [Engine::Xray]);
        assert_eq!(stamps[0], None, "a failed read must not consume the stamp");
        assert_eq!(versions[0].as_deref(), Some(VERSION_UNKNOWN));

        let old = stamps;
        let retry = [true, false];
        let mut stamps = [stamp, None];
        calls.clear();
        read_versions(&old, &mut stamps, &mut versions, retry, |engine| {
            calls.push(engine);
            Ok("Xray 26.12.22".into())
        });
        assert_eq!(calls, [Engine::Xray]);
        assert_eq!(stamps[0], stamp);
        assert_eq!(versions[0].as_deref(), Some("Xray 26.12.22"));

        // Once a real version is stored under the same stamp, polling does not
        // start another process.
        calls.clear();
        let unchanged = stamps;
        read_versions(
            &unchanged,
            &mut stamps,
            &mut versions,
            [false, false],
            |engine| {
                calls.push(engine);
                Ok("unexpected".into())
            },
        );
        assert!(calls.is_empty());
    }

    #[test]
    fn interrupted_update_releases_the_busy_state() {
        let mut d = Download::for_layout(State::Preparing);
        let (tx, rx) = mpsc::channel();
        d.receiver = rx;
        d.thread = Some(std::thread::spawn(move || {
            tx.send(State::Downloading(8, 100)).unwrap();
        }));
        while !d.thread.as_ref().unwrap().is_finished() {
            std::thread::yield_now();
        }
        assert!(matches!(d.poll(), Some(State::Failed(_))));
        assert!(!d.running && d.poll().is_none());
    }

    #[test]
    fn range_pause_resume_after_a_real_partial_response() {
        use std::net::TcpListener;
        let dir = directory("asset-pause");
        let file = dir.join("archive.zip.part");
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let url = format!("http://{}/asset", listener.local_addr().unwrap());
        let data = (0..524288).map(|i| (i % 251) as u8).collect::<Vec<_>>();
        let response = data.clone();
        let server = std::thread::spawn(move || {
            let mut offsets = vec![];
            for i in 0..2 {
                let (mut socket, _) = listener.accept().unwrap();
                socket
                    .set_read_timeout(Some(Duration::from_secs(3)))
                    .unwrap();
                let mut bytes = Vec::new();
                while !bytes.ends_with(b"\r\n\r\n") {
                    let mut b = [0];
                    socket.read_exact(&mut b).unwrap();
                    bytes.push(b[0]);
                    assert!(bytes.len() < 8192);
                }
                let req = String::from_utf8(bytes).unwrap().to_ascii_lowercase();
                let offset = req
                    .lines()
                    .find_map(|s| {
                        s.strip_prefix("range: bytes=")?
                            .split('-')
                            .next()?
                            .parse::<usize>()
                            .ok()
                    })
                    .unwrap();
                offsets.push(offset);
                write!(socket,"HTTP/1.1 206 Partial Content\r\nContent-Range: bytes {offset}-524287/524288\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",524288-offset).unwrap();
                for block in response[offset..].chunks(8192) {
                    if socket.write_all(block).is_err() {
                        break;
                    }
                    if i == 0 {
                        std::thread::sleep(Duration::from_millis(12));
                    }
                }
            }
            offsets
        });
        let stop = AtomicU8::new(0);
        assert!(
            ranged_asset(&url, &file, data.len() as u64, &stop, None, |n| if n > 0 {
                stop.store(1, Ordering::Release)
            })
            .is_err()
        );
        let before = fs::read(&file).unwrap();
        assert!(before.len() > 0 && before.len() < data.len());
        assert_eq!(before, data[..before.len()]);
        let resume = AtomicU8::new(0);
        ranged_asset(&url, &file, data.len() as u64, &resume, None, |_| {}).unwrap();
        assert_eq!(server.join().unwrap(), [0, before.len()]);
        assert_eq!(fs::read(&file).unwrap(), data);
        assert!(!file.with_extension("slice").exists());
        fs::remove_dir_all(dir).unwrap();
    }
    #[test]
    fn range_response_belongs_to_the_requested_file() {
        let prefix = "HTTP/1.1 200 Connection established\r\n\r\nHTTP/1.1 302 Found\r\nLocation: /asset\r\n\r\n";
        let valid = format!("{prefix}HTTP/2 206\r\ncontent-range: bytes 50-99/100\r\n\r\n");
        assert!(is_range(valid.as_bytes(), 50, 99, 100));
        for bad in [
            valid.replace("206", "200"),
            valid.replace("50-99", "51-99"),
            valid.replace("/100", "/200"),
            format!("{valid}HTTP/1.1 503 Service Unavailable\r\n\r\n"),
            format!("{valid}Content-range: bytes 0-99/100\r\n"),
        ] {
            assert!(!is_range(bad.as_bytes(), 50, 99, 100));
        }
    }
    #[test]
    fn replacement_recovers_from_a_brief_reader_and_rechecks_changes() {
        use std::os::windows::fs::OpenOptionsExt;
        let _fixture = XRAY_FIXTURE.lock().unwrap();
        let dir = directory("reader");
        let target = dir.join("xray.exe");
        let staging = dir.join("xray.new.exe");
        let digest = format!("{:x}", Sha256::digest([2]));
        for scenario in ["released", "changed", "staged", "cancelled", "in_use"] {
            fs::write(&target, [1]).unwrap();
            fs::write(&staging, [2]).unwrap();
            let stop = AtomicU8::new(0);
            let reader = fs::OpenOptions::new()
                .read(true)
                .share_mode(3)
                .open(&target)
                .unwrap();
            let start = Instant::now();
            std::thread::scope(|scope| {
                let install =
                    scope.spawn(|| commit_binary(Engine::Xray, &target, &staging, &stop, &digest));
                while !dir.join("backups").is_dir()
                    || fs::read_dir(dir.join("backups")).unwrap().next().is_none()
                {
                    assert!(!install.is_finished() && start.elapsed() < Duration::from_secs(5));
                    std::thread::sleep(Duration::from_millis(5));
                }
                std::thread::sleep(Duration::from_millis(75));
                assert!(!install.is_finished());
                let mut in_use = None;
                match scenario {
                    "released" => {}
                    "changed" => fs::write(&target, [3]).unwrap(),
                    "staged" => fs::write(&staging, [4]).unwrap(),
                    "cancelled" => stop.store(2, Ordering::Release),
                    "in_use" => in_use = Some(Running::reserve(Engine::Xray)),
                    _ => unreachable!(),
                }
                drop(reader);
                let result = install.join().unwrap();
                assert_eq!(
                    result.is_ok(),
                    scenario == "released",
                    "{scenario} {result:?}"
                );
                drop(in_use);
            });
            let expected = match scenario {
                "released" => 2,
                "changed" => 3,
                _ => 1,
            };
            assert_eq!(fs::read(&target).unwrap(), [expected]);
            assert_eq!(staging.is_file(), scenario != "released");
            let saved: Vec<_> = fs::read_dir(dir.join("backups"))
                .unwrap()
                .map(|f| f.unwrap().path())
                .collect();
            assert_eq!(saved.len(), usize::from(scenario == "released"));
            for path in saved {
                assert_eq!(fs::read(&path).unwrap(), [1]);
                fs::remove_file(path).unwrap();
            }
        }
        let stop = AtomicU8::new(0);
        fs::write(&staging, [2]).unwrap();
        assert!(publish(Engine::Xray, &staging, &target, &stop, &digest, None).is_err());
        assert_eq!(fs::read(&target).unwrap(), [1]);
        fs::remove_dir_all(dir).unwrap();
    }

    #[test]
    fn locked_kernel_and_backup_rotation() {
        let _fixture = super::XRAY_FIXTURE.lock().unwrap();
        use std::os::windows::fs::OpenOptionsExt;
        let dir = directory("replace");
        let target = dir.join("xray.exe");
        let staging = target.with_extension("new.exe");
        let stop = AtomicU8::new(0);
        fs::write(&target, [0]).unwrap();
        fs::write(&staging, [1]).unwrap();
        let lock = fs::OpenOptions::new()
            .read(true)
            .share_mode(1)
            .open(&target)
            .unwrap();
        let digest = |byte: u8| format!("{:x}", Sha256::digest([byte]));
        let start = Instant::now();
        let err = commit_binary(Engine::Xray, &target, &staging, &stop, &digest(1)).unwrap_err();
        assert!(err.contains("点继续") && start.elapsed() >= Duration::from_secs(2));
        assert_eq!(fs::read(&target).unwrap(), [0]);
        drop(lock);
        assert_eq!(fs::read_dir(dir.join("backups")).unwrap().count(), 0);
        for i in 1..=8 {
            fs::write(&staging, [i]).unwrap();
            commit_binary(Engine::Xray, &target, &staging, &stop, &digest(i)).unwrap();
            assert_eq!(fs::read(&target).unwrap(), [i]);
        }
        let mut saved = fs::read_dir(dir.join("backups"))
            .unwrap()
            .map(|f| fs::read(f.unwrap().path()).unwrap()[0])
            .collect::<Vec<_>>();
        saved.sort();
        assert_eq!(saved, [3, 4, 5, 6, 7]);
        fs::remove_dir_all(dir).unwrap();
    }
    #[test]
    fn trusted_versions_and_assets() {
        let digest = format!("sha256:{}", "a".repeat(64));
        for (engine, line, version) in [
            (
                Engine::Xray,
                "Xray 26.11.9 (Xray) 676eaf6 (go1.27.3 windows/amd64)",
                "26.11.9",
            ),
            (
                Engine::SingBox,
                "sing-box version 1.14.3\nEnvironment: go1.26.4 windows/amd64",
                "1.14.3",
            ),
        ] {
            assert_eq!(parse_version(engine, line).as_deref(), Some(version));
            for other in Engine::ALL {
                if other != engine {
                    assert!(parse_version(other, line).is_none());
                }
            }
            for wrong in ["1.0", "1.19.35-beta", "v1.0.0.1", "1.02.3", ""] {
                assert!(parse_version(engine, &line.replace(version, wrong)).is_none());
            }
            let tag = format!("v{version}");
            let name = asset_name(engine, &tag);
            let url = format!(
                "https://github.com/{}/releases/download/{tag}/{name}",
                engine.repo()
            );
            let asset = serde_json::json!({"name":name,"size":100000,"digest":digest,"browser_download_url":url});
            let good = serde_json::json!({"draft":false,"prerelease":false,"tag_name":tag,"assets":[asset]});
            assert_eq!(release_manifest(engine, &good).unwrap().version, tag);
            for (field, val) in [
                ("prerelease", serde_json::json!(true)),
                ("draft", serde_json::json!(true)),
                ("tag_name", serde_json::json!("v0.1.2")),
                ("assets", serde_json::json!([asset, asset])),
            ] {
                let mut bad = good.clone();
                bad[field] = val;
                assert!(release_manifest(engine, &bad).is_err());
            }
            for field in ["browser_download_url", "name", "digest", "size"] {
                let mut bad = good.clone();
                bad["assets"][0][field] = serde_json::json!("no");
                assert!(release_manifest(engine, &bad).is_err());
            }
        }
    }
    #[test]
    #[ignore = "Downloads both official Windows kernels to an isolated temporary directory"]
    fn official_update_cycle() {
        let root = directory("official-cycle");
        let ctx = Context::default();
        let stop = AtomicU8::new(0);
        let (tx, _rx) = mpsc::channel();
        for engine in Engine::ALL {
            let cache = root.join(engine.file());
            fs::create_dir_all(&cache).unwrap();
            let target = root.join(format!("{}.exe", engine.file()));
            if engine == Engine::Xray
                && let Some(seed) = std::env::var_os("RAIN_TEST_RESUME")
            {
                for name in ["manifest.json", "archive.zip.part"] {
                    fs::copy(Path::new(&seed).join(name), cache.join(name)).unwrap();
                }
            }
            let m = manifest(engine, &cache, &stop, None).unwrap();
            if let Ok(meta) = fs::metadata(cache.join("archive.zip.part")) {
                println!(
                    "{} starting_offset={} total={}",
                    engine.label(),
                    meta.len(),
                    m.size
                );
            }
            let tag = m.version.clone();
            let now = Instant::now();
            let state =
                install_release(engine, &cache, &target, &stop, &tx, &ctx, None, m).unwrap();
            let version = binary_version(engine, &target, &stop).unwrap();
            assert_eq!(
                crate::update::version(&version),
                crate::update::version(&tag)
            );
            assert!(matches!(state,State::Installed(v) if v==version));
            println!(
                "{} source={tag} actual={version} download+install_ms={}",
                engine.label(),
                now.elapsed().as_millis()
            );
            let m =
                serde_json::from_slice::<Manifest>(&fs::read(cache.join("manifest.json")).unwrap())
                    .unwrap();
            let marker = fs::metadata(&target).unwrap().modified().unwrap();
            assert!(matches!(
                install_release(engine, &cache, &target, &stop, &tx, &ctx, None, m),
                Ok(State::Current(_))
            ));
            assert_eq!(marker, fs::metadata(&target).unwrap().modified().unwrap());
            let mut m =
                serde_json::from_slice::<Manifest>(&fs::read(cache.join("manifest.json")).unwrap())
                    .unwrap();
            m.version = "v999.2.3".into();
            let err =
                install_release(engine, &cache, &target, &stop, &tx, &ctx, None, m).unwrap_err();
            assert!(err.contains("版本与发布信息不符"), "{err}");
            assert_eq!(marker, fs::metadata(&target).unwrap().modified().unwrap());
            assert!(!target.with_extension("new.exe").exists());
            assert!(!root.join("backups").exists());
            println!(
                "{} same version skipped; mismatched release blocked",
                engine.label()
            );
        }
        fs::remove_dir_all(&root).unwrap();
    }
    fn directory(name: &str) -> PathBuf {
        let path = std::env::temp_dir().join(format!(
            "rain-kernel-{name}-{}-{}",
            std::process::id(),
            crate::model::now()
        ));
        fs::create_dir_all(&path).unwrap();
        path
    }
    #[test]
    fn download_pause_and_http_range_resume() {
        use std::net::TcpListener;
        let dir = directory("resume");
        let file = dir.join("archive.part");
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let address = listener.local_addr().unwrap();
        let size = 512 * 1024;
        let data = vec![0x5au8; size];
        let expected = data.clone();
        let server = std::thread::spawn(move || {
            let mut resumed = 0;
            for _ in 0..2 {
                let (mut stream, _) = listener.accept().unwrap();
                stream
                    .set_read_timeout(Some(Duration::from_secs(4)))
                    .unwrap();
                let mut header = Vec::new();
                let mut ch = [0];
                while !header.ends_with(b"\r\n\r\n") {
                    stream.read_exact(&mut ch).unwrap();
                    header.push(ch[0]);
                    assert!(header.len() < 4096);
                }
                let text = String::from_utf8(header).unwrap();
                let start = text
                    .lines()
                    .find_map(|line| {
                        line.to_ascii_lowercase()
                            .strip_prefix("range: bytes=")
                            .and_then(|s| s.split('-').next()?.parse::<usize>().ok())
                    })
                    .unwrap_or(0);
                if start > 0 {
                    resumed = start;
                    write!(stream,"HTTP/1.1 206 Partial Content\r\nContent-Range: bytes {start}-{}/{size}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",size-1,size-start).unwrap();
                } else {
                    write!(
                        stream,
                        "HTTP/1.1 200 OK\r\nContent-Length: {size}\r\nConnection: close\r\n\r\n"
                    )
                    .unwrap();
                }
                for chunk in data[start..].chunks(8192) {
                    if stream.write_all(chunk).is_err() {
                        break;
                    }
                    std::thread::sleep(Duration::from_millis(10));
                }
            }
            resumed
        });
        let stop = Arc::new(AtomicU8::new(0));
        let control = stop.clone();
        let path = file.clone();
        let url = format!("http://{address}/archive");
        let initial = url.clone();
        let first = std::thread::spawn(move || {
            transfer(&initial, &path, true, size as u64, &control, None, |_| {})
        });
        let since = Instant::now();
        while fs::metadata(&file).map_or(0, |m| m.len()) < 65536 {
            assert!(since.elapsed() < Duration::from_secs(5));
            std::thread::sleep(Duration::from_millis(10));
        }
        stop.store(1, Ordering::Release);
        assert!(first.join().unwrap().is_err());
        let partial = fs::metadata(&file).unwrap().len();
        assert!(partial > 0 && partial < size as u64);
        stop.store(0, Ordering::Release);
        transfer(&url, &file, true, size as u64, &stop, None, |_| {}).unwrap();
        assert_eq!(server.join().unwrap(), partial as usize);
        assert_eq!(fs::read(&file).unwrap(), expected);
        verify(&file, &format!("{:x}", Sha256::digest(&expected)), &stop).unwrap();
        assert!(verify(&file, &"0".repeat(64), &stop).is_err());
        fs::remove_dir_all(dir).unwrap();
    }
    #[test]
    fn interrupted_download_and_server_without_range() {
        use std::net::TcpListener;
        for ranges in [false, true] {
            let dir = directory(if ranges { "interruption" } else { "no-range" });
            let file = dir.join("download.part");
            let listener = TcpListener::bind("127.0.0.1:0").unwrap();
            let address = listener.local_addr().unwrap();
            let data = vec![0x39u8; 65536];
            let expected = data.clone();
            let server = std::thread::spawn(move || {
                for i in 0..2 {
                    let (mut stream, _) = listener.accept().unwrap();
                    stream
                        .set_read_timeout(Some(Duration::from_secs(3)))
                        .unwrap();
                    let mut header = Vec::new();
                    let mut one = [0];
                    while !header.ends_with(b"\r\n\r\n") {
                        stream.read_exact(&mut one).unwrap();
                        header.push(one[0]);
                        assert!(header.len() < 8192);
                    }
                    let header = String::from_utf8(header).unwrap();
                    let range = header.lines().find_map(|l| {
                        l.to_ascii_lowercase()
                            .strip_prefix("range: bytes=")
                            .and_then(|x| x.split('-').next()?.parse::<usize>().ok())
                    });
                    if ranges && i == 0 {
                        write!(
                            stream,
                            "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                            data.len()
                        )
                        .unwrap();
                        stream.write_all(&data[..16384]).unwrap();
                    } else if ranges {
                        let start = range.expect("must resume interrupted bytes");
                        assert_eq!(start, 16384);
                        write!(stream,"HTTP/1.1 206 Partial Content\r\nContent-Range: bytes {start}-{}/{}\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",data.len()-1,data.len(),data.len()-start).unwrap();
                        stream.write_all(&data[start..]).unwrap();
                    } else {
                        if i == 0 {
                            assert_eq!(range, Some(17));
                        } else {
                            assert!(range.is_none());
                        }
                        write!(
                            stream,
                            "HTTP/1.1 200 OK\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
                            data.len()
                        )
                        .unwrap();
                        let _ = stream.write_all(&data);
                    }
                }
            });
            let stop = AtomicU8::new(0);
            let url = format!("http://{address}/data");
            if ranges {
                assert!(
                    transfer(
                        &url,
                        &file,
                        true,
                        expected.len() as u64,
                        &stop,
                        None,
                        |_| {}
                    )
                    .is_err()
                );
                assert_eq!(fs::metadata(&file).unwrap().len(), 16384);
            } else {
                fs::write(&file, [0; 17]).unwrap();
            }
            transfer(
                &url,
                &file,
                true,
                expected.len() as u64,
                &stop,
                None,
                |_| {},
            )
            .unwrap();
            server.join().unwrap();
            assert_eq!(fs::read(&file).unwrap(), expected);
            fs::remove_dir_all(dir).unwrap();
        }
    }
    #[test]
    fn failed_new_kernel_preserves_old_binary() {
        use zip::write::SimpleFileOptions;
        let dir = directory("rollback");
        let cache = dir.join("download");
        fs::create_dir(&cache).unwrap();
        let archive = cache.join("archive.zip.part");
        let f = fs::File::create(&archive).unwrap();
        let mut writer = zip::ZipWriter::new(f);
        writer
            .start_file("../../sing-box.exe", SimpleFileOptions::default())
            .unwrap();
        writer.write_all(b"MZ-invalid-executable").unwrap();
        writer.finish().unwrap();
        let bytes = fs::read(&archive).unwrap();
        let m = Manifest {
            version: "v1.18.2".into(),
            asset: None,
            url: "https://github.com/SagerNet/sing-box/releases/download/test/archive.zip".into(),
            size: bytes.len() as u64,
            sha256: format!("{:x}", Sha256::digest(&bytes)),
        };
        fs::write(cache.join("manifest.json"), serde_json::to_vec(&m).unwrap()).unwrap();
        let target = dir.join("sing-box.exe");
        fs::write(&target, b"old-working-kernel").unwrap();
        let (tx, _rx) = mpsc::channel();
        let stop = AtomicU8::new(0);
        assert!(
            install_release(
                Engine::SingBox,
                &cache,
                &target,
                &stop,
                &tx,
                &Context::default(),
                None,
                m,
            )
            .is_err()
        );
        assert_eq!(fs::read(&target).unwrap(), b"old-working-kernel");
        assert!(!target.with_extension("new.exe").exists());
        assert!(!dir.parent().unwrap().join("sing-box.exe").exists());
        fs::remove_dir_all(dir).unwrap();
    }
}
