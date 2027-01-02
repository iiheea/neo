use crate::{core::binary, engine::Engine, model::Profile, parser::ProxyNode};
use serde_json::{Value, json};
use std::{
    io::Write,
    net::IpAddr,
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};

// A Windows process lookup may miss the very first packets from a new core.
// Keep only the proxy transport on its original interface. Never install a
// machine-wide exception for a shared server, or bind the local listeners.
pub(crate) fn upstream_interface(server: &str) -> Option<String> {
    use windows_sys::Win32::Networking::WinSock::{AF_INET, AF_INET6};
    match server.parse::<IpAddr>().map(|ip| ip.to_canonical()) {
        Ok(ip) if crate::routing::local_ip(ip) => None,
        Ok(IpAddr::V4(ip)) => route_interface(AF_INET, Some(u128::from(u32::from(ip)) << 96)),
        Ok(IpAddr::V6(ip)) => route_interface(AF_INET6, Some(u128::from(ip))),
        Err(_) if crate::routing::local_domain(server) => None,
        // Do not resolve a provider hostname through the desktop just to
        // choose an adapter. Keep the existing IPv4 preference on dual-stack.
        Err(_) => route_interface(AF_INET, None).or_else(ipv6_default),
    }
}

fn ipv6_default() -> Option<String> {
    route_interface(windows_sys::Win32::Networking::WinSock::AF_INET6, None)
}

fn route_interface(family: u16, target: Option<u128>) -> Option<String> {
    use windows_sys::Win32::{NetworkManagement::IpHelper::*, Networking::WinSock::AF_INET};
    let mut table = std::ptr::null_mut();
    if unsafe { GetIpForwardTable2(family, &mut table) } != 0 || table.is_null() {
        return None;
    }
    let rain = adapter();
    let mut best = None;
    // SAFETY: IP Helper allocated NumEntries rows in the requested family. Only the winning
    // LUID is copied out, and the allocation is freed before returning.
    unsafe {
        let rows =
            std::slice::from_raw_parts((*table).Table.as_ptr(), (*table).NumEntries as usize);
        for r in rows {
            if r.Loopback != 0 || r.ValidLifetime == 0 || Some(r.InterfaceLuid.Value) == rain {
                continue;
            }
            let len = r.DestinationPrefix.PrefixLength;
            let prefix = r.DestinationPrefix.Prefix;
            if prefix.si_family != family {
                continue;
            }
            let bits = if family == AF_INET {
                if len > 32 {
                    continue;
                }
                u128::from(u32::from_be(prefix.Ipv4.sin_addr.S_un.S_addr)) << 96
            } else {
                u128::from_be_bytes(prefix.Ipv6.sin6_addr.u.Byte)
            };
            if !matches_route(target, bits, len) {
                continue;
            }
            let mut nic: MIB_IPINTERFACE_ROW = std::mem::zeroed();
            nic.Family = family;
            nic.InterfaceLuid = r.InterfaceLuid;
            if GetIpInterfaceEntry(&mut nic) != 0
                || nic.Connected == 0
                || (len == 0 && nic.DisableDefaultRoutes != 0)
            {
                continue;
            }
            let rank = (
                std::cmp::Reverse(len),
                r.Metric.saturating_add(nic.Metric),
                r.InterfaceIndex,
            );
            if best.as_ref().is_none_or(|(k, _)| rank < *k) {
                best = Some((rank, r.InterfaceLuid));
            }
        }
        FreeMibTable(table.cast());
    }
    let (_, luid) = best?;
    let mut buf = [0u16; 257];
    if unsafe { ConvertInterfaceLuidToAlias(&luid, buf.as_mut_ptr(), buf.len()) } != 0 {
        return None;
    }
    let end = buf.iter().position(|&v| v == 0)?;
    let alias = String::from_utf16(&buf[..end]).ok()?;
    (!alias.is_empty() && !alias.eq_ignore_ascii_case("Rain-TUN")).then_some(alias)
}
fn matches_route(target: Option<u128>, prefix: u128, len: u8) -> bool {
    len == 0 || target.is_some_and(|ip| (ip ^ prefix).leading_zeros() >= u32::from(len))
}

pub(crate) fn bind_upstream(cfg: &mut Value, engine: Engine, interface: &str) {
    match engine {
        Engine::Xray => {
            cfg["outbounds"][0]["streamSettings"]["sockopt"]["interface"] = json!(interface)
        }
        Engine::SingBox => {
            let field = if cfg["endpoints"][0]["tag"] == "proxy" {
                "endpoints"
            } else {
                "outbounds"
            };
            cfg[field][0]["bind_interface"] = json!(interface);
        }
    }
}

