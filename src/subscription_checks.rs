use super::*;
use crate::{app::RainApp, model::Profile};
use std::{
    fs,
    io::{BufRead, BufReader, Write},
    net::TcpListener,
    thread,
    time::Instant,
};

fn sub(url: &str, id: &str) -> Subscription {
    Subscription {
        name: id.into(),
        id: id.into(),
        url: url.into(),
        enabled: true,
        updated: 0,
        attempted: 0,
        partial: false,
        usage: Default::default(),
    }
}
fn serve(responses: Vec<String>) -> (u16, thread::JoinHandle<Vec<String>>) {
    let listener = TcpListener::bind("127.0.0.1:0").unwrap();
    listener.set_nonblocking(true).unwrap();
    let port = listener.local_addr().unwrap().port();
    let h = thread::spawn(move || {
        let mut logs = Vec::new();
        for reply in responses {
            let t = Instant::now();
            let mut s = loop {
                if let Ok((s, _)) = listener.accept() {
                    break s;
                }
                assert!(
                    t.elapsed() < Duration::from_secs(4),
                    "request never arrived"
                );
                thread::sleep(Duration::from_millis(2));
            };
            // Accepted sockets inherit nonblocking mode on Windows. The HTTP
            // request can arrive a moment after the TCP handshake.
            s.set_nonblocking(false).unwrap();
            s.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
            let mut request = String::new();
            let mut reader = BufReader::new(&s);
            while !request.ends_with("\r\n\r\n") {
                if reader.read_line(&mut request).unwrap() == 0 {
                    break;
                }
            }
            logs.push(request);
            let _ = s.write_all(reply.as_bytes());
        }
        logs
    });
    (port, h)
}
fn ok(body: &str) -> String {
    format!(
        "HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: {}\r\nSubscription-Userinfo: download=17; total=456\r\n\r\n{}",
        body.len(),
        body
    )
}
fn pump(app: &mut RainApp, ctx: &egui::Context) {
    let time = Instant::now();
    loop {
        app.poll(ctx);
        if app.subscription_job.is_none() {
            break;
        }
        assert!(time.elapsed() < Duration::from_secs(6));
        thread::sleep(Duration::from_millis(3));
    }
}

#[test]
#[ignore = "Opt-in check of one enabled subscription through the active Rain proxy; no profile writes"]
fn live_quota_without_cached_catalogue() {
    let index = std::env::var("RAIN_USAGE_CHECK_INDEX")
        .unwrap()
        .parse::<usize>()
        .unwrap();
    let file = std::path::PathBuf::from(std::env::var_os("APPDATA").unwrap())
        .join("Rain/native/rain-rust.json");
    let installed = Profile::read(&file).unwrap();
    let old = &installed.subs[index];
    assert!(old.enabled && old.url.starts_with("https://"));
    let source = sub(&old.url, "isolated");
    let path =
        std::env::temp_dir().join(format!("rain-usage-isolated-{}.json", std::process::id()));
    assert!(!path.exists());
    let mut app = RainApp::load(path.clone());
    let ctx = egui::Context::default();
    app.p.automatic = false;
    app.p.subs.push(source.clone());
    app.p.normalize();
    assert!(app.p.nodes.is_empty() && app.p.subs[0].usage == SubscriptionUsage::default());
    let t = Instant::now();
    app.subscription_job = Some(crate::runtime::Worker::start(
        crate::runtime::Job::Refresh(source, false, Some(installed.http)),
        ctx.clone(),
    ));
    while app.subscription_job.is_some() {
        assert!(t.elapsed() < Duration::from_secs(24));
        app.poll(&ctx);
        thread::sleep(Duration::from_millis(10));
    }
    let s = &app.p.subs[0];
    let n = app.p.nodes.len();
    let old_count = installed
        .nodes
        .iter()
        .filter(|n| n.src_id.as_ref() == Some(&old.id))
        .count();
    println!(
        "start_nodes=0 start_quota=none fresh_nodes={n} original_count={old_count} elapsed_ms={} counters={} has_total={} balance_only={} partial={}",
        t.elapsed().as_millis(),
        s.usage.quota.is_some(),
        s.usage.quota.is_some_and(|(_, t)| t > 0),
        s.usage.remaining.is_some(),
        s.partial
    );
    assert!(s.updated > 0 && n > 0 && !s.partial);
    let (used, total) = s.usage.quota.expect("missing counters after fresh request");
    assert!(total > 0 && s.usage.remaining.is_none());
    assert_eq!(
        crate::pages::amount(s),
        format!(
            "{} / {}",
            crate::model::bytes(used),
            crate::model::bytes(total)
        )
    );
    let reopened: Profile = serde_json::from_slice(&serde_json::to_vec(&app.p).unwrap()).unwrap();
    assert!(reopened.subs[0].usage == s.usage && reopened.nodes.len() == n && !path.exists());
    println!("fresh_counters_to_ui=true serde_round_trip=true no_disk_copy=true");
}

