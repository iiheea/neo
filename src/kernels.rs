//! On-demand, cancellable official kernel downloads. No network work at startup.
use crate::{app::RainApp, engine::Engine, glass::*};
use egui::{Context, Rect, Ui};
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

const MAX_ARCHIVE: u64 = 128 * 1024 * 1024;
const MAX_EXE: u64 = 256 * 1024 * 1024;
#[derive(Clone, Debug)]
pub enum State {
    Preparing,
    Downloading(u64, u64),
    Verifying,
    Installed(String),
    Current(String),
    Paused,
    Failed(String),
    Cancelled,
}
pub struct Download {
    pub engine: Engine,
    pub state: State,
    pub running: bool,
    cache: PathBuf,
    command: Arc<AtomicU8>,
    receiver: Receiver<State>,
    thread: Option<JoinHandle<()>>,
}
impl Drop for Download {
    fn drop(&mut self) {
        // Closing the window/process is a pause, not an explicit discard.
        let _ = self
            .command
            .compare_exchange(0, 1, Ordering::AcqRel, Ordering::Acquire);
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
                State::Preparing | State::Downloading(..) | State::Verifying
            ),
            state,
            cache: PathBuf::new(),
            command: Arc::new(AtomicU8::new(0)),
            receiver: mpsc::channel().1,
            thread: None,
        }
    }
    pub fn start(
        engine: Engine,
        cache: PathBuf,
        target: PathBuf,
        ctx: Context,
        proxy: Option<u16>,
    ) -> Self {
        let (tx, receiver) = mpsc::channel();
        let command = Arc::new(AtomicU8::new(0));
        let stop = command.clone();
        let work = cache.clone();
        let thread = std::thread::spawn(move || {
            let result = install(engine, &work, &target, &stop, &tx, &ctx, proxy);
            // Replacement is a commit point. A cancel arriving after that point
            // must not claim the completed install was cancelled.
            let state = match result {
                Ok(state) => state,
                Err(e) => match stop.load(Ordering::Acquire) {
                    1 => State::Paused,
                    2 => State::Cancelled,
                    _ => State::Failed(e),
                },
            };
            if matches!(
                state,
                State::Cancelled | State::Installed(_) | State::Current(_)
            ) {
                let _ = fs::remove_dir_all(&work);
            }
            let _ = tx.send(state);
            ctx.request_repaint();
        });
        Self {
            engine,
            cache,
            state: State::Preparing,
            running: true,
            command,
            receiver,
            thread: Some(thread),
        }
    }
    pub fn pause(&self) {
        self.command.store(1, Ordering::Release);
    }
    pub fn cancel(&self) {
        self.command.store(2, Ordering::Release);
    }
    pub fn poll(&mut self) -> Option<State> {
        let mut terminal = None;
        while let Ok(state) = self.receiver.try_recv() {
            if !matches!(
                state,
                State::Preparing | State::Downloading(..) | State::Verifying
            ) {
                self.running = false;
                terminal = Some(state.clone());
            }
            self.state = state;
        }
        terminal
    }
}
#[derive(Serialize, Deserialize, PartialEq, Debug)]
struct Manifest {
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
    let errors = file.with_extension("curl-error");
    let stderr = fs::File::create(&errors).map_err(|_| "无法创建下载日志")?;
    let mut child = command
        .arg(url)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(stderr)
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
                let _ = fs::remove_file(&errors);
                return transfer(url, file, false, max, stop, proxy, progress);
            }
            Ok(Some(status)) => {
                let detail = fs::read_to_string(&errors).unwrap_or_default();
                break Err(format!(
                    "下载失败（{}）：{}",
                    status.code().unwrap_or(-1),
                    detail.chars().take(300).collect::<String>()
                ));
            }
            Err(_) => {
                let _ = child.kill();
                let _ = child.wait();
                break Err("下载进程异常".into());
            }
            _ => std::thread::sleep(Duration::from_millis(40)),
        }
    };
    let _ = fs::remove_file(errors);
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
fn manifest(
    engine: Engine,
    cache: &Path,
    stop: &AtomicU8,
    proxy: Option<u16>,
) -> Result<Manifest, String> {
    let file = cache.join("manifest.json");
    let release = cache.join("release.json");
    transfer(
        &format!(
            "https://api.github.com/repos/{}/releases/latest",
            engine.repo()
        ),
        &release,
        false,
        4 * 1024 * 1024,
        stop,
        proxy,
        |_| {},
    )?;
    let value: serde_json::Value =
        serde_json::from_slice(&fs::read(&release).map_err(|_| "无法读取版本信息")?)
            .map_err(|_| "版本信息无效")?;
    let m = release_manifest(engine, &value)?;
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
        Engine::Mihomo => format!(
            "mihomo-windows-{arch}-{}{tag}.zip",
            if arm { "" } else { "compatible-" }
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
        Engine::Mihomo if parts.next()? != "Meta" => return None,
        _ => {}
    }
    let raw = parts.next()?;
    crate::update::version(raw)?;
    Some(raw.trim_start_matches('v').to_owned())
}

