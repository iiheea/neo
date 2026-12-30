//! Opt-in local Steam diagnostics. Only the current user's registered desktop
//! client is considered. No packets, logs, history or connection list leave the sampler.
use std::{
    collections::HashSet,
    mem::{offset_of, size_of},
    net::{IpAddr, Ipv4Addr, Ipv6Addr, SocketAddr},
    sync::mpsc,
    thread::JoinHandle,
    time::{Duration, Instant},
};
use windows_sys::Win32::{
    Foundation::{
        CloseHandle, ERROR_FILE_NOT_FOUND, ERROR_INSUFFICIENT_BUFFER, ERROR_INVALID_PARAMETER,
        ERROR_SUCCESS, GetLastError,
    },
    NetworkManagement::IpHelper::*,
    Networking::WinSock::{AF_INET, AF_INET6},
    System::{
        Registry::{HKEY_CURRENT_USER, RRF_RT_REG_DWORD, RegGetValueW},
        Threading::{OpenProcess, PROCESS_QUERY_LIMITED_INFORMATION, QueryFullProcessImageNameW},
    },
};

const PERIOD: Duration = Duration::from_millis(850);
const LIMIT: Duration = Duration::from_secs(180);
const LISTEN: u32 = MIB_TCP_STATE_LISTEN as u32;
const WAITING: u32 = MIB_TCP_STATE_SYN_SENT as u32;
const OPEN: u32 = MIB_TCP_STATE_ESTAB as u32;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Issue {
    Missing,
    Changed,
    Unavailable,
}

fn steam_pid() -> Result<u32, Issue> {
    let mut pid = 0u32;
    let mut size = size_of::<u32>() as u32;
    // SAFETY: Both names are terminated. Only a DWORD can fit in the supplied buffer.
    let result = unsafe {
        RegGetValueW(
            HKEY_CURRENT_USER,
            windows_sys::w!("Software\\Valve\\Steam\\ActiveProcess"),
            windows_sys::w!("pid"),
            RRF_RT_REG_DWORD,
            std::ptr::null_mut(),
            std::ptr::addr_of_mut!(pid).cast(),
            &mut size,
        )
    };
    match result {
        ERROR_SUCCESS if size == 4 && pid != 0 => {}
        ERROR_SUCCESS | ERROR_FILE_NOT_FOUND => return Err(Issue::Missing),
        _ => return Err(Issue::Unavailable),
    }
    if !matches_image(pid, "steam.exe")? {
        return Err(Issue::Missing);
    }
    Ok(pid)
}

fn matches_image(pid: u32, expected: &str) -> Result<bool, Issue> {
    let mut name = [0u16; 2048];
    let mut length = name.len() as u32;
    // SAFETY: This handle has query rights only and is closed on every return.
    let ok = unsafe {
        let handle = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, 0, pid);
        if handle.is_null() {
            return Err(if GetLastError() == ERROR_INVALID_PARAMETER {
                Issue::Missing
            } else {
                Issue::Unavailable
            });
        }
        let ok = QueryFullProcessImageNameW(handle, 0, name.as_mut_ptr(), &mut length);
        CloseHandle(handle);
        ok
    };
    if ok == 0 || length == 0 || length as usize > name.len() {
        return Err(Issue::Unavailable);
    }
    let path = String::from_utf16_lossy(&name[..length as usize]);
    Ok(path
        .rsplit(['\\', '/'])
        .next()
        .is_some_and(|v| v.eq_ignore_ascii_case(expected)))
}

#[derive(Clone, Copy)]
struct Row {
    pid: u32,
    state: u32,
    src: SocketAddr,
    dst: SocketAddr,
}

fn endpoint(ip: IpAddr, port: u32) -> SocketAddr {
    SocketAddr::new(ip.to_canonical(), u16::from_be(port as u16))
}

