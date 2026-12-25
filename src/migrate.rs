//! One-way 0.3.1 import. No writes in the legacy directory or to a pre-existing profile.
use crate::{
    engine::Engine,
    model::*,
    parser::{ProxyNode, parse_share_links},
};
use base64::{Engine as _, engine::general_purpose::STANDARD};
use serde_json::{Value, json};
use std::{
    collections::{HashMap, HashSet},
    fs, io,
    path::Path,
};

fn bad() -> io::Error {
    io::Error::new(io::ErrorKind::InvalidData, "旧版 Rain 数据无法完整转换")
}
fn read(p: &Path) -> io::Result<Value> {
    use io::Read;
    let mut bytes = Vec::new();
    let cap = 16 * 1024 * 1024;
    fs::File::open(p)?.take(cap + 1).read_to_end(&mut bytes)?;
    if bytes.len() as u64 > cap {
        return Err(bad());
    }
    Ok(serde_json::from_slice(&bytes)?)
}
fn field<'a>(v: &'a Value, k: &str) -> &'a str {
    v[k].as_str().unwrap_or_default()
}
fn time(s: &str) -> u64 {
    chrono::DateTime::parse_from_rfc3339(s).map_or(0, |dt| dt.timestamp().max(0) as u64)
}
fn day(d: chrono::NaiveDate) -> u64 {
    (d - chrono::NaiveDate::from_ymd_opt(1970, 1, 1).unwrap())
        .num_days()
        .max(0) as u64
}
pub fn today() -> u64 {
    day(chrono::Local::now().date_naive())
}
fn enc(s: &str) -> String {
    url::form_urlencoded::byte_serialize(s.as_bytes())
        .collect::<String>()
        .replace('+', "%20")
}
pub(crate) fn node(v: &Value, subs: &HashMap<String, String>) -> io::Result<ProxyNode> {
    let f = |k: &str| field(v, k);
    let id = f("subscriptionId");
    let src = if id.is_empty() {
        ""
    } else {
        subs.get(id).ok_or_else(bad)?.as_str()
    };
    let server = f("server").trim_matches(['[', ']']);
    if server.is_empty() || server.contains(['/', '@', '#', '?', '\\']) {
        return Err(bad());
    }
    let port = v["port"]
        .as_u64()
        .filter(|p| (1..=65535).contains(p))
        .ok_or_else(bad)?;
    let addr = if server.contains(':') {
        format!("[{server}]:{port}")
    } else {
        format!("{server}:{port}")
    };
    let mut params = url::form_urlencoded::Serializer::new(String::new());
    let mut add = |key: &str, val: &str| {
        if !val.is_empty() {
            params.append_pair(key, val);
        }
    };
    let proto = f("protocol");
    if proto != "wireguard" {
        add("security", f("security"));
        add("sni", f("sni"));
        if proto == "tuic" {
            add("congestion_control", f("congestion"));
            add("udp_relay_mode", f("relay"));
            add("alpn", f("alpn"));
        } else if !matches!(proto, "socks" | "http") {
            if proto != "hysteria2" {
                add("type", f("network"))
            }
            for (key, k) in [
                ("pbk", "publicKey"),
                ("sid", "shortId"),
                ("spx", "spiderX"),
                ("fp", "fingerprint"),
                ("flow", "flow"),
                ("host", "host"),
                ("path", "path"),
                ("serviceName", "serviceName"),
                ("mode", "mode"),
                ("pinSHA256", "certPin"),
                ("mport", "portRange"),
                ("alpn", "alpn"),
                ("packetEncoding", "packetEncoding"),
                ("obfs", "obfs"),
                ("obfs-password", "obfsPassword"),
            ] {
                add(key, f(k))
            }
        }
    }
    let (scheme, user) = match proto {
        "vless" => ("vless", enc(f("uuid"))),
        "vmess" => ("vmess", String::new()),
        "trojan" => ("trojan", enc(f("password"))),
        "anytls" => ("anytls", enc(f("password"))),
        "shadowsocks" => (
            "ss",
            enc(&STANDARD.encode(format!("{}:{}", f("cipher"), f("password")))),
        ),
        "hysteria2" => ("hysteria2", enc(f("auth"))),
        "tuic" => ("tuic", format!("{}:{}", enc(f("uuid")), enc(f("password")))),
        "socks" | "http" => (
            proto,
            if f("uuid").is_empty() {
                String::new()
            } else {
                format!("{}:{}", enc(f("uuid")), enc(f("password")))
            },
        ),
        "wireguard" => {
            for (key, k) in [
                ("publickey", "wgPublicKey"),
                ("presharedkey", "wgPresharedKey"),
                ("address", "wgAddress"),
                ("allowedips", "wgAllowedIPs"),
                ("reserved", "wgReserved"),
                ("dns", "wgDNS"),
            ] {
                add(key, f(k))
            }
            for (key, k) in [("mtu", "wgMTU"), ("keepalive", "wgKeepalive")] {
                if let Some(n) = v[k].as_u64().filter(|n| *n > 0) {
                    add(key, &n.to_string())
                }
            }
            ("wireguard", enc(f("wgPrivateKey")))
        }
        _ => return Err(bad()),
    };
    let link = if proto == "vmess" {
        let j = json!({"ps":f("name"),"add":server,"port":port,"id":f("uuid"),"tls":f("security"),"fp":f("fingerprint"),"sni":f("sni"),"net":f("network"),"host":f("host"),"path":if f("network")=="grpc"{f("serviceName")}else{f("path")},"pbk":f("publicKey"),"sid":f("shortId"),"alpn":f("alpn"),"aid":v["alterId"].as_u64().unwrap_or(0),"scy":v["vmessCipher"].as_str().unwrap_or("auto")});
        format!("vmess://{}", STANDARD.encode(j.to_string()))
    } else {
        let auth = if user.is_empty() {
            user
        } else {
            format!("{user}@")
        };
        format!(
            "{scheme}://{auth}{addr}?{}#{}",
            params.finish(),
            enc(f("name"))
        )
    };
    let n = parse_share_links(&link, (!id.is_empty()).then(|| id.to_owned()), src)
        .pop()
        .ok_or_else(bad)?;
    if n.port != port as u16 || !n.server.eq_ignore_ascii_case(server) {
        return Err(bad());
    }
    Ok(n)
}
fn array(v: &Value) -> io::Result<&[Value]> {
    if v.is_null() {
        return Ok(&[]);
    }
    v.as_array().map(Vec::as_slice).ok_or_else(bad)
}
pub fn convert(root: &Path) -> io::Result<Profile> {
    let s = read(&root.join("state.json"))?;
    let a = &s["settings"];
    if s["version"] != 1 || !a.is_object() {
        return Err(bad());
    }
    let mut p = Profile::default();
    let flag = |k: &str| a[k].as_bool().unwrap_or(false);
    if !p.ports(&a["socksPort"].to_string(), &a["httpPort"].to_string()) {
        return Err(bad());
    }
    p.route = match field(a, "routingMode") {
        "global" => 1,
        "direct" => 2,
        "rule" | "" => 0,
        _ => return Err(bad()),
    };
    p.automatic = flag("autoUpdate");
    p.interval = match a["autoUpdateHours"].as_u64().unwrap_or(0) {
        0 => 12,
        h @ 1..=720 => h as u16,
        _ => return Err(bad()),
    };
    p.system_proxy = flag("systemProxy");
    p.tun = flag("tun");
    p.bypass_china = a["bypassChina"].as_bool().unwrap_or(true);
    p.close_to_tray = flag("closeToTray");
    p.tcp_only = flag("tcpOnly");
    p.restart_kernel = flag("autoRestartKernel");
    p.repair_proxy = flag("autoRepairProxy");
    if !field(a, "dns").is_empty() {
        p.dns = field(a, "dns").to_owned()
    }
    // All supported legacy protocols used Xray, even when the mapping was implicit.
    p.choose_engine("Hysteria2", Engine::Xray);
    let mut subs = HashMap::new();
    for v in array(&s["subscriptions"])? {
        let (id, name) = (field(v, "id").to_owned(), field(v, "name").to_owned());
        if id.is_empty() || subs.insert(id.clone(), name.clone()).is_some() {
            return Err(bad());
        }
        let q = &v["quota"];
        let usage = crate::model::SubscriptionUsage::from_counters(
            q["upload"].as_u64(),
            q["download"].as_u64(),
            q["total"].as_u64(),
        );
        p.subs.push(Subscription {
            id,
            name,
            url: field(v, "url").to_owned(),
            enabled: v["disabled"] != true,
            updated: time(field(v, "updatedAt")),
            attempted: time(field(v, "attemptedAt")),
            partial: false,
            usage,
        });
    }
    let mut ids = HashMap::new();
    let mut new_ids = HashSet::new();
    for v in array(&s["nodes"])? {
        let n = node(v, &subs)?;
        let old = field(v, "id");
        if old.is_empty()
            || ids.insert(old, n.id.clone()).is_some()
            || !new_ids.insert(n.id.clone())
        {
            return Err(bad());
        }
        Engine::Xray
            .config(&p, &n, 24001, 24002, "")
            .map_err(|_| bad())?;
        p.nodes.push(n);
    }
    p.primary = s["primarySubscriptionId"].as_str().map(str::to_owned);
    p.selected = ids.get(field(&s, "selectedId")).cloned();
    p.backups = array(&a["backupNodeIds"])?
        .iter()
        .filter_map(|x| ids.get(x.as_str()?).cloned())
        .collect();
    p.normalize();

    for r in array(&s["subscriptionRecords"])?.iter().take(2000) {
        p.records.push(Record {
            name: field(r, "name").into(),
            when: time(field(r, "start")),
            source: field(r, "host").into(),
            count: r["nodeCount"].as_u64().unwrap_or_default() as usize,
            elapsed: r["elapsedMs"].as_u64().unwrap_or_default(),
            status: field(r, "result").into(),
            trigger: field(r, "trigger").into(),
        });
    }
    let usage = root.join("usage.json");
    let external = if usage.try_exists()? {
        Some(read(&usage)?)
    } else {
        None
    };
    let days = match &external {
        Some(u) if u["Version"] == 1 => &u["Days"],
        Some(_) => return Err(bad()),
        None => &s["dailyUsage"],
    };
    for d in array(days)? {
        let date = day(
            chrono::NaiveDate::parse_from_str(field(d, "date"), "%Y-%m-%d").map_err(|_| bad())?,
        );
        let bytes = d["upload"]
            .as_u64()
            .unwrap_or(0)
            .saturating_add(d["download"].as_u64().unwrap_or(0));
        p.daily.push((date, bytes));
    }
    if let Ok(a) = read(&root.join("appearance.json")) {
        let file = field(&a, "wallpaper");
        let dir = root.join("wallpapers");
        if !file.is_empty()
            && !file.contains(['/', '\\', ':'])
            && let Ok(path) = dir.join(file).canonicalize()
            && path.is_file()
            && path.parent() == dir.canonicalize().ok().as_deref()
        {
            p.optics.background = Background::File(path);
        }
        if let Some(b) = a["cardBlur"].as_f64() {
            p.optics.blur = (b.clamp(0., 1.) * 16.) as f32
        }
    }
    Ok(p)
}
fn import(root: &Path, path: &Path) -> io::Result<Profile> {
    if path.try_exists()? || !root.join("state.json").try_exists()? {
        return Profile::read(path);
    }
    let p = convert(root)?;
    if let Err(e) = p.save_new(path)
        && e.kind() != io::ErrorKind::AlreadyExists
    {
        return Err(e);
    }
    Profile::read(path)
}
pub fn load(path: &Path) -> io::Result<Profile> {
    if let Some(dir) = std::env::var_os("APPDATA") {
        let root = std::path::PathBuf::from(dir).join("Rain");
        if path == root.join("native/rain-rust.json")
            && !std::env::args_os().any(|a| a == "--data-dir")
        {
            return import(&root, path);
        }
    }
    Profile::read(path)
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    #[ignore = "read-only local compatibility audit"]
    fn installed_inventory() {
        let root = std::path::PathBuf::from(std::env::var_os("APPDATA").unwrap()).join("Rain");
        let before = read(&root.join("state.json")).unwrap();
        let p = convert(&root).unwrap();
        assert_eq!(p.nodes.len(), array(&before["nodes"]).unwrap().len());
        assert_eq!(p.subs.len(), array(&before["subscriptions"]).unwrap().len());
        for n in &p.nodes {
            let e = Engine::selected(&p, n).unwrap();
            let cfg = e.config(&p, n, 23001, 23002, "").unwrap();
            crate::core::validate(e, &cfg).unwrap();
        }
        assert_eq!(before, read(&root.join("state.json")).unwrap());
        println!(
            "validated nodes={}, subscriptions={}, days={}, visible={}",
            p.nodes.len(),
            p.subs.len(),
            p.daily.len(),
            p.nodes().count()
        );
    }

    #[test]
    fn migration_is_atomic_and_refresh_keeps_selection() {
        let dir =
            std::env::temp_dir().join(format!("Rain-migration-fixture-{}", std::process::id()));
        fs::create_dir_all(&dir).unwrap();
        let src = dir.join("state.json");
        let target = dir.join("native/profile.json");
        fs::write(&src, b"broken").unwrap();
        assert!(import(&dir, &target).is_err() && !target.exists());
        let state = json!({"version":1,"settings":{"socksPort":1081,"httpPort":1082,"autoUpdateHours":720,"tun":true,"bypassChina":false,"backupNodeIds":["b"]},"subscriptions":[{"id":"s","name":"local","url":"https://example.org"}],"nodes":[{"id":"b","name":"one","subscriptionId":"s","protocol":"socks","port":1080,"server":"127.0.0.1"},{"id":"a","name":"two","subscriptionId":"s","protocol":"hysteria2","auth":"a+b:/&","port":443,"server":"example.org","certPin":"aa".repeat(32),"portRange":"443-500"}],"selectedId":"a"});
        let mut state = state;
        state["subscriptions"][0]["quota"] = json!({"download": 490, "total": 2048});
        fs::write(&src, state.to_string()).unwrap();
        let mut p = import(&dir, &target).unwrap();
        assert_eq!(p.subs[0].usage.quota, Some((490, 2048)));
        assert_eq!(p.backups.len(), 1);
        assert!(p.tun && !p.bypass_china && p.interval == 720);
        let links = format!(
            "socks://127.0.0.1:1080#new\nhy2://a%2Bb%3A%2F%26@example.org:443?mport=443-500&pinSHA256={}#changed",
            "aa".repeat(32)
        );
        assert!(p.replace("s", parse_share_links(&links, Some("s".into()), "local")));
        assert_eq!(p.current().unwrap().name, "changed");
        assert_eq!(p.backups[0], p.nodes[0].id);
        assert_eq!(read(&src).unwrap(), state);
        fs::write(&src, b"broken").unwrap();
        assert!(import(&dir, &target).unwrap().tun);
        fs::remove_file(target).unwrap();
        fs::remove_file(src).unwrap();
        fs::remove_dir(dir.join("native")).unwrap();
        fs::remove_dir(dir).unwrap();
    }
}
