//! One policy for both cores and the DNS side of the TUN bridge.
//! Never assign a domain to an IP based on a previous connection.
use crate::{engine::Engine, model::Profile};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};
use std::{collections::BTreeMap, net::IpAddr};

const LOCAL_IPS: &[&str] = &[
    "0.0.0.0/8",
    "10.0.0.0/8",
    "127.0.0.0/8",
    "169.254.0.0/16",
    "172.16.0.0/12",
    "192.168.0.0/16",
    "224.0.0.0/4",
    "255.255.255.255/32",
    "::/128",
    "::1/128",
    "fc00::/7",
    "fe80::/10",
    "ff00::/8",
];
const LOCAL_SUFFIX: &[&str] = &[
    "localhost",
    "local",
    "lan",
    "home.arpa",
    "home",
    "corp",
    "intranet",
    "internal",
    "localdomain",
];
const WINDOWS: &[&str] = &["msftconnecttest.com", "msftncsi.com"];
// The international TapTap service and Steam's global CM/CDN pools must
// not inherit a direct rule from a regional host.
const CN_EXACT: &[&str] = &["www.taptap.com", "alibaba.cdn.steampipe.steamcontent.com"];
pub(crate) const MAX_OVERRIDES: usize = 256;

#[derive(Clone, Copy, Debug, Eq, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "lowercase")]
pub(crate) enum Path {
    Direct,
    Proxy,
}
impl Path {
    fn tag(self) -> &'static str {
        match self {
            Self::Direct => "direct",
            Self::Proxy => "proxy",
        }
    }
    pub(crate) fn label(self) -> &'static str {
        match self {
            Self::Direct => "直连",
            Self::Proxy => "代理",
        }
    }
    fn resolver(self) -> &'static str {
        match self {
            Self::Direct => "dns-direct",
            Self::Proxy => "dns-remote",
        }
    }
}

pub(crate) type Overrides = BTreeMap<String, Path>;
fn suffix(host: &str, list: &[&str]) -> bool {
    list.iter()
        .any(|&d| host == d || host.strip_suffix(d).is_some_and(|v| v.ends_with('.')))
}
pub(crate) fn local_domain(host: &str) -> bool {
    !host.contains('.') || suffix(host, LOCAL_SUFFIX)
}
pub(crate) fn domain(raw: &str) -> Result<String, &'static str> {
    let text = raw.trim();
    let name = text.strip_suffix('.').unwrap_or(text);
    if name.is_empty()
        || name.len() > 1024
        || name.contains(['/', '\\', '%', '@', ':', '?', '#', '*'])
        || name.chars().any(|c| c.is_whitespace() || c.is_control())
    {
        return Err("只填域名，不含协议、端口或路径");
    }
    let Ok(url::Host::Domain(host)) = url::Host::parse(name) else {
        return Err("请输入有效域名");
    };
    if host.len() > 253
        || host.split('.').any(|label| {
            label.is_empty()
                || label.len() > 63
                || label.starts_with('-')
                || label.ends_with('-')
                || !label
                    .bytes()
                    .all(|c| c.is_ascii_alphanumeric() || c == b'-')
        })
    {
        return Err("域名格式无效");
    }
    Ok(host.to_ascii_lowercase())
}
pub(crate) fn normalize(overrides: &mut Overrides) {
    if overrides.is_empty() {
        return;
    }
    *overrides = std::mem::take(overrides)
        .into_iter()
        .filter_map(|(name, path)| {
            let name = domain(&name).ok()?;
            (!local_domain(&name)).then_some((name, path))
        })
        .take(MAX_OVERRIDES)
        .collect();
}