#[test]
fn first_refresh_is_not_lost_to_another_task_and_stale_updates_do_not_replace_nodes() {
    use crate::runtime::{Job, Worker};
    let (port, history) = serve(vec![
        ok("socks5://192.0.2.1:9111#initial"),
        ok("socks5://192.0.2.2:9222#second"),
        ok("<html>login</html>"),
        "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n".into(),
        ok("socks5://192.0.2.3:9333#fresh"),
    ]);
    let tmp = std::env::temp_dir().join(format!(
        "rain-catalog-{}-{}",
        std::process::id(),
        crate::model::now()
    ));
    fs::create_dir(&tmp).unwrap();
    let path = tmp.join("new").join("rain-rust.json");
    let mut app = RainApp::load(path.clone());
    let ctx = egui::Context::default();
    assert!(app.p.nodes.is_empty() && app.p.subs.is_empty() && !path.exists());
    for id in ["one", "two", "disabled"] {
        let mut s = sub(
            &format!("http://127.0.0.1:{port}/{id}?token=private-test"),
            id,
        );
        s.enabled = id != "disabled";
        app.p.subs.push(s);
    }
    app.check_scope();
    app.job = Some(Worker::start(
        Job::Test(vec![], Box::new(Profile::default())),
        ctx.clone(),
    ));
    app.enqueue_refresh("one", &ctx);
    assert!(app.refreshing("one") && app.job.is_some());
    app.enqueue_refresh("two", &ctx);
    app.enqueue_refresh("two", &ctx);
    pump(&mut app, &ctx);
    assert_eq!(app.p.nodes.len(), 2);
    assert!(app.p.current().is_some_and(|n| n.name == "initial"));
    let stamp = app.p.subs[0].updated;
    assert!(stamp > 0);
    for expected in ["订阅返回了网页，请检查订阅地址", "订阅服务器返回 HTTP 403"]
    {
        app.enqueue_refresh("one", &ctx);
        pump(&mut app, &ctx);
        assert_eq!(app.p.records[0].status, expected);
        assert_eq!(app.p.subs[0].updated, stamp);
        assert_eq!(app.p.subs[0].usage.quota, Some((17, 456)));
        assert_eq!(app.p.current().unwrap().name, "initial");
    }
    app.p.automatic = true;
    app.p.subs[0].attempted = 1;
    app.p.subs[0].updated = 1;
    app.p.save(&path).unwrap();
    let mut reopened = RainApp::load(path.clone());
    pump(&mut reopened, &ctx);
    assert_eq!(reopened.p.records[0].trigger, "定时");
    assert_eq!(reopened.p.records.len(), 5);
    assert!(reopened.p.nodes.iter().any(|n| n.name == "fresh"));
    assert!(!reopened.p.nodes.iter().any(|n| n.name == "initial"));
    assert!(
        !serde_json::to_string(&reopened.p.records)
            .unwrap()
            .contains("private-test")
    );
    reopened.p.save(&path).unwrap();
    let mut again = RainApp::load(path.clone());
    pump(&mut again, &ctx);
    assert_eq!(again.p.records.len(), 5);
    assert_eq!(again.p.nodes.len(), 2);
    assert_eq!(again.p.subs[2].attempted, 0);
    fs::remove_file(path).unwrap();
    fs::remove_dir(tmp.join("new")).unwrap();
    fs::remove_dir(tmp).unwrap();
    let requests = history.join().unwrap();
    assert_eq!(requests.len(), 5);
    assert!(
        requests
            .iter()
            .all(|r| r.contains("v2rayN/") && !r.contains("disabled"))
    );
}

