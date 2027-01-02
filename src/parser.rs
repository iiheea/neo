use base64::Engine;
use serde::{Deserialize, Serialize};
use std::path::{Path, PathBuf};

// Both the enclosing catalogue and individual VMess / SS entries can use
// either alphabet, independently of whether padding is present.
pub(crate) fn decode64(s: &str) -> Option<Vec<u8>> {
    use base64::engine::general_purpose::{STANDARD, STANDARD_NO_PAD, URL_SAFE, URL_SAFE_NO_PAD};
    let engine = match (s.contains(['-', '_']), s.ends_with('=')) {
        (false, true) => STANDARD,
        (false, false) => STANDARD_NO_PAD,
        (true, true) => URL_SAFE,
        (true, false) => URL_SAFE_NO_PAD,
    };
    engine.decode(s).ok()
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ExitInfo {
    pub confirmed: bool,
    pub ip: String,
    pub country: String,
    pub country_code: String,
    pub ip_type: String,
    pub provider: String,
    pub matches: bool,
}

// Older Rain builds require both fields. Always write the legacy "untested"
// value so downgrading remains possible without persisting a measurement.
fn untested<S: serde::Serializer>(_: &i32, serializer: S) -> Result<S::Ok, S::Error> {
    serializer.serialize_i32(0)
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ProxyNode {
    pub link: String,
    pub id: String,
    pub name: String,
    pub region: String,
    pub flag: String,
    pub proto: String,
    pub transport: String,
    pub server: String,
    pub port: u16,
    #[serde(default, serialize_with = "untested")]
    pub real_ms: i32, // 0 = untested, <0 = timeout/fail, >0 = latency
    #[serde(default, serialize_with = "untested")]
    pub tcp_ms: i32,
    pub src_id: Option<String>,
    pub src_name: String,
    pub flag_origin: String,
    pub tls_policy: String,
    pub exit: ExitInfo,
}
impl ProxyNode {
    pub(crate) fn delay_ms(&self) -> i32 {
        if self.real_ms != 0 {
            self.real_ms
        } else {
            self.tcp_ms
        }
    }

    // Keep unknown and failed readings behind every real measurement, even
    // when a slow response exceeds a conventional timeout sentinel.
    pub(crate) fn delay_order(&self) -> (u8, i32) {
        match self.delay_ms() {
            ms @ 1.. => (0, ms),
            0 => (1, 0),
            _ => (2, 0),
        }
    }

    pub(crate) fn restore_endpoint(&mut self) {
        // Reconcile only Rain's own records whose id still identifies the
        // saved link. An opaque legacy id is not evidence of its provenance.
        let (source, suffix) = self.id.rsplit_once(':').unwrap_or_default();
        if source == self.src_id.as_deref().unwrap_or("manual")
            && suffix.len() == 16
            && u64::from_str_radix(suffix, 16).ok() == Some(fingerprint(&self.link))
            && let Some(parsed) = parse_single_link(&self.link, 0, &self.src_id, "")
            && !parsed.server.is_empty()
            && !parsed.server.contains(char::is_whitespace)
            && parsed.port != 0
            && (parsed.proto != self.proto
                || !parsed.server.eq_ignore_ascii_case(&self.server)
                || parsed.port != self.port)
        {
            self.proto = parsed.proto;
            self.server = parsed.server;
            self.port = parsed.port;
            self.real_ms = 0;
            self.tcp_ms = 0;
            self.exit = parsed.exit;
        }
        self.refresh_transport();
        self.refresh_region();
    }
}
pub(crate) fn decoded_catalog(input: &str) -> std::borrow::Cow<'_, str> {
    use std::borrow::Cow;
    let trimmed = input.trim().trim_start_matches('\u{feff}').trim_start();
    if trimmed.contains("://") || trimmed.starts_with(['{', '[', '<']) {
        return Cow::Borrowed(trimmed);
    }
    let compact: String = trimmed.chars().filter(|c| !c.is_whitespace()).collect();
    if let Some(bytes) = decode64(&compact)
        && let Ok(s) = String::from_utf8(bytes)
    {
        return Cow::Owned(s);
    }
    Cow::Borrowed(trimmed)
}
/// Parse Rain proxy links, WireGuard profiles, or a Base64 subscription.
pub fn parse_share_links(input: &str, src_id: Option<String>, src_name: &str) -> Vec<ProxyNode> {
    let decoded = decoded_catalog(input);
    parse_decoded(
        decoded.trim().trim_start_matches('\u{feff}'),
        src_id,
        src_name,
    )
}
pub(crate) fn parse_decoded(body: &str, src_id: Option<String>, src_name: &str) -> Vec<ProxyNode> {
    let config;
    let body = if body
        .lines()
        .map(str::trim)
        .map(|l| l.split(['#', ';']).next().unwrap_or_default().trim())
        .find(|l| !l.is_empty())
        .is_some_and(|line| line.eq_ignore_ascii_case("[interface]"))
    {
        let Some(links) = crate::wireguard::profile_links(body) else {
            return Vec::new();
        };
        config = links.join("\n");
        config.as_str()
    } else {
        body
    };
    let mut out = Vec::new();
    for (idx, raw_line) in body.lines().enumerate() {
        let line = raw_line.trim();
        if line.len() > 16384 || line.is_empty() || line.starts_with('#') {
            continue;
        }
        let normalized;
        let hy;
        let line = if line.split_once("://").is_some_and(|(s, _)| {
            s.eq_ignore_ascii_case("hy2") || s.eq_ignore_ascii_case("hysteria2")
        }) {
            let Some(v) = hy2_link(line) else { continue };
            hy = v;
            hy.as_ref()
        } else {
            line
        };
        let line = if line
            .get(..5)
            .is_some_and(|s| s.eq_ignore_ascii_case("ss://"))
        {
            let Some(link) = ss_link(line) else { continue };
            normalized = link;
            normalized.as_ref()
        } else {
            line
        };
        if let Some(mut node) = parse_single_link(line, idx, &src_id, src_name) {
            if node.server.is_empty() || node.port == 0 || node.server.contains(char::is_whitespace)
            {
                continue;
            }
            node.link = line.to_owned();
            node.refresh_transport();
            node.id = format!(
                "{}:{:016x}",
                src_id.as_deref().unwrap_or("manual"),
                fingerprint(line)
            );
            out.push(node);
        }
    }
    out
}

// A multi-port Hysteria URI is valid but not an RFC URL. Convert only its
// port portion before URL parsing. Preserve the original escaped auth/query.
fn hy2_link(line: &str) -> Option<std::borrow::Cow<'_, str>> {
    use std::borrow::Cow;
    let (_, rest) = line.split_once("://")?;
    let end = rest.find(['/', '?', '#']).unwrap_or(rest.len());
    let (authority, suffix) = rest.split_at(end);
    let host = authority
        .rsplit_once('@')
        .map_or(authority, |(_, addr)| addr);
    let Some((_, ports)) = host.rsplit_once(':') else {
        return Some(Cow::Borrowed(line));
    };
    if host.ends_with(']') || !ports.contains([',', '-']) {
        return Some(Cow::Borrowed(line));
    }
    if !ports
        .bytes()
        .all(|b| b.is_ascii_digit() || matches!(b, b'-' | b','))
    {
        return None;
    }
    let first = ports.split([',', '-']).next()?.parse::<u16>().ok()?;
    let prefix = &line[..line.len() - suffix.len() - ports.len()];
    let (path, fragment) = suffix.split_at(suffix.find('#').unwrap_or(suffix.len()));
    let sep = if path.contains('?') { '&' } else { '?' };
    Some(Cow::Owned(format!(
        "{prefix}{first}{path}{sep}mport={ports}{fragment}"
    )))
}

