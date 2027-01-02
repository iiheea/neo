//! Fixed-purpose HTTPS probes. Timings are reported by the transfer itself;
//! process startup, waiting for a worker and reading a web page are not latency.
use std::{
    io::{BufRead, BufReader, Read},
    net::{IpAddr, SocketAddr},
    process::{Command, Stdio},
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};

const TARGETS: [&str; 3] = [
    "https://www.gstatic.com/generate_204",
    "https://www.google.com/generate_204",
    "https://cp.cloudflare.com/generate_204",
];
const UA: &str = "Rain-Network-Diagnostics";
const STATS: &str = "%{response_code} %{time_starttransfer} %{num_connects} %{http_connect}\n";
const LIMIT: usize = 16384;
const HEAD_LIMIT: usize = 64 * 1024;
#[derive(Debug, Copy, Clone, PartialEq)]
enum Mode {
    Ready,
    ReadyHead,
    ServiceHeaders,
    ServiceSocks,
    Exit,
}
impl Mode {
    fn headers(self) -> bool {
        matches!(self, Self::ServiceHeaders | Self::ServiceSocks)
    }

    fn proxy(self, port: u16) -> String {
        // SOCKS5h sends the hostname to Rain so both inbounds use the same
        // domain rules. Never resolve the destination on the desktop.
        let protocol = if self == Self::ServiceSocks {
            "socks5h"
        } else {
            "http"
        };
        format!("{protocol}://127.0.0.1:{port}")
    }
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct ServicePath {
    pub http: u16,
    pub socks: u16,
}

impl ServicePath {
    fn fallback(self) -> (u16, Mode) {
        if self.socks != 0 {
            (self.socks, Mode::ServiceSocks)
        } else {
            (self.http, Mode::ServiceHeaders)
        }
    }
}

#[derive(Debug)]
enum Failure {
    Cancelled,
    Transport(i32),
    Invalid,
}

fn probe_command(port: u16, mode: Mode) -> Command {
    let mut cmd = crate::runtime::system_curl();
    cmd.args([
        "--connect-timeout",
        "6",
        "--max-time",
        "8",
        "--header",
        "Cache-Control: no-cache, no-store",
        "--user-agent",
        UA,
    ]);
    if port == 0 {
        // Only TUN readiness deliberately uses the OS route.
        cmd.args(["--noproxy", "*", "--ipv4"]);
    } else {
        cmd.args(["--proxy", &mode.proxy(port), "--noproxy", ""]);
        if mode.headers() {
            independent_source(&mut cmd, port);
        }
    }
    cmd
}

// Only the second transport of a site check and the warm-latency backups
// use a separate loopback source. A run of unusable Windows source ports
// shouldn't defeat both attempts. Keep ordinary readiness and TUN untouched.
fn independent_source(cmd: &mut Command, destination: u16) {
    if let Ok(socket) = crate::ingress::spare_source(destination)
        && let Ok(addr) = socket.local_addr()
        && let Some(addr) = addr.as_socket()
    {
        // curl owns its socket. If this source is claimed before launch,
        // binding fails normally without changing the proxy or target.
        cmd.arg("--local-port").arg(addr.port().to_string());
    }
}

// No redirects are followed. Require the real origin header after a successful
// proxy CONNECT, and skip interim HTTP responses. Never interpret body text as
// a status line or a proxy's 200 as proof that the destination was reached.
fn split_response(mut bytes: &[u8], proxied: bool) -> Option<(u16, &[u8])> {
    let mut connect = proxied;
    let mut left = HEAD_LIMIT;
    loop {
        let end = bytes.windows(4).position(|s| s == b"\r\n\r\n")? + 4;
        left = left.checked_sub(end)?;
        let line = bytes[..end].split(|b| *b == b'\n').next()?;
        let mut fields = std::str::from_utf8(line).ok()?.split_ascii_whitespace();
        if !matches!(
            fields.next()?,
            "HTTP/1.0" | "HTTP/1.1" | "HTTP/2" | "HTTP/3"
        ) {
            return None;
        }
        let raw = fields.next()?;
        let status: u16 = raw.parse().ok()?;
        if raw.len() != 3 || !(100..600).contains(&status) || status == 101 {
            return None;
        }
        bytes = &bytes[end..];
        if status < 200 {
            continue;
        }
        if !connect {
            return Some((status, bytes));
        }
        if status != 200 {
            return None;
        }
        connect = false;
    }
}

// curl writes the CONNECT headers as well as the origin headers for an HTTP
// proxy. SOCKS negotiates below HTTP. Never wait for the page body or count
// a proxy's CONNECT status as the site's response.
fn first_origin(mut stream: impl Read, proxied: bool) -> std::io::Result<Vec<u8>> {
    let mut bytes = Vec::new();
    let mut chunk = [0u8; 4096];
    while bytes.len() < HEAD_LIMIT {
        let limit = (HEAD_LIMIT - bytes.len()).min(chunk.len());
        let count = stream.read(&mut chunk[..limit])?;
        if count == 0 {
            break;
        }
        bytes.extend_from_slice(&chunk[..count]);
        if let Some((_, payload)) = split_response(&bytes, proxied) {
            bytes.truncate(bytes.len() - payload.len());
            break;
        }
    }
    Ok(bytes)
}

struct Reply {
    code: u16,
    ms: i32,
    body: Vec<u8>,
}
fn query(
    url: &str,
    port: u16,
    stop: &AtomicBool,
    mode: Mode,
    until: Instant,
) -> Result<Reply, Failure> {
    if stop.load(Ordering::Acquire) || until <= Instant::now() {
        return Err(Failure::Cancelled);
    }
    if port == 0 && !matches!(mode, Mode::Ready | Mode::ReadyHead) {
        return Err(Failure::Invalid);
    }
    let mut cmd = probe_command(port, mode);
    // Windows curl 8.8 can fail with 43 just from enabling --write-out on
    // certain HTTPS responses. Health and exit checks need no curl timing.
    if mode == Mode::Exit {
        cmd.args([
            "--fail",
            "--max-filesize",
            &LIMIT.to_string(),
            "--include",
            "--url",
            url,
        ]);
    } else {
        // Fallback for sites that do not accept HEAD. Never follow a redirect
        // or download the home page when the server ignores the range.
        cmd.args(["--dump-header", "-"]);
        if mode.headers() {
            cmd.arg("--no-buffer");
            if !url.ends_with("/generate_204") {
                cmd.args(["--range", "0-0"]);
            }
        }
        if mode == Mode::ReadyHead {
            // No page body, even when the origin advertises a large file.
            cmd.arg("--head");
        } else {
            cmd.args([
                "--max-filesize",
                if mode == Mode::Ready { "4096" } else { "1" },
            ]);
        }
        cmd.args(["--fail-early", "--output", "NUL", "--url", url]);
    }
    let mut child = cmd
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|_| Failure::Transport(-1))?;
    let sent = Instant::now();
    crate::win32::track_child(&mut child).map_err(|_| Failure::Transport(-1))?;
    let out = child.stdout.take().unwrap();
    let proxied = port != 0 && mode != Mode::ServiceSocks;
    let headers_ready = std::sync::Arc::new(AtomicBool::new(false));
    let signal = headers_ready.clone();
    let reader = std::thread::spawn(move || {
        if mode.headers() {
            let bytes = first_origin(out, proxied)?;
            let elapsed = sent.elapsed();
            signal.store(split_response(&bytes, proxied).is_some(), Ordering::Release);
            return Ok((bytes, elapsed));
        }
        let mut bytes = Vec::new();
        out.take((HEAD_LIMIT + LIMIT + 1) as u64)
            .read_to_end(&mut bytes)
            .map(|_| (bytes, sent.elapsed()))
    });
    let result = loop {
        if stop.load(Ordering::Acquire) {
            break Err(Failure::Cancelled);
        }
        if headers_ready.load(Ordering::Acquire) {
            // Only a complete, verified origin header can finish a bounded GET.
            let _ = child.kill();
            let _ = child.wait();
            break Ok(0);
        }
        if until <= Instant::now() {
            break Err(Failure::Transport(28));
        }
        match child.try_wait() {
            Ok(Some(s)) => break Ok(s.code().unwrap_or(-1)),
            Err(_) => break Err(Failure::Transport(-1)),
            _ => std::thread::sleep(Duration::from_millis(15)),
        }
    };
    if result.is_err() {
        let _ = child.kill();
        let _ = child.wait();
    }
    let (body, elapsed) = reader
        .join()
        .map_err(|_| Failure::Invalid)?
        .map_err(|_| Failure::Invalid)?;
    let code = result?;
    // CURLE_FILESIZE_EXCEEDED is expected only for our bounded GET; the
    // independently parsed HTTP response below is still mandatory.
    if code != 0 && !(mode.headers() && code == 63) {
        return Err(Failure::Transport(code));
    }
    let (status, payload) = split_response(&body, proxied).ok_or(Failure::Invalid)?;
    if mode == Mode::Exit && (status != 200 || payload.len() > LIMIT) {
        return Err(Failure::Invalid);
    }
    Ok(Reply {
        code: status,
        ms: elapsed.as_millis().max(1) as i32,
        body: payload.to_vec(),
    })
}

#[derive(Debug)]
struct Sample {
    code: u16,
    ms: i32,
    connections: u32,
    tunnel: u16,
}
fn sample(line: &str) -> Option<Sample> {
    let mut parts = line.split_whitespace();
    let code = parts.next()?.parse().ok()?;
    let t: f64 = parts.next()?.parse().ok()?;
    let connections = parts.next()?.parse().ok()?;
    let tunnel = parts.next()?.parse().ok()?;
    if parts.next().is_some()
        || !t.is_finite()
        || t <= 0.0
        || t > 10.0
        || !(200..600).contains(&code)
    {
        return None;
    }
    Some(Sample {
        code,
        ms: (t * 1000.).round().max(1.) as i32,
        connections,
        tunnel,
    })
}

// One CONNECT and one warm-up GET, then only GETs on that same tunnel.
// Never retry based on absolute latency or choose the lowest reading.
#[derive(Default, Debug)]
struct WarmSeries {
    cold: Option<i32>,
    values: [i32; 5],
    count: usize,
}

