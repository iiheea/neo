use crate::{engine::Engine, model::Profile, parser::parse_share_links};
use std::{
    fs,
    io::Write,
    os::windows::process::CommandExt,
    process::{Command, Stdio},
    time::{Duration, Instant},
};
fn samples() -> Vec<crate::parser::ProxyNode> {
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
    let nodes = parse_share_links(&links, None, "test");
    assert_eq!(nodes.len(), crate::engine::PROTOCOLS.len() + 1);
    nodes
}
#[test]
fn displayed_transport_is_not_inferred_from_names_or_substrings() {
    use base64::Engine as _;
    let plain = base64::engine::general_purpose::STANDARD.encode(
        serde_json::json!({"add":"proxy.example","port":443,"id":"test","net":"ws","tls":""})
            .to_string(),
    );
    let vless = "vless://not-for-display@[2001:db8::11]:8443";
    let nodes = parse_share_links(
        &format!(
            "{vless}?type=grpc&security=reality&pbk=test#TLS\n{vless}?security=none&path=type=ws#REALITY\nvmess://{plain}\n{vless}?type=ws&security=tls#plain"
        ),
        None,
        "",
    );
    assert_eq!(nodes.len(), 4);
    for (node, expected) in nodes
        .iter()
        .zip(["gRPC / REALITY", "TCP", "WS", "WS / TLS"])
    {
        assert_eq!(node.transport, expected);
        let details = node.connection_details();
        assert!(!details.contains("not-for-display"));
        let spec = crate::engine::xray_outbound(node).unwrap();
        assert_eq!(spec["protocol"], node.proto.to_ascii_lowercase());
        assert_eq!(spec["settings"]["vnext"][0]["address"], node.server);
        assert_eq!(spec["settings"]["vnext"][0]["port"], node.port);
    }
    assert!(
        nodes[0]
            .connection_details()
            .contains("[2001:db8::11]:8443")
    );
    let many = samples();
    assert_eq!(
        many.iter()
            .map(|n| n.transport.as_str())
            .collect::<Vec<_>>(),
        [
            "WS / TLS",
            "WS / TLS",
            "TCP / TLS",
            "QUIC / UDP",
            "TCP",
            "QUIC / UDP",
            "UDP",
            "TCP",
            "TCP",
            "TCP / TLS",
            "TCP / TLS"
        ]
    );
}
#[test]
fn restore_the_endpoint_together_without_reusing_another_servers_results() {
    let mut node = samples()[0].clone();
    let original_id = node.id.clone();
    node.name = "自定义名称".into();
    node.proto = "HTTP".into();
    node.server = "other.example".into();
    node.port = 1111;
    node.real_ms = 252;
    node.tcp_ms = 83;
    Profile::record_exit(&mut node, "de");
    node.restore_endpoint();
    assert_eq!(node.name, "自定义名称");
    assert_eq!(node.id, original_id);
    assert_eq!(node.proto, "VLESS");
    assert_eq!(node.transport, "WS / TLS");
    assert_eq!(node.server, "127.0.0.1");
    assert_eq!(node.port, 443);
    assert_eq!((node.real_ms, node.tcp_ms), (0, 0));
    assert!(!node.exit.confirmed);
    Profile::record_exit(&mut node, "jp");
    node.real_ms = 381;
    node.restore_endpoint();
    assert!(node.exit.confirmed && node.real_ms == 381);
    node.link = node.link.replace("127.0.0.1", "changed.example");
    node.restore_endpoint();
    assert_eq!(node.server, "127.0.0.1");
}
#[test]
fn protocol_selection_and_configs() {
    let nodes = samples();
    let mut p = Profile {
        route: 1,
        ..Default::default()
    };
    for n in &nodes {
        for engine in Engine::ALL {
            let before = p.engine_for(&n.proto);
            if !engine.supports(&n.proto) {
                assert!(!p.choose_engine(&n.proto, engine));
                assert_eq!(before, p.engine_for(&n.proto));
                assert!(engine.config(&p, n, 24680, 24681, "test").is_err());
                continue;
            }
            assert!(p.choose_engine(&n.proto, engine));
            assert_eq!(Engine::selected(&p, n).unwrap(), engine);
            let value = engine
                .config(&p, n, 24680, 24681, "isolated-test-secret")
                .unwrap_or_else(|e| panic!("{} {}: {e}", n.proto, engine.label()));
            if engine == Engine::Mihomo {
                assert_eq!(value["proxies"][0]["server"], "127.0.0.1");
                assert_eq!(value["secret"], "isolated-test-secret");
            } else {
                assert!(!value["outbounds"].as_array().unwrap().is_empty());
            }
        }
    }
    for engine in [Engine::SingBox, Engine::Mihomo] {
        let mut n = nodes[0].clone();
        n.link.push_str("&allowInsecure=1");
        assert!(engine.config(&p, &n, 24680, 24681, "secret").is_err());
        n = nodes[0].clone();
        n.link.push_str("&plugin=unsupported");
        assert!(engine.config(&p, &n, 24680, 24681, "secret").is_err());
    }
}
#[test]
fn mapping_save_and_legacy_migration() {
    let path = std::env::temp_dir().join(format!("rain-next-profile-{}.json", std::process::id()));
    let mut p = Profile::default();
    p.engines = [2, 1, 2, 2, 1];
    p.optics.background = crate::model::Background::File("my-wallpaper.png".into());
    p.save(&path).unwrap();
    let loaded = Profile::read(&path).unwrap();
    assert_eq!(loaded.engines, p.engines);
    assert_eq!(loaded.optics, p.optics);
    let mut old = serde_json::to_value(&p).unwrap();
    old.as_object_mut().unwrap().remove("extra_engines");
    fs::write(&path, serde_json::to_vec(&old).unwrap()).unwrap();
    let mut upgraded = Profile::read(&path).unwrap();
    assert_eq!(upgraded.engines, p.engines);
    assert_eq!(upgraded.engine_for("TUIC"), Engine::SingBox);
    assert!(upgraded.choose_engine("TUIC", Engine::Mihomo));
    assert!(upgraded.choose_engine("HTTP", Engine::SingBox));
    assert!(!upgraded.choose_engine("TUIC", Engine::Xray));
    upgraded.save(&path).unwrap();
    let again = Profile::read(&path).unwrap();
    assert_eq!(again.engines, p.engines);
    assert_eq!(again.engine_for("TUIC"), Engine::Mihomo);
    assert_eq!(again.engine_for("HTTP"), Engine::SingBox);
    p.engines = [99, 0, 0, 0, 0];
    p.save(&path).unwrap();
    assert_eq!(Profile::read(&path).unwrap().engines, [0, 0, 0, 0, 0]);
    fs::remove_file(path).unwrap();
}
#[test]
fn windows_layout_uses_client_area() {
    use egui::{Pos2, Rect, vec2};
    for (w, h) in [
        (640., 620.),
        (920., 620.),
        (1120., 760.),
        (1280., 720.),
        (1920., 1080.),
        (2560., 1440.),
    ] {
        let area = Rect::from_min_size(Pos2::ZERO, vec2(w, h));
        let layout = crate::layout::WindowLayout::new(area);
        assert!(area.contains_rect(layout.sidebar));
        assert!(area.contains_rect(layout.content));
        assert!(!layout.sidebar.intersects(layout.content));
        assert!(layout.content.width() > 300.);
        assert_eq!(layout.content.top(), 34.);
        assert_eq!(layout.content.bottom(), h - 24.);
        assert_eq!(layout.sidebar.top(), layout.content.top());
        assert_eq!(layout.sidebar.bottom(), layout.content.bottom());
        assert!((layout.sidebar.width() - 206.).abs() < 0.001);
        let nav = crate::layout::primary_navigation(layout.sidebar);
        assert!(layout.sidebar.contains_rect(nav));
        assert!(nav.top() > layout.sidebar.top() + 48.);
        assert!(nav.bottom() < layout.sidebar.bottom() - 51.);
        assert!(w - layout.content.right() <= 32.1);
        if w >= 1920. {
            assert!(layout.content.width() > w - 300.);
        }
    }
}
#[test]
fn dark_preset_defaults_and_legacy_theme() {
    use crate::model::{Background, Optics};
    let path = std::env::temp_dir().join(format!("rain-dark-preset-{}.json", std::process::id()));
    assert!(!path.exists(), "test path already occupied");
    let default = Profile::read(&path).unwrap();
    assert_eq!(
        default.optics,
        Optics {
            dark: true,
            background: Background::Rain,
            bezel: 85.,
            blur: 0.,
            tint: 47.,
        }
    );
    default.save(&path).unwrap();
    assert_eq!(Profile::read(&path).unwrap().optics, default.optics);
    let mut legacy = default;
    legacy.optics = Optics {
        dark: true,
        background: Background::File("custom-image.png".into()),
        bezel: 126.25,
        blur: 6.75,
        tint: 17.25,
    };
    legacy.nodes = samples();
    legacy.engines = [2, 1, 2, 1, 0];
    legacy.socks = 18970;
    legacy.http = 18971;
    let mut json = serde_json::to_value(&legacy).unwrap();
    json["optics"]["dark"] = false.into();
    json["optics"]["shine"] = 86.25.into();
    let original = serde_json::to_vec(&json).unwrap();
    fs::write(&path, &original).unwrap();
    let migrated = Profile::read(&path).unwrap();
    assert!(
        serde_json::to_value(&migrated.optics)
            .unwrap()
            .get("shine")
            .is_none()
    );
    assert_eq!(
        migrated.optics, legacy.optics,
        "legacy glass preset was overwritten"
    );
    assert_eq!(migrated.engines, legacy.engines);
    assert_eq!((migrated.socks, migrated.http), (18970, 18971));
    assert_eq!(migrated.nodes.len(), legacy.nodes.len());
    assert_eq!(
        fs::read(&path).unwrap(),
        original,
        "loading rewrote the source profile"
    );
    migrated.save(&path).unwrap();
    assert!(Profile::read(&path).unwrap().optics.dark);
    fs::write(&path, br#"{"optics":{"dark":false}}"#).unwrap();
    assert_eq!(Profile::read(&path).unwrap().optics, Optics::default());
    fs::remove_file(path).unwrap();
}

#[test]
fn overview_cards_share_the_left_column_boundaries() {
    use crate::layout::OverviewLayout;
    use egui::{Rect, pos2, vec2};
    for width in [305., 667.9, 679.9, 680., 800., 1400., 2250.] {
        let panel = Rect::from_min_size(
            pos2(37.25, 19.5),
            vec2(width, OverviewLayout::height(width)),
        );
        let layout = OverviewLayout::new(panel);
        for card in [
            layout.connection,
            layout.rates,
            layout.services,
            layout.local_proxy,
            layout.node_group,
        ] {
            assert!(panel.contains_rect(card));
            assert!(card.width() > 200. && card.height() > 100.);
        }
        if width >= 680. {
            assert_eq!(layout.connection.top(), layout.local_proxy.top());
            assert_eq!(layout.connection.bottom(), layout.local_proxy.bottom());
            assert_eq!(layout.rates.top(), layout.node_group.top());
            assert_eq!(layout.services.bottom(), layout.node_group.bottom());
            assert_eq!(layout.local_proxy.left() - layout.connection.right(), 14.);
        } else {
            assert_eq!(layout.services.bottom() + 14., layout.local_proxy.top());
            assert_eq!(layout.local_proxy.left(), panel.left());
            assert_eq!(layout.node_group.left(), panel.left());
        }
        assert_eq!(layout.node_group.top() - layout.local_proxy.bottom(), 14.);
        assert!(!layout.local_proxy.intersects(layout.node_group));
        let rows = layout.node_group.shrink2(vec2(17., 0.));
        let start = layout.node_group.top() + 49.;
        let inner_height = layout.node_group.height() - 66.;
        for i in 0..6 {
            let row = Rect::from_min_size(
                pos2(rows.left(), start + i as f32 * (inner_height - 52.) / 5.),
                vec2(rows.width(), 52.),
            );
            assert!(
                layout.node_group.contains_rect(row),
                "node row clipped: {width}, {i}"
            );
        }
    }
}

#[test]
#[ignore = "Explicit official download into the isolated test runtime"]
fn download_official_mihomo() {
    let cache =
        std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("evidence/kernel-download-cache");
    let target = crate::core::binary("mihomo");
    let mut download = crate::kernels::Download::start(
        Engine::Mihomo,
        cache,
        target.clone(),
        egui::Context::default(),
        None,
    );
    let start = Instant::now();
    loop {
        if let Some(state) = download.poll() {
            match state {
                crate::kernels::State::Installed(v) => {
                    println!("Verified official Mihomo {v}: {}", target.display());
                    break;
                }
                other => panic!("Download failed: {other:?}"),
            }
        }
        assert!(
            start.elapsed() < Duration::from_secs(240),
            "official download timed out"
        );
        std::thread::sleep(Duration::from_millis(100));
    }
    assert!(target.is_file());
}
#[test]
#[ignore = "Runs installed official kernel config validators, including on-demand Mihomo"]
fn validate_protocols_with_real_kernels() {
    let nodes = samples();
    let p = Profile {
        route: 1,
        ..Default::default()
    };
    let mut count = 0;
    for engine in Engine::ALL {
        let binary = crate::core::binary(engine.file());
        assert!(binary.is_file(), "Missing test kernel {}", binary.display());
        for n in &nodes {
            if !engine.supports(&n.proto) {
                continue;
            }
            let cfg = engine
                .config(&p, n, 24680, 24681, "isolated-test-secret")
                .unwrap();
            let args = match engine {
                Engine::Xray => vec!["run", "-test", "-config", "stdin:"],
                Engine::SingBox => vec!["check", "-c", "stdin"],
                Engine::Mihomo => vec!["-t", "-f", "-"],
            };
            let mut child = Command::new(&binary)
                .args(args)
                .current_dir(binary.parent().unwrap())
                .creation_flags(0x08000000)
                .stdin(Stdio::piped())
                .stdout(Stdio::piped())
                .stderr(Stdio::piped())
                .spawn()
                .unwrap();
            child
                .stdin
                .take()
                .unwrap()
                .write_all(cfg.to_string().as_bytes())
                .unwrap();
            let since = Instant::now();
            loop {
                if child.try_wait().unwrap().is_some() {
                    break;
                }
                if since.elapsed() > Duration::from_secs(8) {
                    let _ = child.kill();
                    let _ = child.wait();
                    panic!("validator timeout {} {}", engine.label(), n.proto);
                }
                std::thread::sleep(Duration::from_millis(20));
            }
            let output = child.wait_with_output().unwrap();
            assert!(
                output.status.success(),
                "{} {}: {} {}",
                engine.label(),
                n.proto,
                String::from_utf8_lossy(&output.stdout),
                String::from_utf8_lossy(&output.stderr)
            );
            count += 1;
        }
    }
    assert_eq!(count, 31);
    println!("{count} actual kernel/protocol config validations passed");
}

#[test]
#[ignore = "Starts the isolated installed kernels; no system proxy or TUN"]
fn three_kernels_start_transfer_and_cleanup() {
    use std::io::{Read, Write};
    use std::net::{TcpListener, TcpStream};
    use std::sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
    };
    struct Server(std::process::Child);
    impl Drop for Server {
        fn drop(&mut self) {
            let _ = self.0.kill();
            let _ = self.0.wait();
        }
    }
    let target = TcpListener::bind("127.0.0.1:0").unwrap();
    let destination = target.local_addr().unwrap().port();
    target.set_nonblocking(true).unwrap();
    let stop = Arc::new(AtomicBool::new(false));
    let exit = stop.clone();
    let responder = std::thread::spawn(move || {
        while !exit.load(Ordering::Acquire) {
            if let Ok((mut s, _)) = target.accept() {
                // Windows accept inherits the nonblocking listener mode. The
                // fixture must wait for fragmented HTTP headers instead of
                // treating WouldBlock as EOF and closing a valid proxy stream.
                s.set_nonblocking(false).unwrap();
                s.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
                let mut header = Vec::new();
                let mut one = [0];
                while !header.ends_with(b"\r\n\r\n") && header.len() < 8192 {
                    if s.read_exact(&mut one).is_err() {
                        break;
                    }
                    header.push(one[0]);
                }
                if header.starts_with(b"GET ") {
                    let _=s.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 18\r\nConnection: close\r\n\r\nrain-loopback-pass");
                }
            } else {
                std::thread::sleep(Duration::from_millis(5));
            }
        }
    });
    let result = std::panic::catch_unwind(|| {
        let mut launches = 0;
        for engine in Engine::ALL {
            for n in samples() {
                if !engine.supports(&n.proto) {
                    continue;
                }
                let a = TcpListener::bind("127.0.0.1:0").unwrap();
                let (b, udp) = crate::core::socks_slot(0).unwrap();
                let mut p = Profile {
                    route: 1,
                    http: a.local_addr().unwrap().port(),
                    socks: b.local_addr().unwrap().port(),
                    ..Default::default()
                };
                assert!(p.choose_engine(&n.proto, engine));
                drop((a, b, udp));
                // Follow the saved mapping through the same snapshot used by Connect.
                // Take the launch result before the UI queues its public exit probe.
                p.nodes.push(n.clone());
                p.selected = Some(n.id.clone());
                let path = std::env::temp_dir()
                    .join(format!("rain-isolated-connect-{}.json", std::process::id()));
                p.save(&path).unwrap();
                let mut app = crate::app::RainApp::load(path.clone());
                fs::remove_file(path).unwrap();
                app.connect_ctx(&egui::Context::default());
                let core = app
                    .launching
                    .take()
                    .expect("no launch from saved selection")
                    .recv_timeout(Duration::from_secs(12))
                    .expect("launch timed out")
                    .unwrap_or_else(|e| panic!("{} {} runtime: {e}", engine.label(), n.proto));
                assert_eq!(core.name, engine.file());
                assert!(
                    crate::core::counters(core.name, core.stats, &core.secret).is_some(),
                    "{} {} counters unavailable after startup",
                    engine.label(),
                    n.proto
                );
                let ports = [core.http, core.socks, core.probe, core.stats];
                drop(core);
                for port in ports {
                    assert!(
                        TcpListener::bind(("127.0.0.1", port)).is_ok(),
                        "port {port} left open"
                    );
                }
                launches += 1;
            }
        }
        assert_eq!(launches, 31);
        use base64::Engine as _;
        let mut transfers = 0;
        for proto in ["VLESS", "VMess", "Shadowsocks", "HTTP", "SOCKS5"] {
            let reserve = TcpListener::bind("127.0.0.1:0").unwrap();
            let server_port = reserve.local_addr().unwrap().port();
            let uuid = "38d247a8-4ca2-4e6e-a697-e885762f5096";
            let inbound = match proto {
                "SOCKS5" | "HTTP" => {
                    serde_json::json!({"protocol":if proto=="HTTP"{"http"}else{"socks"},"settings":{"auth":"password","accounts":[{"user":"test","pass":"rain-test"}]}})
                }
                "VLESS" => {
                    serde_json::json!({"protocol":"vless","settings":{"clients":[{"id":uuid}],"decryption":"none"},"streamSettings":{"network":"ws","wsSettings":{"path":"/isolated"}}})
                }
                "VMess" => {
                    serde_json::json!({"protocol":"vmess","settings":{"clients":[{"id":uuid,"alterId":0}]},"streamSettings":{"network":"ws","wsSettings":{"path":"/isolated"}}})
                }
                _ => {
                    serde_json::json!({"protocol":"shadowsocks","settings":{"method":"aes-128-gcm","password":"rain-isolated-test"}})
                }
            };
            let mut inbound = inbound;
            inbound["listen"] = serde_json::json!("127.0.0.1");
            inbound["port"] = serde_json::json!(server_port);
            // Xray's server default blocks private destinations. Permit only
            // this local fixture's exact target; never alter the client policy.
            let cfg = serde_json::json!({"log":{"loglevel":"warning"},"inbounds":[inbound],"outbounds":[{"protocol":"freedom","settings":{"finalRules":[{"action":"allow","ip":["127.0.0.1/32"],"port":destination}]}}]});
            let binary = crate::core::binary("xray");
            drop(reserve);
            let mut child = Command::new(&binary)
                .current_dir(binary.parent().unwrap())
                .args(["run", "-config", "stdin:"])
                .creation_flags(0x08000000)
                .stdin(Stdio::piped())
                .stdout(Stdio::from(
                    fs::File::create(
                        std::env::temp_dir()
                            .join(format!("rain-wire-server-{}.log", std::process::id())),
                    )
                    .unwrap(),
                ))
                .stderr(Stdio::null())
                .spawn()
                .unwrap();
            child
                .stdin
                .take()
                .unwrap()
                .write_all(cfg.to_string().as_bytes())
                .unwrap();
            let server = Server(child);
            let start = Instant::now();
            while TcpStream::connect(("127.0.0.1", server_port)).is_err() {
                assert!(start.elapsed() < Duration::from_secs(3));
                std::thread::sleep(Duration::from_millis(20));
            }
            let link=match proto {
                "SOCKS5"=>format!("socks5://test:rain-test@127.0.0.1:{server_port}"),
                "HTTP"=>format!("http://test:rain-test@127.0.0.1:{server_port}"),
                "VLESS"=>format!("vless://{uuid}@127.0.0.1:{server_port}?type=ws&path=%2Fisolated&security=none"),
                "VMess"=>format!("vmess://{}",base64::engine::general_purpose::STANDARD.encode(serde_json::json!({"v":"2","add":"127.0.0.1","port":server_port.to_string(),"id":uuid,"aid":"0","net":"ws","path":"/isolated","tls":""}).to_string())),
                _=>format!("ss://{}@127.0.0.1:{server_port}",base64::engine::general_purpose::STANDARD_NO_PAD.encode("aes-128-gcm:rain-isolated-test")),
            };
            let n = parse_share_links(&link, None, "loopback").remove(0);
            for engine in Engine::ALL {
                let mut p = Profile {
                    route: 1,
                    ..Default::default()
                };
                assert!(p.choose_engine(&n.proto, engine));
                let core =
                    crate::core::prepare_engine(&p, &n, engine, &AtomicBool::new(false)).unwrap();
                let mut client = TcpStream::connect(("127.0.0.1", core.http)).unwrap();
                client
                    .set_read_timeout(Some(Duration::from_secs(4)))
                    .unwrap();
                // Split the request deliberately so the fixture also covers
                // delayed delivery and cannot pass only when packets coalesce.
                write!(client, "GET http://127.0.0.1:{destination}/ HTTP/1.1\r\n").unwrap();
                std::thread::sleep(Duration::from_millis(12));
                write!(
                    client,
                    "Host: 127.0.0.1:{destination}\r\nConnection: close\r\n\r\n"
                )
                .unwrap();
                let mut response = String::new();
                let _ = client.read_to_string(&mut response);
                assert!(
                    response.contains("rain-loopback-pass"),
                    "{} {} transfer failed: {response:?}",
                    engine.label(),
                    proto
                );
                drop(client);
                let start = Instant::now();
                loop {
                    if crate::core::counters(core.name, core.stats, &core.secret)
                        .is_some_and(|v| v[0] > 0 && v[1] > 0)
                    {
                        break;
                    }
                    assert!(
                        start.elapsed() < Duration::from_secs(2),
                        "{} {} traffic counters missing: {:?}",
                        engine.label(),
                        proto,
                        crate::core::counters(core.name, core.stats, &core.secret)
                    );
                    std::thread::sleep(Duration::from_millis(30));
                }
                let ports = [core.http, core.socks, core.probe, core.stats];
                drop(core);
                for port in ports {
                    assert!(TcpListener::bind(("127.0.0.1", port)).is_ok());
                }
                transfers += 1;
            }
            drop(server);
            assert!(TcpListener::bind(("127.0.0.1", server_port)).is_ok());
        }
        assert_eq!(transfers, 15);
        println!(
            "{launches} actual kernel/protocol launches; {transfers} VLESS/VMess/SS/HTTP/SOCKS5 loopback transfers, live counters and port cleanup passed"
        );
    });
    stop.store(true, Ordering::Release);
    responder.join().unwrap();
    result.unwrap();
}