fn ss_link(line: &str) -> Option<std::borrow::Cow<'_, str>> {
    use std::borrow::Cow;
    let rest = &line[5..];
    let end = rest.find(['?', '#']).unwrap_or(rest.len());
    let (body, suffix) = rest.split_at(end);
    if let Some((login, endpoint)) = body.rsplit_once('@') {
        if !login.contains('/') {
            return Some(Cow::Borrowed(line));
        }
        // Standard (non-URL-safe) Base64 sometimes contains a literal slash.
        return Some(Cow::Owned(format!(
            "ss://{}@{endpoint}{suffix}",
            login.replace('/', "%2F")
        )));
    }
    // Legacy SS encodes the full method:password@host:port, not only userinfo.
    let full = String::from_utf8(decode64(&url_decode(&body.replace('+', "%2B")))?).ok()?;
    let (pair, server) = full.rsplit_once('@')?;
    if !pair.contains(':') || server.contains(['/', '#', '?', '\\']) {
        return None;
    }
    split_host_port(server)?;
    let user = base64::engine::general_purpose::URL_SAFE_NO_PAD.encode(pair);
    Some(Cow::Owned(format!("ss://{user}@{server}{suffix}")))
}

fn parse_single_link(
    line: &str,
    idx: usize,
    src_id: &Option<String>,
    src_name: &str,
) -> Option<ProxyNode> {
    let lower = line.to_ascii_lowercase();
    let (proto, rest) = if lower.starts_with("vless://") {
        ("VLESS", &line[8..])
    } else if lower.starts_with("vmess://") && line[8..].split(['#', '?']).next()?.contains('@') {
        ("VMess", &line[8..])
    } else if lower.starts_with("vmess://") {
        return parse_vmess(&line[8..], idx, src_id, src_name);
    } else if lower.starts_with("trojan://") {
        ("Trojan", &line[9..])
    } else if lower.starts_with("anytls://") {
        ("AnyTLS", &line[9..])
    } else if lower.starts_with("ss://") {
        ("Shadowsocks", &line[5..])
    } else if lower.starts_with("hy2://") || lower.starts_with("hysteria2://") {
        let skip = if lower.starts_with("hy2://") { 6 } else { 12 };
        ("Hysteria2", &line[skip..])
    } else if lower.starts_with("wireguard://") || lower.starts_with("wg://") {
        crate::wireguard::WireGuard::parse(line).ok()?;
        ("WireGuard", line.split_once("://")?.1)
    } else if lower.starts_with("tuic://") {
        ("TUIC", &line[7..])
    } else if lower.starts_with("socks5://") || lower.starts_with("socks://") {
        let skip = if lower.starts_with("socks5://") { 9 } else { 8 };
        ("SOCKS5", &line[skip..])
    } else if lower.starts_with("http://") || lower.starts_with("https://") {
        let skip = if lower.starts_with("https://") { 8 } else { 7 };
        ("HTTP", &line[skip..])
    } else {
        return None;
    };

    let (before_hash, frag) = match rest.split_once('#') {
        Some((a, b)) => (a, url_decode(b)),
        None => (rest, String::new()),
    };
    let authority_part = before_hash.split('?').next()?;
    let host_port = authority_part
        .rsplit_once('@')
        .map(|(_, h)| h)
        .unwrap_or(authority_part);
    let host_port = host_port.split('/').next().unwrap_or(host_port);
    let (server, port) = if proto == "HTTP" {
        let u = url::Url::parse(line).ok()?;
        // Avoid converting a subscription or an ordinary page URL into a proxy.
        if !matches!(u.path(), "" | "/") || split_host_port(host_port).is_none() {
            return None;
        }
        (
            u.host_str()?.trim_matches(['[', ']']).to_owned(),
            u.port_or_known_default()?,
        )
    } else if proto == "Hysteria2" && (!host_port.contains(':') || host_port.ends_with(']')) {
        (
            url::Url::parse(line)
                .ok()?
                .host_str()?
                .trim_matches(['[', ']'])
                .to_string(),
            443,
        )
    } else {
        split_host_port(host_port)?
    };
    let (flag, region) = infer_region(&frag);
    let name = if frag.is_empty() {
        format!("{proto} · {server}:{port}")
    } else {
        frag
    };
    Some(ProxyNode {
        link: String::new(),
        id: format!(
            "imp::{}::{idx}::{server}:{port}",
            src_id.as_deref().unwrap_or("manual")
        ),
        name,
        region: region.into(),
        flag: flag.into(),
        proto: proto.into(),
        transport: String::new(),
        server,
        port,
        real_ms: 0,
        tcp_ms: 0,
        src_id: src_id.clone(),
        src_name: src_name.into(),
        flag_origin: "名称推断".into(),
        tls_policy: String::new(),
        exit: ExitInfo {
            confirmed: false,
            ip: String::new(),
            country: region.into(),
            country_code: flag.into(),
            ip_type: "未检测".into(),
            provider: "—".into(),
            matches: true,
        },
    })
}