// Exact user choices come before the curated direct list and geographic
// databases. Protect loopback and LAN in every public mode. The private
// health-check listener deliberately tests only the selected node.
fn selected(p: &Profile, path: Path) -> Vec<&str> {
    p.route_overrides
        .iter()
        .filter_map(|(d, &choice)| (choice == path).then_some(d.as_str()))
        .collect()
}
fn exact_forms(hosts: &[&str]) -> Vec<String> {
    hosts
        .iter()
        .flat_map(|v| [(*v).to_owned(), format!("{v}.")])
        .collect()
}
fn x_domains(hosts: &[&str], prefix: &str) -> Vec<String> {
    exact_forms(hosts)
        .into_iter()
        .map(|host| format!("{prefix}:{host}"))
        .collect()
}
pub(crate) fn wireguard_routes(engine: Engine, cfg: &mut Value, ranges: &[String]) {
    if ranges.is_empty() {
        return;
    }
    let (key, rule) = match engine {
        Engine::Xray => (
            "routing",
            json!({"type":"field","ip":ranges,"outboundTag":"proxy"}),
        ),
        Engine::SingBox => ("route", json!({"ip_cidr":ranges,"outbound":"proxy"})),
    };
    // The forced health listener comes first, followed by any explicit
    // private peer subnet. LAN protection still covers every other address.
    cfg[key]["rules"].as_array_mut().unwrap().insert(1, rule);
}
pub(crate) fn xray(p: &Profile) -> Vec<Value> {
    let mut rules = vec![json!({"type":"field","inboundTag":["probe"],"outboundTag":"proxy"})];
    if p.route == 2 {
        rules.push(json!({"type":"field","network":"tcp,udp","outboundTag":"direct"}));
        return rules;
    }
    let mut local = x_domains(LOCAL_SUFFIX, "domain");
    local.push("regexp:^[^.]+[.]?$".into());
    rules.extend([
        json!({"type":"field","ip":LOCAL_IPS,"outboundTag":"direct"}),
        json!({"type":"field","domain":local,"outboundTag":"direct"}),
    ]);
    if p.route == 0 {
        for path in [Path::Proxy, Path::Direct] {
            let names = selected(p, path);
            if !names.is_empty() {
                rules.push(json!({"type":"field","domain":x_domains(&names,"full"),"outboundTag":path.tag()}));
            }
        }
        let mut named = x_domains(WINDOWS, "domain");
        if p.bypass_china {
            named.extend(x_domains(CN_EXACT, "full"));
            named.push("geosite:cn".into());
        }
        rules.push(json!({"type":"field","domain":named,"outboundTag":"direct"}));
        if p.bypass_china {
            // With routeOnly an IP can coexist with its TLS name. Once a
            // name is available, an unrelated CDN address cannot override it.
            rules.push(json!({"type":"field","domain":["regexp:.+"],"outboundTag":"proxy"}));
            rules.push(json!({"type":"field","ip":["geoip:cn"],"outboundTag":"direct"}));
        }
    }
    rules
}
pub(crate) fn sing(p: &Profile) -> Vec<Value> {
    let mut rules = vec![json!({"inbound":["probe"],"outbound":"proxy"})];
    if p.route == 2 {
        return rules;
    }
    rules.extend([
        json!({"ip_cidr":LOCAL_IPS,"outbound":"direct"}),
        json!({"domain_suffix":exact_forms(LOCAL_SUFFIX),"domain_regex":["^[^.]+[.]?$"],"outbound":"direct"}),
    ]);
    if p.route == 0 {
        for path in [Path::Proxy, Path::Direct] {
            let names = selected(p, path);
            if !names.is_empty() {
                rules.push(json!({"domain":exact_forms(&names),"outbound":path.tag()}));
            }
        }
        rules.push(json!({"domain_suffix":exact_forms(WINDOWS),"outbound":"direct"}));
        if p.bypass_china {
            rules.push(json!({"domain":exact_forms(CN_EXACT),"outbound":"direct"}));
        }
    }
    rules
}

pub(crate) fn finish_sing(cfg: &mut Value) -> Result<(), String> {
    crate::geo::attach(cfg, true)?;
    sing_china_rules(cfg);
    Ok(())
}

