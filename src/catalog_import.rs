//! Extract only node settings, never remote listeners, routes, DNS, proxy preferences or scripts.
use crate::{
    model::Subscription,
    parser::{self, ProxyNode},
};
use serde_json::{Value, json};
use std::collections::{HashMap, HashSet};

const BAD: &str = "节点参数不完整或暂不支持";
const FORMAT: &str = "订阅格式无效";
const EMPTY: &str = "未找到支持的节点";
const LIMIT: usize = 10000;
const TOO_MANY: &str = "订阅节点过多";

#[derive(Default, Debug)]
pub(crate) struct Catalog {
    pub nodes: Vec<ProxyNode>,
    pub skipped: usize,
    pub first_issue: String,
}
impl Catalog {
    fn reject(&mut self, pos: usize, reason: &'static str) {
        self.skipped += 1;
        if self.first_issue.is_empty() {
            self.first_issue = format!("第 {pos} 项：{reason}");
        }
    }
    fn push(&mut self, n: ProxyNode, pos: usize) {
        if let Err(why) = crate::engine::subscription_issue(&n) {
            self.reject(pos, why);
        } else {
            self.nodes.push(n);
        }
    }
}

pub fn parse(raw: &str, sub: &Subscription) -> Result<Catalog, String> {
    let decoded = parser::decoded_catalog(raw);
    let text = decoded.trim().trim_start_matches('\u{feff}').trim_start();
    let mut result = Catalog::default();
    if text.starts_with('<') {
        return Err("订阅返回了网页，请检查订阅地址".into());
    }
    let first = text
        .lines()
        .map(str::trim)
        .find(|l| !l.is_empty() && !l.starts_with(['#', ';']))
        .unwrap_or("");
    if first
        .split(['#', ';'])
        .next()
        .unwrap_or("")
        .trim()
        .eq_ignore_ascii_case("[interface]")
    {
        result.nodes = parser::parse_decoded(text, Some(sub.id.clone()), &sub.name);
    } else if text.starts_with(['{', '[']) {
        let v: Value = serde_json::from_str(text).map_err(|_| FORMAT)?;
        if let Some(servers) = v.get("servers") {
            // SIP008 v1: untyped Shadowsocks entries. Never interpret an
            // unrelated JSON server inventory or a plugin as a plain SS node.
            if v["version"] != 1 || v.get("outbounds").is_some() || v.get("proxies").is_some() {
                return Err(FORMAT.into());
            }
            let rows = servers.as_array().ok_or(FORMAT)?;
            if rows.len() > LIMIT {
                return Err(TOO_MANY.into());
            }
            let names = HashMap::from([(sub.id.clone(), sub.name.clone())]);
            for (i, row) in rows.iter().enumerate() {
                if !row.is_object()
                    || row.get("type").is_some()
                    || row.get("protocol").is_some()
                    || row.get("server_port").is_none()
                    || !matches!(
                        row.get("plugin"),
                        None | Some(Value::Null | Value::String(_))
                    )
                    || row["plugin_opts"].as_str().is_some_and(|s| !s.is_empty())
                {
                    result.reject(i + 1, "SS 节点或插件参数不支持");
                    continue;
                }
                let mut entry = row.clone();
                entry["tag"] = row["remarks"].clone();
                match convert(&entry, "shadowsocks", sub, &names) {
                    Ok(n) => result.push(n, i + 1),
                    Err(reason) => result.reject(i + 1, reason),
                }
            }
        } else if let Some(list) = v
            .as_array()
            .filter(|a| a.iter().any(|e| e.get("outbounds").is_some()))
        {
            // Some panels return one complete client profile per node. Keep
            // the profile's remarks if every outbound is just named "proxy".
            let mut entries = Vec::new();
            for profile in list {
                if profile.get("proxies").is_some() {
                    return Err(FORMAT.into());
                }
                let rows = profile["outbounds"].as_array().ok_or(FORMAT)?;
                if entries.len() + rows.len() > LIMIT {
                    return Err(TOO_MANY.into());
                }
                for out in rows {
                    let mut out = out.clone();
                    if out.is_object()
                        && profile["remarks"].is_string()
                        && matches!(out["tag"].as_str(), None | Some("" | "proxy"))
                    {
                        out["tag"] = profile["remarks"].clone();
                    }
                    entries.push(out);
                }
            }
            structured(&Value::Array(entries), sub, &mut result)?;
        } else {
            structured(&v, sub, &mut result)?;
        }
    } else if text.lines().any(|l| {
        let key = l
            .trim_start()
            .split_once(':')
            .map(|(k, _)| k.trim().trim_matches(['"', '\'']));
        key == Some("proxies")
    }) {
        // Deserialize only the catalogue. Unknown root fields (including rules,
        // providers and scripts) are ignored, never evaluated or fetched.
        #[derive(serde::Deserialize)]
        struct Clash {
            proxies: serde_yaml::Value,
            #[serde(default)]
            outbounds: Option<serde::de::IgnoredAny>,
        }
        let doc: Clash = serde_yaml::from_str(text).map_err(|_| "Clash 订阅格式无效")?;
        if doc.outbounds.is_some() {
            return Err(FORMAT.into());
        }
        let mut proxies = doc.proxies;
        proxies.apply_merge().map_err(|_| FORMAT)?;
        let entries = serde_json::to_value(proxies).map_err(|_| FORMAT)?;
        structured(&entries, sub, &mut result)?;
    } else {
        links(text, sub, &mut result)?;
    }
    let mut seen = HashSet::new();
    result.nodes.retain(|n| seen.insert(n.id.clone()));
    if result.nodes.is_empty() {
        return Err(if result.first_issue.is_empty() {
            EMPTY.into()
        } else {
            result.first_issue
        });
    }
    if result.nodes.len() > LIMIT {
        return Err(TOO_MANY.into());
    }
    Ok(result)
}

