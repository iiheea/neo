use crate::{app::*, glass::*, model::*, pages::*, parser::*};
use egui::{Color32, Context, RawInput, Rect, pos2, vec2};
use std::{
    io::{Read, Write},
    net::{TcpListener, TcpStream},
    time::Duration,
};

fn test_profile() -> Profile {
    let mut p = Profile::default();
    for (i, name) in ["东京 · Tokyo", "新加坡 · Singapore", "伦敦 · London"]
        .into_iter()
        .enumerate()
    {
        let id = format!("s{i}");
        p.subs.push(Subscription {
            id: id.clone(),
            name: name.into(),
            url: String::new(),
            updated: 0,
            attempted: 0,
            partial: false,
            enabled: true,
            usage: Default::default(),
        });
        let raw = format!(
            "socks5://127.0.0.1:{}#{name}\nsocks5://127.0.0.1:{}#较长的节点名称用于测试边界超出时的显示效果 · Tokyo JP",
            14000 + i,
            15000 + i
        );
        p.nodes.extend(parse_share_links(&raw, Some(id), name));
    }
    p.normalize();
    p
}
#[test]
fn kernel_updates_do_not_overlap_same_engine_work() {
    use crate::{
        engine::Engine,
        kernels::{Download, State},
        runtime::Job,
    };
    let ctx = Context::default();
    let mut app = RainApp::load(
        std::env::temp_dir().join(format!("rain-update-busy-{}.json", std::process::id())),
    );
    app.p = test_profile();
    app.p.choose_engine("SOCKS5", Engine::Xray);
    let batch = || Job::Test(app.p.nodes.clone(), Box::new(app.p.session()));
    assert_eq!(batch().kernels(), [true, true]);
    let mut only_tuic = app.p.nodes[0].clone();
    only_tuic.proto = "TUIC".into();
    assert_eq!(
        Job::Test(vec![only_tuic], Box::new(app.p.session())).kernels(),
        [false, true]
    );
    let job = batch();
    // A transfer only touches the cache. Only publication can conflict with a launch.
    app.download = Some(Download::for_layout(State::Downloading(100, 300)));
    assert!(!app.updating_route(Engine::Xray));
    app.download = Some(Download::for_layout(State::Installing));
    app.connect_ctx(&ctx);
    assert!(app.launching.is_none() && app.after_download.is_none());
    let mut job = Some(job);
    let _ = ctx.run(Default::default(), |ctx| {
        egui::CentralPanel::default().show(ctx, |ui| {
            if let Some(job) = job.take() {
                app.start(ui, job);
            }
        });
    });
    assert!(app.job.is_none());
    app.download.as_mut().unwrap().engine = Engine::SingBox;
    app.p.tun = true;
    app.connect_ctx(&ctx);
    assert!(app.launching.is_none());
    app.p.tun = false;
    assert!(!app.updating_route(Engine::Xray));
    app.p.tcp_only = true;
    assert_eq!(
        Job::Test(app.p.nodes.clone(), Box::new(app.p.session())).kernels(),
        [false; crate::engine::Engine::ALL.len()]
    );
}
#[test]
fn profile_commit_on_redirected_volume_and_locked_target() {
    use std::os::windows::fs::OpenOptionsExt;
    let root = std::path::PathBuf::from(std::env::var_os("APPDATA").unwrap())
        .join(format!("Rain-save-check-{}", std::process::id()));
    std::fs::create_dir(&root).unwrap();
    let path = root.join("fixture.json");
    let mut p = Profile::default();
    p.save_new(&path).unwrap();
    p.close_to_tray = true;
    assert_eq!(
        p.save_new(&path).unwrap_err().kind(),
        std::io::ErrorKind::AlreadyExists
    );
    assert!(!Profile::read(&path).unwrap().close_to_tray);
    let lock = std::fs::OpenOptions::new()
        .read(true)
        .share_mode(1)
        .open(&path)
        .unwrap();
    assert!(p.save(&path).is_err());
    assert_eq!(std::fs::read_dir(&root).unwrap().count(), 1);
    drop(lock);
    assert!(!Profile::read(&path).unwrap().close_to_tray);
    p.save(&path).unwrap();
    assert!(Profile::read(&path).unwrap().close_to_tray);
    std::fs::remove_file(&path).unwrap();
    std::fs::remove_dir(&root).unwrap();
}
#[test]
fn state_and_scope() {
    let mut p = test_profile();
    let first = p.selected.clone();
    p.subs[0].enabled = false;
    p.normalize();
    assert_eq!(p.nodes().count(), 4);
    assert_ne!(p.selected, first);
    assert_eq!(p.primary.as_deref(), Some("s1"));
    p.backups = p.nodes.iter().map(|n| n.id.clone()).collect();
    p.normalize();
    assert_eq!(p.backups.len(), 3);
    assert!(!p.replace("s1", vec![]));
    assert_eq!(p.nodes().count(), 4);
    assert!(LocalPorts::parse("0", "10808").is_err());
    assert!(LocalPorts::parse("80", "80").is_err());
    assert!(LocalPorts::parse("-1", "65536").is_err());
    LocalPorts::parse("45678", "45679").unwrap().apply(&mut p);
    assert_eq!(
        crate::runtime::quota("upload=2; download=7; total=16"),
        Some((9, 16))
    );
    assert_eq!(crate::runtime::quota("total=16"), None);
    let tmp = std::env::temp_dir().join(format!("rain-rust-{}.json", std::process::id()));
    p.save(&tmp).unwrap();
    p.save(&tmp).unwrap();
    let loaded = Profile::read(&tmp).unwrap();
    assert_eq!(loaded.primary, p.primary);
    std::fs::remove_file(tmp).unwrap();
}
#[test]
fn node_view_legacy_explicit_all_and_subscription_lifecycle() {
    let path = std::env::temp_dir().join(format!("rain-view-legacy-{}.json", std::process::id()));
    let mut p = test_profile();
    let current = p.selected.clone();
    p.subs[1].name = p.subs[0].name.clone();
    let mut legacy = serde_json::to_value(&p).unwrap();
    for key in ["node_scope", "node_filter"] {
        legacy.as_object_mut().unwrap().remove(key);
    }
    std::fs::write(&path, serde_json::to_vec(&legacy).unwrap()).unwrap();
    let mut app = RainApp::load(path.clone());
    assert!(!app.readonly);
    assert_eq!(app.p.node_scope(), "s0");
    assert_eq!(app.p.node_filter, 0);
    app.p.node_scope = Some("s1".into());
    app.p.node_filter = 2;
    app.p.subs.swap(0, 1);
    app.p.subs[0].name = "改名".into();
    app.check_scope();
    assert_eq!(app.p.node_scope(), "s1");
    assert_eq!(app.p.selected, current);
    app.flush();
    let mut app = RainApp::load(path.clone());
    assert_eq!(app.p.node_scope(), "s1");
    assert_eq!(app.p.node_filter, 0, "speed filters are session-only");
    app.p.subs[0].enabled = false;
    app.check_scope();
    assert_eq!(app.p.node_scope(), "s0");
    app.p.subs[0].enabled = true;
    app.check_scope();
    assert_eq!(app.p.node_scope(), "s0");
    app.p.node_scope = Some("s2".into());
    app.p.subs.remove(2);
    app.check_scope();
    assert_eq!(app.p.node_scope(), "s0");
    app.p.node_scope = Some("manual".into());
    app.p
        .add_manual(parse_share_links("socks5://127.0.0.1:30000#test", None, ""));
    app.check_scope();
    assert_eq!(app.p.node_scope(), "manual");
    app.p.nodes.retain(|n| n.src_id.is_some());
    app.check_scope();
    assert_eq!(app.p.node_scope(), "s0");
    app.p.node_scope = Some(String::new());
    app.p.node_filter = 42;
    app.flush();
    let mut app = RainApp::load(path.clone());
    assert_eq!(app.p.node_scope(), "");
    assert_eq!(app.p.node_filter, 0);
    app.p.primary = Some("s1".into());
    app.check_scope();
    assert_eq!(app.p.node_scope(), "");
    assert_eq!(app.p.selected, current);
    std::fs::remove_file(path).unwrap();
}

#[test]
fn node_view_matches_badges_and_sorts_only_the_display_indices() {
    let mut app = RainApp::load(std::env::temp_dir().join("rain-unused-sorted-view.json"));
    app.p = test_profile();
    for i in 0..6 {
        app.p.nodes.extend(parse_share_links(
            &format!("socks5://127.0.0.1:{}#x{i}", 17000 + i),
            Some("s0".into()),
            "东京",
        ));
    }
    let p = &mut app.p;
    // Source 0 is interleaved with other sources. Include a slow valid
    // response, nonstandard failures and legacy records with both readings.
    for (n, (ms, tcp)) in p.nodes.iter_mut().zip([
        (0, 412),
        (-1, 1),
        (2, 0),
        (1, 0),
        (0, 0),
        (0, -1),
        (187, 4),
        (0, 0),
        (0, 36),
        (0, 187),
        (12000, 0),
        (-5, 0),
    ]) {
        n.real_ms = ms;
        n.tcp_ms = tcp;
    }
    p.selected = Some(p.nodes[3].id.clone());
    let selected = p.selected.clone();
    let before = serde_json::to_vec(p).unwrap();
    let catalog = app.catalog();
    let groups: Vec<_> = catalog.summaries(&app.p).collect();
    assert_eq!(groups[0].indices, [8, 6, 9, 0, 10, 7, 1, 11]);
    assert_eq!(groups[1].indices, [3, 2]);
    assert_eq!(groups[2].indices, [4, 5]);
    assert_eq!(groups[0].representative.id, app.p.nodes[0].id);
    assert_eq!(groups[1].representative.id, app.p.nodes[3].id);
    assert_eq!(app.p.selected, selected);
    assert_eq!(serde_json::to_vec(&app.p).unwrap(), before);
    let indices = groups[0].indices.to_vec();
    for (status, expected) in [(1, vec![8, 6, 9, 0, 10]), (2, vec![1, 11]), (3, vec![7])] {
        app.p.node_filter = status;
        let matched: Vec<_> = indices
            .iter()
            .copied()
            .filter(|&idx| app.matches(&app.p.nodes[idx]))
            .collect();
        assert_eq!(matched, expected);
        assert!(std::sync::Arc::ptr_eq(&catalog, &app.catalog()));
    }
}

#[test]
fn delay_badges_preserve_value_colour_and_ink_at_windows_scales() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let g = Glass::new(&Optics::default());
    let values = [1, 200, 201, 500, 501, 12245, -1, 0];
    for dpi in [1., 1.25, 1.5, 1.75, 2.] {
        let mut input = RawInput::default();
        input
            .viewports
            .get_mut(&egui::ViewportId::ROOT)
            .unwrap()
            .native_pixels_per_point = Some(dpi);
        let output = ctx.run(input, |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| {
                for (i, &ms) in values.iter().enumerate() {
                    let y = 15. + 40. * i as f32;
                    delay_pill(
                        ui,
                        &g,
                        Rect::from_min_size(pos2(15., y), vec2(79., 21.)),
                        ms,
                    );
                    service_reading(
                        ui,
                        &g,
                        Rect::from_min_size(pos2(110., y), vec2(66., 38.)),
                        true,
                        ms,
                        12.,
                    );
                    service_reading(
                        ui,
                        &g,
                        Rect::from_min_size(pos2(195., y), vec2(85., 43.)),
                        true,
                        ms,
                        13.,
                    );
                }
            });
        });
        let labels: Vec<_> = output
            .shapes
            .iter()
            .filter_map(|s| match &s.shape {
                egui::Shape::Text(t) => Some(t),
                _ => None,
            })
            .collect();
        assert_eq!(labels.len(), values.len() * 3);
        for (i, &ms) in values.iter().enumerate() {
            for (column, label) in labels[3 * i..3 * i + 3].iter().enumerate() {
                assert_eq!(label.galley.job.text, delay(ms));
                assert!(!label.galley.elided, "clipped {} at scale {dpi}", delay(ms));
                let want = match (column, ms) {
                    (_, 0) => g.muted,
                    (0, _) => latency(ms),
                    (_, 1..) => Color32::from_rgb(12, 255, 137),
                    _ => Color32::from_rgb(255, 86, 69),
                };
                assert!(
                    label
                        .galley
                        .job
                        .sections
                        .iter()
                        .all(|s| s.format.color == want)
                );
            }
        }
    }
}
#[test]
fn boundaries() {
    assert_eq!(latency(1), latency(200));
    assert_eq!(latency(201), latency(500));
    assert_eq!(latency(501), latency(-1));
    assert!(latency(200).g() > 240 && latency(200).r() < 50);
    assert!(latency(201).g() > 210 && latency(201).r() > 240 && latency(201).b() < 40);
    assert!(latency(501).r() > 240 && latency(501).g() < 90);
    assert_ne!(latency(0), latency(-1));
    for values in [[0., 50., 50., 1000., 0.], [17., 11., 42., 41., 1.]] {
        let samples = spline(&values);
        for (i, p) in values.windows(2).enumerate() {
            for &v in &samples[i * 8..=i * 8 + 8] {
                assert!((p[0].min(p[1])..=p[0].max(p[1])).contains(&v))
            }
        }
    }
    assert_eq!(heat(1. / 3.), egui::Color32::from_rgb(14, 100, 239));
    assert_eq!(heat(2. / 3.), egui::Color32::from_rgb(255, 201, 32));
    assert_eq!(heat(1.), heat(2.));
    let mut app = RainApp::load(std::env::temp_dir().join("rain-empty-test-log.json"));
    for i in 0..650 {
        app.log(1, i.to_string())
    }
    assert_eq!(app.logs.len(), 20);
    assert_eq!(app.logs.rows(0).next().unwrap().display, "630");
}

