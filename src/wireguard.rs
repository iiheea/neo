//! Rain 0.3.1 WireGuard links and wg-quick single-interface profiles.
//! Treat configuration as data: never run hooks or change Windows routes.
use crate::parser::ProxyNode;
use base64::{
    Engine as _,
    engine::general_purpose::{STANDARD, STANDARD_NO_PAD, URL_SAFE, URL_SAFE_NO_PAD},
};
use serde_json::{Value, json};
use std::{collections::BTreeMap, net::IpAddr};
use url::Url;

type Fields = BTreeMap<String, String>;
pub struct WireGuard {
    private: String,
    public: String,
    shared: Option<String>,
    addresses: Vec<String>,
    allowed: Vec<String>,
    dns: Vec<IpAddr>,
    mtu: u16,
    keepalive: u16,
    reserved: Option<[u8; 3]>,
}
fn key(text: &str) -> Result<String, String> {
    let bytes = if text.len() == 64 && text.bytes().all(|v| v.is_ascii_hexdigit()) {
        (0..64)
            .step_by(2)
            .map(|i| u8::from_str_radix(&text[i..i + 2], 16).ok())
            .collect::<Option<Vec<_>>>()
    } else {
        [STANDARD, STANDARD_NO_PAD, URL_SAFE, URL_SAFE_NO_PAD]
            .iter()
            .find_map(|b| b.decode(text).ok())
    }
    .filter(|k| k.len() == 32 && k.iter().any(|b| *b != 0))
    .ok_or("WireGuard 密钥格式无效")?;
    Ok(STANDARD.encode(bytes))
}
fn prefixes(input: &str, route: bool) -> Result<Vec<String>, String> {
    let mut list = Vec::new();
    for item in input.split(',') {
        let (host, mask) = item
            .trim()
            .split_once('/')
            .ok_or("WireGuard 地址需要前缀长度")?;
        let ip: IpAddr = host.parse().map_err(|_| "WireGuard IP 无效")?;
        let bits = if ip.is_ipv4() { 32 } else { 128 };
        let prefix = mask
            .parse::<u8>()
            .ok()
            .filter(|v| *v <= bits)
            .ok_or("WireGuard 前缀长度无效")?;
        if list.len() >= 16 || (!route && (ip.is_unspecified() || ip.is_multicast())) {
            return Err("WireGuard 地址无效或过多".into());
        }
        let ip = if route {
            match ip {
                IpAddr::V4(addr) => IpAddr::V4(
                    (u32::from(addr) & u32::MAX.checked_shl((32 - prefix) as u32).unwrap_or(0))
                        .into(),
                ),
                IpAddr::V6(addr) => IpAddr::V6(
                    (u128::from(addr) & u128::MAX.checked_shl((128 - prefix) as u32).unwrap_or(0))
                        .into(),
                ),
            }
        } else {
            ip
        };
        let value = format!("{ip}/{prefix}");
        if list.contains(&value) {
            return Err("WireGuard 地址重复".into());
        }
        list.push(value);
    }
    Ok(list)
}
impl WireGuard {
    pub fn parse(link: &str) -> Result<Self, String> {
        let url = Url::parse(link).map_err(|_| "WireGuard 链接无效")?;
        if !matches!(url.scheme(), "wg" | "wireguard")
            || url.password().is_some()
            || !matches!(url.path(), "" | "/")
            || url.host_str().is_none()
            || url.port().is_none_or(|p| p == 0)
        {
            return Err("WireGuard 端点无效".into());
        }
        let private = key(&crate::parser::url_decode(
            &url.username().replace('+', "%2B"),
        ))?;
        let mut fields = Fields::new();
        // Base64 plus signs in raw share URLs are not form whitespace.
        let raw = url.query().unwrap_or_default().replace('+', "%2B");
        for (k, v) in url::form_urlencoded::parse(raw.as_bytes()) {
            let k = k.to_ascii_lowercase();
            if !matches!(
                k.as_str(),
                "publickey"
                    | "presharedkey"
                    | "address"
                    | "allowedips"
                    | "mtu"
                    | "keepalive"
                    | "dns"
                    | "reserved"
            ) || fields.insert(k, v.into_owned()).is_some()
            {
                return Err("WireGuard 包含未知或重复参数".into());
            }
        }
        let get = |k: &str| fields.get(k).map(String::as_str);
        let public = key(get("publickey").ok_or("缺少对端公钥")?)?;
        let shared = get("presharedkey").map(key).transpose()?;
        let addresses = prefixes(get("address").ok_or("缺少接口地址")?, false)?;
        let allowed = prefixes(get("allowedips").unwrap_or("0.0.0.0/0,::/0"), true)?;
        let mtu = get("mtu")
            .unwrap_or("1280")
            .parse::<u16>()
            .ok()
            .filter(|m| (576..=9000).contains(m))
            .ok_or("WireGuard MTU 无效")?;
        let keepalive = get("keepalive")
            .unwrap_or("0")
            .parse()
            .map_err(|_| "WireGuard 保活间隔无效")?;
        let mut dns = vec![];
        if let Some(list) = get("dns") {
            for item in list.split(',') {
                let ip: IpAddr = item.trim().parse().map_err(|_| "WireGuard DNS 无效")?;
                if dns.len() >= 16 || ip.is_unspecified() || ip.is_multicast() {
                    return Err("WireGuard DNS 无效或过多".into());
                }
                dns.push(ip);
            }
        }
        let reserved = if let Some(v) = get("reserved") {
            let bytes = if v.contains(',') {
                v.split(',')
                    .map(|s| s.trim().parse::<u8>())
                    .collect::<Result<Vec<_>, _>>()
                    .map_err(|_| "WireGuard reserved 无效")?
            } else {
                STANDARD.decode(v).map_err(|_| "WireGuard reserved 无效")?
            };
            Some(
                bytes
                    .try_into()
                    .map_err(|_| "WireGuard reserved 应为三个字节")?,
            )
        } else {
            None
        };
        Ok(Self {
            private,
            public,
            shared,
            addresses,
            allowed,
            dns,
            mtu,
            keepalive,
            reserved,
        })
    }
    pub fn xray(&self, n: &ProxyNode) -> Value {
        let endpoint = if n.server.contains(':') {
            format!("[{}]:{}", n.server, n.port)
        } else {
            format!("{}:{}", n.server, n.port)
        };
        let mut peer = json!({"endpoint":endpoint,"publicKey":self.public,"allowedIPs":self.allowed,"keepAlive":self.keepalive});
        if let Some(psk) = &self.shared {
            peer["preSharedKey"] = json!(psk);
        }
        let addresses: Vec<_> = self
            .addresses
            .iter()
            .map(|a| a.split('/').next().unwrap())
            .collect();
        let mut cfg = json!({"address":addresses,"secretKey":self.private,"noKernelTun":true,"mtu":self.mtu,"peers":[peer]});
        if let Some(bytes) = self.reserved {
            cfg["reserved"] = json!(bytes);
        }
        if !self.dns.is_empty() {
            cfg["remoteDNS"] = json!(self.dns);
        }
        json!({"protocol":"wireguard","tag":"proxy","settings":cfg})
    }
    pub fn sing_box(&self, n: &ProxyNode, cfg: &mut Value) -> Result<(), String> {
        let mut peer = json!({"address":n.server,"port":n.port,"public_key":self.public,"allowed_ips":self.allowed,"persistent_keepalive_interval":self.keepalive});
        if let Some(psk) = &self.shared {
            peer["pre_shared_key"] = json!(psk);
        }
        if let Some(bytes) = self.reserved {
            peer["reserved"] = json!(bytes);
        }
        let mut endpoint = json!({"type":"wireguard","tag":"proxy","system":false,"mtu":self.mtu,"address":self.addresses,"private_key":self.private,"peers":[peer]});
        let mut servers = vec![json!({"type":"local","tag":"local"})];
        // Resolve the peer outside its own tunnel so bootstrap cannot loop.
        endpoint["domain_resolver"] = json!("local");
        cfg["route"]["default_domain_resolver"] = json!("local");
        if self.dns.len() > 1 {
            return Err("此 WireGuard 多 DNS 配置请选 Xray 或 Mihomo".into());
        }
        if let Some(ip) = self.dns.first() {
            servers.push(json!({"type":"udp","tag":"wg-dns","server":ip,"detour":"proxy"}));
        }
        cfg["dns"] =
            json!({"servers":servers,"final":if self.dns.is_empty(){"local"}else{"wg-dns"}});
        cfg["endpoints"] = json!([endpoint]);
        Ok(())
    }
    pub fn mihomo(&self, n: &ProxyNode) -> Result<Value, String> {
        // In the shorthand form Mihomo creates catch-all routes for each
        // configured address family. Only explicit peers honor AllowedIPs.
        let mut peer = json!({"server":n.server,"port":n.port,"public-key":self.public,"allowed-ips":self.allowed});
        if let Some(psk) = &self.shared {
            peer["pre-shared-key"] = json!(psk);
        }
        if let Some(bytes) = self.reserved {
            peer["reserved"] = json!(bytes);
        }
        let mut out = json!({"name":"proxy","type":"wireguard","server":n.server,"port":n.port,"private-key":self.private,"peers":[peer],"mtu":self.mtu,"persistent-keepalive":self.keepalive,"udp":true});
        for addr in &self.addresses {
            let field = if addr.contains(':') { "ipv6" } else { "ip" };
            if !out[field].is_null() {
                return Err("同一地址族的多个接口地址请选 Xray 或 sing-box".into());
            }
            out[field] = json!(addr);
        }
        if !self.dns.is_empty() {
            out["dns"] = json!(self.dns);
            out["remote-dns-resolve"] = json!(true);
        }
        Ok(out)
    }
}