fn parse_vmess(
    b64: &str,
    idx: usize,
    src_id: &Option<String>,
    src_name: &str,
) -> Option<ProxyNode> {
    let raw = decode64(b64.trim())?;
    let val: serde_json::Value = serde_json::from_slice(&raw).ok()?;
    let server = val.get("add")?.as_str()?.to_string();
    let port = val
        .get("port")
        .and_then(|v| {
            v.as_u64()
                .or_else(|| v.as_str().and_then(|s| s.parse().ok()))
        })?
        .try_into()
        .ok()?;
    let label = val
        .get("ps")
        .and_then(|v| v.as_str())
        .filter(|s| !s.is_empty());
    let (flag, region) = infer_region(label.unwrap_or_default());
    let name = label
        .map(str::to_string)
        .unwrap_or_else(|| format!("VMess · {server}:{port}"));
    Some(ProxyNode {
        link: String::new(),
        id: format!("imp::vmess::{idx}::{server}:{port}"),
        name,
        region: region.into(),
        flag: flag.into(),
        proto: "VMess".into(),
        transport: String::new(),
        server,
        port,
        real_ms: 0,
        tcp_ms: 0,
        src_id: src_id.clone(),
        src_name: src_name.into(),
        flag_origin: "名称推断".into(),
        tls_policy: String::new(),
        exit: ExitInfo {
            confirmed: false,
            ip: String::new(),
            country: region.into(),
            country_code: flag.into(),
            ip_type: "未检测".into(),
            provider: "—".into(),
            matches: true,
        },
    })
}