fn table(family: u16, steam: u32, owner: u32, rows: &mut Vec<Row>) -> Result<(), Issue> {
    let mut buffer = vec![0u32; 4096];
    // Windows can add rows between the sizing call and the copy.
    for _ in 0..4 {
        let mut size = (buffer.len() * 4) as u32;
        // SAFETY: The table headers and all OWNER_PID fields have alignment <= 4.
        // The kernel receives exactly the allocated number of bytes.
        let rc = unsafe {
            GetExtendedTcpTable(
                buffer.as_mut_ptr().cast(),
                &mut size,
                0,
                family as u32,
                TCP_TABLE_OWNER_PID_ALL,
                0,
            )
        };
        if rc == ERROR_INSUFFICIENT_BUFFER && size <= 8 * 1024 * 1024 {
            buffer.resize((size as usize).div_ceil(4) + 128, 0);
            continue;
        }
        if rc != ERROR_SUCCESS || size as usize > buffer.len() * 4 {
            return Err(Issue::Unavailable);
        }
        return decode(family, &buffer, size as usize, |row| {
            if (row.pid == steam && matches!(row.state, OPEN | WAITING))
                || (row.pid == owner && row.state == OPEN && row.src.ip().is_loopback())
                || (row.state == LISTEN
                    && (row.src.ip().is_unspecified() || row.src.ip().is_loopback()))
            {
                rows.push(row);
            }
        });
    }
    Err(Issue::Unavailable)
}

fn decode(
    family: u16,
    buffer: &[u32],
    size: usize,
    mut visit: impl FnMut(Row),
) -> Result<(), Issue> {
    if size < 4 || size > std::mem::size_of_val(buffer) {
        return Err(Issue::Unavailable);
    }
    let count = buffer[0] as usize;
    macro_rules! entries {
        ($table:ty, $kind:ty) => {{
            let offset = offset_of!($table, table);
            if count > size.saturating_sub(offset) / size_of::<$kind>() {
                return Err(Issue::Unavailable);
            }
            // SAFETY: Both concrete Win32 row types consist only of DWORDs
            // and byte arrays. The table offset, alignment and count are checked.
            const {
                assert!(std::mem::align_of::<$kind>() <= 4 && offset_of!($table, table) == 4);
            }
            unsafe { std::slice::from_raw_parts(buffer.as_ptr().add(1).cast::<$kind>(), count) }
        }};
    }
    match family {
        AF_INET => {
            let v4 = |v: u32| IpAddr::V4(Ipv4Addr::from(v.to_ne_bytes()));
            for r in entries!(MIB_TCPTABLE_OWNER_PID, MIB_TCPROW_OWNER_PID) {
                visit(Row {
                    pid: r.dwOwningPid,
                    state: r.dwState,
                    src: endpoint(v4(r.dwLocalAddr), r.dwLocalPort),
                    dst: endpoint(v4(r.dwRemoteAddr), r.dwRemotePort),
                });
            }
        }
        AF_INET6 => {
            let v6 = |v| IpAddr::V6(Ipv6Addr::from(v));
            for r in entries!(MIB_TCP6TABLE_OWNER_PID, MIB_TCP6ROW_OWNER_PID) {
                visit(Row {
                    pid: r.dwOwningPid,
                    state: r.dwState,
                    src: endpoint(v6(r.ucLocalAddr), r.dwLocalPort),
                    dst: endpoint(v6(r.ucRemoteAddr), r.dwRemotePort),
                });
            }
        }
        _ => return Err(Issue::Unavailable),
    }
    Ok(())
}

#[derive(Clone, Copy, Default, PartialEq, Eq)]
pub(crate) struct Ingress {
    ports: Option<(u16, u16)>,
    tun: bool,
}

impl Ingress {
    pub(crate) fn current(app: &crate::app::RainApp) -> Self {
        let Some(session) = app.network.as_ref().filter(|s| s.healthy) else {
            return Self::default();
        };
        Self {
            ports: app
                .core
                .as_ref()
                .filter(|v| v.relay.is_some())
                .map(|c| (c.socks, c.http)),
            tun: session.active.tun && !app.verification.tun_unverified,
        }
    }
}

#[derive(Default)]
struct Tick {
    local: bool,
    tun: bool,
    waiting: HashSet<SocketAddr>,
}