fn links(text: &str, sub: &Subscription, result: &mut Catalog) -> Result<(), String> {
    let mut count = 0;
    let has_links = text.contains("://");
    for (i, row) in text.lines().enumerate() {
        let line = row.trim().trim_start_matches('\u{feff}').trim();
        if line.is_empty() || line.starts_with(['#', ';']) {
            continue;
        }
        count += 1;
        if count > LIMIT {
            return Err(TOO_MANY.into());
        }
        if !line.contains("://") {
            if has_links {
                result.reject(i + 1, "无法识别的节点行");
            }
            continue;
        }
        if let Some(node) = parser::parse_decoded(line, Some(sub.id.clone()), &sub.name).pop() {
            result.push(node, i + 1)
        } else {
            result.reject(i + 1, "链接格式或协议不支持")
        }
    }
    Ok(())
}

fn structured(root: &Value, sub: &Subscription, result: &mut Catalog) -> Result<(), String> {
    if root.get("outbounds").is_some() && root.get("proxies").is_some() {
        return Err(FORMAT.into());
    }
    let list = root
        .as_array()
        .or_else(|| root["outbounds"].as_array())
        .or_else(|| root["proxies"].as_array())
        .ok_or(EMPTY)?;
    if list.len() > LIMIT {
        return Err(TOO_MANY.into());
    }
    let names = HashMap::from([(sub.id.clone(), sub.name.clone())]);
    for (i, entry) in list.iter().enumerate() {
        let kind = entry["type"]
            .as_str()
            .or_else(|| entry["protocol"].as_str())
            .ok_or(FORMAT)?
            .to_ascii_lowercase();
        if matches!(
            kind.as_str(),
            "direct"
                | "block"
                | "dns"
                | "selector"
                | "urltest"
                | "freedom"
                | "blackhole"
                | "select"
                | "url-test"
                | "fallback"
                | "load-balance"
                | "reject"
                | "reject-drop"
                | "pass"
        ) {
            continue;
        }
        // Do not invent a port. An individually recognisable entry can be
        // skipped; a record missing the entire endpoint and authentication
        // block is a malformed catalogue, not a supported partial update.
        if entry["protocol"].is_null()
            && matches!(
                kind.as_str(),
                "vless"
                    | "vmess"
                    | "trojan"
                    | "anytls"
                    | "ss"
                    | "shadowsocks"
                    | "tuic"
                    | "socks"
                    | "socks5"
                    | "http"
            )
            && entry["port"].is_null()
            && entry["server_port"].is_null()
        {
            if entry["uuid"].is_null()
                && entry["password"].is_null()
                && entry["username"].is_null()
                && !matches!(kind.as_str(), "socks" | "socks5" | "http")
            {
                return Err(format!("第 {} 项：缺少端口和认证信息", i + 1));
            }
            result.reject(i + 1, "缺少端口");
            continue;
        }
        match convert(entry, &kind, sub, &names) {
            Ok(node) => result.push(node, i + 1),
            Err(error) => result.reject(i + 1, error),
        }
    }
    Ok(())
}