#[cfg(test)]
#[test]
fn upstream_binding_is_specific_to_the_transport() {
    assert!(matches_route(None, 0, 0));
    assert!(!matches_route(None, 0, 1));
    assert!(matches_route(Some(0xc0000203 << 96), 0xc0000200 << 96, 24));
    assert!(!matches_route(Some(0xc0000303 << 96), 0xc0000200 << 96, 24));
    assert!(matches_route(Some(0xc0000203 << 96), 0xc0000203 << 96, 32));
    let v6 = 0x20010db8_00000000_00000000_00000001u128;
    assert!(matches_route(Some(v6), v6 - 1, 64));
    assert!(matches_route(Some(v6), v6, 128));
    assert!(!matches_route(Some(v6), v6 - 1, 128));
    assert!(!matches_route(Some(v6), v6 ^ (1 << 65), 64));
    for host in [
        "localhost",
        "127.0.0.1",
        "::1",
        "192.168.0.7",
        "fe80::1",
        "fd12:3456::5",
        "::ffff:192.168.0.2",
        "ff02::1",
        "router.lan",
    ] {
        assert!(upstream_interface(host).is_none());
    }
    let p = Profile::default();
    let n = crate::parser::parse_share_links("socks5://192.0.2.8:8443", None, "").remove(0);
    for e in Engine::ALL {
        let mut cfg = e.config(&p, &n, 22012, 22013, "test").unwrap();
        let before = cfg.clone();
        bind_upstream(&mut cfg, e, "test-if");
        assert_eq!(cfg["inbounds"], before["inbounds"]);
        assert_eq!(cfg["listeners"], before["listeners"]);
        assert_eq!(cfg["outbounds"][1], before["outbounds"][1]);
        assert_eq!(cfg.to_string().matches("test-if").count(), 1);
    }
}
const TUN_V4: &str = "172.19.8.1/30";
const TUN_V6: &str = "fd79:6169:6e01:8::1/126";
pub(crate) fn config(p: &Profile, n: &ProxyNode, kernel: &str) -> Result<Value, String> {
    bridge_config(p, n, kernel, ipv6_default().is_some())
}
pub(crate) fn bridge_config(
    p: &Profile,
    n: &ProxyNode,
    kernel: &str,
    dual: bool,
) -> Result<Value, String> {
    let mut local = json!({"tag":"dns-direct","type":"udp"});
    let host = if let Ok(ip) = p.dns.parse::<IpAddr>() {
        ip.to_string()
    } else {
        let text = if p.dns.contains("://") {
            p.dns.clone()
        } else {
            format!("udp://{}", p.dns)
        };
        let u = url::Url::parse(&text).map_err(|_| "DNS 格式无效")?;
        if !matches!(u.scheme(), "udp" | "tcp" | "https" | "tls" | "quic")
            || u.query().is_some()
            || u.fragment().is_some()
            || !u.username().is_empty()
            || u.password().is_some()
            || u.port() == Some(0)
        {
            return Err("DNS 格式无效".into());
        }
        local["type"] = json!(u.scheme());
        if let Some(port) = u.port() {
            local["server_port"] = json!(port)
        }
        if u.scheme() == "https" && u.path().len() > 1 {
            local["path"] = json!(u.path())
        }
        u.host_str()
            .ok_or("DNS 缺少主机")?
            .trim_matches(['[', ']'])
            .to_owned()
    };
    local["server"] = json!(host);
    let mut servers = vec![];
    if host.parse::<IpAddr>().is_err() {
        servers.push(json!({"type":"udp","tag":"dns-bootstrap","server":"223.5.5.5"}));
        local["domain_resolver"] = json!("dns-bootstrap");
    }
    servers.push(local);
    let china = p.bypass_china;
    let mut dns = Vec::new();
    if !dual {
        // Never hand clients IPv6 addresses when the bridge cannot route them.
        dns.push(json!({"query_type":["AAAA"],"action":"predefined","rcode":"NOERROR"}));
    }
    // The transport can change without replacing the TUN bridge. Only Rain's
    // own absolute engine paths are eligible, including a still draining core.
    let mut paths = Engine::ALL.map(|e| binary(e.file())).to_vec();
    let running = binary(kernel);
    if !paths.contains(&running) {
        paths.push(running);
    }
    let mut route = vec![json!({"process_path":paths,"action":"route","outbound":"direct"})];
    if n.server.parse::<IpAddr>().is_err() {
        dns.push(json!({"domain":[n.server],"server":"dns-direct"}));
    }
    // No machine-wide route exception for the first node's IP: a shared
    // host may serve unrelated clients long after the relay has switched.
    route.extend([
        json!({"action":"sniff"}),
        json!({"protocol":"dns","action":"hijack-dns"}),
    ]);
    crate::routing::dns(p, &mut dns);
    crate::routing::refresh_tls_targets(p, &mut route);
    servers.push(json!({"type":"https","tag":"dns-remote","server":"8.8.8.8","detour":"proxy"}));
    let mut outbounds = vec![
        json!({"type":"socks","tag":"proxy","server":"127.0.0.1","server_port":p.socks,"version":"5"}),
        json!({"type":"direct","tag":"direct"}),
    ];
    if let Some(port) = p.bridge_port {
        route.push(json!({"clash_mode":"rule","protocol":["http","tls","quic"],
            "domain_regex":[".+"],"outbound":"named"}));
        outbounds.push(json!({"type":"socks","tag":"named","server":"127.0.0.1","server_port":port,"version":"5"}));
    }

    let mut cfg = json!({"log":{"level":"warn"},"dns":{"servers":servers,"rules":dns,"final":"dns-remote"},
        "experimental":{"clash_api":{"default_mode":ROUTE_NAMES[p.route]}},
        "inbounds":[{"type":"tun","tag":"tun-in","interface_name":"Rain-TUN","address":[TUN_V4],"mtu":1500,"auto_route":true,"strict_route":true,"stack":"gvisor"}],
        "outbounds":outbounds,
        "route":{"rules":route,"final":"proxy","auto_detect_interface":true,"default_domain_resolver":"dns-direct"}});
    // Cover both fresh answers and addresses cached before takeover.
    // Do not relax strict routing or modify the physical adapter.
    if dual {
        cfg["inbounds"][0]["address"] = json!([TUN_V4, TUN_V6]);
    }
    if china {
        crate::geo::attach(&mut cfg, false)?
    }
    Ok(cfg)
}
#[cfg(test)]
const DNS_QUERY: &[u8] = b"\x52\x4e\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x03www\x07gstatic\x03com\x00\x00\x01\x00\x01";

