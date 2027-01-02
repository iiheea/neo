use crate::{kernel_process::LaunchLimit, model::*, parser::ProxyNode};
use serde_json::{Value, json};
use std::{
    io::{Read, Write},
    net::{TcpListener, UdpSocket},
    path::PathBuf,
    time::{Duration, Instant},
};

pub fn binary(name: &str) -> PathBuf {
    std::env::current_exe()
        .expect("executable")
        .parent()
        .unwrap()
        .join("runtime")
        .join(format!("{name}.exe"))
}
#[cfg(test)]
pub fn validate(engine: crate::engine::Engine, cfg: &Value) -> Result<(), String> {
    validate_until(engine, cfg, None)
}
pub(crate) fn validate_until(
    engine: crate::engine::Engine,
    cfg: &Value,
    stop: Option<&std::sync::atomic::AtomicBool>,
) -> Result<(), String> {
    validate_limited(engine, cfg, LaunchLimit { stop, until: None })
}
fn validate_limited(
    engine: crate::engine::Engine,
    cfg: &Value,
    limit: LaunchLimit<'_>,
) -> Result<(), String> {
    let child =
        crate::kernel_process::KernelProcess::start_limited(engine, true, false, cfg, limit, None)
            .map_err(|_| format!("{} 无法运行或配置写入失败", engine.label()))?;
    let start = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(status)) if status.success() => return Ok(()),
            Ok(Some(_)) => {
                return Err(format!(
                    "{} 拒绝此节点配置，请检查版本与节点参数",
                    engine.label()
                ));
            }
            Err(_) => return Err("内核兼容检查异常".into()),
            _ => {}
        }
        if limit.stopped() {
            return Err("已取消".into());
        }
        if start.elapsed() > Duration::from_secs(6) {
            return Err("内核兼容检查超时".into());
        }
        std::thread::sleep(limit.remaining(Duration::from_millis(15)));
    }
}
pub struct Core {
    pub relay: Option<crate::relay::Relay>,
    pub(crate) port_notice: Option<String>,
    pub name: &'static str,
    pub start: Instant,
    pub http: u16,
    pub socks: u16,
    pub(crate) named: Option<u16>,
    pub probe: u16,
    pub stats: u16,
    pub secret: String,
    pub child: crate::kernel_process::KernelProcess,
    pub node: String,
    pub totals: [u64; 2],
    pub sample: Instant,
    // Drop the process and its relay before releasing the publication guard.
    _running: crate::kernels::Running,
}
struct Meter {
    pid: u32,
    name: &'static str,
    stats: u16,
    secret: String,
    drained: bool,
}
pub struct Sample {
    pid: u32,
    totals: Option<[u64; 2]>,
    drained: bool,
}
impl Core {
    pub fn sampler(&self) -> impl FnOnce() -> Vec<Sample> + Send + use<> {
        let meter = |c: &Self, drained| Meter {
            pid: c.child.id(),
            name: c.name,
            stats: c.stats,
            secret: c.secret.clone(),
            drained,
        };
        let mut meters = vec![meter(self, false)];
        if let Some(relay) = &self.relay {
            meters.extend(relay.retiring.iter().map(|r| meter(&r.core, r.drained())));
        }
        move || {
            meters
                .into_iter()
                .map(|m| Sample {
                    pid: m.pid,
                    totals: counters(m.name, m.stats, &m.secret),
                    drained: m.drained,
                })
                .collect()
        }
    }
    pub fn record(&mut self, samples: &[Sample]) -> Option<[u64; 2]> {
        let mut added = [0u64; 2];
        let mut any = false;
        let mut apply = |c: &mut Core| {
            let Some(sample) = samples.iter().find(|s| s.pid == c.child.id()) else {
                return None;
            };
            if let Some(t) = sample.totals {
                for i in 0..2 {
                    added[i] = added[i].saturating_add(t[i].saturating_sub(c.totals[i]));
                }
                c.totals = t;
                any = true;
            }
            sample.drained.then_some(sample.totals.is_some())
        };
        apply(self);
        if let Some(relay) = &mut self.relay {
            for i in (0..relay.retiring.len()).rev() {
                let slot = &mut relay.retiring[i];
                let Some(final_read) = apply(&mut slot.core) else {
                    continue;
                };
                if !final_read && slot.missed < 2 {
                    slot.missed += 1;
                    continue;
                }
                let done = relay.retiring.swap_remove(i);
                relay.dispose(done.core);
            }
            for (t, v) in added.iter_mut().zip(relay.take_tail()) {
                *t = t.saturating_add(v);
                any |= v != 0;
            }
        }
        any.then_some(added)
    }
    pub fn dispose(&mut self, candidate: Core) {
        if let Some(relay) = &mut self.relay {
            relay.dispose(candidate);
        }
    }
    pub fn activate(&mut self, mut candidate: Core) -> Result<(), String> {
        if !matches!(candidate.child.try_wait(), Ok(None)) || candidate.relay.is_some() {
            return Err("目标内核已退出".into());
        }
        let mut relay = self.relay.take().ok_or("连接入口已关闭")?;
        let (http, socks) = (self.http, self.socks);
        candidate.start = self.start;
        candidate.sample = self.sample;
        let old = std::mem::replace(self, candidate);
        relay.activate(old, self);
        self.relay = Some(relay);
        self.http = http;
        self.socks = socks;
        Ok(())
    }
    pub fn unrecorded_bytes(&mut self) -> u64 {
        let mut tail = 0u64;
        if let Some(mut relay) = self.relay.take() {
            relay.shutdown();
            for bytes in relay.take_tail() {
                tail = tail.saturating_add(bytes);
            }
            for slot in &mut relay.retiring {
                tail = tail.saturating_add(slot.core.unrecorded_bytes());
            }
        }
        if !matches!(self.child.try_wait(), Ok(None)) {
            return tail;
        }
        let Some(last) = counters(self.name, self.stats, &self.secret) else {
            return tail;
        };
        let delta = last[0]
            .saturating_sub(self.totals[0])
            .saturating_add(last[1].saturating_sub(self.totals[1]));
        self.totals = last;
        delta.saturating_add(tail)
    }
}
fn free(port: u16) -> Result<TcpListener, String> {
    TcpListener::bind(("127.0.0.1", port)).map_err(|_| format!("端口 {port} 已被占用"))
}
// Windows may exclude different ranges for TCP and UDP (notably with
// Hyper-V). A TCP-only reservation can make a SOCKS listener fail at launch.
pub(crate) fn socks_slot(port: u16) -> Result<(TcpListener, UdpSocket), String> {
    for i in 0..32 {
        // The ephemeral allocator can walk an entire exclusion range in
        // order. Ask UDP for a safe port on alternate attempts.
        if i % 2 == 1 {
            if let Ok(udp) = UdpSocket::bind(("127.0.0.1", 0))
                && let Ok(addr) = udp.local_addr()
                && let Ok(tcp) = TcpListener::bind(addr)
            {
                return Ok((tcp, udp));
            }
            continue;
        }
        let tcp = free(port)?;
        let addr = tcp.local_addr().map_err(|_| "无法读取 SOCKS 端口")?;
        if let Ok(udp) = UdpSocket::bind(addr) {
            return Ok((tcp, udp));
        }
        if port != 0 {
            return Err(format!("SOCKS 端口 {port} 无法绑定 UDP"));
        }
    }
    Err("没有同时可用的 TCP 与 UDP 端口".into())
}
#[test]
fn socks_slot_rejects_udp_only_conflict() {
    let (tcp, conflicting) = socks_slot(0).unwrap();
    let port = tcp.local_addr().unwrap().port();
    drop(tcp);
    assert!(socks_slot(port).is_err());
    drop(conflicting);
    let (tcp, udp) = socks_slot(port).unwrap();
    assert_eq!(tcp.local_addr().unwrap(), udp.local_addr().unwrap());
}
pub(crate) fn config(p: &Profile, proxy: Value, probe: u16, stats: u16) -> Value {
    let rules = crate::routing::xray(p);
    // A client can finish writing its request while a reply is still in flight.
    // With Xray's one-second default even a 1.25 s delayed response was lost.
    // Keep the grace bounded so abandoned requests don't pin an old engine.
    json!({
        "log": {"loglevel":"warning"},
        "dns": {"servers":[p.dns]},
        "stats": {},
        "policy": {
            "levels": {"0": {"downlinkOnly": 2}},
            "system": {
                "statsOutboundUplink":true, "statsOutboundDownlink":true,
                "statsInboundUplink":true, "statsInboundDownlink":true
            }
        },
        "metrics": {"tag":"metrics","listen":format!("127.0.0.1:{stats}")},
        "inbounds": [
            {"tag":"local","listen":"127.0.0.1","port":p.socks,"protocol":"socks","settings":{"udp":true}},
            {"tag":"http","listen":"127.0.0.1","port":p.http,"protocol":"http"},
            {"tag":"probe","listen":"127.0.0.1","port":probe,"protocol":"http"}
        ],
        "outbounds": [proxy,{"protocol":"freedom","tag":"direct"}],
        "routing": {"domainStrategy":"AsIs","rules":rules}
    })
}

