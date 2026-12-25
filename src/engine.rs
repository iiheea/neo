use crate::{model::Profile, parser::ProxyNode};
use serde::{Deserialize, Serialize};
use serde_json::{Value, json};

// Only these five positions are part of the original on-disk array. New
// protocols are persisted by name, never by their position in this menu.
pub const LEGACY: [&str; 5] = ["VLESS", "VMess", "Trojan", "Hysteria2", "Shadowsocks"];
pub const PROTOCOLS: &[&str] = &[
    "VLESS",
    "VMess",
    "Trojan",
    "Hysteria2",
    "Shadowsocks",
    "TUIC",
    "WireGuard",
    "SOCKS5",
    "HTTP",
    "AnyTLS",
];
#[derive(Clone, Copy, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub enum Engine {
    Xray,
    SingBox,
    Mihomo,
}
impl Engine {
    pub const ALL: [Self; 3] = [Self::Xray, Self::SingBox, Self::Mihomo];
    pub fn id(self) -> usize {
        match self {
            Self::Xray => 0,
            Self::SingBox => 1,
            Self::Mihomo => 2,
        }
    }
    pub fn file(self) -> &'static str {
        match self {
            Self::Xray => "xray",
            Self::SingBox => "sing-box",
            Self::Mihomo => "mihomo",
        }
    }
    pub fn label(self) -> &'static str {
        match self {
            Self::Xray => "Xray",
            Self::SingBox => "sing-box",
            Self::Mihomo => "Mihomo",
        }
    }
    pub fn repo(self) -> &'static str {
        match self {
            Self::Xray => "XTLS/Xray-core",
            Self::SingBox => "SagerNet/sing-box",
            Self::Mihomo => "MetaCubeX/mihomo",
        }
    }
    pub fn supports(self, protocol: &str) -> bool {
        match protocol {
            "VLESS" | "VMess" | "Trojan" | "Shadowsocks" | "SOCKS5" | "HTTP" | "Hysteria2"
            | "WireGuard" => true,
            "TUIC" | "AnyTLS" => self != Self::Xray,
            _ => false,
        }
    }
    pub fn selected(p: &Profile, n: &ProxyNode) -> Result<Self, String> {
        let preferred = p.engine_for(&n.proto);
        let mut reason = None;
        let mut missing = None;
        for engine in Self::ordered(p, n) {
            // A protocol match alone doesn't validate transports or TLS options.
            match engine.config(p, n, 1, 2, "check") {
                Ok(_) if engine == preferred || crate::core::binary(engine.file()).is_file() => {
                    return Ok(engine);
                }
                Ok(_) => {
                    missing.get_or_insert(engine);
                }
                Err(e) => {
                    reason.get_or_insert(e);
                }
            }
        }
        missing.ok_or_else(|| reason.unwrap_or_else(|| format!("没有适配 {} 的内核", n.proto)))
    }
    pub fn ordered(p: &Profile, n: &ProxyNode) -> impl Iterator<Item = Self> + use<> {
        let mut engines = Self::ALL;
        engines[..=p.engine_for(&n.proto).id()].rotate_right(1);
        let supported = Self::ALL.map(|e| e.supports(&n.proto));
        engines.into_iter().filter(move |e| supported[e.id()])
    }
    pub fn config(
        self,
        p: &Profile,
        n: &ProxyNode,
        probe: u16,
        stats: u16,
        secret: &str,
    ) -> Result<Value, String> {
        if !self.supports(&n.proto) {
            return Err(format!("{} 不支持 {}", self.label(), n.proto));
        }
        if self == Self::Xray {
            return crate::core::config(p, n, probe, stats);
        }
        if n.proto == "WireGuard" {
            let wg = crate::wireguard::WireGuard::parse(&n.link)?;
            return if self == Self::SingBox {
                let mut config = sing_config(p, probe, stats, secret, None);
                wg.sing_box(n, &mut config)?;
                Ok(config)
            } else {
                Ok(mihomo_config(p, probe, stats, secret, wg.mihomo(n)?))
            };
        }
        let spec = NodeSpec::parse(n)?;
        if !spec.pin.is_empty() || !spec.ports.is_empty() || !spec.spider_x.is_empty() {
            return Err("此节点使用证书指纹、端口跳跃或 REALITY 路径，请选择 Xray".into());
        }
        if self == Self::SingBox {
            spec.sing_box(p, n, probe, stats, secret)
        } else {
            spec.mihomo(p, n, probe, stats, secret)
        }
    }
}

