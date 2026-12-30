//! Validate the staged executable with Rain-generated data before publication.
//! Never read the current subscription, change system routes or open a listener.
use super::{AtomicU8, Duration, Engine, Instant, Path, stopped};
use crate::{
    kernel_process::{KernelProcess, LaunchLimit},
    model::Profile,
};
use serde_json::Value;

// Loopback and example.com are placeholders for check mode only. Exercise the
// same parser and serializers as normal profiles, including authenticated HTTP.
pub(crate) fn samples() -> Vec<crate::parser::ProxyNode> {
    use base64::Engine as _;
    let vmess=base64::engine::general_purpose::STANDARD.encode(serde_json::json!({"v":"2","add":"127.0.0.1","port":"443","id":"38d247a8-4ca2-4e6e-a697-e885762f5096","aid":"0","net":"ws","path":"/test","host":"example.com","tls":"tls","sni":"example.com"}).to_string());
    let links = format!(
        "vless://38d247a8-4ca2-4e6e-a697-e885762f5096@127.0.0.1:443?security=tls&sni=example.com&type=ws&host=example.com&path=%2Ftest\nvmess://{vmess}\ntrojan://test-password@127.0.0.1:443?sni=example.com\nhy2://test-password@127.0.0.1:443?sni=example.com&obfs=salamander&obfs-password=test-obfs\nss://YWVzLTEyOC1nY206dGVzdC1wYXNzd29yZA@127.0.0.1:443#SS"
    );
    let private = base64::engine::general_purpose::URL_SAFE_NO_PAD.encode([9u8; 32]);
    let peer = base64::engine::general_purpose::URL_SAFE_NO_PAD.encode([12u8; 32]);
    let links = format!(
        "{links}\ntuic://38d247a8-4ca2-4e6e-a697-e885762f5096:pass@127.0.0.1:443?sni=example.com&alpn=h3&congestion_control=cubic&udp_relay_mode=native\nwireguard://{private}@127.0.0.1:4411?address=10.47.0.2%2F32&publickey={peer}&mtu=1280&reserved=1,2,3&dns=10.47.0.1\nsocks5://user:pass@127.0.0.1:8080\nhttp://user:pass@127.0.0.1:8090\nhttps://user:pass@127.0.0.1:443?sni=example.com"
    );
    let links =
        format!("{links}\nanytls://test-password@127.0.0.1:8443?sni=example.com&insecure=0#AnyTLS");
    crate::parser::parse_share_links(&links, None, "local")
}

fn validate(
    engine: Engine,
    exe: &Path,
    cfg: &Value,
    feature: &str,
    stop: &AtomicU8,
    end: Instant,
) -> Result<(), String> {
    stopped(stop)?;
    let limit = LaunchLimit {
        stop: None,
        until: Some(end),
    };
    if limit.stopped() {
        return Err("兼容检查超时，未替换内核".into());
    }
    let child = KernelProcess::check_staged(engine, exe, cfg, limit)
        .map_err(|_| format!("无法检查新内核的 {feature} 配置，未替换内核"))?;
    loop {
        stopped(stop)?;
        if limit.stopped() {
            return Err("兼容检查超时，未替换内核".into());
        }
        match child.try_wait() {
            Ok(Some(status)) if status.success() => return Ok(()),
            Ok(None) => std::thread::sleep(limit.remaining(Duration::from_millis(15))),
            _ => return Err(format!("新内核未通过{feature}检查，未替换内核")),
        }
    }
}

pub(super) fn check(engine: Engine, exe: &Path, stop: &AtomicU8) -> Result<(), String> {
    stopped(stop)?;
    let end = Instant::now() + Duration::from_secs(15);
    let nodes = samples();
    if !crate::engine::PROTOCOLS
        .iter()
        .all(|&name| nodes.iter().any(|n| n.proto == name))
    {
        return Err("内核自检样本不完整，未替换内核".into());
    }
    let mut p = Profile {
        http: 36101,
        socks: 36102,
        bridge_port: Some(36105),
        ..Profile::default()
    };
    p.route_overrides
        .insert("example.org".into(), crate::routing::Path::Direct);
    // Check the bundled lists when present. First installation must also work
    // in an empty directory or when the old sing-box cannot compile them.
    let dir = exe.parent().ok_or("内核目录无效")?;
    let geo = match engine {
        Engine::Xray => ["geoip.dat", "geosite.dat"]
            .iter()
            .all(|f| dir.join(f).is_file()),
        Engine::SingBox => ["cn-ip.srs", "cn-site.srs"]
            .iter()
            .all(|f| dir.join(f).is_file()),
    };
    p.bypass_china = false;
    for n in nodes.iter().filter(|n| engine.supports(&n.proto)) {
        stopped(stop)?;
        let mut cfg = engine
            .config(&p, n, 36103, 36104, "local-validation")
            .map_err(|_| format!("无法生成 {} 自检配置，未替换内核", n.proto))?;
        crate::routing::named_inbound(engine, &mut cfg, 36105);
        validate(engine, exe, &cfg, &n.proto, stop, end)?;
    }
    // Validate the same known-good protocol a second time with local lists.
    // A damaged list should never be reported as a protocol incompatibility.
    if geo {
        p.bypass_china = true;
        let mut cfg = engine.config(&p, &nodes[0], 36103, 36104, "local-validation")?;
        if engine == Engine::SingBox {
            cfg["route"]["rule_set"] = serde_json::json!([
                {"type":"local","tag":"rain-cn","format":"binary","path":dir.join("cn-site.srs")},
                {"type":"local","tag":"rain-cn-ip","format":"binary","path":dir.join("cn-ip.srs")}
            ]);
            crate::routing::sing_china_rules(&mut cfg);
        }
        crate::routing::named_inbound(engine, &mut cfg, 36105);
        validate(engine, exe, &cfg, "国内分流规则", stop, end)?;
    }
    if engine == Engine::SingBox {
        p.bypass_china = false;
        for dual in [false, true] {
            let cfg = crate::tun::bridge_config(&p, &nodes[0], engine.file(), dual)?;
            let feature = if dual {
                "双栈 TUN 和 DNS"
            } else {
                "IPv4 TUN 和 DNS"
            };
            validate(engine, exe, &cfg, feature, stop, end)?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::sync::atomic::Ordering;
    #[test]
    fn cancel_before_staging_does_not_launch() {
        let stop = AtomicU8::new(2);
        for e in Engine::ALL {
            assert_eq!(check(e, Path::new("missing.exe"), &stop), stopped(&stop));
        }
        stop.store(0, Ordering::Release);
        assert!(
            validate(
                Engine::Xray,
                Path::new("missing.exe"),
                &Value::Null,
                "synthetic",
                &stop,
                Instant::now()
            )
            .unwrap_err()
            .contains("超时")
        );
    }

    #[test]
    #[ignore = "Validates all Rain adapters and TUN with both bundled Windows binaries"]
    fn staged_protocol_checks() {
        let stop = AtomicU8::new(0);
        for engine in Engine::ALL {
            let exe = crate::core::binary(engine.file());
            check(engine, &exe, &stop).unwrap();
            let bad = serde_json::json!({"inbounds":[{"type":"invalid","protocol":"invalid"}]});
            let result = validate(
                engine,
                &exe,
                &bad,
                "synthetic",
                &stop,
                Instant::now() + Duration::from_secs(6),
            );
            assert!(result.unwrap_err().contains("未替换内核"));
            println!(
                "{} adapters accepted, invalid configuration rejected",
                engine.label()
            );
        }
    }
}
