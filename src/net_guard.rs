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
    Tunnel(Option<(serde_json::Value, crate::probes::RouteChecks)>),
    Route(usize),
    Inspect(Option<bool>),
}
#[derive(Clone, Copy, Debug, Default, Eq, PartialEq, Serialize, Deserialize)]
pub(crate) struct Verification {
    pub system: crate::proxy::Check,
    pub tun_unverified: bool,
}
#[derive(Serialize, Deserialize)]
struct Response {
    #[serde(default)]
    verification: Option<Verification>,
    private_mib: Option<f32>,
    system: bool,
    tun: bool,
    error: Option<String>,
}
const PREFIX: &str = "RAIN-NET:";
const STOP_PREFIX: &str = "RAIN-STOP:";
const LIMIT: u64 = 1024 * 1024;

#[cfg(test)]
#[test]
fn largest_domain_list_fits_tunnel_request() {
    let mut p = crate::model::Profile {
        bypass_china: false,
        bridge_port: Some(41235),
        ..Default::default()
    };
    let label = "a".repeat(63);
    for i in 0..crate::routing::MAX_OVERRIDES {
        let name = format!("{i:061}.{label}.{label}.{label}");
        assert_eq!(name.len(), 253);
        p.route_overrides.insert(name, crate::routing::Path::Proxy);
    }
    crate::routing::normalize(&mut p.route_overrides);
    assert_eq!(p.route_overrides.len(), crate::routing::MAX_OVERRIDES);
    let n = crate::parser::parse_share_links("socks5://192.0.2.8:8443", None, "").remove(0);
    let cfg = crate::tun::bridge_config(&p, &n, "xray", true).unwrap();
    let request = serde_json::to_vec(&Action::Tunnel(Some((
        cfg,
        crate::probes::RouteChecks::for_profile(&p),
    ))))
    .unwrap();
    assert!(request.len() as u64 + 1 < LIMIT);
}