#[test]
fn proxy_is_explicit_and_failure_never_falls_back_to_direct() {
    let target = TcpListener::bind("127.0.0.1:0").unwrap();
    target.set_nonblocking(true).unwrap();
    let url = format!("http://{}/sub?key=123", target.local_addr().unwrap());
    let (port, h) = serve(vec![ok("socks5://192.0.2.1:12345#via-proxy")]);
    let stop = AtomicBool::new(false);
    let (nodes, q) = load(&sub(&url, "x"), Some(port), &stop).unwrap();
    assert_eq!(nodes.nodes[0].name, "via-proxy");
    assert_eq!(q.quota, Some((17, 456)));
    assert!(h.join().unwrap()[0].starts_with(&format!("GET {url} HTTP/1.1")));
    assert!(load(&sub(&url, "x"), Some(port), &stop).is_err());
    assert_eq!(
        target.accept().unwrap_err().kind(),
        std::io::ErrorKind::WouldBlock
    );
}
#[test]
fn http_status_redirects_truncation_and_length_are_checked() {
    let redirect =
        "HTTP/1.1 302 Found\r\nLocation: /next\r\nConnection: close\r\nContent-Length: 0\r\n\r\n";
    let (port, history) = serve(vec![
        redirect.into(),
        ok("socks5://192.0.2.1:8444#redirect"),
        "HTTP/1.1 206 Partial Content\r\nContent-Length: 0\r\n\r\n".into(),
        "HTTP/1.1 200 OK\r\nContent-Length: 8388609\r\n\r\n".into(),
        "HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\nsocks5://127.0.0.1:8444#truncated".into(),
        "HTTP/1.1 302 Found\r\nLocation: file:///C:/ignored\r\n\r\n".into(),
        ok(""),
        ok("not a catalogue"),
        ok("socks5://127.0.0.1:443#notice"),
        ok("socks5://192.0.2.1:443#设备过多"),
    ]);
    let s = sub(&format!("http://127.0.0.1:{port}/sub?token=hidden"), "x");
    let stop = AtomicBool::new(false);
    assert_eq!(load(&s, None, &stop).unwrap().0.nodes[0].name, "redirect");
    for msg in [
        "HTTP 206",
        "过大",
        "不完整",
        "跳转",
        "为空",
        "未找到",
        "本机",
        "服务商提示",
    ] {
        let err = load(&s, None, &stop).unwrap_err();
        assert!(err.contains(msg) && !err.contains("hidden"), "{err}");
    }
    assert!(history.join().unwrap()[1].starts_with("GET /next "));
}
#[test]
fn cancellation_stops_a_stalled_response() {
    let srv = TcpListener::bind("127.0.0.1:0").unwrap();
    srv.set_nonblocking(true).unwrap();
    let url = format!("http://{}/test", srv.local_addr().unwrap());
    let stop = AtomicBool::new(false);
    thread::scope(|scope| {
        let worker = scope.spawn(|| load(&sub(&url, "x"), None, &stop));
        let start = Instant::now();
        let mut s = loop {
            if let Ok((s, _)) = srv.accept() {
                break s;
            }
            if start.elapsed() > Duration::from_secs(4) || worker.is_finished() {
                stop.store(true, Ordering::Release);
                panic!("local test request did not reach the listener");
            }
            thread::sleep(Duration::from_millis(2));
        };
        s.set_nonblocking(false).unwrap();
        s.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
        assert!(s.read(&mut [0; 512]).unwrap() > 0);
        let start = Instant::now();
        stop.store(true, Ordering::Release);
        assert_eq!(worker.join().unwrap().unwrap_err(), "已取消");
        assert!(start.elapsed() < Duration::from_secs(2));
    });
}
#[test]
#[ignore = "run with tools/subscription-tls-lab.py on an isolated loopback service only"]
fn local_verified_https() {
    let port = std::env::var("RAIN_LOCAL_TLS_PORT")
        .unwrap()
        .parse::<u16>()
        .unwrap();
    let ca = reqwest::Certificate::from_der(
        &fs::read(std::env::var_os("RAIN_LOCAL_TLS_ROOT").unwrap()).unwrap(),
    )
    .unwrap();
    let stop = AtomicBool::new(false);
    let url = |path: &str| sub(&format!("https://127.0.0.1:{port}{path}"), "x");
    let trusted = || Client::builder().add_root_certificate(ca.clone());
    assert!(
        fetch(&url("/untrusted"), None, &stop, Client::builder())
            .unwrap_err()
            .contains("证书")
    );
    for (pos, suffix) in [".json", ".sing-box.json", ".yaml", ".txt"]
        .into_iter()
        .enumerate()
    {
        let address = url(&format!("/sub/temporary/alan-neo{suffix}"));
        let (catalog, usage) = fetch(&address, None, &stop, trusted()).unwrap();
        let nodes = catalog.nodes;
        assert_eq!(nodes.len(), 2);
        assert_eq!(nodes[0].server, format!("192.0.2.{}", pos + 1));
        assert_eq!(nodes[0].transport, "TCP / TLS");
        assert_eq!(nodes[1].transport, "TCP / REALITY");
        assert_eq!(usage.quota, Some((23, 130)));
    }
    assert!(
        fetch(&url("/downgrade"), None, &stop, trusted())
            .unwrap_err()
            .contains("不安全")
    );
    assert!(
        fetch(&url("/oversize"), None, &stop, trusted())
            .unwrap_err()
            .contains("过大")
    );
    assert!(
        fetch(&url("/stalled"), None, &stop, trusted())
            .unwrap_err()
            .contains("超时")
    );
}

#[test]
fn catalogue_parsing_is_atomic_and_keeps_transport_settings() {
    use crate::catalog_import::parse;
    use base64::{Engine as _, engine::general_purpose::STANDARD};
    use serde_json::json;
    let s = sub("https://example.invalid/sub", "s");
    let id = "00000000-0000-4000-8000-000000000001";
    let xray = json!({"outbounds":[
        {"tag":"A","protocol":"vless","settings":{"vnext":[{"address":"192.0.2.6","port":443,"users":[{"id":id,"encryption":"none"}]}]},
        "streamSettings":{"network":"ws","security":"tls","tlsSettings":{"serverName":"edge.invalid","alpn":["h2"]},
        "wsSettings":{"path":"/t","headers":{"Host":"web.invalid"}}}},
        {"protocol":"freedom"}],"inbounds":[{"port":1}]});
    let b = STANDARD.encode(xray.to_string());
    let nodes = parse(&b, &s).unwrap().nodes;
    assert_eq!(nodes.len(), 1);
    assert_eq!(nodes[0].transport, "WS / TLS");
    let config = crate::engine::xray_outbound(&nodes[0]).unwrap();
    assert_eq!(config["streamSettings"]["wsSettings"]["path"], "/t");
    assert_eq!(
        config["streamSettings"]["tlsSettings"]["serverName"],
        "edge.invalid"
    );
    let mut broken = xray;
    broken["outbounds"][0]["streamSettings"]["tlsSettings"]["allowInsecure"] = json!(true);
    assert!(parse(&broken.to_string(), &s).is_err());
    let vless = json!({"type":"vless","tag":"Example","uuid":id,"server":"2001:db8::3","server_port":443,"tls":{"enabled":true,"server_name":"site.invalid"}});
    let good = json!({"outbounds":[vless,{"type":"selector","outbounds":["Example"]}]});
    let mut bad = good.clone();
    bad["outbounds"][1] = json!({"type":"vless","server":"invalid"});
    assert!(parse(&bad.to_string(), &s).is_err());
    let node = parse(&good.to_string(), &s).unwrap().nodes.pop().unwrap();
    assert_eq!(node.server, "2001:db8::3");
    assert_eq!(node.src_id.as_deref(), Some("s"));
    assert_eq!(node.transport, "TCP / TLS");
}