// Read only the answer section matching the original A query. Compression pointers must
// refer back to a prior name; a partial RR or a CNAME alone is not readiness.
fn dns_name(packet: &[u8], offset: &mut usize) -> Option<Vec<u8>> {
    let mut cursor = *offset;
    let mut name = Vec::new();
    let mut next = None;
    for _ in 0..128 {
        let len = *packet.get(cursor)?;
        match len {
            0 => {
                *offset = next.unwrap_or(cursor + 1);
                return Some(name);
            }
            1..=63 => {
                let end = cursor + 1 + len as usize;
                name.extend_from_slice(packet.get(cursor..end)?);
                if name.len() > 254 {
                    return None;
                }
                cursor = end;
            }
            192..=255 => {
                let target = (usize::from(len & 63) << 8) | usize::from(*packet.get(cursor + 1)?);
                if !(12..cursor).contains(&target) {
                    return None;
                }
                next.get_or_insert(cursor + 2);
                cursor = target;
            }
            _ => return None,
        }
    }
    None
}

fn matches_dns_answer(bytes: &[u8], query: &[u8]) -> bool {
    if bytes.len() <= query.len()
        || bytes[..2] != query[..2]
        || bytes[2] & 0xfa != 0x80
        || bytes[3] & 15 != 0
        || bytes[4..6] != [0, 1]
        || !bytes[12..query.len()].eq_ignore_ascii_case(&query[12..])
    {
        return false;
    }
    let mut pos = query.len();
    let mut expected = query[12..pos - 5].to_vec();
    let mut found = false;
    for _ in 0..u16::from_be_bytes([bytes[6], bytes[7]]) {
        let Some(owner) = dns_name(bytes, &mut pos) else {
            return false;
        };
        let Some(header) = bytes.get(pos..pos + 10) else {
            return false;
        };
        pos += 10;
        let end = pos + usize::from(u16::from_be_bytes([header[8], header[9]]));
        let Some(data) = bytes.get(pos..end) else {
            return false;
        };
        if header[2..4] == [0, 1] && owner.eq_ignore_ascii_case(&expected) {
            match &header[..2] {
                [0, 1] if data.len() == 4 && data != [0; 4] => found = true,
                [0, 5] => {
                    let Some(alias) = dns_name(bytes, &mut pos) else {
                        return false;
                    };
                    if pos != end {
                        return false;
                    }
                    expected = alias;
                }
                _ => {}
            }
        }
        pos = end;
    }
    found
}

#[test]
fn bridge_requires_a_complete_ipv4_answer() {
    let dns_answer = |bytes: &[u8]| matches_dns_answer(bytes, DNS_QUERY);
    let mut packet = DNS_QUERY.to_vec();
    packet[2] = 0x81;
    packet[7] = 1;
    packet.extend_from_slice(&[192, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 1]);
    assert!(dns_answer(&packet));
    for end in 0..packet.len() {
        assert!(!dns_answer(&packet[..end]), "truncated after {end} bytes");
    }
    for (index, value) in [
        (2, 0x83),
        (3, 3),
        (7, 2),
        (DNS_QUERY.len() + 3, 28),
        (DNS_QUERY.len() + 1, 255),
    ] {
        let mut invalid = packet.clone();
        invalid[index] = value;
        assert!(!dns_answer(&invalid), "field at {index}");
    }
    // The address may be returned for an alias, using name compression.
    let mut alias = packet[..DNS_QUERY.len()].to_vec();
    alias.extend_from_slice(&[192, 12, 0, 5, 0, 1, 0, 0, 0, 60, 0, 4, 1, b'a', 192, 16]);
    assert!(!dns_answer(&alias));
    alias[7] = 2;
    alias.extend_from_slice(&[192, (DNS_QUERY.len() + 12) as u8]);
    alias.extend_from_slice(&packet[DNS_QUERY.len() + 2..]);
    assert!(dns_answer(&alias));
    alias[DNS_QUERY.len() + 17] = 12;
    assert!(!dns_answer(&alias));
    packet[13] = b'W';
    assert!(dns_answer(&packet));
}

// Check the resolvers needed by this route. A reply for a domestic
// host cannot confirm remote DNS even if Windows cached a usable address.
struct DnsGroup {
    queries: Vec<Vec<u8>>,
    sent: usize,
    answered: bool,
}
impl DnsGroup {
    fn prepare(checks: crate::probes::RouteChecks) -> [Self; 2] {
        let [proxy, direct] = checks.dns_hosts();
        [Self::new(proxy, 0x524e), Self::new(direct, 0x525e)]
    }
    fn new(hosts: Vec<&str>, first_id: u16) -> Self {
        let queries = hosts
            .into_iter()
            .enumerate()
            .map(|(index, host)| {
                let mut q = (first_id + index as u16).to_be_bytes().to_vec();
                q.extend_from_slice(&[1, 0, 0, 1, 0, 0, 0, 0, 0, 0]);
                for label in host.split('.') {
                    q.push(label.len() as u8);
                    q.extend_from_slice(label.as_bytes());
                }
                q.extend_from_slice(&[0, 0, 1, 0, 1]);
                q
            })
            .collect::<Vec<_>>();
        Self {
            answered: queries.is_empty(),
            queries,
            sent: 0,
        }
    }
    fn next(&mut self) -> Option<&[u8]> {
        if self.answered {
            return None;
        }
        let i = self.sent % self.queries.len();
        self.sent += 1;
        Some(&self.queries[i])
    }
    fn receive(&mut self, response: &[u8]) {
        // Accept late answers, but never a response for an unsent question.
        self.answered |= self
            .queries
            .iter()
            .take(self.sent)
            .any(|q| matches_dns_answer(response, q));
    }
}