#[test]
fn wireguard_profile_subscription_and_invalid_fields() {
    use base64::{Engine as _, engine::general_purpose::STANDARD};
    let key = "b2".repeat(32);
    let peer = STANDARD.encode([251; 32]);
    let wg = format!(
        "[Interface] # one interface\nPrivateKey = {key}\nAddress = 10.1.0.2/32,fd00::2/128\n[Peer]\nEndpoint=127.0.0.1:443\nPublicKey={peer}\nAllowedIPs=10.1.0.8/24\nPersistentKeepalive=19\nReserved=1,2,3\n[Peer]\nEndpoint=[::1]:51820\nPublicKey={peer}"
    );
    for input in [&wg, &STANDARD.encode(&wg)] {
        let nodes = parse_share_links(input, Some("verified".into()), "local");
        assert_eq!(nodes.len(), 2);
        assert_eq!(nodes[1].server, "::1");
        assert!(
            nodes
                .iter()
                .all(|n| n.src_id.as_deref() == Some("verified"))
        );
        for e in Engine::ALL {
            let config = e
                .config(&Profile::default(), &nodes[0], 30000, 30001, "test")
                .unwrap();
            let cfg = config.to_string();
            for item in [
                "10.1.0.0/24",
                &peer,
                "[1,2,3]",
                &STANDARD.encode([0xb2; 32]),
            ] {
                assert!(cfg.contains(item), "{} field lost", e.label());
            }
        }
    }
    let url = format!("wg://{key}@127.0.0.1:1234?address=10.1.0.1/32&publickey={peer}");
    assert_eq!(parse_share_links(&url, None, "").len(), 1);
    for bad in [
        "&mtu=200",
        "&allowedips=1.1.1.1/33",
        "&allowedips=10.0.0.1/8,10.0.0.2/8",
        "&reserved=1,2",
        "&publickey=bad",
        "&foo=off",
        "&keepalive=65536",
    ] {
        assert!(parse_share_links(&format!("{url}{bad}"), None, "").is_empty());
    }
    for bad in [
        "PostUp=whoami",
        "Address=10.0.0.0/24",
        "Endpoint=host:0",
        "PreSharedKey=invalid",
    ] {
        assert!(parse_share_links(&format!("{wg}\n{bad}"), None, "").is_empty());
    }
}
#[test]
fn authenticated_transports_preserve_parameters_and_reject_ambiguity() {
    let samples = samples();
    let mut n = samples.iter().find(|n| n.proto == "TUIC").unwrap().clone();
    n.link = n.link.replace(":pass@", ":a+b&c%40d@");
    let valid = n.link.clone();
    for e in [Engine::SingBox, Engine::Mihomo] {
        let cfg =
            |n: &crate::parser::ProxyNode| e.config(&Profile::default(), n, 31001, 31002, "test");
        n.link = valid.clone();
        let text = cfg(&n).unwrap().to_string();
        for expected in ["a+b&c@d", "cubic", "native", "example.com", "h3"] {
            assert!(text.contains(expected));
        }
        for bad in [
            "&udp-relay-mode=quic",
            "&congestion-control=test",
            "&type=ws",
            "&sni=other",
            "&insecure=1",
        ] {
            n.link = format!("{valid}{bad}");
            assert!(cfg(&n).is_err());
        }
        n.link = valid.replace("38d247a8-", "invalid");
        assert!(cfg(&n).is_err());
    }
    for page in [
        "https://example.com/index",
        "https://example.com:8080/sub?id=test",
        "https://example.com",
    ] {
        assert!(parse_share_links(page, None, "").is_empty());
    }
}