#[test]
fn xray_waits_briefly_for_the_response_after_a_half_close() {
    let cfg = config(&Profile::default(), json!({"tag":"proxy"}), 1, 2);
    assert_eq!(cfg["policy"]["levels"]["0"], json!({"downlinkOnly": 2}));
    assert_eq!(cfg["policy"]["system"]["statsInboundDownlink"], true);
    assert_eq!(cfg["policy"]["system"]["statsOutboundUplink"], true);
}
#[cfg(test)]
pub fn spawn(p: &Profile, n: &ProxyNode) -> Result<Core, String> {
    spawn_until(p, n, None)
}
pub fn launch(
    p: &Profile,
    n: &ProxyNode,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<Core, String> {
    launch_inner(p, n, None, stop)
}
pub fn launch_engine(
    p: &Profile,
    n: &ProxyNode,
    engine: crate::engine::Engine,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<Core, String> {
    launch_inner(p, n, Some(engine), stop)
}
fn launch_inner(
    p: &Profile,
    n: &ProxyNode,
    engine: Option<crate::engine::Engine>,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<Core, String> {
    let (http, socks) = crate::ingress::bind(p.http, p.socks, stop)?;
    let (http_port, socks_port) = (http.port, socks.port);
    let mut c = match engine {
        Some(engine) => prepare_engine_until(p, n, engine, stop, None)?,
        None => prepare(p, n, stop)?,
    };
    if cancelled(Some(stop)) {
        return Err("已取消".into());
    }
    c.relay = Some(crate::relay::Relay::start(http, socks, &c).map_err(|_| "本地入口启动失败")?);
    c.http = http_port;
    c.socks = socks_port;
    let changed = [("HTTP", p.http, c.http), ("SOCKS5", p.socks, c.socks)]
        .into_iter()
        .filter(|(_, old, new)| *old != 0 && old != new)
        .map(|(name, old, new)| format!("{name} {old} → {new}"))
        .collect::<Vec<_>>();
    if !changed.is_empty() {
        c.port_notice = Some(format!(
            "本机端口无响应，本次临时改用 {}",
            changed.join("，")
        ));
    }
    Ok(c)
}
pub fn prepare(
    p: &Profile,
    n: &ProxyNode,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<Core, String> {
    let mut slot = p.session();
    slot.http = 0;
    slot.socks = 0;
    spawn_inner(
        &slot,
        n,
        LaunchLimit {
            stop: Some(stop),
            until: None,
        },
        Launch::Session(None),
    )
}
#[cfg(test)]
pub(crate) fn prepare_engine(
    p: &Profile,
    n: &ProxyNode,
    engine: crate::engine::Engine,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<Core, String> {
    prepare_engine_until(p, n, engine, stop, None)
}
pub(crate) fn prepare_engine_until(
    p: &Profile,
    n: &ProxyNode,
    engine: crate::engine::Engine,
    stop: &std::sync::atomic::AtomicBool,
    until: Option<Instant>,
) -> Result<Core, String> {
    let mut slot = p.session();
    slot.http = 0;
    slot.socks = 0;
    spawn_inner(
        &slot,
        n,
        LaunchLimit {
            stop: Some(stop),
            until,
        },
        Launch::Session(Some(engine)),
    )
}
fn cancelled(stop: Option<&std::sync::atomic::AtomicBool>) -> bool {
    stop.is_some_and(|c| c.load(std::sync::atomic::Ordering::Acquire))
}
pub fn measure(
    profile: &Profile,
    n: &ProxyNode,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<i32, String> {
    // Measure the same candidate set as a live switch, without statistics
    // listeners or a second public ingress. Never report a TCP-only number.
    probe_node(profile, n, stop, crate::probes::latency_until)
        .ok_or_else(|| "所选节点没有取得有效的测速结果".into())
}
pub(crate) fn node_exit(
    profile: &Profile,
    n: &ProxyNode,
    stop: &std::sync::atomic::AtomicBool,
) -> Option<(String, String)> {
    if missing_local_proxy(n) {
        return None;
    }
    probe_node(profile, n, stop, crate::probes::exit_until)
}
// For a local HTTP/SOCKS upstream an available bind rules out a listener.
// A busy bind does not prove reachability; we still require actual HTTPS.
pub(crate) fn missing_local_proxy(n: &ProxyNode) -> bool {
    matches!(n.proto.as_str(), "SOCKS5" | "HTTP")
        && n.port != 0
        && n.server
            .parse::<std::net::IpAddr>()
            .is_ok_and(|ip| ip.is_loopback() && TcpListener::bind((ip, n.port)).is_ok())
}
// One isolated, forced-proxy listener for this node only. Never alter the
// live relay, the system proxy or TUN, even in the direct or TCP test modes.
fn probe_node<T>(
    profile: &Profile,
    n: &ProxyNode,
    stop: &std::sync::atomic::AtomicBool,
    query: impl Fn(u16, &std::sync::atomic::AtomicBool, Instant) -> Result<T, String>,
) -> Option<T> {
    let until = Instant::now() + Duration::from_secs(15);
    let mut session = profile.session();
    session.http = 0;
    session.socks = 0;
    session.route = 1;
    session.system_proxy = false;
    session.tun = false;
    // Temporary speed/exit probes follow the configured engine too. Trying an
    // Xray fallback here made a sing-box selection show an Xray process while
    // the user was only testing a node.
    for engine in crate::engine::Engine::ordered(&session, n).take(1) {
        if cancelled(Some(stop)) || Instant::now() >= until {
            break;
        }
        let Ok(core) = spawn_inner(
            &session,
            n,
            LaunchLimit {
                stop: Some(stop),
                until: Some(until),
            },
            Launch::NodeProbe(engine),
        ) else {
            continue;
        };
        let result = query(core.probe, stop, until);
        #[cfg(test)]
        if std::env::var_os("RAIN_TRACE_EXITS").is_some() {
            println!(
                "engine={} measured={} elapsed_ms={}",
                core.name,
                result.is_ok(),
                core.start.elapsed().as_millis()
            );
        }
        if let Ok(value) = result {
            return Some(value);
        }
    }
    None
}
/// Private, bounded launch for an explicitly requested kernel update.
/// No relay, network owner, fixed listener, TUN, statistics or system changes.
pub(crate) fn for_update(
    mut p: Profile,
    n: &ProxyNode,
    stop: &std::sync::atomic::AtomicBool,
) -> Result<Core, String> {
    p.http = 0;
    p.socks = 0;
    p.route = 1;
    p.tun = false;
    p.system_proxy = false;
    spawn_inner(
        &p,
        n,
        LaunchLimit {
            stop: Some(stop),
            until: Some(Instant::now() + Duration::from_secs(10)),
        },
        Launch::Private,
    )
}

#[cfg(test)]
pub fn spawn_until(
    p: &Profile,
    n: &ProxyNode,
    stop: Option<&std::sync::atomic::AtomicBool>,
) -> Result<Core, String> {
    spawn_inner(
        p,
        n,
        LaunchLimit { stop, until: None },
        if p.http != 0 || p.socks != 0 {
            Launch::Session(None)
        } else {
            Launch::Private
        },
    )
}

#[derive(Clone, Copy)]
enum Launch {
    Session(Option<crate::engine::Engine>),
    Private,
    NodeProbe(crate::engine::Engine),
}

impl Launch {
    fn preflight(self, p: &Profile) -> bool {
        // A one-shot probe already runs a single chosen engine with a generated
        // config. Startup must succeed, the listeners must open and HTTPS must
        // pass. The caller tries the next engine on any failure. Running a
        // separate config-check process first duplicates startup on every node.
        !matches!(self, Self::NodeProbe(_))
            || p.http != 0
            || p.socks != 0
            || p.route != 1
            || p.system_proxy
            || p.tun
    }
}

#[test]
fn only_isolated_node_probes_avoid_duplicate_kernel_launches() {
    use crate::engine::Engine;
    let p = Profile {
        http: 0,
        socks: 0,
        route: 1,
        system_proxy: false,
        tun: false,
        ..Default::default()
    };
    for engine in Engine::ALL {
        let probe = Launch::NodeProbe(engine);
        assert!(!probe.preflight(&p));
        for changed in [
            Profile {
                http: 10809,
                ..p.clone()
            },
            Profile {
                socks: 10808,
                ..p.clone()
            },
            Profile {
                route: 0,
                ..p.clone()
            },
            Profile {
                system_proxy: true,
                ..p.clone()
            },
            Profile {
                tun: true,
                ..p.clone()
            },
        ] {
            assert!(probe.preflight(&changed));
        }
        assert!(Launch::Session(Some(engine)).preflight(&p));
    }
    assert!(Launch::Session(None).preflight(&p));
    assert!(Launch::Private.preflight(&p));
}

fn spawn_inner(
    p: &Profile,
    n: &ProxyNode,
    limit: LaunchLimit<'_>,
    launch: Launch,
) -> Result<Core, String> {
    if limit.stopped() {
        return Err("已取消".into());
    }
    let preflight = launch.preflight(p);
    let (need_stats, exact) = match launch {
        Launch::Session(engine) => (true, engine),
        Launch::Private => (false, None),
        Launch::NodeProbe(engine) => (false, Some(engine)),
    };
    let tcp =
        |port| crate::ingress::internal(port, limit, |n| free(n).map(|s| (s, ()))).map(|p| p.0);
    let pair = |port| crate::ingress::internal(port, limit, socks_slot);
    let http_lock = tcp(p.http)?;
    let (socks_lock, udp_lock) = pair(p.socks)?;
    let locks = [http_lock, socks_lock, tcp(0)?, tcp(0)?];
    let mut dynamic;
    let p = if p.http == 0 || p.socks == 0 {
        dynamic = p.clone();
        dynamic.http = locks[0].local_addr().unwrap().port();
        dynamic.socks = locks[1].local_addr().unwrap().port();
        &dynamic
    } else {
        p
    };
    let named_lock =
        (need_stats && p.route == 0 && (p.bypass_china || !p.route_overrides.is_empty()))
            .then(|| pair(0))
            .transpose()?;
    let named = named_lock
        .as_ref()
        .map(|(s, _)| s.local_addr().unwrap().port());
    let probe = locks[2].local_addr().unwrap().port();
    let stats = locks[3].local_addr().unwrap().port();
    use std::hash::BuildHasher;
    let random = std::collections::hash_map::RandomState::new();
    let secret = format!(
        "{:016x}{:016x}",
        random.hash_one((probe, stats, Instant::now())),
        random.hash_one((stats, probe, std::process::id()))
    );
    let mut error = None;
    // The same running core may acquire TUN later via its independent
    // switch. Resolve the upstream route before that first takeover.
    let interface = crate::tun::upstream_interface(&n.server);
    let (engine, cfg, running) = crate::engine::Engine::ordered(p, n)
        .filter(|e| exact.is_none_or(|target| target == *e))
        .find_map(|engine| {
            if limit.stopped() || !binary(engine.file()).is_file() {
                return None;
            }
            let running = crate::kernels::Running::reserve(engine);
            let result = (|| {
                let mut cfg = engine.config(p, n, probe, stats, &secret)?;
                if let Some(name) = interface.as_deref() {
                    crate::tun::bind_upstream(&mut cfg, engine, name);
                }
                if engine == crate::engine::Engine::SingBox && p.route == 0 && p.bypass_china {
                    crate::routing::finish_sing(&mut cfg)?;
                }
                if let Some(port) = named {
                    crate::routing::named_inbound(engine, &mut cfg, port);
                }
                if preflight {
                    validate_limited(engine, &cfg, limit)?;
                }
                Ok::<_, String>(cfg)
            })();
            match result {
                Ok(cfg) => Some((engine, cfg, running)),
                Err(e) => {
                    error.get_or_insert(e);
                    None
                }
            }
        })
        .ok_or_else(|| error.unwrap_or_else(|| "没有已安装的兼容内核".into()))?;
    #[cfg(test)]
    let cfg = {
        let mut cfg = cfg;
        if engine == crate::engine::Engine::Xray && n.server == "127.0.0.1" {
            cfg["log"]["loglevel"] = json!("debug");
        }
        cfg
    };
    if limit.stopped() {
        return Err("已取消".into());
    }
    let name = engine.file();
    let file = binary(name);
    if !file.is_file() {
        return Err(format!("未找到 {name} 内核"));
    }
    drop(locks);
    drop(udp_lock);
    drop(named_lock);
    #[cfg(test)]
    let debug_log = (n.server == "127.0.0.1")
        .then(|| {
            std::fs::File::create(std::env::temp_dir().join(format!(
                "rain-test-{}-{}.log",
                engine.file(),
                std::process::id()
            )))
            .ok()
        })
        .flatten();
    #[cfg(not(test))]
    let debug_log = None;
    let child = crate::kernel_process::KernelProcess::start_limited(
        engine, false, false, &cfg, limit, debug_log,
    )
    .map_err(|_| "无法启动内核或写入配置")?;
    let core = Core {
        _running: running,
        relay: None,
        port_notice: None,
        name,
        start: Instant::now(),
        http: p.http,
        socks: p.socks,
        named,
        probe,
        stats,
        secret,
        child,
        node: n.id.clone(),
        totals: [0; 2],
        sample: Instant::now(),
    };
    let mut listening = false;
    while core.start.elapsed() < Duration::from_secs(7) {
        if limit.stopped() {
            return Err("已取消".into());
        }
        if !matches!(core.child.try_wait(), Ok(None)) {
            return Err("内核启动失败，请检查节点配置".into());
        }
        listening = listening
            || [p.http, p.socks, probe]
                .into_iter()
                .chain(named)
                .all(|port| {
                    let remaining = limit.remaining(Duration::from_millis(50));
                    !remaining.is_zero() && crate::ingress::dial(port, remaining).is_ok()
                });
        // The API can become available after the proxy listeners.
        // Only a real session needs it; short-lived latency probes do not.
        if listening
            && (!need_stats || counters_before(name, stats, &core.secret, limit.until).is_some())
            && !limit.stopped()
        {
            return Ok(core);
        }
        std::thread::sleep(limit.remaining(Duration::from_millis(30)));
    }
    Err(if listening {
        "内核流量统计接口启动超时"
    } else {
        "内核启动超时"
    }
    .into())
}
pub fn counters(name: &str, port: u16, secret: &str) -> Option<[u64; 2]> {
    counters_before(name, port, secret, None)
}
fn counters_before(
    name: &str,
    port: u16,
    secret: &str,
    until: Option<Instant>,
) -> Option<[u64; 2]> {
    let max = Instant::now() + Duration::from_millis(350);
    let deadline = until.map_or(max, |t| t.min(max));
    let timeout = deadline.checked_duration_since(Instant::now())?;
    let (mut socket, _) = crate::ingress::dial(port, timeout).ok()?;
    socket
        .set_write_timeout(Some(deadline.checked_duration_since(Instant::now())?))
        .ok()?;
    let path = if name == "xray" {
        "/debug/vars"
    } else {
        "/connections"
    };
    write!(socket, "GET {path} HTTP/1.0\r\nHost: localhost\r\nAuthorization: Bearer {secret}\r\nConnection: close\r\n\r\n").ok()?;
    // A socket timeout is per read. A slow but non-idle metrics endpoint
    // must not hold startup, the sampler or a retiring kernel indefinitely.
    let mut b = Vec::new();
    let mut chunk = [0; 8192];
    loop {
        socket
            .set_read_timeout(Some(deadline.checked_duration_since(Instant::now())?))
            .ok()?;
        let n = socket.read(&mut chunk).ok()?;
        if n == 0 {
            break;
        }
        if b.len() + n > 4 * 1024 * 1024 {
            return None;
        }
        b.extend_from_slice(&chunk[..n]);
    }
    parse_counters(name, &b)
}
fn parse_counters(name: &str, response: &[u8]) -> Option<[u64; 2]> {
    let (headers, body) = std::str::from_utf8(response).ok()?.split_once("\r\n\r\n")?;
    if headers.lines().next()?.split_ascii_whitespace().nth(1)? != "200" {
        return None;
    }
    if name != "xray" {
        #[derive(serde::Deserialize)]
        #[serde(rename_all = "camelCase")]
        struct Traffic {
            download_total: u64,
            upload_total: u64,
        }
        // Skip the connections list instead of allocating a tree of every
        // destination, process and rule on every sample.
        let data: Traffic = serde_json::from_str(body).ok()?;
        return Some([data.download_total, data.upload_total]);
    }
    #[derive(serde::Deserialize)]
    struct Vars {
        stats: Value,
    }
    let Vars { stats } = serde_json::from_str(body).ok()?;
    if let Some(inbounds) = stats["inbound"].as_object() {
        let mut totals = [0u64; 2];
        for tag in ["local", "http", "probe", "tun-named"] {
            if let Some(stat) = inbounds.get(tag) {
                totals[0] = totals[0].saturating_add(stat["downlink"].as_u64()?);
                totals[1] = totals[1].saturating_add(stat["uplink"].as_u64()?);
            }
        }
        return Some(totals);
    }
    let stat = &stats["outbound"]["proxy"];
    Some([stat["downlink"].as_u64()?, stat["uplink"].as_u64()?])
}

#[cfg(test)]
#[test]
fn stalled_stats_stream_cannot_hold_startup_or_shutdown() {
    // Binding alone is not sufficient on Windows. Make sure the fixture
    // is reachable and never hang the harness waiting for a missing client.
    let server = crate::ingress::test_listener();
    let port = server.local_addr().unwrap().port();
    let sender = std::thread::spawn(move || {
        let deadline = Instant::now() + Duration::from_secs(2);
        let mut s = loop {
            match server.accept() {
                Ok((s, _)) => break s,
                Err(e)
                    if e.kind() == std::io::ErrorKind::WouldBlock && Instant::now() < deadline =>
                {
                    std::thread::sleep(Duration::from_millis(5));
                }
                Err(e) => panic!("mock stats connection failed: {e}"),
            }
        };
        s.set_nonblocking(false).unwrap();
        s.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
        let mut request = [0; 512];
        assert!(s.read(&mut request).unwrap() > 0);
        s.write_all(b"HTTP/1.0 200 OK\r\n\r\n").unwrap();
        // Each byte arrives within the socket timeout, but this never
        // becomes a complete response within one sampling period.
        for _ in 0..25 {
            if s.write_all(b" ").is_err() {
                break;
            }
            std::thread::sleep(Duration::from_millis(85));
        }
    });
    let start = Instant::now();
    assert!(counters("sing-box", port, "fixture").is_none());
    let elapsed = start.elapsed();
    sender.join().unwrap();
    println!("incomplete stats elapsed={elapsed:?}");
    assert!(elapsed < Duration::from_secs(1));
}

#[cfg(test)]
#[test]
fn counters_require_success_and_skip_large_connection_lists() {
    let list = r#"{"metadata":{"host":"test.invalid","process":"fixture"}},"#.repeat(12_000);
    let data = format!(
        "HTTP/1.0 200 OK\r\n\r\n{{\"connections\":[{list}null],\"downloadTotal\":8589934592,\"uploadTotal\":42}}"
    );
    assert!(data.len() > 512 * 1024);
    {
        let kernel = "sing-box";
        assert_eq!(
            parse_counters(kernel, data.as_bytes()),
            Some([8589934592, 42])
        );
        assert!(
            parse_counters(kernel, data.replace("200 OK", "403 Forbidden").as_bytes()).is_none()
        );
        assert!(parse_counters(kernel, &data.as_bytes()[..128]).is_none());
    }
    let metrics = "HTTP/1.0 200 OK\r\n\r\n{\"stats\":{\"inbound\":{\"http\":{\"uplink\":2,\"downlink\":3},\"local\":{\"uplink\":5,\"downlink\":7}}}}";
    assert_eq!(parse_counters("xray", metrics.as_bytes()), Some([10, 7]));
}