fn convert(
    entry: &Value,
    kind: &str,
    sub: &Subscription,
    names: &HashMap<String, String>,
) -> Result<ProxyNode, &'static str> {
    let mut fields = if entry["protocol"].is_string() {
        xray(entry, kind)?
    } else {
        outbound(entry, kind)?
    };
    fields["subscriptionId"] = json!(sub.id);
    for key in ["shortId", "password", "auth", "obfsPassword"] {
        if let Some(value) = fields[key].as_u64() {
            fields[key] = json!(value.to_string());
        }
    }
    let proto = fields["protocol"].as_str().ok_or(BAD)?;
    let has = |k: &str| fields[k].as_str().is_some_and(|s| !s.is_empty());
    if !match proto {
        "vless" | "vmess" => has("uuid"),
        "shadowsocks" => has("cipher") && has("password"),
        "trojan" | "anytls" => has("password"),
        "hysteria2" => has("auth"),
        "tuic" => has("uuid") && has("password"),
        "socks" | "http" => !has("password") || has("uuid"),
        _ => return Err("暂不支持此协议"),
    } {
        return Err("节点缺少认证信息");
    }
    if fields["security"] == "reality" && !has("publicKey") {
        return Err("REALITY 缺少公钥");
    }
    if proto == "hysteria2" && fields["port"].is_null() {
        fields["port"] = json!(443)
    }
    for key in [
        "shortId",
        "certPin",
        "password",
        "auth",
        "uuid",
        "sni",
        "publicKey",
        "cipher",
        "flow",
        "path",
        "serviceName",
        "network",
        "security",
        "obfsPassword",
        "host",
        "fingerprint",
    ] {
        if !fields[key].is_null() && !fields[key].is_string() {
            return Err(BAD);
        }
    }
    for key in ["port", "alterId"] {
        if let Some(s) = fields[key].as_str() {
            fields[key] = json!(s.trim().parse::<u16>().map_err(|_| BAD)?);
        }
    }
    crate::migrate::node(&fields, names).map_err(|_| BAD)
}