fn classify(rows: &[Row], steam: u32, owner: u32, ingress: Ingress) -> Tick {
    let mut tick = Tick::default();
    for r in rows.iter().filter(|r| r.pid == steam) {
        if r.dst.ip().is_loopback() && r.src.ip().is_loopback() && r.dst.port() != 0 {
            if r.state == WAITING
                && !rows.iter().any(|s| {
                    s.state == LISTEN
                        && s.src.port() == r.dst.port()
                        && (s.src.ip() == r.dst.ip()
                            || s.src.ip().is_unspecified()
                            || s.src.is_ipv6())
                })
            {
                tick.waiting.insert(r.dst);
            }
            if r.state == OPEN
                && ingress
                    .ports
                    .is_some_and(|(socks, http)| r.dst.port() == http || r.dst.port() == socks)
                && rows
                    .iter()
                    .any(|s| s.pid == owner && s.state == OPEN && s.src == r.dst && s.dst == r.src)
            {
                tick.local = true;
            }
        } else if r.state == OPEN
            && ingress.tun
            && crate::tun::is_source(r.src.ip())
            && !r.dst.ip().is_loopback()
            && !r.dst.ip().is_unspecified()
        {
            tick.tun = true;
        }
    }
    tick
}

fn sample(ingress: Ingress) -> Result<(u32, Tick), Issue> {
    let steam = steam_pid()?;
    let owner = std::process::id();
    let mut rows = Vec::new();
    table(AF_INET, steam, owner, &mut rows)?;
    table(AF_INET6, steam, owner, &mut rows)?;
    if steam_pid()? != steam {
        return Err(Issue::Changed);
    }
    Ok((steam, classify(&rows, steam, owner, ingress)))
}

#[derive(Clone, Copy, Default)]
struct Report {
    sampled: u32,
    local: u32,
    tun: u32,
    waiting: u32,
    repeated: bool,
    issue: Option<Issue>,
}

#[derive(Default)]
struct Series {
    pid: Option<u32>,
    previous: HashSet<SocketAddr>,
    last: Option<Instant>,
    report: Report,
}
impl Series {
    fn push(&mut self, now: Instant, reading: Result<(u32, Tick), Issue>) -> Report {
        let (pid, tick) = match reading {
            Ok((pid, _)) if self.pid.is_some_and(|p| p != pid) => {
                return Report {
                    issue: Some(Issue::Changed),
                    ..Default::default()
                };
            }
            Ok(v) => v,
            Err(issue) => {
                return Report {
                    issue: Some(issue),
                    ..Default::default()
                };
            }
        };
        self.pid = Some(pid);
        let r = &mut self.report;
        r.sampled += 1;
        r.local += u32::from(tick.local);
        r.tun += u32::from(tick.tun);
        r.waiting += u32::from(!tick.waiting.is_empty());
        // An isolated SYN, two different destinations, or a gap (such as
        // resume from sleep) must not become a stale proxy warning.
        if self
            .last
            .is_some_and(|t| now.saturating_duration_since(t) <= PERIOD * 3)
            && !tick.waiting.is_disjoint(&self.previous)
        {
            r.repeated = true;
        }
        self.previous = tick.waiting;
        self.last = Some(now);
        *r
    }
}

struct Watch {
    stop: mpsc::Sender<()>,
    thread: Option<JoinHandle<()>>,
    receive: mpsc::Receiver<Report>,
    started: Instant,
}
impl Drop for Watch {
    fn drop(&mut self) {
        let _ = self.stop.send(());
        if let Some(worker) = self.thread.take() {
            let _ = worker.join();
        }
    }
}

#[derive(Default)]
pub(crate) struct Observation {
    job: Option<Watch>,
    report: Report,
}

impl Observation {
    pub(crate) fn running(&self) -> bool {
        self.job.is_some()
    }
    pub(crate) fn poll(&mut self) {
        if let Some(job) = &self.job {
            loop {
                match job.receive.try_recv() {
                    Ok(r) => self.report = r,
                    Err(mpsc::TryRecvError::Empty) => break,
                    Err(mpsc::TryRecvError::Disconnected) => {
                        self.job = None;
                        break;
                    }
                }
            }
        }
    }
    pub(crate) fn toggle(&mut self, ctx: &egui::Context, ingress: Ingress) {
        if self.job.take().is_some() {
            self.report = Report::default();
        } else {
            self.launch(ctx.clone(), LIMIT, PERIOD, move || sample(ingress));
        }
    }
    fn launch(
        &mut self,
        ctx: egui::Context,
        limit: Duration,
        period: Duration,
        mut read: impl FnMut() -> Result<(u32, Tick), Issue> + Send + 'static,
    ) {
        *self = Self::default();
        let (stop, cancel) = mpsc::channel();
        let (tx, receive) = mpsc::channel();
        let started = Instant::now();
        let result = std::thread::Builder::new()
            .name("RainSteamLocal".into())
            .spawn(move || {
                let mut series = Series::default();
                while started.elapsed() < limit && cancel.try_recv().is_err() {
                    let report = series.push(Instant::now(), read());
                    if tx.send(report).is_err() || report.issue.is_some() {
                        break;
                    }
                    ctx.request_repaint();
                    let left = limit.saturating_sub(started.elapsed());
                    if cancel.recv_timeout(period.min(left)) != Err(mpsc::RecvTimeoutError::Timeout)
                    {
                        break;
                    }
                }
                drop(tx);
                ctx.request_repaint();
            });
        match result {
            Ok(thread) => {
                self.job = Some(Watch {
                    stop,
                    thread: Some(thread),
                    receive,
                    started,
                })
            }
            Err(_) => self.report.issue = Some(Issue::Unavailable),
        }
    }
}