fn dns_ready(
    addr: std::net::SocketAddr,
    checks: crate::probes::RouteChecks,
    until: Instant,
    stop: &AtomicBool,
    alive: &mut (impl FnMut() -> bool + ?Sized),
) -> std::io::Result<bool> {
    let s = std::net::UdpSocket::bind("0.0.0.0:0")?;
    s.connect(addr)?;
    let mut groups = DnsGroup::prepare(checks);
    let mut b = [0; 1024];
    // Keep the same source port for late replies. A short receive timeout is
    // only for cancellation; it must not trigger a fresh upstream DNS query.
    let mut next = Instant::now();
    let mut backoff = Duration::from_secs(1);
    while !stop.load(Ordering::Acquire) && Instant::now() < until && alive() {
        let now = Instant::now();
        if now >= next {
            for group in &mut groups {
                if let Some(query) = group.next() {
                    s.send(query)?;
                }
            }
            next = now + backoff;
            backoff *= 2;
        }
        let remaining = until.saturating_duration_since(now);
        if remaining.is_zero() {
            break;
        }
        s.set_read_timeout(Some(remaining.min(Duration::from_millis(80))))?;
        match s.recv(&mut b) {
            Ok(count) => {
                for group in &mut groups {
                    group.receive(&b[..count]);
                }
                if groups.iter().all(|g| g.answered) {
                    return Ok(true);
                }
            }
            Err(e)
                if matches!(
                    e.kind(),
                    std::io::ErrorKind::WouldBlock
                        | std::io::ErrorKind::TimedOut
                        | std::io::ErrorKind::Interrupted
                        | std::io::ErrorKind::ConnectionReset
                ) =>
            {
                continue;
            }
            Err(e) => return Err(e),
        }
    }
    Ok(false)
}

const READY_TIME: Duration = Duration::from_secs(8);
const HTTPS_RETRY: Duration = Duration::from_secs(4);
// Include the maximum bridge shutdown time in the owner's reply budget.
pub(crate) const START_TIMEOUT: Duration =
    Duration::from_secs(READY_TIME.as_secs() + HTTPS_RETRY.as_secs() + 5);

fn verify_bridge(
    stop: &AtomicBool,
    until: Instant,
    retry: Duration,
    (dns, checks): (std::net::SocketAddr, crate::probes::RouteChecks),
    alive: impl FnMut() -> bool,
    routed: impl Fn() -> bool,
    https: impl Fn(Instant) -> bool + Sync,
) -> Result<(), String> {
    verify_path(stop, until, retry, alive, routed, https, |alive| {
        dns_ready(dns, checks, until, stop, alive).unwrap_or(false)
    })
}

fn verify_path(
    stop: &AtomicBool,
    mut until: Instant,
    mut retry: Duration,
    mut alive: impl FnMut() -> bool,
    routed: impl Fn() -> bool,
    https: impl Fn(Instant) -> bool + Sync,
    mut dns: impl FnMut(&mut dyn FnMut() -> bool) -> bool,
) -> Result<(), String> {
    let mut failure = "TUN 路由未就绪";
    let mut rounds = 0;
    let mut due = Instant::now();
    let mut dns_valid = false;
    while !stop.load(Ordering::Acquire) && Instant::now() < until && alive() {
        if Instant::now() < due {
            std::thread::sleep(Duration::from_millis(20));
            continue;
        }
        if !routed() {
            dns_valid = false;
            failure = "TUN 路由未就绪";
        } else {
            rounds += 1;
            let (resolved, secure) = std::thread::scope(|scope| {
                let secure = scope.spawn(|| https(until));
                let resolved = dns_valid || dns(&mut alive);
                (resolved, secure.join().unwrap_or(false))
            });
            let route_ok = alive() && routed();
            dns_valid = resolved && route_ok;
            failure = match (resolved, secure) {
                _ if !route_ok => "TUN 路由未就绪",
                (true, true) if Instant::now() > until => "TUN 就绪验证超时",
                (true, true) if stop.load(Ordering::Acquire) => break,
                (true, true) => return Ok(()),
                (false, false) => "TUN DNS 和 HTTPS 验证失败",
                (false, true) => "TUN DNS 验证失败",
                (true, false) => "TUN HTTPS 验证失败",
            };
            // Windows can still be notifying applications about the new adapter
            // when the first HTTPS race starts. A stalled race used to spend the
            // entire deadline. Allow one fresh race only if DNS and the actual
            // routes are already valid. Never extend on bad DNS or a late success.
            if !secure
                && dns_valid
                && rounds < 3
                && !retry.is_zero()
                && until.saturating_duration_since(Instant::now()) < Duration::from_secs(2)
            {
                until += std::mem::take(&mut retry);
            }
            // Each HTTPS round already races up to three origins. A rejected
            // connection must not create a rapid loop of new curl processes.
            if rounds == 3 {
                break;
            }
            due = Instant::now() + Duration::from_millis(if rounds == 1 { 400 } else { 1200 });
        }
        std::thread::sleep(Duration::from_millis(20));
    }
    if stop.load(Ordering::Acquire) {
        Err("已取消".into())
    } else if !alive() {
        Err("TUN 桥接意外退出".into())
    } else {
        Err(format!("{failure}，已停止桥接"))
    }
}
use crate::kernel_process::KernelProcess;
const ROUTE_NAMES: [&str; 3] = ["rule", "global", "direct"];
struct DnsMode {
    port: u16,
    secret: String,
}
impl DnsMode {
    fn attach(cfg: &mut Value, stop: &AtomicBool) -> Result<Self, String> {
        use std::hash::BuildHasher;
        let socket = crate::ingress::private_listener(stop).map_err(|_| {
            if stop.load(Ordering::Acquire) {
                "已取消"
            } else {
                "无法分配可用的 TUN 控制端口"
            }
        })?;
        let port = socket.local_addr().map_err(|_| "无法读取 TUN 端口")?.port();
        let random = std::collections::hash_map::RandomState::new();
        let secret = format!(
            "{:016x}{:016x}",
            random.hash_one((port, Instant::now())),
            random.hash_one((std::process::id(), Instant::now()))
        );
        let api = &mut cfg["experimental"]["clash_api"];
        api["external_controller"] = json!(format!("127.0.0.1:{port}"));
        api["secret"] = json!(secret);
        Ok(Self { port, secret })
    }
    fn set(&self, route: usize) -> Result<(), String> {
        let mode = ROUTE_NAMES.get(route).ok_or("无效出站模式")?;
        let body = json!({"mode":mode}).to_string();
        let send = || -> std::io::Result<bool> {
            use std::io::Read;
            let timeout = Duration::from_millis(380);
            let (mut s, _) = crate::ingress::dial(self.port, timeout)?;
            s.set_read_timeout(Some(timeout))?;
            s.set_write_timeout(Some(timeout))?;
            write!(
                s,
                "PATCH /configs HTTP/1.1\r\nHost: 127.0.0.1:{}\r\nConnection: close\r\nAuthorization: Bearer {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\n\r\n{}",
                self.port,
                self.secret,
                body.len(),
                body
            )?;
            let mut reply = Vec::new();
            s.take(4096).read_to_end(&mut reply)?;
            Ok(reply.starts_with(b"HTTP/1.1 204 "))
        };
        if send().unwrap_or(false) {
            Ok(())
        } else {
            Err("TUN DNS 模式更新失败".into())
        }
    }
}
pub struct Bridge(KernelProcess, Option<DnsMode>, Option<u64>, bool);