fn alpn(v: &Value) -> Result<String, &'static str> {
    match v {
        Value::Null => Ok(String::new()),
        Value::String(s) => Ok(s.clone()),
        Value::Array(a) => Ok(a
            .iter()
            .map(|s| s.as_str().ok_or(BAD))
            .collect::<Result<Vec<_>, _>>()?
            .join(",")),
        _ => Err(BAD),
    }
}
fn outbound(v: &Value, kind: &str) -> Result<Value, &'static str> {
    let clash =
        v.get("server_port").is_none() && (v.get("port").is_some() || v.get("name").is_some());
    let tls = &v["tls"];
    let reality = if clash {
        &v["reality-opts"]
    } else {
        &tls["reality"]
    };
    let utls = &tls["utls"];
    let enabled = if clash { tls } else { &tls["enabled"] };
    let active = if enabled == true
        || enabled == 1
        || enabled
            .as_str()
            .is_some_and(|s| s.eq_ignore_ascii_case("true") || s == "1")
    {
        true
    } else if verified(enabled) {
        false
    } else {
        return Err("TLS 设置无效");
    };
    let real = if clash {
        reality.is_object()
    } else {
        reality["enabled"] == true
    };
    if !verified(&tls["insecure"])
        || !verified(&v["skip-cert-verify"])
        || !verified(&v["allowInsecure"])
        || !verified(&v["insecure"])
    {
        return Err("节点要求关闭证书校验");
    }
    if real && !active
        || v["detour"].as_str().is_some_and(|s| !s.is_empty())
        || v["plugin"].as_str().is_some_and(|s| !s.is_empty())
        || v["dialer-proxy"].is_string()
        || v["multiplex"]["enabled"] == true
        || v["smux"]["enabled"] == true
        || v["encryption"]
            .as_str()
            .is_some_and(|s| !matches!(s, "" | "none"))
        || (clash
            && kind != "hysteria2"
            && kind != "hy2"
            && v["fingerprint"].as_str().is_some_and(|s| !s.is_empty()))
        || tls["ech"]["enabled"] == true
        || !tls["certificate"].is_null()
        || !tls["certificate_path"].is_null()
        || !tls["certificate_public_key_sha256"].is_null()
        || (!clash && tls.is_object() && tls["enabled"].is_null())
        || v["version"]
            .as_str()
            .is_some_and(|ver| kind == "socks" && ver != "5")
    {
        return Err(BAD);
    }
    let tr = &v["transport"];
    let mut network = if clash {
        v["network"].as_str().unwrap_or("tcp")
    } else if tr.is_null() {
        "tcp"
    } else {
        tr["type"].as_str().ok_or(BAD)?
    };
    if matches!(kind, "hysteria2" | "hy2" | "tuic") && network == "udp" {
        network = "tcp"; // No additional stream transport around QUIC.
    }
    let ws = if clash {
        &v[match network {
            "h2" | "http" => "h2-opts",
            "xhttp" => "xhttp-opts",
            _ => "ws-opts",
        }]
    } else {
        tr
    };
    let grpc = if clash {
        &v["grpc-opts"]["grpc-service-name"]
    } else {
        &tr["service_name"]
    };
    let host = ws["headers"]
        .get("Host")
        .or_else(|| ws["headers"].get("host"))
        .or_else(|| ws.get("host"))
        .unwrap_or(&v["ws-headers"]["Host"]);
    let host = match host {
        Value::Array(a) if a.len() == 1 => &a[0],
        Value::String(_) | Value::Null => host,
        _ => return Err(BAD),
    };
    let proto = match kind {
        "ss" => "shadowsocks",
        "hy2" => "hysteria2",
        "socks5" => "socks",
        "https" => "http",
        p => p,
    };
    let user = if matches!(proto, "http" | "socks") {
        &v["username"]
    } else {
        &v["uuid"]
    };
    let fp = if clash {
        &v["client-fingerprint"]
    } else if utls["enabled"] == true {
        &utls["fingerprint"]
    } else {
        &Value::Null
    };
    let name = if clash { &v["name"] } else { &v["tag"] };
    let sni = if clash {
        v.get("servername")
            .filter(|s| s.as_str().is_some_and(|v| !v.is_empty()))
            .unwrap_or(&v["sni"])
    } else {
        &tls["server_name"]
    };
    let security = if real {
        "reality"
    } else if active
        || matches!(
            kind,
            "https" | "trojan" | "tuic" | "hysteria2" | "hy2" | "anytls"
        )
    {
        "tls"
    } else {
        "none"
    };

    let mut fields = json!({
        "protocol":proto,"name":name,"server":v["server"],"port":if clash{&v["port"]}else{&v["server_port"]},
        "uuid":user,"password":v["password"],"auth":v["password"],
        "cipher":if clash{&v["cipher"]}else{&v["method"]},
        "alpn":alpn(if clash {&v["alpn"]}else{&tls["alpn"]})?,
        "vmessCipher":if clash{&v["cipher"]}else{&v["security"]},
        "alterId":if clash{v.get("alterId").unwrap_or(&v["alter-id"])}else{&v["alter_id"]},
        "network":network,"flow":v["flow"],"security":security,
        "sni":sni,"fingerprint":fp,"path":ws.get("path").unwrap_or(&v["ws-path"]),"host":host,"serviceName":grpc,
        "packetEncoding":if clash{&v["packet-encoding"]}else{&v["packet_encoding"]}
    });
    if real {
        fields["publicKey"] = reality[if clash { "public-key" } else { "public_key" }].clone();
        fields["shortId"] = reality[if clash { "short-id" } else { "short_id" }].clone();
    }
    if network == "xhttp" {
        fields["mode"] = ws["mode"].clone();
        if !ws["extra"].is_null() {
            return Err(BAD);
        }
    }
    if network == "ws" && ws["v2ray-http-upgrade"] == true {
        fields["network"] = json!("httpupgrade");
    }
    if proto == "tuic" {
        if v["disable-sni"] == true || tls["disable_sni"] == true || !v["token"].is_null() {
            return Err(BAD);
        }
        fields["congestion"] = v[if clash {
            "congestion-controller"
        } else {
            "congestion_control"
        }]
        .clone();
        fields["relay"] = v[if clash {
            "udp-relay-mode"
        } else {
            "udp_relay_mode"
        }]
        .clone();
    }
    if proto == "anytls"
        && (network != "tcp" || real || tls["disable_sni"] == true || v["disable-sni"] == true)
    {
        return Err(BAD);
    }
    if proto == "hysteria2" {
        if clash {
            fields["certPin"] = v["fingerprint"].clone();
        }
        let ports = &v[if clash { "ports" } else { "server_ports" }];
        if !ports.is_null() {
            let range = alpn(ports)?.replace(':', "-");
            if range.is_empty() {
                return Err("端口范围无效");
            }
            fields["portRange"] = json!(range);
        }
        fields["obfs"] = if clash {
            v["obfs"].clone()
        } else {
            v["obfs"]["type"].clone()
        };
        fields["obfsPassword"] = if clash {
            v["obfs-password"].clone()
        } else {
            v["obfs"]["password"].clone()
        };
    }
    Ok(fields)
}