impl WarmSeries {
    fn push(&mut self, s: Sample) -> Result<bool, Failure> {
        let valid_connection = if self.cold.is_none() {
            s.connections > 0 && s.tunnel == 200
        } else {
            s.connections == 0 && matches!(s.tunnel, 0 | 200)
        };
        if !valid_connection {
            return Err(Failure::Invalid);
        }
        self.record(s.code, s.ms)
    }

    fn record(&mut self, code: u16, ms: i32) -> Result<bool, Failure> {
        if code != 204 || ms <= 0 || self.count >= self.values.len() {
            return Err(Failure::Invalid);
        }
        if self.cold.is_none() {
            self.cold = Some(ms);
            return Ok(false);
        }
        self.values[self.count] = ms;
        self.count += 1;
        if self.count == 3 {
            let mut first = [self.values[0], self.values[1], self.values[2]];
            first.sort_unstable();
            // Allow small timer/RTT variations. Extend only a dispersed sample,
            // whether the outlier was unusually fast or unusually slow.
            return Ok(first[2] - first[0] <= (first[1] / 3).max(25));
        }
        Ok(self.count == self.values.len())
    }

    // A failed optional extension does not invalidate three completed GETs.
    fn result(&self) -> Option<(i32, i32)> {
        let n = match self.count {
            3 | 4 => 3,
            5 => 5,
            _ => return None,
        };
        let mut values = self.values;
        values[..n].sort_unstable();
        Some((self.cold?, values[n / 2]))
    }
}

// A fresh client per measured node. Only the first request may open a tunnel.
// A different source port means a reconnect, even when the destination agrees.
struct Reading {
    local: SocketAddr,
    remote: SocketAddr,
    code: u16,
    ms: i32,
}

fn reused_series(
    port: u16,
    stop: &AtomicBool,
    until: Instant,
    mut progress: impl FnMut(),
    mut read: impl FnMut() -> Result<Reading, Failure>,
) -> Result<(i32, i32), Failure> {
    if port == 0 {
        return Err(Failure::Invalid);
    }
    let expected = SocketAddr::from(([127, 0, 0, 1], port));
    let mut local = None;
    let mut series = WarmSeries::default();
    loop {
        if stop.load(Ordering::Acquire) {
            return Err(Failure::Cancelled);
        }
        if Instant::now() >= until {
            return series.result().ok_or(Failure::Transport(28));
        }
        let reading = read();
        if stop.load(Ordering::Acquire) || matches!(reading, Err(Failure::Cancelled)) {
            return Err(Failure::Cancelled);
        }
        if Instant::now() > until {
            return series.result().ok_or(Failure::Transport(28));
        }
        let accepted = reading.and_then(|s| {
            if s.remote != expected
                || !s.local.ip().is_loopback()
                || s.local.port() == 0
                || *local.get_or_insert(s.local) != s.local
            {
                return Err(Failure::Invalid);
            }
            series.record(s.code, s.ms)
        });
        match accepted {
            Ok(false) => progress(),
            Ok(true) => return series.result().ok_or(Failure::Invalid),
            Err(e) => return series.result().ok_or(e),
        }
    }
}

fn local_series(
    url: &str,
    port: u16,
    stop: &AtomicBool,
    until: Instant,
    progress: impl FnMut(),
) -> Result<(i32, i32), Failure> {
    use hyper_util::client::legacy::connect::HttpInfo;
    if stop.load(Ordering::Acquire) || Instant::now() >= until {
        return Err(Failure::Cancelled);
    }
    let client = LocalClient::build(port, reqwest::Client::builder()).ok_or(Failure::Invalid)?;
    reused_series(port, stop, until, progress, || {
        let (response, ms) = client.request(url, false, stop, until)?;
        let info = response
            .extensions()
            .get::<HttpInfo>()
            .ok_or(Failure::Invalid)?;
        Ok(Reading {
            local: info.local_addr(),
            remote: info.remote_addr(),
            code: response.status().as_u16(),
            ms,
        })
    })
}

// Windows curl buffers stdout until exit. The write-out stderr stream flushes
// after every transfer, so stop once a stable median is available. Do not
// include curl diagnostics or response bodies in the sample channel.
fn transfer_sample(line: &str) -> Option<Sample> {
    sample(line.strip_prefix("rain:0 ")?)
}
#[cfg(test)]
fn measure_series(
    url: &str,
    port: u16,
    stop: &AtomicBool,
    until: Instant,
) -> Result<(i32, i32), Failure> {
    sample_series(url, port, stop, until, || {})
}
fn sample_series(
    url: &str,
    port: u16,
    stop: &AtomicBool,
    until: Instant,
    mut progress: impl FnMut(),
) -> Result<(i32, i32), Failure> {
    use std::sync::mpsc::{RecvTimeoutError, sync_channel};
    if stop.load(Ordering::Acquire) || Instant::now() >= until {
        return Err(Failure::Cancelled);
    }
    if port == 0 {
        return Err(Failure::Invalid);
    }
    let mut cmd = probe_command(port, Mode::Ready);
    independent_source(&mut cmd, port);
    cmd.args([
        "--fail-early",
        "--max-filesize",
        "4096",
        "--write-out",
        &format!("%{{stderr}}rain:%{{exitcode}} {STATS}"),
    ]);
    for _ in 0..6 {
        cmd.args(["--output", "NUL", "--url", url]);
    }
    let mut child = cmd
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|_| Failure::Transport(-1))?;
    crate::win32::track_child(&mut child).map_err(|_| Failure::Transport(-1))?;
    let stream = child.stderr.take().unwrap();
    let (tx, rx) = sync_channel(6);
    let reader = std::thread::spawn(move || {
        for line in BufReader::new(stream.take(1024)).lines().take(6) {
            let value = line.ok().as_deref().and_then(transfer_sample);
            if tx.send(value).is_err() {
                break;
            }
        }
    });
    let mut series = WarmSeries::default();
    let completed = loop {
        if stop.load(Ordering::Acquire) {
            break Err(Failure::Cancelled);
        }
        let remaining = until.saturating_duration_since(Instant::now());
        if remaining.is_zero() {
            break series.result().ok_or(Failure::Transport(28));
        }
        match rx.recv_timeout(remaining.min(Duration::from_millis(15))) {
            Ok(Some(s)) => match series.push(s) {
                Ok(false) => progress(),
                Ok(true) | Err(_) => break series.result().ok_or(Failure::Invalid),
            },
            Err(RecvTimeoutError::Timeout) => continue,
            _ => break series.result().ok_or(Failure::Invalid),
        }
    };
    let _ = child.kill();
    let _ = child.wait();
    reader.join().map_err(|_| Failure::Invalid)?;
    #[cfg(test)]
    if std::env::var_os("RAIN_TRACE_DELAY").is_some() {
        println!(
            "warm series cold_ms={:?} reused_ms={:?}",
            series.cold,
            &series.values[..series.count]
        );
    }
    if stop.load(Ordering::Acquire) {
        return Err(Failure::Cancelled);
    }
    completed
}

// A stalled handshake must not consume the whole budget. Accept the first
// complete result, never compare the latency numbers of competing sites.
fn first_valid(
    stop: &AtomicBool,
    deadline: Instant,
    stagger: Duration,
    attempt: impl Fn(&str, &AtomicBool) -> Option<i32> + Sync,
) -> Option<i32> {
    // Prefer a different provider on a stalled path, and leave at least
    // half the budget for the last target if the earlier attempts fail.
    let third =
        (deadline.saturating_duration_since(Instant::now()) / 2).min(Duration::from_millis(3800));
    race_targets(
        stop,
        deadline,
        stagger,
        third,
        [TARGETS[0], TARGETS[2], TARGETS[1]],
        attempt,
    )
}
fn race_targets<'a>(
    stop: &AtomicBool,
    deadline: Instant,
    stagger: Duration,
    third_at: Duration,
    order: impl AsRef<[&'a str]>,
    attempt: impl Fn(&str, &AtomicBool) -> Option<i32> + Sync,
) -> Option<i32> {
    let order = order.as_ref();
    let started = Instant::now();
    if order.is_empty() || stop.load(Ordering::Acquire) || started >= deadline {
        return None;
    }
    let cancel = AtomicBool::new(false);
    let (tx, rx) = std::sync::mpsc::channel();
    let run = |index: usize| {
        let result = attempt(order[index], &cancel);
        let _ = tx.send((index, result));
    };
    let found = std::thread::scope(|scope| {
        scope.spawn(|| run(0));
        let mut launched = 1;
        let mut finished = 0;
        let mut primary_failed = false;
        let found = loop {
            if stop.load(Ordering::Acquire) || Instant::now() >= deadline {
                break None;
            }
            if order.len() >= 2 && launched == 1 && (primary_failed || started.elapsed() >= stagger)
            {
                scope.spawn(|| run(1));
                launched += 1;
            }
            if order.len() >= 3
                && launched == 2
                && (primary_failed || started.elapsed() >= third_at)
            {
                scope.spawn(|| run(2));
                launched += 1;
            }
            if finished == launched {
                break None;
            }
            match rx.recv_timeout(Duration::from_millis(15)) {
                Ok((_, Some(ms))) => break (Instant::now() <= deadline).then_some(ms),
                Ok((i, None)) => {
                    primary_failed |= i == 0;
                    finished += 1;
                }
                Err(_) => {}
            }
        };
        cancel.store(true, Ordering::Release);
        found
    });
    found.filter(|_| !stop.load(Ordering::Acquire))
}

// Direct single-port checks for the opt-in network test suite.
#[cfg(test)]
pub fn health(port: u16, stop: &AtomicBool) -> Result<(), String> {
    ready_until(port, stop, Instant::now() + Duration::from_secs(8))
}

// Keep categories only: never retain raw curl output, endpoints or credentials.
fn failure_class(result: &Result<Reply, Failure>) -> u8 {
    match result {
        Ok(_) | Err(Failure::Invalid) => 1,
        Err(Failure::Transport(5 | 6)) => 2,
        Err(Failure::Transport(7)) => 4,
        Err(Failure::Transport(28)) => 8,
        Err(Failure::Transport(35 | 60)) => 16,
        Err(Failure::Transport(-1)) => 32,
        Err(Failure::Transport(_)) => 64,
        Err(Failure::Cancelled) => 0,
    }
}