pub(crate) fn adapter() -> Option<u64> {
    let mut id = 0u64;
    let alias: Vec<_> = "Rain-TUN\0".encode_utf16().collect();
    (unsafe { ConvertInterfaceAliasToLuid(alias.as_ptr(), &mut id) } == 0).then_some(id)
}
pub(crate) fn present() -> bool {
    adapter().is_some()
}
// A forced exit can leave only a non-present PnP alias. Wintun reclaims its
// own stale device on creation. A remembered index alone is not a live row.
pub(crate) fn assigned() -> bool {
    let Some(id) = adapter() else {
        return false;
    };
    use windows_sys::Win32::{
        Foundation::{ERROR_BUFFER_OVERFLOW, ERROR_NO_DATA},
        NetworkManagement::IpHelper::*,
    };
    // Enumerate actual protocol bindings, not a retained device instance.
    // Keep the allocation aligned while Windows fills in its linked list.
    let mut size = 15 * 1024u32;
    for _ in 0..3 {
        if size > 8 * 1024 * 1024 {
            return true;
        }
        let mut bytes = vec![0u64; (size as usize).div_ceil(8)];
        let mut row = bytes.as_mut_ptr().cast::<IP_ADAPTER_ADDRESSES_LH>();
        let flags = GAA_FLAG_SKIP_DNS_SERVER | GAA_FLAG_SKIP_MULTICAST | GAA_FLAG_SKIP_ANYCAST;
        match unsafe { GetAdaptersAddresses(0, flags, std::ptr::null(), row, &mut size) } {
            ERROR_BUFFER_OVERFLOW => continue,
            ERROR_NO_DATA => return false,
            0 => {}
            _ => return true,
        }
        while !row.is_null() {
            // SAFETY: a successful call populates Next pointers in bytes.
            unsafe {
                if (*row).Luid.Value == id {
                    return true;
                }
                row = (*row).Next;
            }
        }
        return false;
    }
    true
}
#[cfg(test)]
pub(crate) fn routes_ready() -> bool {
    routes_match(ipv6_default().is_some())
}