pub(crate) struct Guard {
    pub private_mib: f32,
    reservation: Option<crate::kernels::Running>,
    bridge_ports: Option<crate::relay::BridgePorts>,
    child: Child,
    replies: mpsc::Receiver<Response>,
    stop_reason: mpsc::Receiver<String>,
    journal: std::path::PathBuf,
    closed: bool,
    pub modes: Modes,
    pub verification: Option<Verification>,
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
            if crate::proxy::tests::test_owner(journal, &mut cmd) {
                return Self::spawn(cmd, journal);
            }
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
        let (ended, stop_reason) = mpsc::channel();
        std::thread::spawn(move || {
            for line in BufReader::new(read).lines().map_while(Result::ok) {
                if let Some(reason) = line.strip_prefix(STOP_PREFIX) {
                    let _ = ended.send(reason.to_owned());
                    // Keep draining through EOF. The child may still flush
                    // output while completing its orderly shutdown.
                    continue;
                }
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
            bridge_ports: None,
            child,
            replies,
            stop_reason,
            journal: journal.to_owned(),
            closed: false,
            verification: None,
            modes: Modes::default(),
        })
    }
    pub fn open_tunnel(
        &mut self,
        config: serde_json::Value,
        checks: crate::probes::RouteChecks,
        ports: Option<crate::relay::BridgePorts>,
        stop: &AtomicBool,
    ) -> Result<(), String> {
        if self.modes.tun {
            return Err("TUN 已启用".into());
        }
        let result = self.request(Action::Tunnel(Some((config, checks))), stop);
        if self.modes.tun {
            self.bridge_ports = ports;
        }
        result
    }
    pub fn request(&mut self, action: Action, stop: &AtomicBool) -> Result<(), String> {
        if stop.load(Ordering::Acquire) {
            self.child.stdin.take();
            return Err("已取消".into());
        }
        let starting = matches!(action, Action::Tunnel(Some(_)));
        let timeout = if starting {
            crate::tun::START_TIMEOUT
        } else {
            Duration::from_secs(13)
        };
        if starting && self.reservation.is_none() {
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
                    self.verification = r.verification;
                    if let Some(m) = r.private_mib {
                        self.private_mib = m;
                    }
                    if !r.tun {
                        // Every reply reports actual ownership, including loss
                        // during a proxy change or a background inspection.
                        self.bridge_ports = None;
                        self.reservation = None;
                    }
                    self.modes = Modes {
                        system: r.system,
                        tun: r.tun,
                    };
                    return r.error.map_or(Ok(()), Err);
                }
                Err(mpsc::RecvTimeoutError::Timeout) if start.elapsed() < timeout => {}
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
    pub fn stopped_reason(&self) -> String {
        self.stop_reason
            .recv_timeout(Duration::from_millis(80))
            .unwrap_or_else(|_| "网络保护程序已停止接管".into())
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
                Ok(Some(s)) => {
                    // Only try after the old owner actually exited. It may
                    // have died between saving its journal and replying.
                    crate::recovery::recover(&self.journal)
                        .map_err(|_| "网络恢复未完成，已保留恢复记录")?;
                    if s.success() {
                        return Ok(());
                    }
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

// An empty half-close is consumed entirely by the public relay. Waiting
// for EOF also detects a hung accept loop with a still-listening socket.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Reach {
    Normal,
    SpareOnly,
    Stalled,
}
pub(crate) fn responsive(port: u16) -> Reach {
    use std::net::Shutdown;
    let Ok((mut stream, spare)) = crate::ingress::dial(port, Duration::from_millis(300)) else {
        return Reach::Stalled;
    };
    if stream
        .set_read_timeout(Some(Duration::from_millis(500)))
        .is_ok()
        && stream.shutdown(Shutdown::Write).is_ok()
        && matches!(stream.read(&mut [0]), Ok(0))
    {
        if spare {
            Reach::SpareOnly
        } else {
            Reach::Normal
        }
    } else {
        Reach::Stalled
    }
}

struct Watch {
    heartbeat: Duration,
    next: Instant,
    failures: u8,
    first_miss: Option<Instant>,
    port: Option<u16>,
}
impl Watch {
    fn new() -> Self {
        Self {
            // Inspections normally arrive every 5s. Leave space for an
            // 8s health check and the bounded standby preparation window.
            heartbeat: Duration::from_secs(45),
            next: Instant::now(),
            failures: 0,
            first_miss: None,
            port: None,
        }
    }
    fn observe(&mut self, port: Option<u16>) {
        self.port = port;
        self.failures = 0;
        self.first_miss = None;
        self.next = Instant::now() + Duration::from_secs(4);
    }
    fn inspect(
        &mut self,
        now: Instant,
        check: impl FnOnce(u16) -> Reach,
    ) -> Result<(), &'static str> {
        if let Some(port) = self.port
            && now >= self.next
        {
            let reach = check(port);
            if reach == Reach::Normal {
                self.failures = 0;
                self.first_miss = None;
                self.next = now + Duration::from_secs(4);
                return Ok(());
            }
            // A working spare proves the relay can still serve requests, but
            // ordinary apps rely on the OS allocator. Never hide a persistent
            // failure from them, even if every secondary check succeeds.
            let since = *self.first_miss.get_or_insert(now);
            if reach == Reach::Stalled {
                self.next = now + Duration::from_secs(1);
                self.failures = self.failures.saturating_add(1);
                if self.failures >= 3 {
                    return Err("本机 HTTP 入口连续三次无响应");
                }
            } else {
                // On an idle PC the next few Windows-assigned sources can all
                // belong to the same bad block. Sample ordinary connections
                // more often *only* while a spare proves the relay is alive.
                // Keep the same wall-clock limit and responsive IPC loop.
                self.next = now + Duration::from_millis(300);
                self.failures = 0;
            }
            if now.duration_since(since) >= Duration::from_secs(12) {
                return Err("Windows 自动分配的本机连接持续不可用");
            }
        }
        Ok(())
    }
}

// A separate EOF reader cancels in-progress DNS/HTTPS validation immediately.
pub fn run(journal: &Path) -> bool {
    use crate::recovery::Signal;
    let Ok(_marker) = Signal::owner(journal) else {
        return false;
    };
    let Ok(emergency) = Signal::listen(journal) else {
        return false;
    };
    if emergency.requested() {
        return crate::recovery::recover(journal).is_ok();
    }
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
    std::thread::scope(|scope| {
        // This also interrupts an in-flight bridge check while the GUI's
        // pipe is open. No dependency on a repaint or a GUI acknowledgement.
        let watch_stop = stop.clone();
        let Ok(_) = std::thread::Builder::new().spawn_scoped(scope, move || {
            while !watch_stop.load(Ordering::Acquire) {
                if emergency.wait(100) {
                    watch_stop.store(true, Ordering::Release);
                    break;
                }
            }
        }) else {
            return false;
        };
        let result = serve_owner(journal, &rx, &stop);
        stop.store(true, Ordering::Release);
        result
    })
}

fn serve_owner(journal: &Path, rx: &mpsc::Receiver<Action>, stop: &AtomicBool) -> bool {
    let mut lease: Option<Lease> = None;
    let mut bridge: Option<Bridge> = None;
    let mut watch = Watch::new();
    let mut heartbeat = Instant::now();
    let mut bad_routes = 0;
    let mut reason = None;
    #[cfg(test)]
    if crate::proxy::tests::simulating() && journal.with_extension("short").is_file() {
        watch.heartbeat = Duration::from_millis(750);
    }
    while !stop.load(Ordering::Acquire) {
        if heartbeat.elapsed() >= watch.heartbeat {
            reason = Some("网络管理心跳超时");
            break;
        }
        if let Err(why) = watch.inspect(Instant::now(), responsive) {
            reason = Some(why);
            break;
        }
        let op = match rx.recv_timeout(Duration::from_millis(200)) {
            Ok(op) => op,
            Err(mpsc::RecvTimeoutError::Timeout) => continue,
            Err(mpsc::RecvTimeoutError::Disconnected) => break,
        };
        if stop.load(Ordering::Acquire) {
            break;
        }
        let mut error = None;
        if bridge.as_mut().is_some_and(|b| !b.alive()) {
            bridge = None;
            error = Some("TUN 桥接意外退出".into());
        }
        let sample = !matches!(op, Action::Inspect(None));
        let mut verification = None;
        match op {
            Action::Proxy(Some(port)) if lease.is_none() => {
                match Lease::enable(journal, port, stop) {
                    Ok(v) => {
                        lease = Some(v);
                        watch.observe(Some(port));
                        #[cfg(test)]
                        if crate::proxy::tests::simulating()
                            && !journal.with_extension("watch").is_file()
                        {
                            watch.observe(None);
                        }
                    }
                    Err(e) => error = Some(format!("系统代理启动失败：{e}")),
                }
            }
            Action::Proxy(None) => {
                // A pending release must never be converted back into an
                // automatic switch repair after a transient write failure.
                drop(lease.take());
                if crate::recovery::recover(journal).is_err() {
                    break;
                }
            }
            Action::Tunnel(Some((cfg, checks))) if bridge.is_none() => {
                bad_routes = 0;
                match Bridge::start(cfg, checks, stop) {
                    Ok(v) => bridge = Some(v),
                    Err(e) => error = Some(e),
                }
            }
            Action::Tunnel(None) => bridge = None,
            Action::Route(route) => {
                if let Some(b) = &bridge {
                    error = b.change_route(route).err();
                }
            }
            Action::Inspect(Some(repair)) => {
                let mut status = Verification {
                    tun_unverified: bridge.as_ref().is_some_and(|b| !b.routed()),
                    ..Default::default()
                };
                bad_routes = if status.tun_unverified {
                    bad_routes + 1
                } else {
                    0
                };
                if bad_routes >= 3 {
                    // Do not leave an unrouted bridge holding Windows DNS.
                    // Preserve a separately healthy system proxy.
                    bridge = None;
                    status.tun_unverified = false;
                    error = Some("TUN 路由连续失效，已停止 Rain 桥接".into());
                }
                if let Some(l) = &mut lease {
                    status.system = l
                        .inspect(repair && watch.first_miss.is_none())
                        .unwrap_or(crate::proxy::Check::Unavailable);
                    if status.system.released() {
                        let why = status.system.message();
                        error = Some(if l.close().is_ok() {
                            why.into()
                        } else {
                            format!("{why}，请检查系统设置和恢复记录")
                        });
                        lease = None;
                        status.system = crate::proxy::Check::Confirmed;
                    }
                }
                verification = Some(status);
            }
            _ => {}
        }
        if lease.is_none() {
            watch.observe(None);
            // A failed enable/inspect can leave a journal even with no
            // Lease. Retry before declaring this mode inactive.
            if error.is_some() && crate::recovery::recover(journal).is_err() {
                break;
            }
        }
        heartbeat = Instant::now();
        let response = Response {
            verification,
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
    drop(lease);
    let restored = crate::recovery::recover(journal).is_ok();
    // Never let an unresponsive reader delay rollback.
    if let Some(why) = reason {
        let _ = writeln!(std::io::stdout(), "{STOP_PREFIX}{why}");
    }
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
    use crate::proxy::tests::simulated_profile;
    use std::fs;

    #[test]
    fn a_temporary_source_outage_does_not_release_a_working_listener() {
        let mut watch = Watch::new();
        watch.observe(Some(10809));
        for _ in 0..20 {
            for _ in 0..8 {
                watch.inspect(watch.next, |_| Reach::SpareOnly).unwrap();
                assert!(watch.first_miss.is_some());
            }
            watch.inspect(watch.next, |_| Reach::Normal).unwrap();
            assert!(watch.first_miss.is_none());
        }
        // A failing ordinary path must still trip the owner when the spare
        // keeps working, including occasional failures of both paths.
        let start = watch.next;
        for i in 0..12 {
            watch
                .inspect(start + Duration::from_secs(i), |_| {
                    if i % 3 == 1 {
                        Reach::Stalled
                    } else {
                        Reach::SpareOnly
                    }
                })
                .unwrap();
        }
        assert!(
            watch
                .inspect(start + Duration::from_secs(12), |_| Reach::SpareOnly)
                .unwrap_err()
                .contains("Windows")
        );
        watch.observe(None);
        assert_eq!(watch.first_miss, None);
        watch.observe(Some(10808));
        watch.inspect(watch.next, |_| Reach::SpareOnly).unwrap();
        for _ in 0..2 {
            watch.inspect(watch.next, |_| Reach::Stalled).unwrap();
        }
        assert!(
            watch
                .inspect(watch.next, |_| Reach::Stalled)
                .unwrap_err()
                .contains("三次")
        );
    }

    #[test]
    fn spare_only_rechecks_are_bounded_and_never_extend_the_deadline() {
        let mut watch = Watch::new();
        watch.observe(Some(10809));
        let start = watch.next;
        for n in 0..30 {
            watch
                .inspect(start + Duration::from_millis(n * 300), |_| Reach::SpareOnly)
                .unwrap();
        }
        assert!(watch.next < start + Duration::from_secs(12));
        watch.inspect(watch.next, |_| Reach::Normal).unwrap();
        assert!(watch.first_miss.is_none());
        let start = watch.next;
        for n in 0..=40 {
            let now = start + Duration::from_millis(n * 300);
            assert_eq!(watch.next, now);
            assert_eq!(watch.inspect(now, |_| Reach::SpareOnly).is_err(), n == 40);
        }
    }

    #[test]
    #[ignore = "offline: real loopback socket, simulated proxy settings, four minutes"]
    fn ordinary_loopback_soak_then_hung_accept_loop() {
        simulated_profile(false, |journal| {
            let flag = journal.with_extension("watch");
            fs::write(&flag, []).unwrap();
            let cancel = AtomicBool::new(false);
            let listener = crate::ingress::test_listener();
            let port = listener.local_addr().unwrap().port();
            let mut owner = Guard::launch(&journal).unwrap();
            owner.request(Action::Proxy(Some(port)), &cancel).unwrap();
            let start = Instant::now();
            let mut heartbeat = Instant::now();
            let mut samples = [0usize; 2];
            let mut count = 0;
            std::thread::scope(|scope| {
                let mut ended_early = false;
                let reader = scope.spawn(|| {
                    while !cancel.load(Ordering::Acquire)
                        && start.elapsed() < Duration::from_secs(250)
                    {
                        match listener.accept() {
                            Ok((mut peer, _)) => {
                                peer.set_read_timeout(Some(Duration::from_millis(500)))
                                    .unwrap();
                                let _ = peer.read(&mut [0]);
                            }
                            Err(_) => std::thread::sleep(Duration::from_millis(5)),
                        }
                    }
                });
                while start.elapsed() < Duration::from_secs(240) {
                    let sample = responsive(port);
                    if sample != Reach::Stalled {
                        samples[(sample == Reach::SpareOnly) as usize] += 1;
                    }
                    count += 1;
                    if heartbeat.elapsed() >= Duration::from_secs(4) {
                        if owner
                            .request(Action::Inspect(Some(false)), &cancel)
                            .is_err()
                            || !journal.exists()
                            || !owner.running()
                        {
                            ended_early = true;
                            break;
                        }
                        heartbeat = Instant::now();
                    }
                    if count % 50 == 0 {
                        println!(
                            "loopback checks={count} normal={} spare={}",
                            samples[0], samples[1]
                        );
                    }
                    std::thread::sleep(Duration::from_millis(440));
                }
                cancel.store(true, Ordering::Release);
                reader.join().unwrap();
                assert!(!ended_early, "owner ended unexpectedly");
            });
            assert!(samples[0] > 0 && owner.running() && journal.exists());
            println!(
                "loopback total={count} normal={} spare={}",
                samples[0], samples[1]
            );
            // Retain the bound socket, with nobody reading the requests.
            wait_for_exit(&mut owner, Duration::from_secs(14));
            assert!(owner.stopped_reason().contains("三次"));
            drop(listener);
            fs::remove_file(flag).unwrap();
        });
    }

    #[test]
    fn only_three_fresh_loopback_failures_trip_the_owner() {
        let mut watch = Watch::new();
        watch.observe(Some(30120));
        let mut now = watch.next;
        for (i, ok) in [false, false, true, false, false, false]
            .into_iter()
            .enumerate()
        {
            assert!(
                watch
                    .inspect(now - Duration::from_millis(1), |_| panic!("too soon"))
                    .is_ok()
            );
            assert_eq!(
                watch
                    .inspect(now, |port| {
                        assert_eq!(port, 30120);
                        if ok { Reach::Normal } else { Reach::Stalled }
                    })
                    .is_ok(),
                i < 5
            );
            now = watch.next;
        }
        watch.observe(None);
        assert!(
            watch
                .inspect(now + Duration::from_secs(50), |_| panic!("no lease"))
                .is_ok()
        );
    }

    fn wait_for_exit(g: &mut Guard, limit: Duration) {
        let start = Instant::now();
        while g.running() {
            assert!(start.elapsed() < limit, "unresponsive owner");
            std::thread::sleep(Duration::from_millis(15));
        }
        println!("owner finished after {}ms", start.elapsed().as_millis());
        g.close().unwrap();
        assert!(!g.journal.exists());
    }

    #[test]
    fn heartbeat_expiry_releases_even_with_an_open_pipe() {
        simulated_profile(false, |journal| {
            let flag = journal.with_extension("short");
            fs::write(&flag, []).unwrap();
            let mut owner = Guard::launch(&journal).unwrap();
            let stop = AtomicBool::new(false);
            owner.request(Action::Proxy(Some(21009)), &stop).unwrap();
            for _ in 0..3 {
                std::thread::sleep(Duration::from_millis(310));
                owner.request(Action::Inspect(Some(false)), &stop).unwrap();
                assert!(journal.exists() && owner.running());
            }
            wait_for_exit(&mut owner, Duration::from_secs(4));
            assert!(owner.stopped_reason().contains("心跳"));
            fs::remove_file(flag).unwrap();
        });
    }

    #[test]
    fn owner_releases_when_tcp_accepts_but_relay_never_runs() {
        simulated_profile(false, |journal| {
            let flag = journal.with_extension("watch");
            fs::write(&flag, []).unwrap();
            let stuck = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
            let port = stuck.local_addr().unwrap().port();
            let mut owner = Guard::launch(&journal).unwrap();
            owner
                .request(Action::Proxy(Some(port)), &AtomicBool::new(false))
                .unwrap();
            assert!(journal.exists());
            let start = Instant::now();
            wait_for_exit(&mut owner, Duration::from_secs(12));
            assert!(owner.stopped_reason().contains("三次"));
            assert!(start.elapsed() >= Duration::from_secs(6));
            fs::remove_file(flag).unwrap();
        });
    }

    #[test]
    fn emergency_restore_is_profile_scoped_and_does_not_need_the_gui() {
        simulated_profile(false, |journal| {
            let stop = AtomicBool::new(false);
            let gui = crate::recovery::Signal::listen(&journal).unwrap();
            let mut owner = Guard::launch(&journal).unwrap();
            owner.request(Action::Proxy(Some(21009)), &stop).unwrap();
            assert!(journal.exists());
            let other = journal
                .parent()
                .unwrap()
                .join("other")
                .join("system-proxy.json");
            assert!(!crate::recovery::restore(&other).unwrap());
            assert!(!gui.requested() && owner.running() && journal.exists());
            assert!(crate::recovery::restore(&journal).unwrap());
            assert!(gui.requested() && !journal.exists());
            wait_for_exit(&mut owner, Duration::from_secs(3));
            assert!(!crate::recovery::restore(&journal).unwrap());
            // A delayed launch cannot undo the user's request.
            let mut stale = Guard::launch(&journal).unwrap();
            assert!(stale.request(Action::Proxy(Some(21009)), &stop).is_err());
            wait_for_exit(&mut stale, Duration::from_secs(3));
            gui.clear();
            let mut fresh = Guard::launch(&journal).unwrap();
            fresh.request(Action::Proxy(Some(21009)), &stop).unwrap();
            assert!(journal.exists());
            fresh.close().unwrap();
        });
    }

    #[test]
    fn unexpected_owner_death_rolls_back_the_record_before_returning() {
        simulated_profile(false, |journal| {
            let mut owner = Guard::launch(&journal).unwrap();
            owner
                .request(Action::Proxy(Some(21009)), &AtomicBool::new(false))
                .unwrap();
            assert!(journal.exists());
            owner.child.kill().unwrap();
            assert!(owner.close().unwrap_err().contains("已核对"));
            assert!(!journal.exists());
            assert!(!crate::recovery::restore(&journal).unwrap());
        });
    }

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