impl ProxyNode {
    // Derive the description from the very same decoded fields the cores use.
    // Do this on import/load, never while drawing the list.
    pub(crate) fn refresh_transport(&mut self) {
        if self.proto == "WireGuard" {
            self.transport = "UDP".into();
            self.tls_policy = "对端公钥验证".into();
            return;
        }
        let Ok(spec) = NodeSpec::parse(self) else {
            self.transport.clear();
            self.tls_policy.clear();
            return;
        };
        self.tls_policy = if spec.reality {
            "REALITY 公钥验证"
        } else if spec.tls {
            "TLS 证书严格验证"
        } else {
            "无 TLS"
        }
        .into();
        if matches!(self.proto.as_str(), "Hysteria2" | "TUIC") {
            self.transport = "QUIC / UDP".into();
            return;
        }
        let network = match spec.network.as_str() {
            "grpc" => "gRPC".into(),
            "http" | "h2" => "HTTP/2".into(),
            "httpupgrade" => "HTTPUpgrade".into(),
            other => other.to_ascii_uppercase(),
        };
        self.transport = if spec.reality {
            format!("{network} / REALITY")
        } else if spec.tls {
            format!("{network} / TLS")
        } else {
            network
        };
    }
}

#[derive(PartialEq)]
struct NodeSpec {
    user: String,
    password: String,
    method: String,
    flow: String,
    network: String,
    tls: bool,
    sni: String,
    reality: bool,
    fp: String,
    public_key: String,
    short_id: String,
    spider_x: String,
    alpn: Vec<String>,
    host: String,
    path: String,
    service: String,
    obfs: String,
    obfs_password: String,
    alter_id: u64,
    cipher: String,
    mode: String,
    extra: Value,
    explicit_fp: bool,
    packet: String,
    congestion: String,
    relay: String,
    pin: String,
    ports: String,
}
impl NodeSpec {
    fn parse(n: &ProxyNode) -> Result<Self, String> {
        let decode = |text: &str| crate::parser::decode64(text).ok_or("节点编码无效");
        let vmess_json = n.proto == "VMess"
            && !n
                .link
                .split(['#', '?'])
                .next()
                .unwrap_or_default()
                .contains('@');
        let vmess: Value = if vmess_json {
            serde_json::from_slice(&decode(
                n.link
                    .split_once("://")
                    .filter(|(s, _)| s.eq_ignore_ascii_case("vmess"))
                    .ok_or("VMess 链接无效")?
                    .1,
            )?)
            .map_err(|_| "VMess 数据无效")?
        } else {
            Value::Null
        };
        let u = if vmess_json {
            url::Url::parse("vmess://placeholder").unwrap()
        } else {
            url::Url::parse(&n.link).map_err(|_| "节点链接无效")?
        };
        let get = |key: &str| {
            u.query_pairs()
                .find(|(k, _)| k == key)
                .map(|(_, v)| v.into_owned())
                .unwrap_or_default()
        };
        for key in ["plugin", "ech", "encryption", "headerType"] {
            let v = get(key);
            if key == "encryption"
                && n.proto == "VMess"
                && matches!(v.as_str(), "aes-128-gcm" | "chacha20-poly1305" | "zero")
            {
                continue;
            }
            if !v.is_empty() && !matches!(v.as_str(), "none" | "auto" | "gun") {
                return Err(format!("节点参数 {key} 尚需适配，已阻止静默丢弃"));
            }
        }
        let mut congestion = "bbr".to_string();
        let mut relay = "native".to_string();
        let mut seen = std::collections::HashSet::new();
        for (key, value) in u.query_pairs() {
            if matches!(
                key.to_ascii_lowercase().as_str(),
                "insecure" | "allowinsecure" | "skip-cert-verify" | "allow_insecure"
            ) {
                if !matches!(
                    value.to_ascii_lowercase().as_str(),
                    "" | "false" | "0" | "no"
                ) {
                    return Err("不允许跳过证书校验".into());
                }
                if !seen.insert(key.to_ascii_lowercase()) {
                    return Err("证书校验参数重复".into());
                }
                continue;
            }
            // Older clients export their disabled settings verbatim. Never
            // discard an active pin or an enabled QUIC encryption method.
            if matches!(key.as_ref(), "pcs" | "quicSecurity") {
                if !seen.insert(key.to_string())
                    || !(value.is_empty() || (key == "quicSecurity" && value == "none"))
                {
                    return Err("证书或 QUIC 加密设置不支持或重复".into());
                }
                continue;
            }
            if n.proto == "Hysteria2" && matches!(key.as_ref(), "pinSHA256" | "mport") {
                if value.is_empty() || !seen.insert(key.to_string()) {
                    return Err("证书或端口参数为空或重复".into());
                }
                continue;
            }
            {
                let field = match key.as_ref() {
                    "congestion-controller" | "congestion-control" => "congestion_control",
                    "udp-relay-mode" => "udp_relay_mode",
                    "peer" if matches!(n.proto.as_str(), "TUIC" | "HTTP" | "SOCKS5") => "sni",
                    other => other,
                };
                if !seen.insert(field.to_owned()) {
                    return Err("节点链接包含重复参数".into());
                }
            }
            if n.proto == "TUIC" {
                match key.as_ref() {
                    "congestion_control" | "congestion-controller" | "congestion-control" => {
                        congestion = match value.as_ref() {
                            "bbr" | "cubic" | "new_reno" => value.into_owned(),
                            "new-reno" => "new_reno".into(),
                            _ => return Err("TUIC 拥塞控制参数无效".into()),
                        };
                        continue;
                    }
                    "udp_relay_mode" | "udp-relay-mode" => {
                        if !matches!(value.as_ref(), "native" | "quic") {
                            return Err("TUIC UDP 模式无效".into());
                        }
                        relay = value.into_owned();
                        continue;
                    }
                    _ => {}
                }
            }
            if matches!(n.proto.as_str(), "HTTP" | "SOCKS5" | "TUIC")
                && !value.is_empty()
                && !matches!(
                    key.as_ref(),
                    "sni"
                        | "peer"
                        | "security"
                        | "alpn"
                        | "insecure"
                        | "allowInsecure"
                        | "skip-cert-verify"
                        | "remarks"
                        | "name"
                        | "group"
                )
            {
                return Err(format!("{} 含未适配的传输参数", n.proto));
            }
            if !value.is_empty()
                && !matches!(
                    key.as_ref(),
                    "type"
                        | "security"
                        | "sni"
                        | "servername"
                        | "peer"
                        | "host"
                        | "path"
                        | "serviceName"
                        | "fp"
                        | "pbk"
                        | "sid"
                        | "flow"
                        | "alpn"
                        | "obfs"
                        | "obfs-password"
                        | "insecure"
                        | "allowInsecure"
                        | "skip-cert-verify"
                        | "plugin"
                        | "spx"
                        | "packetEncoding"
                        | "ech"
                        | "extra"
                        | "encryption"
                        | "headerType"
                        | "mode"
                        | "remarks"
                        | "name"
                        | "group"
                )
            {
                return Err(format!("节点参数 {key} 尚未适配，请选择可用内核或调整节点"));
            }
        }
        // RFC userinfo is not an HTML form: literal + and & belong to the credential.
        let unescape = |s: &str| crate::parser::url_decode(&s.replace('+', "%2B"));
        let mut user = unescape(u.username());
        let mut password = unescape(u.password().unwrap_or_default());
        let mut method = String::new();
        let mut network = get("type");
        let mut security = get("security");
        let mut sni = get("sni");
        for alias in [get("peer"), get("servername")] {
            if !alias.is_empty() {
                if !sni.is_empty() && !sni.eq_ignore_ascii_case(&alias) {
                    return Err("服务器名称参数冲突".into());
                }
                sni = alias;
            }
        }
        let mut host = get("host");
        let mut path = get("path");
        let mut service = get("serviceName");
        let mut alter_id = 0;
        let mut cipher = "auto".to_string();
        let mut alpn = get("alpn");
        let mut mode = get("mode");
        let mut extra = get("extra");
        let mut fp = get("fp");
        if vmess_json {
            let text = |k: &str| vmess[k].as_str().unwrap_or_default().to_owned();
            user = text("id");
            network = text("net");
            security = text("tls");
            sni = text("sni");
            host = text("host");
            path = text("path");
            alpn = text("alpn");
            fp = text("fp");
            mode = text("mode");
            extra = match &vmess["extra"] {
                Value::Null | Value::String(_) => text("extra"),
                obj if obj.is_object() => obj.to_string(),
                _ => return Err("VMess 扩展参数无效".into()),
            };
            for key in ["allowInsecure", "insecure", "skip-cert-verify"] {
                if vmess[key] == true
                    || vmess[key] == 1
                    || matches!(
                        text(key).to_ascii_lowercase().as_str(),
                        "1" | "true" | "yes"
                    )
                {
                    return Err("不允许跳过证书校验".into());
                }
            }
            // Panel-generated VMess v2 links often repeat the transport in
            // both net and type. A distinct obfuscation type is not equivalent.
            let header = text("type");
            if !matches!(header.as_str(), "" | "none") && header != network {
                return Err("VMess 伪装参数尚未适配".into());
            }
            if network == "grpc" {
                service = path.clone();
            }
            alter_id = vmess["aid"]
                .as_u64()
                .or_else(|| text("aid").parse().ok())
                .unwrap_or(0);
            if !text("scy").is_empty() {
                cipher = text("scy");
            }
        }
        if n.proto == "VMess" && !vmess_json {
            if u.password().is_some() {
                return Err("VMess 认证格式不支持".into());
            }
            if !get("encryption").is_empty() {
                cipher = get("encryption");
            }
        }
        if matches!(n.proto.as_str(), "SOCKS5" | "HTTP")
            && u.password().is_none()
            && let Some(raw) = crate::parser::decode64(&user)
            && let Ok(pair) = String::from_utf8(raw)
            && let Some((id, pass)) = pair.split_once(':')
            && !id.is_empty()
            && !pair.contains(char::is_control)
        {
            user = id.to_owned();
            password = pass.to_owned();
        }
        if n.proto == "Shadowsocks" {
            let pair = if password.is_empty() {
                String::from_utf8(decode(&user)?).map_err(|_| "SS 编码无效")?
            } else {
                format!("{user}:{password}")
            };
            let (m, p) = pair.split_once(':').ok_or("SS 密钥不完整")?;
            method = m.into();
            password = p.into();
        }
        if n.proto == "AnyTLS" {
            if password.is_empty() {
                password.clone_from(&user)
            }
            user.clear();
        }
        if matches!(n.proto.as_str(), "Trojan" | "Hysteria2") {
            if !password.is_empty() {
                user.push(':');
                user.push_str(&password);
            }
            password = user.clone();
        }
        if n.proto == "Hysteria2" {
            if matches!(
                network.as_str(),
                "hysteria" | "hysteria2" | "hy2" | "quic" | "udp"
            ) {
                network.clear();
            }
        }
        if match n.proto.as_str() {
            "VMess" | "VLESS" => user.trim().is_empty(),
            "Shadowsocks" => method.trim().is_empty() || password.is_empty(),
            "Trojan" | "Hysteria2" | "AnyTLS" => password.is_empty(),
            _ => false,
        } {
            return Err("节点缺少认证信息".into());
        }
        if !matches!(
            network.as_str(),
            "" | "tcp" | "raw" | "ws" | "grpc" | "http" | "h2" | "xhttp" | "httpupgrade"
        ) {
            return Err(format!("传输 {network} 尚未适配"));
        }
        if network == "raw" || network.is_empty() {
            network = "tcp".into();
        }
        // Some exporters emit the gRPC default for every VLESS transport.
        if n.proto == "VLESS" && mode == "multi" && !matches!(network.as_str(), "grpc" | "xhttp") {
            mode.clear();
        }
        if !matches!(security.as_str(), "" | "none" | "tls" | "reality") {
            return Err("传输安全参数无效".into());
        }
        if sni.is_empty() {
            sni = n.server.clone();
        }
        let tls = matches!(security.as_str(), "tls" | "reality")
            || matches!(n.proto.as_str(), "Trojan" | "Hysteria2" | "TUIC" | "AnyTLS")
            || u.scheme() == "https";
        if n.proto == "AnyTLS" && (network != "tcp" || !matches!(security.as_str(), "" | "tls")) {
            return Err("AnyTLS 传输参数不兼容".into());
        }
        if n.proto == "TUIC"
            && (password.is_empty()
                || user.len() != 36
                || !user.bytes().enumerate().all(|(i, c)| {
                    if [8, 13, 18, 23].contains(&i) {
                        c == b'-'
                    } else {
                        c.is_ascii_hexdigit()
                    }
                }))
        {
            return Err("TUIC v5 需要有效的 UUID 和密码".into());
        }
        if matches!(n.proto.as_str(), "HTTP" | "SOCKS5" | "TUIC")
            && (security == "reality"
                || (!tls
                    && (!alpn.is_empty() || !get("sni").is_empty() || !get("peer").is_empty()))
                || (!password.is_empty() && user.is_empty()))
        {
            return Err("协议认证或 TLS 参数不匹配".into());
        }
        let pin = get("pinSHA256").replace(':', "").to_ascii_lowercase();
        let ports = get("mport");
        if !pin.is_empty()
            && pin
                .split(',')
                .any(|p| p.len() != 64 || !p.bytes().all(|b| b.is_ascii_hexdigit()))
        {
            return Err("证书指纹无效".into());
        }
        if !ports.is_empty()
            && ports.split(',').any(|p| {
                let (a, b) = p.split_once('-').unwrap_or((p, p));
                !matches!((a.parse::<u16>(),b.parse::<u16>()),(Ok(x),Ok(y)) if x>0 && x<=y)
            })
        {
            return Err("跳跃端口范围无效".into());
        }
        if n.proto == "Hysteria2" && alpn.is_empty() {
            alpn = "h3".into();
        }
        let explicit_fp = !fp.is_empty();
        let spider_x = get("spx");
        if !spider_x.is_empty() && (security != "reality" || !spider_x.starts_with('/')) {
            return Err("REALITY 路径无效".into());
        }
        let public_key = if vmess_json {
            vmess["pbk"].as_str().unwrap_or_default().to_owned()
        } else {
            get("pbk")
        };
        if security == "reality" && public_key.trim().is_empty() {
            return Err("Reality 缺少公钥".into());
        }
        if !get("flow").is_empty() && (n.proto != "VLESS" || get("flow") != "xtls-rprx-vision") {
            return Err("此协议的 flow 参数无效或尚未适配".into());
        }
        if matches!(n.proto.as_str(), "Hysteria2" | "TUIC") && network != "tcp" {
            return Err("QUIC 协议不能叠加此传输方式".into());
        }
        if !get("packetEncoding").is_empty() && !matches!(n.proto.as_str(), "VLESS" | "VMess") {
            return Err("此协议的 packetEncoding 参数尚未适配".into());
        }
        if fp.is_empty() {
            fp = "chrome".into();
        }
        Ok(Self {
            user,
            password,
            method,
            network,
            tls,
            sni,
            reality: security == "reality",
            fp,
            public_key,
            short_id: if vmess_json {
                vmess["sid"].as_str().unwrap_or_default().into()
            } else {
                get("sid")
            },
            flow: get("flow"),
            spider_x,
            alpn: alpn
                .split(',')
                .filter(|v| !v.is_empty())
                .map(str::to_owned)
                .collect(),
            host,
            path,
            service,
            obfs: get("obfs"),
            obfs_password: get("obfs-password"),
            alter_id,
            cipher,
            mode,
            extra: if extra.is_empty() {
                Value::Null
            } else {
                let v: Value = serde_json::from_str(&extra).map_err(|_| "扩展参数不是有效 JSON")?;
                if !v.is_object() {
                    return Err("扩展参数需要 JSON 对象".into());
                }
                v
            },
            explicit_fp,
            packet: get("packetEncoding"),
            congestion,
            relay,
            pin,
            ports,
        })
    }
    fn xray(&self, n: &ProxyNode) -> Result<Value, String> {
        let server = json!({"address":n.server,"port":n.port});
        let mut out = match n.proto.as_str() {
            "VLESS" => {
                json!({"protocol":"vless","settings":{"vnext":[{"address":n.server,"port":n.port,"users":[{"id":self.user,"encryption":"none","flow":self.flow}]}]}})
            }
            "VMess" => {
                json!({"protocol":"vmess","settings":{"vnext":[{"address":n.server,"port":n.port,"users":[{"id":self.user,"security":self.cipher,"alterId":self.alter_id}]}]}})
            }
            "Hysteria2" => {
                json!({"protocol":"hysteria","settings":{"version":2,"address":n.server,"port":n.port}})
            }
            "Trojan" | "Shadowsocks" => {
                let mut server = server;
                server["password"] = json!(self.password);
                if n.proto == "Shadowsocks" {
                    server["method"] = json!(self.method);
                }
                json!({"protocol":if n.proto=="Trojan" {"trojan"} else {"shadowsocks"},"settings":{"servers":[server]}})
            }
            "HTTP" | "SOCKS5" => {
                let mut server = server;
                if !self.user.is_empty() {
                    server["users"] = json!([{"user":self.user,"pass":self.password}]);
                }
                json!({"protocol":if n.proto=="HTTP" {"http"} else {"socks"},"settings":{"servers":[server]}})
            }
            _ => return Err("当前 Xray 适配器尚未支持此协议".into()),
        };
        if !self.packet.is_empty() {
            return Err("此 Xray 适配器尚未支持显式 packetEncoding 参数".into());
        }
        if !self.obfs.is_empty() && n.proto != "Hysteria2" {
            return Err("此协议的混淆尚未适配 Xray".into());
        }
        let mut stream = json!({"network":self.network,"security":"none"});
        if n.proto == "Hysteria2" {
            stream["network"] = json!("hysteria");
            stream["hysteriaSettings"] = json!({"version":2,"auth":self.password});
            if !self.obfs.is_empty() {
                if self.obfs != "salamander" || self.obfs_password.is_empty() {
                    return Err("Hysteria2 混淆参数无效".into());
                }
                stream["finalmask"] = json!({"udp":[{"type":"salamander","settings":{"password":self.obfs_password}}]});
            }
        }
        match self.network.as_str() {
            "tcp" => {}
            "ws" => stream["wsSettings"] = json!({"path":self.path,"host":self.host}),
            "grpc" => {
                stream["grpcSettings"] =
                    json!({"serviceName":self.service,"multiMode":self.mode=="multi"})
            }
            "httpupgrade" => {
                stream["httpupgradeSettings"] = json!({"path":self.path,"host":self.host})
            }
            "xhttp" => {
                stream["xhttpSettings"] = json!({"path":self.path,"host":self.host,"mode":if self.mode.is_empty(){"auto"}else{&self.mode}});
                if !self.extra.is_null() {
                    stream["xhttpSettings"]["extra"] = self.extra.clone();
                }
            }
            _ => return Err("此 Xray 版本适配器未支持旧 HTTP/2 传输，请选择其他兼容内核".into()),
        }
        if self.tls {
            if self.reality {
                if self.public_key.is_empty() {
                    return Err("Reality 缺少公钥".into());
                }
                stream["security"] = json!("reality");
                stream["realitySettings"] = json!({"serverName":self.sni,"fingerprint":self.fp,"publicKey":self.public_key,"shortId":self.short_id});
                if !self.spider_x.is_empty() {
                    stream["realitySettings"]["spiderX"] = json!(self.spider_x);
                }
            } else {
                stream["security"] = json!("tls");
                stream["tlsSettings"] = json!({"serverName":self.sni,"allowInsecure":false});
                if self.explicit_fp {
                    stream["tlsSettings"]["fingerprint"] = json!(self.fp);
                }
                if !self.alpn.is_empty() {
                    stream["tlsSettings"]["alpn"] = json!(self.alpn);
                }
            }
        }
        if !self.pin.is_empty() {
            stream["tlsSettings"]["pinnedPeerCertSha256"] = json!(self.pin);
        }
        if !self.ports.is_empty() {
            if stream["finalmask"].is_null() {
                stream["finalmask"] = json!({"udp":[]})
            }
            stream["finalmask"]["udp"].as_array_mut().unwrap().push(json!({"type":"udphop","settings":{"mode":"intervallocal","interval":"30","remotePorts":self.ports}}));
        }
        out["streamSettings"] = stream;
        out["tag"] = json!("proxy");
        Ok(out)
    }
    fn sing_box(
        &self,
        p: &Profile,
        n: &ProxyNode,
        probe: u16,
        stats: u16,
        secret: &str,
    ) -> Result<Value, String> {
        if self.network == "xhttp" {
            return Err("此 sing-box 适配器未支持 XHTTP，请选择 Xray 或 Mihomo".into());
        }
        if !self.extra.is_null() {
            return Err("sing-box 的扩展参数尚未适配".into());
        }
        if !matches!(self.mode.as_str(), "" | "auto" | "gun") {
            return Err("sing-box 的此传输模式尚未适配".into());
        }
        if n.proto == "SOCKS5" && self.tls {
            return Err("此 SOCKS5 TLS 配置请选 Xray 或 Mihomo".into());
        }
        let typ = match n.proto.as_str() {
            "VLESS" => "vless",
            "VMess" => "vmess",
            "Trojan" => "trojan",
            "Hysteria2" => "hysteria2",
            "Shadowsocks" => "shadowsocks",
            "TUIC" => "tuic",
            "AnyTLS" => "anytls",
            "SOCKS5" => "socks",
            "HTTP" => "http",
            _ => return Err("协议未适配".into()),
        };
        let mut out = json!({"type":typ,"tag":"proxy","server":n.server,"server_port":n.port});
        match n.proto.as_str() {
            "VLESS" | "VMess" | "TUIC" => {
                out["uuid"] = json!(self.user);
            }
            "SOCKS5" | "HTTP" => {
                out["username"] = json!(self.user);
                out["password"] = json!(self.password);
            }
            _ => {
                out["password"] = json!(self.password);
            }
        }
        if n.proto == "TUIC" {
            out["password"] = json!(self.password);
            out["congestion_control"] = json!(self.congestion);
            out["udp_relay_mode"] = json!(self.relay);
        }
        if n.proto == "VMess" {
            out["security"] = json!(self.cipher);
            out["alter_id"] = json!(self.alter_id);
        }
        if n.proto == "Shadowsocks" {
            out["method"] = json!(self.method);
        }
        if !self.flow.is_empty() {
            out["flow"] = json!(self.flow);
        }
        if !self.obfs.is_empty() {
            if n.proto != "Hysteria2" || self.obfs != "salamander" || self.obfs_password.is_empty()
            {
                return Err("混淆参数不完整或未适配".into());
            }
            out["obfs"] = json!({"type":"salamander","password":self.obfs_password});
        }
        if self.tls {
            let mut tls = json!({"enabled":true,"server_name":self.sni,"insecure":false});
            if !self.alpn.is_empty() {
                tls["alpn"] = json!(self.alpn);
            }
            if self.explicit_fp
                && matches!(n.proto.as_str(), "VLESS" | "VMess" | "Trojan" | "AnyTLS")
            {
                tls["utls"] = json!({"enabled":true,"fingerprint":self.fp});
            }
            if self.reality {
                if self.public_key.is_empty() {
                    return Err("Reality 缺少公钥".into());
                }
                tls["reality"] =
                    json!({"enabled":true,"public_key":self.public_key,"short_id":self.short_id});
                tls["utls"] = json!({"enabled":true,"fingerprint":self.fp});
            }
            out["tls"] = tls;
        }
        if self.network != "tcp" {
            out["transport"] = match self.network.as_str() {
                "ws" => {
                    let mut ws =
                        json!({"type":"ws","path":if self.path.is_empty(){"/"}else{&self.path}});
                    if !self.host.is_empty() {
                        ws["headers"] = json!({"Host":self.host});
                    }
                    ws
                }
                "grpc" => json!({"type":"grpc","service_name":self.service}),
                "httpupgrade" => json!({"type":"httpupgrade","host":self.host,"path":self.path}),
                _ => json!({"type":"http","host":[self.host],"path":self.path}),
            };
        }
        if !self.packet.is_empty() {
            out["packet_encoding"] = json!(self.packet);
        }
        Ok(sing_config(p, probe, stats, secret, Some(out)))
    }
    fn mihomo(
        &self,
        p: &Profile,
        n: &ProxyNode,
        probe: u16,
        stats: u16,
        secret: &str,
    ) -> Result<Value, String> {
        if !self.extra.is_null() {
            return Err("Mihomo 的 XHTTP 扩展参数尚未适配，请选择 Xray".into());
        }
        let typ = match n.proto.as_str() {
            "VLESS" => "vless",
            "VMess" => "vmess",
            "Trojan" => "trojan",
            "Hysteria2" => "hysteria2",
            "Shadowsocks" => "ss",
            "TUIC" => "tuic",
            "AnyTLS" => "anytls",
            "SOCKS5" => "socks5",
            "HTTP" => "http",
            _ => return Err("协议未适配".into()),
        };
        let mut out = json!({"name":"proxy","type":typ,"server":n.server,"port":n.port,"udp":true});
        match n.proto.as_str() {
            "VLESS" | "VMess" | "TUIC" => out["uuid"] = json!(self.user),
            "SOCKS5" | "HTTP" => {
                out["username"] = json!(self.user);
                out["password"] = json!(self.password);
            }
            _ => out["password"] = json!(self.password),
        }
        if n.proto == "TUIC" {
            out["password"] = json!(self.password);
            out["congestion-controller"] = json!(self.congestion);
            out["udp-relay-mode"] = json!(self.relay);
        }
        if n.proto == "VMess" {
            out["alterId"] = json!(self.alter_id);
            out["cipher"] = json!(self.cipher);
        }
        if n.proto == "Shadowsocks" {
            out["cipher"] = json!(self.method);
        }
        if !self.flow.is_empty() {
            out["flow"] = json!(self.flow);
        }
        if !self.obfs.is_empty() {
            if n.proto != "Hysteria2" || self.obfs != "salamander" || self.obfs_password.is_empty()
            {
                return Err("混淆参数不完整或未适配".into());
            }
            out["obfs"] = json!(self.obfs);
            out["obfs-password"] = json!(self.obfs_password);
        }
        if self.tls {
            if matches!(n.proto.as_str(), "VLESS" | "VMess" | "SOCKS5" | "HTTP") {
                out["tls"] = json!(true);
            }
            out["servername"] = json!(self.sni);
            out["sni"] = json!(self.sni);
            out["skip-cert-verify"] = json!(false);
            if self.explicit_fp {
                out["client-fingerprint"] = json!(self.fp);
            }
            if !self.alpn.is_empty() {
                out["alpn"] = json!(self.alpn);
            }
            if self.reality {
                if self.public_key.is_empty() {
                    return Err("Reality 缺少公钥".into());
                }
                out["client-fingerprint"] = json!(self.fp);
                out["reality-opts"] =
                    json!({"public-key":self.public_key,"short-id":self.short_id});
            }
        }
        if self.network != "tcp" {
            out["network"] = json!(if self.network == "http" {
                "h2"
            } else if self.network == "httpupgrade" {
                "ws"
            } else {
                &self.network
            });
            match self.network.as_str() {
                "ws" => {
                    out["ws-opts"] = json!({"path":if self.path.is_empty(){"/"}else{&self.path}});
                    if !self.host.is_empty() {
                        out["ws-opts"]["headers"] = json!({"Host":self.host});
                    }
                }
                "grpc" => out["grpc-opts"] = json!({"grpc-service-name":self.service}),
                "httpupgrade" => {
                    out["ws-opts"] = json!({"path":self.path,"headers":{"Host":self.host},"v2ray-http-upgrade":true})
                }
                "xhttp" => {
                    out["xhttp-opts"] = json!({"path":self.path,"host":self.host,"mode":if self.mode.is_empty(){"auto"}else{&self.mode}})
                }
                _ => out["h2-opts"] = json!({"host":[self.host],"path":self.path}),
            }
        }
        if !self.packet.is_empty() {
            out["packet-encoding"] = json!(self.packet);
        }
        Ok(mihomo_config(p, probe, stats, secret, out))
    }
}
fn sing_config(p: &Profile, probe: u16, stats: u16, secret: &str, out: Option<Value>) -> Value {
    let mut rules = vec![json!({"inbound":["probe"],"outbound":"proxy"})];
    if p.route == 0 {
        rules.extend([
            json!({"ip_is_private":true,"outbound":"direct"}),
            json!({"domain_suffix":["local","lan","home.arpa","msftconnecttest.com","msftncsi.com"],"outbound":"direct"}),
        ]);
    }
    let mut outbounds = Vec::with_capacity(2);
    if let Some(proxy) = out {
        outbounds.push(proxy);
    }
    outbounds.push(json!({"type":"direct","tag":"direct"}));
    json!({"log":{"level":"warn"},"inbounds":[{"type":"socks","listen":"127.0.0.1","listen_port":p.socks},{"type":"http","listen":"127.0.0.1","listen_port":p.http},{"type":"http","tag":"probe","listen":"127.0.0.1","listen_port":probe}],"outbounds":outbounds,"route":{"rules":rules,"final":if p.route==2{"direct"}else{"proxy"}},"experimental":{"clash_api":{"external_controller":format!("127.0.0.1:{stats}"),"secret":secret}}})
}
fn mihomo_config(p: &Profile, probe: u16, stats: u16, secret: &str, out: Value) -> Value {
    let mut rules = vec![format!("IN-PORT,{probe},proxy")];
    if p.route == 0 {
        rules.extend([
            "IP-CIDR,127.0.0.0/8,DIRECT,no-resolve".into(),
            "IP-CIDR,10.0.0.0/8,DIRECT,no-resolve".into(),
            "IP-CIDR,172.16.0.0/12,DIRECT,no-resolve".into(),
            "IP-CIDR,192.168.0.0/16,DIRECT,no-resolve".into(),
            "DOMAIN-SUFFIX,lan,DIRECT".into(),
            "DOMAIN-SUFFIX,local,DIRECT".into(),
        ]);
    }
    if p.route == 0 && p.bypass_china {
        rules.extend([
            "GEOSITE,cn,DIRECT".into(),
            "GEOIP,CN,DIRECT,no-resolve".into(),
        ]);
    }
    rules.push(format!(
        "MATCH,{}",
        if p.route == 2 { "DIRECT" } else { "proxy" }
    ));
    json!({"geodata-mode":true,"geo-auto-update":false,"port":p.http,"socks-port":p.socks,"allow-lan":false,"bind-address":"127.0.0.1","mode":"rule","log-level":"warning","external-controller":format!("127.0.0.1:{stats}"),"secret":secret,"listeners":[{"name":"probe","type":"http","listen":"127.0.0.1","port":probe}],"proxies":[out],"rules":rules,"profile":{"store-selected":false,"store-fake-ip":false}})
}

