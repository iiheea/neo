//! Real networking is opt-in and additionally restricted to our disposable VM.
use crate::{app::RainApp, engine::Engine, model::Profile, network::Modes};
use std::{
    path::PathBuf,
    sync::atomic::AtomicBool,
    thread,
    time::{Duration, Instant},
};
fn guard() -> PathBuf {
    assert_eq!(std::env::var("COMPUTERNAME").as_deref(), Ok("RAIN032LAB"));
    assert_eq!(std::env::var("RAIN_GUEST_TEST").as_deref(), Ok("5BC76"));
    assert!(std::env::current_exe().unwrap().starts_with(r"C:\RainTest"));
    PathBuf::from(r"C:\RainTest\test.json")
}
#[test]
#[ignore = "VM only: failed takeover, cancelled and rejected DNS, pending selections"]
fn guest_rejected() {
    use std::os::windows::fs::OpenOptionsExt;
    let ctx = egui::Context::default();
    let path = guard();
    let mut p = source();
    p.selected = Some(tag(1));
    p.system_proxy = true;
    p.tun = false;
    p.route = 0;
    p.choose_engine("VLESS", Engine::Xray);
    p.save(&path).unwrap();
    let lock = std::fs::OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .share_mode(0)
        .open(path.with_file_name("system-proxy.lock"))
        .unwrap();
    let mut app = RainApp::load(path.clone());
    let t = Instant::now();
    app.connect_ctx(&ctx);
    while app.launching.is_some() || app.core.is_some() || app.stopping.is_some() {
        pump(&mut app, &ctx, t);
        assert!(!app.network.as_ref().is_some_and(|net| net.healthy));
    }
    assert!(!crate::proxy::guest_active(p.http));
    assert!(
        app.logs
            .rows(3)
            .any(|l| l.display.contains("系统代理启动失败"))
    );
    assert!(Profile::read(&path).unwrap().system_proxy);
    drop(lock);
    println!("failed_takeover_no_false_ready=true preference_preserved=true");
    mode_after_failure(&mut app, &ctx);
    let old = app.core.as_ref().unwrap().child.id();
    let nic = crate::tun::adapter();
    let waiting = |app: &RainApp| crate::network::PendingEngine {
        node: app.p.nodes().find(|n| n.id == tag(0)).unwrap().clone(),
        route: 0,
        from: tag(1),
        mapping: None,
        expected: Engine::SingBox,
    };
    app.pending_engine = Some(waiting(&app));
    app.select_node(tag(1), &ctx);
    assert!(app.pending_engine.is_none());
    app.pending_engine = Some(waiting(&app));
    app.p.nodes.retain(|n| n.id != tag(0));
    app.check_scope();
    assert!(app.pending_engine.is_none());
    app.p
        .nodes
        .push(source().nodes.into_iter().find(|n| n.id == tag(0)).unwrap());
    app.resume_switch(Engine::SingBox, &ctx);
    assert!(app.switching.is_none());
    println!("reselect_cancelled=true stale_reintroduced_target_ignored=true");
    let t = Instant::now();
    let node = app.p.current().unwrap().clone();
    let mut candidate = crate::network::Prepared::check(
        node,
        app.p.session(),
        tag(1),
        None,
        &AtomicBool::new(false),
    )
    .unwrap();
    candidate.route = 999;
    app.switching = Some(app.network.as_ref().unwrap().stage_route(candidate));
    while app.switching.is_some() {
        pump(&mut app, &ctx, t);
    }
    assert!(app.logs.rows(3).any(|l| l.display.contains("无效出站模式")));
    assert_eq!(app.core.as_ref().unwrap().child.id(), old);
    assert_eq!(app.p.route, 0);
    app.select_route(2, &ctx);
    while !app.switching.as_ref().unwrap().staged {
        pump(&mut app, &ctx, t);
    }
    app.select_route(0, &ctx);
    while app.switching.is_some() {
        pump(&mut app, &ctx, t);
    }
    assert_eq!(app.core.as_ref().unwrap().child.id(), old);
    assert_eq!(crate::tun::adapter(), nic);
    assert!(app.finish_mapping());
    assert_eq!(Profile::read(&path).unwrap().route, 0);
    verified(&app);
    println!("rejected_dns_old_retained=true cancelled_stage_retained=true");
    eframe::App::on_exit(&mut app);
}
fn mode_after_failure(app: &mut RainApp, ctx: &egui::Context) {
    let t = Instant::now();
    app.p.tun = true;
    app.connect_ctx(ctx);
    wait(app, ctx, t, true, true);
    verified(app);
}
#[test]
#[ignore = "VM only: independent selections, explicit start, WinINet/TUN and reopen"]
fn guest_independent_modes() {
    let ctx = egui::Context::default();
    let path = guard();
    let mut p = source();
    p.selected = Some(tag(1));
    p.choose_engine("VLESS", Engine::Xray);
    for (system, previous) in [(true, true), (false, true), (true, false), (false, false)] {
        p.system_proxy = previous;
        p.tun = !previous;
        p.save(&path).unwrap();
        for reopen in [false, true] {
            let mut app = RainApp::load(path.clone());
            assert!(!crate::proxy::guest_active(p.http) && !crate::tun::present());
            if !reopen {
                assert_eq!(app.displayed_modes(), Modes::from(&p));
                for (key, should_change) in
                    [(true, previous != system), (false, previous != system)]
                {
                    if should_change {
                        app.toggle_mode(key);
                    }
                    assert!(app.launching.is_none() && app.core.is_none() && app.network.is_none());
                }
                app.save_due(&ctx);
                assert!(app.finish_mapping());
            }
            let expected = Modes {
                system,
                tun: !system,
            };
            assert_eq!(app.displayed_modes(), expected);
            assert!(!crate::proxy::guest_active(p.http) && !crate::tun::present());
            let t = Instant::now();
            app.connect_ctx(&ctx);
            assert!(app.launching.is_some());
            wait(&mut app, &ctx, t, system, !system);
            let first_ready = t.elapsed().as_millis();
            if system {
                system_request();
            } else {
                crate::probes::health(0, &AtomicBool::new(false)).unwrap();
            }
            let first_web = t.elapsed().as_millis();
            verified(&app);
            assert!(app.finish_mapping());
            assert_eq!(
                Modes::from(&Profile::read(&path).unwrap()),
                Modes {
                    system,
                    tun: !system
                }
            );
            let stopping = Instant::now();
            eframe::App::on_exit(&mut app);
            assert!(!crate::proxy::guest_active(p.http) && !crate::tun::present());
            assert!(!path.with_file_name("system-proxy.json").exists());
            println!(
                "explicit_connect system={system} previous_system={previous} reopen={reopen} ready_ms={first_ready} first_web_ms={first_web} stop_ms={} saved=true restored=true",
                stopping.elapsed().as_millis()
            );
        }
    }
}
#[test]
#[ignore = "VM only: measured warm requests via an alternate engine"]
fn guest_speed() {
    let mut p = source();
    let ctx = egui::Context::default();
    for pref in [Engine::SingBox, Engine::Xray] {
        p.choose_engine("VLESS", pref);
        p.tcp_only = false;
        let w = crate::runtime::Worker::start(
            crate::runtime::Job::Test(p.nodes.clone(), Box::new(p.session())),
            ctx.clone(),
        );
        let mut result = [0; 4];
        let start = Instant::now();
        for _ in 0..4 {
            let Ok(crate::runtime::Event::Ping(id, ms, false)) =
                w.receiver.recv_timeout(Duration::from_secs(35))
            else {
                panic!("missing latency result")
            };
            let pos = (0..4).find(|&i| id == tag(i)).unwrap();
            result[pos] = ms;
        }
        println!(
            "engine={} latency_ms={result:?} elapsed_ms={}",
            pref.file(),
            start.elapsed().as_millis()
        );
        assert!(result.into_iter().all(|ms| ms > 0));
    }
}
#[test]
#[ignore = "VM only: repeated changes of active modes and engines with real requests"]
fn guest_mixed() {
    let ctx = egui::Context::default();
    let mut app = start(true, false, 1, Engine::Xray, &ctx);
    let begin = Instant::now();
    let ports = app.display_ports();
    let mut count = 0;
    for turn in 0..6 {
        let (sys, tun) = [(true, true), (false, true), (true, false)][turn % 3];
        mode(&mut app, &ctx, sys, tun);
        let nic = crate::tun::adapter();
        for n in 0..4 {
            let t = Instant::now();
            let old = app.core.as_ref().unwrap().child.id();
            let curr = usize::from(app.p.selected == Some(tag(1)));
            let preferred = app.p.engine_for("VLESS");
            let (target, engine) = if n % 2 == 0 {
                (1 - curr, preferred)
            } else {
                (curr, Engine::ALL[(preferred.id() + 1) % Engine::ALL.len()])
            };
            if target != curr {
                app.switch_to(tag(target), &ctx);
            } else {
                app.select_live_engine("VLESS", engine, &ctx);
            }
            assert!(app.switching.is_some());
            while app.switching.is_some() {
                assert_eq!(app.core.as_ref().unwrap().child.id(), old);
                pump(&mut app, &ctx, t);
                assert_eq!(app.display_ports(), ports);
                assert_eq!(nic, crate::tun::adapter());
            }
            let ms = t.elapsed().as_millis();
            assert_eq!(app.p.selected, Some(tag(target)));
            assert_eq!(app.core.as_ref().unwrap().name, engine.file());
            assert!(app.finish_mapping());
            let disk = Profile::read(&guard()).unwrap();
            assert_eq!(disk.selected, Some(tag(target)));
            assert_eq!(disk.engine_for("VLESS"), engine);
            assert_eq!((disk.system_proxy, disk.tun), (sys, tun));
            verified(&app);
            count += 1;
            let network = app.network.as_ref().unwrap();
            let owner = network.owner_memory();
            let resident = crate::win32::private_memory().unwrap();
            if count > 1 {
                assert!(owner > 0.);
            }
            println!(
                "private_sample={count} runner_with_cores_mib={resident:.2} owner_with_tun_mib={owner:.2} total_mib={:.2}",
                resident + owner
            );
            let retiring = app
                .core
                .as_ref()
                .unwrap()
                .relay
                .as_ref()
                .unwrap()
                .retiring
                .len();
            println!(
                "commit={count} switch_ms={ms} retained={retiring} elapsed_ms={}",
                begin.elapsed().as_millis()
            );
            assert!(retiring <= 4);
        }
    }
    let t = Instant::now();
    while t.elapsed() < Duration::from_secs(4) {
        pump(&mut app, &ctx, t);
    }
    assert!(
        app.core
            .as_ref()
            .unwrap()
            .relay
            .as_ref()
            .unwrap()
            .retiring
            .is_empty()
    );
    assert!(app.logs.len() <= 20);
    eframe::App::on_exit(&mut app);
    assert!(!crate::tun::present());
    assert!(!guard().with_file_name("system-proxy.json").exists());
    println!(
        "mixed_ms={} successful={count} retained_after_settle=0",
        begin.elapsed().as_millis()
    );
}
#[test]
#[ignore = "VM only: change route under a live tunnel, cancel and save"]
fn guest_routes() {
    let ctx = egui::Context::default();
    let mut app = start(true, true, 1, Engine::Xray, &ctx);
    let nic = crate::tun::adapter();
    let ports = app.display_ports();
    for route in [1, 2, 0, 1, 0] {
        let prev = app.p.route;
        let started = Instant::now();
        let old = app.core.as_ref().unwrap().child.id();
        app.select_route(route, &ctx);
        assert!(app.switching.is_some());
        while app.switching.is_some() {
            assert_eq!(app.p.route, prev);
            pump(&mut app, &ctx, started);
            assert_eq!(nic, crate::tun::adapter());
            assert_eq!(ports, app.display_ports());
            assert!(crate::tun::routes_ready());
        }
        let applied = started.elapsed().as_millis();
        assert_ne!(old, app.core.as_ref().unwrap().child.id());
        assert_eq!(app.p.route, route);
        assert!(app.finish_mapping());
        assert_eq!(Profile::read(&guard()).unwrap().route, route);
        let stop = AtomicBool::new(false);
        assert!(crate::probes::health(app.core.as_ref().unwrap().probe, &stop).is_ok());
        if route != 2 {
            verified(&app);
        } else {
            let out = crate::runtime::system_curl()
                .args([
                    "--noproxy",
                    "*",
                    "--max-time",
                    "8",
                    "--max-filesize",
                    "8192",
                    "--write-out",
                    "%{response_code}",
                    "-o",
                    "NUL",
                    "--url",
                    "https://www.microsoft.com/",
                ])
                .output()
                .unwrap();
            let code = std::str::from_utf8(&out.stdout)
                .ok()
                .and_then(|v| v.parse::<u16>().ok())
                .unwrap_or_default();
            println!("direct_status={code}");
            assert!((200..400).contains(&code));
        }
        pump(&mut app, &ctx, started);
        assert!(!app.logs.rows(3).any(|l| l.display.contains("TUN DNS")));
        println!("route={route} applied_ms={applied} nic_fixed=true saved=true");
    }
    eframe::App::on_exit(&mut app);
    assert!(!crate::tun::present());
}
#[test]
#[ignore = "VM only: a failed write must never be reported as saved"]
fn guest_save_retry() {
    let ctx = egui::Context::default();
    let mut app = start(true, false, 1, Engine::Xray, &ctx);
    let t = Instant::now();
    app.path = guard().join("deliberately-invalid");
    app.select_live_engine("VLESS", Engine::SingBox, &ctx);
    while app.switching.is_some() {
        pump(&mut app, &ctx, t);
    }
    assert!(!app.finish_mapping());
    assert_eq!(
        Profile::read(&guard()).unwrap().engine_for("VLESS"),
        Engine::Xray
    );
    assert_eq!(app.core.as_ref().unwrap().name, "sing-box");
    assert_eq!(app.p.engine_for("VLESS"), Engine::SingBox);
    app.path = guard();
    let retry = Instant::now();
    while Profile::read(&guard()).unwrap().engine_for("VLESS") != Engine::SingBox {
        pump(&mut app, &ctx, retry);
    }
    assert!(app.finish_mapping());
    println!("failed_save_retry_ms={}", retry.elapsed().as_millis());
    verified(&app);
    eframe::App::on_exit(&mut app);
    assert_eq!(
        RainApp::load(guard()).p.engine_for("VLESS"),
        Engine::SingBox
    );
}
#[test]
#[ignore = "VM only: exit while a switch is being prepared"]
fn guest_abrupt_child() {
    guard();
    assert_eq!(idx("RAIN_ABRUPT", 0), 1);
    let ctx = egui::Context::default();
    let mut app = start(true, true, 1, Engine::Xray, &ctx);
    app.switch_to(tag(0), &ctx);
    let t = Instant::now();
    while t.elapsed() < Duration::from_millis(350) {
        pump(&mut app, &ctx, t);
    }
    assert!(app.switching.is_some());
    std::process::exit(59);
}
#[test]
#[ignore = "VM only: proxy journal after sudden exit"]
fn guest_crash() {
    let path = guard();
    let exe = std::env::current_exe().unwrap();
    let state = path.with_file_name("system-proxy.json");
    let status = std::process::Command::new(exe)
        .args([
            "guest_checks::guest_abrupt_child",
            "--ignored",
            "--exact",
            "--nocapture",
        ])
        .env("RAIN_ABRUPT", "1")
        .status()
        .unwrap();
    let t = Instant::now();
    while (crate::tun::present() || state.exists()) && t.elapsed() < Duration::from_secs(5) {
        thread::sleep(Duration::from_millis(25));
    }
    assert_eq!(status.code(), Some(59));
    assert!(!state.exists());
    assert!(!crate::proxy::guest_active(source().http));
    assert!(!crate::tun::present());
    assert_eq!(Profile::read(&path).unwrap().selected, Some(tag(1)));
    println!(
        "abrupt_exit_recovery_ms={} uncommitted_switch_discarded=true",
        t.elapsed().as_millis()
    );
}
#[test]
#[ignore = "VM only: reject bad and stale candidates; keep the user's protocol choice"]
fn guest_rollback() {
    let ctx = egui::Context::default();
    let tun = idx("RAIN_TUN", 0) == 1;
    let mut app = start(!tun, tun, 1, Engine::SingBox, &ctx);
    let old = app.core.as_ref().unwrap().child.id();
    let nic = crate::tun::adapter();
    let ports = app.display_ports();
    let mut bad = crate::parser::parse_share_links("socks5://127.0.0.1:1#offline", None, "offline");
    let id = bad[0].id.clone();
    app.p.nodes.append(&mut bad);
    for kind in 0..5 {
        let t = Instant::now();
        if kind == 4 {
            // A live TCP endpoint which cannot complete a remote handshake.
            let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
            let target = format!(
                "socks5://127.0.0.1:{}#reject",
                listener.local_addr().unwrap().port()
            );
            let n = crate::parser::parse_share_links(&target, None, "reject")
                .pop()
                .unwrap();
            let candidate = n.id.clone();
            app.p.nodes.push(n);
            listener.set_nonblocking(true).unwrap();
            app.switch_to(candidate, &ctx);
            assert!(app.switching.is_some());
            while app.switching.is_some() {
                while let Ok((socket, _)) = listener.accept() {
                    drop(socket);
                }
                pump(&mut app, &ctx, t);
                assert_eq!(app.core.as_ref().unwrap().child.id(), old);
                assert_eq!(ports, app.display_ports());
                assert_eq!(nic, crate::tun::adapter());
            }
            assert_eq!(app.p.selected, Some(tag(1)));
            verified(&app);
            println!(
                "case={kind} old_retained=true wait_including_verify_ms={}",
                t.elapsed().as_millis()
            );
            continue;
        }
        app.switch_to(if kind == 0 { id.clone() } else { tag(0) }, &ctx);
        assert!(app.switching.is_some());
        if kind == 1 {
            app.switch_to(tag(1), &ctx);
        }
        if kind == 2 {
            app.p.nodes.retain(|n| n.id != tag(0));
            app.check_scope();
        }
        if kind == 3 {
            app.p
                .nodes
                .iter_mut()
                .find(|n| n.id == tag(0))
                .unwrap()
                .src_id = Some("disabled".into());
            app.check_scope();
        }
        while app.switching.is_some() {
            pump(&mut app, &ctx, t);
            assert_eq!(app.core.as_ref().unwrap().child.id(), old);
            assert_eq!(ports, app.display_ports());
            assert_eq!(nic, crate::tun::adapter());
        }
        println!(
            "case={kind} old_retained=true wait_ms={}",
            t.elapsed().as_millis()
        );
        assert_eq!(app.p.selected, Some(tag(1)));
        verified(&app);
        if kind == 2 {
            app.p
                .nodes
                .push(source().nodes.into_iter().find(|n| n.id == tag(0)).unwrap());
        }
    }
    let t = Instant::now();
    app.switch_to(tag(2), &ctx);
    while app.switching.is_some() {
        pump(&mut app, &ctx, t);
    }
    println!(
        "compatible_actual={} preferred={} waited_ms={}",
        app.core.as_ref().unwrap().name,
        app.p.engine_for("VLESS").file(),
        t.elapsed().as_millis()
    );
    assert_eq!(app.p.selected, Some(tag(2)));
    verified(&app);
    assert_eq!(app.p.engine_for("VLESS"), Engine::SingBox);
    eframe::App::on_exit(&mut app);
    let saved = Profile::read(&guard()).unwrap();
    assert_eq!(saved.selected, Some(tag(2)));
    assert_eq!(saved.engine_for("VLESS"), Engine::SingBox);
    let mut reopened = RainApp::load(guard());
    let t = Instant::now();
    reopened.connect_ctx(&ctx);
    wait(&mut reopened, &ctx, t, !tun, tun);
    verified(&reopened);
    println!(
        "reopened_actual={} preferred={}",
        reopened.core.as_ref().unwrap().name,
        reopened.p.engine_for("VLESS").file()
    );
    assert_eq!(reopened.p.selected, Some(tag(2)));
    assert_eq!(reopened.p.engine_for("VLESS"), Engine::SingBox);
    eframe::App::on_exit(&mut reopened);
}
fn tag(i: usize) -> String {
    format!("lab-{i}")
}
fn source() -> Profile {
    let path = guard().with_file_name("base.json");
    let p = Profile::read(&path).unwrap();
    assert!(!p.nodes.is_empty());
    p
}
#[test]
#[ignore = "VM only: measure candidate compatibility without taking network ownership"]
fn guest_nodes() {
    let p = source();
    let stop = AtomicBool::new(false);
    for (idx, n) in p.nodes().enumerate() {
        for e in Engine::ALL {
            let t = Instant::now();
            let mut ps = p.session();
            ps.choose_engine(&n.proto, e);
            let r = crate::core::prepare(&ps, n, &stop);
            let elapsed = t.elapsed().as_millis();
            match r {
                Ok(c) => {
                    let ok = crate::probes::health(c.probe, &stop).is_ok();
                    println!(
                        "node={idx} engine={} actual={} launch_ms={elapsed} ready_ms={} ok={ok}",
                        e.file(),
                        c.name,
                        t.elapsed().as_millis()
                    );
                }
                Err(_) => println!("node={idx} engine={} launch_failure", e.file()),
            }
        }
    }
}
fn pump(app: &mut RainApp, ctx: &egui::Context, t: Instant) {
    app.tick += 0.01;
    app.poll(ctx);
    app.save_due(ctx);
    assert!(
        t.elapsed() < Duration::from_secs(52),
        "guest operation timed out"
    );
    thread::sleep(Duration::from_millis(10));
}
fn wait(app: &mut RainApp, ctx: &egui::Context, t: Instant, system: bool, tun: bool) {
    let (mut listener, mut nic, mut routes) = (None, None, None);
    loop {
        pump(app, ctx, t);
        if app.core.is_some() && listener.is_none() {
            listener = Some(t.elapsed().as_millis());
        }
        if tun && nic.is_none() && crate::tun::assigned() {
            nic = Some(t.elapsed().as_millis());
        }
        if tun && routes.is_none() && crate::tun::routes_ready() {
            routes = Some(t.elapsed().as_millis());
        }
        if app
            .network
            .as_ref()
            .is_some_and(|n| n.healthy && !n.pending)
        {
            break;
        }
        if app.core.is_none() && app.launching.is_none() {
            println!(
                "failed_start listener_ms={listener:?} adapter_ms={nic:?} routes_ms={routes:?} elapsed_ms={}",
                t.elapsed().as_millis()
            );
            for entry in app.logs.rows(3) {
                if entry.display.starts_with("TUN ")
                    || entry.display.starts_with("系统代理启动失败")
                {
                    println!("network_failure={}", entry.display);
                }
            }
            panic!("guest launch/health failure");
        }
    }
    let net = app.network.as_ref().unwrap();
    if net.active != (Modes { system, tun }) {
        println!("mode_apply_failed={}", app.toast.0);
    }
    println!(
        "mode system={system} tun={tun} listener_ms={listener:?} adapter_ms={nic:?} routes_ms={routes:?} ready_ms={} actual_system={} actual_tun={}",
        t.elapsed().as_millis(),
        net.active.system,
        net.active.tun
    );
    assert!(
        net.active == Modes { system, tun },
        "network mode not applied"
    );
    assert_eq!(crate::tun::present(), tun);
    assert_eq!(
        app.path.with_file_name("system-proxy.json").exists(),
        system
    );
    if tun {
        assert!(crate::tun::routes_ready());
    }
}
fn mode(app: &mut RainApp, ctx: &egui::Context, system: bool, tun: bool) {
    let t = Instant::now();
    let pid = app.core.as_ref().unwrap().child.id();
    let ports = app.display_ports();
    // Enable the requested ingress before releasing the old one.
    let mut changes = [(true, system), (false, tun)];
    changes.sort_by_key(|&(_, enabled)| !enabled);
    for (key, enabled) in changes {
        let mut next = app.displayed_modes();
        let value = if key { &mut next.system } else { &mut next.tun };
        if *value == enabled {
            continue;
        }
        *value = enabled;
        app.toggle_mode(key);
        assert!(app.network.as_ref().unwrap().pending);
        wait(app, ctx, t, next.system, next.tun);
        assert_eq!(app.core.as_ref().unwrap().child.id(), pid);
        assert_eq!(app.display_ports(), ports);
    }
    assert!(Modes::from(&app.p) == Modes { system, tun });
}
fn verified(app: &RainApp) {
    let n = app.network.as_ref().unwrap();
    let c = app.core.as_ref().unwrap();
    let stop = AtomicBool::new(false);
    assert!(
        crate::probes::health(c.http, &stop).is_ok(),
        "fixed ingress failed"
    );
    if n.active.tun {
        assert!(
            crate::tun::routes_ready() && crate::probes::health(0, &stop).is_ok(),
            "TUN traffic failed"
        );
    }
    if n.active.system {
        assert!(crate::proxy::guest_active(c.http), "Windows proxy changed");
    }
}
// A real WinINet client. No --proxy, environment or manually forced URL
// routing: the guest must consume its current Windows LAN settings.
fn system_request() {
    system_request_after(|| {});
}
fn system_request_after(before_request: impl FnOnce()) {
    use std::ptr::{null, null_mut};
    use windows_sys::Win32::Networking::WinInet::*;
    guard();
    let wide = |s: &str| s.encode_utf16().chain([0]).collect::<Vec<_>>();
    unsafe {
        let session = InternetOpenW(
            wide("Rain acceptance").as_ptr(),
            INTERNET_OPEN_TYPE_PRECONFIG,
            null(),
            null(),
            0,
        );
        assert!(!session.is_null());
        for option in [
            INTERNET_OPTION_CONNECT_TIMEOUT,
            INTERNET_OPTION_SEND_TIMEOUT,
            INTERNET_OPTION_RECEIVE_TIMEOUT,
        ] {
            let timeout = 8500u32;
            assert_ne!(
                InternetSetOptionW(session, option, (&timeout as *const u32).cast(), 4),
                0
            );
        }
        before_request();
        let request = InternetOpenUrlW(
            session,
            wide("https://www.google.com/generate_204").as_ptr(),
            null(),
            0,
            INTERNET_FLAG_NO_UI
                | INTERNET_FLAG_RELOAD
                | INTERNET_FLAG_NO_CACHE_WRITE
                | INTERNET_FLAG_NO_COOKIES
                | INTERNET_FLAG_NO_AUTO_REDIRECT,
            0,
        );
        let mut status = 0u32;
        if !request.is_null() {
            let mut len = 4u32;
            HttpQueryInfoW(
                request,
                HTTP_QUERY_STATUS_CODE | HTTP_QUERY_FLAG_NUMBER,
                (&mut status as *mut u32).cast(),
                &mut len,
                null_mut(),
            );
            InternetCloseHandle(request);
        }
        InternetCloseHandle(session);
        println!("wininet_auto_status={status}");
        assert_eq!(status, 204);
    }
}
#[test]
#[ignore = "VM only: pre-opened client, external release and saved mode"]
fn guest_preopened() {
    let path = guard();
    let ctx = egui::Context::default();
    let mut p = source();
    p.selected = Some(tag(1));
    p.repair_proxy = false;
    p.system_proxy = true;
    p.tun = false;
    p.save(&path).unwrap();
    let mut app = RainApp::load(path.clone());
    system_request_after(|| {
        let t = Instant::now();
        app.connect_ctx(&ctx);
        wait(&mut app, &ctx, t, true, false);
    });
    println!("preopened_wininet_ok=true");
    let t = Instant::now();
    crate::proxy::guest_external_restore(&path.with_file_name("system-proxy.json"));
    while app.network.as_ref().unwrap().active.system {
        pump(&mut app, &ctx, t);
    }
    assert!(!crate::proxy::guest_active(p.http));
    eframe::App::on_exit(&mut app);
    let mut reopened = RainApp::load(path.clone());
    assert!(
        reopened.p.system_proxy,
        "external release overwrote saved mode"
    );
    let t = Instant::now();
    reopened.connect_ctx(&ctx);
    wait(&mut reopened, &ctx, t, true, false);
    system_request();
    eframe::App::on_exit(&mut reopened);
    assert!(!crate::proxy::guest_active(p.http));
    println!("external_release_reflected=true saved_mode_unchanged=true reconnect=true");
}
#[test]
#[ignore = "VM only: failed live toggle must not disturb a working TUN"]
fn guest_live_rejected() {
    use std::os::windows::fs::OpenOptionsExt;
    let path = guard();
    let ctx = egui::Context::default();
    let mut app = start(false, true, 1, Engine::Xray, &ctx);
    let pid = app.core.as_ref().unwrap().child.id();
    let nic = crate::tun::adapter();
    let lock = std::fs::OpenOptions::new()
        .create(true)
        .truncate(false)
        .read(true)
        .write(true)
        .share_mode(0)
        .open(path.with_file_name("system-proxy.lock"))
        .unwrap();
    let t = Instant::now();
    app.toggle_mode(true);
    assert!(app.network.as_ref().unwrap().pending);
    wait(&mut app, &ctx, t, false, true);
    assert!(
        app.logs
            .rows(3)
            .any(|l| l.display.contains("系统代理启动失败"))
    );
    assert_eq!(pid, app.core.as_ref().unwrap().child.id());
    assert_eq!(nic, crate::tun::adapter());
    verified(&app);
    drop(lock);
    eframe::App::on_exit(&mut app);
    let mut reopened = RainApp::load(path);
    let t = Instant::now();
    reopened.connect_ctx(&ctx);
    wait(&mut reopened, &ctx, t, false, true);
    verified(&reopened);
    eframe::App::on_exit(&mut reopened);
    println!("failed_toggle_preserves_tun=true restarted_tun=true");
}
fn commit(app: &mut RainApp, ctx: &egui::Context, t: Instant, idx: usize, e: Engine) {
    let nic = crate::tun::adapter();
    let before = app.core.as_ref().unwrap().child.id();
    let ports = app.display_ports();
    while app.switching.is_some() {
        pump(app, ctx, t);
        if app.switching.is_some() {
            assert_eq!(app.core.as_ref().unwrap().child.id(), before);
        }
        assert_eq!(app.display_ports(), ports);
        assert_eq!(nic, crate::tun::adapter());
    }
    let c = app.core.as_ref().unwrap();
    println!(
        "target={idx} engine={} prepared_and_switched_ms={} pid_changed={} stable_adapter=true",
        c.name,
        t.elapsed().as_millis(),
        before != c.child.id()
    );
    assert_eq!(c.node, tag(idx));
    assert_eq!(c.name, e.file());
    assert_eq!(app.p.selected, Some(tag(idx)));
    assert!(app.finish_mapping());
    let saved = Profile::read(&app.path).unwrap();
    assert_eq!(saved.selected, Some(tag(idx)));
    assert_eq!(saved.engine_for(&saved.current().unwrap().proto), e);
    verified(app);
}
fn start(system: bool, tun: bool, idx: usize, e: Engine, ctx: &egui::Context) -> RainApp {
    let path = guard();
    let mut p = source();
    p.selected = Some(tag(idx));
    p.system_proxy = system;
    p.tun = tun;
    assert!(p.choose_engine("VLESS", e));
    p.save(&path).unwrap();
    let mut app = RainApp::load(path);
    let t = Instant::now();
    app.connect_ctx(ctx);
    wait(&mut app, ctx, t, system, tun);
    app
}
fn idx(key: &str, d: usize) -> usize {
    std::env::var(key)
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(d)
}
#[test]
#[ignore = "VM only: live traffic and system/TUN handoff, cleanup and persistence"]
fn guest_round() {
    let ctx = egui::Context::default();
    let (a, b) = (idx("RAIN_A", 0), idx("RAIN_B", 1));
    let (system, tun) = (idx("RAIN_SYSTEM", 1) == 1, idx("RAIN_TUN", 0) == 1);
    let mut app = start(system, tun, a, Engine::Xray, &ctx);
    verified(&app);
    if system {
        system_request();
    }
    if idx("RAIN_SMOKE", 0) == 0 {
        let t = Instant::now();
        app.switch_to(tag(b), &ctx);
        commit(&mut app, &ctx, t, b, Engine::Xray);
        for e in [Engine::SingBox, Engine::Xray] {
            let t = Instant::now();
            app.select_live_engine("VLESS", e, &ctx);
            commit(&mut app, &ctx, t, b, e);
            if system {
                system_request();
            }
        }
        let t = Instant::now();
        for _ in 0..8 {
            app.switch_to(tag(a), &ctx);
            app.switch_to(tag(b), &ctx);
        }
        app.switch_to(tag(a), &ctx);
        commit(&mut app, &ctx, t, a, Engine::Xray);
        mode(&mut app, &ctx, true, true);
        verified(&app);
        mode(&mut app, &ctx, false, true);
        verified(&app);
        mode(&mut app, &ctx, false, false);
        verified(&app);
        mode(&mut app, &ctx, system, tun);
        verified(&app);
    }
    let t = Instant::now();
    eframe::App::on_exit(&mut app);
    println!("exit_ms={}", t.elapsed().as_millis());
    assert!(!crate::tun::present());
    assert!(!app.path.with_file_name("system-proxy.json").exists());
    let reopened = RainApp::load(app.path.clone());
    assert_eq!(reopened.p.selected, Some(tag(a)));
    assert!(Modes::from(&reopened.p) == Modes { system, tun });
    assert!(reopened.p.daily.iter().map(|(_, v)| v).sum::<u64>() > 0);
}