pub(crate) fn sing_china_rules(cfg: &mut Value) {
    cfg["route"]["rules"].as_array_mut().unwrap().extend([
        json!({"rule_set":["rain-cn"],"outbound":"direct"}),
        json!({"domain_regex":[".+"],"outbound":"proxy"}),
        json!({"rule_set":["rain-cn-ip"],"outbound":"direct"}),
    ]);
}

pub(crate) fn dns(p: &Profile, rules: &mut Vec<Value>) {
    rules.extend([
        json!({"domain_suffix":LOCAL_SUFFIX,"domain_regex":["^[^.]+$"],"server":"dns-direct"}),
        json!({"clash_mode":"direct","server":"dns-direct"}),
    ]);
    for path in [Path::Proxy, Path::Direct] {
        let names = selected(p, path);
        if !names.is_empty() {
            rules.push(json!({"clash_mode":"rule","domain":names,"server":path.resolver()}));
        }
    }
    rules.push(json!({"clash_mode":"rule","domain_suffix":WINDOWS,"server":"dns-direct"}));
    if p.bypass_china {
        rules.push(json!({"clash_mode":"rule","domain":CN_EXACT,"server":"dns-direct"}));
        rules.push(json!({"clash_mode":"rule","rule_set":["rain-cn"],"server":"dns-direct"}));
    }
}

// These exact hosts failed with addresses obtained before takeover but
// succeeded by name on both cores. Do not generalize to entire CDNs.
const REFRESH_TLS: &[&str] = &[
    "steamcommunity.com",
    "www.steamcommunity.com",
    "www.google.com",
    "www.google.com.hk",
    "www.bing.com",
    "www.youtube.com",
    "www.wikipedia.org",
    "en.wikipedia.org",
    "zh.wikipedia.org",
    "discord.com",
    "x.com",
    "www.reddit.com",
    "www.instagram.com",
    "www.facebook.com",
    "www.twitch.tv",
    "www.netflix.com",
];

// Send the matching DNS name to the main SOCKS entry without touching
// the TLS stream or port. No reverse lookups or shared IP-to-host cache.
pub(crate) fn refresh_tls_targets(p: &Profile, rules: &mut Vec<Value>) {
    let mut exempt = LOCAL_IPS.to_vec();
    exempt.extend([
        "100.64.0.0/10",
        "192.0.0.0/24",
        "192.0.2.0/24",
        "198.18.0.0/15",
        "198.51.100.0/24",
        "203.0.113.0/24",
        "240.0.0.0/4",
        "2001:db8::/32",
    ]);
    let mut refresh = |name: &str, mode: &str| {
        let mut target = json!({
            "clash_mode":mode,"network":"tcp","protocol":"tls","port":443,"domain":[name]
        });
        // Both tests could reach the IPv4 endpoint directly through the node.
        // Only the IPv6 target failed, even after a fresh DNS lookup.
        if name == "www.netflix.com"
            && !(mode == "rule" && p.route_overrides.get(name) == Some(&Path::Proxy))
        {
            target["ip_version"] = json!(6);
        }
        rules.push(json!({
            "type":"logical", "mode":"and",
            "rules":[
                target,
                {"ip_cidr":exempt,"invert":true}
            ],
            "action":"route", "outbound":"proxy", "override_address":name
        }));
    };
    // The same bridge survives live mode changes. Only the rule mode
    // uses custom choices. A direct choice always wins in that mode.
    for &host in REFRESH_TLS {
        refresh(host, "global");
        if p.route_overrides.get(host) != Some(&Path::Direct) {
            refresh(host, "rule");
        }
    }
    for host in selected(p, Path::Proxy) {
        if !REFRESH_TLS.contains(&host) {
            refresh(host, "rule");
        }
    }
}