/// A peer is a separate selectable node, as in the original Rain importer.
/// Reject unsupported wg-quick options instead of silently losing settings.
pub fn profile_links(text: &str) -> Option<Vec<String>> {
    let mut interface = Fields::new();
    let mut peers: Vec<Fields> = Vec::new();
    let mut started = false;
    for raw in text.lines() {
        let line = raw.split(['#', ';']).next()?.trim();
        if line.is_empty() {
            continue;
        }
        if !started {
            if !line.eq_ignore_ascii_case("[interface]") {
                return None;
            }
            started = true;
            continue;
        }
        if line.eq_ignore_ascii_case("[peer]") {
            if peers.len() >= 5000 {
                return None;
            }
            peers.push(Fields::new());
            continue;
        }
        let (name, value) = line.split_once('=')?;
        let name = name.trim().to_ascii_lowercase();
        let fields = if let Some(peer) = peers.last_mut() {
            if !matches!(
                name.as_str(),
                "endpoint"
                    | "publickey"
                    | "presharedkey"
                    | "allowedips"
                    | "persistentkeepalive"
                    | "reserved"
            ) {
                return None;
            }
            peer
        } else {
            if !matches!(name.as_str(), "address" | "privatekey" | "mtu" | "dns") {
                return None;
            }
            &mut interface
        };
        if fields.insert(name, value.trim().into()).is_some() {
            return None;
        }
    }
    let private = key(interface.get("privatekey")?).ok()?;
    let encoded: String = url::form_urlencoded::byte_serialize(private.as_bytes()).collect();
    let mut links = Vec::new();
    let mut size = 0;
    for peer in peers {
        let endpoint = peer.get("endpoint")?;
        if endpoint.contains(['@', '/', '?', '#', '\\']) || endpoint.contains(char::is_whitespace) {
            return None;
        }
        let mut query = url::form_urlencoded::Serializer::new(String::new());
        for (k, v) in interface.iter().chain(&peer) {
            match k.as_str() {
                "privatekey" | "endpoint" => continue,
                "persistentkeepalive" => query.append_pair("keepalive", v),
                _ => query.append_pair(k, v),
            };
        }
        let link = format!("wireguard://{encoded}@{endpoint}?{}", query.finish());
        size += link.len();
        if link.len() > 16384 || size > 8 * 1024 * 1024 {
            return None;
        }
        WireGuard::parse(&link).ok()?;
        links.push(link);
    }
    Some(links)
}