// Errors from NodeSpec may contain arbitrary provider-supplied keys. Only
// return fixed, non-secret categories to update history and notifications.
pub(crate) fn subscription_issue(n: &ProxyNode) -> Result<(), &'static str> {
    if n.proto == "WireGuard" {
        return Ok(());
    }
    if n.transport.is_empty() {
        let err = NodeSpec::parse(n).err().unwrap_or_default();
        return Err(if err.contains("跳过证书") {
            "节点要求关闭证书校验"
        } else if err.contains("认证") || err.contains("密码") {
            "节点缺少认证信息"
        } else if err.contains("公钥") {
            "REALITY 缺少公钥"
        } else if err.contains("指纹") {
            "证书指纹无效"
        } else if err.contains("端口") {
            "端口参数无效"
        } else if err.contains("重复") {
            "参数重复或冲突"
        } else if err.contains("传输") {
            "传输方式不支持"
        } else {
            "节点参数暂不支持"
        });
    }
    Ok(())
}

// Identity must not depend on the selected or installed core. A renamed
// TUIC node cannot be converted into an Xray outbound, for example.
pub(crate) fn same_endpoint(a: &ProxyNode, b: &ProxyNode) -> bool {
    if a.proto != b.proto || !a.server.eq_ignore_ascii_case(&b.server) || a.port != b.port {
        return false;
    }
    if a.proto == "WireGuard" {
        return matches!((xray_outbound(a),xray_outbound(b)),(Ok(x),Ok(y)) if x==y);
    }
    matches!((NodeSpec::parse(a),NodeSpec::parse(b)),(Ok(x),Ok(y)) if x==y)
}

pub(crate) fn xray_outbound(n: &ProxyNode) -> Result<Value, String> {
    if n.proto == "WireGuard" {
        return Ok(crate::wireguard::WireGuard::parse(&n.link)?.xray(n));
    }
    NodeSpec::parse(n)?.xray(n)
}