// Only TUN flows with a name observed in this very handshake reach this
// inbound. Ordinary SOCKS callers may intentionally send another SNI, or
// expect the server to speak first. Do not sniff or delay those callers.
pub(crate) fn named_inbound(engine: Engine, cfg: &mut Value, port: u16) {
    let inbound = match engine {
        Engine::SingBox => {
            cfg["route"]["rules"].as_array_mut().unwrap().insert(2,
                json!({"inbound":["tun-named"],"action":"sniff","sniffer":["http","tls","quic"],"timeout":"200ms"}));
            json!({"type":"socks","tag":"tun-named","listen":"127.0.0.1","listen_port":port})
        }
        Engine::Xray => {
            json!({"tag":"tun-named","listen":"127.0.0.1","port":port,"protocol":"socks",
            "settings":{"udp":true},"sniffing":{"enabled":true,"destOverride":["http","tls","quic"],"routeOnly":true}})
        }
    };
    cfg["inbounds"].as_array_mut().unwrap().push(inbound);
}

pub(crate) fn local_ip(ip: IpAddr) -> bool {
    let ip = ip.to_canonical();
    LOCAL_IPS.iter().any(|cidr| contains(ip, cidr))
}
fn contains(ip: IpAddr, cidr: &str) -> bool {
    let Some((address, bits)) = cidr.split_once('/') else {
        return false;
    };
    let Ok(bits) = bits.parse::<u32>() else {
        return false;
    };
    let Ok(address) = address.parse::<IpAddr>() else {
        return false;
    };
    match (ip, address) {
        (IpAddr::V4(a), IpAddr::V4(b)) => (u32::from(a) ^ u32::from(b)).leading_zeros() >= bits,
        (IpAddr::V6(a), IpAddr::V6(b)) => (u128::from(a) ^ u128::from(b)).leading_zeros() >= bits,
        _ => false,
    }
}

// This is a prediction for an explicitly supplied name/address, not a claim
// about which local port an application actually used. Never resolve the
// input or send the user's search to a remote service.
type Verdict = Result<(Path, &'static str), &'static str>;
fn database_match(name: &str, ip: bool) -> Result<bool, &'static str> {
    use std::{
        io::Read,
        os::windows::process::CommandExt,
        process::{Command, Stdio},
        time::{Duration, Instant},
    };
    let _hold = crate::kernels::Running::reserve(Engine::SingBox);
    let rules =
        crate::geo::compiled(ip).map_err(|_| "国内规则不可用，请检查 sing-box 和规则文件")?;
    let mut child = Command::new(crate::core::binary("sing-box"))
        .args(["--disable-color", "rule-set", "match", "--format", "binary"])
        .arg(rules)
        .arg(name)
        .creation_flags(0x08000000)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|_| "无法启动本地规则查询")?;
    crate::win32::track_child(&mut child).map_err(|_| "规则查询未能启动")?;
    let start = Instant::now();
    loop {
        match child.try_wait() {
            Ok(Some(code)) if code.success() => {
                let mut bytes = Vec::new();
                child
                    .stderr
                    .take()
                    .unwrap()
                    .take(4096)
                    .read_to_end(&mut bytes)
                    .map_err(|_| "未能读取规则结果")?;
                if bytes.is_empty() {
                    return Ok(false);
                }
                if bytes.starts_with(b"match rules.") {
                    return Ok(true);
                }
                return Err("无法识别本机规则查询结果");
            }
            Ok(Some(_)) => return Err("规则文件或查询格式不受支持"),
            Ok(None) if start.elapsed() < Duration::from_secs(4) => {
                std::thread::sleep(Duration::from_millis(20))
            }
            _ => break,
        }
    }
    let _ = child.kill();
    let _ = child.wait();
    Err("查询超时，请稍后重试")
}
#[cfg(test)]
fn explain(p: &Profile, input: &str) -> Verdict {
    explain_with_peer(p, input, &[])
}
fn explain_with_peer(p: &Profile, input: &str, ranges: &[String]) -> Verdict {
    let raw = input.trim();
    let address = raw.parse::<IpAddr>().ok().map(|x| x.to_canonical());
    let host = if let Some(ip) = address {
        ip.to_string()
    } else {
        domain(raw)?
    };
    if p.route == 2 {
        return Ok((Path::Direct, "全部直连模式"));
    }
    if address.is_some_and(|ip| ranges.iter().any(|cidr| contains(ip, cidr))) {
        return Ok((Path::Proxy, "WireGuard 指定的私网"));
    }
    if address.map_or_else(|| local_domain(&host), local_ip) {
        return Ok((Path::Direct, "本机或局域网"));
    }
    if p.route == 1 {
        return Ok((Path::Proxy, "全局代理模式"));
    }
    if address.is_none() {
        if let Some(&path) = p.route_overrides.get(&host) {
            return Ok((path, "自定义精确域名"));
        }
        if suffix(&host, WINDOWS) {
            return Ok((Path::Direct, "Windows 联网检测"));
        }
        if p.bypass_china && CN_EXACT.contains(&host.as_str()) {
            return Ok((Path::Direct, "国内服务精确例外"));
        }
    }
    if !p.bypass_china {
        return Ok((Path::Proxy, "已关闭绕过国内"));
    }
    if database_match(&host, address.is_some())? {
        return Ok((
            Path::Direct,
            if address.is_some() {
                "国内 IP 规则"
            } else {
                "国内域名规则"
            },
        ));
    }
    Ok((
        Path::Proxy,
        if address.is_some() {
            "IP 未命中国内规则"
        } else {
            "域名未命中国内规则"
        },
    ))
}