#[test]
fn loopback_core() {
    let _fixture = crate::kernels::XRAY_FIXTURE.lock().unwrap();
    loopback_short_transfer(false);
    loopback_short_transfer(true);
}
fn loopback_short_transfer(cancel_launch: bool) {
    let target = crate::ingress::test_listener();
    let port = target.local_addr().unwrap().port();
    let a = crate::ingress::test_listener();
    let (b, udp) =
        crate::ingress::internal(0, Default::default(), crate::core::socks_slot).unwrap();
    let p = Profile {
        http: a.local_addr().unwrap().port(),
        socks: b.local_addr().unwrap().port(),
        route: 1,
        ..Default::default()
    };
    let nodes = parse_share_links(&format!("http://127.0.0.1:{port}#Local"), None, "local");
    assert!(crate::core::spawn(&p, &nodes[0]).is_err());
    drop((a, b, udp));
    let c = crate::core::spawn(&p, &nodes[0]).expect("start core");
    let server = std::thread::spawn(move || {
        for _ in 0..300 {
            if let Ok((mut s, _)) = target.accept() {
                s.set_nonblocking(false).unwrap();
                s.set_read_timeout(Some(Duration::from_secs(2))).unwrap();
                let mut header = Vec::new();
                let mut ch = [0u8; 1];
                while !header.ends_with(b"\r\n\r\n") && header.len() < 4096 {
                    s.read_exact(&mut ch).unwrap();
                    header.push(ch[0]);
                }
                assert!(header.starts_with(b"CONNECT "));
                s.write_all(b"HTTP/1.1 200 Connection established\r\n\r\n")
                    .unwrap();
                let mut body = Vec::new();
                while !body.ends_with(b"\r\n\r\n") && body.len() < 4096 {
                    s.read_exact(&mut ch).unwrap();
                    body.push(ch[0]);
                }
                assert!(body.starts_with(b"GET "));
                s.write_all(b"HTTP/1.1 200 OK\r\nContent-Length: 12\r\nConnection: close\r\n\r\nrain-test-ok").unwrap();
                return;
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        panic!("no proxy request")
    });
    let (mut client, _) = crate::ingress::dial(p.http, Duration::from_secs(2)).unwrap();
    client
        .set_read_timeout(Some(Duration::from_secs(5)))
        .unwrap();
    client
        .write_all(
            b"GET http://rain.invalid/ HTTP/1.1\r\nHost: rain.invalid\r\nConnection: close\r\n\r\n",
        )
        .unwrap();
    let mut text = String::new();
    let read = client.read_to_string(&mut text);
    println!("test response {read:?} {text:?}");
    server.join().unwrap();
    assert!(text.contains("rain-test-ok"));
    drop(client);
    let traffic = crate::core::counters(c.name, c.stats, &c.secret);
    println!("local counters {traffic:?}");
    let ports = [c.http, c.probe, p.socks, c.stats];
    let path = std::env::temp_dir().join(format!("rain-short-session-{}.json", std::process::id()));
    let mut app = RainApp::load(path.clone());
    app.p.daily = vec![(crate::migrate::today(), 42)];
    if cancel_launch {
        app.hold_pending_launch_for_test(c);
        app.disconnect();
    } else {
        // Delay delivery by two seconds without changing the one-second
        // counter interval. The UI must not divide those bytes by three.
        let at = std::time::Instant::now() - Duration::from_secs(2);
        let mut c = c;
        c.sample = at - Duration::from_secs(1);
        app.p.nodes = nodes;
        app.p.selected = Some(c.node.clone());
        let (tx, rx) = std::sync::mpsc::channel();
        tx.send((at, c.sampler()())).unwrap();
        app.sampling = Some(rx);
        app.next_sample = 10.;
        app.core = Some(c);
        app.poll(&Context::default());
        for (line, bytes) in app.rates.iter().zip(traffic.unwrap()) {
            assert_eq!(line.as_slice(), &[bytes as f32]);
        }
    }
    eframe::App::on_exit(&mut app);
    let before = traffic.unwrap();
    let saved = Profile::read(&path).unwrap();
    assert_eq!(
        saved.daily,
        vec![(crate::migrate::today(), 42 + before[0] + before[1])]
    );
    std::fs::remove_file(path).unwrap();
    for port in ports {
        assert!(
            TcpStream::connect_timeout(&([127, 0, 0, 1], port).into(), Duration::from_millis(50))
                .is_err()
        );
    }
    assert!(traffic.is_some_and(|v| v[0] > 0 && v[1] > 0));
}

#[test]
fn local_refresh_and_cancel() {
    use crate::runtime::{Job, Worker};
    let dir = std::env::temp_dir().join(format!("rain-case-{}", std::process::id()));
    std::fs::create_dir_all(&dir).unwrap();
    let file = dir.join("list.txt");
    let mut app = RainApp::load(dir.join("test.json"));
    let ctx = Context::default();
    app.p = test_profile();
    app.p.node_scope = Some(String::new());
    app.p.subs[0].url = file.display().to_string();
    let sub = app.p.subs[0].clone();
    for (text, expected) in [
        ("socks5://127.0.0.1:33889#new", 1),
        ("<html>invalid</html>", 1),
    ] {
        std::fs::write(&file, text).unwrap();
        app.enqueue_refresh(&sub.id, &ctx);
        for _ in 0..200 {
            app.poll(&ctx);
            if !app.refreshing(&sub.id) {
                break;
            }
            std::thread::sleep(Duration::from_millis(5));
        }
        assert!(!app.refreshing(&sub.id));
        assert_eq!(
            app.p
                .nodes()
                .filter(|n| n.src_id.as_ref() == Some(&sub.id))
                .count(),
            expected
        );
        assert!(app.p.nodes().any(|n| n.name == "new"));
    }
    assert_ne!(app.p.records[0].status, "已更新");
    app.p.node_scope = Some(sub.id);
    let list: Vec<_> = app.p.nodes().filter(|n| app.matches(n)).cloned().collect();
    assert_eq!(list.len(), 1);
    app.job = Some(Worker::start(
        Job::Test(
            list,
            Box::new(Profile {
                tcp_only: true,
                ..Default::default()
            }),
        ),
        ctx.clone(),
    ));
    app.job = None;
    app.poll(&ctx);
    assert!(app.p.nodes().all(|n| n.tcp_ms == 0));
    std::fs::remove_file(file).unwrap();
    std::fs::remove_dir(dir).unwrap();
}

#[test]
fn readonly_subscription_refresh_does_not_enter_a_fake_busy_state() {
    let mut app = RainApp::load(
        std::env::temp_dir().join(format!("rain-readonly-refresh-{}.json", std::process::id())),
    );
    let ctx = Context::default();
    app.p = test_profile();
    app.readonly = true;
    let id = app.p.subs[0].id.clone();
    app.enqueue_refresh(&id, &ctx);
    assert!(!app.refreshing(&id));
    assert!(app.subscription_job.is_none());
    assert!(app.toast.0.contains("只读"));
}

#[test]
fn sing_box_local_start() {
    let a = TcpListener::bind("127.0.0.1:0").unwrap();
    let (b, udp) = crate::core::socks_slot(0).unwrap();
    let mut p = Profile {
        http: a.local_addr().unwrap().port(),
        socks: b.local_addr().unwrap().port(),
        ..Default::default()
    };
    drop((a, b, udp));
    let nodes = parse_share_links(
        "hy2://test@127.0.0.1:443?sni=localhost#Local",
        None,
        "local",
    );
    for engine in [crate::engine::Engine::SingBox, crate::engine::Engine::Xray] {
        assert_eq!(p.engine_for("Hysteria2"), engine);
        let c = crate::core::spawn(&p, &nodes[0]).unwrap();
        assert_eq!(c.name, engine.file());
        drop(c);
        p.choose_engine("Hysteria2", crate::engine::Engine::Xray);
    }
    assert!(TcpListener::bind(("127.0.0.1", p.http)).is_ok());
}
#[test]
fn segmented_restore_after_collapsed_frame() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let g = crate::glass::Glass::new(&Optics::default());
    let mut active = 1;
    for width in [240., 1., 0., 8., 9., -1., 240.] {
        let _ = ctx.run(egui::RawInput::default(), |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| {
                let changed = g.tabs(
                    ui,
                    "restore",
                    Rect::from_min_size(pos2(20., 20.), vec2(width, 36.)),
                    &["ONE", "TWO", "THREE"],
                    &mut active,
                );
                assert!(!changed);
                assert_eq!(active, 1);
            });
        });
    }
}
#[test]
fn segmented_release_and_leave() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let g = crate::glass::Glass::new(&Optics::default());
    let mut active = 0;
    let mut time = 0.;
    let point = pos2(110., 38.);
    let button = |pressed| egui::Event::PointerButton {
        pos: point,
        button: egui::PointerButton::Primary,
        pressed,
        modifiers: Default::default(),
    };
    let mut frame = |events| {
        time += 1. / 60.;
        let _ = ctx.run(
            egui::RawInput {
                screen_rect: Some(Rect::from_min_size(egui::Pos2::ZERO, vec2(360., 120.))),
                time: Some(time),
                events,
                ..Default::default()
            },
            |ctx| {
                egui::CentralPanel::default().show(ctx, |ui| {
                    g.tabs(
                        ui,
                        "release-leave",
                        Rect::from_min_size(pos2(20., 20.), vec2(240., 36.)),
                        &["ONE", "TWO", "THREE"],
                        &mut active,
                    );
                });
            },
        );
        active
    };
    frame(vec![]);
    assert_eq!(
        frame(vec![
            egui::Event::PointerMoved(point),
            button(true),
            egui::Event::PointerGone
        ]),
        0,
        "leaving during a hold must cancel"
    );
    assert_eq!(
        frame(vec![button(false), egui::Event::PointerGone]),
        0,
        "release after an interrupted hold must stay cancelled"
    );
    assert_eq!(
        frame(vec![
            egui::Event::PointerMoved(point),
            button(true),
            button(false),
            egui::Event::PointerGone
        ]),
        1,
        "leaving after a completed click must preserve the click"
    );
}
#[test]
fn node_toolbar_boundaries() {
    for width in (360..=1100).map(|w| w as f32) {
        for sources in [1, 2, 5, 18] {
            let layout = NodeToolbar::new(width, sources);
            let bounds = Rect::from_min_size(pos2(0., 0.), vec2(width, layout.header));
            let mut rectangles = vec![layout.source, layout.status];
            rectangles.extend(layout.actions);
            if let Some(pager) = layout.pager {
                rectangles.extend(pager);
            }
            for (i, rect) in rectangles.iter().enumerate() {
                assert!(
                    bounds.contains_rect(*rect),
                    "control outside toolbar: {width}, {sources}, {rect:?}"
                );
                assert!(rect.width() >= 32. && rect.height() == 36.);
                for other in &rectangles[i + 1..] {
                    assert!(
                        !rect.intersects(*other),
                        "overlapping toolbar: {rect:?}, {other:?}"
                    );
                }
            }
            if width >= 820. {
                assert!(rectangles.iter().all(|r| r.top() == 17.));
            }
            assert!(layout.per_page >= 1 && layout.per_page <= 5);
        }
    }
}
#[test]
fn service_sheet_renders_one_action_and_all_twelve_rows_in_memory() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let mut app = RainApp::load(std::env::temp_dir().join("rain-service-sheet-unused.json"));
    app.readonly = true;
    app.animations = false;
    app.network = Some(crate::network::Session::for_display());
    app.open(Dialog::Services);
    let glass = Glass::new(&app.p.optics);
    let bounds = Rect::from_min_size(pos2(0., 0.), vec2(980., 680.));
    let mut t = 0.;
    for running in [true, false] {
        app.sites = [128, -1, 91, -2, 110, 85, 125, 89, 23, 19, 40, 51];
        if running {
            app.sites[11] = 0;
            app.service_job = Some(crate::runtime::Worker {
                kernels: [false; crate::engine::Engine::ALL.len()],
                receiver: std::sync::mpsc::channel().1,
                ping_indices: None,
                cancel: Default::default(),
                total: SITES.len(),
                done: 11,
                kind: "service",
                scope: String::new(),
            });
        } else {
            app.service_job = None;
        }
        for frame in 0..3 {
            t += 0.1;
            app.tick = t;
            let out = ctx.run(
                RawInput {
                    screen_rect: Some(bounds),
                    time: Some(t),
                    ..Default::default()
                },
                |ctx| app.dialogs(ctx, &glass, bounds),
            );
            if frame != 2 {
                continue;
            }
            let labels = out
                .shapes
                .iter()
                .filter_map(|s| {
                    if let egui::Shape::Text(text) = &s.shape {
                        Some((
                            text.galley.job.text.as_str(),
                            text.galley.rect.translate(text.pos.to_vec2()),
                        ))
                    } else {
                        None
                    }
                })
                .collect::<Vec<_>>();
            let locate = |name: &str| {
                labels
                    .iter()
                    .find(|(s, _)| *s == name)
                    .unwrap_or_else(|| panic!("missing {name} in {labels:?}"))
                    .1
            };
            let title = locate("连通性检测");
            let count = locate(if running {
                "检测中 11 / 12"
            } else {
                "10 / 12 有响应"
            });
            let button = locate(if running {
                "停止检测"
            } else {
                "重新检测"
            });
            let close = ctx
                .data(|d| d.get_temp::<Rect>(egui::Id::new("dialog-close")))
                .unwrap();
            assert!(title.right() < count.left() && count.right() < close.left());
            for (name, _) in SITES {
                let r = locate(name);
                assert!(r.top() > title.bottom() && r.bottom() < button.top());
            }
            assert!(!labels.iter().any(|(s, _)| *s
                == if running {
                    "重新检测"
                } else {
                    "停止检测"
                }));
            assert!(
                ctx.data(|d| d.get_temp::<Vec<Rect>>(egui::Id::new(("test-tabs", "method"))))
                    .is_none()
            );
        }
    }
}

#[test]
fn modal_escape_and_motion_policy() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let mut app = RainApp::load(std::env::temp_dir().join("rain-ui-modal-test-unused.json"));
    app.readonly = true;
    app.animations = false;
    app.tick = 1.;
    app.open(Dialog::Services);
    let glass = Glass::new(&app.p.optics);
    for i in 0..4 {
        app.tick += 0.05;
        let input = RawInput {
            screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(1120., 760.))),
            time: Some(app.tick),
            events: if i == 2 {
                vec![egui::Event::Key {
                    key: egui::Key::Escape,
                    physical_key: Some(egui::Key::Escape),
                    pressed: true,
                    repeat: false,
                    modifiers: Default::default(),
                }]
            } else {
                vec![]
            },
            ..Default::default()
        };
        let _ = ctx.run(input, |ctx| {
            app.dialogs(
                ctx,
                &glass,
                Rect::from_min_size(pos2(38., 32.), vec2(206., 317.)),
            )
        });
        if i == 1 {
            let close = ctx
                .data(|d| d.get_temp::<Rect>(egui::Id::new("dialog-close")))
                .unwrap();
            assert_eq!(close.size(), vec2(32., 32.));
            assert!(app.dialog.is_some());
        }
    }
    assert!(app.dialog.is_none(), "Escape failed to close modal");
    assert!(
        app.closing.is_none(),
        "disabled animation left a closing timer"
    );
}
#[test]
fn card_moves_only_on_switch_and_stops_repainting() {
    let ctx = Context::default();
    let bounds = Rect::from_min_size(pos2(40., 30.), vec2(440., 225.));
    let point = bounds.center();
    let mut surface = bounds;
    let mut most_pressure = 0_f32;
    let mut most_rebound = 0_f32;
    for step in 0..105 {
        let mut events = vec![];
        if matches!(step, 5 | 15 | 101) {
            events.push(egui::Event::PointerMoved(point));
            events.push(egui::Event::PointerButton {
                pos: point,
                button: egui::PointerButton::Primary,
                pressed: step != 15,
                modifiers: Default::default(),
            });
        }
        if step == 16 {
            events.push(egui::Event::PointerGone);
        }
        let input = RawInput {
            screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(990., 600.))),
            time: Some(step as f64 / 120.),
            events,
            ..Default::default()
        };
        let output = ctx.run(input, |ctx| {
            ctx.data_mut(|d| d.insert_temp(egui::Id::new("rain-motion-enabled"), step < 100));
            egui::CentralPanel::default().show(ctx, |ui| {
                let original = ui.cursor();
                surface = switched_surface(ui, "pressed", bounds, (24..101).contains(&step));
                let adjacent = bounds.translate(vec2(460., 0.));
                assert_eq!(switched_surface(ui, "other", adjacent, false), adjacent);
                assert_eq!(ui.cursor(), original);
            });
        });
        let delta = surface.left() - bounds.left();
        most_pressure = most_pressure.max(delta);
        if step < 24 {
            assert_eq!(surface, bounds, "hover or press animated the whole card");
        }
        if step > 24 {
            most_rebound = most_rebound.min(delta);
        }
        assert!((surface.center() - point).length() < 0.001);
        if step >= 90 {
            assert_eq!(surface, bounds);
        }
        if step == 98 {
            assert_ne!(
                output.viewport_output[&egui::ViewportId::ROOT].repaint_delay,
                std::time::Duration::ZERO
            );
        }
    }
    assert!(most_pressure > 1. && most_pressure < 2.7, "{most_pressure}");
    assert!(most_rebound < -0.04 && most_rebound > -1., "{most_rebound}");
}

#[test]
fn overview_region_tracks_only_the_live_observation() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let mut app = RainApp::load(std::env::temp_dir().join("rain-exit-label-unused.json"));
    app.readonly = true;
    app.p = test_profile();
    Profile::record_exit(&mut app.p.nodes[0], "NZ");
    app.network = Some(crate::network::Session::for_display());
    let glass = Glass::new(&app.p.optics);
    // A previously measured NZ node can reconnect with a different exit.
    for (online, ip, code, expected) in [
        (true, true, "AT", "奥地利"),
        (true, true, "uk", "英国"),
        (true, true, " US ", "美国"),
        (true, true, "ZZ", "—"),
        (true, true, "—", "—"),
        (true, false, "AT", "—"),
        (false, true, "AT", "—"),
        (true, true, "jp", "日本"),
    ] {
        app.network.as_mut().unwrap().healthy = online;
        app.exit = ip.then(|| "203.0.113.7".into());
        app.country = code.into();
        let out = ctx.run(RawInput::default(), |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| app.overview(ui, &glass));
        });
        let mut labels = out.shapes.iter().filter_map(|shape| match &shape.shape {
            egui::Shape::Text(t) => Some(t.galley.job.text.as_str()),
            _ => None,
        });
        assert!(labels.any(|s| s == "出口地区"));
        assert_eq!(labels.next(), Some(expected), "{online}/{ip}/{code}");
    }
    assert_eq!(app.p.nodes[0].exit.country_code, "nz");

    // The narrow card must offer the full name without widening the row.
    app.country = "GS".into();
    let mut hover = None;
    let mut full = false;
    for frame in 0..8 {
        let input = RawInput {
            screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(390., 740.))),
            time: Some(2. + frame as f64 * 0.2),
            events: hover.into_iter().map(egui::Event::PointerMoved).collect(),
            ..Default::default()
        };
        let out = ctx.run(input, |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| app.overview(ui, &glass));
        });
        for shape in out.shapes {
            if let egui::Shape::Text(text) = shape.shape
                && text.galley.job.text == "南乔治亚和南桑威奇群岛"
            {
                let bounds = text.galley.mesh_bounds.translate(text.pos.to_vec2());
                if text.galley.elided {
                    hover.get_or_insert(bounds.center());
                } else if shape.clip_rect.contains_rect(bounds) {
                    full = true;
                }
            }
        }
    }
    assert!(hover.is_some() && full, "long name unavailable on hover");
}

#[test]
fn overview_preserves_switch_glass_while_starting_and_stopping() {
    // Render the overview directly so even a one-frame stop is observable.
    // No worker can take ownership of Windows proxy settings in this test.
    let path = std::env::temp_dir().join(format!("rain-track-{}.json", std::process::id()));
    for (system, tun) in [(false, false), (true, false), (false, true), (true, true)] {
        let ctx = Context::default();
        crate::load_windows_fonts(&ctx);
        let mut app = RainApp::load(path.clone());
        app.p = test_profile();
        app.p.system_proxy = system;
        app.p.tun = tun;
        assert!(!app.readonly);
        let mut frame = 0;
        let mut render = |app: &mut RainApp, events| {
            frame += 1;
            let input = RawInput {
                screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(900., 740.))),
                time: Some(frame as f64 / 120.),
                events,
                ..Default::default()
            };
            let out = ctx.run(input, |ctx| {
                egui::CentralPanel::default().show(ctx, |ui| {
                    app.overview(ui, &Glass::new(&app.p.optics));
                });
            });
            let buttons = [0_usize, 1].map(|i| {
                ctx.data(|d| d.get_temp::<Rect>(egui::Id::new(("test-hit", ("proxy-mode", i)))))
                    .unwrap()
            });
            let tracks = buttons.map(|hit| {
                out.shapes
                    .iter()
                    .find_map(|s| match &s.shape {
                        egui::Shape::Rect(shape)
                            if hit.contains_rect(shape.rect)
                                && shape.rect.width() > 40.
                                && shape.fill != Color32::TRANSPARENT =>
                        {
                            Some((shape.rect, shape.fill))
                        }
                        _ => None,
                    })
                    .expect("missing switch track")
            });
            let labels = out
                .shapes
                .iter()
                .filter_map(|s| match &s.shape {
                    egui::Shape::Text(text) => Some(text.galley.job.text.clone()),
                    _ => None,
                })
                .collect::<Vec<_>>();
            (tracks, labels)
        };
        let (baseline, _) = render(&mut app, vec![]);
        let (tx, rx) = std::sync::mpsc::channel();
        app.launching = Some(rx);
        let (starting, labels) = render(&mut app, vec![]);
        assert_eq!(starting, baseline);
        assert_eq!(labels.iter().filter(|s| *s == "连接中").count(), 2);
        let pos = baseline[0].0.center();
        let press = |pressed| {
            vec![
                egui::Event::PointerMoved(pos),
                egui::Event::PointerButton {
                    pos,
                    button: egui::PointerButton::Primary,
                    pressed,
                    modifiers: Default::default(),
                },
            ]
        };
        app.launching = None;
        drop(tx);
        app.stopping = Some(std::thread::spawn(|| (Ok(()), 0)));
        let (stopping, labels) = render(&mut app, press(true));
        assert_eq!(stopping, baseline);
        assert_eq!(labels.iter().filter(|s| *s == "断开中").count(), 2);
        assert!(!labels.iter().any(|s| s == "连接中"));
        app.stopping.take().unwrap().join().unwrap().0.unwrap();
        assert_eq!(render(&mut app, press(false)).0, baseline);
        assert_eq!((app.p.system_proxy, app.p.tun), (system, tun));
        render(&mut app, press(true));
        render(&mut app, press(false));
        assert_eq!((app.p.system_proxy, app.p.tun), (!system, tun));
    }
}