#[test]
fn mixed_fresh_reload_guard_and_recovery() {
    let good = "vless://00000000-0000-4000-8000-000000000001@192.0.2.1:443?security=tls&type=ws&host=a.invalid&path=%2Fws&quicSecurity=none&pcs=#first";
    let bad = "hy2://private@192.0.2.3:443?insecure=TRUE#secret";
    let second = "trojan://valid-test@192.0.2.5:8443#changed";
    let (port, history) = serve(vec![
        ok(&format!(
            "{good}\n{bad}\nother://should-not-leak@x.invalid:23"
        )),
        ok(&format!("{second}\n{bad}")),
        ok(second),
    ]);
    let dir = std::env::temp_dir().join(format!(
        "rain-provider-{}-{}",
        std::process::id(),
        crate::model::now()
    ));
    fs::create_dir(&dir).unwrap();
    let path = dir.join("new.json");
    let ctx = egui::Context::default();
    let mut app = RainApp::load(path.clone());
    assert!(app.p.nodes.is_empty() && !path.exists());
    app.p
        .subs
        .push(sub(&format!("http://127.0.0.1:{port}/feed"), "s"));
    app.check_scope();
    app.enqueue_refresh("s", &ctx);
    pump(&mut app, &ctx);
    assert_eq!(app.p.nodes.len(), 1);
    assert_eq!(app.p.subs[0].updated, 0);
    assert!(app.p.records[0].status.starts_with("部分导入 · 跳过 2 项"));
    assert!(!app.p.records[0].status.contains("private"));
    app.p.save(&path).unwrap();
    let mut app = RainApp::load(path.clone());
    assert_eq!(app.p.current().unwrap().name, "first");
    assert!(app.p.subs[0].partial);
    app.enqueue_refresh("s", &ctx);
    pump(&mut app, &ctx);
    assert!(app.p.records[0].status.starts_with("保留原列表"));
    assert_eq!(app.p.nodes[0].name, "first");
    assert_eq!(app.p.subs[0].updated, 0);
    app.enqueue_refresh("s", &ctx);
    pump(&mut app, &ctx);
    assert_eq!(app.p.current().unwrap().name, "changed");
    assert!(!app.p.subs[0].partial);
    assert_eq!(app.p.records[0].status, "已更新");
    assert!(app.p.subs[0].updated > 0);
    assert_eq!(history.join().unwrap().len(), 3);
    fs::remove_file(path).unwrap();
    fs::remove_dir(dir).unwrap();
}

#[test]
fn default_params_and_ss_encodings_keep_real_fields() {
    use crate::{catalog_import::parse, engine::xray_outbound};
    use base64::{
        Engine as _,
        engine::general_purpose::{STANDARD, STANDARD_NO_PAD, URL_SAFE, URL_SAFE_NO_PAD},
    };
    let source = sub("https://example.invalid/sub", "s");
    let pin = "a1".repeat(32);
    let hy = format!(
        "hy2://user%3Akey@[2001:db8::1]?sni=t.invalid&pinSHA256={pin}&mport=21000-22000&insecure=false&type=hysteria#hy"
    );
    let cfg = xray_outbound(&parse(&hy, &source).unwrap().nodes[0]).unwrap();
    assert_eq!(cfg["settings"]["port"], 443);
    assert_eq!(
        cfg["streamSettings"]["hysteriaSettings"]["auth"],
        "user:key"
    );
    assert_eq!(
        cfg["streamSettings"]["tlsSettings"]["pinnedPeerCertSha256"],
        pin
    );
    assert_eq!(
        cfg["streamSettings"]["finalmask"]["udp"][0]["settings"]["remotePorts"],
        "21000-22000"
    );
    for extra in [
        "&insecure=1",
        "&skip-cert-verify=True",
        "&mport=12345",
        "&pinSHA256=bad",
        "&quicSecurity=aes-128-gcm",
        "&pcs=active",
        "&pcs=&pcs=",
    ] {
        let bad = format!("{}{}", hy.split_once('#').unwrap().0, extra);
        assert!(parse(&bad, &source).is_err());
    }
    for b in [STANDARD, STANDARD_NO_PAD, URL_SAFE, URL_SAFE_NO_PAD] {
        let ss = format!(
            "ss://{}#Test",
            b.encode("aes-128-gcm:A+B/:&@?@192.0.2.4:8388")
        );
        let cfg = xray_outbound(&parse(&b.encode(ss), &source).unwrap().nodes[0]).unwrap();
        assert_eq!(cfg["settings"]["password"], "A+B/:&@?");
        assert_eq!(cfg["settings"]["port"], 8388);
    }
}

