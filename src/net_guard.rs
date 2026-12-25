//! A short-lived owner for Windows network settings. The GUI's private child
//! job is deliberately not used for this owner: an EOF must restore WinINet
//! and ask sing-box to release Wintun, even if the GUI exits without Drop.
use crate::{network::Modes, proxy::Lease, tun::Bridge};
use serde::{Deserialize, Serialize};
use std::{
    io::{BufRead, BufReader, Read, Write},
    os::windows::process::CommandExt,
    path::Path,
    process::{Child, Command, Stdio},
    sync::{
        atomic::{AtomicBool, Ordering},
        mpsc,
    },
    time::{Duration, Instant},
};

#[derive(Serialize, Deserialize)]
pub(crate) enum Action {
    Proxy(Option<u16>),
    Tunnel(Option<serde_json::Value>),
    Route(usize),
    Inspect(Option<bool>),
}
#[derive(Serialize, Deserialize)]
struct Response {
    private_mib: Option<f32>,
    system: bool,
    tun: bool,
    error: Option<String>,
}
const PREFIX: &str = "RAIN-NET:";
const LIMIT: u64 = 1024 * 1024;

pub(crate) struct Guard {
    pub private_mib: f32,
    reservation: Option<crate::kernels::Running>,
    child: Child,
    replies: mpsc::Receiver<Response>,
    journal: std::path::PathBuf,
    closed: bool,
    pub modes: Modes,
}
impl Guard {
    pub fn launch(journal: &Path) -> Result<Self, String> {
        let mut cmd = Command::new(std::env::current_exe().map_err(|_| "无法定位网络管理程序")?);
        #[cfg(not(test))]
        cmd.arg("--network-owner")
            .arg("--data-dir")
            .arg(journal.parent().ok_or("配置目录无效")?);
        #[cfg(test)]
        {
            if std::env::var("COMPUTERNAME").as_deref() != Ok("RAIN032LAB")
                || journal != Path::new(r"C:\RainTest\system-proxy.json")
            {
                return Err("仅限临时测试机".into());
            }
            if std::env::var("RAIN_REAL_OWNER").as_deref() == Ok("1") {
                let folder = journal.parent().unwrap();
                cmd = Command::new(folder.join("Rain.exe"));
                cmd.args(["--network-owner", "--data-dir"]).arg(folder);
            } else {
                cmd.args([
                    "net_guard::guest_network_owner",
                    "--ignored",
                    "--exact",
                    "--nocapture",
                ]);
            }
        }
        Self::spawn(cmd, journal)
    }
    fn spawn(mut cmd: Command, journal: &Path) -> Result<Self, String> {
        let mut child = cmd
            .creation_flags(0x08000000)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .map_err(|e| {
                format!(
                    "无法启动网络管理程序（{}）",
                    e.raw_os_error().unwrap_or_default()
                )
            })?;
        let read = child.stdout.take().unwrap();
        let (tx, replies) = mpsc::channel();
        std::thread::spawn(move || {
            for line in BufReader::new(read).lines().map_while(Result::ok) {
                if let Some((_, raw)) = line.split_once(PREFIX)
                    && let Ok(reply) = serde_json::from_str(raw)
                    && tx.send(reply).is_err()
                {
                    break;
                }
            }
        });
        Ok(Self {
            private_mib: 0.,
            reservation: None,
            child,
            replies,
            journal: journal.to_owned(),
            closed: false,
            modes: Modes::default(),
        })
    }
    pub fn request(&mut self, action: Action, stop: &AtomicBool) -> Result<(), String> {
        if stop.load(Ordering::Acquire) {
            self.child.stdin.take();
            return Err("已取消".into());
        }
        if matches!(action, Action::Tunnel(Some(_))) && self.reservation.is_none() {
            self.reservation = Some(crate::kernels::Running::reserve(
                crate::engine::Engine::SingBox,
            ));
        }
        let input = self.child.stdin.as_mut().ok_or("网络管理已停止")?;
        let mut body = serde_json::to_vec(&action).map_err(|_| "网络参数无效")?;
        body.push(b'\n');
        if body.len() as u64 > LIMIT {
            return Err("网络参数过大".into());
        }
        if stop.load(Ordering::Acquire) {
            self.child.stdin.take();
            return Err("已取消".into());
        }
        input.write_all(&body).map_err(|_| "网络管理任务已退出")?;
        let start = Instant::now();
        loop {
            if stop.load(Ordering::Acquire) {
                self.child.stdin.take();
                return Err("已取消".into());
            }
            match self.replies.recv_timeout(Duration::from_millis(20)) {
                Ok(r) => {
                    if let Some(m) = r.private_mib {
                        self.private_mib = m;
                    }
                    if !r.tun {
                        self.reservation = None;
                    }
                    self.modes = Modes {
                        system: r.system,
                        tun: r.tun,
                    };
                    return r.error.map_or(Ok(()), Err);
                }
                Err(mpsc::RecvTimeoutError::Timeout)
                    if start.elapsed() < Duration::from_secs(13) => {}
                _ => {
                    self.child.stdin.take();
                    return Err("网络管理任务无响应".into());
                }
            }
        }
    }
    pub fn running(&mut self) -> bool {
        self.child.stdin.is_some() && matches!(self.child.try_wait(), Ok(None))
    }
    pub fn close(&mut self) -> Result<(), String> {
        if self.closed {
            return Ok(());
        }
        self.closed = true;
        self.child.stdin.take();
        let t = Instant::now();
        while t.elapsed() < Duration::from_secs(6) {
            match self.child.try_wait() {
                Ok(None) => std::thread::sleep(Duration::from_millis(10)),
                Ok(Some(s)) if s.success() => return Ok(()),
                Ok(Some(_)) => {
                    // Only try after the old owner actually exited. It may
                    // have died between saving its journal and replying.
                    crate::proxy::recover(&self.journal)
                        .map_err(|_| "网络恢复未完成，已保留恢复记录")?;
                    return Err("网络管理意外退出，已核对代理恢复记录".into());
                }
                Err(_) => return Err("无法确认网络管理是否退出".into()),
            }
        }
        // EOF already requested shutdown. The helper owns both the Windows
        // lease and its lock until rollback finishes. Killing it mid-write
        // would strand the proxy. Do not wait a second time in Drop either.
        Err("网络还原超时，后台仍在清理".into())
    }
}
impl Drop for Guard {
    fn drop(&mut self) {
        let _ = self.close();
    }
}