fn sustained(app: &mut RainApp, ctx: &egui::Context, other: usize, tun: bool) {
    use std::{
        io::{BufRead, BufReader},
        process::Stdio,
    };
    let mut cmd = crate::runtime::system_curl();
    if tun {
        cmd.args(["--noproxy", "*"]);
    } else {
        cmd.args([
            "--noproxy",
            "",
            "--proxy",
            &format!("http://127.0.0.1:{}", app.p.http),
        ]);
    }
    cmd.args([
        "--http1.1",
        "--connect-timeout",
        "7",
        "--max-time",
        "9",
        "--no-buffer",
        "--fail-early",
        "--silent",
        "--write-out",
        "%{stderr}%{response_code} %{num_connects} %{time_total} %{http_connect} %{exitcode}\n",
    ]);
    for _ in 0..24 {
        cmd.args([
            "--output",
            "NUL",
            "--url",
            "https://www.google.com/generate_204",
        ]);
    }
    let mut stream = cmd
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .unwrap();
    crate::win32::track_child(&mut stream).unwrap();
    let reader = BufReader::new(stream.stderr.take().unwrap());
    let (send, recv) = std::sync::mpsc::channel();
    let running = thread::spawn(move || {
        for line in reader.lines().map_while(Result::ok) {
            if send.send(line).is_err() {
                break;
            }
        }
    });
    let t = Instant::now();
    let mut complete = 0;
    let mut max_gap = Duration::ZERO;
    let mut last = Instant::now();
    let mut at_commit = None;
    let nic = crate::tun::adapter();
    let ports = app.display_ports();
    let old_pid = app.core.as_ref().unwrap().child.id();
    while t.elapsed() < Duration::from_secs(45) {
        pump(app, ctx, t);
        assert_eq!(ports, app.display_ports());
        assert_eq!(nic, crate::tun::adapter());
        if app.core.as_ref().unwrap().child.id() != old_pid && at_commit.is_none() {
            at_commit = Some(complete);
        }
        match recv.try_recv() {
            Ok(line) => {
                let fields = line.split_ascii_whitespace().collect::<Vec<_>>();
                if fields.len() < 3
                    || fields[0] != "204"
                    || fields[1] != if complete == 0 { "1" } else { "0" }
                {
                    let _ = stream.kill();
                    let _ = stream.wait();
                    panic!("stream HTTP continuity failed after {complete}: {line}");
                }
                if complete > 0 {
                    max_gap = max_gap.max(last.elapsed());
                }
                complete += 1;
                last = Instant::now();
                if complete == 2 {
                    if app.p.selected == Some(tag(other)) {
                        app.select_live_engine("VLESS", Engine::SingBox, ctx);
                    } else {
                        app.switch_to(tag(other), ctx);
                    }
                }
            }
            Err(std::sync::mpsc::TryRecvError::Empty) => (),
            _ => break,
        }
    }
    if complete != 24 {
        let _ = stream.kill();
    }
    let status = stream.wait().unwrap();
    running.join().unwrap();
    println!(
        "persistent_204={complete} at_commit={at_commit:?} max_response_gap_ms={} exit={status}",
        max_gap.as_millis()
    );
    assert!(status.success() && complete == 24 && matches!(at_commit, Some(2..=23)));
    assert_eq!(app.p.selected, Some(tag(other)));
    verified(app);
}