fn split_host_port(s: &str) -> Option<(String, u16)> {
    let s = s.trim();
    if s.starts_with('[') {
        let end = s.find(']')?;
        let host = s[1..end].to_string();
        let port = s[end + 1..].strip_prefix(':')?.parse::<u16>().ok()?;
        Some((host, port))
    } else {
        let (h, p) = s.rsplit_once(':')?;
        Some((h.to_string(), p.parse::<u16>().ok()?))
    }
}

pub(crate) fn url_decode(s: &str) -> String {
    let bytes = s.as_bytes();
    let mut out = Vec::with_capacity(bytes.len());
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' && i + 2 < bytes.len() {
            if let Ok(hex) = std::str::from_utf8(&bytes[i + 1..i + 3]) {
                if let Ok(b) = u8::from_str_radix(hex, 16) {
                    out.push(b);
                    i += 3;
                    continue;
                }
            }
        } else if bytes[i] == b'+' {
            out.push(b' ');
            i += 1;
            continue;
        }
        out.push(bytes[i]);
        i += 1;
    }
    String::from_utf8_lossy(&out).into_owned()
}

pub use crate::regions::infer as infer_region;

pub fn fingerprint(line: &str) -> u64 {
    line.bytes().fold(14695981039346656037, |h, b| {
        (h ^ u64::from(b)).wrapping_mul(1099511628211)
    })
}
pub fn isolated_data_path() -> PathBuf {
    // An explicit test directory always wins, including for an installed executable.
    let mut args = std::env::args().skip(1);
    while let Some(arg) = args.next() {
        if arg == "--data-dir" {
            if let Some(dir) = args.next() {
                return PathBuf::from(dir).join("rain-rust.json");
            }
        }
    }
    let exe_dir = std::env::current_exe()
        .ok()
        .and_then(|p| p.parent().map(Path::to_path_buf))
        .unwrap_or_else(|| PathBuf::from("."));
    if exe_dir.join("Rain.installed").is_file() {
        if let Some(dir) = std::env::var_os("APPDATA") {
            return PathBuf::from(dir).join("Rain/native/rain-rust.json");
        }
    }
    exe_dir.join("rust-profile").join("rain-rust.json")
}