fn best_ipv6(index: u32, ip: [u16; 8]) -> bool {
    use windows_sys::Win32::{
        NetworkManagement::IpHelper::GetBestInterfaceEx,
        Networking::WinSock::{AF_INET6, IN6_ADDR, IN6_ADDR_0, SOCKADDR_IN6, SOCKADDR_IN6_0},
    };
    let addr = SOCKADDR_IN6 {
        sin6_family: AF_INET6,
        sin6_port: 0,
        sin6_flowinfo: 0,
        sin6_addr: IN6_ADDR {
            u: IN6_ADDR_0 {
                Byte: std::net::Ipv6Addr::from(ip).octets(),
            },
        },
        Anonymous: SOCKADDR_IN6_0 { sin6_scope_id: 0 },
    };
    let mut best = 0;
    // SAFETY: addr has the AF_INET6 layout with a network-order IPv6 address.
    unsafe { GetBestInterfaceEx((&raw const addr).cast(), &mut best) == 0 && best == index }
}
fn routes_match(dual: bool) -> bool {
    let Some(id) = adapter() else { return false };
    let mut index = 0;
    // Check both halves of the IPv4 default route, not just the local adapter.
    unsafe {
        ConvertInterfaceLuidToIndex(&id, &mut index) == 0
            && index != 0
            && [[1u8, 1, 1, 1], [208, 67, 222, 222]].iter().all(|ip| {
                let mut best = 0;
                GetBestInterface(u32::from_ne_bytes(*ip), &mut best) == 0 && best == index
            })
            && (!dual
                || (best_ipv6(index, [0x2001, 0x4860, 0x4860, 0, 0, 0, 0, 0x8888])
                    && best_ipv6(index, [0x2606, 0x4700, 0x4700, 0, 0, 0, 0, 0x1111])))
    }
}
#[link(name = "iphlpapi")]
unsafe extern "system" {
    fn ConvertInterfaceAliasToLuid(name: *const u16, id: *mut u64) -> u32;
    fn ConvertInterfaceLuidToIndex(id: *const u64, index: *mut u32) -> u32;
    fn GetBestInterface(dest: u32, index: *mut u32) -> u32;
}
impl Bridge {
    pub fn routed(&self) -> bool {
        routes_match(self.3)
    }
    pub fn change_route(&self, route: usize) -> Result<(), String> {
        self.1.as_ref().ok_or("TUN 控制接口未启动")?.set(route)
    }
    pub fn alive(&mut self) -> bool {
        unsafe {
            windows_sys::Win32::System::Threading::WaitForSingleObject(self.0.raw(), 0)
                == windows_sys::Win32::Foundation::WAIT_TIMEOUT
        }
    }
    pub fn prepare(
        p: &Profile,
        n: &ProxyNode,
        kernel: &str,
        stop: &AtomicBool,
    ) -> Result<Value, String> {
        if unsafe { windows_sys::Win32::UI::Shell::IsUserAnAdmin() } == 0 {
            return Err("TUN 需要管理员权限，请以管理员身份启动 Rain".into());
        }
        if stop.load(Ordering::Acquire) {
            return Err("已取消".into());
        }
        let cfg = config(p, n, kernel)?;
        crate::core::validate_until(Engine::SingBox, &cfg, Some(stop))?;
        Ok(cfg)
    }
    pub fn start(
        mut cfg: Value,
        checks: crate::probes::RouteChecks,
        stop: &AtomicBool,
    ) -> Result<Self, String> {
        if stop.load(Ordering::Acquire) {
            return Err("已取消".into());
        }
        if assigned() {
            return Err("Rain-TUN 已存在，未接管其他网卡".into());
        }

        let controller = DnsMode::attach(&mut cfg, stop)?;
        // Keep the controller token in memory only. Even a hard kill of
        // both Rain and the owner must leave no configuration in TEMP.
        let previous = adapter();
        let process = KernelProcess::start(Engine::SingBox, false, true, &cfg, Some(stop), None)
            .map_err(|_| "TUN 桥接启动失败")?;
        let dual = cfg["inbounds"][0]["address"]
            .as_array()
            .is_some_and(|v| v.iter().any(|a| a == TUN_V6));
        let mut bridge = Self(process, Some(controller), previous, dual);
        verify_bridge(
            stop,
            Instant::now() + READY_TIME,
            HTTPS_RETRY,
            (([172, 19, 8, 2], 53).into(), checks),
            || bridge.alive(),
            || routes_match(dual),
            |until| checks.tunnel(stop, until).is_ok(),
        )?;
        Ok(bridge)
    }
}
impl Drop for Bridge {
    fn drop(&mut self) {
        use windows_sys::Win32::System::Console::*;
        if !self.alive() {
            return;
        }
        let pid = self.0.id();
        let sent = unsafe {
            let own = AttachConsole(pid) != 0;
            let sent = pid != 0 && GenerateConsoleCtrlEvent(CTRL_BREAK_EVENT, pid) != 0;
            if own {
                FreeConsole();
            }
            sent
        };
        if sent {
            let start = Instant::now();
            while self.alive() && start.elapsed() < Duration::from_millis(1200) {
                std::thread::sleep(Duration::from_millis(20))
            }
        }
        if self.alive() {
            unsafe {
                windows_sys::Win32::System::Threading::TerminateProcess(self.0.raw(), 1);
            }
        }
        unsafe {
            windows_sys::Win32::System::Threading::WaitForSingleObject(self.0.raw(), 1500);
        }
        let start = Instant::now();
        while start.elapsed() < Duration::from_millis(900) && present() {
            // Some Windows builds remember a non-present alias indefinitely.
            // Only ignore it if it also predated this bridge and is unbound.
            if self.2.is_some() && adapter() == self.2 && !assigned() {
                break;
            }
            std::thread::sleep(Duration::from_millis(35))
        }
    }
}
#[cfg(test)]
#[test]
fn stalled_first_https_can_recover_only_with_good_dns_and_routes() {
    use std::sync::atomic::AtomicUsize;
    for (dns_ok, after_ok, want) in [
        (true, true, true),
        (false, true, false),
        (true, false, false),
    ] {
        let stop = AtomicBool::new(false);
        let https = AtomicUsize::new(0);
        let mut dns = 0usize;
        let read = AtomicUsize::new(0);
        let start = Instant::now();
        let base = start + Duration::from_millis(160);
        let extra = Duration::from_millis(850);
        let result = verify_path(
            &stop,
            base,
            extra,
            || true,
            || read.fetch_add(1, Ordering::SeqCst) == 0 || after_ok,
            |end| {
                let first = https.fetch_add(1, Ordering::SeqCst) == 0;
                if first {
                    assert_eq!(end, base);
                    std::thread::sleep(end.saturating_duration_since(Instant::now()));
                } else {
                    assert_eq!(end, base + extra);
                }
                !first
            },
            |_| {
                dns += 1;
                dns_ok
            },
        );
        assert_eq!(result.is_ok(), want);
        assert_eq!(dns, 1);
        assert_eq!(https.load(Ordering::SeqCst), if want { 2 } else { 1 });
    }
}
#[cfg(test)]
#[test]
fn offline_bridge_rechecks_route_and_does_not_accept_late_success() {
    use std::sync::atomic::AtomicUsize;
    let stop = AtomicBool::new(false);
    let route_read = AtomicUsize::new(0);
    let mut dns = 0;
    let start = Instant::now();
    let until = start + Duration::from_secs(3);
    verify_path(
        &stop,
        until,
        Duration::ZERO,
        || true,
        || route_read.fetch_add(1, Ordering::SeqCst) != 1,
        |_| true,
        |_| {
            dns += 1;
            true
        },
    )
    .unwrap();
    assert_eq!(dns, 2);
    assert!(route_read.load(Ordering::SeqCst) >= 4);
    let late = verify_path(
        &stop,
        Instant::now() + Duration::from_millis(50),
        Duration::from_secs(1),
        || true,
        || true,
        |_| {
            std::thread::sleep(Duration::from_millis(80));
            true
        },
        |_| true,
    );
    assert!(late.unwrap_err().contains("超时"));
    let cancelled = verify_path(
        &stop,
        until,
        Duration::ZERO,
        || true,
        || true,
        |_| {
            stop.store(true, Ordering::Release);
            true
        },
        |_| true,
    );
    assert_eq!(cancelled.unwrap_err(), "已取消");
}