fn health_error(flags: u8) -> String {
    let reasons = [
        "响应异常",
        "解析失败",
        "连接失败",
        "超时",
        "TLS 握手或证书异常",
        "无法执行检测",
        "传输失败",
    ];
    let mut found = Vec::new();
    for (i, name) in reasons.into_iter().enumerate() {
        if flags & (1 << i) != 0 {
            found.push(name);
        }
    }
    if found.is_empty() {
        return "HTTPS 检测超时".into();
    }
    format!("HTTPS 检测：{}", found.join("、"))
}

#[cfg(test)]
pub fn ready_until(port: u16, stop: &AtomicBool, deadline: Instant) -> Result<(), String> {
    check_origins(&TARGETS, stop, deadline, |url, mode, cancel| {
        query(url, port, cancel, mode, deadline)
    })
}

// The bundled CN list includes www.gstatic.com and www.apple.com. A reply
// from either through a split route cannot verify the proxy half of it.
// The network owner accepts only a fixed set of targets, never arbitrary URLs.
const ORIGINS: [&str; 6] = [
    TARGETS[2],
    TARGETS[1],
    crate::model::SITES[3].1,
    crate::model::SITES[8].1,
    crate::model::SITES[5].1,
    TARGETS[0],
];
#[derive(Clone, Copy, serde::Serialize, serde::Deserialize)]
pub(crate) struct RouteChecks([crate::routing::Path; ORIGINS.len()]);

/// A split route can have a working proxy and an unavailable direct group.
/// Keep startup strict for both, but do not tear down a working proxy for a
/// failure confined to the direct group.
#[derive(Debug)]
pub(crate) struct RouteFailure {
    pub reason: String,
    pub primary_failed: bool,
}

impl From<&str> for RouteFailure {
    fn from(reason: &str) -> Self {
        Self {
            reason: reason.to_owned(),
            primary_failed: true,
        }
    }
}

impl RouteChecks {
    pub(crate) fn for_profile(p: &crate::model::Profile) -> Self {
        use crate::routing::Path::{Direct, Proxy};
        let (china, overrides) = p.routing();
        Self(std::array::from_fn(|i| {
            let url = ORIGINS[i];
            let host = url
                .strip_prefix("https://")
                .unwrap()
                .split('/')
                .next()
                .unwrap();
            let usual = if i < 3 { Proxy } else { Direct };
            match p.route {
                2 => Direct,
                1 => Proxy,
                _ => overrides
                    .get(host)
                    .copied()
                    .unwrap_or(if china { usual } else { Proxy }),
            }
        }))
    }

    fn groups(self) -> [Vec<&'static str>; 2] {
        use crate::routing::Path::{Direct, Proxy};
        // Prefer origins ordinarily available on this path. Explicit
        // per-domain choices are authoritative even when every target moved.
        let group = |path| {
            let offset = if path == Direct { 3 } else { 0 };
            (0..ORIGINS.len())
                .map(|i| (i + offset) % ORIGINS.len())
                .filter(|&i| self.0[i] == path)
                .map(|i| ORIGINS[i])
                .take(3)
                .collect::<Vec<_>>()
        };
        [group(Proxy), group(Direct)]
    }

    pub(crate) fn dns_hosts(self) -> [Vec<&'static str>; 2] {
        self.groups().map(|set| {
            set.into_iter()
                .filter_map(|url| url.strip_prefix("https://")?.split('/').next())
                .collect()
        })
    }

    fn run(
        self,
        stop: &AtomicBool,
        deadline: Instant,
        send: impl Fn(&str, Mode, &AtomicBool) -> Result<Reply, Failure> + Sync,
    ) -> Result<(), RouteFailure> {
        let [proxy, direct] = self.groups();
        let check = |targets: &[&str]| check_origins(targets, stop, deadline, &send);
        let primary = |reason| RouteFailure {
            reason,
            primary_failed: true,
        };
        match (proxy.is_empty(), direct.is_empty()) {
            (false, false) => std::thread::scope(|scope| {
                let task = scope.spawn(|| check(&direct));
                let proxied = check(&proxy);
                let local = task.join().unwrap_or_else(|_| Err("检测任务中断".into()));
                proxied.map_err(primary)?;
                local.map_err(|reason| RouteFailure {
                    reason,
                    primary_failed: false,
                })
            }),
            (false, true) => check(&proxy).map_err(primary),
            (true, false) => check(&direct).map_err(primary),
            (true, true) => Err("没有匹配当前规则的检测目标".into()),
        }
    }

    pub(crate) fn http(
        self,
        port: u16,
        stop: &AtomicBool,
        deadline: Instant,
    ) -> Result<(), String> {
        self.observe_http(port, stop, deadline)
            .map_err(|e| e.reason)
    }

    pub(crate) fn observe_http(
        self,
        port: u16,
        stop: &AtomicBool,
        deadline: Instant,
    ) -> Result<(), RouteFailure> {
        if port == 0 {
            return Err("本地 HTTP 入口未启动".into());
        }
        self.run(stop, deadline, |url, mode, cancel| {
            query(url, port, cancel, mode, deadline)
        })
    }

    // Only called after the bridge owns the Windows route.
    pub(crate) fn tunnel(self, stop: &AtomicBool, deadline: Instant) -> Result<(), String> {
        self.run(stop, deadline, |url, mode, cancel| {
            query(url, 0, cancel, mode, deadline)
        })
        .map_err(|e| e.reason)
    }
}

fn check_origins(
    targets: &[&str],
    stop: &AtomicBool,
    deadline: Instant,
    send: impl Fn(&str, Mode, &AtomicBool) -> Result<Reply, Failure> + Sync,
) -> Result<(), String> {
    let errors = std::sync::atomic::AtomicU8::new(0);
    let remaining = deadline.saturating_duration_since(Instant::now());
    let stagger = (remaining / 4).min(Duration::from_millis(450));
    let third = (remaining / 2).min(Duration::from_millis(1400));
    race_targets(stop, deadline, stagger, third, targets, |url, cancel| {
        let strict = url.ends_with("/generate_204");
        let mode = if strict { Mode::Ready } else { Mode::ReadyHead };
        let result = send(url, mode, cancel);
        if let Ok(s) = &result
            && (s.code == 204 || (!strict && (200..400).contains(&s.code)))
        {
            return Some(s.ms);
        }
        errors.fetch_or(failure_class(&result), Ordering::Relaxed);
        None
    })
    .map(|_| ())
    .ok_or_else(|| {
        if stop.load(Ordering::Acquire) {
            "已取消".into()
        } else {
            health_error(errors.load(Ordering::Relaxed))
        }
    })
}

// Each active node owns one primary transfer. A second transfer borrows
// one of two shared slots until either finishes. A failed primary leaves
// its slot available even when both shared slots are in use elsewhere.
static EXTRA_TRANSFERS: crate::runtime::Slots = crate::runtime::Slots::new(2);
#[derive(Default)]
struct SeriesActivity {
    active: usize,
    extra: Option<crate::runtime::Permit<'static>>,
    last_sample: Option<Instant>,
    done: bool,
}
impl SeriesActivity {
    fn begin(&mut self, now: Instant) -> bool {
        if self.done || self.active >= 2 {
            return false;
        }
        if self.active == 1 {
            if self
                .last_sample
                .is_some_and(|at| now.saturating_duration_since(at) < Duration::from_millis(1500))
            {
                return false;
            }
            let Some(permit) = EXTRA_TRANSFERS.try_take() else {
                return false;
            };
            self.extra = Some(permit);
        }
        self.active += 1;
        true
    }
    fn finish(&mut self, valid: bool) {
        self.done |= valid;
        self.active -= 1;
        self.extra = None;
        if self.active == 0 {
            self.last_sample = None;
        }
    }
}

