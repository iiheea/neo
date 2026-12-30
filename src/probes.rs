//! Fixed-purpose HTTPS probes. Timings are reported by the transfer itself;
//! process startup, waiting for a worker and reading a web page are not latency.
use std::{
    io::{BufRead, BufReader, Read},
    net::IpAddr,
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
#[derive(Copy, Clone, PartialEq)]
enum Mode {
    Ready,
    ServiceHeaders,
    Exit,
}

#[derive(Debug)]
enum Failure {
    Cancelled,
    Transport(i32),
    Invalid,
}

fn probe_command(port: u16) -> Command {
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
        cmd.args([
            "--proxy",
            &format!("http://127.0.0.1:{port}"),
            "--noproxy",
            "",
        ]);
    }
    cmd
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
    if port == 0 && mode != Mode::Ready {
        return Err(Failure::Invalid);
    }
    let mut cmd = probe_command(port);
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
        if mode == Mode::ServiceHeaders && !url.ends_with("/generate_204") {
            cmd.args(["--range", "0-0"]);
        }
        cmd.args([
            "--max-filesize",
            if mode == Mode::Ready { "4096" } else { "1" },
            "--fail-early",
            "--output",
            "NUL",
            "--url",
            url,
        ]);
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
    let reader = std::thread::spawn(move || {
        let mut bytes = Vec::new();
        out.take((HEAD_LIMIT + LIMIT + 1) as u64)
            .read_to_end(&mut bytes)
            .map(|_| (bytes, sent.elapsed()))
    });
    let result = loop {
        if stop.load(Ordering::Acquire) {
            break Err(Failure::Cancelled);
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
    if code != 0 && !(mode == Mode::ServiceHeaders && code == 63) {
        return Err(Failure::Transport(code));
    }
    let (status, payload) = split_response(&body, port != 0).ok_or(Failure::Invalid)?;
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
        if s.code != 204 || s.ms <= 0 {
            return Err(Failure::Invalid);
        }
        if self.cold.is_none() {
            if s.connections == 0 || s.tunnel != 200 {
                return Err(Failure::Invalid);
            }
            self.cold = Some(s.ms);
            return Ok(false);
        }
        if s.connections != 0 || !matches!(s.tunnel, 0 | 200) || self.count >= self.values.len() {
            return Err(Failure::Invalid);
        }
        self.values[self.count] = s.ms;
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

// Windows curl buffers stdout until exit. The write-out stderr stream flushes
// after every transfer, so stop once a stable median is available. Do not
// include curl diagnostics or response bodies in the sample channel.
fn transfer_sample(line: &str) -> Option<Sample> {
    sample(line.strip_prefix("rain:0 ")?)
}
fn measure_series(
    url: &str,
    port: u16,
    stop: &AtomicBool,
    until: Instant,
) -> Result<(i32, i32), Failure> {
    use std::sync::mpsc::{RecvTimeoutError, sync_channel};
    if stop.load(Ordering::Acquire) || Instant::now() >= until {
        return Err(Failure::Cancelled);
    }
    if port == 0 {
        return Err(Failure::Invalid);
    }
    let mut cmd = probe_command(port);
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
                Ok(false) => continue,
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
    // Both Google endpoints may stall on the same path. Reserve at least
    // half the budget for an independent warm series, including its handshake.
    let third =
        (deadline.saturating_duration_since(Instant::now()) / 2).min(Duration::from_millis(3800));
    race_targets(stop, deadline, stagger, third, attempt)
}
fn race_targets(
    stop: &AtomicBool,
    deadline: Instant,
    stagger: Duration,
    third_at: Duration,
    attempt: impl Fn(&str, &AtomicBool) -> Option<i32> + Sync,
) -> Option<i32> {
    let started = Instant::now();
    if stop.load(Ordering::Acquire) || started >= deadline {
        return None;
    }
    let cancel = AtomicBool::new(false);
    let (tx, rx) = std::sync::mpsc::channel();
    let run = |index: usize| {
        let result = attempt(TARGETS[index], &cancel);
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
            if launched == 1 && (primary_failed || started.elapsed() >= stagger) {
                scope.spawn(|| run(1));
                launched += 1;
            }
            if launched == 2 && (primary_failed || started.elapsed() >= third_at) {
                scope.spawn(|| run(2));
                launched += 1;
            }
            if finished == launched {
                break None;
            }
            match rx.recv_timeout(Duration::from_millis(15)) {
                Ok((_, Some(ms))) => break Some(ms),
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

// Readiness is a fast yes/no decision, never a replacement for a timed test.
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

pub fn ready_until(port: u16, stop: &AtomicBool, deadline: Instant) -> Result<(), String> {
    let errors = std::sync::atomic::AtomicU8::new(0);
    let remaining = deadline.saturating_duration_since(Instant::now());
    let stagger = (remaining / 4).min(Duration::from_millis(450));
    // A slow first provider must not exhaust the whole budget before an
    // independent endpoint even starts. Readiness needs just one request.
    let third = (remaining / 2).min(Duration::from_millis(1400));
    race_targets(stop, deadline, stagger, third, |url, cancel| {
        let result = query(url, port, cancel, Mode::Ready, deadline);
        #[cfg(test)]
        if std::env::var_os("RAIN_TRACE_CANDIDATES").is_some() {
            let site = TARGETS.iter().position(|s| *s == url).unwrap();
            let code = result.as_ref().map(|r| (r.code, r.ms));
            println!("probe site={site} os_route={} result={code:?}", port == 0);
        }
        if let Ok(s) = &result
            && s.code == 204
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

pub fn latency_until(port: u16, stop: &AtomicBool, until: Instant) -> Result<i32, String> {
    let now = Instant::now();
    let deadline = (now + Duration::from_secs(9)).min(until);
    let stagger = (deadline.saturating_duration_since(now) / 3).min(Duration::from_millis(2500));
    let value = first_valid(stop, deadline, stagger, |url, cancel| {
        // Leave the worker enough time to return an already valid median
        // if the optional fourth or fifth request stalls until the limit.
        let result = measure_series(url, port, cancel, deadline - Duration::from_millis(80));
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
// One lightweight client per work lane, pinned to the requested local proxy.
// No system-proxy discovery, origin redirects or response body on the fast path.
pub(crate) struct ServiceProbe {
    port: u16,
    client: Option<(tokio::runtime::Runtime, reqwest::Client)>,
}
impl ServiceProbe {
    pub fn new(port: u16) -> Self {
        Self::with_builder(port, reqwest::Client::builder())
    }
    fn with_builder(port: u16, builder: reqwest::ClientBuilder) -> Self {
        let client = (|| {
            if port == 0 {
                return None;
            }
            let proxy = reqwest::Proxy::all(format!("http://127.0.0.1:{port}")).ok()?;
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
                .timeout(Duration::from_secs(5))
                .build()
                .ok()?;
            Some((rt, client))
        })();
        Self { port, client }
    }
    fn head(&self, url: &str, stop: &AtomicBool) -> Option<Reply> {
        let (rt, client) = self.client.as_ref()?;
        let start = Instant::now();
        rt.block_on(async {
            let mut request = std::pin::pin!(
                client
                    .head(url)
                    .header("Cache-Control", "no-cache, no-store")
                    .send()
            );
            while !stop.load(Ordering::Acquire) {
                if let Ok(result) =
                    tokio::time::timeout(Duration::from_millis(40), request.as_mut()).await
                {
                    let code = result.ok()?.status().as_u16();
                    return Some(Reply {
                        code,
                        ms: start.elapsed().as_millis().max(1) as i32,
                        body: Vec::new(),
                    });
                }
            }
            None
        })
    }
    pub fn check(&mut self, url: &str, stop: &AtomicBool) -> i32 {
        if self.port == 0 || stop.load(Ordering::Acquire) {
            return UNREACHABLE;
        }
        let until = Instant::now() + Duration::from_secs(10);
        let strict = url.ends_with("/generate_204");
        let first = self.head(url, stop);
        if let Some(reply) = first.as_ref()
            && !matches!(reply.code, 400 | 403 | 404 | 405 | 408 | 501..=504)
            && !(strict && reply.code != 204 && reply.code < 400)
        {
            return classify(reply, strict);
        }
        // A HEAD refusal or incomplete TLS exchange gets one bounded GET via
        // the same port. Both clients verify the origin certificate and name.
        match query(url, self.port, stop, Mode::ServiceHeaders, until) {
            Ok(response) => classify(&response, strict),
            Err(error) => first.map_or_else(
                || {
                    if matches!(error, Failure::Transport(28)) {
                        -1
                    } else {
                        UNREACHABLE
                    }
                },
                |reply| classify(&reply, strict),
            ),
        }
    }
}
#[cfg(test)]
pub fn service(url: &str, port: u16, stop: &AtomicBool) -> i32 {
    ServiceProbe::new(port).check(url, stop)
}

fn public(ip: IpAddr) -> bool {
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
                if url == TARGETS[1] {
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
    fn latency_starts_an_independent_site_while_both_google_requests_are_pending() {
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
    fn service_only_uses_requested_port_and_aborts_without_retry() {
        let stop = AtomicBool::new(false);
        let url = "https://rain-test.invalid/generate_204";
        assert_eq!(service(url, 0, &stop), UNREACHABLE);
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let port = listener.local_addr().unwrap().port();
        listener.set_nonblocking(true).unwrap();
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
        let mut probes =
            ServiceProbe::with_builder(port, reqwest::Client::builder().add_root_certificate(ca));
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
                .is_none()
        );
        std::thread::sleep(Duration::from_millis(200));
        let _ = sample(&mut core);
        std::thread::sleep(Duration::from_millis(1100));
        assert_eq!(sample(&mut core), [0, 0]);
    }
    #[test]
    fn stalled_proxy_is_closed_on_cancel_and_timeout() {
        use std::net::TcpListener;
        for cancel in [true, false] {
            let listener = TcpListener::bind((std::net::Ipv4Addr::LOCALHOST, 0)).unwrap();
            let port = listener.local_addr().unwrap().port();
            listener.set_nonblocking(true).unwrap();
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
        let stalled = std::net::TcpListener::bind(("127.0.0.1", 0)).unwrap();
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