#[cfg(test)]
#[test]
fn offline_bridge_does_not_skip_dns_or_https_under_retry() {
    let stop = AtomicBool::new(false);
    for (resolved, secure, expected) in [
        (false, true, "DNS"),
        (true, false, "HTTPS"),
        (false, false, "DNS 和 HTTPS"),
    ] {
        let mut calls = 0;
        let start = Instant::now();
        let outcome = verify_path(
            &stop,
            start + Duration::from_secs(4),
            Duration::ZERO,
            || true,
            || true,
            |_| secure,
            |_| {
                calls += 1;
                resolved
            },
        );
        assert!(outcome.unwrap_err().contains(expected));
        assert_eq!(calls, if resolved { 1 } else { 3 });
    }
}

#[cfg(test)]
#[test]
fn split_dns_rejects_crossed_and_unsent_answers_and_accepts_late_replies() {
    let answer = |query: &[u8]| {
        let mut r = query.to_vec();
        r[2] = 0x81;
        r[7] = 1;
        r.extend_from_slice(&[192, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 10]);
        r
    };
    let plan = crate::probes::RouteChecks::for_profile(&Profile::default());
    let [mut remote, mut direct] = DnsGroup::prepare(plan);
    let first = answer(remote.next().unwrap());
    let domestic = answer(direct.next().unwrap());
    assert_ne!(first[..2], domestic[..2]);
    direct.receive(&first);
    remote.receive(&domestic);
    assert!(!direct.answered && !remote.answered);
    let second = answer(&remote.queries[1]);
    remote.receive(&second);
    assert!(!remote.answered);
    direct.receive(&domestic);
    assert!(direct.answered && direct.next().is_none());
    remote.next().unwrap();
    remote.receive(&first);
    assert!(remote.answered && remote.next().is_none());
    for route in [1, 2] {
        let checks = crate::probes::RouteChecks::for_profile(&Profile {
            route,
            ..Default::default()
        });
        let [proxy, local] = DnsGroup::prepare(checks);
        assert_eq!((proxy.answered, local.answered), (route == 2, route == 1));
    }
}

#[cfg(test)]
fn fixture_dns(addr: std::net::SocketAddr) -> (std::net::SocketAddr, crate::probes::RouteChecks) {
    (
        addr,
        crate::probes::RouteChecks::for_profile(&Profile {
            route: 2,
            ..Default::default()
        }),
    )
}

#[cfg(test)]
#[test]
fn late_dns_survives_retransmission_and_delayed_routes() {
    for delay in [20, 700, 1650] {
        let socket = std::net::UdpSocket::bind("127.0.0.1:0").unwrap();
        socket
            .set_read_timeout(Some(Duration::from_secs(3)))
            .unwrap();
        let addr = socket.local_addr().unwrap();
        let start = Instant::now();
        let responder = std::thread::spawn(move || {
            let mut buf = [0; 512];
            let (size, peer) = socket.recv_from(&mut buf).unwrap();
            let routed = start.elapsed();
            std::thread::sleep(Duration::from_millis(delay));
            buf[2] = 129;
            buf[7] = 1;
            buf[size..size + 16]
                .copy_from_slice(&[192, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 1]);
            socket.send_to(&buf[..size + 16], peer).unwrap();
            socket.set_nonblocking(true).unwrap();
            let mut count = 1;
            while let Ok((_, addr)) = socket.recv_from(&mut buf) {
                assert_eq!(addr, peer);
                count += 1;
            }
            (routed, count)
        });
        let stop = AtomicBool::new(false);
        let result = verify_bridge(
            &stop,
            start + Duration::from_secs(3),
            Duration::ZERO,
            fixture_dns(addr),
            || true,
            || start.elapsed() >= Duration::from_millis(100),
            |_| {
                std::thread::sleep(Duration::from_millis(30));
                true
            },
        );
        let (route, count) = responder.join().unwrap();
        println!(
            "route={route:?}, dns={delay}ms, HTTPS=30ms, sent={count}, elapsed={:?}",
            start.elapsed()
        );
        assert!(result.is_ok() && route >= Duration::from_millis(100) && count <= 2);
    }
}

#[cfg(test)]
#[test]
fn fast_https_rejections_have_a_budget_and_do_not_repeat_good_dns() {
    let socket = std::net::UdpSocket::bind("127.0.0.1:0").unwrap();
    socket
        .set_read_timeout(Some(Duration::from_secs(3)))
        .unwrap();
    let addr = socket.local_addr().unwrap();
    let attempts = std::sync::atomic::AtomicUsize::new(0);
    let stop = AtomicBool::new(false);
    std::thread::scope(|scope| {
        let responder = scope.spawn(|| {
            let mut buf = [0; 512];
            let (n, peer) = socket.recv_from(&mut buf).unwrap();
            buf[2] = 129;
            buf[7] = 1;
            buf[n..n + 16].copy_from_slice(&[192, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 1]);
            socket.send_to(&buf[..n + 16], peer).unwrap();
        });
        let start = Instant::now();
        let result = verify_bridge(
            &stop,
            start + Duration::from_secs(5),
            Duration::ZERO,
            fixture_dns(addr),
            || true,
            || true,
            |_| {
                attempts.fetch_add(1, Ordering::Relaxed);
                false
            },
        );
        responder.join().unwrap();
        assert!(result.unwrap_err().contains("HTTPS"));
        assert_eq!(attempts.load(Ordering::Relaxed), 3);
        assert!(start.elapsed() >= Duration::from_millis(1600));
        socket.set_nonblocking(true).unwrap();
        assert!(socket.recv_from(&mut [0; 512]).is_err());
    });
}