#[derive(Clone, Copy, PartialEq, Eq, Debug)]
enum Tone {
    Quiet,
    Observed,
    Warning,
}

impl Report {
    fn guidance(self) -> (&'static str, Tone) {
        if let Some(issue) = self.issue {
            return (
                match issue {
                    Issue::Missing => "未找到运行中的 Steam 客户端。打开客户端后请重新观察。",
                    Issue::Changed => "Steam 客户端已重启，请重新观察。",
                    Issue::Unavailable => "无法核实客户端或 Windows 连接状态，请稍后重试。",
                },
                Tone::Warning,
            );
        }
        if self.repeated {
            return (
                "可能沿用旧代理。待 Rain 稳定后，完全退出 Steam 再打开。",
                Tone::Warning,
            );
        }
        if self.sampled < 2 {
            return ("观察期间在 Steam 刷新页面或等待重连。", Tone::Quiet);
        }
        if self.waiting > 0 {
            return (
                "有短暂的本机连接尝试，证据不足以判断是否沿用旧代理。",
                Tone::Quiet,
            );
        }
        if self.local > 0 || self.tun > 0 {
            return (
                "已观察到接入。可再用「当前分流」检查各项公开资源。",
                Tone::Observed,
            );
        }
        (
            "尚未看到接入。空闲、短连接和网页子进程可能不在样本里。",
            Tone::Quiet,
        )
    }
}