#[test]
#[ignore = "Python loopback fixtures; ephemeral certificate and WireGuard identities, no OS changes"]
fn extra_loopback_transfers() {
    use std::io::{BufRead, BufReader};
    let runtime = crate::core::binary("xray").parent().unwrap().to_path_buf();
    let mut server = Command::new("python")
        .args(["-X", "utf8", "tools/verify-loopback.py"])
        .arg(runtime)
        .creation_flags(0x08000000)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    let mut writer = server.stdin.take().unwrap();
    let mut count = 0;
    for row in BufReader::new(server.stdout.take().unwrap()).lines() {
        let (link, ports): (String, [u16; 4]) = serde_json::from_str(&row.unwrap()).unwrap();
        let node = parse_share_links(&link, None, "loopback").remove(0);
        let mut p = Profile {
            route: 1,
            http: ports[0],
            socks: ports[1],
            ..Default::default()
        };
        let mut configs = serde_json::Map::new();
        for engine in Engine::ALL {
            if !p.choose_engine(&node.proto, engine) {
                continue;
            }
            let selected = Engine::selected(&p, &node).unwrap();
            let cfg = selected
                .config(&p, &node, ports[2], ports[3], "test-session")
                .unwrap();
            configs.insert(selected.file().into(), cfg);
            count += 1;
        }
        writeln!(writer, "{}", serde_json::Value::Object(configs)).unwrap();
    }
    assert!(server.wait().unwrap().success());
    assert_eq!(count, 14);
}