#[test]
#[ignore = "VM only: new connections change paths while persistent HTTPS remains open"]
fn guest_stream() {
    let ctx = egui::Context::default();
    let tun = idx("RAIN_TUN", 0) == 1;
    let mut app = start(!tun, tun, 1, Engine::Xray, &ctx);
    sustained(&mut app, &ctx, 0, tun);
    sustained(&mut app, &ctx, 0, tun);
    assert_eq!(app.core.as_ref().unwrap().name, Engine::SingBox.file());
    eframe::App::on_exit(&mut app);
}

#[test]
#[ignore = "VM only: ready and switch trigger automatic service checks while resolving exit"]
fn guest_services_on_ready() {
    let ctx = egui::Context::default();
    let mut app = start(true, false, 1, Engine::Xray, &ctx);
    assert_eq!(app.exit_job.as_ref().map(|w| w.kind), Some("exit"));
    assert_eq!(
        app.service_job.as_ref().unwrap().total,
        crate::model::SITES.len()
    );
    let click = |app: &mut RainApp| {
        let mut clicked = false;
        let _ = ctx.run(Default::default(), |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| {
                if !clicked {
                    app.services(ui);
                    clicked = true;
                }
            });
        });
    };
    let start = Instant::now();
    while app.sites.contains(&0) && start.elapsed() < Duration::from_secs(25) {
        pump(&mut app, &ctx, start);
    }
    let complete = app.sites.iter().filter(|&&v| v != 0).count();
    let ok = app.sites.iter().filter(|&&v| v > 0).count();
    println!(
        "services_auto complete={complete} reachable={ok} exit_present={} elapsed_ms={}",
        app.exit.is_some(),
        start.elapsed().as_millis()
    );
    assert_eq!(complete, 12);
    app.show_services(&ctx);
    assert!(app.service_job.is_none());
    assert!(!app.sites.contains(&0));
    app.dialog = None;
    assert!(ok > 0);
    assert!(app.service_job.is_none());
    click(&mut app);
    let stopped = app.service_job.as_ref().unwrap().cancel.clone();
    click(&mut app);
    assert!(stopped.load(std::sync::atomic::Ordering::Acquire));
    assert!(app.service_job.is_none());
    click(&mut app);
    let changed = app.service_job.as_ref().unwrap().cancel.clone();
    app.reset_services();
    assert!(changed.load(std::sync::atomic::Ordering::Acquire));
    let t = Instant::now();
    while t.elapsed() < Duration::from_millis(200) {
        pump(&mut app, &ctx, t);
    }
    assert_eq!(app.sites, [0; 12]);
    click(&mut app);
    let switching = app.service_job.as_ref().unwrap().cancel.clone();
    let t = Instant::now();
    app.switch_to(tag(0), &ctx);
    commit(&mut app, &ctx, t, 0, Engine::Xray);
    assert!(switching.load(std::sync::atomic::Ordering::Acquire));
    assert!(app.service_job.is_some());
    let disconnected = app.service_job.as_ref().unwrap().cancel.clone();
    assert!(!std::sync::Arc::ptr_eq(&switching, &disconnected));
    app.disconnect();
    assert!(disconnected.load(std::sync::atomic::Ordering::Acquire));
    assert!(app.service_job.is_none());
    assert_eq!(app.sites, [0; 12]);
    eframe::App::on_exit(&mut app);
    println!("stop=true path_reset=true node_reset=true disconnected=true stale_results=0");
}
#[test]
#[ignore = "VM only: compare actual Rain probes with curl 8.8 header failures"]
fn guest_header_compat() {
    let ctx = egui::Context::default();
    let stop = AtomicBool::new(false);
    let mut app = start(true, false, 1, Engine::Xray, &ctx);
    let port = app.core.as_ref().unwrap().probe;
    let url = "https://cp.cloudflare.com/generate_204";
    let mut good = 0;
    for i in 0..4 {
        let cf = crate::probes::service(url, port, &stop);
        let apple = crate::probes::service(crate::model::SITES[5].1, port, &stop);
        println!("test_round={i} cloudflare={cf} apple={apple}");
        good += usize::from(cf > 0) + usize::from(apple > 0);
    }
    let (ip, country) = crate::probes::exit_probe(port, &stop).unwrap();
    println!(
        "exit_ip_present={} country_present={}",
        !ip.is_empty(),
        country != "—"
    );
    eframe::App::on_exit(&mut app);
    assert!(!crate::proxy::guest_active(app.p.http));
    assert!(crate::probes::service(url, port, &stop) < 0);
    println!("closed_listener_rejected=true valid_responses={good}/8");
    assert_eq!(good, 8);
}
#[test]
#[ignore = "VM only: repeated requests over a fixed node, without switching"]
fn guest_fixed_path() {
    let ctx = egui::Context::default();
    for tun in [false, true] {
        let mut app = start(!tun, tun, 1, Engine::Xray, &ctx);
        let pid = app.core.as_ref().unwrap().child.id();
        let mut count = 0;
        for round in 0..4 {
            for site in ["www.google.com", "www.gstatic.com", "cp.cloudflare.com"] {
                let mut cmd = crate::runtime::system_curl();
                if tun {
                    cmd.args(["--noproxy", "*"]);
                } else {
                    cmd.args([
                        "--noproxy",
                        "",
                        "--proxy",
                        &format!("http://127.0.0.1:{}", app.p.http),
                    ]);
                }
                let out = cmd.args([
                    "--http1.1", "--connect-timeout", "7", "--max-time", "9", "--output", "NUL",
                    "--write-out", concat!("%{http_code} dns=%{time_namelookup} tcp=%{time_connect}",
                        " tls=%{time_appconnect} total=%{time_total} tunnel=%{http_connect} err=%{exitcode}"),
                    "--url", &format!("https://{site}/generate_204"),
                ]).output().unwrap();
                let answer = String::from_utf8_lossy(&out.stdout);
                count += usize::from(out.status.success() && answer.starts_with("204 "));
                println!("fixed tun={tun} round={round} site={site} {answer}");
                app.poll(&ctx);
                assert_eq!(app.core.as_ref().unwrap().child.id(), pid);
                assert_eq!(crate::tun::routes_ready(), tun);
            }
        }
        println!("fixed_success tun={tun} count={count}/12");
        eframe::App::on_exit(&mut app);
        assert!(!crate::tun::present());
        assert!(!crate::proxy::guest_active(app.p.http));
    }
}
#[test]
#[ignore = "VM only: check both HTTPS targets independently"]
fn guest_endpoints() {
    let ctx = egui::Context::default();
    let mut app = start(true, false, 1, Engine::Xray, &ctx);
    for target in ["cp.cloudflare.com", "www.google.com", "www.gstatic.com"] {
        let url = format!("https://{target}/generate_204");
        let out = crate::runtime::system_curl()
            .args([
                "--http1.1",
                "--noproxy",
                "",
                "--proxy",
                &format!("http://127.0.0.1:{}", app.p.http),
                "--max-time",
                "7",
                "--fail-early",
                "--write-out",
                "%{response_code} %{num_connects} %{time_total} %{http_connect} %{exitcode}\n",
                "-o",
                "NUL",
                "--url",
                &url,
                "-o",
                "NUL",
                "--url",
                &url,
            ])
            .output()
            .unwrap();
        println!(
            "{target} {} {}",
            out.status,
            String::from_utf8_lossy(&out.stdout)
        );
    }
    eframe::App::on_exit(&mut app);
}