// A separate EOF reader cancels in-progress DNS/HTTPS validation immediately.
pub fn run(journal: &Path) -> bool {
    let stop = std::sync::Arc::new(AtomicBool::new(false));
    let notify = stop.clone();
    let (tx, rx) = mpsc::sync_channel(1);
    std::thread::spawn(move || {
        let mut reader = std::io::stdin().lock();
        loop {
            let mut line = Vec::new();
            if reader
                .by_ref()
                .take(LIMIT)
                .read_until(b'\n', &mut line)
                .is_err()
                || line.last() != Some(&b'\n')
            {
                break;
            }
            let Ok(op) = serde_json::from_slice::<Action>(&line) else {
                break;
            };
            if tx.send(op).is_err() {
                break;
            }
        }
        notify.store(true, Ordering::Release);
    });
    let mut lease: Option<Lease> = None;
    let mut bridge: Option<Bridge> = None;
    for op in rx {
        if stop.load(Ordering::Acquire) {
            break;
        }
        let mut error = None;
        if bridge.as_mut().is_some_and(|b| !b.alive()) {
            bridge = None;
            error = Some("TUN 桥接意外退出".into());
        }
        let sample = !matches!(op, Action::Inspect(None));
        match op {
            Action::Proxy(Some(port)) if lease.is_none() => {
                match Lease::enable(journal, port, &stop) {
                    Ok(v) => lease = Some(v),
                    Err(e) => error = Some(format!("系统代理启动失败：{e}")),
                }
            }
            Action::Proxy(None) => {
                if lease.as_ref().is_some_and(|l| l.close().is_err()) {
                    error = Some("系统代理还原失败，已保留恢复记录".into())
                } else {
                    lease = None
                }
            }
            Action::Tunnel(Some(cfg)) if bridge.is_none() => match Bridge::start(cfg, &stop) {
                Ok(v) => bridge = Some(v),
                Err(e) => error = Some(e),
            },
            Action::Tunnel(None) => bridge = None,
            Action::Route(route) => {
                if let Some(b) = &bridge {
                    error = b.change_route(route).err();
                }
            }
            Action::Inspect(Some(repair)) => {
                if let Some(l) = &lease {
                    match l.active(repair) {
                        Ok(true) => {}
                        Ok(false) => {
                            lease = None;
                            error = Some("Windows 代理已被更改".into());
                        }
                        Err(_) => error = Some("读取系统代理状态失败".into()),
                    }
                }
            }
            _ => {}
        }
        let response = Response {
            private_mib: if sample {
                crate::win32::private_memory()
            } else {
                None
            },
            system: lease.is_some(),
            tun: bridge.is_some(),
            error,
        };
        if writeln!(
            std::io::stdout(),
            "{PREFIX}{}",
            serde_json::to_string(&response).unwrap()
        )
        .is_err()
        {
            break;
        }
    }
    // Keep the working local proxy and the recovery journal until the
    // adapter has shut down. Network changes can re-publish stale proxy keys.
    drop(bridge);
    let restored = lease.as_ref().is_none_or(|l| l.close().is_ok());
    drop(lease);
    restored
}

#[cfg(test)]
#[test]
#[ignore = "VM only: helper entry for the disposable network tests"]
fn guest_network_owner() {
    assert_eq!(std::env::var("COMPUTERNAME").as_deref(), Ok("RAIN032LAB"));
    assert_eq!(std::env::var("RAIN_GUEST_TEST").as_deref(), Ok("5BC76"));
    assert!(std::env::current_exe().unwrap().starts_with(r"C:\RainTest"));
    assert!(run(Path::new(r"C:\RainTest\system-proxy.json")));
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    #[ignore = "subprocess only: no Windows network writes"]
    fn slow_cleanup_child() {
        assert_eq!(
            std::env::var("RAIN_STALLED_OWNER").as_deref(),
            Ok("fixture")
        );
        let mut input = Vec::new();
        std::io::stdin().read_to_end(&mut input).unwrap();
        // A cancelled request must never reach the helper.
        assert!(input.is_empty());
        std::thread::sleep(Duration::from_millis(6400));
    }

    #[test]
    fn cancelled_takeover_cannot_reach_owner_and_slow_rollback_survives() {
        let mut cmd = Command::new(std::env::current_exe().unwrap());
        cmd.args([
            "--exact",
            "--ignored",
            "net_guard::tests::slow_cleanup_child",
        ])
        .env("RAIN_STALLED_OWNER", "fixture");
        let path = std::env::temp_dir().join(format!("rain-idle-{}.json", std::process::id()));
        assert!(!path.exists() && !path.with_extension("pending").exists());
        let mut g = Guard::spawn(cmd, &path).unwrap();
        let cancelled = AtomicBool::new(true);
        assert!(g.request(Action::Proxy(Some(13333)), &cancelled).is_err());
        assert!(!g.running());
        assert!(g.close().unwrap_err().contains("后台"));
        assert!(g.child.wait().unwrap().success());
        assert!(!path.exists());
    }
}