#[test]
fn changing_the_current_mapping_cancels_only_its_pending_launch() {
    let path = std::env::temp_dir().join(format!("rain-pending-test-{}.json", std::process::id()));
    let mut app = crate::app::RainApp::load(path.clone());
    app.p.nodes = parse_share_links("socks5://127.0.0.1:9989", None, "sample");
    app.p.normalize();
    app.select_engine("SOCKS5", Engine::Mihomo);
    app.after_download = Some((app.p.selected.clone().unwrap(), Engine::Mihomo));
    app.select_engine("HTTP", Engine::Mihomo);
    assert!(app.after_download.is_some());
    app.select_engine("SOCKS5", Engine::SingBox);
    assert!(app.after_download.is_none());
    assert!(app.finish_mapping());
    assert_eq!(
        Profile::read(&path).unwrap().engine_for("SOCKS5"),
        Engine::SingBox
    );
    fs::remove_file(path).unwrap();
}

#[test]
fn rapid_mapping_exit_and_write_failure_preserve_the_last_committed_profile() {
    use crate::app::RainApp;
    let path = std::env::temp_dir().join(format!("rain-choices-{}.json", std::process::id()));
    let mut app = RainApp::load(path.clone());
    app.select_engine("VMess", Engine::Mihomo);
    for i in 0..50 {
        app.select_engine(
            "VMess",
            if i % 2 == 0 {
                Engine::Xray
            } else {
                Engine::SingBox
            },
        );
        app.select_engine(
            "TUIC",
            if i % 2 == 0 {
                Engine::SingBox
            } else {
                Engine::Mihomo
            },
        );
    }
    app.p.http = 41234;
    app.dirty = true;
    eframe::App::on_exit(&mut app);
    let saved = Profile::read(&path).unwrap();
    assert_eq!(saved.engine_for("VMess"), Engine::SingBox);
    assert_eq!(saved.engine_for("TUIC"), Engine::Mihomo);
    assert_eq!(saved.http, 41234);
    assert!(!path.with_extension("json.new").exists());
    let mut reopened = RainApp::load(path.clone());
    reopened.select_engine("HTTP", Engine::SingBox);
    // The first commit succeeds. The coalesced second write must roll
    // back to that result, never to the old state or the incomplete choice.
    reopened.path = path.join("not-a-directory");
    reopened.select_engine("VMess", Engine::Xray);
    reopened.select_engine("TUIC", Engine::SingBox);
    assert!(!reopened.finish_mapping());
    let committed = Profile::read(&path).unwrap();
    assert_eq!(committed.engine_for("HTTP"), Engine::SingBox);
    assert_eq!(reopened.p.engines, committed.engines);
    assert_eq!(reopened.p.extra_engines, committed.extra_engines);
    assert_eq!(committed.engine_for("VMess"), Engine::SingBox);
    assert_eq!(committed.engine_for("TUIC"), Engine::Mihomo);
    fs::remove_file(path).unwrap();
}