fn verified(v: &Value) -> bool {
    v.is_null()
        || v == false
        || v == 0
        || v.as_str()
            .is_some_and(|s| matches!(s.to_ascii_lowercase().as_str(), "" | "false" | "no" | "0"))
}
fn xray(v: &Value, kind: &str) -> Result<Value, &'static str> {
    let stream = &v["streamSettings"];
    let security = stream["security"].as_str().unwrap_or("none");
    let tls = if security == "reality" {
        &stream["realitySettings"]
    } else {
        &stream["tlsSettings"]
    };
    if !verified(&tls["allowInsecure"])
        || !v["proxySettings"].is_null()
        || v["mux"]["enabled"] == true
        || !tls["pinnedPeerCertSha256"].is_null()
        || !tls["pinnedPeerCertificateChainSha256"].is_null()
        || !tls["echConfigList"].is_null()
    {
        return Err(BAD);
    }
    let servers = &v["settings"][if matches!(kind, "vless" | "vmess") {
        "vnext"
    } else {
        "servers"
    }];
    let flat = servers.is_null() && v["settings"]["address"].is_string();
    let server = if flat {
        &v["settings"]
    } else {
        let [one] = servers.as_array().ok_or(BAD)?.as_slice() else {
            return Err(BAD);
        };
        one
    };
    let user = if flat {
        server
    } else {
        match &server["users"] {
            Value::Null => &Value::Null,
            Value::Array(a) if a.len() == 1 => &a[0],
            _ => return Err(BAD),
        }
    };
    if user["encryption"]
        .as_str()
        .is_some_and(|s| !matches!(s, "" | "none"))
    {
        return Err(BAD);
    }
    let network = stream["network"].as_str().unwrap_or("tcp");
    let ws = &stream[match network {
        "httpupgrade" => "httpupgradeSettings",
        "xhttp" => "xhttpSettings",
        _ => "wsSettings",
    }];
    if !ws["extra"].is_null() {
        return Err(BAD);
    }
    Ok(json!({
        "protocol":kind,"name":v["tag"],"server":server["address"],"port":server["port"],
        "uuid":user.get("id").unwrap_or(&user["user"]),"password":server.get("password").unwrap_or(&user["pass"]),
        "cipher":server["method"],"network":network,"flow":user["flow"],"sni":tls["serverName"],
        "vmessCipher":user["security"],"alterId":user["alterId"],
        "fingerprint":tls["fingerprint"],"security":security,
        "publicKey":tls.get("publicKey").unwrap_or(&tls["password"]),"shortId":tls["shortId"],
        "spiderX":tls["spiderX"],"mode":if network=="xhttp"{&ws["mode"]}else{&Value::Null},
        "alpn":alpn(&tls["alpn"])?,"path":ws["path"],"host":ws.get("host").unwrap_or(&ws["headers"]["Host"]),
        "serviceName":stream["grpcSettings"]["serviceName"]
    }))
}