const PANEL_YAML: &str = r#"# comment URL https://example.test/ is not a node
mixed-port: 9876
dns: {enable: true, nameserver: [1.1.1.1]}
common: &common
  server: example.com
  port: '443'
  tls: true
  servername: example.com
proxies:
  - {name: 'VLESS # name', type: vless, server: '2001:db8::1', port: 443, uuid: 00000000-0000-4000-8000-000000000001, tls: true, servername: example.com, client-fingerprint: chrome, flow: xtls-rprx-vision, reality-opts: {public-key: uu8iLVn_anZ2vF8zqpg41Hghxvsn1plQ2fuvBhtS1go, short-id: abcd}}
  - <<: *common
    name: VMess
    type: vmess
    uuid: 00000000-0000-4000-8000-000000000001
    alterId: 0
    cipher: auto
    network: ws
    ws-opts:
      path: '/socket?x=https://example.test/'
      headers: {Host: ws.example.com}
  - {name: Trojan, type: trojan, server: example.com, port: 443, password: 'test # password', sni: example.com, network: grpc, grpc-opts: {grpc-service-name: tunnel}}
  - {name: SS, type: ss, server: example.com, port: 8388, cipher: aes-128-gcm, password: test-password, udp: true}
  - {name: H2, type: hysteria2, server: example.com, password: test-password, sni: example.com, ports: '20000-20100', alpn: [h3], fingerprint: 'aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'}
  - {name: SOCKS, type: socks5, server: localhost, port: 1080, username: user, password: pass}
  - {name: HTTP, type: http, server: example.com, port: 443, username: user, password: pass, tls: true, sni: example.com}
  - {name: TUIC, type: tuic, server: example.com, port: 8443, uuid: 00000000-0000-4000-8000-000000000001, password: 'pw', congestion-controller: cubic, udp-relay-mode: native, sni: example.com, alpn: [h3]}
proxy-groups:
  - {name: test, type: select, proxies: [VMess]}
rules:
  - MATCH,test
"#;

#[test]
fn clash_multi_protocol_roundtrip_and_rejections() {
    use crate::{
        catalog_import::parse,
        engine::{Engine, xray_outbound},
    };
    use base64::{Engine as _, engine::general_purpose::STANDARD_NO_PAD};
    let s = sub("https://example.invalid/sub", "test");
    for input in [PANEL_YAML.to_string(), STANDARD_NO_PAD.encode(PANEL_YAML)] {
        let report = parse(&input, &s).unwrap();
        assert_eq!(report.skipped, 0, "{}", report.first_issue);
        assert_eq!(report.nodes.len(), 8);
        let n = &report.nodes;
        assert_eq!(
            (n[0].name.as_str(), n[0].port, n[0].server.as_str()),
            ("VLESS # name", 443, "2001:db8::1")
        );
        let cfg = |i: usize| xray_outbound(&n[i]).unwrap();
        assert_eq!(
            cfg(0)["streamSettings"]["realitySettings"]["shortId"],
            "abcd"
        );
        assert_eq!(
            cfg(1)["streamSettings"]["wsSettings"]["path"],
            "/socket?x=https://example.test/"
        );
        assert_eq!(
            cfg(1)["streamSettings"]["wsSettings"]["host"],
            "ws.example.com"
        );
        assert_eq!(cfg(2)["settings"]["password"], "test # password");
        assert_eq!(
            cfg(2)["streamSettings"]["grpcSettings"]["serviceName"],
            "tunnel"
        );
        assert_eq!(cfg(3)["settings"]["method"], "aes-128-gcm");
        assert_eq!(
            cfg(4)["streamSettings"]["tlsSettings"]["pinnedPeerCertSha256"],
            "a".repeat(64)
        );
        assert_eq!(
            cfg(4)["streamSettings"]["finalmask"]["udp"][0]["settings"]["remotePorts"],
            "20000-20100"
        );
        assert_eq!(cfg(5)["settings"]["pass"], "pass");
        assert_eq!(cfg(6)["streamSettings"]["security"], "tls");
        let tuic = Engine::SingBox
            .config(&Profile::default(), &n[7], 31001, 31002, "check")
            .unwrap();
        assert_eq!(tuic["outbounds"][0]["congestion_control"], "cubic");
        assert_eq!(tuic["outbounds"][0]["password"], "pw");
    }
    for invalid in [
        "proxies: []",
        "proxies: [{server: 192.0.2.1, type: ss}]",
        "proxies: [{type: vless, port: 443, server: test.invalid, uuid: fake, skip-cert-verify: true}]",
        "proxies: [{type: trojan, password: secret, server: x.invalid, port: 443}]\n---\nproxies: []",
        "proxies: *missing",
        "proxies: &bad [*bad]",
    ] {
        let err = parse(invalid, &s).unwrap_err();
        assert!(!err.contains("secret"), "{err}");
    }
}
#[test]
#[ignore = "uses local core validators without opening a network connection"]
fn provider_config_validation() {
    let s = sub("https://example.invalid/sub", "test");
    let report = crate::catalog_import::parse(PANEL_YAML, &s).unwrap();
    assert_eq!(report.nodes.len(), 8);
    for n in report.nodes {
        let p = Profile::default();
        let e = crate::engine::Engine::selected(&p, &n).unwrap();
        let cfg = e.config(&p, &n, 34561, 34562, "check").unwrap();
        crate::core::validate(e, &cfg).unwrap_or_else(|reason| panic!("{}: {reason}", n.proto));
        println!("{} {}: validated", n.proto, e.label());
    }
}