#[test]
#[ignore = "three local runtime executables, no external connections"]
fn domestic_rules_and_failed_switch_keep_old_connection() {
    use crate::app::RainApp;
    let probe = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let port = probe.local_addr().unwrap().port();
    drop(probe);
    let mut p = Profile {
        http: 0,
        socks: 0,
        ..Default::default()
    };
    p.nodes = parse_share_links(
        &format!("socks5://127.0.0.1:{port}#old\nsocks5://127.0.0.1:{port}#unavailable"),
        None,
        "test",
    );
    p.normalize();
    for e in Engine::ALL {
        p.choose_engine("SOCKS5", e);
        let c = crate::core::spawn(&p, &p.nodes[0])
            .unwrap_or_else(|msg| panic!("{}: {msg}", e.label()));
        assert!(crate::core::counters(c.name, c.stats, &c.secret).is_some());
    }
    p.choose_engine("SOCKS5", Engine::Xray);
    let ctx = egui::Context::default();
    let path = std::env::temp_dir().join(format!("rain-switch-test-{}.json", std::process::id()));
    let mut app = RainApp::load(path);
    app.readonly = true;
    app.p = p;
    app.core = Some(crate::core::spawn(&app.p, &app.p.nodes[0]).unwrap());
    let pid = app.core.as_ref().unwrap().child.id();
    app.switch_to(app.p.nodes[1].id.clone(), &ctx);
    let deadline = std::time::Instant::now() + std::time::Duration::from_secs(13);
    while std::time::Instant::now() < deadline {
        app.poll(&ctx);
        if app.toast.0.contains("已保留当前连接") {
            break;
        }
        std::thread::sleep(std::time::Duration::from_millis(30));
    }
    assert!(app.toast.0.contains("已保留当前连接"));
    assert_eq!(app.p.current().unwrap().name, "old");
    assert_eq!(app.core.as_ref().unwrap().child.id(), pid);
    assert!(
        app.core
            .as_mut()
            .unwrap()
            .child
            .try_wait()
            .unwrap()
            .is_none()
    );
    app.disconnect();
}
