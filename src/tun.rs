use crate::{core::binary, engine::Engine, model::Profile, parser::ProxyNode};
use serde_json::{Value, json};
use std::{
    io::Write,
    net::IpAddr,
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};
fn config(p: &Profile, n: &ProxyNode, kernel: &str) -> Result<Value, String> {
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
    let mut dns = vec![json!({"query_type":["AAAA"],"action":"predefined","rcode":"NOERROR"})];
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
    dns.push(json!({"clash_mode":"direct","server":"dns-direct"}));
    if china {
        dns.push(json!({"clash_mode":"rule","rule_set":["rain-cn"],"server":"dns-direct"}));
    }
    {
        servers
            .push(json!({"type":"https","tag":"dns-remote","server":"8.8.8.8","detour":"proxy"}));
        dns.extend([json!({"domain_suffix":["local","lan","home.arpa","home","corp","intranet","internal","localdomain","msftconnecttest.com","msftncsi.com"],"server":"dns-direct"}),
        json!({"query_type":["HTTPS","SVCB"],"server":"dns-direct"}),json!({"domain_regex":["^[^.]+$"],"server":"dns-direct"}),json!({"query_type":["A"],"server":"dns-remote"})]);
    }

    let mut cfg = json!({"log":{"level":"warn"},"dns":{"servers":servers,"rules":dns,"final":"dns-remote"},
        "experimental":{"clash_api":{"default_mode":ROUTE_NAMES[p.route]}},
        "inbounds":[{"type":"tun","tag":"tun-in","interface_name":"Rain-TUN","address":["172.19.8.1/30"],"mtu":1500,"auto_route":true,"strict_route":true,"stack":"gvisor"}],
        "outbounds":[{"type":"socks","tag":"proxy","server":"127.0.0.1","server_port":p.socks,"version":"5"},{"type":"direct","tag":"direct"}],
        "route":{"rules":route,"final":"proxy","auto_detect_interface":true,"default_domain_resolver":"dns-direct"}});
    if china {
        crate::geo::attach(&mut cfg, false)?
    }
    Ok(cfg)
}
fn dns_ready() -> std::io::Result<bool> {
    let s = std::net::UdpSocket::bind("0.0.0.0:0")?;
    s.connect("172.19.8.2:53")?;
    s.set_read_timeout(Some(Duration::from_millis(500)))?;
    let query=b"\x52\x4e\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x03www\x07gstatic\x03com\x00\x00\x01\x00\x01";
    s.send(query)?;
    let mut b = [0; 1024];
    let count = s.recv(&mut b)?;
    Ok(count > query.len()
        && b[..2] == query[..2]
        && b[2] & 128 != 0
        && b[3] & 15 == 0
        && (b[6] != 0 || b[7] > 0))
}
use crate::kernel_process::KernelProcess;
const ROUTE_NAMES: [&str; 3] = ["rule", "global", "direct"];
struct DnsMode {
    port: u16,
    secret: String,
}
impl DnsMode {
    fn attach(cfg: &mut Value) -> Result<Self, String> {
        use std::hash::BuildHasher;
        let socket =
            std::net::TcpListener::bind("127.0.0.1:0").map_err(|_| "无法分配 TUN 控制端口")?;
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
            let mut s =
                std::net::TcpStream::connect_timeout(&([127, 0, 0, 1], self.port).into(), timeout)?;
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
pub struct Bridge(KernelProcess, Option<DnsMode>, Option<u64>);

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
pub(crate) fn routes_ready() -> bool {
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
    }
}
#[link(name = "iphlpapi")]
unsafe extern "system" {
    fn ConvertInterfaceAliasToLuid(name: *const u16, id: *mut u64) -> u32;
    fn ConvertInterfaceLuidToIndex(id: *const u64, index: *mut u32) -> u32;
    fn GetBestInterface(dest: u32, index: *mut u32) -> u32;
}
impl Bridge {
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
    pub fn start(mut cfg: Value, stop: &AtomicBool) -> Result<Self, String> {
        if stop.load(Ordering::Acquire) {
            return Err("已取消".into());
        }
        if assigned() {
            return Err("Rain-TUN 已存在，未接管其他网卡".into());
        }

        let controller = DnsMode::attach(&mut cfg)?;
        // Keep the controller token in memory only. Even a hard kill of
        // both Rain and the owner must leave no configuration in TEMP.
        let previous = adapter();
        let process = KernelProcess::start(Engine::SingBox, false, true, &cfg, Some(stop), None)
            .map_err(|_| "TUN 桥接启动失败")?;
        let mut bridge = Self(process, Some(controller), previous);
        let start = Instant::now();
        while !stop.load(Ordering::Acquire)
            && bridge.alive()
            && start.elapsed() < Duration::from_secs(8)
        {
            if routes_ready() {
                let until = start + Duration::from_secs(8);
                let healthy = std::thread::scope(|scope| {
                    let https = scope.spawn(|| crate::probes::ready_until(0, stop, until));
                    let mut dns = false;
                    while !stop.load(Ordering::Acquire) && Instant::now() < until && bridge.alive()
                    {
                        if dns_ready().unwrap_or(false) {
                            dns = true;
                            break;
                        }
                        std::thread::sleep(Duration::from_millis(25));
                    }
                    https.join().is_ok_and(|v| v.is_ok()) && dns
                });
                if healthy && !stop.load(Ordering::Acquire) && routes_ready() && bridge.alive() {
                    return Ok(bridge);
                }
            }
            std::thread::sleep(Duration::from_millis(20))
        }
        Err("TUN 未通过网卡、DNS 和 HTTPS 验证，已停止桥接".into())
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
        let cfg = config(&p, &n, "xray").unwrap();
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
    crate::geo::compiled(true).unwrap();
    let invalid = Profile {
        dns: "unknown://invalid".into(),
        ..Profile::default()
    };
    assert!(config(&invalid, &n, "xray").is_err());
}

#[cfg(test)]
#[test]
#[ignore = "requires sing-box, isolated HTTP inbound; no TUN or system proxy"]
fn bridge_process_releases_port() {
    let p = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let addr = p.local_addr().unwrap();
    let cfg = json!({"inbounds":[{"type":"http","listen":"127.0.0.1","listen_port":addr.port()}],"outbounds":[{"type":"direct"}]});
    drop(p);
    let previous = adapter();
    let mut bridge = Bridge(
        KernelProcess::start(Engine::SingBox, false, true, &cfg, None, None).unwrap(),
        None,
        previous,
    );
    let start = Instant::now();
    while start.elapsed() < Duration::from_secs(4)
        && bridge.alive()
        && std::net::TcpStream::connect(addr).is_err()
    {
        std::thread::sleep(Duration::from_millis(30))
    }
    assert!(bridge.alive() && std::net::TcpStream::connect(addr).is_ok());
    drop(bridge);
    assert!(std::net::TcpListener::bind(addr).is_ok());
}