#[test]
fn primary_lens_never_stretches_or_overshoots() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let g = Glass::new(&Profile::default().optics);
    let area = Rect::from_min_size(egui::Pos2::ZERO, vec2(1120., 760.));
    let track = crate::layout::primary_navigation(crate::layout::WindowLayout::new(area).sidebar);
    let names = ["概览", "节点", "订阅", "日志", "设置"].map(str::to_owned);
    let mut y = 120_f32;
    for i in 0..130 {
        let mut selected = match i {
            0 => 0,
            1..=36 => 4,
            37..=42 => 0,
            43..=78 => 3,
            _ => 1,
        };
        let target = 120. + 56. * selected as f32;
        let input = RawInput {
            time: Some(i as f64 / 120.),
            ..Default::default()
        };
        let _ = ctx.run(input, |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| {
                g.navigation(ui, "main", track, &names, &mut selected);
            });
        });
        let (_, r, _) = ctx
            .data(|d| d.get_temp::<(Rect, Rect, f32)>(egui::Id::new("nav-glass")))
            .unwrap();
        assert!(track.contains_rect(r));
        assert!((r.size() - vec2(168., 52.)).length() < 0.001);
        if !matches!(i, 1 | 37 | 43 | 79) {
            assert!((y.min(target) - 0.001..=y.max(target) + 0.001).contains(&r.center().y));
        }
        y = r.center().y;
        if matches!(i, 36 | 78 | 129) {
            assert_eq!(y, target);
        }
    }
}

#[test]
fn mapping_click_persists_and_respects_disabled_or_readonly() {
    use crate::engine::{Engine, PROTOCOLS};
    let path = std::env::temp_dir().join(format!("rain-map-click-{}.json", std::process::id()));
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let mut app = RainApp::load(path.clone());
    app.animations = false;
    app.open(Dialog::Mapping);
    let glass = Glass::new(&app.p.optics);
    let frame = |app: &mut RainApp, events: Vec<egui::Event>, height: f32| {
        app.tick += 1. / 60.;
        let input = RawInput {
            screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(640., height))),
            time: Some(app.tick),
            events,
            ..Default::default()
        };
        ctx.run(input, |ctx| app.dialogs(ctx, &glass, Rect::NOTHING))
    };
    let bounds = |i: usize, j: usize| {
        ctx.data(|d| d.get_temp::<Rect>(egui::Id::new(("test-hit", ("engine", i, j)))))
            .unwrap()
    };
    let click = |app: &mut RainApp, i: usize, engine: Engine| {
        let pos = bounds(i, engine.id()).center();
        for pressed in [true, false] {
            let _ = frame(
                app,
                vec![
                    egui::Event::PointerMoved(pos),
                    egui::Event::PointerButton {
                        pos,
                        button: egui::PointerButton::Primary,
                        pressed,
                        modifiers: Default::default(),
                    },
                ],
                620.,
            );
        }
        app.finish_mapping();
        let _ = frame(app, vec![], 620.);
    };
    for _ in 0..4 {
        let _ = frame(&mut app, vec![], 620.);
    }
    for (i, p) in PROTOCOLS.iter().enumerate() {
        let row = Engine::ALL.map(|e| bounds(i, e.id()));
        assert!(row.windows(2).all(|r| r[0].right() < r[1].left()));
        assert!(row[0].top() > 60. && row[0].bottom() < 560., "{p}: {row:?}");
        let engine = if Engine::Xray.supports(p) {
            Engine::Xray
        } else {
            Engine::SingBox
        };
        click(&mut app, i, engine);
        assert_eq!(app.p.engine_for(p), engine, "click {p}");
        assert_eq!(
            Profile::read(&path).unwrap().engine_for(p),
            engine,
            "save {p}"
        );
    }
    let tuic = PROTOCOLS.iter().position(|p| *p == "TUIC").unwrap();
    click(&mut app, tuic, Engine::SingBox);
    click(&mut app, tuic, Engine::Xray);
    assert_eq!(app.p.engine_for("TUIC"), Engine::SingBox);
    let reopened = RainApp::load(path.clone());
    for p in PROTOCOLS {
        assert_eq!(app.p.engine_for(p), reopened.p.engine_for(p));
    }
    app.readonly = true;
    click(&mut app, 0, Engine::SingBox);
    assert_eq!(app.p.engine_for("VLESS"), Engine::Xray);
    assert!(app.toast.0.contains("只读"));
    app.readonly = false;
    app.path = path.join("cannot-write.json"); // parent is an ordinary file
    click(&mut app, 0, Engine::SingBox);
    assert_eq!(app.p.engine_for("VLESS"), Engine::Xray);
    assert!(app.toast.0.contains("保存失败"));
    assert_eq!(
        Profile::read(&path).unwrap().engine_for("VLESS"),
        Engine::Xray
    );
    std::fs::remove_file(path).unwrap();
    // Below Windows' minimum client height, the last item can still scroll into view.
    for _ in 0..5 {
        let _ = frame(&mut app, vec![], 460.);
    }
    let pointer = bounds(1, 1).center();
    for i in 0..60 {
        let wheel = egui::Event::MouseWheel {
            unit: egui::MouseWheelUnit::Point,
            delta: vec2(0., -650.),
            modifiers: Default::default(),
        };
        let _ = frame(
            &mut app,
            if i == 0 {
                vec![egui::Event::PointerMoved(pointer), wheel]
            } else {
                vec![]
            },
            460.,
        );
    }
    let last = bounds(PROTOCOLS.len() - 1, Engine::ALL.len() - 1);
    assert!(
        last.bottom() < 411. && last.top() > 60.,
        "last row not reachable {last:?}"
    );
}