#[test]
fn tuic_renamed_selected_and_backup_survive_refresh_without_xray() {
    use crate::catalog_import::parse;
    let s = sub("https://example.invalid/feed", "s");
    let mut p = Profile::default();
    p.subs.push(s.clone());
    p.replace("s", parse(PANEL_YAML, &s).unwrap().nodes);
    let tuic = p.nodes[7].id.clone();
    p.selected = Some(tuic.clone());
    let fresh = PANEL_YAML.replace("name: TUIC", "name: NewTUIC");
    assert!(p.update_catalog("s", parse(&fresh, &s).unwrap().nodes, true));
    assert_eq!(p.current().unwrap().id, tuic);
    assert!(p.release_session_node());
    assert_eq!(p.current().unwrap().name, "NewTUIC");
    p.backups.push(p.selected.take().unwrap());
    p.selected = Some(p.nodes[1].id.clone());
    p.replace("s", parse(PANEL_YAML, &s).unwrap().nodes);
    assert_eq!(p.backups, vec![tuic]);
    p.replace(
        "s",
        parse(&fresh.replace("'pw'", "'changed'"), &s)
            .unwrap()
            .nodes,
    );
    assert!(p.backups.is_empty());
}

#[test]
fn xray_profile_list_retains_distinct_identity_and_ignores_client_settings() {
    use crate::{catalog_import::parse, engine::xray_outbound};
    use serde_json::json;
    let s = sub("https://example.invalid/sub", "s");
    let sample = |name: &str, server: &str| {
        json!({
        "remarks":name,"inbounds":[{"port":9876}],"outbounds":[
            {"tag":"proxy","protocol":"vless","settings":{"address":server,"port":"443","id":"00000000-0000-4000-8000-000000000001","encryption":"none"},
             "streamSettings":{"network":"raw","security":"reality","realitySettings":{"serverName":"edge.invalid","password":"uu8iLVn_anZ2vF8zqpg41Hghxvsn1plQ2fuvBhtS1go","shortId":"0abc","spiderX":"/test"}}},
            {"protocol":"freedom","tag":"direct"}
        ]})
    };
    let profiles = json!([sample("A", "192.0.2.1"), sample("B", "192.0.2.2")]);
    let c = parse(&profiles.to_string(), &s).unwrap();
    assert_eq!(c.nodes.len(), 2);
    assert_eq!(c.skipped, 0);
    assert_eq!(c.nodes[1].name, "B");
    assert_eq!(c.nodes[1].server, "192.0.2.2");
    assert_eq!(
        xray_outbound(&c.nodes[0]).unwrap()["streamSettings"]["realitySettings"]["spiderX"],
        "/test"
    );
}