fn binary_version(engine: Engine, path: &Path, stop: &AtomicU8) -> Result<String, String> {
    stopped(stop)?;
    let mut child = Command::new(path)
        .arg(if engine == Engine::Mihomo {
            "-v"
        } else {
            "version"
        })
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
#[derive(Default)]
pub(crate) struct Inventory {
    next_check: Option<Instant>,
    stamps: [Stamp; 3],
    versions: [Option<String>; 3],
    reading: Option<JoinHandle<([Stamp; 3], [Option<String>; 3])>>,
}
impl Inventory {
    pub(crate) fn refresh(&mut self, ctx: &Context) {
        if self.reading.as_ref().is_some_and(|job| job.is_finished()) {
            if let Ok((stamps, versions)) = self.reading.take().unwrap().join() {
                self.stamps = stamps;
                self.versions = versions;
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
        if stamps == self.stamps {
            return;
        }
        let mut versions = self.versions.clone();
        let old = self.stamps;
        let notify = ctx.clone();
        for (i, stamp) in stamps.iter().enumerate() {
            if *stamp != old[i] {
                self.versions[i] = None;
            }
        }
        ctx.request_repaint_after(Duration::from_millis(100));
        self.reading = Some(std::thread::spawn(move || {
            for engine in Engine::ALL {
                let i = engine.id();
                if stamps[i] != old[i] {
                    versions[i] = stamps[i].map(|_| {
                        binary_version(
                            engine,
                            &crate::core::binary(engine.file()),
                            &AtomicU8::new(0),
                        )
                        .unwrap_or_else(|_| "版本未识别".into())
                    });
                }
            }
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
static IN_USE: std::sync::Mutex<[usize; 3]> = std::sync::Mutex::new([0; 3]);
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
fn publish(engine: Engine, staging: &Path, target: &Path) -> Result<(), String> {
    let count = IN_USE.lock().unwrap();
    if count[engine.id()] != 0 {
        return Err("内核正在使用，已保留原版本".into());
    }
    fs::rename(staging, target).map_err(|e| format!("无法安装内核：{e}"))
}
fn commit_binary(
    engine: Engine,
    target: &Path,
    staging: &Path,
    stop: &AtomicU8,
) -> Result<(), String> {
    stopped(stop)?;
    if !target.exists() {
        return publish(engine, staging, target);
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
        verify(&old, &format!("{:x}", hash.finalize()), stop)?;
        stopped(stop)?;
        publish(engine, staging, target)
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
pub fn extract(
    archive: &Path,
    staging: &Path,
    engine: Engine,
    stop: &AtomicU8,
) -> Result<(), String> {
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
            || engine == Engine::Mihomo
                && name
                    .rsplit('/')
                    .next()
                    .is_some_and(|n| n.starts_with("mihomo-") && n.ends_with(".exe"))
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
    let mut out = fs::File::create(staging).map_err(|_| "安装目录不可写")?;
    let mut bytes = [0u8; 65536];
    let mut total = 0u64;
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
    }
    out.sync_all().map_err(|_| "内核写入失败")?;
    drop(out);
    let mut f = fs::File::open(staging).map_err(|_| "无法校验内核")?;
    let mut magic = [0u8; 2];
    f.read_exact(&mut magic).map_err(|_| "内核格式无效")?;
    if magic != *b"MZ" {
        return Err("内核不是 Windows 可执行文件".into());
    }
    Ok(())
}
fn install(
    engine: Engine,
    cache: &Path,
    target: &Path,
    stop: &AtomicU8,
    tx: &Sender<State>,
    ctx: &Context,
    proxy: Option<u16>,
) -> Result<State, String> {
    fs::create_dir_all(cache).map_err(|_| "下载缓存不可写")?;
    let m = manifest(engine, cache, stop, proxy)?;
    install_release(engine, cache, target, stop, tx, ctx, proxy, m)
}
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
    let wanted = crate::update::version(&m.version).ok_or("内核版本号无效")?;
    if target.is_file()
        && let Ok(v) = binary_version(engine, target, stop)
        && crate::update::version(&v).is_some_and(|local| local >= wanted)
    {
        return Ok(State::Current(v));
    }
    stopped(stop)?;
    let archive = cache.join("archive.zip.part");
    if fs::metadata(&archive).is_ok_and(|f| f.len() > m.size) {
        fs::remove_file(&archive).map_err(|_| "无法重置下载缓存")?;
    }
    if !fs::metadata(&archive).is_ok_and(|f| f.len() == m.size) {
        let progress = |n| {
            let _ = tx.send(State::Downloading(n, m.size));
            ctx.request_repaint();
        };
        // Both official endpoints refer to the same asset and digest. A
        // short read can continue from its actual offset on the other one.
        let mut outcome = if let Some(api) = &m.asset {
            ranged_asset(api, &archive, m.size, stop, proxy, progress)
        } else {
            transfer(&m.url, &archive, true, m.size, stop, proxy, progress)
        };
        if outcome.is_err() && m.asset.is_some() && stopped(stop).is_ok() {
            let bytes = fs::metadata(&archive).map_or(0, |f| f.len());
            if bytes < m.size {
                outcome = transfer(&m.url, &archive, true, m.size, stop, proxy, progress);
            }
        }
        outcome?;
    }
    if fs::metadata(&archive).map_or(0, |f| f.len()) != m.size {
        return Err("下载未完成，可继续重试".into());
    }
    let _ = tx.send(State::Verifying);
    ctx.request_repaint();
    if let Err(e) = verify(&archive, &m.sha256, stop) {
        if stop.load(Ordering::Acquire) == 0 {
            let _ = fs::remove_file(&archive);
        }
        return Err(e);
    }
    let parent = target.parent().ok_or("安装目录无效")?;
    fs::create_dir_all(parent).map_err(|_| "安装目录不可写")?;
    let staging = target.with_extension("new.exe");
    let result = (|| {
        extract(&archive, &staging, engine, stop)?;
        stopped(stop)?;
        let actual = binary_version(engine, &staging, stop)?;
        if crate::update::version(&actual) != Some(wanted) {
            return Err("新内核版本与发布信息不符，已保留旧内核".into());
        }
        commit_binary(engine, target, &staging, stop)?;
        Ok(State::Installed(actual))
    })();
    let _ = fs::remove_file(staging);
    result
}

impl RainApp {
    pub(crate) fn updating(&self, engine: Engine) -> bool {
        self.download
            .as_ref()
            .is_some_and(|d| d.running && d.engine == engine)
    }

    pub(crate) fn updating_route(&self, engine: Engine) -> bool {
        self.updating(engine) || (self.p.tun && self.updating(Engine::SingBox))
    }

    pub fn kernel_busy(&self, engine: Engine) -> bool {
        self.stopping.is_some()
            || self.switching.is_some()
            || self.job.as_ref().is_some_and(|j| j.kernels[engine.id()])
            || self.core.as_ref().is_some_and(|c| {
                c.name == engine.file()
                    || c.relay.as_ref().is_some_and(|r| r.busy(engine.file()))
                    || engine == Engine::SingBox
                        && (self.p.tun || self.network.as_ref().is_some_and(|n| n.active.tun))
            })
    }
    pub fn request_kernel(&mut self, ctx: &Context, engine: Engine) {
        if self.download.as_ref().is_some_and(|d| d.running) {
            self.notice("已有内核下载进行中", true);
            return;
        }
        if self.kernel_busy(engine) || self.launching.is_some() {
            self.notice("内核正在使用，请稍后更新", true);
            return;
        }
        let cache = self
            .path
            .parent()
            .unwrap_or(Path::new("."))
            .join("downloads")
            .join(engine.file());
        if self
            .after_download
            .as_ref()
            .is_some_and(|(_, expected)| *expected != engine)
        {
            self.after_download = None;
        }
        if self
            .pending_engine
            .as_ref()
            .is_some_and(|w| w.expected != engine)
        {
            self.pending_engine = None;
        }
        self.download = Some(Download::start(
            engine,
            cache,
            crate::core::binary(engine.file()),
            ctx.clone(),
            self.core.as_ref().map(|c| c.http),
        ));
    }
    pub fn poll_download(&mut self, ctx: &Context) {
        let outcome = self.download.as_mut().and_then(Download::poll);
        if let Some(state) = outcome {
            let engine = self.download.as_ref().unwrap().engine;
            match state {
                State::Current(version) => {
                    self.installed_hint = None;
                    self.inventory.next_check = None;
                    self.notice(&format!("{} {version} 无需更新", engine.label()), false);
                    self.download = None;
                    self.after_download = None;
                    self.resume_switch(engine, ctx);
                }
                State::Installed(version) => {
                    self.installed_hint = None;
                    self.inventory.next_check = None;
                    self.log(1, format!("{} {version} 已安装", engine.label()));
                    self.notice(&format!("{} {version} 已安装", engine.label()), false);
                    self.download = None;
                    self.resume_switch(engine, ctx);
                    if let Some((id, expected)) = self.after_download.take()
                        && expected == engine
                        && self.p.current().is_some_and(|n| {
                            n.id == id && Engine::selected(&self.p, n).ok() == Some(engine)
                        })
                        && self.core.is_none()
                        && self.launching.is_none()
                        && self.stopping.is_none()
                    {
                        self.start_connection(ctx);
                    }
                }
                State::Failed(error) => {
                    self.pending_engine = None;
                    self.after_download = None;
                    self.notice(&format!("{} 下载失败，可重试", engine.label()), true);
                    self.log(3, format!("{} 内核下载：{error}", engine.label()));
                }
                State::Paused => {
                    self.log(1, format!("{} 下载已暂停", engine.label()));
                }
                State::Cancelled => {
                    self.pending_engine = None;
                    self.after_download = None;
                    self.download = None;
                }
                _ => {}
            }
        }
        if self.download.as_ref().is_some_and(|d| d.running) {
            ctx.request_repaint_after(Duration::from_millis(250));
        }
    }
    /// Display only. Launch and download still check the current executable.
    pub(crate) fn installed_engines(&mut self) -> [bool; 3] {
        if let Some((when, values)) = self.installed_hint {
            if (0. ..1.).contains(&(self.tick - when)) {
                return values;
            }
        }
        let values = Engine::ALL.map(|e| crate::core::binary(e.file()).is_file());
        self.installed_hint = Some((self.tick, values));
        values
    }
    pub fn kernel_control(
        &mut self,
        ui: &mut Ui,
        g: &Glass,
        r: Rect,
        engine: Engine,
        installed: bool,
    ) {
        let busy = self.download.as_ref().is_some_and(|d| d.running);
        let active = self.kernel_busy(engine);
        // The grid has already reserved this cell. A scope here would
        // advance the parent's cursor again for every kernel.
        let id = ("kernel-download", engine.id());
        let mut button = ui.new_child(egui::UiBuilder::new().id_salt(id).max_rect(r));
        if busy || active || self.launching.is_some() {
            button.disable();
        }
        if g.button(
            &button,
            id,
            r,
            if installed {
                "检查更新"
            } else {
                "下载内核"
            },
            false,
        ) {
            self.request_kernel(ui.ctx(), engine);
        }
    }
    pub fn kernel_progress(&mut self, ui: &mut Ui, g: &Glass) {
        let Some(d) = self.download.as_ref() else {
            return;
        };
        let engine = d.engine;
        let running = d.running;
        let text = match &d.state {
            State::Preparing => "读取官方版本…".into(),
            State::Downloading(n, total) => format!(
                "{} / {}",
                crate::model::bytes(*n),
                crate::model::bytes(*total)
            ),
            State::Verifying => "校验并安装…".into(),
            State::Paused => "已暂停".into(),
            State::Failed(_) => "更新失败".into(),
            _ => String::new(),
        };
        let line = row(ui, 48.);
        g.text(
            ui,
            at(line, 0., 0., line.width() - 175., 48.),
            format!("{}  {text}", engine.label()),
            13.,
        );
        if g.button(
            ui,
            "kernel-resume",
            right(line, 83., 7., 78., 34.),
            if running {
                "暂停"
            } else if matches!(d.state, State::Failed(_)) {
                "重试"
            } else {
                "继续"
            },
            false,
        ) {
            if running {
                self.download.as_ref().unwrap().pause();
                self.pending_engine = None;
                self.after_download = None;
            } else {
                self.request_kernel(ui.ctx(), engine);
            }
        }
        if g.button(
            ui,
            "kernel-cancel",
            right(line, 0., 7., 72., 34.),
            "取消",
            false,
        ) {
            if running {
                self.download.as_ref().unwrap().cancel();
                self.pending_engine = None;
                self.after_download = None;
            } else {
                let cache = self.download.take().unwrap().cache.clone();
                let _ = fs::remove_dir_all(cache);
                self.pending_engine = None;
                self.after_download = None;
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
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
        assert!(commit_binary(Engine::Xray, &target, &staging, &stop).is_err());
        assert_eq!(fs::read(&target).unwrap(), [0]);
        drop(lock);
        assert_eq!(fs::read_dir(dir.join("backups")).unwrap().count(), 0);
        for i in 1..=8 {
            fs::write(&staging, [i]).unwrap();
            commit_binary(Engine::Xray, &target, &staging, &stop).unwrap();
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
            (
                Engine::Mihomo,
                "Mihomo Meta v1.19.35 windows amd64 with go1.26.12",
                "1.19.35",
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
    #[ignore = "Downloads the three official Windows kernels to an isolated temporary directory"]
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
            .start_file("../../mihomo-test.exe", SimpleFileOptions::default())
            .unwrap();
        writer.write_all(b"MZ-invalid-executable").unwrap();
        writer.finish().unwrap();
        let bytes = fs::read(&archive).unwrap();
        let m = Manifest {
            version: "v1.18.2".into(),
            asset: None,
            url: "https://github.com/MetaCubeX/mihomo/releases/download/test/archive.zip".into(),
            size: bytes.len() as u64,
            sha256: format!("{:x}", Sha256::digest(&bytes)),
        };
        fs::write(cache.join("manifest.json"), serde_json::to_vec(&m).unwrap()).unwrap();
        let target = dir.join("mihomo.exe");
        fs::write(&target, b"old-working-kernel").unwrap();
        let (tx, _rx) = mpsc::channel();
        let stop = AtomicU8::new(0);
        assert!(
            install_release(
                Engine::Mihomo,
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
        assert!(!dir.parent().unwrap().join("mihomo-test.exe").exists());
        fs::remove_dir_all(dir).unwrap();
    }
}