#[derive(Default)]
pub(crate) struct Editor {
    input: String,
    output: String,
    revision: u64,
    task: Option<(u64, std::thread::JoinHandle<Verdict>)>,
}
impl Editor {
    pub(crate) fn clear(&mut self) {
        self.input.clear();
        self.invalidate();
    }
    pub(crate) fn invalidate(&mut self) {
        self.revision = self.revision.wrapping_add(1);
        self.output.clear();
    }
    fn update(&mut self, p: &mut Profile, choice: Option<Path>) -> bool {
        let host = match domain(&self.input) {
            Ok(s) if !local_domain(&s) => s,
            _ => {
                self.output = "请填写完整公网域名，不能覆盖本机或局域网名称".into();
                return false;
            }
        };
        if choice.is_some()
            && !p.route_overrides.contains_key(&host)
            && p.route_overrides.len() >= MAX_OVERRIDES
        {
            self.output = format!("最多保存 {MAX_OVERRIDES} 条，请先移除不用的规则");
            return false;
        }
        self.invalidate();
        if let Some(path) = choice {
            p.route_overrides.insert(host, path);
            self.output = match path {
                Path::Proxy => "已指定代理，TUN 识别到这个网站的 HTTPS 连接时会优先使用域名",
                Path::Direct => "已指定直连，仅匹配这个域名",
            }
            .to_owned();
        } else {
            p.route_overrides.remove(&host);
            self.output = "已恢复自动分流".into();
        }
        true
    }
    fn poll(&mut self, ctx: &egui::Context) {
        if let Some((_, task)) = &self.task {
            if !task.is_finished() {
                ctx.request_repaint_after(std::time::Duration::from_millis(70));
                return;
            }
            let (revision, done) = self.task.take().unwrap();
            let answer = done.join().unwrap_or(Err("查询已停止"));
            if revision == self.revision {
                self.output = match answer {
                    Ok((path, why)) => format!("预计{} · {why}", path.label()),
                    Err(msg) => msg.to_owned(),
                };
            }
        }
    }
}
impl crate::app::RainApp {
    pub(crate) fn routing_dialog(&mut self, ui: &mut egui::Ui, g: &crate::glass::Glass) {
        use crate::glass::*;
        use egui::{Align, Align2};
        let line = row(ui, 34.);
        g.text(ui, at(line, 0., 0., 260., 34.), "绕过国内", 14.);
        let editor = &mut self.rule_editor;
        editor.poll(ui.ctx());
        if g.switch_input(
            ui,
            "bypass-cn",
            right(line, 0., 0., 54., 34.),
            self.p.bypass_china,
            !self.readonly,
        ) {
            self.p.bypass_china = !self.p.bypass_china;
            self.dirty = true;
            editor.invalidate();
        }
        if self.p.route != 0 {
            let line = row(ui, 22.);
            g.sub(ui, line, "当前未使用规则分流");
        }
        let line = row(ui, 36.);
        let response = field(
            g,
            ui,
            at(line, 0., 0., line.width() - 104., 36.),
            &mut editor.input,
            "域名或 IP",
            Align::Min,
        );
        if response.changed() {
            editor.invalidate();
        }
        if (g.button(
            ui,
            "lookup-route",
            right(line, 0., 0., 94., 36.),
            "查路径",
            true,
        ) || response.lost_focus() && ui.input(|i| i.key_pressed(egui::Key::Enter)))
            && editor.task.is_none()
        {
            let raw = editor.input.clone();
            let p = self.p.session();
            let ranges = self
                .p
                .current()
                .filter(|n| n.proto == "WireGuard")
                .and_then(|n| crate::wireguard::WireGuard::parse(&n.link).ok())
                .map(|wg| wg.private_routes())
                .unwrap_or_default();
            editor.output = "正在查询本机规则…".into();
            editor.task = Some((
                editor.revision,
                std::thread::spawn(move || explain_with_peer(&p, &raw, &ranges)),
            ));
            ui.ctx().request_repaint();
        }
        if !editor.output.is_empty() {
            let line = row(ui, 28.);
            fit(ui, line, &editor.output, 13., g.ink, Align2::LEFT_CENTER);
        }
        let line = row(ui, 34.);
        for (i, (label, path)) in [
            ("指定直连", Some(Path::Direct)),
            ("指定代理", Some(Path::Proxy)),
            ("恢复自动", None),
        ]
        .into_iter()
        .enumerate()
        {
            if g.button(ui, ("rule-choice", i), tile(line, i, 3, 10.), label, false)
                && !self.readonly
            {
                self.dirty |= editor.update(&mut self.p, path);
            }
        }
        let line = row(ui, 22.);
        g.text(
            ui,
            line,
            format!("精确域名 · {} 条", self.p.route_overrides.len()),
            13.,
        );
        let mut remove = None;
        egui::ScrollArea::vertical()
            .id_salt("custom-routes")
            .max_height(126.)
            .auto_shrink([false, false])
            .show(ui, |ui| {
                if self.p.route_overrides.is_empty() {
                    let r = row(ui, 48.);
                    g.mid(ui, r, "暂无自定义规则", g.muted);
                }
                for (name, path) in &self.p.route_overrides {
                    let r = row(ui, 32.);
                    let text = at(r, 0., 0., r.width() - 154., 32.);
                    fit(ui, text, name, 13., g.ink, Align2::LEFT_CENTER);
                    if ui
                        .interact(
                            text,
                            ui.id().with(("show-route", name)),
                            egui::Sense::click(),
                        )
                        .on_hover_text(name)
                        .on_hover_cursor(egui::CursorIcon::PointingHand)
                        .clicked()
                    {
                        editor.input.clone_from(name);
                        editor.invalidate();
                    }
                    g.mid(ui, right(r, 82., 0., 66., 32.), path.label(), g.muted);
                    if g.button(
                        ui,
                        ("delete-route", name),
                        right(r, 0., 0., 74., 32.),
                        "移除",
                        false,
                    ) && !self.readonly
                    {
                        remove = Some(name.clone());
                    }
                }
            });
        if let Some(key) = remove {
            self.p.route_overrides.remove(&key);
            self.dirty = true;
            editor.invalidate();
        }
        if self.p.rules_pending() {
            let r = row(ui, 34.);
            g.sub(ui, at(r, 0., 0., r.width() - 120., 34.), "重连后生效");
            if g.button(
                ui,
                "reconnect-rules",
                right(r, 0., 0., 108., 34.),
                "立即重连",
                true,
            ) && self.core.is_some()
                && self.stopping.is_none()
                && self.switching.is_none()
            {
                self.disconnect();
                self.reconnect = true;
            }
        } else if self.readonly {
            let r = row(ui, 34.);
            g.sub(ui, r, "配置只读");
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn wireguard_exceptions_are_narrow_and_match_the_preview() {
        let mut link = crate::kernels::preflight::samples()
            .into_iter()
            .find(|n| n.proto == "WireGuard")
            .unwrap()
            .link;
        let parse = |link: &str| {
            crate::wireguard::WireGuard::parse(link)
                .unwrap()
                .private_routes()
        };
        assert!(parse(&link).is_empty());
        link.push_str("&allowedips=0.0.0.0/1,128.0.0.0/1,10.0.0.0/8,127.0.0.1/32,169.254.1.2/32,10.47.0.1/32,172.16.5.0/24,192.168.20.0/23,fc00::/7,fd01::/64,fe80::/64,::1/128,224.1.1.1/32");
        let ranges = parse(&link);
        assert_eq!(
            ranges,
            [
                "10.47.0.1/32",
                "172.16.5.0/24",
                "192.168.20.0/23",
                "fd01::/64"
            ]
        );
        for route in 0..=2 {
            let p = Profile {
                route,
                ..Default::default()
            };
            for ip in ["10.47.0.1", "172.16.5.99", "192.168.21.9", "fd01::5"] {
                assert_eq!(
                    explain_with_peer(&p, ip, &ranges).unwrap().0,
                    if route == 2 {
                        Path::Direct
                    } else {
                        Path::Proxy
                    }
                );
            }
            for ip in [
                "10.47.0.2",
                "172.16.6.99",
                "192.168.22.9",
                "fd02::9",
                "127.0.0.1",
                "::1",
                "169.254.1.2",
                "fe80::1",
            ] {
                assert_eq!(explain_with_peer(&p, ip, &ranges).unwrap().0, Path::Direct);
            }
        }
    }
    #[test]
    fn custom_domain_is_exact_and_safe() {
        assert_eq!(domain(" WWW.BAIDU.COM. ").unwrap(), "www.baidu.com");
        assert!(domain("中文.cn").unwrap().starts_with("xn--"));
        for name in [
            "",
            "*.example.com",
            "-a.com",
            "example.com:443",
            "example.com..",
            "1.2.3.4",
            "https://example.com",
            "a@foo.com",
            "a/b",
            "a%00.cn",
            "a b.c",
            "foo[bar]",
        ] {
            assert!(domain(name).is_err(), "{name}");
        }
        let mut p = Profile::default();
        let mut ed = Editor::default();
        for name in [
            "localhost",
            "thing.local",
            "HOME.ARPA.",
            "router",
            "router.lan",
            "printer.intranet",
        ] {
            ed.input = name.into();
            assert!(!ed.update(&mut p, Some(Path::Proxy)));
        }
        ed.input = "www.TapTap.com.".into();
        assert!(ed.update(&mut p, Some(Path::Proxy)));
        assert_eq!(explain(&p, "www.taptap.com").unwrap().0, Path::Proxy);
        assert_eq!(p.session().route_overrides, p.route_overrides);
        assert!(ed.update(&mut p, None));
        assert_eq!(explain(&p, "www.taptap.com").unwrap().0, Path::Direct);
        assert!(p.route_overrides.is_empty());
        for mode in [0, 1, 2] {
            p.route = mode;
            for sample in [
                "::1",
                "::ffff:127.0.0.1",
                "localhost.",
                "10.1.2.3",
                "box.home.arpa",
                "192.168.1.1",
                "fd00::1",
            ] {
                assert_eq!(explain(&p, sample).unwrap().0, Path::Direct);
            }
        }
    }
    #[test]
    fn save_rules_does_not_split_a_live_tun_session() {
        let mut p = Profile::default();
        p.active_rules = Some((p.bypass_china, p.route_overrides.clone()));
        p.route_overrides
            .insert("www.taptap.com".into(), Path::Proxy);
        p.bypass_china = false;
        assert!(p.rules_pending());
        assert_eq!(
            explain(&p.session(), "www.taptap.com").unwrap().0,
            Path::Direct
        );
        let mut next: Profile = serde_json::from_slice(&serde_json::to_vec(&p).unwrap()).unwrap();
        next.normalize();
        assert!(!next.rules_pending());
        assert!(!next.bypass_china);
        assert_eq!(
            explain(&next.session(), "www.taptap.com").unwrap().0,
            Path::Proxy
        );
    }
    #[test]
    fn refresh_only_known_tls_targets_on_proxy_paths() {
        let mut p = Profile::default();
        for direct in [false, true] {
            if direct {
                p.route_overrides
                    .insert("steamcommunity.com".into(), Path::Direct);
            }
            let mut rules = vec![];
            refresh_tls_targets(&p, &mut rules);
            assert_eq!(rules.len(), REFRESH_TLS.len() * 2 - usize::from(direct));
            for r in &rules {
                let name = r["override_address"].as_str().unwrap();
                assert!(REFRESH_TLS.contains(&name));
                let a = &r["rules"][0];
                assert_eq!(a["network"], "tcp");
                assert_eq!(a["protocol"], "tls");
                assert_eq!(a["port"], 443);
                assert_eq!(a["domain"], json!([name]));
                assert_eq!(a["ip_version"] == 6, name == "www.netflix.com");
                assert_ne!(a["clash_mode"], "direct");
                if direct && name == "steamcommunity.com" {
                    assert_eq!(a["clash_mode"], "global");
                }
                let b = &r["rules"][1];
                assert_eq!(b["invert"], true);
                for cidr in LOCAL_IPS {
                    assert!(b["ip_cidr"].as_array().unwrap().contains(&json!(cidr)));
                }
            }
        }
    }

    #[test]
    fn proxy_override_refreshes_only_the_exact_name_in_rule_mode() {
        let mut p = Profile::default();
        for name in ["www.taptap.com", "example.org", "steamcommunity.com"] {
            p.route_overrides.insert(name.into(), Path::Proxy);
        }
        p.route_overrides
            .insert("assets.example.org".into(), Path::Direct);
        let mut rules = vec![];
        refresh_tls_targets(&p, &mut rules);
        for name in ["www.taptap.com", "example.org", "steamcommunity.com"] {
            assert_eq!(
                rules
                    .iter()
                    .filter(
                        |r| r["override_address"] == name && r["rules"][0]["clash_mode"] == "rule"
                    )
                    .count(),
                1
            );
        }
        assert!(
            !rules
                .iter()
                .any(|r| r["override_address"] == "assets.example.org")
        );
        assert_eq!(rules.len(), REFRESH_TLS.len() * 2 + 2);
    }

    #[test]
    fn local_lookup_uses_bundled_database() {
        let p = Profile::default();
        for (name, path) in [
            ("www.baidu.com.", Path::Direct),
            ("223.5.5.5", Path::Direct),
            ("steamcommunity.com", Path::Proxy),
            ("8.8.8.8", Path::Proxy),
        ] {
            assert_eq!(explain(&p, name).unwrap().0, path, "{name}");
        }
    }
}