fn balance_feed(label: &str) -> String {
    use base64::{Engine as _, engine::general_purpose::STANDARD};
    let b64 = STANDARD.encode(format!(
        "socks5://192.0.2.1:1080#{label}\nsocks5://192.0.2.2:1080#套餐到期：长期有效\nsocks5://192.0.2.3:1080#Japan01"
    ));
    ok(&b64).replace("Subscription-Userinfo: download=17; total=456\r\n", "")
}
#[test]
fn balance_probe_uses_same_endpoint_and_never_replaces_the_catalogue() {
    let (port, h) = serve(vec![
        balance_feed("[SS] 剩余流量：2.5 GB"),
        "HTTP/1.1 200 OK\r\nSubscription-Userinfo: UpLoad=20; download=110\r\nSubscription-Userinfo: total=500;expire=\r\nContent-Length: 99887766\r\nConnection: close\r\n\r\n".into(),
    ]);
    let target = TcpListener::bind("127.0.0.1:0").unwrap();
    target.set_nonblocking(true).unwrap();
    let url = format!("http://{}/sub?opaque=lab", target.local_addr().unwrap());
    let (catalog, usage) = load(&sub(&url, "a"), Some(port), &AtomicBool::new(false)).unwrap();
    assert_eq!(usage.quota, Some((130, 500)));
    assert!(usage.remaining.is_none());
    assert_eq!(catalog.nodes.len(), 1);
    assert_eq!(catalog.nodes[0].name, "Japan01");
    let requests = h.join().unwrap();
    assert!(requests[0].starts_with(&format!("GET {url} ")) && requests[0].contains("v2rayN/"));
    assert!(
        requests[1].starts_with(&format!("HEAD {url} ")) && requests[1].contains("Clash.Meta/")
    );
    assert_eq!(
        target.accept().unwrap_err().kind(),
        std::io::ErrorKind::WouldBlock
    );
}
#[test]
fn quotas_do_not_confuse_used_remaining_unknown_or_zero() {
    let (port, h) = serve(vec![
        balance_feed("Traffic Left: 2.5 GiB"),
        "HTTP/1.1 405 Method Not Allowed\r\nContent-Length: 0\r\n\r\n".into(),
        balance_feed("剩余流量：0 B"),
        "HTTP/1.1 302 Found\r\nLocation: /bad\r\nSubscription-Userinfo: upload=99\r\n\r\n".into(),
        ok("socks5://192.0.2.3:1080#Japan01")
            .replace("download=17; total=456", "download=0; total=80"),
        ok("socks5://192.0.2.3:1080#Japan01").replace("download=17; total=456", "total=80"),
    ]);
    let mut s = sub(&format!("http://127.0.0.1:{port}/sub"), "x");
    for (quota, remaining, text) in [
        (None, Some(5 << 29), "剩余 2.50 GB"),
        (None, Some(0), "剩余 0 B"),
        (Some((0, 80)), None, "0 B / 80 B"),
        (None, None, "无"),
    ] {
        let (nodes, usage) = load(&s, None, &AtomicBool::new(false)).unwrap();
        assert_eq!(nodes.nodes.len(), 1);
        assert_eq!(usage, SubscriptionUsage { quota, remaining });
        s.usage = usage;
        s = serde_json::from_value(serde_json::to_value(&s).unwrap()).unwrap();
        assert_eq!(crate::pages::amount(&s), text);
    }
    assert_eq!(h.join().unwrap().len(), 6);
    assert_eq!(
        quota("upload=1, Download=4;total=10; expire="),
        Some((5, 10))
    );
    assert_eq!(quota("upload=2;download=3;total=;expire="), Some((5, 0)));
    for raw in [
        "download=4; download=5",
        "upload=0; download=-1",
        "upload=18446744073709551615;download=1",
    ] {
        assert!(quota(raw).is_none());
    }
    for invalid in [
        "-1GB",
        "5 Gbps",
        "5 GB / 10 GB",
        "2026-11-30",
        "3.3.4 TB",
        "18446744073709551615 PB",
    ] {
        assert!(traffic_bytes(invalid).is_none());
    }
}

#[test]
fn provider_headers_do_not_become_nodes_and_limit_is_enforced() {
    let (port, h) = serve(vec![ok(
        "socks5://192.0.2.1:1080#剩余流量：20GB\nsocks5://127.0.0.1:1090#local\nsocks5://192.0.2.3:1090#ok",
    )]);
    let s = sub(&format!("http://127.0.0.1:{port}/sub"), "s");
    let result = load(&s, None, &AtomicBool::new(false)).unwrap();
    assert_eq!(result.0.nodes.len(), 1);
    assert_eq!(result.0.nodes[0].name, "ok");
    assert_eq!(h.join().unwrap().len(), 1);
    let over = "unsupported://192.0.2.1:443\n".repeat(10001);
    assert_eq!(
        crate::catalog_import::parse(&over, &s).unwrap_err(),
        "订阅节点过多"
    );
}

#[test]
fn auth_and_ports_are_not_guessed() {
    use crate::{catalog_import::parse, engine::xray_outbound};
    use base64::{Engine as _, engine::general_purpose::STANDARD};
    let s = sub("https://invalid.test/feed", "s");
    for secret in ["a:b%2Bc", "a%3Ab%2Bc"] {
        let c = parse(&format!("trojan://{secret}@192.0.2.2:443"), &s).unwrap();
        assert_eq!(
            xray_outbound(&c.nodes[0]).unwrap()["settings"]["password"],
            "a:b+c"
        );
    }
    let raw = serde_json::json!({"id":"00000000-0000-4000-8000-000000000001","add":"example.invalid","tls":"tls","net":"ws"});
    assert!(parse(&format!("vmess://{}", STANDARD.encode(raw.to_string())), &s).is_err());
    let r = parse(
        "proxies: [{name: hy, type: hysteria2, server: 192.0.2.3, password: 123456, network: udp}]",
        &s,
    )
    .unwrap();
    assert_eq!(
        xray_outbound(&r.nodes[0]).unwrap()["streamSettings"]["hysteriaSettings"]["auth"],
        "123456"
    );
}