impl Observation {
    pub(crate) fn panel(
        &mut self,
        ui: &mut egui::Ui,
        g: &crate::glass::Glass,
        ingress: Ingress,
        warning: bool,
    ) -> bool {
        use crate::glass::*;
        use egui::Align2;
        let v = self.report;
        if warning {
            let r = row(ui, 22.);
            g.status_line(ui, r, "接管异常", 12., Some(GOLD));
        }
        let neutral = v.issue.is_some() || v.sampled < 2;
        let evidence = |count: u32, text: &str, enabled: bool| {
            if v.sampled == 0 && !self.running() {
                "—".to_string()
            } else if !enabled {
                "未开启".to_string()
            } else if neutral {
                "等待采样".to_string()
            } else if count == 0 {
                "暂未观察到".to_string()
            } else {
                format!("{text} · {count} 次采样")
            }
        };
        let client = match v.issue {
            Some(Issue::Missing) => "未检测到".to_string(),
            Some(Issue::Changed) => "进程已变化".to_string(),
            Some(Issue::Unavailable) => "读取失败".to_string(),
            None if v.sampled > 0 => format!("已识别主进程 · {} 次采样", v.sampled),
            None if self.running() => "正在确认".to_string(),
            None => "—".to_string(),
        };
        let rows = [
            ("Steam 客户端", client, false),
            (
                "Rain 端口",
                evidence(v.local, "已核对双方连接", ingress.ports.is_some()),
                v.local > 0,
            ),
            (
                "TUN 网卡",
                evidence(v.tun, "连接来自虚拟网卡", ingress.tun),
                v.tun > 0,
            ),
            (
                "本机空端口",
                evidence(
                    v.waiting,
                    if v.repeated {
                        "同一端口连续无监听"
                    } else {
                        "短暂尝试"
                    },
                    true,
                ),
                false,
            ),
        ];
        for (i, (title, text, positive)) in rows.into_iter().enumerate() {
            let b = row(ui, 48.);
            g.inset(ui, b, 12.);
            let color = if (i == 3 && v.repeated) || (i == 0 && v.issue.is_some()) {
                GOLD
            } else if positive && !neutral && !warning {
                g.green
            } else {
                g.muted
            };
            ui.painter()
                .circle_filled(b.left_center() + egui::vec2(14., 0.), 3., color);
            fit(
                ui,
                at(b, 26., 0., 107., 48.),
                title,
                13.,
                g.ink,
                Align2::LEFT_CENTER,
            );
            let msg = if i > 0 && v.issue.is_some() {
                "无法判断"
            } else {
                &text
            };
            fit(
                ui,
                at(b, 137., 0., b.width() - 150., 48.),
                msg,
                12.,
                g.ink,
                Align2::LEFT_CENTER,
            );
        }
        if v.issue.is_some() || v.sampled > 0 {
            let (tip, tone) = v.guidance();
            let b = row(ui, 48.);
            let marker = match tone {
                Tone::Warning => Some(GOLD),
                Tone::Observed if !warning => Some(g.green),
                _ => None,
            };
            g.status_line(ui, b, tip, 13., marker);
        }
        let r = row(ui, 36.);
        if g.button(
            ui,
            "back-services",
            at(r, 0., 0., 100., 36.),
            "返回站点",
            false,
        ) {
            return true;
        }
        let (action, progress) = if let Some(job) = &self.job {
            (
                "停止观察",
                format!(
                    "观察中 · {} 秒",
                    job.started.elapsed().as_secs().min(LIMIT.as_secs())
                ),
            )
        } else if v.sampled > 0 || v.issue.is_some() {
            ("重新观察", String::new())
        } else {
            ("开始观察", String::new())
        };
        fit(
            ui,
            at(r, 107., 0., r.width() - 235., 36.),
            &progress,
            12.,
            g.muted,
            Align2::CENTER_CENTER,
        );
        if g.button(ui, "watch-steam", right(r, 0., 0., 119., 36.), action, true) {
            self.toggle(ui.ctx(), ingress);
        }
        false
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::{
        net::{TcpListener, TcpStream},
        sync::{
            Arc,
            atomic::{AtomicU32, Ordering},
        },
    };

    fn entry() -> Ingress {
        Ingress {
            ports: Some((4567, 4568)),
            tun: true,
        }
    }
    fn flow(pid: u32, state: u32, a: &str, b: &str) -> Row {
        Row {
            pid,
            state,
            src: a.parse().unwrap(),
            dst: b.parse().unwrap(),
        }
    }
    fn waiting(port: u16) -> Tick {
        classify(
            &[flow(
                11,
                WAITING,
                "127.0.0.1:9001",
                &format!("127.0.0.1:{port}"),
            )],
            11,
            12,
            entry(),
        )
    }
    #[test]
    fn owner_and_reverse_tuple_are_both_required() {
        for port in [4567, 4568] {
            let out = flow(11, OPEN, "127.0.0.1:9001", &format!("127.0.0.1:{port}"));
            let accepted = Row {
                pid: 12,
                state: OPEN,
                src: out.dst,
                dst: out.src,
            };
            let test = |r: &[Row]| classify(r, 11, 12, entry()).local;
            assert!(test(&[out, accepted]));
            assert!(!test(&[out]));
            assert!(!test(&[
                out,
                Row {
                    pid: 13,
                    ..accepted
                }
            ]));
            assert!(!test(&[Row { pid: 42, ..out }, accepted]));
            assert!(!test(&[
                out,
                Row {
                    dst: "127.0.0.1:9002".parse().unwrap(),
                    ..accepted
                }
            ]));
            assert!(!test(&[
                out,
                Row {
                    state: LISTEN,
                    ..accepted
                }
            ]));
            assert!(!classify(&[out, accepted], 11, 12, Ingress::default()).local);
            let other = Ingress {
                ports: Some((7777, 8888)),
                ..entry()
            };
            assert!(!classify(&[out, accepted], 11, 12, other).local);
        }
    }

    #[test]
    fn only_established_tun_sources_count() {
        for (a, b) in [
            ("172.19.8.1:1002", "192.0.2.5:443"),
            ("[fd79:6169:6e01:8::1]:1002", "[2001:db8::5]:443"),
        ] {
            let r = flow(11, OPEN, a, b);
            assert!(classify(&[r], 11, 12, entry()).tun);
            assert!(!classify(&[r], 11, 12, Ingress::default()).tun);
            assert!(
                !classify(
                    &[Row {
                        state: WAITING,
                        ..r
                    }],
                    11,
                    12,
                    entry()
                )
                .tun
            );
            assert!(!classify(&[Row { pid: 13, ..r }], 11, 12, entry()).tun);
        }
        let other = flow(11, OPEN, "172.19.8.2:1002", "192.0.2.5:443");
        assert!(!classify(&[other], 11, 12, entry()).tun);
    }

    #[test]
    fn never_warn_for_local_services_or_other_processes() {
        let a = flow(11, WAITING, "127.0.0.1:3001", "127.0.0.1:8000");
        let b = flow(11, WAITING, "[::1]:3001", "[::1]:8000");
        for candidate in [a, b] {
            let empty = |rows: &[Row]| classify(rows, 11, 12, entry()).waiting.is_empty();
            assert!(!empty(&[candidate]));
            for listener in ["[::]:8000", "[::1]:8000", "0.0.0.0:8000"] {
                assert!(empty(&[
                    candidate,
                    flow(100, LISTEN, listener, "0.0.0.0:0")
                ]));
            }
            assert!(empty(&[
                candidate,
                Row {
                    src: candidate.dst,
                    pid: 44,
                    state: LISTEN,
                    ..candidate
                }
            ]));
            assert!(empty(&[Row {
                state: OPEN,
                ..candidate
            }]));
            assert!(empty(&[Row {
                pid: 24,
                ..candidate
            }]));
            assert!(!empty(&[
                candidate,
                flow(100, LISTEN, "0.0.0.0:9000", "0.0.0.0:0")
            ]));
        }
        let outside = flow(11, WAITING, "172.19.8.1:3333", "192.0.2.5:443");
        assert!(classify(&[outside], 11, 12, entry()).waiting.is_empty());
    }

    #[test]
    fn isolated_or_interrupted_samples_are_inconclusive() {
        let t = Instant::now();
        let mut s = Series::default();
        let mut frame = |n, pid, v| s.push(t + PERIOD * n, Ok((pid, v)));
        assert!(!frame(0, 11, waiting(9100)).repeated);
        assert!(!frame(1, 11, waiting(9101)).repeated);
        assert!(!frame(2, 11, Tick::default()).repeated);
        assert!(!frame(3, 11, waiting(9101)).repeated);
        assert!(!frame(9, 11, waiting(9101)).repeated);
        let repeated = frame(10, 11, waiting(9101));
        assert!(repeated.repeated && repeated.waiting == 5 && repeated.sampled == 6);
        assert_eq!(repeated.guidance().1, Tone::Warning);
        let changed = frame(11, 22, waiting(9101));
        assert_eq!(changed.issue, Some(Issue::Changed));
        assert!(!changed.repeated && changed.sampled == 0);
        for issue in [Issue::Missing, Issue::Unavailable] {
            let r = s.push(t, Err(issue));
            assert!(r.issue == Some(issue) && r.sampled == 0);
            assert_eq!(r.guidance().1, Tone::Warning);
        }
        let mut fresh = Series::default();
        assert_eq!(
            fresh
                .push(
                    t,
                    Ok((
                        11,
                        Tick {
                            local: true,
                            ..Default::default()
                        }
                    ))
                )
                .guidance()
                .1,
            Tone::Quiet
        );
        assert_eq!(
            fresh
                .push(t + PERIOD, Ok((11, Tick::default())))
                .guidance()
                .1,
            Tone::Observed
        );
        assert_eq!(
            fresh
                .push(t + PERIOD * 2, Ok((11, waiting(7777))))
                .guidance()
                .1,
            Tone::Quiet
        );
        assert_eq!(
            Report {
                sampled: 200,
                ..Default::default()
            }
            .guidance()
            .1,
            Tone::Quiet
        );
    }

    #[test]
    fn truncated_tables_and_network_byte_order() {
        for family in [AF_INET, AF_INET6] {
            for (v, n) in [
                (&[][..], 0),
                (&[1][..], 4),
                (&[0], 6),
                (&[u32::MAX, 0, 0], 12),
                (&[100, 0, 0], 11),
            ] {
                assert_eq!(decode(family, v, n, |_| panic!()), Err(Issue::Unavailable));
            }
            assert!(decode(family, &[0], 4, |_| panic!()).is_ok());
        }
        let v = [
            1,
            OPEN,
            u32::from_ne_bytes([127, 0, 0, 1]),
            0xdead5000,
            u32::from_ne_bytes([192, 0, 2, 1]),
            0xdeadbb01,
            42,
        ];
        let mut decoded = vec![];
        decode(AF_INET, &v, 28, |r| decoded.push(r)).unwrap();
        assert!(decoded.len() == 1 && decoded[0].pid == 42 && decoded[0].state == OPEN);
        assert_eq!(decoded[0].src, "127.0.0.1:80".parse().unwrap());
        assert_eq!(decoded[0].dst, "192.0.2.1:443".parse().unwrap());
        assert_eq!(
            endpoint(IpAddr::V6(Ipv4Addr::LOCALHOST.to_ipv6_mapped()), 0x5000),
            decoded[0].src
        );
        assert!(decode(AF_INET, &v, 27, |_| panic!()).is_err());
    }

    #[test]
    fn windows_ipv4_and_ipv6_match_real_loopback_pairs() {
        let pid = std::process::id();
        let exe = std::env::current_exe().unwrap();
        let name = exe.file_name().unwrap().to_str().unwrap();
        assert!(matches_image(pid, &name.to_ascii_uppercase()).unwrap());
        assert!(!matches_image(pid, &format!("x{name}")).unwrap());
        assert!(!matches_image(pid, "steam.exe").unwrap());
        for (addr, family) in [("127.0.0.1:0", AF_INET), ("[::1]:0", AF_INET6)] {
            let server = TcpListener::bind(addr).unwrap();
            let addr = server.local_addr().unwrap();
            let client = TcpStream::connect(addr).unwrap();
            let (peer, from) = server.accept().unwrap();
            assert_eq!(from, client.local_addr().unwrap());
            let start = Instant::now();
            loop {
                let mut rows = Vec::new();
                table(family, pid, pid, &mut rows).unwrap();
                let ours = rows
                    .iter()
                    .any(|r| r.state == LISTEN && r.src == addr && r.pid == pid);
                let scope = Ingress {
                    ports: Some((addr.port(), 0)),
                    tun: false,
                };
                let got = classify(&rows, pid, pid, scope);
                if ours && got.local {
                    assert!(!classify(&rows, pid, 0, scope).local);
                    assert!(!got.tun);
                    break;
                }
                assert!(start.elapsed() < Duration::from_secs(2));
                std::thread::sleep(Duration::from_millis(15));
            }
            drop((peer, client, server));
        }
    }

    #[test]
    fn observing_stops_on_timeout_cancel_and_drop() {
        let ctx = egui::Context::default();
        let mut v = Observation::default();
        let count = Arc::new(AtomicU32::new(0));
        let read = |count: Arc<AtomicU32>| {
            move || {
                count.fetch_add(1, Ordering::Relaxed);
                Ok((11, Tick::default()))
            }
        };
        let wait = |v: &mut Observation, running: bool| {
            let start = Instant::now();
            loop {
                v.poll();
                if v.running() == running && (!running || v.report.sampled > 0) {
                    break;
                }
                assert!(start.elapsed() < Duration::from_secs(3));
                std::thread::sleep(Duration::from_millis(2));
            }
        };
        v.launch(
            ctx.clone(),
            Duration::from_millis(180),
            Duration::from_millis(20),
            read(count.clone()),
        );
        wait(&mut v, false);
        assert!(v.report.sampled > 1 && v.report.sampled <= 10);
        assert_eq!(v.report.sampled, count.load(Ordering::Relaxed));
        v.launch(ctx.clone(), LIMIT, PERIOD, || Err(Issue::Missing));
        wait(&mut v, false);
        assert_eq!(v.report.issue, Some(Issue::Missing));
        for i in 0..6 {
            v.launch(
                ctx.clone(),
                LIMIT,
                Duration::from_secs(60),
                read(count.clone()),
            );
            wait(&mut v, true);
            let when = Instant::now();
            if i % 2 == 0 {
                v.toggle(&ctx, entry())
            } else {
                v = Default::default()
            }
            assert!(when.elapsed() < Duration::from_secs(1));
            assert!(!v.running() && v.report.sampled == 0);
        }
        assert_eq!(LIMIT.as_secs(), 180);
        assert!((800..=1000).contains(&PERIOD.as_millis()));
    }
}