#[cfg(test)]
#[test]
fn bridge_needs_routes_dns_and_https_and_honors_cancel() {
    let socket = std::net::UdpSocket::bind("127.0.0.1:0").unwrap();
    let addr = socket.local_addr().unwrap();
    let stop = AtomicBool::new(false);
    let deadline = || Instant::now() + Duration::from_millis(150);
    assert!(
        verify_bridge(
            &stop,
            deadline(),
            Duration::ZERO,
            fixture_dns(addr),
            || true,
            || false,
            |_| panic!()
        )
        .unwrap_err()
        .contains("路由")
    );
    assert!(
        verify_bridge(
            &stop,
            deadline(),
            Duration::ZERO,
            fixture_dns(addr),
            || true,
            || true,
            |_| true
        )
        .unwrap_err()
        .contains("DNS")
    );
    let started = Instant::now();
    let result = verify_bridge(
        &stop,
        deadline(),
        Duration::ZERO,
        fixture_dns(addr),
        || true,
        || true,
        |until| {
            std::thread::sleep(until.saturating_duration_since(Instant::now()));
            false
        },
    );
    assert!(result.unwrap_err().contains("HTTPS"));
    assert!(started.elapsed() < Duration::from_secs(1));
    let started = Instant::now();
    let result = verify_bridge(
        &stop,
        started + Duration::from_secs(8),
        HTTPS_RETRY,
        fixture_dns(addr),
        || true,
        || true,
        |_| {
            std::thread::sleep(Duration::from_millis(30));
            stop.store(true, Ordering::Release);
            false
        },
    );
    assert_eq!(result.unwrap_err(), "已取消");
    assert!(started.elapsed() < Duration::from_millis(500));
}

#[cfg(test)]
#[test]
fn address_families_follow_the_available_network() {
    let n = crate::parser::parse_share_links("socks5://192.0.2.8:8443", None, "").remove(0);
    for dual in [false, true] {
        let p = Profile {
            bypass_china: false,
            ..Default::default()
        };
        let cfg = bridge_config(&p, &n, "xray", dual).unwrap();
        let bound = &cfg["inbounds"][0];
        assert_eq!(bound["strict_route"], true);
        assert_eq!(bound["auto_route"], true);
        assert_eq!(bound["address"][0], "172.19.8.1/30");
        assert_eq!(
            bound["address"].as_array().unwrap().len(),
            if dual { 2 } else { 1 }
        );
        assert_eq!(bound["address"][1] == TUN_V6, dual);
        assert_ne!(
            cfg["dns"]["rules"]
                .as_array()
                .unwrap()
                .iter()
                .any(|v| v["query_type"] == json!(["AAAA"])),
            dual
        );
    }
}

#[cfg(test)]
#[test]
#[ignore = "requires bundled executable and rules; sing-box check only"]
fn bridge_configs() {
    let n =
        crate::parser::parse_share_links("hy2://secret@example.org:443?mport=443-499", None, "")
            .pop()
            .unwrap();
    for route in [0, 1, 2] {
        let p = Profile {
            route,
            ..Default::default()
        };
        for dual in [false, true] {
            let cfg = bridge_config(&p, &n, "xray", dual).unwrap();
            assert!(cfg["inbounds"][0].get("route_exclude_address").is_none());
            let paths = cfg["route"]["rules"][0]["process_path"].as_array().unwrap();
            assert!(
                Engine::ALL
                    .iter()
                    .all(|e| paths.contains(&json!(binary(e.file()))))
            );
            assert!(cfg["route"]["rule_set"].is_array());
            assert_eq!(
                cfg["experimental"]["clash_api"]["default_mode"],
                ROUTE_NAMES[route]
            );
            crate::core::validate(Engine::SingBox, &cfg).unwrap();
        }
    }
    crate::geo::compiled(true).unwrap();
    let invalid = Profile {
        dns: "unknown://invalid".into(),
        ..Profile::default()
    };
    assert!(config(&invalid, &n, "xray").is_err());
}

#[cfg(test)]
#[test]
fn cancelled_local_controller_does_not_publish_an_address() {
    let mut cfg = json!({});
    assert!(matches!(
        DnsMode::attach(&mut cfg, &AtomicBool::new(true))
            .err()
            .as_deref(),
        Some("已取消")
    ));
    assert_eq!(cfg, json!({}));
}

#[cfg(test)]
#[test]
#[ignore = "requires sing-box, isolated HTTP inbound; no TUN or system proxy"]
fn bridge_process_releases_port() {
    let p = crate::ingress::test_listener();
    let addr = p.local_addr().unwrap();
    let mut cfg = json!({"inbounds":[{"type":"http","listen":"127.0.0.1","listen_port":addr.port()}],"outbounds":[{"type":"direct"}]});
    let controller = DnsMode::attach(&mut cfg, &AtomicBool::new(false)).unwrap();
    let control_port = controller.port;
    assert_ne!(control_port, addr.port());
    drop(p);
    let previous = adapter();
    let mut bridge = Bridge(
        KernelProcess::start(Engine::SingBox, false, true, &cfg, None, None).unwrap(),
        Some(controller),
        previous,
        false,
    );
    let start = Instant::now();
    while start.elapsed() < Duration::from_secs(4)
        && bridge.alive()
        && crate::ingress::dial(addr.port(), Duration::from_millis(300)).is_err()
    {
        std::thread::sleep(Duration::from_millis(30))
    }
    assert!(
        bridge.alive() && crate::ingress::dial(addr.port(), Duration::from_millis(300)).is_ok()
    );
    for route in [1, 2, 0] {
        bridge.change_route(route).unwrap();
    }
    drop(bridge);
    assert!(std::net::TcpListener::bind(addr).is_ok());
    assert!(std::net::TcpListener::bind(("127.0.0.1", control_port)).is_ok());
}