#[test]
fn panel_exports_survive_conversion_without_dropping_security_or_auth() {
    use crate::{
        catalog_import::parse,
        engine::{Engine, xray_outbound},
    };
    use base64::{Engine as _, engine::general_purpose::STANDARD};
    use serde_json::json;
    let s = sub("https://invalid.test/feed", "test");
    let id = "00000000-0000-4000-8000-000000000001";
    let vm = json!({"add":"192.0.2.10","port":"443","id":id,"net":"ws","type":"ws","host":"s.invalid","path":"/ws","tls":"tls"});
    let encoded = STANDARD.encode(vm.to_string());
    let login = STANDARD.encode("local:pass:word");
    let r=parse(&format!("vmess://{encoded}\nvmess://{id}@192.0.2.3:443?encryption=auto&type=grpc&serviceName=test&security=tls\nvless://{id}@192.0.2.2:443?type=ws&servername=d.invalid&mode=multi&security=tls\nsocks://{login}@192.0.2.6:1080\nhttp://{login}@192.0.2.7:8043\nanytls://a%3Ab@192.0.2.8:443?sni=host.invalid&insecure=0"),&s).unwrap();
    assert_eq!(r.skipped, 0, "{}", r.first_issue);
    assert_eq!(r.nodes.len(), 6);
    let cfg = |i: usize| xray_outbound(&r.nodes[i]).unwrap();
    assert_eq!(cfg(0)["streamSettings"]["wsSettings"]["path"], "/ws");
    assert_eq!(
        cfg(1)["streamSettings"]["grpcSettings"]["serviceName"],
        "test"
    );
    assert_eq!(
        cfg(2)["streamSettings"]["tlsSettings"]["serverName"],
        "d.invalid"
    );
    for i in [3, 4] {
        assert_eq!(cfg(i)["settings"]["pass"], "pass:word");
    }
    let p = Profile::default();
    let n = &r.nodes[5];
    assert_eq!(Engine::selected(&p, n).unwrap(), Engine::SingBox);
    let config = Engine::SingBox
        .config(&p, n, 31110, 31111, "example")
        .unwrap();
    let ob = &config["outbounds"][0];
    assert_eq!(ob["type"], "anytls");
    assert_eq!(ob["password"], "a:b");
    assert_eq!(ob["tls"]["insecure"], false);
    assert_eq!(ob["tls"]["server_name"], "host.invalid");
    for bad in [
        "anytls://192.0.2.8:443",
        "anytls://a@192.0.2.8:443?insecure=1",
        "trojan://local@192.0.2.1:443?sni=x.invalid&servername=y.invalid",
    ] {
        assert!(parse(bad, &s).is_err());
    }
}

#[test]
fn sip008_and_mixed_structured_feeds() {
    use crate::{catalog_import::parse, engine::xray_outbound};
    let s = sub("https://invalid.test/feed", "id");
    let body = serde_json::json!({"version":1,"servers":[
        {"remarks":"One","id":"unique","server":"192.0.2.1","server_port":443,"method":"aes-128-gcm","password":"a+/b:c","plugin":"","plugin_opts":""},
        {"remarks":"Two","server":"192.0.2.2","server_port":443,"method":"aes-128-gcm","password":"other","plugin":"unsupported"}]});
    let c = parse(&body.to_string(), &s).unwrap();
    assert_eq!((c.nodes.len(), c.skipped), (1, 1));
    assert_eq!(c.nodes[0].name, "One");
    assert_eq!(
        xray_outbound(&c.nodes[0]).unwrap()["settings"]["password"],
        "a+/b:c"
    );
    let mut wrong = body;
    wrong["version"] = 2.into();
    assert!(parse(&wrong.to_string(), &s).is_err());
    let c=parse("proxies:\n  - {type: anytls, password: secret, server: 192.0.2.2, port: 443, sni: edge.invalid}\n  - {type: trojan, server: 192.0.2.3, password: example}",&s).unwrap();
    assert_eq!((c.nodes.len(), c.skipped), (1, 1));
    assert_eq!(c.nodes[0].proto, "AnyTLS");
    assert!(c.first_issue.contains("缺少端口"));
}

#[test]
fn hy2_authority_and_query_port_sets_are_lossless() {
    use crate::{
        catalog_import::parse,
        engine::{same_endpoint, xray_outbound},
    };
    let s = sub("https://invalid.test/feed", "test");
    let get = |v: &str| parse(v, &s).unwrap().nodes.remove(0);
    let uri = "hy2://name%3Ap%40ss@[2001:db8::1]:443,2048-2200,8443/?sni=quic.invalid#test";
    let a = get(uri);
    let b = get(
        "hy2://name%3Ap%40ss@[2001:db8::1]:443/?sni=quic.invalid&mport=443,2048-2200,8443#test",
    );
    assert!(same_endpoint(&a, &b));
    assert_eq!(a.port, 443);
    assert_eq!(a.server, "2001:db8::1");
    let cfg = xray_outbound(&a).unwrap();
    assert_eq!(
        cfg["streamSettings"]["hysteriaSettings"]["auth"],
        "name:p@ss"
    );
    assert_eq!(
        cfg["streamSettings"]["finalmask"]["udp"][0]["settings"]["remotePorts"],
        "443,2048-2200,8443"
    );
    let mode = &cfg["streamSettings"]["finalmask"]["udp"][0]["settings"]["mode"];
    assert!(
        mode.as_str()
            .unwrap()
            .split(',')
            .any(|m| m == "intervalremote")
    );
    let single = get("hy2://p@edge.invalid:443?sni=quic.invalid");
    assert!(xray_outbound(&single).unwrap()["streamSettings"]["finalmask"].is_null());
    assert!(a.has_hop_range() && b.has_hop_range());
    assert!(!single.has_hop_range());
    assert!(!get("hy2://p@edge.invalid:443?mport=443-443").has_hop_range());
    for bad in [
        "0-443",
        "600-500",
        "1-65536",
        "1,,443",
        "1,2-",
        "1-3,2-5,host",
        "443,,110",
    ] {
        assert!(parse(&format!("hy2://p@edge.invalid:{bad}"), &s).is_err());
    }
    assert!(parse("hy2://p@edge.invalid:443,8080?mport=1234-2234", &s).is_err());
}