fn timed_series(
    stop: &AtomicBool,
    deadline: Instant,
    stagger: Duration,
    attempt: impl Fn(&str, &AtomicBool, Instant, &mut dyn FnMut()) -> Option<i32> + Sync,
) -> Option<i32> {
    let activity = std::sync::Mutex::new(SeriesActivity::default());
    first_valid(stop, deadline, stagger, |url, cancel| {
        let end = deadline.checked_sub(Duration::from_millis(80))?;
        loop {
            if stop.load(Ordering::Acquire)
                || cancel.load(Ordering::Acquire)
                || Instant::now() >= end
            {
                return None;
            }
            {
                let mut state = activity.lock().unwrap();
                if state.done {
                    return None;
                }
                if state.begin(Instant::now()) {
                    break;
                }
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        let result = attempt(url, cancel, end, &mut || {
            activity.lock().unwrap().last_sample = Some(Instant::now());
        });
        activity.lock().unwrap().finish(result.is_some());
        result
    })
}

pub fn latency_until(port: u16, stop: &AtomicBool, until: Instant) -> Result<i32, String> {
    let now = Instant::now();
    let deadline = (now + Duration::from_secs(9)).min(until);
    let stagger = (deadline.saturating_duration_since(now) / 3).min(Duration::from_millis(1500));
    let value = timed_series(stop, deadline, stagger, |url, cancel, end, progress| {
        // The normal path issues just the required requests. Independent
        // providers keep the Windows TLS transport for compatibility.
        let result = if url == TARGETS[0] {
            local_series(url, port, cancel, end, progress)
        } else {
            sample_series(url, port, cancel, end, progress)
        };
        #[cfg(test)]
        if std::env::var_os("RAIN_TRACE_DELAY").is_some() {
            let site = TARGETS.iter().position(|s| *s == url).unwrap();
            println!(
                "series site={site} elapsed_ms={} result={result:?}",
                now.elapsed().as_millis()
            );
        }
        result.ok().map(|(_, ms)| ms)
    });
    value.ok_or_else(|| {
        if stop.load(Ordering::Acquire) {
            "已取消"
        } else {
            "未取得有效的复用连接 204 响应"
        }
        .into()
    })
}
const RESTRICTED: i32 = -2;
const UNEXPECTED: i32 = -3;
const UNREACHABLE: i32 = -4;
fn classify(s: &Reply, requires_204: bool) -> i32 {
    match s.code {
        401 | 403 | 429 => RESTRICTED,
        204 => s.ms,
        200..=399 if !requires_204 => s.ms,
        _ => UNEXPECTED,
    }
}
pub fn service_label(ms: i32) -> String {
    match ms {
        RESTRICTED => "站点限制".into(),
        UNEXPECTED => "响应异常".into(),
        UNREACHABLE => "失败".into(),
        _ => crate::glass::delay(ms),
    }
}
const SERVICE_BUDGET: Duration = Duration::from_secs(10);
const SERVICE_FALLBACK: Duration = Duration::from_millis(1200);

fn needs_get(code: u16, strict: bool) -> bool {
    matches!(code, 400 | 403 | 404 | 405 | 408 | 501..=504) || (strict && code != 204 && code < 400)
}

// A slow HEAD must not consume the fallback's entire TLS budget. Keep the
// original request alive until either path gets a usable origin response.
// Both attempts use the same endpoint and policy. Never race two routes.
fn service_attempts(
    stop: &AtomicBool,
    strict: bool,
    fallback_after: Duration,
    head: impl FnOnce(&AtomicBool) -> Result<Reply, Failure> + Send,
    get: impl FnOnce(&AtomicBool, Instant) -> Result<Reply, Failure> + Send,
) -> i32 {
    let start = Instant::now();
    let deadline = start + SERVICE_BUDGET;
    let cancel = AtomicBool::new(false);
    let (tx, rx) = std::sync::mpsc::channel();
    std::thread::scope(|scope| {
        let head_tx = tx.clone();
        let abort = &cancel;
        scope.spawn(move || {
            let _ = head_tx.send((true, head(abort)));
        });
        let mut fallback = Some((tx, get));
        let mut first: Option<Result<Reply, Failure>> = None;
        let mut second: Option<Result<Reply, Failure>> = None;
        let result = loop {
            if stop.load(Ordering::Acquire) {
                break UNREACHABLE;
            }
            if (first.is_some() || start.elapsed() >= fallback_after)
                && let Some((tx, get)) = fallback.take()
            {
                scope.spawn(move || {
                    let _ = tx.send((false, get(abort, deadline)));
                });
            }
            let remaining = deadline.saturating_duration_since(Instant::now());
            if remaining.is_zero() || (first.is_some() && second.is_some()) {
                // A retry failure must not turn a real 403 into a timeout.
                if let Some(reply) = second
                    .as_ref()
                    .and_then(|r| r.as_ref().ok())
                    .or_else(|| first.as_ref().and_then(|r| r.as_ref().ok()))
                {
                    break classify(reply, strict);
                }
                // A failed connection or invalid response is not erased
                // just because the other transport ran out of time.
                let failed = [&first, &second].into_iter().any(
                    |reply| matches!(reply, Some(Err(e)) if !matches!(e,Failure::Transport(28))),
                );
                break if failed { UNREACHABLE } else { -1 };
            }
            if let Ok((is_head, reply)) = rx.recv_timeout(remaining.min(Duration::from_millis(20)))
            {
                if let Ok(r) = &reply
                    && ((!is_head && classify(r, strict) > 0)
                        || (is_head && !needs_get(r.code, strict)))
                {
                    break classify(r, strict);
                }
                if is_head {
                    first = Some(reply);
                } else {
                    second = Some(reply);
                }
            }
        };
        cancel.store(true, Ordering::Release);
        result
    })
}

// HEAD and the compatibility request use different transports. Both stay
// pinned to the active kernel and use its normal routing rules.
pub(crate) struct ServiceProbe {
    path: ServicePath,
    client: Option<LocalClient>,
}

struct LocalClient {
    rt: tokio::runtime::Runtime,
    client: reqwest::Client,
}

impl LocalClient {
    fn build(port: u16, builder: reqwest::ClientBuilder) -> Option<Self> {
        if port == 0 {
            return None;
        }
        let proxy = reqwest::Proxy::all(Mode::ServiceHeaders.proxy(port)).ok()?;
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .ok()?;
        let client = builder
            .no_proxy()
            .proxy(proxy)
            .https_only(true)
            .redirect(reqwest::redirect::Policy::none())
            .user_agent(UA)
            .timeout(SERVICE_BUDGET)
            .build()
            .ok()?;
        Some(Self { rt, client })
    }

    fn request(
        &self,
        url: &str,
        head: bool,
        stop: &AtomicBool,
        deadline: Instant,
    ) -> Result<(reqwest::Response, i32), Failure> {
        if stop.load(Ordering::Acquire) {
            return Err(Failure::Cancelled);
        }
        let start = Instant::now();
        let request = if head {
            self.client.head(url)
        } else {
            self.client.get(url)
        }
        .header("Cache-Control", "no-cache, no-store");
        self.rt.block_on(async {
            let mut response = std::pin::pin!(request.send());
            while !stop.load(Ordering::Acquire) {
                let remaining = deadline.saturating_duration_since(Instant::now());
                if remaining.is_zero() {
                    return Err(Failure::Transport(28));
                }
                if let Ok(result) = tokio::time::timeout(
                    remaining.min(Duration::from_millis(20)),
                    response.as_mut(),
                )
                .await
                {
                    let reply = result.map_err(|e| {
                        if e.is_timeout() {
                            Failure::Transport(28)
                        } else if e.is_connect() {
                            Failure::Transport(7)
                        } else {
                            Failure::Invalid
                        }
                    })?;
                    let ms = ((start.elapsed().as_micros() + 500) / 1000).max(1) as i32;
                    return Ok((reply, ms));
                }
            }
            Err(Failure::Cancelled)
        })
    }
}

impl ServiceProbe {
    #[cfg(test)]
    pub fn new(port: u16) -> Self {
        Self::on_path(ServicePath {
            http: port,
            socks: 0,
        })
    }
    pub(crate) fn on_path(path: ServicePath) -> Self {
        Self::with_builder(path, reqwest::Client::builder())
    }
    fn with_builder(path: ServicePath, builder: reqwest::ClientBuilder) -> Self {
        Self {
            path,
            client: LocalClient::build(path.http, builder),
        }
    }
    fn head(&self, url: &str, stop: &AtomicBool) -> Result<Reply, Failure> {
        let client = self.client.as_ref().ok_or(Failure::Invalid)?;
        let (reply, ms) = client.request(url, true, stop, Instant::now() + SERVICE_BUDGET)?;
        Ok(Reply {
            code: reply.status().as_u16(),
            ms,
            body: Vec::new(),
        })
    }
    pub fn check(&mut self, url: &str, stop: &AtomicBool) -> i32 {
        check_service(
            self.path,
            url,
            stop,
            SERVICE_FALLBACK,
            |cancel| self.head(url, cancel),
            |port, mode, cancel, until| query(url, port, cancel, mode, until),
        )
    }
}

fn check_service(
    path: ServicePath,
    url: &str,
    stop: &AtomicBool,
    fallback_after: Duration,
    head: impl FnOnce(&AtomicBool) -> Result<Reply, Failure> + Send,
    get: impl FnOnce(u16, Mode, &AtomicBool, Instant) -> Result<Reply, Failure> + Send,
) -> i32 {
    if path.http == 0 || stop.load(Ordering::Acquire) {
        return UNREACHABLE;
    }
    let (port, mode) = path.fallback();
    service_attempts(
        stop,
        url.ends_with("/generate_204"),
        fallback_after,
        head,
        move |cancel, until| get(port, mode, cancel, until),
    )
}
#[cfg(test)]
pub fn service(url: &str, port: u16, stop: &AtomicBool) -> i32 {
    ServiceProbe::new(port).check(url, stop)
}

pub(crate) fn public(ip: IpAddr) -> bool {
    match ip {
        IpAddr::V4(a) => {
            let [first, second, third, _] = a.octets();
            !a.is_private()
                && !a.is_loopback()
                && !a.is_link_local()
                && !a.is_documentation()
                && first != 0
                && first < 224
                && !matches!(
                    (first, second, third),
                    (100, 64..=127, _) | (192, 0, 0) | (198, 18..=19, _)
                )
        }
        IpAddr::V6(a) => {
            let [head, next, ..] = a.segments();
            (0x2000..=0x3fff).contains(&head)
                && !(head == 0x2001 && next == 0xdb8)
                && !(head == 0x3fff && next < 0x1000)
        }
    }
}

#[derive(Debug, PartialEq)]
struct Location {
    ip: IpAddr,
    region: Option<String>,
}
fn parse_exit(bytes: &[u8]) -> Option<Location> {
    let text = std::str::from_utf8(bytes).ok()?.trim();
    let value: serde_json::Value;
    let (ip, region) = if text.starts_with('{') {
        value = serde_json::from_str(text).ok()?;
        (value["ip"].as_str()?, value["country"].as_str())
    } else {
        let mut ip = None;
        let mut region = None;
        for line in text.lines() {
            if let Some(v) = line.strip_prefix("ip=") {
                if ip.replace(v).is_some() {
                    return None;
                }
            }
            if let Some(v) = line.strip_prefix("loc=") {
                if region.replace(v).is_some() {
                    return None;
                }
            }
        }
        (ip?, region)
    };
    let ip = ip.parse().ok()?;
    if !public(ip) {
        return None;
    }
    let region = region
        .and_then(crate::regions::lookup)
        .map(|(code, _)| code.to_ascii_uppercase());
    Some(Location { ip, region })
}

fn reconcile(first: Location, second: Option<Location>) -> (String, String) {
    let region = match second {
        Some(s) if s.ip != first.ip => None,
        Some(s) if matches!((&first.region,&s.region),(Some(a),Some(b)) if a!=b) => None,
        Some(s) => first.region.or(s.region),
        None => first.region,
    };
    (first.ip.to_string(), region.unwrap_or_else(|| "—".into()))
}
const TRACE: &str = "https://cp.cloudflare.com/cdn-cgi/trace";
const TRACE_ALT: &str = "https://www.cloudflare.com/cdn-cgi/trace";
const IP_ONLY: &str = "https://api64.ipify.org?format=json";

// Retry a stalled handshake through a fresh connection to the same node
// before discarding a working engine. A slow primary can still win.
fn observed_address(port: u16, stop: &AtomicBool, end: Instant) -> Option<Location> {
    address_candidates(stop, end, Duration::from_millis(1600), |url, cancel| {
        #[cfg(test)]
        let started = Instant::now();
        let response = query(url, port, cancel, Mode::Exit, end);
        #[cfg(test)]
        if std::env::var_os("RAIN_TRACE_EXITS").is_some() {
            let provider = if url == TRACE {
                "trace"
            } else if url == TRACE_ALT {
                "alt"
            } else {
                "ip"
            };
            println!(
                "exit_provider={provider} elapsed_ms={} status={:?}",
                started.elapsed().as_millis(),
                response.as_ref().map(|r| r.code)
            );
        }
        response.ok().and_then(|b| parse_exit(&b.body))
    })
}
fn address_candidates(
    stop: &AtomicBool,
    end: Instant,
    stagger: Duration,
    probe: impl Fn(&str, &AtomicBool) -> Option<Location> + Sync,
) -> Option<Location> {
    if stop.load(Ordering::Acquire) || Instant::now() >= end {
        return None;
    }
    let (tx, rx) = std::sync::mpsc::channel();
    let cancel = AtomicBool::new(false);
    let lookup = |url: &'static str| {
        let _ = tx.send(probe(url, &cancel));
    };
    std::thread::scope(|scope| {
        let candidates = [TRACE, TRACE_ALT, IP_ONLY];
        let start = Instant::now();
        let mut launched = 0;
        let mut received = 0;
        let mut found = None;
        while !stop.load(Ordering::Acquire) && Instant::now() < end && received < candidates.len() {
            if launched < candidates.len()
                && (received == launched || start.elapsed() >= stagger * launched as u32)
            {
                let url = candidates[launched];
                launched += 1;
                let lookup = &lookup;
                scope.spawn(move || lookup(url));
            }
            if let Ok(value) = rx.recv_timeout(Duration::from_millis(25)) {
                received += 1;
                if let Some(loc) = value {
                    if loc.region.is_some() {
                        found = Some(loc);
                        break;
                    }
                    found.get_or_insert(loc);
                }
            }
        }
        cancel.store(true, Ordering::Release);
        found
    })
}

pub fn exit_probe(port: u16, stop: &AtomicBool) -> Result<(String, String), String> {
    exit_until(port, stop, Instant::now() + Duration::from_secs(11))
}
pub(crate) fn exit_until(
    port: u16,
    stop: &AtomicBool,
    until: Instant,
) -> Result<(String, String), String> {
    if stop.load(Ordering::Acquire) || port == 0 || Instant::now() >= until {
        return Err("未取得有效出口 IP".into());
    }
    let now = Instant::now();
    let first = observed_address(port, stop, until.min(now + Duration::from_secs(7)))
        .ok_or("未取得有效出口 IP")?;
    if stop.load(Ordering::Acquire) {
        return Err("已取消".into());
    }
    // Check this exact address, never the region of a second egress.
    let second = query(
        &format!("https://api.country.is/{}", first.ip),
        port,
        stop,
        Mode::Exit,
        until
            .min(now + Duration::from_secs(11))
            .min(Instant::now() + Duration::from_secs(5)),
    )
    .ok()
    .and_then(|b| parse_exit(&b.body));
    if stop.load(Ordering::Acquire) {
        return Err("已取消".into());
    }
    Ok(reconcile(first, second))
}

#[cfg(test)]
#[path = "probes_live.rs"]
mod live;
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn independent_source_is_limited_to_loopback_diagnostic_fallbacks() {
        for (port, mode) in [
            (0, Mode::Ready),
            (0, Mode::ReadyHead),
            (10809, Mode::Ready),
            (10809, Mode::ReadyHead),
            (10809, Mode::Exit),
            (10809, Mode::ServiceHeaders),
            (10808, Mode::ServiceSocks),
        ] {
            let command = probe_command(port, mode);
            let args: Vec<_> = command.get_args().map(|s| s.to_string_lossy()).collect();
            let source = args.windows(2).find(|a| a[0] == "--local-port");
            if mode.headers() {
                let source = source.unwrap()[1].parse::<u16>().unwrap();
                assert!(source >= 49152 && source != port);
                assert!(
                    args.windows(2)
                        .any(|a| a[0] == "--proxy" && a[1] == mode.proxy(port))
                );
            } else {
                assert!(source.is_none());
            }
        }
    }
    #[test]
    fn a_direct_reply_cannot_hide_proxy_loss_or_the_reverse() {
        use crate::{model::Profile, routing::Path};
        use std::sync::Mutex;
        let stop = AtomicBool::new(false);
        for (route, china, direct, proxy, want) in [
            (0, true, true, false, false),
            (0, true, false, true, false),
            (0, true, false, false, false),
            (0, true, true, true, true),
            (0, false, false, true, true),
            (1, true, false, true, true),
            (1, true, true, false, false),
            (2, true, true, false, true),
            (2, true, false, true, false),
        ] {
            let plan = RouteChecks::for_profile(&Profile {
                route,
                bypass_china: china,
                ..Default::default()
            });
            let wire = serde_json::to_vec(&plan).unwrap();
            let plan: RouteChecks = serde_json::from_slice(&wire).unwrap();
            let observed = Mutex::new(vec![]);
            let result = plan.run(
                &stop,
                Instant::now() + Duration::from_secs(1),
                |url, mode, _| {
                    let i = ORIGINS.iter().position(|&item| item == url).unwrap();
                    let is_direct = plan.0[i] == Path::Direct;
                    assert_eq!(is_direct, i >= 3);
                    assert_eq!(mode == Mode::Ready, url.ends_with("/generate_204"));
                    observed.lock().unwrap().push(i);
                    if if is_direct { direct } else { proxy } {
                        Ok(Reply {
                            code: if mode == Mode::Ready { 204 } else { 200 },
                            ms: 1,
                            body: vec![],
                        })
                    } else {
                        Err(Failure::Transport(28))
                    }
                },
            );
            let seen = observed.into_inner().unwrap();
            println!(
                "route={route} bypass={china} direct={direct} proxy={proxy} attempts={seen:?} accepted={}",
                result.is_ok()
            );
            assert_eq!(result.is_ok(), want);
            if let Err(e) = result {
                assert_eq!(e.primary_failed, if route == 2 { !direct } else { !proxy });
            }
            assert_eq!(seen.iter().any(|&i| i < 3), route != 2);
            assert_eq!(
                seen.iter().any(|&i| i >= 3),
                route == 2 || (route == 0 && china)
            );
            if direct && proxy {
                assert_eq!(seen.len(), 2);
            }
        }
    }

    #[test]
    fn application_checks_obey_live_rules_and_reject_zero_or_late_success() {
        use crate::{model::Profile, routing::Path};
        let stop = AtomicBool::new(false);
        let mut p = Profile::default();
        let original = RouteChecks::for_profile(&p);
        assert_eq!(
            original.0,
            [
                Path::Proxy,
                Path::Proxy,
                Path::Proxy,
                Path::Direct,
                Path::Direct,
                Path::Direct
            ]
        );
        p.route_overrides
            .insert("www.google.com".into(), Path::Direct);
        p.route_overrides
            .insert("www.gstatic.com".into(), Path::Proxy);
        let custom = RouteChecks::for_profile(&p);
        assert_eq!(custom.0[1], Path::Direct);
        assert_eq!(custom.0[5], Path::Proxy);
        p.active_rules = Some((true, Default::default()));
        assert_eq!(RouteChecks::for_profile(&p).0, original.0);
        let deadline = || Instant::now() + Duration::from_secs(2);
        assert!(original.http(0, &stop, deadline()).is_err());
        assert!(
            original
                .run(&stop, Instant::now(), |_, _, _| panic!())
                .is_err()
        );
        assert!(
            original
                .run(&stop, deadline(), |_, mode, _| {
                    Ok(Reply {
                        code: if mode == Mode::Ready { 200 } else { 407 },
                        ms: 1,
                        body: vec![],
                    })
                })
                .is_err()
        );
        let one = check_origins(
            &[TARGETS[2]],
            &stop,
            Instant::now() + Duration::from_millis(30),
            |_, _, _| {
                std::thread::sleep(Duration::from_millis(55));
                Ok(Reply {
                    code: 204,
                    ms: 55,
                    body: vec![],
                })
            },
        );
        assert!(one.is_err());
        stop.store(true, Ordering::Release);
        assert_eq!(
            original
                .run(&stop, deadline(), |_, _, _| panic!())
                .unwrap_err()
                .reason,
            "已取消"
        );
    }

    #[test]
    fn one_stalled_origin_does_not_block_either_side_of_split_routing() {
        let stop = AtomicBool::new(false);
        let plan = RouteChecks::for_profile(&Default::default());
        let count = std::sync::atomic::AtomicUsize::new(0);
        plan.run(
            &stop,
            Instant::now() + Duration::from_secs(2),
            |url, mode, cancel| {
                let n = ORIGINS.iter().position(|&item| item == url).unwrap();
                count.fetch_add(1, Ordering::Relaxed);
                if n == 0 || n == 3 {
                    while !cancel.load(Ordering::Acquire) {
                        std::thread::sleep(Duration::from_millis(5));
                    }
                    Err(Failure::Cancelled)
                } else {
                    Ok(Reply {
                        code: if mode == Mode::Ready { 204 } else { 200 },
                        ms: 10,
                        body: vec![],
                    })
                }
            },
        )
        .unwrap();
        assert_eq!(count.load(Ordering::Relaxed), 4);
    }

    #[test]
    fn exits_retry_within_the_same_tunnel_and_cancel_losers() {
        use std::sync::atomic::AtomicUsize;
        let stop = AtomicBool::new(false);
        let mask = AtomicUsize::new(0);
        let deadline = || Instant::now() + Duration::from_secs(2);
        let d = Duration::from_millis(30);
        let result = address_candidates(&stop, deadline(), d, |url, cancel| match url {
            TRACE => {
                mask.fetch_or(1, Ordering::Relaxed);
                let end = deadline();
                while !cancel.load(Ordering::Acquire) && Instant::now() < end {
                    std::thread::sleep(Duration::from_millis(3));
                }
                assert!(cancel.load(Ordering::Acquire));
                None
            }
            TRACE_ALT => {
                mask.fetch_or(2, Ordering::Relaxed);
                parse_exit(b"ip=1.1.1.1\nloc=NZ")
            }
            _ => None,
        })
        .unwrap();
        assert_eq!(result.region.as_deref(), Some("NZ"));
        assert_eq!(mask.load(Ordering::Relaxed), 3);
        let ip = address_candidates(&stop, deadline(), d, |url, _| {
            (url == IP_ONLY).then(|| parse_exit(br#"{"ip":"1.1.1.1"}"#).unwrap())
        })
        .unwrap();
        assert!(ip.region.is_none());
        assert!(address_candidates(&stop, deadline(), d, |_, _| None).is_none());
        stop.store(true, Ordering::Release);
        assert!(address_candidates(&stop, deadline(), d, |_, _| panic!("cancelled")).is_none());
    }
    #[test]
    fn progressing_series_suppresses_duplicates_and_a_stall_releases_the_slot() {
        let mut state = SeriesActivity::default();
        let now = Instant::now();
        assert!(state.begin(now));
        state.last_sample = Some(now);
        assert!(!state.begin(now + Duration::from_millis(1499)));
        assert!(state.begin(now + Duration::from_millis(1500)));
        assert!(!state.begin(now + Duration::from_secs(3)));
        state.finish(false);
        assert!(state.extra.is_none());
        state.finish(true);
        assert!(!state.begin(now + Duration::from_secs(4)));
        assert_eq!(state.active, 0);
    }

    #[test]
    fn backup_limit_reserves_one_attempt_per_node_when_all_slots_are_busy() {
        let now = Instant::now();
        let mut nodes: [SeriesActivity; 4] = std::array::from_fn(|_| SeriesActivity::default());
        for state in &mut nodes {
            assert!(state.begin(now));
        }
        assert!(nodes[0].begin(now));
        assert!(!nodes[0].begin(now));
        assert!(nodes[1].begin(now));
        assert!(!nodes[2].begin(now));
        assert!(!nodes[3].begin(now));
        assert_eq!(nodes.iter().map(|n| n.active).sum::<usize>(), 6);
        nodes[3].finish(false);
        assert!(nodes[3].begin(now));
        nodes[0].finish(false);
        assert!(nodes[2].begin(now));
        for node in &mut nodes {
            while node.active > 0 {
                node.finish(false);
            }
            assert!(node.extra.is_none());
        }
    }

    #[test]
    fn timed_series_avoids_waste_uses_independent_backup_and_honors_cancellation() {
        use std::sync::atomic::AtomicUsize;
        let stop = AtomicBool::new(false);
        let hits = AtomicUsize::new(0);
        let delay = Duration::from_millis(40);
        let until = || Instant::now() + Duration::from_secs(2);
        assert_eq!(
            timed_series(&stop, until(), delay, |url, _, _, progress| {
                assert_eq!(url, TARGETS[0]);
                hits.fetch_add(1, Ordering::Relaxed);
                progress();
                std::thread::sleep(Duration::from_millis(130));
                Some(108)
            }),
            Some(108)
        );
        assert_eq!(hits.swap(0, Ordering::AcqRel), 1);
        assert_eq!(
            timed_series(&stop, until(), delay, |url, cancel, end, _| {
                hits.fetch_add(1, Ordering::Relaxed);
                if url == TARGETS[2] {
                    return Some(417);
                }
                while !cancel.load(Ordering::Acquire) && Instant::now() < end {
                    std::thread::sleep(Duration::from_millis(2));
                }
                None
            }),
            Some(417)
        );
        assert_eq!(hits.swap(0, Ordering::AcqRel), 2);
        assert_eq!(
            timed_series(&stop, until(), delay, |_, _, _, _| {
                hits.fetch_add(1, Ordering::Relaxed);
                None
            }),
            None
        );
        assert_eq!(hits.swap(0, Ordering::AcqRel), 3);
        assert_eq!(
            timed_series(&stop, until(), delay, |_, _, _, _| {
                stop.store(true, Ordering::Release);
                Some(118)
            }),
            None
        );
        assert_eq!(
            timed_series(&stop, until(), delay, |_, _, _, _| panic!("cancelled")),
            None
        );
        stop.store(false, Ordering::Release);
        assert_eq!(
            timed_series(&stop, Instant::now(), delay, |_, _, _, _| panic!("expired")),
            None
        );
    }

    #[test]
    fn slow_handshake_fallback_cancel_and_valid_before_deadline() {
        use std::sync::atomic::AtomicUsize;
        let stop = AtomicBool::new(false);
        let hits = AtomicUsize::new(0);
        let delay = Duration::from_millis(45);
        let limit = || Instant::now() + Duration::from_secs(3);
        // A slow primary must remain eligible, even if the backup fails.
        let deadline = limit();
        assert_eq!(
            first_valid(&stop, deadline, delay, |url, cancel| {
                hits.fetch_add(1, Ordering::Relaxed);
                if url == TARGETS[2] {
                    return None;
                }
                while hits.load(Ordering::Relaxed) < 2
                    && Instant::now() < deadline
                    && !cancel.load(Ordering::Acquire)
                {
                    std::thread::sleep(Duration::from_millis(3));
                }
                Some(321)
            }),
            Some(321)
        );
        assert_eq!(hits.swap(0, Ordering::Relaxed), 2);
        let first = first_valid(&stop, limit(), delay, |_, _| {
            hits.fetch_add(1, Ordering::Relaxed);
            Some(1230)
        });
        assert_eq!(first, Some(1230));
        assert_eq!(hits.load(Ordering::Relaxed), 1);
        assert_eq!(
            first_valid(&stop, limit(), delay, |_, _| {
                stop.store(true, Ordering::Release);
                Some(68)
            }),
            None
        );
        assert_eq!(
            first_valid(&stop, limit(), delay, |_, _| panic!(
                "cancelled before launch"
            )),
            None
        );
    }
    #[test]
    fn latency_prefers_an_independent_site_after_a_stall() {
        use std::sync::atomic::AtomicUsize;
        let stop = AtomicBool::new(false);
        let pending = AtomicUsize::new(0);
        let until = Instant::now() + Duration::from_millis(800);
        let value = first_valid(&stop, until, Duration::from_millis(30), |url, cancel| {
            if url == TARGETS[2] {
                return Some(407);
            }
            pending.fetch_add(1, Ordering::SeqCst);
            while !cancel.load(Ordering::Acquire) && Instant::now() < until {
                std::thread::sleep(Duration::from_millis(5));
            }
            pending.fetch_sub(1, Ordering::SeqCst);
            None
        });
        assert_eq!(value, Some(407));
        assert_eq!(pending.load(Ordering::SeqCst), 0);
    }
    #[test]
    fn warmed_median_rejects_spikes_but_keeps_slow_responses() {
        for (warm, expected, count) in [
            (&[1259, 1159, 311, 290, 290][..], Some(311), 5),
            (&[10, 20, 381, 382, 383], Some(381), 5),
            (&[1220, 1250, 1280, 7, 9], Some(1250), 3),
            (&[430, 416, 404, 515, 319], Some(416), 3),
            (&[430, 900, 410, 99], Some(430), 4),
            (&[430, 410], None, 2),
        ] {
            let mut series = WarmSeries::default();
            series.push(sample("204 4.344 1 200").unwrap()).unwrap();
            for &value in warm {
                if series
                    .push(Sample {
                        ms: value,
                        code: 204,
                        connections: 0,
                        tunnel: 0,
                    })
                    .unwrap()
                {
                    break;
                }
            }
            assert_eq!(series.count, count);
            assert_eq!(series.result(), expected.map(|ms| (4344, ms)));
        }
    }
    #[test]
    fn reject_redirect_reconnect_proxy_error_or_failed_transfer() {
        let mut series = WarmSeries::default();
        for bad in ["302 0.05 1 200", "204 0.1 0 000", "204 0.1 1 407"] {
            assert!(series.push(sample(bad).unwrap()).is_err());
        }
        series.push(sample("204 1.2841 1 200").unwrap()).unwrap();
        for bad in [
            "204 0.1 1 200",
            "200 0.1 0 000",
            "302 0.012 0 000",
            "204 0.1 0 407",
        ] {
            assert!(series.push(sample(bad).unwrap()).is_err());
        }
        assert!(series.result().is_none());
        for bad in [
            "rain:28 204 0.12 0 000",
            "rain:0 204 NaN 0 000",
            "rain:0 204 0 0 000",
            "rain:0 204 -1 0 000",
            "rain:0 204 0.1",
            "",
            "204 0.1 0 000",
        ] {
            assert!(transfer_sample(bad).is_none());
        }
        assert_eq!(transfer_sample("rain:0 204 0.1534 0 000").unwrap().ms, 153);
    }
    #[test]
    fn a_full_batch_recovers_on_the_same_route_and_real_timeouts_stay_timeouts() {
        use crate::{
            model::SITES,
            runtime::{Event, run_services},
        };
        use std::sync::{Mutex, atomic::AtomicUsize};
        let path = ServicePath {
            http: 12080,
            socks: 12081,
        };
        let stop = AtomicBool::new(false);
        for scenario in ["healthy", "stalled_http", "failed_http", "timeout", "mixed"] {
            let rows = Mutex::new([None; SITES.len()]);
            let heads = AtomicUsize::new(0);
            let gets = AtomicUsize::new(0);
            let active = AtomicUsize::new(0);
            let peak = AtomicUsize::new(0);
            run_services(
                path,
                [true; SITES.len()],
                false,
                &stop,
                |actual| {
                    assert_eq!(actual, path);
                    let (heads, gets, active, peak) = (&heads, &gets, &active, &peak);
                    move |url: &str, stop: &AtomicBool| {
                        let index = SITES.iter().position(|s| s.1 == url).unwrap();
                        let reply = |code| Reply {
                            code,
                            ms: 71 + index as i32,
                            body: vec![],
                        };
                        peak.fetch_max(active.fetch_add(1, Ordering::AcqRel) + 1, Ordering::AcqRel);
                        let result = check_service(
                            actual,
                            url,
                            stop,
                            Duration::from_millis(12),
                            |cancel| {
                                heads.fetch_add(1, Ordering::Relaxed);
                                match scenario {
                                    "healthy" => Ok(reply(if index == 0 { 204 } else { 200 })),
                                    "stalled_http" => {
                                        let start = Instant::now();
                                        while !cancel.load(Ordering::Acquire) {
                                            assert!(start.elapsed() < Duration::from_secs(2));
                                            std::thread::sleep(Duration::from_millis(1));
                                        }
                                        Err(Failure::Cancelled)
                                    }
                                    "failed_http" => Err(Failure::Transport(7)),
                                    "timeout" => Err(Failure::Transport(28)),
                                    _ => match index {
                                        0 => Ok(reply(302)),
                                        1 => Ok(reply(403)),
                                        2 => Err(Failure::Transport(60)),
                                        3 => Err(Failure::Transport(28)),
                                        4 => Err(Failure::Transport(7)),
                                        5 => Ok(reply(405)),
                                        6 => Ok(reply(401)),
                                        7 => Ok(reply(429)),
                                        _ => Ok(reply(200)),
                                    },
                                }
                            },
                            |port, mode, _, _| {
                                gets.fetch_add(1, Ordering::Relaxed);
                                assert_eq!(port, path.socks);
                                assert_eq!(mode.proxy(port), "socks5h://127.0.0.1:12081");
                                match scenario {
                                    "healthy" => panic!("no redundant GET"),
                                    "timeout" => Err(Failure::Transport(28)),
                                    "mixed" if index == 0 => Ok(reply(200)),
                                    "mixed" if index != 5 => Err(Failure::Transport(28)),
                                    _ => Ok(reply(if index == 0 { 204 } else { 206 })),
                                }
                            },
                        );
                        active.fetch_sub(1, Ordering::AcqRel);
                        result
                    }
                },
                |ev| {
                    let Event::Site(i, result, _) = ev else {
                        panic!()
                    };
                    assert!(rows.lock().unwrap()[i].replace(result).is_none());
                },
            );
            let rows = rows.into_inner().unwrap().map(Option::unwrap);
            let normal = std::array::from_fn(|i| 71 + i as i32);
            let (expected, retries) = match scenario {
                "healthy" => (normal, 0),
                "timeout" => ([-1; SITES.len()], SITES.len()),
                "mixed" => (
                    [
                        UNEXPECTED,
                        RESTRICTED,
                        UNREACHABLE,
                        -1,
                        UNREACHABLE,
                        76,
                        RESTRICTED,
                        RESTRICTED,
                        79,
                        80,
                        81,
                        82,
                    ],
                    6,
                ),
                _ => (normal, SITES.len()),
            };
            assert_eq!(rows, expected);
            assert_eq!(heads.load(Ordering::Acquire), SITES.len());
            assert_eq!(gets.load(Ordering::Acquire), retries);
            assert_eq!(active.load(Ordering::Acquire), 0);
            assert!(peak.load(Ordering::Acquire) <= 4);
            println!(
                "batch={scenario} heads={} retries={retries} results={rows:?}",
                SITES.len()
            );
        }
    }

    #[test]
    fn empty_ports_and_cancelled_checks_never_use_the_os_route() {
        use crate::{model::SITES, runtime::run_services};
        let path = ServicePath { http: 0, socks: 0 };
        let stop = AtomicBool::new(false);
        assert_eq!(
            check_service(
                path,
                SITES[0].1,
                &stop,
                SERVICE_FALLBACK,
                |_| panic!(),
                |_, _, _, _| panic!()
            ),
            UNREACHABLE
        );
        let path = ServicePath {
            http: 12080,
            socks: 12081,
        };
        run_services(
            path,
            [true; SITES.len()],
            false,
            &stop,
            |_| {
                |_: &str, stop: &AtomicBool| {
                    stop.store(true, Ordering::Release);
                    100
                }
            },
            |_| panic!("no replies after stop"),
        );
        assert!(stop.load(Ordering::Acquire));
        assert_eq!(
            check_service(
                path,
                SITES[0].1,
                &stop,
                SERVICE_FALLBACK,
                |_| panic!(),
                |_, _, _, _| panic!()
            ),
            UNREACHABLE
        );
        assert_eq!(
            Mode::ServiceHeaders.proxy(path.http),
            "http://127.0.0.1:12080"
        );
    }

    #[test]
    fn origin_headers_finish_without_reading_a_hanging_body() {
        struct Chunks<'a>(std::vec::IntoIter<&'a [u8]>);
        impl Read for Chunks<'_> {
            fn read(&mut self, dst: &mut [u8]) -> std::io::Result<usize> {
                let data = self.0.next().expect("attempted to wait for the body");
                dst[..data.len()].copy_from_slice(data);
                Ok(data.len())
            }
        }
        for proxied in [false, true] {
            let mut chunks: Vec<&[u8]> = vec![];
            if proxied {
                chunks.push(b"HTTP/1.1 200 Connection established\r\n\r\n");
            }
            chunks.extend([
                &b"HTTP/1.1 103 Early Hints\r\n\r\nHTTP/1.1 20"[..],
                &b"6 Partial Content\r\nContent-Length: 1\r\n\r"[..],
                &b"\n"[..],
            ]);
            let bytes = first_origin(Chunks(chunks.into_iter()), proxied).unwrap();
            assert_eq!(split_response(&bytes, proxied), Some((206, &[][..])));
        }
        let raw = b"HTTP/1.1 200 OK\r\n\r\nbody";
        assert_eq!(
            first_origin(&raw[..], false).unwrap(),
            b"HTTP/1.1 200 OK\r\n\r\n"
        );
        let connect = b"HTTP/1.1 200 Connection established\r\n\r\n";
        let headers = first_origin(&connect[..], true).unwrap();
        assert!(split_response(&headers, true).is_none());
    }

    fn reading(ms: i32) -> Reading {
        Reading {
            local: ([127, 0, 0, 1], 40001).into(),
            remote: ([127, 0, 0, 1], 12080).into(),
            code: 204,
            ms,
        }
    }
    #[test]
    fn native_latency_excludes_warmup_and_stops_at_the_median() {
        for (times, expected, count) in [
            ([3000, 95, 110, 107, 1, 1], 107, 4),
            ([500, 450, 460, 440, 1, 1], 450, 4),
            ([1250, 10, 1280, 135, 143, 121], 135, 6),
        ] {
            let mut issued = 0;
            let mut progress = 0;
            let result = reused_series(
                12080,
                &AtomicBool::new(false),
                Instant::now() + Duration::from_secs(1),
                || progress += 1,
                || {
                    issued += 1;
                    Ok(reading(times[issued - 1]))
                },
            );
            assert_eq!(result.unwrap(), (times[0], expected));
            assert_eq!(issued, count);
            assert_eq!(progress, count - 1);
            println!(
                "native warmup={} requests={issued} median={expected}",
                times[0]
            );
        }
    }

    #[test]
    fn native_latency_rejects_reconnect_wrong_listener_redirect_and_cancellation() {
        let stop = AtomicBool::new(false);
        let until = Instant::now() + Duration::from_secs(2);
        for mode in 0..7 {
            let mut issued = 0;
            let got = reused_series(
                12080,
                &stop,
                until,
                || {},
                || {
                    issued += 1;
                    if issued == 1 {
                        return Ok(reading(550));
                    }
                    let mut r = reading(80);
                    match mode {
                        0 => r.local.set_port(40002),
                        1 => r.remote.set_port(12081),
                        2 => r.remote.set_ip([192, 0, 2, 1].into()),
                        3 => r.code = 302,
                        4 => r.code = 200,
                        5 => return Err(Failure::Transport(60)),
                        _ => stop.store(true, Ordering::Release),
                    }
                    Ok(r)
                },
            );
            assert!(got.is_err());
            assert_eq!(issued, 2);
        }
        assert!(matches!(
            reused_series(12080, &stop, until, || {}, || panic!()),
            Err(Failure::Cancelled)
        ));
        stop.store(false, Ordering::Release);
        assert!(reused_series(0, &stop, until, || {}, || panic!()).is_err());
        assert!(matches!(
            reused_series(12080, &stop, Instant::now(), || {}, || panic!()),
            Err(Failure::Transport(28))
        ));
    }

    #[test]
    fn slow_service_keeps_the_first_request_and_cancels_the_loser() {
        let stop = AtomicBool::new(false);
        let wait = |cancel: &AtomicBool| {
            let t = Instant::now();
            while !cancel.load(Ordering::Acquire) {
                assert!(t.elapsed() < Duration::from_secs(2));
                std::thread::sleep(Duration::from_millis(3));
            }
        };
        let reply = |code, ms| Reply {
            code,
            ms,
            body: Vec::new(),
        };
        let short = Duration::from_millis(15);
        let fast = service_attempts(
            &stop,
            true,
            SERVICE_FALLBACK,
            |_| Ok(reply(204, 90)),
            |_, _| panic!("normal HEAD should not generate a second request"),
        );
        assert_eq!(fast, 90);
        let fallback = service_attempts(
            &stop,
            false,
            short,
            |cancel| {
                wait(cancel);
                Err(Failure::Cancelled)
            },
            |_, _| Ok(reply(206, 103)),
        );
        assert_eq!(fallback, 103);
        let (started, ready) = std::sync::mpsc::channel();
        let late = service_attempts(
            &stop,
            false,
            short,
            move |_| {
                ready.recv_timeout(Duration::from_secs(1)).unwrap();
                Ok(reply(200, 6100))
            },
            move |cancel, _| {
                started.send(()).unwrap();
                wait(cancel);
                Err(Failure::Cancelled)
            },
        );
        assert_eq!(late, 6100);
        let blocked = service_attempts(
            &stop,
            false,
            short,
            |_| Ok(reply(403, 25)),
            |_, _| Err(Failure::Transport(28)),
        );
        assert_eq!(blocked, RESTRICTED);
        let timeout = service_attempts(
            &stop,
            false,
            short,
            |_| Err(Failure::Transport(28)),
            |_, _| Err(Failure::Transport(28)),
        );
        assert_eq!(timeout, -1);
        let bad_204 = service_attempts(
            &stop,
            true,
            short,
            |_| Ok(reply(200, 42)),
            |_, _| Ok(reply(302, 113)),
        );
        assert_eq!(bad_204, UNEXPECTED);
    }

    #[test]
    fn service_only_uses_requested_port_and_aborts_without_retry() {
        let stop = AtomicBool::new(false);
        let url = "https://rain-test.invalid/generate_204";
        assert_eq!(service(url, 0, &stop), UNREACHABLE);
        let listener = crate::ingress::test_listener();
        let port = listener.local_addr().unwrap().port();
        std::thread::scope(|scope| {
            let task = scope.spawn(|| service(url, port, &stop));
            let start = Instant::now();
            let stream = loop {
                if let Ok((s, _)) = listener.accept() {
                    break s;
                }
                assert!(start.elapsed() < Duration::from_secs(3));
                std::thread::sleep(Duration::from_millis(5));
            };
            stream.set_nonblocking(false).unwrap();
            stream
                .set_read_timeout(Some(Duration::from_secs(2)))
                .unwrap();
            let mut line = String::new();
            let mut read = BufReader::new(stream);
            read.read_line(&mut line).unwrap();
            assert!(line.starts_with("CONNECT rain-test.invalid:443 "));
            let cancelled = Instant::now();
            stop.store(true, Ordering::Release);
            assert_eq!(task.join().unwrap(), UNREACHABLE);
            assert!(cancelled.elapsed() < Duration::from_millis(600));
            assert!(listener.accept().is_err());
        });
    }
    #[test]
    #[ignore = "Run with tools/probe-loopback.py; temporary test CA and no forwarded connections"]
    fn service_loopback_https() {
        let upstream: u16 = std::env::var("RAIN_SERVICE_TEST_PORT")
            .unwrap()
            .parse()
            .unwrap();
        let pem = std::fs::read(std::env::var_os("RAIN_SERVICE_TEST_CA").unwrap()).unwrap();
        let ca = reqwest::Certificate::from_pem(&pem).unwrap();
        let stop = AtomicBool::new(false);
        let node = crate::parser::parse_share_links(
            &format!("http://127.0.0.1:{upstream}#test"),
            None,
            "loopback",
        )
        .remove(0);
        let p = crate::model::Profile {
            route: 1,
            ..Default::default()
        };
        let mut core = crate::core::prepare(&p, &node, &stop).unwrap();
        assert_eq!(core.name, "sing-box");
        let port = core.probe;
        let sample = |core: &mut crate::core::Core| {
            let batch = core.sampler()();
            core.record(&batch).unwrap()
        };
        assert_eq!(sample(&mut core), [0, 0]);
        let mut probes = ServiceProbe::with_builder(
            ServicePath {
                http: port,
                socks: 0,
            },
            reqwest::Client::builder().add_root_certificate(ca),
        );
        for i in 0..12 {
            let url = format!(
                "https://rain-test.invalid/{i}/{}",
                if i == 0 { "generate_204" } else { "page" }
            );
            assert!(probes.check(&url, &stop) > 0);
            if i + 1 == crate::model::OVERVIEW_SITES || i == 11 {
                let _ = sample(&mut core);
                println!("sites={} core_bytes={:?}", i + 1, core.totals);
                assert!(core.totals.iter().all(|&b| b > 0 && b < 256 * 1024));
            }
        }
        assert_eq!(
            probes.check("https://rain-test.invalid/limited", &stop),
            RESTRICTED
        );
        assert!(
            ServiceProbe::new(port)
                .head("https://rain-test.invalid/page", &stop)
                .is_err()
        );
        std::thread::sleep(Duration::from_millis(200));
        let _ = sample(&mut core);
        std::thread::sleep(Duration::from_millis(1100));
        assert_eq!(sample(&mut core), [0, 0]);
    }
    #[test]
    fn stalled_proxy_is_closed_on_cancel_and_timeout() {
        for cancel in [true, false] {
            let listener = crate::ingress::test_listener();
            let port = listener.local_addr().unwrap().port();
            let stop = AtomicBool::new(false);
            let start = Instant::now();
            let until = start + Duration::from_millis(if cancel { 3500 } else { 1050 });
            std::thread::scope(|scope| {
                let task = scope.spawn(|| measure_series(TARGETS[0], port, &stop, until));
                let stream = loop {
                    if let Ok((s, _)) = listener.accept() {
                        break s;
                    }
                    assert!(Instant::now() < until, "no CONNECT received");
                    std::thread::sleep(Duration::from_millis(5));
                };
                stream.set_nonblocking(false).unwrap();
                stream
                    .set_read_timeout(Some(Duration::from_secs(2)))
                    .unwrap();
                let mut stream = BufReader::new(stream);
                let mut line = String::new();
                assert!(stream.read_line(&mut line).unwrap() > 0 && line.starts_with("CONNECT "));
                if cancel {
                    stop.store(true, Ordering::Release);
                }
                let result = task.join().unwrap();
                if cancel {
                    assert!(matches!(result, Err(Failure::Cancelled)));
                } else {
                    assert!(matches!(result, Err(Failure::Transport(28))));
                }
                let mut rest = Vec::new();
                if let Err(e) = stream.read_to_end(&mut rest) {
                    assert!(matches!(
                        e.kind(),
                        std::io::ErrorKind::ConnectionReset | std::io::ErrorKind::ConnectionAborted
                    ));
                }
                assert!(start.elapsed() < Duration::from_millis(2600));
            });
        }
    }
    #[test]
    fn readiness_reports_one_bounded_reason_and_cancellation_is_quiet() {
        let stalled = crate::ingress::test_listener();
        let port = stalled.local_addr().unwrap().port();
        let stop = AtomicBool::new(false);
        let until = Instant::now() + Duration::from_millis(1200);
        let failure = ready_until(port, &stop, until).unwrap_err();
        assert!(failure.contains("超时"), "{failure}");
        assert!(!failure.contains("://") && !failure.contains("127.0.0.1"));
        stop.store(true, Ordering::Release);
        let reason = health(port, &stop).unwrap_err();
        assert_eq!(reason, "已取消");
        drop(stalled);
        stop.store(false, Ordering::Release);
        let result = health(port, &stop).unwrap_err();
        assert!(result.contains("连接失败"), "{result}");
    }
    #[test]
    fn header_checks_require_origin_after_connect() {
        let connect = b"HTTP/1.1 200 Connection established\r\n\r\n";
        let origin = b"HTTP/2 204\r\nDate: sample\r\n\r\n";
        let interim = b"HTTP/1.1 103 Early hints\r\n\r\n";
        assert!(split_response(connect, true).is_none());
        assert!(split_response(origin, true).is_none());
        assert_eq!(split_response(origin, false), Some((204, &[][..])));
        assert_eq!(
            split_response(&[&connect[..], interim, origin].concat(), true),
            Some((204, &[][..]))
        );
        assert!(
            split_response(b"HTTP/1.1 407 Proxy Auth\r\n\r\nHTTP/2 204\r\n\r\n", true).is_none()
        );
        assert!(split_response(b"HTTP/1.1 204\r\n", false).is_none());
        let response = b"HTTP/1.1 502 Bad Gateway\r\n\r\nHTTP/1.1 204\r\n\r\n";
        assert_eq!(split_response(response, false).unwrap().0, 502);
    }
    #[test]
    fn independent_provider_has_time_when_both_primary_requests_stall() {
        let stop = AtomicBool::new(false);
        let until = Instant::now() + Duration::from_secs(2);
        let result = race_targets(
            &stop,
            until,
            Duration::from_millis(25),
            Duration::from_millis(80),
            TARGETS,
            |url, cancel| {
                if url == TARGETS[2] {
                    return Some(285);
                }
                while !cancel.load(Ordering::Acquire) && Instant::now() < until {
                    std::thread::sleep(Duration::from_millis(5));
                }
                None
            },
        );
        assert_eq!(result, Some(285));
    }
    #[test]
    fn diagnostic_responses_and_tunnel_are_independent() {
        for (code, ordinary, strict) in [
            (200, 32, UNEXPECTED),
            (204, 32, 32),
            (302, 32, UNEXPECTED),
            (403, RESTRICTED, RESTRICTED),
            (429, RESTRICTED, RESTRICTED),
            (502, UNEXPECTED, UNEXPECTED),
        ] {
            for (requires_204, want) in [(true, strict), (false, ordinary)] {
                assert_eq!(
                    classify(
                        &Reply {
                            code,
                            ms: 32,
                            body: Vec::new()
                        },
                        requires_204
                    ),
                    want
                );
            }
        }
        assert!(
            split_response(
                b"HTTP/1.1 407 Proxy Authentication Required\r\n\r\nHTTP/1.1 200 OK\r\n\r\n",
                true
            )
            .is_none()
        );
    }
    #[test]
    fn only_public_addresses_and_matching_regions() {
        let first = || parse_exit(b"fl=11\r\nip=1.1.1.1\r\nloc=UK\r\n").unwrap();
        assert_eq!(first().region.as_deref(), Some("GB"));
        assert_eq!(
            parse_exit(b"ip=2606:4700:4700::1111\nloc=DE")
                .unwrap()
                .region
                .unwrap(),
            "DE"
        );
        for ip in [
            "hidden",
            "127.0.0.1",
            "172.16.0.1",
            "192.168.1.1",
            "192.0.2.1",
            "100.70.0.1",
            "198.18.0.1",
            "10.1.2.3",
            "::1",
            "::ffff:1.1.1.1",
            "fc00::1",
            "2001:db8::1",
            "224.1.1.1",
        ] {
            assert_eq!(parse_exit(format!("ip={ip}\nloc=DE").as_bytes()), None);
        }
        for invalid in [
            "loc=HK",
            "ip=1.1.1.1\nip=8.8.8.8",
            "ip=1.1.1.1\nloc=DE\nloc=JP",
        ] {
            assert!(parse_exit(invalid.as_bytes()).is_none());
        }
        let second = |ip: &str, cc: &str| {
            parse_exit(&serde_json::to_vec(&serde_json::json!({"ip":ip,"country":cc})).unwrap())
        };
        assert_eq!(reconcile(first(), second("1.1.1.1", "GB")).1, "GB");
        assert_eq!(reconcile(first(), second("8.8.8.8", "GB")).1, "—");
        assert_eq!(reconcile(first(), second("1.1.1.1", "US")).1, "—");
        assert_eq!(reconcile(second("1.1.1.1", "XX").unwrap(), None).1, "—");
        assert_eq!(
            reconcile(second("1.1.1.1", "ZZ").unwrap(), second("1.1.1.1", "HK")).1,
            "HK"
        );
    }
}