#[test]
fn render_native() {
    render_scene(false)
}
#[test]
#[ignore = "Exports an isolated review gallery and sampled animation sequences"]
fn render_review_gallery() {
    render_scene(true)
}
fn render_scene(review: bool) {
    fn hit(ctx: &Context, key: impl std::hash::Hash) -> Rect {
        ctx.data(|d| d.get_temp::<Rect>(egui::Id::new(("test-hit", key))))
            .expect("visible control must publish its actual hit rectangle")
    }
    fn slots(ctx: &Context, key: impl std::hash::Hash) -> Vec<Rect> {
        ctx.data(|d| d.get_temp::<Vec<Rect>>(egui::Id::new(("test-tabs", key))))
            .expect("visible tabs must publish their actual slots")
    }
    use eframe::egui_wgpu::{RenderState, ScreenDescriptor, WgpuConfiguration};
    let instance = wgpu::Instance::new(&wgpu::InstanceDescriptor {
        backends: wgpu::Backends::VULKAN,
        ..Default::default()
    });
    let rs = pollster::block_on(RenderState::create(
        &WgpuConfiguration::default(),
        &instance,
        None,
        None,
        1,
        false,
    ))
    .unwrap();
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let dir = std::env::var_os("RAIN_RENDER_DIR")
        .map(std::path::PathBuf::from)
        .unwrap_or_else(|| {
            std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR")).join(if cfg!(debug_assertions) {
                "evidence/usage032-render"
            } else {
                "evidence/usage032-release"
            })
        });
    std::fs::create_dir_all(&dir).unwrap();
    let mut app = RainApp::load(dir.join("no-user-data.json"));
    app.p = Profile::default();
    app.readonly = true;
    app.gpu = crate::gpu_fx::VulkanFx::init(&rs);
    println!("GPU {} {:?}", app.gpu, rs.target_format);
    let mut t = 1.;
    let mut pending_view = None;
    let screenshot_requests = std::cell::Cell::new(0_usize);
    let frame_step = std::cell::Cell::new(0.4_f64);
    let mut peak = 0_f32;
    let mut resting_caption = None;
    let mut render = |app: &mut RainApp,
                      w: u32,
                      h: u32,
                      scale: f32,
                      name: &str,
                      mut events: Vec<egui::Event>| {
        let size = [(w as f32 * scale) as u32, (h as f32 * scale) as u32];
        if let Some(event) = pending_view.take() {
            events.push(event);
        }
        let bounds = Rect::from_min_size(pos2(0., 0.), vec2(w as f32, h as f32));
        let mut input = RawInput {
            screen_rect: Some(bounds),
            time: Some(t),
            events,
            ..Default::default()
        };
        input
            .viewports
            .get_mut(&egui::ViewportId::ROOT)
            .unwrap()
            .native_pixels_per_point = Some(scale);
        t += frame_step.get();
        ctx.data_mut(|d| {
            d.insert_temp(egui::Id::new("glass-insets"), Vec::<Rect>::new());
            d.insert_temp(
                egui::Id::new("glass-selections"),
                Vec::<(Rect, Rect, f32)>::new(),
            )
        });
        let mut output = ctx.run(input, |ctx| app.paint(ctx, &rs));
        if name.starts_with("ui032-") {
            let labels: Vec<_> = output
                .shapes
                .iter()
                .filter_map(|shape| {
                    if let egui::Shape::Text(label) = &shape.shape {
                        Some((
                            label.galley.job.text.as_str(),
                            label.galley.elided,
                            shape.clip_rect,
                            ink_bounds(&ctx, &label.galley).translate(label.pos.to_vec2()),
                        ))
                    } else {
                        None
                    }
                })
                .collect();
            if name.starts_with("ui032-region-") {
                let heading = labels.iter().find(|s| s.0 == "出口地区").unwrap().3;
                let (_, elided, clip, ink) = labels
                    .iter()
                    .find(|s| s.0 == "奥地利")
                    .expect("live exit must use its Chinese name");
                assert!(!labels.iter().any(|s| s.0 == "AT"));
                assert!(!elided && clip.contains_rect(*ink) && bounds.contains_rect(*ink));
                assert!((heading.left() - ink.left()).abs() < 2. && heading.bottom() < ink.top());
            }
            if name.starts_with("ui032-entry-") {
                assert!(output.shapes.iter().any(|shape| matches!(&shape.shape, egui::Shape::Text(t) if t.galley.job.text.contains("节点入口") && t.galley.rows.len()==3)), "{name}: short endpoint should fit one row");
                let (_, elided, clip, ink) = labels
                    .iter()
                    .find(|(text, ..)| text.contains("节点入口"))
                    .unwrap_or_else(|| {
                        panic!(
                            "{name}: missing endpoint; pointer={:?} still={:?} labels={:?}",
                            ctx.pointer_hover_pos(),
                            ctx.input(|i| (
                                i.pointer.time_since_last_movement(),
                                i.pointer.is_still()
                            )),
                            labels
                                .iter()
                                .map(|x| x.0)
                                .filter(|s| s.contains("TCP") || s.contains("SOCKS"))
                                .collect::<Vec<_>>()
                        )
                    });
                assert!(
                    !*elided
                        && clip.expand(1.).contains_rect(*ink)
                        && bounds.expand(1.).contains_rect(*ink),
                    "{name}: clipped node tooltip"
                );
                assert!(
                    labels
                        .iter()
                        .any(|(text, ..)| text.contains("协议  SOCKS5 · TCP"))
                );
            }
            if name.starts_with("ui032-reports") {
                let (_, elided, clip, ink) = labels
                    .iter()
                    .find(|(s, ..)| s.ends_with("请求超时 +2"))
                    .expect("merged log missing");
                assert!(
                    !*elided && clip.contains_rect(*ink),
                    "{name}: missing report text"
                );
                assert!(
                    labels
                        .iter()
                        .any(|(s, _, _, b)| *s == "WARN"
                            && (b.center().y - ink.center().y).abs() <= 1.5),
                    "{name}: badge baseline"
                );
            }
            if name.starts_with("ui032-nodes") && w >= 920 {
                assert!(
                    labels
                        .iter()
                        .any(|(s, elided, _, _)| *s == "12245 ms" && !elided),
                    "{name}: long latency clipped"
                );
            }
            if name.starts_with("ui032-port-rejection-") {
                let (_, elided, clip, ink) = labels
                    .iter()
                    .find(|l| l.0 == app.toast.0)
                    .expect("port rejection is visible");
                assert!(
                    !elided && clip.contains_rect(*ink) && bounds.contains_rect(*ink),
                    "truncated port error {name}"
                );
            }
            if name == "ui032-general" {
                for removed in [
                    "关闭时验证代理 HTTPS",
                    "异常退出最多重试三次",
                    "只恢复 Rain 自己的开关",
                    "关闭窗口后保持连接",
                    "兼容内核由你选择",
                    "每日提醒",
                    "临时加速",
                    "允许直连",
                    "连接后每日检查",
                    "仅手动检查",
                    "尚未检查官方版本",
                    "选择内核",
                    "端口配置",
                    "查看规则",
                ] {
                    assert!(
                        !labels.iter().any(|(s, ..)| *s == removed),
                        "unexpected hint {removed}"
                    );
                }
                assert!(
                    !labels
                        .iter()
                        .any(|(s, ..)| matches!(*s, "运行日志" | "查看日志"))
                );
                assert_eq!(
                    labels
                        .iter()
                        .filter(|(s, clipped, clip, ink)| *s == "检查更新"
                            && !clipped
                            && clip.contains_rect(*ink))
                        .count(),
                    2
                );
                for title in [
                    "关闭到托盘",
                    "SOCKS5",
                    "HTTP",
                    "随机端口",
                    "恢复默认",
                    "保存端口",
                    "连接选项",
                    "修复系统代理",
                    "分流规则",
                    "内核更新",
                    "备用节点",
                    "协议内核",
                ] {
                    assert!(
                        labels.iter().any(|(s, elided, clip, ink)| *s == title
                            && !elided
                            && clip.contains_rect(*ink)),
                        "missing or clipped {title}"
                    );
                }
            }
            if name == "ui032-picker" {
                let protocols: Vec<_> = labels
                    .iter()
                    .filter(|(s, _, clip, ink)| *s == "SOCKS5" && clip.intersects(*ink))
                    .collect();
                assert_eq!(protocols.len(), 7);
                assert!(
                    protocols
                        .iter()
                        .all(|(_, elided, clip, ink)| !elided && clip.contains_rect(*ink))
                );
            }
        }
        if review && !name.is_empty() && !name.starts_with("sequence-") {
            // Export real glyphs and surfaces alongside the GPU screenshots.
            // These also cover composite rows and native editable fields.
            let bounds = |r: Rect| [r.left(), r.top(), r.right(), r.bottom()];
            let mut marks = Vec::new();
            for s in &output.shapes {
                let data = match &s.shape {
                    egui::Shape::Text(t) if t.galley.mesh_bounds.is_positive() => {
                        let at = |r: Rect| bounds(r.translate(t.pos.to_vec2()));
                        serde_json::json!({"text": t.galley.job.text,"r":at(ink_bounds(&ctx,&t.galley)),"first":at(ink_bounds(&ctx,&t.galley)),"mesh":at(t.galley.mesh_bounds),"clip":bounds(s.clip_rect),"elided":t.galley.elided})
                    }
                    egui::Shape::Callback(cb) => serde_json::json!({"fx":bounds(cb.rect)}),
                    egui::Shape::Rect(r) if r.blur_width == 0. => {
                        serde_json::json!({"rect":bounds(r.rect)})
                    }
                    egui::Shape::Path(path) if matches!(path.points.len(), 2 | 3 | 42) => {
                        serde_json::json!({"path":path.points.iter().map(|p|[p.x,p.y]).collect::<Vec<_>>()})
                    }
                    egui::Shape::Circle(c) => {
                        serde_json::json!({"dot":[c.center.x,c.center.y,c.radius]})
                    }
                    _ => continue,
                };
                marks.push(data);
            }
            std::fs::write(
                dir.join(format!("layout-{name}.json")),
                serde_json::to_vec(&serde_json::json!({"scale":scale,"marks":marks})).unwrap(),
            )
            .unwrap();
        }
        if name.starts_with("center-") {
            let mut expected = vec![];
            if name.starts_with("center-picker") {
                for row in 0..crate::engine::PROTOCOLS.len() {
                    for e in crate::engine::Engine::ALL {
                        expected.push((hit(&ctx, ("engine", row, e.id())), e.label()));
                    }
                }
            } else if name.starts_with("center-services") {
                expected.push((hit(&ctx, "check"), "重新检测"));
            } else if name.starts_with("center-routing") {
                expected.push((hit(&ctx, "lookup-route"), "查路径"));
                for (i, label) in ["指定直连", "指定代理", "恢复自动"].into_iter().enumerate()
                {
                    expected.push((hit(&ctx, ("rule-choice", i)), label));
                }
            } else {
                for (id, caption) in [
                    ("map", "协议内核"),
                    ("rule-editor", "分流规则"),
                    ("backup", "备用节点"),
                    ("random-ports", "随机端口"),
                    ("reset-ports", "恢复默认"),
                    ("save-ports", "保存端口"),
                ] {
                    expected.push((hit(&ctx, id), caption));
                }
            }
            let mut samples = Vec::new();
            for (r, caption) in expected {
                let placed = output
                    .shapes
                    .iter()
                    .find_map(|s| match &s.shape {
                        egui::Shape::Text(text) if text.galley.job.text == caption => {
                            let ink = ink_bounds(&ctx, &text.galley).translate(text.pos.to_vec2());
                            r.contains(ink.center()).then_some(ink)
                        }
                        _ => None,
                    })
                    .unwrap_or_else(|| panic!("{name} missing {caption} in {r:?}"));
                let delta = (placed.center() - r.center()) * scale;
                assert!(
                    delta.abs().max_elem() <= 0.51 && r.contains_rect(placed),
                    "{caption} {delta:?} {r:?} {placed:?}"
                );
                samples.push(serde_json::json!({"text":caption, "box":[r.left(),r.top(),r.right(),r.bottom()], "scale":scale,"dx":delta.x,"dy":delta.y}));
            }
            std::fs::write(
                dir.join(format!("{name}.json")),
                serde_json::to_vec_pretty(&samples).unwrap(),
            )
            .unwrap();
        }
        if name == "css-tab-held" || name == "css-tab-drag" {
            let controls = ctx
                .data(|d| d.get_temp::<Vec<(Rect, Rect, f32)>>(egui::Id::new("glass-selections")))
                .unwrap();
            let (track, lens, motion) = controls[1];
            assert!(motion > 0., "text check must cover moving glass");
            let glass_index = output.shapes.iter().position(|s| {
                matches!(&s.shape, egui::Shape::Callback(cb) if cb.rect == lens.expand(20.))
            }).expect("moving glass is missing");
            let mut labels = 0;
            for (i, shape) in output.shapes.iter().enumerate() {
                if let egui::Shape::Text(text) = &shape.shape {
                    if track.contains(text.pos)
                        && ["全部", "PROXY", "INFO", "WARN"]
                            .contains(&text.galley.job.text.as_str())
                    {
                        assert!(i > glass_index, "label was painted beneath moving glass");
                        labels += 1;
                    }
                }
            }
            assert_eq!(labels, 4, "each tab must have exactly one native label");
        }
        if name == "native-material" {
            output.shapes.retain(|s| match &s.shape {
                egui::Shape::Callback(cb) => {
                    (cb.rect.height() > 100. && cb.rect.width() > 200.) || cb.rect == bounds
                }
                egui::Shape::Rect(r) => r.blur_width >= 36.,
                _ => false,
            });
        }
        if [
            "dark-overview-preview",
            "dark-overview-populated",
            "dark-overview-maximized",
            "dark-only-settings",
        ]
        .contains(&name)
        {
            let labels: Vec<_> = output
                .shapes
                .iter()
                .filter_map(|s| match &s.shape {
                    egui::Shape::Text(text) => Some(text.galley.job.text.as_str()),
                    _ => None,
                })
                .collect();
            assert!(
                !labels
                    .iter()
                    .any(|s| ["深色模式", "浅色", "切换明暗主题"].contains(s))
            );
            if name.starts_with("dark-overview-") {
                for label in ["系统代理", "TUN 模式"] {
                    assert_eq!(labels.iter().filter(|s| **s == label).count(), 1);
                }
                assert!(!labels.iter().any(|s| ["SOCKS5", "HTTP"].contains(s)));
                assert!(
                    !labels
                        .iter()
                        .any(|s| s.starts_with("全部 ") && s.ends_with('→'))
                );
                assert!(
                    ctx.data(|d| d.get_temp::<Rect>(egui::Id::new(("test-hit", "all-nodes"))))
                        .is_none()
                );
            }
        }
        if matches!(
            name,
            "sequence-main-00"
                | "sequence-main-01"
                | "sequence-settings-00"
                | "sequence-settings-01"
        ) {
            let caption = if name.starts_with("sequence-main") {
                "订阅节点组"
            } else {
                "SOCKS5"
            };
            let colour = output
                .shapes
                .iter()
                .find_map(|s| match &s.shape {
                    egui::Shape::Text(t) if t.galley.job.text == caption => {
                        Some(t.galley.rows[0].visuals.mesh.vertices[0].color)
                    }
                    _ => None,
                })
                .expect("transition caption must stay visible");
            if name.ends_with("00") {
                resting_caption = Some(colour)
            } else {
                assert_eq!(
                    Some(colour),
                    resting_caption,
                    "unexpected dim before fade: {name}"
                )
            }
        }
        let jobs = ctx.tessellate(output.shapes, output.pixels_per_point);
        let desc = ScreenDescriptor {
            size_in_pixels: size,
            pixels_per_point: output.pixels_per_point,
        };
        let device = &rs.device;
        let queue = &rs.queue;
        let mut renderer = rs.renderer.write();
        let tex_size = wgpu::Extent3d {
            width: size[0],
            height: size[1],
            depth_or_array_layers: 1,
        };
        let tex = device.create_texture(&wgpu::TextureDescriptor {
            label: None,
            size: tex_size,
            mip_level_count: 1,
            sample_count: 1,
            dimension: wgpu::TextureDimension::D2,
            format: rs.target_format,
            usage: wgpu::TextureUsages::RENDER_ATTACHMENT | wgpu::TextureUsages::COPY_SRC,
            view_formats: &[],
        });
        let view = tex.create_view(&Default::default());
        let mut encoder = device.create_command_encoder(&Default::default());
        for (id, delta) in &output.textures_delta.set {
            renderer.update_texture(device, queue, *id, delta)
        }
        let buffers = renderer.update_buffers(device, queue, &mut encoder, &jobs, &desc);
        {
            let pass = encoder.begin_render_pass(&wgpu::RenderPassDescriptor {
                color_attachments: &[Some(wgpu::RenderPassColorAttachment {
                    view: &view,
                    resolve_target: None,
                    ops: wgpu::Operations {
                        load: wgpu::LoadOp::Clear(wgpu::Color::TRANSPARENT),
                        store: wgpu::StoreOp::Store,
                    },
                })],
                ..Default::default()
            });
            renderer.render(&mut pass.forget_lifetime(), &jobs, &desc);
        }
        let pitch = (size[0] * 4).div_ceil(256) * 256;
        let buf = device.create_buffer(&wgpu::BufferDescriptor {
            label: None,
            size: (pitch * size[1]) as u64,
            usage: wgpu::BufferUsages::COPY_DST | wgpu::BufferUsages::MAP_READ,
            mapped_at_creation: false,
        });
        encoder.copy_texture_to_buffer(
            tex.as_image_copy(),
            wgpu::TexelCopyBufferInfo {
                buffer: &buf,
                layout: wgpu::TexelCopyBufferLayout {
                    offset: 0,
                    bytes_per_row: Some(pitch),
                    rows_per_image: None,
                },
            },
            tex_size,
        );
        queue.submit(buffers.into_iter().chain(Some(encoder.finish())));
        for id in output.textures_delta.free {
            renderer.free_texture(&id)
        }
        drop(renderer);
        let slice = buf.slice(..);
        slice.map_async(wgpu::MapMode::Read, |res| res.unwrap());
        let _ = device.poll(wgpu::Maintain::Wait);
        let data = slice.get_mapped_range();
        let mut image: Vec<u8> = data
            .chunks_exact(pitch as usize)
            .flat_map(|row| row[..size[0] as usize * 4].iter().copied())
            .collect();
        if matches!(
            rs.target_format,
            wgpu::TextureFormat::Bgra8Unorm | wgpu::TextureFormat::Bgra8UnormSrgb
        ) {
            for pixel in image.chunks_exact_mut(4) {
                pixel.swap(0, 2)
            }
        }
        // Deliver the outgoing viewport one frame later, as eframe does.
        for command in &output.viewport_output[&egui::ViewportId::ROOT].commands {
            if let egui::ViewportCommand::Screenshot(token) = command {
                screenshot_requests.set(screenshot_requests.get() + 1);
                pending_view = Some(egui::Event::Screenshot {
                    viewport_id: egui::ViewportId::ROOT,
                    user_data: token.clone(),
                    image: std::sync::Arc::new(egui::ColorImage::from_rgba_unmultiplied(
                        [size[0] as usize, size[1] as usize],
                        &image,
                    )),
                });
            }
        }
        assert!(image.chunks_exact(4).all(|p| p[3] > 248));
        assert!(
            image
                .chunks_exact(4)
                .filter(|p| p[0].abs_diff(image[0]) > 40)
                .count()
                > 500
        );
        if !name.is_empty() {
            image::save_buffer(
                dir.join(format!("{name}.png")),
                &image,
                size[0],
                size[1],
                image::ColorType::Rgba8,
            )
            .unwrap();
        }
        peak = peak.max(crate::win32::private_memory().unwrap_or_default());
    };
    // Reproduce the installed no-tint plain preset, without opening user data.
    app.p = test_profile();
    app.p.optics.background = Background::Plain;
    app.p.optics.tint = 0.;
    app.animations = false;
    app.page = 2;
    let today = crate::migrate::today();
    app.p.daily = vec![
        (today - 29, 24 << 20),
        (today - 19, 1),
        (today - 18, 0),
        (today - 14, 73 << 30),
        (today - 10, 1),
        (today - 4, 20 << 30),
        (today - 2, 40 << 30),
        (today - 1, 60 << 30),
        (today, 73 << 30),
    ];
    let peek = || ctx.data(|d| d.get_temp::<(Rect, u64, u64)>(egui::Id::new("usage-tip")));
    for (w, scale) in [
        (640, 1.),
        (1120, 1.),
        (1120, 1.25),
        (1120, 1.5),
        (1120, 1.75),
        (1120, 2.),
        (1920, 1.),
    ] {
        render(&mut app, w, 760, scale, "", vec![egui::Event::PointerGone]);
        let chart = ctx
            .data(|d| d.get_temp::<Rect>(egui::Id::new("usage-graph")))
            .unwrap();
        for (i, value) in [
            (0, 24_u64 << 20),
            (10, 1),
            (11, 0),
            (14, 0),
            (15, 73 << 30),
            (19, 1),
            (25, 20 << 30),
            (27, 40 << 30),
            (28, 60 << 30),
            (29, 73 << 30),
        ] {
            let bar = tile(chart, i, 30, 4.);
            let mouse = if i == 0 {
                bar.center_bottom()
            } else {
                bar.center()
            };
            let label = if w == 1120 && (scale == 1. || scale == 1.5) && (i == 0 || i == 29)
                || w == 640 && i == 29
            {
                format!("hover-{w}-{scale}-{i}")
            } else {
                String::new()
            };
            render(
                &mut app,
                w,
                760,
                scale,
                &label,
                vec![egui::Event::PointerMoved(mouse)],
            );
            if value == 0 {
                assert!(peek().is_none());
            } else {
                let (bounds, day, total) =
                    peek().expect("recorded column must respond immediately");
                assert_eq!((day, total), (today - 29 + i as u64, value));
                assert!(
                    !bounds.contains(mouse) && chart.expand(0.01).contains_rect(bounds),
                    "{w} {scale}: {bounds:?} {chart:?}"
                );
                if w == 640 && matches!(i, 0 | 19 | 29) {
                    // A stationary cursor sends no further mouse events.
                    // Unrelated redraws must neither dismiss nor move the tip.
                    for _ in 0..8 {
                        render(&mut app, w, 760, scale, "", vec![]);
                        assert_eq!(peek(), Some((bounds, day, total)));
                    }
                }
            }
        }
        render(&mut app, w, 760, scale, "", vec![egui::Event::PointerGone]);
        assert!(peek().is_none());
    }
    app.open(Dialog::Add);
    render(
        &mut app,
        1120,
        760,
        1.,
        "",
        vec![egui::Event::PointerMoved(pos2(1050., 120.))],
    );
    assert!(peek().is_none());
    app.dialog = None;
    app.page = 1;
    for state in 0..4 {
        app.p.node_filter = state;
        render(
            &mut app,
            1120,
            760,
            1.,
            &format!("filter-plain-{state}"),
            vec![egui::Event::PointerGone],
        );
    }
    app.p.node_filter = 0;
    // Zero blur should not allocate two wallpaper-sized offscreen targets.
    // Re-enabling it must be identical to the first application, without a
    // stale frame from the previous wallpaper or an uninitialized texture.
    app.p.optics.background = Background::Rain;
    for (name, amount) in [("off", 0.), ("first", 16.), ("clear", 0.), ("again", 16.)] {
        app.p.optics.blur = amount;
        let title = format!("blur-life-{name}");
        render(
            &mut app,
            1120,
            760,
            1.,
            &title,
            vec![egui::Event::PointerGone],
        );
        let bytes = crate::gpu_fx::VulkanFx::blur_bytes(&rs);
        assert_eq!(
            bytes,
            if amount > 0. { 1280 * 720 * 8 } else { 0 },
            "{name}"
        );
        println!("blur scratch {name}: {bytes} bytes");
    }
    let read = |name: &str| std::fs::read(dir.join(format!("blur-life-{name}.png"))).unwrap();
    assert!(read("off") == read("clear"));
    assert!(read("first") == read("again"));
    assert!(read("first") != read("off"));
    // A two-colour difference test alone still passes a white wash or a
    // hard luminance clamp. Check actual resting face values as well.
    app.p.optics = Optics {
        tint: 0.,
        blur: 0.,
        ..Default::default()
    };
    app.wall = Default::default();
    render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
    let mut faces = Vec::new();
    for gray in [32_u8, 232] {
        let wall = image::RgbaImage::from_pixel(8, 8, image::Rgba([gray, gray, gray, 255]));
        crate::gpu_fx::VulkanFx::set_wallpaper(&rs, &wall, 8, 8);
        app.wall.contrast = Some(crate::contrast::Backdrop::new(&wall));
        let name = format!("clear-faces-{gray}");
        render(&mut app, 1120, 760, 1., &name, vec![]);
        let pic = image::open(dir.join(format!("{name}.png")))
            .unwrap()
            .into_rgb8();
        let controls = ctx
            .data(|d| d.get_temp::<Vec<(Rect, Rect, f32)>>(egui::Id::new("glass-selections")))
            .unwrap();
        assert_eq!(controls.len(), 3);
        let mut samples = Vec::new();
        for (idx, (_, lens, motion)) in controls.iter().enumerate() {
            assert_eq!(*motion, 0.);
            samples.push((format!("lens{idx}"), lens.left_center() + vec2(6., 0.)));
        }
        samples.push((
            "import".to_owned(),
            hit(&ctx, "import").left_center() + vec2(12., 0.),
        ));
        samples.push((
            "exit".to_owned(),
            hit(&ctx, "exit").left_center() + vec2(12., 0.),
        ));
        for n in app.p.nodes().take(2) {
            let tile = hit(&ctx, ("node", &n.id));
            samples.push((
                format!("node{}", samples.len()),
                tile.left_bottom() + vec2(12., -2.),
            ));
        }
        for (face, p) in samples {
            let actual = pic.get_pixel(p.x as u32, p.y as u32).0;
            assert!(
                actual
                    .iter()
                    .all(|&v| v <= gray + 3 && v as f32 >= 0.78 * gray as f32),
                "{face}: unexpected full-face tint at {p:?}: {actual:?} on {gray}"
            );
            faces.push(serde_json::json!({"face":face,"gray":gray,"at":[p.x,p.y],"actual":actual}));
        }
    }
    std::fs::write(
        dir.join("clear-faces.json"),
        serde_json::to_vec_pretty(&faces).unwrap(),
    )
    .unwrap();
    // Swap only the stripe colours. The top section must show light when its
    // own backdrop is dark, and dark when it is light. Test well inside the
    // silhouette, clear of the antialias fringe and any 1px focus border.
    let mut lenses: Vec<_> = ctx
        .data(|d| d.get_temp::<Vec<(Rect, Rect, f32)>>(egui::Id::new("glass-selections")))
        .unwrap()
        .into_iter()
        .enumerate()
        .map(|(i, (_, r, _))| (format!("lens{i}"), r))
        .collect();
    for key in ["import", "exit"] {
        lenses.push((key.to_owned(), hit(&ctx, key)));
    }
    for (i, n) in app.p.nodes().take(2).enumerate() {
        let title = hit(&ctx, ("node", &n.id));
        lenses.push((
            format!("node{i}"),
            Rect::from_min_size(title.min, vec2(title.width(), 96.)),
        ));
    }
    let mut renders = Vec::new();
    let mut proof = Vec::new();
    for invert in [false, true] {
        let mut wall = image::RgbaImage::from_pixel(1120, 760, image::Rgba([92, 92, 92, 255]));
        for (_, r) in &lenses {
            for y in r.top().floor() as u32..r.bottom().ceil() as u32 {
                let deep = (y as f32 + 0.5 - r.top()) > r.height() * 0.16;
                let v = if deep ^ invert { 206 } else { 42 };
                for x in r.left().floor() as u32..r.right().ceil() as u32 {
                    wall.put_pixel(x, y, image::Rgba([v, v, v, 255]));
                }
            }
        }
        crate::gpu_fx::VulkanFx::set_wallpaper(&rs, &wall, 1120, 760);
        app.wall.contrast = Some(crate::contrast::Backdrop::new(&wall));
        let name = format!("bent-stripes-{invert}");
        render(&mut app, 1120, 760, 1., &name, vec![]);
        let pic = image::open(dir.join(format!("{name}.png")))
            .unwrap()
            .into_rgb8();
        renders.push(pic);
    }
    for (face, r) in &lenses {
        let mut reversed = Vec::new();
        let from = (r.top() + r.height() * 0.06).floor() as u32;
        let to = (r.top() + r.height() * 0.15).floor() as u32;
        for y in from..=to {
            let inset = y as f32 + 0.5 - r.top();
            if inset < 2. || inset >= r.height() * 0.16 {
                continue;
            }
            let mut rows = [0; 2];
            for (image, row) in renders.iter().zip(&mut rows) {
                let mut values: Vec<_> = ((r.center().x - 10.) as u32..(r.center().x + 10.) as u32)
                    .map(|x| image.get_pixel(x, y).0[1])
                    .collect();
                values.sort_unstable();
                *row = values[values.len() / 2];
            }
            if rows[0] > rows[1].saturating_add(38) && rows[0] > 110 && rows[1] < 110 {
                reversed.push(
                    serde_json::json!({"inset":inset,"stripe_42":rows[0],"stripe_206":rows[1]}),
                );
            }
        }
        assert!(!reversed.is_empty(), "{face}: no internal stripe reversal");
        proof.push(serde_json::json!({"face":face,"refracted":reversed}));
    }
    std::fs::write(
        dir.join("bent-stripes.json"),
        serde_json::to_vec_pretty(&proof).unwrap(),
    )
    .unwrap();
    app.p = Profile::default();
    app.page = 0;
    app.wall = Default::default();
    app.animations = true;
    if review {
        app.animations = false;
        app.p = test_profile();
        app.p.choose_engine("VMess", crate::engine::Engine::Xray);
        app.p
            .choose_engine("Shadowsocks", crate::engine::Engine::SingBox);
        app.log(
            2,
            format!("订阅节点更新成功 · Rain {}", env!("CARGO_PKG_VERSION")),
        );
        app.log(1, "本地端口配置已保存".into());
        app.log(3, "检查连接 · HTTP / SOCKS5 · 12345".into());
        app.log(
            1,
            "换行检查 · Rain / 测试长日志首行与时间、徽章的垂直对齐。".repeat(5),
        );
        for dpi in [100, 125, 150, 175, 200] {
            let scale = dpi as f32 / 100.;
            for page in 0..5 {
                app.page = page;
                let name = if dpi == 100 {
                    format!("review-{page}")
                } else {
                    format!("review-{page}-{dpi}")
                };
                render(&mut app, 1120, 760, scale, "", vec![]);
                render(&mut app, 1120, 760, scale, &name, vec![]);
            }
        }
        // Track the center of both the arrow and its animated surface through
        // hover, down, drag out and release. Never touch a user subscription.
        app.page = 2;
        app.animations = true;
        frame_step.set(1. / 120.);
        app.page_motion.settle(2, app.tick);
        render(&mut app, 1120, 760, 1., "", vec![]);
        let detail = hit(&ctx, ("detail", "s0"));
        for i in 0..120 {
            let mut actions = vec![];
            let pos = detail.center();
            match i {
                3 => actions.push(egui::Event::PointerMoved(pos)),
                32 | 68 => actions.push(egui::Event::PointerButton {
                    pos: if i == 32 { pos } else { pos + vec2(31., -21.) },
                    button: egui::PointerButton::Primary,
                    pressed: i == 32,
                    modifiers: Default::default(),
                }),
                46 => actions.push(egui::Event::PointerMoved(pos + vec2(31., -21.))),
                69 => actions.push(egui::Event::PointerGone),
                _ => {}
            }
            let key = if matches!(i, 2 | 24 | 45 | 66 | 76 | 110) {
                format!("hover-detail-{i}")
            } else {
                String::new()
            };
            render(&mut app, 1120, 760, 1., &key, actions);
            assert_eq!(
                hit(&ctx, ("detail", "s0")),
                detail,
                "drag scrolled the page at frame {i}"
            );
        }
        assert!(app.dialog.is_none());
        app.animations = false;
        frame_step.set(0.4);
        let pos = detail.center();
        for pressed in [true, false] {
            render(
                &mut app,
                1120,
                760,
                1.,
                "",
                vec![
                    egui::Event::PointerMoved(pos),
                    egui::Event::PointerButton {
                        pos,
                        button: egui::PointerButton::Primary,
                        pressed,
                        modifiers: Default::default(),
                    },
                ],
            );
        }
        assert_eq!(app.dialog, Some(Dialog::Details("s0".into())));
        app.dialog = None;
        render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![
                egui::Event::PointerMoved(pos),
                egui::Event::MouseWheel {
                    unit: egui::MouseWheelUnit::Point,
                    delta: vec2(0., -64.),
                    modifiers: Default::default(),
                },
            ],
        );
        for _ in 0..4 {
            render(&mut app, 1120, 760, 1., "", vec![]);
        }
        assert!(
            hit(&ctx, ("detail", "s0")).center().y < pos.y,
            "wheel over button must still scroll the list"
        );
        render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
        app.page = 2;
        app.p.daily = vec![(crate::migrate::today(), 2 * 1024 * 1024 * 1024)];
        app.p.records = vec![Record {
            name: "Tokyo".into(),
            status: "已更新".into(),
            when: now(),
            ..Default::default()
        }];
        for dpi in [100, 125, 150, 175, 200] {
            let scale = dpi as f32 / 100.;
            for expanded in [false, true] {
                app.expanded = expanded.then_some(0);
                render(&mut app, 1120, 900, scale, "", vec![]);
                render(
                    &mut app,
                    1120,
                    900,
                    scale,
                    &format!("record-{expanded}-{dpi}"),
                    vec![],
                );
            }
        }
        app.p.daily.clear();
        app.p.records.clear();
        app.expanded = None;
        app.page = 4;
        for (key, dialog) in [
            ("add", Dialog::Add),
            ("detail", Dialog::Details("s0".into())),
            ("confirm", Dialog::Delete("s0".into())),
            ("backup", Dialog::Backup),
            ("import", Dialog::Import),
            ("exit", Dialog::Exit),
            ("kernel", Dialog::Kernel),
            ("appearance", Dialog::Appearance),
        ] {
            app.dialog = None;
            app.open(dialog);
            for dpi in [100, 125, 150, 175, 200] {
                let scale = dpi as f32 / 100.;
                render(&mut app, 1120, 760, scale, "", vec![]);
                render(
                    &mut app,
                    1120,
                    760,
                    scale,
                    &format!("dialog-{key}-{dpi}"),
                    vec![],
                );
            }
        }
        app.dialog = None;
        app.page = 4;
        for kind in ["settings", "picker", "services", "routing"] {
            app.dialog = None;
            match kind {
                "picker" => app.open(Dialog::Mapping),
                "routing" => app.open(Dialog::Routing),
                "services" => {
                    app.page = 0;
                    app.open(Dialog::Services)
                }
                _ => {}
            }
            for dpi in [100, 125, 150, 175, 200] {
                let scale = dpi as f32 / 100.;
                render(&mut app, 1120, 760, scale, "", vec![]);
                render(
                    &mut app,
                    1120,
                    760,
                    scale,
                    &format!("center-{kind}-{dpi}"),
                    vec![],
                );
            }
        }
        app.page = 4;
        app.open(Dialog::Mapping);
        for (w, h, scale) in [(1120, 760, 1.), (640, 620, 1.25), (920, 620, 1.5)] {
            render(&mut app, w, h, scale, "", vec![]);
            render(&mut app, w, h, scale, "", vec![]);
            render(&mut app, w, h, scale, &format!("review-map-{w}"), vec![]);
        }
        app.dialog = None;
        app.closing = None;
        app.animations = true;
        app.page = 0;
        app.setting = 0;
        render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
        frame_step.set(1. / 60.);
        let mut timeline = vec![];
        for part in ["main", "settings", "card"] {
            for i in 0..35 {
                if part == "main" && i == 1 {
                    app.page = 4;
                }
                if part == "settings" && i == 1 {
                    app.setting = 1;
                }
                if part == "settings" && i == 8 {
                    app.setting = 0;
                }
                let mut events = vec![];
                if part == "card" {
                    let pos = pos2(347., 167.);
                    if i == 1 || i == 7 {
                        events = vec![
                            egui::Event::PointerMoved(pos),
                            egui::Event::PointerButton {
                                pos,
                                button: egui::PointerButton::Primary,
                                pressed: i == 1,
                                modifiers: Default::default(),
                            },
                        ];
                    }
                    if i == 8 {
                        events.push(egui::Event::PointerGone);
                    }
                }
                let name = format!("sequence-{part}-{i:02}");
                render(&mut app, 1120, 760, 1., &name, events);
                timeline.push(serde_json::json!({"frame":name,"t":app.tick,"main":app.page_motion.frames().iter().map(|p|(p.page,p.main_offset(),p.separated_opacity())).collect::<Vec<_>>(),"settings":app.settings_motion.frames().iter().map(|p|(p.page,p.x,p.opacity)).collect::<Vec<_>>()}));
            }
            assert!(!app.page_motion.moving() && !app.settings_motion.moving());
        }
        for (kind, page, id) in [
            ("picker", 4, Dialog::Mapping),
            ("services", 0, Dialog::Services),
        ] {
            app.page = page;
            app.page_motion.settle(page, app.tick);
            for i in 0..45 {
                if i == 1 {
                    app.open(id.clone());
                }
                let mut events = vec![];
                if kind == "picker" && i == 23 {
                    app.p.choose_engine("VMess", crate::engine::Engine::SingBox);
                }
                if i == 27 || i == 28 {
                    let pos = hit(&ctx, "dismiss").center();
                    events.push(egui::Event::PointerMoved(pos));
                    events.push(egui::Event::PointerButton {
                        pos,
                        button: egui::PointerButton::Primary,
                        pressed: i == 27,
                        modifiers: Default::default(),
                    });
                }
                if i == 29 {
                    events.push(egui::Event::PointerGone);
                }
                let name = format!("sequence-{kind}-{i:02}");
                render(&mut app, 1120, 760, 1., &name, events);
                timeline.push(serde_json::json!({"frame":name,"t":app.tick,"closing":app.closing.is_some(),"opened":app.dialog.is_some()}));
                if i == 28 {
                    assert!(app.closing.is_some());
                }
            }
            assert!(app.dialog.is_none() && app.closing.is_none());
        }
        // Record a real click and an interrupted selection at the target tick
        // rate. Keep any persistence confined to the isolated review profile.
        app.page = 4;
        app.page_motion.settle(4, app.tick);
        app.path = dir.join("isolated-clicks.json");
        app.readonly = false;
        app.p.choose_engine("VMess", crate::engine::Engine::Xray);
        frame_step.set(1. / 120.);
        let mut rims = Vec::new();
        for i in 0..198 {
            let mut events = vec![];
            if i == 3 {
                app.open(Dialog::Mapping);
            }
            let point = match i {
                43..=72 => Some(hit(&ctx, ("engine", 1_usize, 1_usize)).center()),
                73..=101 => Some(hit(&ctx, ("engine", 1_usize, 0_usize)).center()),
                102..=142 => Some(hit(&ctx, ("engine", 1_usize, 0_usize)).center()),
                152..=163 => Some(hit(&ctx, "dismiss").center()),
                _ => None,
            };
            if let Some(pos) = point {
                events.push(egui::Event::PointerMoved(pos));
                if [54, 66, 76, 82, 109, 123, 157, 163].contains(&i) {
                    events.push(egui::Event::PointerButton {
                        pos,
                        button: egui::PointerButton::Primary,
                        pressed: matches!(i, 54 | 76 | 109 | 157),
                        modifiers: Default::default(),
                    });
                }
            } else if matches!(i, 0 | 143 | 164) {
                events.push(egui::Event::PointerGone);
            }
            render(
                &mut app,
                1120,
                760,
                1.,
                &format!("sequence-select-{i:03}"),
                events,
            );
            if (43..=150).contains(&i) {
                let first = hit(&ctx, ("engine", 1_usize, 0_usize));
                let rim = ctx
                    .data(|d| {
                        d.get_temp::<Rect>(egui::Id::new(("review-rim", first.top().to_bits())))
                    })
                    .unwrap();
                rims.push([i as f32, rim.center().x, rim.width(), rim.height()]);
            }
        }
        assert!(app.finish_mapping());
        assert_eq!(app.p.engine_for("VMess"), crate::engine::Engine::Xray);
        assert!(app.dialog.is_none() && app.closing.is_none());
        assert!(
            rims.windows(2)
                .filter(|v| (v[0][1] - v[1][1]).abs() > 0.1)
                .count()
                > 30
        );
        assert!(
            rims.windows(2)
                .all(|pair| (pair[0][1] - pair[1][1]).abs() < 14.),
            "selection jumped between adjacent ticks"
        );
        std::fs::write(
            dir.join("selected-rim.json"),
            serde_json::to_vec(&rims).unwrap(),
        )
        .unwrap();
        std::fs::remove_file(&app.path).unwrap();
        app.readonly = true;
        std::fs::write(
            dir.join("sequence.json"),
            serde_json::to_vec_pretty(&timeline).unwrap(),
        )
        .unwrap();
        return;
    }
    // Assert actual GPU colours, not merely that the slider changes something.
    // Uniform bright/dark images expose a hidden luminance floor immediately.
    render(&mut app, 1120, 760, 1., "", vec![]);
    app.animations = false;
    let mut endpoint_proof = Vec::new();
    for dark in [false, true] {
        for gray in [24_u8, 232_u8] {
            let picture = image::RgbaImage::from_pixel(8, 8, image::Rgba([gray, gray, gray, 255]));
            crate::gpu_fx::VulkanFx::set_wallpaper(&rs, &picture, 8, 8);
            app.wall.contrast = Some(crate::contrast::Backdrop::new(&picture));
            let mut last = None::<[u8; 3]>;
            for tint in [0., 25., 50., 75., 100.] {
                app.p.optics = Optics {
                    dark,
                    tint,
                    blur: 0.,
                    ..Default::default()
                };
                let name = format!("transparency-{dark}-{gray}-{}", 100. - tint);
                render(
                    &mut app,
                    1120,
                    760,
                    1.,
                    &name,
                    vec![egui::Event::PointerGone],
                );
                let image = image::open(dir.join(format!("{name}.png")))
                    .unwrap()
                    .into_rgb8();
                let layout = crate::layout::WindowLayout::new(Rect::from_min_size(
                    egui::Pos2::ZERO,
                    vec2(1120., 760.),
                ));
                // Blank chart interior: no text, pills, borders or shadows.
                let point = layout.content.min + vec2(150., 348.5);
                let pixel = image.get_pixel(point.x as u32, point.y as u32).0;
                let amount = tint * 0.01;
                let amount = if dark {
                    amount + 0.16 * amount * (1. - amount)
                } else {
                    amount
                };
                let target = if dark { [23., 28., 38.] } else { [255.; 3] };
                let expected =
                    target.map(|v| (gray as f32 * (1. - amount) + v * amount).round() as u8);
                assert!(
                    pixel.iter().zip(expected).all(|(v, e)| v.abs_diff(e) <= 3),
                    "hidden card tint: dark={dark},gray={gray},tint={tint},pixel={pixel:?},expected={expected:?}"
                );
                if let Some(last) = last {
                    for channel in 0..3 {
                        if target[channel] >= gray as f32 {
                            assert!(pixel[channel].saturating_add(2) >= last[channel]);
                        } else {
                            assert!(pixel[channel] <= last[channel].saturating_add(2));
                        }
                    }
                }
                last = Some(pixel);
                endpoint_proof.push(serde_json::json!({"dark":dark,"wallpaper":gray,"clarity":100.-tint,"actual":pixel,"expected":expected}));
            }
        }
    }
    std::fs::write(
        dir.join("transparency-endpoint-proof.json"),
        serde_json::to_string_pretty(&endpoint_proof).unwrap(),
    )
    .unwrap();
    app.p = Profile::default();
    app.wall = Default::default();
    app.animations = true;
    render(
        &mut app,
        1920,
        1008,
        1.,
        "transparency-clear-preview",
        vec![],
    );
    app.p.optics.tint = 0.;
    app.p.optics.dark = true;
    render(&mut app, 1920, 1008, 1., "transparency-clear-dark", vec![]);
    app.p.optics.dark = false;
    render(&mut app, 1920, 1008, 1., "transparency-clear-light", vec![]);
    if std::env::var_os("RAIN_TRANSPARENCY_ONLY").is_some() {
        return;
    }
    // Reopen over deliberately different lower-page content. A frozen UI
    // screenshot would otherwise hide the bug when only the open frame changes.
    let changed = |a: &image::RgbaImage, b: &image::RgbaImage, area: Rect| {
        let mut count = 0;
        for y in
            area.top().ceil().max(0.) as u32..area.bottom().floor().min(a.height() as f32) as u32
        {
            for x in
                area.left().ceil().max(0.) as u32..area.right().floor().min(a.width() as f32) as u32
            {
                if a.get_pixel(x, y)
                    .0
                    .iter()
                    .zip(b.get_pixel(x, y).0)
                    .any(|(a, b)| a.abs_diff(b) > 2)
                {
                    count += 1;
                }
            }
        }
        count
    };
    let mut layer_proof = Vec::new();
    let captures = screenshot_requests.get();
    app.animations = false;
    app.last_mem = 100000.;
    for dark in [false, true] {
        for tint in [0., 50., 100.] {
            for blur in [0., 16.] {
                app.p = Profile::default();
                app.p.optics = Optics {
                    dark,
                    tint,
                    blur,
                    ..Default::default()
                };
                app.page = 0;
                let name = format!("layers-{dark}-{tint}-{blur}");
                let mut panels = Vec::new();
                let mut bases = Vec::new();
                for (index, memory) in [11.1, 9999.9].into_iter().enumerate() {
                    app.dialog = None;
                    app.closing = None;
                    // Neutral labels stay white even in the legacy synthetic
                    // white-on-white fixture. Vary a colored plot there too,
                    // so a transparent or captured lower layer cannot pass.
                    app.rates = if !dark && tint == 100. {
                        [vec![1., if index == 0 { 18. } else { 2. }, 1., 0.], vec![]]
                    } else {
                        Default::default()
                    };
                    app.mem = memory;
                    render(
                        &mut app,
                        1120,
                        760,
                        1.,
                        "layer-underlay",
                        vec![egui::Event::PointerGone],
                    );
                    bases.push(
                        image::open(dir.join("layer-underlay.png"))
                            .unwrap()
                            .into_rgba8(),
                    );
                    app.open(Dialog::Services);
                    render(&mut app, 1120, 760, 1., "", vec![]);
                    render(&mut app, 1120, 760, 1., "", vec![]);
                    let filename = format!("{name}-{index}");
                    render(&mut app, 1120, 760, 1., &filename, vec![]);
                    panels.push(
                        image::open(dir.join(format!("{filename}.png")))
                            .unwrap()
                            .into_rgba8(),
                    );
                }
                let bounds = ctx
                    .data(|d| d.get_temp::<Rect>(egui::Id::new("modal-surface")))
                    .unwrap()
                    .shrink(6.);
                let underlay = changed(&bases[0], &bases[1], bounds);
                let leaked = changed(&panels[0], &panels[1], bounds);
                assert!(
                    underlay > 20,
                    "negative control did not change lower-page text: {name} ({underlay})"
                );
                assert_eq!(leaked, 0, "lower-page text leaked into {name}");
                layer_proof.push(serde_json::json!({"dark":dark,"tint":tint,"blur":blur,"underlay_changed_pixels":underlay,"popup_changed_pixels":leaked}));
            }
        }
    }
    assert_eq!(
        screenshot_requests.get(),
        captures,
        "opening a panel must not capture lower UI"
    );
    std::fs::write(
        dir.join("layers-isolation-proof.json"),
        serde_json::to_string_pretty(&layer_proof).unwrap(),
    )
    .unwrap();
    app.dialog = None;
    app.closing = None;
    app.last_mem = -5.;
    app.animations = true;
    if std::env::var_os("RAIN_LAYER_ONLY").is_some() {
        return;
    }
    app.p = Profile::default();
    render(&mut app, 1120, 760, 1., "overview", vec![]);
    render(&mut app, 1120, 760, 1., "native-material", vec![]);
    app.p = test_profile();
    render(&mut app, 1120, 760, 1., "overview-test-nodes", vec![]);
    frame_step.set(1. / 60.);
    let point = pos2(112., 176.);
    for pressed in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![
                egui::Event::PointerMoved(point),
                egui::Event::PointerButton {
                    pos: point,
                    button: egui::PointerButton::Primary,
                    pressed,
                    modifiers: Default::default(),
                },
            ],
        )
    }
    assert_eq!(app.page, 1);
    for i in 0..16 {
        render(
            &mut app,
            1120,
            760,
            1.,
            match i {
                0 => "nav-start",
                4 => "nav-moving",
                15 => "nav-end",
                _ => "",
            },
            vec![],
        );
    }
    let navigation = ["nav-start", "nav-moving", "nav-end"].map(|name| {
        image::open(dir.join(format!("{name}.png")))
            .unwrap()
            .into_rgb8()
    });
    for pair in navigation.windows(2) {
        let changed = pair[0]
            .enumerate_pixels()
            .filter(|(x, y, p)| {
                *x > 267
                    && *x < 1050
                    && *y > 45
                    && *y < 222
                    && p.0
                        .iter()
                        .zip(pair[1].get_pixel(*x, *y).0)
                        .any(|(a, b)| a.abs_diff(b) > 3)
            })
            .count();
        println!("page transition changed pixels: {changed}");
        assert!(changed > 300, "missing page transition");
    }
    app.go(4);
    for _ in 0..4 {
        render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
    }
    let (_, before_reverse, _) = ctx
        .data(|d| d.get_temp::<(Rect, Rect, f32)>(egui::Id::new("nav-glass")))
        .unwrap();
    app.go(0);
    render(&mut app, 1120, 760, 1., "nav-reverse", vec![]);
    let (track, after_reverse, _) = ctx
        .data(|d| d.get_temp::<(Rect, Rect, f32)>(egui::Id::new("nav-glass")))
        .unwrap();
    assert!(
        (after_reverse.center().y - before_reverse.center().y).abs() < 20.,
        "navigation jumped on retarget"
    );
    assert!(
        track.contains_rect(after_reverse),
        "navigation glass clipped on reversal"
    );
    frame_step.set(0.4);
    app.p.subs[0].usage.quota = Some((7 * 1024 * 1024, 18 * 1024 * 1024));
    app.p.subs[1].usage.quota = Some((981, 0));
    app.p.subs[2].name = "长名称 · 测试订阅 · 多个地区的教育网和家庭宽带节点 · Rain".into();
    app.p.daily = vec![
        (crate::migrate::today(), 24 * 1024 * 1024),
        (crate::migrate::today() - 1, 26 << 30),
        (crate::migrate::today() - 4, 54 << 30),
    ];
    app.log(
        3,
        "本地回归 · ".to_owned() + &"长日志需要完整换行并与时间、类别对齐。".repeat(7),
    );
    app.log(1, "换行后的下一条日志".into());
    for (i, page) in ["overview", "nodes", "subscriptions", "logs", "settings"]
        .iter()
        .enumerate()
    {
        app.page = i;
        app.p.optics.dark = false;
        render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
        render(&mut app, 1120, 760, 1., &format!("native-{page}"), vec![]);
        app.p.optics.dark = true;
        render(&mut app, 1280, 820, 1.5, "", vec![]);
        render(
            &mut app,
            1280,
            820,
            1.5,
            &format!("wide-dark-{page}"),
            vec![],
        );
    }
    frame_step.set(0.75);
    for tab in 0..2 {
        app.setting = tab;
        render(&mut app, 920, 620, 1.25, "", vec![]);
        render(
            &mut app,
            920,
            620,
            1.25,
            &format!("settings-tab-{tab}"),
            vec![],
        );
    }
    frame_step.set(0.4);
    app.setting = 0;
    app.p.optics.dark = false;
    app.p.node_scope = Some(String::new());
    app.p.node_filter = 0;
    // Reproduce the two-subscription / manual group layout with isolated loopback
    // fixtures. These never enter a release build or a user's saved configuration.
    app.p.subs.truncate(2);
    app.p.subs[0].url = "https://tokyo.example.invalid/list".into();
    app.p.subs[1].url = "https://sg.example.invalid/list".into();
    app.p.subs[1].usage.quota = Some((5 << 30, 40 << 30));
    app.p.nodes.truncate(4);
    app.p.nodes.extend(parse_share_links(
        "socks5://127.0.0.1:16001#伦敦 · London\nsocks5://127.0.0.1:16002#香港 · Hong Kong",
        Some("s0".into()),
        "东京 · Tokyo",
    ));
    app.p.nodes.extend(parse_share_links(
        "socks5://127.0.0.1:16003#美国 · San Jose\nsocks5://127.0.0.1:16004#大阪 · Osaka",
        None,
        "手动节点",
    ));
    for (n, ms) in app
        .p
        .nodes
        .iter_mut()
        .zip([37, 107, 206, 503, 124, 200, 0, -1])
    {
        n.tcp_ms = ms;
    }
    app.p.automatic = true;
    let epoch = now();
    app.p.daily = (0..30)
        .map(|i| (epoch / 86400 - i, (i * 17 % 59 + 1) * 1073741824))
        .collect();
    app.p.records = (0..3)
        .map(|i| Record {
            name: app.p.subs[i % 2].name.clone(),
            when: epoch - i as u64 * 3600,
            source: "example.invalid".into(),
            count: if i == 1 { 0 } else { 4 },
            elapsed: 843 + i as u64,
            status: if i == 1 { "更新超时" } else { "已更新" }.into(),
            trigger: "手动".into(),
        })
        .collect();
    for (i, name) in ["overview", "nodes", "subscriptions", "logs", "settings"]
        .iter()
        .enumerate()
    {
        app.page = i;
        render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
        render(
            &mut app,
            1366,
            850,
            1.,
            &format!("port-native-{name}"),
            vec![],
        );
    }
    // Only this dedicated fixture has historical samples. Do not suggest
    // current traffic in the empty profile or in the release executable.
    app.page = 0;
    app.rates = [
        vec![7., 12., 17., 9., 7., 10., 11., 9., 18., 12., 7., 15., 14.8],
        vec![3., 2.5, 2., 4., 2., 3., 2., 3., 4., 4., 2., 3., 3.3],
    ]
    .map(|v| v.into_iter().map(|x| x * 1048576.).collect());
    render(&mut app, 1366, 850, 1., "", vec![]);
    render(&mut app, 1366, 850, 1., "css-rate-start", vec![]);
    app.rates[0].push(21.6 * 1048576.);
    frame_step.set(0.04);
    for i in 0..=11 {
        render(
            &mut app,
            1366,
            850,
            1.,
            match i {
                1 => "css-rate-moving",
                11 => "css-rate-end",
                _ => "",
            },
            vec![],
        );
    }
    let moving = image::open(dir.join("css-rate-moving.png"))
        .unwrap()
        .into_rgb8();
    let settled = image::open(dir.join("css-rate-end.png"))
        .unwrap()
        .into_rgb8();
    let delta = |index| {
        let r = ctx
            .data(|d| d.get_temp::<Rect>(egui::Id::new(("test-rate", index))))
            .unwrap();
        (r.top().ceil() as u32..r.bottom().floor() as u32)
            .flat_map(|y| (r.left().ceil() as u32..r.right().floor() as u32).map(move |x| (x, y)))
            .filter(|&(x, y)| moving.get_pixel(x, y) != settled.get_pixel(x, y))
            .count()
    };
    assert!(
        delta(0_usize) > 20 && delta(1_usize) == 0,
        "only changed rate digits should move"
    );
    app.rates = Default::default();
    let tap = |pos, pressed| egui::Event::PointerButton {
        pos,
        button: egui::PointerButton::Primary,
        pressed,
        modifiers: Default::default(),
    };
    app.page = 1;
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    let import = ctx
        .data(|d| d.get_temp::<Rect>(egui::Id::new("node-import")))
        .unwrap()
        .center();
    frame_step.set(0.05);
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(import)],
    );
    for i in 0..10 {
        render(
            &mut app,
            1366,
            850,
            1.,
            if i == 9 { "css-hover" } else { "" },
            vec![],
        );
    }
    render(&mut app, 1366, 850, 1., "", vec![tap(import, true)]);
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(pos2(463., 135.))],
    );
    for i in 0..10 {
        render(
            &mut app,
            1366,
            850,
            1.,
            if i == 9 { "css-pull" } else { "" },
            vec![],
        );
    }
    let away = pos2(260., 231.);
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(away), tap(away, false)],
    );
    assert!(
        app.dialog.is_none() && app.page == 1,
        "button released outside its target triggered an action"
    );
    app.page = 2;
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    app.p.optics.dark = true;
    render(&mut app, 1366, 850, 1., "dark-only-subscriptions", vec![]);
    assert!(
        ctx.data(|d| d.get_temp::<Rect>(egui::Id::new(("test-hit", "theme"))))
            .is_none(),
        "removed theme action still exists"
    );
    app.page = 4;
    render(&mut app, 1366, 850, 1., "", vec![]);
    render(&mut app, 1366, 850, 1., "dark-only-settings", vec![]);
    assert!(
        ctx.data(|d| d.get_temp::<Rect>(egui::Id::new(("test-hit", "dark-setting"))))
            .is_none(),
        "removed light/dark setting still exists"
    );
    render(&mut app, 1120, 760, 1., "", vec![]);
    assert!(app.p.optics.dark, "resize changed the dark-only theme");
    // This legacy pixel calibration compares against port-native-logs above,
    // which explicitly uses light material. Keep both fixtures identical; the
    // dark-only production profile and removed controls are checked separately.
    app.p.optics.dark = false;
    app.page = 3;
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    frame_step.set(1. / 60.);
    let log_slots = slots(&ctx, "log-filter");
    let start = log_slots[1].center();
    let finish = log_slots[3].center();
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(start), tap(start, true)],
    );
    for i in 0..13 {
        render(
            &mut app,
            1366,
            850,
            1.,
            if i == 12 { "css-tab-held" } else { "" },
            vec![],
        );
        assert_eq!(app.log_filter, 0, "long press must not commit");
    }
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(log_slots[2].center())],
    );
    for i in 0..18 {
        render(
            &mut app,
            1366,
            850,
            1.,
            if i == 17 { "css-tab-drag" } else { "" },
            vec![],
        );
    }
    assert_eq!(
        app.log_filter, 0,
        "drag changed the active filter before release"
    );
    let dragged = image::open(dir.join("css-tab-drag.png"))
        .unwrap()
        .into_rgb8();
    let flat = image::open(dir.join("port-native-logs.png"))
        .unwrap()
        .into_rgb8();
    let rim = log_slots[2];
    let rim_ink = ((rim.top() + 3.) as u32..(rim.top() + 8.) as u32)
        .flat_map(|y| {
            ((rim.center().x - 15.) as u32..(rim.center().x + 15.) as u32).map(move |x| (x, y))
        })
        .filter(|&(x, y)| dragged.get_pixel(x, y).0[1] < 135 && flat.get_pixel(x, y).0[1] > 180)
        .count();
    println!("stray label pixels at top rim: {rim_ink}");
    assert_eq!(rim_ink, 0, "text was copied into the moving glass rim");
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(finish), tap(finish, false)],
    );
    assert_eq!(
        app.log_filter, 3,
        "drag release failed to commit the nearest option"
    );
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(finish), tap(finish, true)],
    );
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(start), egui::Event::PointerGone],
    );
    render(&mut app, 1366, 850, 1., "", vec![tap(start, false)]);
    assert_eq!(app.log_filter, 3, "pointer cancellation changed the filter");
    frame_step.set(0.4);
    for (index, expected) in [(1, 2), (2, 1), (3, 3), (0, 0)] {
        let pos = log_slots[index].center();
        for down in [true, false] {
            render(
                &mut app,
                1366,
                850,
                1.,
                "",
                vec![egui::Event::PointerMoved(pos), tap(pos, down)],
            );
        }
        assert_eq!(app.log_filter, expected, "log filter at slot {index}");
    }
    let quick = log_slots[1].center();
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![
            egui::Event::PointerMoved(quick),
            tap(quick, true),
            tap(quick, false),
        ],
    );
    assert_eq!(app.log_filter, 2, "same-frame tab click did not commit");
    let pause = hit(&ctx, ("log-actions", 0_usize)).center();
    for state in [true, false] {
        for down in [true, false] {
            render(
                &mut app,
                1366,
                850,
                1.,
                "",
                vec![egui::Event::PointerMoved(pause), tap(pause, down)],
            );
        }
        assert_eq!(app.paused.is_some(), state);
    }
    app.page = 0;
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    let (keep_pending, waiting) = std::sync::mpsc::channel();
    app.launching = Some(waiting);
    frame_step.set(1. / 60.);
    for i in 0..20 {
        render(
            &mut app,
            1366,
            850,
            1.,
            match i {
                3 => "connection-merge",
                19 => "connection-waiting",
                _ => "",
            },
            vec![],
        );
    }
    assert!(app.launching.is_some());
    let cancel = hit(&ctx, "connect").center();
    for down in [true, false] {
        render(
            &mut app,
            1366,
            850,
            1.,
            "",
            vec![egui::Event::PointerMoved(cancel), tap(cancel, down)],
        );
    }
    assert!(
        app.launching.is_none(),
        "connection button did not cancel the pending request"
    );
    assert!(app.core.is_none());
    drop(keep_pending);
    for i in 0..24 {
        render(
            &mut app,
            1366,
            850,
            1.,
            if i == 23 { "connection-cancelled" } else { "" },
            vec![],
        );
    }
    frame_step.set(0.4);
    app.page = 2;
    app.p.optics.dark = false;
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    // Wait for the destination to be visible before testing its drag gesture.
    // Hidden incoming pages deliberately reject clicks during the fade-through.
    render(&mut app, 1366, 850, 1., "", vec![]);
    assert!(!app.page_motion.moving());
    frame_step.set(1. / 60.);
    let auto_rect = hit(&ctx, "auto");
    let knob = auto_rect.right_center() - vec2(10., 0.);
    render(
        &mut app,
        1366,
        850,
        1.,
        "",
        vec![egui::Event::PointerMoved(knob), tap(knob, true)],
    );
    for i in 0..28 {
        render(
            &mut app,
            1366,
            850,
            1.,
            if i == 27 { "css-switch-held" } else { "" },
            vec![],
        );
    }
    assert!(app.p.automatic);
    let off = auto_rect.left_center() + vec2(8., 0.);
    render(
        &mut app,
        1366,
        850,
        1.,
        "css-switch-drag",
        vec![egui::Event::PointerMoved(off)],
    );
    assert!(app.p.automatic, "switch toggled while still held");
    render(&mut app, 1366, 850, 1., "", vec![tap(off, false)]);
    assert!(!app.p.automatic, "switch must follow the release position");
    frame_step.set(0.4);
    let failed = hit(&ctx, ("rec", 1_usize)).center();
    for pressed in [true, false] {
        render(
            &mut app,
            1366,
            850,
            1.,
            "",
            vec![egui::Event::PointerMoved(failed), tap(failed, pressed)],
        );
    }
    assert_eq!(app.expanded, Some(1));
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    app.readonly = false;
    let records = app.p.records.clone();
    render(&mut app, 1366, 850, 1., "css-record-error", vec![]);
    let clear = hit(&ctx, "clear-sub");
    assert!(clear.right() < hit(&ctx, "export-sub").left());
    for pressed in [true, false] {
        render(
            &mut app,
            1366,
            850,
            1.,
            "",
            vec![
                egui::Event::PointerMoved(clear.center()),
                tap(clear.center(), pressed),
            ],
        );
    }
    assert!(app.p.records.is_empty() && app.record_motion.is_empty() && app.expanded.is_none());
    render(
        &mut app,
        1366,
        850,
        1.,
        "subscriptions-cleared",
        vec![egui::Event::PointerGone],
    );
    app.readonly = true;
    app.p.records = records;
    let click = |pos, pressed| egui::Event::PointerButton {
        pos,
        button: egui::PointerButton::Primary,
        pressed,
        modifiers: Default::default(),
    };
    render(&mut app, 1120, 760, 1., "", vec![]);
    let toggle = hit(&ctx, "auto").center();
    let auto = app.p.automatic;
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(toggle), click(toggle, down)],
        );
    }
    assert_ne!(auto, app.p.automatic, "subscription switch did not change");
    frame_step.set(1. / 60.);
    for i in 0..24 {
        render(
            &mut app,
            1120,
            760,
            1.,
            if i == 5 { "auto-moving" } else { "" },
            vec![],
        );
    }
    frame_step.set(0.4);
    render(&mut app, 1120, 760, 1., "auto-end", vec![]);
    app.p.automatic = auto;
    for (i, name) in ["nodes", "subscriptions", "logs", "settings"]
        .iter()
        .enumerate()
    {
        app.page = i + 1;
        app.p.optics.dark = i % 2 == 1;
        render(&mut app, 920, 620, 1.25, "", vec![]);
        render(&mut app, 920, 620, 1.25, name, vec![])
    }
    app.page = 0;
    app.p.optics.dark = true;
    render(&mut app, 1280, 820, 1.5, "", vec![]);
    render(&mut app, 1280, 820, 1.5, "dark", vec![]);
    for dialog in [
        Dialog::Appearance,
        Dialog::Kernel,
        Dialog::Import,
        Dialog::Exit,
        Dialog::Services,
        Dialog::Routing,
        Dialog::Backup,
        Dialog::Mapping,
        Dialog::Add,
        Dialog::Details("s0".into()),
    ] {
        let name = format!("{dialog:?}").split('(').next().unwrap().to_string();
        app.open(dialog);
        render(&mut app, 920, 620, 1., "", vec![]);
        render(&mut app, 920, 620, 1., "", vec![]);
        render(&mut app, 920, 620, 1., &name, vec![]);
    }
    app.dialog = None;
    app.closing = None;
    app.page = 2;
    app.p.optics.dark = false;
    render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
    let popup_captures = screenshot_requests.get();
    app.open(Dialog::Appearance);
    render(&mut app, 1366, 850, 1., "", vec![]);
    render(&mut app, 1366, 850, 1., "", vec![]);
    render(&mut app, 1366, 850, 1., "css-appearance", vec![]);
    assert_eq!(
        screenshot_requests.get(),
        popup_captures,
        "popover must not capture lower UI"
    );
    app.p = Profile::default();
    app.page = 0;
    app.dialog = None;
    app.path = dir.join("optics-test.json");
    app.readonly = false;
    let press = |pos, pressed| egui::Event::PointerButton {
        pos,
        button: egui::PointerButton::Primary,
        pressed,
        modifiers: Default::default(),
    };
    render(&mut app, 1120, 760, 1., "", vec![]);
    // Press/release the current tab while another route is waiting for a
    // core. A cancelled gesture must leave it pending; a click must undo it.
    let current = slots(&ctx, "route")[app.p.route].center();
    let target = crate::parser::parse_share_links("socks5://127.0.0.1:9888", None, "test")
        .pop()
        .unwrap();
    app.pending_engine = Some(crate::network::PendingEngine {
        from: "still-live".into(),
        node: target,
        route: 1,
        mapping: None,
        expected: crate::engine::Engine::SingBox,
    });
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(current), press(current, down)],
        );
        assert_eq!(app.pending_engine.is_some(), down);
    }
    assert_eq!(app.p.route, Profile::default().route);
    let appearance = hit(&ctx, "appearance").center();
    let captures = screenshot_requests.get();
    frame_step.set(0.05);
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![
                egui::Event::PointerMoved(appearance),
                press(appearance, down),
            ],
        );
    }
    assert!(app.dialog == Some(Dialog::Appearance));
    for step in 1..=26 {
        render(
            &mut app,
            1120,
            760,
            1.,
            match step {
                3 => "css-appearance-seed",
                5 => "css-appearance-rise",
                8 => "css-appearance-settle",
                _ => "",
            },
            vec![],
        );
    }
    assert_eq!(
        screenshot_requests.get(),
        captures,
        "opening must not capture every frame"
    );
    frame_step.set(0.4);
    assert_eq!(
        screenshot_requests.get(),
        captures,
        "popover samples wallpaper only"
    );
    app.p.optics.dark = true;
    render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
    assert_eq!(
        screenshot_requests.get(),
        captures,
        "theme edits must not recapture lower UI"
    );
    app.open(Dialog::Appearance);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "appearance-dark", vec![]);
    app.p.optics.dark = false;
    app.open(Dialog::Appearance);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "appearance-light", vec![]);
    app.wall.request(
        std::path::PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("assets/rain.webp"),
        &ctx,
    );
    for _ in 0..60 {
        render(&mut app, 1120, 760, 1., "", vec![]);
        if !app.wall.loading() {
            break;
        }
    }
    assert!(matches!(app.p.optics.background, Background::File(_)));
    assert_eq!(
        screenshot_requests.get(),
        captures,
        "wallpaper edits must not capture lower UI"
    );
    let original = app.p.optics.clone();
    let rail = ctx
        .data(|d| d.get_temp::<Rect>(egui::Id::new(("track", "边缘倒角宽度"))))
        .unwrap();
    let grip = rail.left_center() + vec2(rail.width() * original.bezel / 200. + 12., 0.);
    frame_step.set(1. / 60.);
    render(
        &mut app,
        1120,
        760,
        1.,
        "",
        vec![egui::Event::PointerMoved(grip), press(grip, true)],
    );
    for i in 0..28 {
        render(
            &mut app,
            1120,
            760,
            1.,
            match i {
                4 => "css-slider-opening",
                27 => "css-slider-held",
                _ => "",
            },
            vec![],
        );
        assert_eq!(
            app.p.optics.bezel, original.bezel,
            "grabbing the thumb off center changed the value"
        );
    }
    let moved = grip + vec2(rail.width() * 0.25, 0.);
    render(
        &mut app,
        1120,
        760,
        1.,
        "",
        vec![egui::Event::PointerMoved(moved)],
    );
    assert!(
        (app.p.optics.bezel - original.bezel - 50.).abs() <= 1.01,
        "drag must use relative offset"
    );
    render(
        &mut app,
        1120,
        760,
        1.,
        "css-slider-drag",
        vec![press(moved, false)],
    );
    let held = image::open(dir.join("css-slider-held.png"))
        .unwrap()
        .into_rgb8();
    let center = grip - vec2(17.5, 0.);
    let pixel = |x: f32, y: f32| {
        held.get_pixel((center.x + x).round() as u32, (center.y + y).round() as u32)
            .0
    };
    let filled = pixel(-9., 0.);
    let empty = pixel(16., 0.);
    let rim = pixel(-9., -9.);
    println!("held rail RGB: active={filled:?}, inactive={empty:?}, above={rim:?}");
    assert!(
        filled[2].saturating_sub(filled[0]) > 80
            && empty[2].abs_diff(empty[0]) < 42
            && rim[2].abs_diff(rim[0]) < 56,
        "pressed glass must show the rail beneath, not wallpaper"
    );
    app.p.optics = original.clone();
    frame_step.set(0.4);
    for _ in 0..12 {
        render(&mut app, 1120, 760, 1., "", vec![]);
    }
    for (label, key, min, max) in [
        ("玻璃通透", "clarity", 0., 100.),
        ("卡片模糊", "blur", 0., 16.),
        ("边缘倒角宽度", "bend", 0., 200.),
    ] {
        let track = ctx
            .data(|d| d.get_temp::<Rect>(egui::Id::new(("track", label))))
            .unwrap();
        let value = |a: &RainApp| match label {
            "玻璃通透" => 100. - a.p.optics.tint,
            "卡片模糊" => a.p.optics.blur,
            _ => a.p.optics.bezel,
        };
        let left = track.left_center();
        let right = track.right_center();
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(left), press(left, true)],
        );
        for _ in 0..4 {
            render(&mut app, 1120, 760, 1., "", vec![]);
        }
        render(&mut app, 1120, 760, 1., &format!("{key}-min"), vec![]);
        assert_eq!(value(&app), min, "{label} minimum");
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(track.center())],
        );
        assert_eq!(value(&app), max * 0.5, "{label} midpoint");
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(right)],
        );
        render(&mut app, 1120, 760, 1., "", vec![press(right, false)]);
        for _ in 0..4 {
            render(&mut app, 1120, 760, 1., "", vec![]);
        }
        render(&mut app, 1120, 760, 1., &format!("{key}-max"), vec![]);
        assert_eq!(value(&app), max, "{label} maximum");
        let mut expected = app.p.optics.clone();
        expected.dark = true;
        assert_eq!(RainApp::load(app.path.clone()).p.optics, expected);
        for (key, percent) in [
            (egui::Key::ArrowLeft, 99.),
            (egui::Key::Home, 0.),
            (egui::Key::ArrowRight, 1.),
            (egui::Key::End, 100.),
        ] {
            let events = [true, false]
                .into_iter()
                .map(|pressed| egui::Event::Key {
                    key,
                    physical_key: None,
                    pressed,
                    repeat: false,
                    modifiers: Default::default(),
                })
                .collect();
            render(&mut app, 1120, 760, 1., "", events);
            assert!(
                (value(&app) - max * percent / 100.).abs() < 0.001,
                "{label}: {key:?}"
            );
        }
        let low = image::open(dir.join(format!("{key}-min.png")))
            .unwrap()
            .into_rgb8();
        let high = image::open(dir.join(format!("{key}-max.png")))
            .unwrap()
            .into_rgb8();
        let controls = ctx
            .data(|d| d.get_temp::<Vec<(Rect, Rect, f32)>>(egui::Id::new("glass-selections")))
            .unwrap_or_default();
        let insets = ctx
            .data(|d| d.get_temp::<Vec<Rect>>(egui::Id::new("glass-insets")))
            .unwrap_or_default();
        let difference = |x0, x1, y0, y1, background_only: bool| {
            low.enumerate_pixels()
                .filter(|(x, y, p)| {
                    *x >= x0
                        && *x < x1
                        && *y >= y0
                        && *y < y1
                        && (!background_only
                            || controls
                                .iter()
                                .map(|(track, _, _)| track)
                                .chain(&insets)
                                .all(|track| {
                                    !track.expand(2.).contains(pos2(*x as f32, *y as f32))
                                }))
                        && p.0
                            .iter()
                            .zip(high.get_pixel(*x, *y).0)
                            .any(|(a, b)| a.abs_diff(b) >= 3)
                })
                .count()
        };
        let layout =
            crate::layout::WindowLayout::new(Rect::from_min_size(pos2(0., 0.), vec2(1120., 760.)));
        let card = layout.content;
        let width = ((card.width() - 12. + 14.) * 7. / 12. - 14.).round() + 0.5;
        let x0 = (card.left() + 22.) as u32;
        let x1 = (card.left() + width - 22.) as u32;
        let top = card.top() as u32;
        let edge = difference(x0, x1, top, top + 22, false)
            + difference(x0, x1, top + 192, top + 215, false);
        // The appearance popup now overlaps the left edge of the wider card.
        // Its own material changes with these controls; sample the card alone.
        let exposed_x0 = x0.max((layout.sidebar.left() + 3.5 + 276. + 24.) as u32);
        let center = difference(exposed_x0, x1, top + 26, top + 188, true);
        // Sidebar now fills the client height. Sample actual wallpaper below
        // the overview cards, excluding the sidebar and its drop shadow.
        let outside = difference(300, 1100, 746, 759, false);
        println!("{key} changed pixels: edge={edge}, center={center}, outside={outside}");
        assert_eq!(outside, 0);
        if key == "bend" {
            assert!(edge > 300);
            // The inner tiles are individual lenses: their rims must react
            // even though they sit in the flat area of the parent card.
            let mut changed_tiles = 0;
            for rect in &insets {
                let x = (rect.left() as u32).max(exposed_x0);
                let end = (rect.right() as u32).min(x1);
                if x + 40 < end
                    && rect.top() >= (top + 26) as f32
                    && rect.bottom() <= (top + 188) as f32
                {
                    assert!(
                        difference(x, end, rect.top() as u32, rect.bottom() as u32, false) > 20,
                        "inner lens must refract: {rect:?}"
                    );
                    changed_tiles += 1;
                }
            }
            assert!(changed_tiles > 0, "missing overview lenses: {insets:?}");
            assert_eq!(center, 0)
        } else {
            assert!(center > 1200)
        }
        app.p.optics = original.clone();
        render(&mut app, 1120, 760, 1., "", vec![]);
    }
    let quick = rail.left_center() + vec2(rail.width() * 0.8, 0.);
    render(
        &mut app,
        1120,
        760,
        1.,
        "",
        vec![
            egui::Event::PointerMoved(quick),
            press(quick, true),
            press(quick, false),
        ],
    );
    assert!(
        (app.p.optics.bezel - 160.).abs() < 1.1,
        "quick rail click must apply even when press and release share a frame"
    );
    app.p.optics = original.clone();
    render(&mut app, 1120, 760, 1., "", vec![]);
    let close = ctx
        .data(|d| d.get_temp::<Rect>(egui::Id::new("appearance-done")))
        .unwrap()
        .center();
    frame_step.set(0.05);
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(close), press(close, down)],
        );
    }
    assert!(app.dialog.is_none());
    assert!(app.closing.is_some());
    for step in 1..=16 {
        render(
            &mut app,
            1120,
            760,
            1.,
            if step == 3 {
                "css-appearance-return"
            } else {
                ""
            },
            vec![],
        );
    }
    frame_step.set(0.4);
    assert!(app.closing.is_none());
    assert_eq!(
        screenshot_requests.get(),
        captures,
        "closing must not capture lower UI"
    );
    assert_eq!(app.page, 0);
    // Cancelling an in-flight decode must not undo Remove on a later frame.
    app.wall.request(dir.join("overview.png"), &ctx);
    app.wall.cancel();
    app.p.optics.background = Background::Plain;
    render(&mut app, 1120, 760, 1., "plain", vec![]);
    assert!(!app.wall.loading());
    assert_eq!(app.p.optics.background, Background::Plain);
    let path = dir.join("overview.png");
    app.wall.request(path.clone(), &ctx);
    for _ in 0..50 {
        render(&mut app, 1120, 760, 1., "", vec![]);
        if !app.wall.loading() {
            break;
        }
    }
    assert_eq!(app.p.optics.background, Background::File(path.clone()));
    app.wall.request(dir.join("missing.png"), &ctx);
    for _ in 0..30 {
        render(&mut app, 1120, 760, 1., "", vec![]);
        if !app.wall.loading() {
            break;
        }
    }
    assert_eq!(app.p.optics.background, Background::File(path));
    app.p.optics.background = Background::File(dir.join("deleted-before-startup.png"));
    app.flush();
    let mut restored = RainApp::load(app.path.clone());
    assert!(matches!(restored.p.optics.background, Background::File(_)));
    for _ in 0..30 {
        render(&mut restored, 1120, 760, 1., "", vec![]);
        if !restored.wall.loading() {
            break;
        }
    }
    assert_eq!(restored.p.optics.background, Background::Rain);
    render(&mut restored, 1120, 760, 1., "", vec![]);
    assert!(!restored.wall.loading());
    assert_eq!(
        Profile::read(&app.path).unwrap().optics.background,
        Background::Rain
    );
    // A glass indicator must transmit the scene even after its animation stops.
    // Swap controlled background colours and compare pixels inside each selected
    // face: a fixed grey/white highlight fails this test.
    app.p = Profile::default();
    app.readonly = true;
    app.p.automatic = false;
    app.log_filter = 0;
    app.p.node_filter = 0;
    app.setting = 0;
    app.p.node_scope = Some(String::new());
    app.dialog = None;
    app.closing = None;
    app.entered = -1.;
    frame_step.set(0.75);
    let mut resting_proof = Vec::new();
    for dark in [false, true] {
        for page in [0, 1, 3, 4] {
            app.page = page;
            app.p.optics = Optics {
                dark,
                ..Default::default()
            };
            // Restore the real scene before each resting screenshot. Controlled
            // colours injected below must not leak into the next page's image.
            app.wall = Default::default();
            render(&mut app, 1366, 850, 1., "", vec![egui::Event::PointerGone]);
            render(
                &mut app,
                1366,
                850,
                1.,
                &format!("control-rest-{page}-{dark}"),
                vec![],
            );
            app.p.optics.tint = 25.;
            for (name, color) in [("a", [38, 98, 192, 255]), ("b", [184, 64, 36, 255])] {
                let background = image::RgbaImage::from_pixel(8, 8, image::Rgba(color));
                crate::gpu_fx::VulkanFx::set_wallpaper(&rs, &background, 8, 8);
                render(
                    &mut app,
                    1366,
                    850,
                    1.,
                    &format!("glass-{page}-{dark}-{name}"),
                    vec![],
                );
            }
            let a = image::open(dir.join(format!("glass-{page}-{dark}-a.png")))
                .unwrap()
                .into_rgb8();
            let b = image::open(dir.join(format!("glass-{page}-{dark}-b.png")))
                .unwrap()
                .into_rgb8();
            let controls = ctx
                .data(|d| d.get_temp::<Vec<(Rect, Rect, f32)>>(egui::Id::new("glass-selections")))
                .unwrap();
            assert_eq!(
                controls.len(),
                if page == 1 { 3 } else { 2 },
                "missing nav or segmented glass on page {page}"
            );
            for (track, lens, motion) in controls {
                assert_eq!(motion, 0., "test must inspect resting glass");
                assert!(
                    track.expand(1.).contains_rect(lens),
                    "glass escaped its track"
                );
                let r = lens.shrink(5.);
                let mut changed = 0;
                let mut total = 0;
                for y in r.top().ceil() as u32..r.bottom().floor() as u32 {
                    for x in r.left().ceil() as u32..r.right().floor() as u32 {
                        total += 1;
                        if a.get_pixel(x, y)
                            .0
                            .iter()
                            .zip(b.get_pixel(x, y).0)
                            .any(|(a, b)| a.abs_diff(b) > 20)
                        {
                            changed += 1;
                        }
                    }
                }
                assert!(
                    changed * 3 > total,
                    "resting selection is opaque: page {page}, dark={dark}, {changed}/{total}"
                );
                resting_proof.push(serde_json::json!({
                    "page": page, "dark": dark, "motion": motion,
                    "track": [track.left(), track.top(), track.width(), track.height()],
                    "lens": [lens.left(), lens.top(), lens.width(), lens.height()],
                    "changed_pixels": changed, "checked_pixels": total
                }));
            }
        }
    }
    // Current work: validate real hit rectangles and moving content, including
    // a quick reversal, OS motion preference, and a mid-animation DPI change.
    app.p.optics = Optics::default();
    app.wall = Default::default();
    app.page = 1;
    app.p.node_scope = Some(String::new());
    app.p.node_filter = 0;
    frame_step.set(0.4);
    render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
    render(&mut app, 1120, 760, 1., "ui-toolbar-wide", vec![]);
    let controls = ctx
        .data(|d| d.get_temp::<[Rect; 4]>(egui::Id::new("node-toolbar")))
        .unwrap();
    assert!(controls.iter().all(|r| r.top() == controls[0].top()));
    for scale in [1., 1.25, 1.5, 1.75, 2.] {
        render(
            &mut app,
            920,
            620,
            scale,
            &format!("ui-toolbar-dpi-{scale}"),
            vec![],
        );
        let controls = ctx
            .data(|d| d.get_temp::<[Rect; 4]>(egui::Id::new("node-toolbar")))
            .unwrap();
        assert!(controls.iter().all(|r| r.top() == controls[0].top()));
        assert!(controls.windows(2).all(|r| r[0].right() < r[1].left()));
    }
    app.page = 4;
    app.setting = 0;
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "ui-general-clean", vec![]);
    frame_step.set(1. / 60.);
    app.setting = 1;
    for i in 0..12 {
        render(
            &mut app,
            1120,
            760,
            1.,
            if i == 6 { "ui-settings-slide" } else { "" },
            vec![],
        );
    }
    assert!(app.settings_motion.moving());
    let before = app.settings_motion.frames();
    app.setting = 0;
    render(&mut app, 1120, 760, 1., "ui-settings-reverse", vec![]);
    let after = app.settings_motion.frames();
    for pane in after {
        let old = before.iter().find(|p| p.page == pane.page).unwrap();
        assert!((pane.x - old.x).abs() < 0.12, "setting jumped on reversal");
    }
    for _ in 0..42 {
        render(&mut app, 1120, 760, 1., "", vec![]);
    }
    assert!(!app.settings_motion.moving());
    app.page = 1;
    for i in 0..42 {
        render(
            &mut app,
            1120,
            760,
            1.,
            if i == 5 { "ui-main-slide" } else { "" },
            vec![],
        );
    }
    assert!(!app.page_motion.moving());
    app.page = 4;
    render(&mut app, 1120, 760, 1., "", vec![]);
    assert!(app.page_motion.moving());
    render(&mut app, 920, 620, 1.5, "ui-resize-interrupt", vec![]);
    assert!(!app.page_motion.moving() && !app.settings_motion.moving());
    app.animations = false;
    app.page = 0;
    render(&mut app, 1120, 760, 1., "ui-motion-disabled", vec![]);
    assert!(!app.page_motion.moving());
    app.open(Dialog::Services);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "ui-services-close", vec![]);
    let close = ctx
        .data(|d| d.get_temp::<Rect>(egui::Id::new("dialog-close")))
        .unwrap();
    for pressed in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![
                egui::Event::PointerMoved(close.center()),
                tap(close.center(), pressed),
            ],
        );
    }
    assert!(app.dialog.is_none(), "close icon hit target does not work");
    render(&mut app, 1120, 760, 1., "", vec![]);
    assert!(app.closing.is_none());
    app.animations = true;
    // Every screenshot is rendered by the same Vulkan path as the release.
    // These are logical size/DPI simulations, not claims of physical multi-monitor coverage.
    app.readonly = true;
    app.p = test_profile();
    app.p.subs[0].name = "长订阅名称 · Tokyo · Windows 边界检查".into();
    app.logs.clear();
    app.log(
        1,
        "本地隔离布局验证：中文、Latin、12345 与较长文本需要自然换行。".repeat(3),
    );
    app.animations = false;
    frame_step.set(0.75);
    for (label, w, h, scale) in [
        ("snap", 640, 620, 1.),
        ("minimum", 920, 620, 1.25),
        ("dpi150", 1120, 760, 1.5),
        ("dpi175", 1280, 900, 1.75),
        ("maximized", 1920, 1080, 1.),
        ("dpi200", 960, 650, 2.),
    ] {
        for (page, name) in ["overview", "nodes", "subscriptions", "logs", "settings"]
            .iter()
            .enumerate()
        {
            app.page = page;
            app.setting = 0;
            app.p.optics = Optics {
                dark: scale >= 1.5,
                ..Default::default()
            };
            app.wall = Default::default();
            render(&mut app, w, h, scale, "", vec![egui::Event::PointerGone]);
            render(
                &mut app,
                w,
                h,
                scale,
                &format!("next-{label}-{name}"),
                vec![],
            );
            if page == 4 {
                assert_eq!(slots(&ctx, "settings").len(), 2);
                let layout = crate::layout::WindowLayout::new(Rect::from_min_size(
                    pos2(0., 0.),
                    vec2(w as f32, h as f32),
                ));
                for _ in 0..6 {
                    render(
                        &mut app,
                        w,
                        h,
                        scale,
                        "",
                        vec![
                            egui::Event::PointerMoved(layout.content.center()),
                            egui::Event::MouseWheel {
                                unit: egui::MouseWheelUnit::Point,
                                delta: vec2(0., -700.),
                                modifiers: Default::default(),
                            },
                        ],
                    );
                }
                render(
                    &mut app,
                    w,
                    h,
                    scale,
                    &format!("next-{label}-settings-bottom"),
                    vec![egui::Event::PointerGone],
                );
                let mapping = hit(&ctx, "map");
                assert!(
                    layout.content.shrink(10.).contains(mapping.center()),
                    "kernel mapping unreachable at {label}: {mapping:?}"
                );
            }
        }
    }
    for dark in [false, true] {
        for (blur, tint) in [(0., 0.), (8., 50.), (16., 100.)] {
            app.page = 4;
            app.setting = 0;
            app.p.optics = Optics {
                dark,
                blur,
                tint,
                ..Default::default()
            };
            app.wall = Default::default();
            render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
            render(
                &mut app,
                1120,
                760,
                1.,
                &format!("next-glass-{dark}-{blur}-{tint}"),
                vec![],
            );
        }
    }
    app.open(Dialog::Mapping);
    render(&mut app, 920, 620, 1.5, "", vec![]);
    render(&mut app, 920, 620, 1.5, "next-kernel-mapping", vec![]);
    app.dialog = None;
    app.animations = true;
    std::fs::write(
        dir.join("glass-rest-proof.json"),
        serde_json::to_string_pretty(&resting_proof).unwrap(),
    )
    .unwrap();
    app.p = Profile::default();
    app.page = 0;
    app.dialog = None;
    app.closing = None;
    app.core = None;
    app.animations = false;
    app.wall = Default::default();
    let captures_before = screenshot_requests.get();
    let mut overview_proof = Vec::new();
    for (name, w, h, scale) in [
        ("preview", 1120, 760, 1.),
        ("stacked", 640, 620, 1.),
        ("dpi125", 920, 620, 1.25),
        ("dpi150", 1120, 760, 1.5),
        ("dpi175", 1280, 900, 1.75),
        ("maximized", 1920, 1080, 1.),
        ("dpi200", 960, 650, 2.),
    ] {
        render(&mut app, w, h, scale, "", vec![egui::Event::PointerGone]);
        render(
            &mut app,
            w,
            h,
            scale,
            &format!("dark-overview-{name}"),
            vec![],
        );
        let layout = ctx
            .data(|d| d.get_temp::<crate::layout::OverviewLayout>(egui::Id::new("overview-layout")))
            .unwrap();
        if layout.connection.left() != layout.local_proxy.left() {
            assert_eq!(layout.connection.top(), layout.local_proxy.top());
            assert_eq!(layout.connection.bottom(), layout.local_proxy.bottom());
            assert_eq!(layout.rates.top(), layout.node_group.top());
            assert_eq!(layout.services.bottom(), layout.node_group.bottom());
        } else {
            assert_eq!(layout.local_proxy.top() - layout.services.bottom(), 14.);
        }
        for i in 0_usize..2 {
            assert!(
                layout
                    .local_proxy
                    .contains_rect(hit(&ctx, ("proxy-mode", i)))
            );
        }
        overview_proof.push(
            serde_json::json!({"name":name,"width":w,"height":h,"scale":scale,
            "connection":[layout.connection.top(),layout.connection.bottom()],
            "local_proxy":[layout.local_proxy.top(),layout.local_proxy.bottom()],
            "node_group":[layout.node_group.top(),layout.node_group.bottom()],
            "dark":app.p.optics.dark}),
        );
    }
    render(&mut app, 1120, 760, 1., "", vec![]);
    let before = serde_json::to_value(&app.p).unwrap();
    assert!(app.readonly);
    let pos = hit(&ctx, ("proxy-mode", 0_usize)).center();
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(pos), tap(pos, down)],
        );
    }
    assert_eq!(serde_json::to_value(&app.p).unwrap(), before);
    app.readonly = false;
    let old_mode = app.p.system_proxy;
    app.toggle_mode(true);
    assert_eq!(app.p.system_proxy, !old_mode);
    assert!(app.launching.is_none() && app.network.is_none());
    app.p = test_profile();
    app.p.system_proxy = true;
    for (i, expected) in [
        (1_usize, (true, true)),
        (0, (false, true)),
        (1, (false, false)),
        (0, (true, false)),
    ] {
        render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
        let pos = hit(&ctx, ("proxy-mode", i)).center();
        for down in [true, false] {
            render(
                &mut app,
                1120,
                760,
                1.,
                "",
                vec![egui::Event::PointerMoved(pos), tap(pos, down)],
            );
        }
        assert_eq!((app.p.system_proxy, app.p.tun), expected);
        assert_eq!(app.displayed_modes(), crate::network::Modes::from(&app.p));
        assert!(app.network.is_none() && app.core.is_none() && app.launching.is_none());
        assert!(app.download.is_none() && app.after_download.is_none());
        app.save_due(&ctx);
        assert!(app.finish_mapping());
        let saved = Profile::read(&app.path).unwrap();
        assert_eq!((saved.system_proxy, saved.tun), expected);
    }
    assert_eq!(
        screenshot_requests.get(),
        captures_before,
        "dark-only UI captured the whole page"
    );
    app.flush();
    let saved = Profile::read(&app.path).unwrap();
    assert_eq!(
        (saved.system_proxy, saved.tun),
        (app.p.system_proxy, app.p.tun)
    );
    app.readonly = true;
    app.p = test_profile();
    render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
    render(&mut app, 1120, 760, 1., "dark-overview-populated", vec![]);
    app.network = Some(crate::network::Session::for_display());
    app.exit = Some("203.0.113.7".into());
    app.country = "AT".into();
    for (w, scale) in [(640, 1.), (920, 1.25), (1120, 1.5), (1920, 2.)] {
        render(&mut app, w, 760, scale, "", vec![]);
        render(
            &mut app,
            w,
            760,
            scale,
            &format!("ui032-region-{w}"),
            vec![],
        );
    }
    app.network = None;
    app.exit = None;
    app.country = "—".into();
    std::fs::write(
        dir.join("dark-overview-layout-proof.json"),
        serde_json::to_string_pretty(&overview_proof).unwrap(),
    )
    .unwrap();
    // Use more than one full row in a single source, a disabled source,
    // an enabled empty source and a separate manual group.
    app.p.node_scope = Some(String::new());
    app.p.node_filter = 0;
    app.p.subs[0].name = "东亚线路".into();
    app.p.subs[1].enabled = false;
    app.p.nodes.truncate(4);
    for (i, name) in [
        "大阪",
        "首尔",
        "香港 01",
        "香港 02",
        "新加坡",
        "台北",
        "伦敦",
        "洛杉矶",
        "首尔 02",
        "东京 02",
    ]
    .iter()
    .enumerate()
    {
        app.p.nodes.extend(parse_share_links(
            &format!("socks5://127.0.0.1:{}#{name}", 16100 + i),
            Some("s0".into()),
            "东亚线路",
        ));
    }
    app.p.nodes.extend(parse_share_links(
        "socks5://127.0.0.1:16200#手动测试",
        None,
        "",
    ));
    for (n, ms) in app.p.nodes.iter_mut().zip([
        38, 135, 0, 0, 200, 201, 501, -1, 72, 87, 0, 350, 60, 46, 12245,
    ]) {
        n.tcp_ms = ms;
    }
    let initial = app.p.selected.clone();
    let catalog = app.catalog();
    let groups: Vec<_> = catalog.summaries(&app.p).collect();
    assert_eq!(groups.len(), 2);
    assert_eq!((groups[0].id, groups[0].count), (Some("s0"), 12));
    assert_eq!((groups[1].id, groups[1].count), (None, 1));
    render(&mut app, 1120, 760, 1., "ui032-groups", vec![]);
    let pos = hit(&ctx, ("overview-group", Some("s0"))).center();
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(pos), tap(pos, down)],
        );
    }
    assert_eq!(app.dialog, Some(Dialog::NodeGroup(Some("s0".into()))));
    assert_eq!(app.p.selected, initial);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "ui032-picker", vec![]);
    let target = app.p.nodes[4].id.clone();
    let pos = hit(&ctx, ("group-choice", &target)).center();
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(pos), tap(pos, down)],
        );
    }
    assert_eq!(app.p.selected.as_ref(), Some(&target));
    assert_eq!(
        app.catalog()
            .summaries(&app.p)
            .next()
            .unwrap()
            .representative
            .id,
        target
    );
    assert!(app.dialog.is_none() && app.core.is_none());
    render(
        &mut app,
        1120,
        760,
        1.,
        "ui032-selected",
        vec![egui::Event::PointerGone],
    );
    app.page = 1;
    for (w, scale, cols) in [
        (1120, 1., 6),
        (1120, 1.5, 6),
        (1920, 1., 6),
        (920, 1.25, 4),
        (640, 1., 2),
    ] {
        render(&mut app, w, 760, scale, "", vec![]);
        render(
            &mut app,
            w,
            760,
            scale,
            &format!("ui032-nodes-{w}-{scale}"),
            vec![],
        );
        let rows: Vec<_> = app.p.nodes().map(|n| hit(&ctx, ("node", &n.id))).collect();
        let pos = rows[cols - 1].center();
        // Feed the cursor history at real frame intervals: isolated samples
        // 750 ms apart are discarded by egui's pointer velocity estimator.
        frame_step.set(1. / 60.);
        render(
            &mut app,
            w,
            760,
            scale,
            "",
            vec![egui::Event::PointerMoved(pos2(50., 430.))],
        );
        for x in [pos.x - 22., pos.x - 12., pos.x - 5.] {
            render(
                &mut app,
                w,
                760,
                scale,
                "",
                vec![egui::Event::PointerMoved(pos2(x, pos.y))],
            );
        }
        render(
            &mut app,
            w,
            760,
            scale,
            "",
            vec![egui::Event::PointerMoved(pos)],
        );
        frame_step.set(0.75);
        for _ in 0..4 {
            render(&mut app, w, 760, scale, "", vec![]);
        }
        render(
            &mut app,
            w,
            760,
            scale,
            &format!("ui032-entry-{w}-{scale}"),
            vec![],
        );
        render(&mut app, w, 760, scale, "", vec![egui::Event::PointerGone]);
        assert_eq!(
            rows.iter().filter(|r| r.top() == rows[0].top()).count(),
            cols
        );
        for n in app.p.nodes() {
            let ping = hit(&ctx, ("ping", &n.id));
            let title = hit(&ctx, ("node", &n.id));
            assert!(ping.left() >= title.left() && ping.right() < w as f32);
            assert!(ping.top() >= title.bottom());
            assert!(!ctx.data(|d| {
                d.get_temp::<Rect>(egui::Id::new(("test-hit", ("copy", &n.id))))
                    .is_some()
            }));
            if n.src_id.is_none() {
                let manage = hit(&ctx, ("manage", &n.id));
                assert!(!ping.intersects(manage) && !title.intersects(manage));
            }
        }
    }
    app.page = 2;
    let today = crate::migrate::today();
    app.p.daily = vec![
        (today, 60 << 30),
        (today - 1, 20 << 30),
        (today - 3, 40 << 30),
        (today - 4, 1 << 30),
        (today - 5, 0),
    ];
    for scale in [1., 1.25, 1.5, 1.75, 2.] {
        render(&mut app, 1120, 760, scale, "", vec![]);
        render(
            &mut app,
            1120,
            760,
            scale,
            &format!("ui032-usage-{scale}"),
            vec![],
        );
    }
    app.page = 4;
    app.setting = 0;
    for width in [640, 1120] {
        render(&mut app, width, 620, 1., "", vec![]);
        app.notice("SOCKS5 65535 本机连接超时，未保存", true);
        render(
            &mut app,
            width,
            620,
            1.,
            &format!("ui032-port-rejection-{width}"),
            vec![],
        );
        app.toast.1 = 0.;
    }
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "ui032-general", vec![]);
    let gap = hit(&ctx, ("network-setting", 0_usize)).center().y - hit(&ctx, "map").center().y;
    let rules = hit(&ctx, "rule-editor");
    let mapping = hit(&ctx, "map");
    assert!((rules.center().y - mapping.center().y).abs() < 1. && rules.left() > mapping.right());
    assert!((49.0..=53.).contains(&gap), "unexpected section gap {gap}");
    use crate::kernels::{Download, State};
    for (label, state) in [
        ("download", State::Downloading(1024, 2048)),
        ("paused", State::Paused),
        ("failed", State::Failed("test".into())),
    ] {
        app.download = Some(Download::for_layout(state));
        render(&mut app, 1120, 850, 1., &format!("ui032-{label}"), vec![]);
        let actions = hit(&ctx, "map");
        let first_switch = hit(&ctx, ("network-setting", 0_usize));
        assert!((first_switch.center().y - actions.center().y - gap).abs() < 1.);
        assert!(
            (actions.center().y - mapping.center().y - 56.).abs() < 1.,
            "{label}: missing progress row"
        );
    }
    app.download = None;
    app.readonly = false;
    let candidate = crate::ingress::random_ports(&[], &Default::default()).unwrap();
    app.socks = candidate.socks.to_string();
    app.http = candidate.http.to_string();
    app.animations = true;
    render(&mut app, 1120, 760, 1., "", vec![]);
    let pos = hit(&ctx, "save-ports").center();
    frame_step.set(1. / 120.);
    for down in [true, false] {
        render(
            &mut app,
            1120,
            760,
            1.,
            "",
            vec![egui::Event::PointerMoved(pos), tap(pos, down)],
        );
    }
    assert!(app.finish_mapping());
    assert_eq!(app.toast.0, "端口已保存");
    let reopened = Profile::read(&app.path).unwrap();
    assert_eq!(
        (reopened.socks, reopened.http),
        (candidate.socks, candidate.http)
    );
    for i in 0..=70 {
        let name = if [4, 10, 22, 45, 70].contains(&i) {
            format!("ui032-toast-{i}")
        } else {
            String::new()
        };
        render(&mut app, 1120, 760, 1., &name, vec![]);
    }
    frame_step.set(0.4);
    // Exercise real drawing, clicks and file export with a paused snapshot.
    app.animations = false;
    app.readonly = true;
    app.page = 3;
    app.log_filter = 0;
    app.logs.clear();
    app.paused = None;
    app.toast.1 = 0.;
    for i in 0..3 {
        app.log(3, "更新订阅「测试线路」：请求超时".into());
        if i == 0 {
            app.log(2, "已验证备用节点".into());
        }
    }
    let action = |i: usize, down| {
        let pos = hit(&ctx, ("log-actions", i)).center();
        vec![egui::Event::PointerMoved(pos), tap(pos, down)]
    };
    for (width, dpi) in [(640, 1.), (920, 1.25), (1120, 1.), (1120, 1.5), (1120, 2.)] {
        render(
            &mut app,
            width,
            760,
            dpi,
            "",
            vec![egui::Event::PointerGone],
        );
        render(
            &mut app,
            width,
            760,
            dpi,
            &format!("ui032-reports-{width}-{dpi}"),
            vec![],
        );
    }
    for down in [true, false] {
        render(&mut app, 1120, 760, 2., "", action(0, down));
    }
    assert!(app.paused.is_some());
    app.log(3, "更新订阅「测试线路」：请求超时".into());
    for down in [true, false] {
        render(&mut app, 1120, 760, 2., "", action(1, down));
    }
    let text = std::fs::read_to_string(dir.join("Rain-logs.txt")).unwrap();
    assert_eq!(text.lines().count(), 2);
    assert!(text.ends_with("请求超时 +2\n"));
    assert!(app.logs.export(0).ends_with("请求超时 +3\n"));
    for down in [true, false] {
        render(&mut app, 1120, 760, 2., "", action(2, down));
    }
    assert_eq!(app.logs.len(), 0);
    assert!(app.paused.is_none());
    app.page = 1;
    app.toast.1 = 0.;
    app.p = Profile::default();
    app.p.subs.push(Subscription {
        id: "demo".into(),
        name: "测试线路".into(),
        url: String::new(),
        enabled: true,
        updated: 0,
        attempted: 0,
        partial: false,
        usage: Default::default(),
    });
    for (i, name) in [
        "🇫🇷 巴黎",
        "巴西",
        "英国",
        "🇦🇪 迪拜",
        "阿根廷",
        "尼泊尔",
        "🇳🇿 奥克兰",
        "加拿大",
        "南非",
        "马来西亚",
        "越南",
        "瑞士",
        "挪威",
        "印度尼西亚",
        "芬兰",
        "冰岛",
        "葡萄牙",
        "墨西哥",
        "Austria",
        "Russia",
        "印度",
        "巴基斯坦",
        "以色列",
        "未知线路",
    ]
    .iter()
    .enumerate()
    {
        app.p.nodes.extend(parse_share_links(
            &format!("socks://127.0.0.1:{}#{name}", 19000 + i),
            Some("demo".into()),
            "测试线路",
        ));
    }
    app.check_scope();
    app.p.node_filter = 0;
    app.p.node_scope = Some(String::new());
    render(&mut app, 1120, 760, 1., "", vec![egui::Event::PointerGone]);
    render(&mut app, 1120, 760, 1., "ui032-flags-grid", vec![]);
    app.open(Dialog::Backup);
    render(&mut app, 1120, 760, 1., "", vec![]);
    render(&mut app, 1120, 760, 1., "ui032-flags-backup", vec![]);
    app.dialog = None;
    std::fs::remove_file(&app.path).unwrap();
    println!("offscreen harness private WS sample max: {peak:.1} MiB");
}
