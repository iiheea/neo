//! Local settings, listener and job-lifetime checks. No Windows takeover.
use super::*;
use std::{
    fs,
    sync::{Arc, atomic::Ordering, mpsc},
};

fn fixture(label: &str) -> RainApp {
    let path = std::env::temp_dir().join(format!("rain-auto-{label}-{}.json", std::process::id()));
    assert!(!path.exists());
    let mut app = RainApp::load(path);
    app.page = 4;
    app
}

fn pair() -> LocalPorts {
    let (http, socks) = crate::ingress::bind(0, 0, &Default::default()).unwrap();
    LocalPorts {
        socks: socks.port,
        http: http.port,
    }
}

fn edit(app: &mut RainApp, ports: LocalPorts) {
    app.socks = ports.socks.to_string();
    app.http = ports.http.to_string();
    app.save_ports();
}

fn finish_random(app: &mut RainApp) -> LocalPorts {
    let started = Instant::now();
    while app.choosing_ports() {
        app.poll_port_search();
        assert!(started.elapsed() < Duration::from_secs(5));
        std::thread::sleep(Duration::from_millis(3));
    }
    assert!(app.toast.0.contains("请点击保存端口"), "{}", app.toast.0);
    LocalPorts::parse(&app.socks, &app.http).unwrap()
}

#[test]
fn random_pair_is_checked_and_only_becomes_persistent_when_saved() {
    let ctx = Context::default();
    let mut app = fixture("random");
    app.flush();
    let initial = fs::read(&app.path).unwrap();
    let saved = app.display_ports();
    let mut previous = saved;
    for _ in 0..4 {
        app.randomize_ports(&ctx);
        assert!(app.choosing_ports());
        let ports = finish_random(&mut app);
        for port in [ports.socks, ports.http] {
            assert!(port >= 49152 && ![previous.0, previous.1, saved.0, saved.1].contains(&port));
        }
        crate::ingress::check_settings(ports, None).unwrap();
        assert_eq!(saved, app.display_ports());
        assert!(!app.saving_ports() && !app.dirty);
        assert_eq!(fs::read(&app.path).unwrap(), initial);
        previous = (ports.socks, ports.http);
    }
    app.save_ports();
    assert!(app.finish_mapping());
    assert_eq!(RainApp::load(app.path.clone()).display_ports(), previous);
    fs::remove_file(app.path).unwrap();
}

#[test]
fn stale_random_results_cannot_override_an_edit_reset_or_cancel() {
    let ctx = Context::default();
    let mut app = fixture("cancel-random");
    let defaults = LocalPorts::DEFAULT;
    for action in 0..5 {
        app.page = 4;
        app.readonly = false;
        app.socks = "49000".into();
        app.http = "49001".into();
        app.randomize_ports(&ctx);
        let cancelled = app.port_search.as_ref().unwrap().cancel.clone();
        // A completed but unconsumed result must be discarded too.
        match action {
            0 => app.http.clear(),
            1 => app.randomize_ports(&ctx),
            2 => app.go(0),
            3 => app.readonly = true,
            _ => app.reset_ports(),
        }
        app.poll_port_search();
        assert!(cancelled.load(Ordering::Acquire) && !app.choosing_ports());
        if action == 4 {
            assert_eq!(LocalPorts::parse(&app.socks, &app.http), Ok(defaults));
            assert!(app.finish_mapping());
            // An independently running instance may already own the defaults.
            if app.path.exists() {
                let p = Profile::read(&app.path).unwrap();
                assert_eq!((p.socks, p.http), (defaults.socks, defaults.http));
                fs::remove_file(&app.path).unwrap();
            } else {
                assert!(app.toast.0.contains("未保存"));
            }
        } else {
            assert_eq!(app.socks, "49000");
            assert_eq!(app.http, if action == 0 { "" } else { "49001" });
            assert!(!app.path.exists());
        }
    }
    app.readonly = true;
    app.randomize_ports(&ctx);
    assert!(app.toast.0.contains("只读") && !app.choosing_ports());
}

#[test]
fn port_controls_accept_real_clicks_and_delete_without_painting_a_fake_default() {
    let ctx = Context::default();
    crate::load_windows_fonts(&ctx);
    let mut app = fixture("controls");
    app.animations = false;
    let glass = Glass::new(&app.p.optics);
    let frame = |app: &mut RainApp, width: f32, events: Vec<egui::Event>| {
        app.tick += 1. / 60.;
        let input = RawInput {
            screen_rect: Some(Rect::from_min_size(Pos2::ZERO, vec2(width, 620.))),
            time: Some(app.tick),
            events,
            ..Default::default()
        };
        ctx.run(input, |ctx| {
            CentralPanel::default().show(ctx, |ui| {
                let area = crate::layout::WindowLayout::new(ctx.screen_rect());
                ui.set_width(area.content.width() - 12.);
                app.settings(ui, &glass);
            });
        })
    };
    let bounds = |id: &str| {
        ctx.data(|d| d.get_temp::<Rect>(Id::new(("test-hit", id))))
            .unwrap()
    };
    let click = |app: &mut RainApp, id: &str| {
        let pos = bounds(id).center();
        for pressed in [true, false] {
            let _ = frame(
                app,
                640.,
                vec![
                    egui::Event::PointerMoved(pos),
                    egui::Event::PointerButton {
                        pos,
                        button: PointerButton::Primary,
                        pressed,
                        modifiers: Default::default(),
                    },
                ],
            );
        }
    };
    for width in [1120., 640.] {
        for _ in 0..3 {
            let _ = frame(&mut app, width, vec![]);
        }
        let output = frame(&mut app, width, vec![]);
        for label in ["SOCKS5", "HTTP", "随机端口", "恢复默认", "保存端口"] {
            assert!(output.shapes.iter().any(|s|
                matches!(&s.shape, Shape::Text(t) if t.galley.job.text==label && !t.galley.elided)
            ), "{width} missing or clipped {label}");
        }
        let buttons = ["random-ports", "reset-ports", "save-ports"].map(bounds);
        assert!(buttons.windows(2).all(|b| b[0].right() < b[1].left()));
        assert!(
            buttons
                .iter()
                .all(|r| r.width() >= 82. && r.right() < width && r.bottom() < 620.)
        );
        assert_eq!(
            buttons[0].top() > bounds("http-port").bottom(),
            width == 640.
        );
        assert!(
            buttons
                .iter()
                .all(|r| !r.intersects(bounds("http-port")) && !r.intersects(bounds("socks-port")))
        );
    }
    let key = |key, modifiers| egui::Event::Key {
        key,
        physical_key: None,
        pressed: true,
        repeat: false,
        modifiers,
    };
    for (field, digits) in [("http-port", "10809"), ("socks-port", "10808")] {
        click(&mut app, field);
        let _ = frame(
            &mut app,
            640.,
            vec![
                key(Key::A, Modifiers::COMMAND),
                key(Key::Backspace, Modifiers::NONE),
            ],
        );
        let output = frame(&mut app, 640., vec![]);
        assert!(if field == "http-port" {
            app.http.is_empty()
        } else {
            app.socks.is_empty()
        });
        assert!(
            !output
                .shapes
                .iter()
                .any(|s| matches!(&s.shape, Shape::Text(t) if
            t.galley.job.text == digits && s.clip_rect.intersects(bounds(field))))
        );
    }
    click(&mut app, "save-ports");
    assert!(!app.saving_ports() && app.toast.0.contains("请填写"));
    click(&mut app, "random-ports");
    let ports = finish_random(&mut app);
    assert!(!app.path.exists());
    click(&mut app, "save-ports");
    assert!(app.finish_mapping());
    assert_eq!(app.display_ports(), (ports.socks, ports.http));
    fs::remove_file(app.path).unwrap();
}

#[test]
fn empty_invalid_and_duplicate_ports_never_reach_a_write() {
    let mut app = fixture("invalid");
    let before = app.display_ports();
    for (socks, http, message) in [
        ("10808", "", "HTTP"),
        (" ", "10809", "SOCKS5"),
        ("10000", "10000", "不能相同"),
        ("65536", "10809", "65535"),
        ("12345", "1023", "1024"),
        ("+10808", "10809", "整数"),
        ("10808", "3e4", "整数"),
        ("零", "10455", "整数"),
    ] {
        app.socks = socks.into();
        app.http = http.into();
        app.save_ports();
        assert_eq!((app.socks.as_str(), app.http.as_str()), (socks, http));
        assert_eq!(app.display_ports(), before);
        assert!(app.toast.0.contains(message));
        assert!(!app.saving_ports() && !app.path.exists());
    }
    assert_eq!(
        LocalPorts::parse(" 01024 ", "65535\n").unwrap(),
        LocalPorts {
            socks: 1024,
            http: 65535
        }
    );
    app.readonly = true;
    app.reset_ports();
    assert_eq!(app.http, "10455");
    assert!(app.toast.0.contains("只读") && !app.saving_ports());
}

#[test]
fn port_saves_are_serial_preserve_edits_and_survive_relaunch() {
    let mut app = fixture("write");
    app.p.route = 1;
    app.p.nodes = parser::parse_share_links("socks5://127.0.0.1:32767#sample", None, "");
    app.p.normalize();
    app.flush();
    let before = app.display_ports();
    let first = pair();
    let latest = pair();
    edit(&mut app, first);
    assert!(app.saving_ports());
    assert_eq!(app.display_ports(), before);
    edit(&mut app, latest);
    app.http.clear(); // unfinished edit while two completed submissions are in flight
    assert!(app.finish_mapping());
    assert!(app.http.is_empty());
    assert!(!app.saving_ports());
    assert_eq!(app.display_ports(), (latest.socks, latest.http));
    assert!(app.toast.0.is_empty(), "stale confirmation");
    let mut reopened = RainApp::load(app.path.clone());
    assert_eq!(reopened.p.selected, app.p.selected);
    assert_eq!(reopened.p.route, 1);
    assert_eq!(reopened.display_ports(), app.display_ports());
    assert_eq!(reopened.http, latest.http.to_string());
    // A pending engine write and a port edit must share a single ordered writer.
    reopened.select_engine("HTTP", crate::engine::Engine::Xray);
    edit(&mut reopened, first);
    eframe::App::on_exit(&mut reopened);
    let saved = Profile::read(&app.path).unwrap();
    assert_eq!(saved.engine_for("HTTP"), crate::engine::Engine::Xray);
    assert_eq!((saved.socks, saved.http), (first.socks, first.http));
    fs::remove_file(app.path).unwrap();
}

#[test]
fn a_pending_port_check_cannot_start_a_cancelled_or_rejected_connection() {
    let ctx = Context::default();
    let mut app = fixture("deferred");
    app.p.nodes = parser::parse_share_links("socks5://127.0.0.1:32767#sample", None, "");
    app.p.normalize();
    let busy = crate::ingress::test_listener();
    let mut blocked = pair();
    blocked.http = busy.local_addr().unwrap().port();
    for cancel in [true, false] {
        edit(&mut app, blocked);
        app.connect_ctx(&ctx);
        assert!(app.connect_after_ports.is_some() && app.launching.is_none());
        if cancel {
            app.connect_ctx(&ctx);
            assert!(app.connect_after_ports.is_none());
        }
        assert!(app.finish_mapping());
        app.poll(&ctx);
        assert!(app.connect_after_ports.is_none() && app.core.is_none() && app.launching.is_none());
    }
    assert!(!app.path.exists());
}

#[test]
fn a_busy_port_or_failed_file_write_preserves_the_last_committed_pair() {
    let mut app = fixture("reject");
    app.flush();
    let before = app.display_ports();
    let bytes = fs::read(&app.path).unwrap();
    let listener = crate::ingress::test_listener();
    let mut blocked = pair();
    blocked.http = listener.local_addr().unwrap().port();
    edit(&mut app, blocked);
    assert!(app.finish_mapping());
    assert_eq!(app.display_ports(), before);
    assert!(app.toast.0.contains("HTTP") && app.toast.0.contains("未保存"));
    assert_eq!(fs::read(&app.path).unwrap(), bytes);
    assert_eq!(
        listener.accept().unwrap_err().kind(),
        std::io::ErrorKind::WouldBlock
    );
    let original = app.path.clone();
    app.path = original.join("not-a-directory");
    edit(&mut app, pair());
    assert!(!app.finish_mapping());
    assert!(app.toast.0.contains("失败"));
    assert_eq!(app.display_ports(), before);
    assert_eq!(fs::read(&original).unwrap(), bytes);
    fs::remove_file(original).unwrap();
}

fn connected(label: &str) -> (RainApp, std::net::TcpListener) {
    let server = crate::ingress::test_listener();
    let mut app = fixture(label);
    app.readonly = true;
    app.p.tcp_only = true;
    app.p.route = 1;
    app.p.http = 0;
    app.p.socks = 0;
    app.p.nodes = parser::parse_share_links(
        &format!(
            "socks5://{}#local\nsocks5://127.0.0.1:32765#other",
            server.local_addr().unwrap()
        ),
        None,
        "",
    );
    app.p.normalize();
    let core = crate::core::spawn(&app.p, app.p.current().unwrap()).unwrap();
    let now = Instant::now();
    app.live_cache.select(&app.p, core.name, now);
    app.live_cache.remember_exit(now, "192.0.2.1", "FR");
    app.core = Some(core);
    app.network = Some(crate::network::Session::for_display());
    (app, server)
}

fn mock_worker(kind: &'static str, id: String) -> (Worker, mpsc::Sender<Event>) {
    let (sender, receiver) = mpsc::channel();
    (
        Worker {
            kernels: Default::default(),
            receiver,
            ping_indices: None,
            cancel: Default::default(),
            total: 1,
            done: 0,
            kind,
            scope: id,
        },
        sender,
    )
}

#[test]
fn ready_measures_an_untested_active_node_and_queues_twelve_without_a_dialog() {
    let (mut app, _server) = connected("ready");
    let ctx = Context::default();
    app.p.nodes[0].real_ms = 99; // wrong method, still missing TCP
    app.network.as_mut().unwrap().healthy = false;
    app.path_ready(&ctx);
    assert!(app.delay_job.is_none() && app.service_job.is_none());
    app.network.as_mut().unwrap().healthy = true;
    app.path_ready(&ctx);
    assert!(app.job.is_none() && app.dialog.is_none() && app.exit_job.is_none());
    assert_eq!(app.service_job.as_ref().unwrap().total, SITES.len());
    let services = app.service_job.as_ref().unwrap().cancel.clone();
    let delay = app.delay_job.as_ref().unwrap();
    assert_eq!(delay.scope, app.p.current().unwrap().id);
    let token = delay.cancel.clone();
    app.schedule_delay(&ctx);
    assert!(Arc::ptr_eq(&app.delay_job.as_ref().unwrap().cancel, &token));
    // No public test traffic: only allow the TCP check to run.
    app.reset_services();
    assert!(services.load(Ordering::Acquire));
    let start = Instant::now();
    while app.delay_job.is_some() {
        app.poll(&ctx);
        assert!(start.elapsed() < Duration::from_secs(5));
        std::thread::sleep(Duration::from_millis(3));
    }
    assert!(app.p.nodes[0].tcp_ms != 0);
    assert_eq!(app.p.nodes[0].real_ms, 0);
    assert_eq!(app.p.nodes[1].delay_ms(), 0);
    assert_eq!(app.delay_revision, 1);
    assert!(app.network.as_ref().unwrap().verified());
    assert!(!app.dirty);
    app.p.nodes[0].tcp_ms = 42;
    app.path_ready(&ctx);
    assert!(app.delay_job.is_none());
    eframe::App::on_exit(&mut app);
}

#[test]
fn automatic_delay_yields_to_manual_results_and_cancels_on_path_loss() {
    let (mut app, _server) = connected("ownership");
    let ctx = Context::default();
    let id = app.p.selected.clone().unwrap();
    let (manual, result) = mock_worker("test", String::new());
    app.job = Some(manual);
    app.path_ready(&ctx);
    assert!(app.delay_pending && app.delay_job.is_none() && app.job.is_some());
    result.send(Event::Ping(id.clone(), 33, true)).unwrap();
    app.poll(&ctx);
    assert_eq!(app.p.current().unwrap().tcp_ms, 33);
    assert!(!app.delay_pending && app.delay_job.is_none());
    for stale in [true, false] {
        let (old, sender) = mock_worker("live-delay", id.clone());
        let stop = old.cancel.clone();
        app.delay_job = Some(old);
        sender.send(Event::Ping(id.clone(), 999, true)).unwrap();
        if stale {
            app.network.as_mut().unwrap().degraded = true;
            app.ingress_changed(&ctx);
        } else {
            app.disconnect();
        }
        assert!(stop.load(Ordering::Acquire));
        assert!(sender.send(Event::Ping(id.clone(), 999, true)).is_err());
        app.poll(&ctx);
        assert_eq!(app.p.nodes[0].delay_ms(), 33);
        assert!(app.delay_job.is_none() && app.service_job.is_none());
    }
    eframe::App::on_exit(&mut app);
}

#[test]
fn changing_delay_method_retires_the_old_receiver_and_respects_existing_readings() {
    let (mut app, _server) = connected("method");
    let ctx = Context::default();
    let id = app.p.selected.clone().unwrap();
    let (old, sender) = mock_worker("live-delay", id.clone());
    let token = old.cancel.clone();
    app.delay_job = Some(old);
    sender.send(Event::Ping(id, 888, false)).unwrap();
    app.p.tcp_only = true;
    app.delay_method_changed(&ctx);
    assert!(token.load(Ordering::Acquire) && app.delay_job.is_some());
    app.p.nodes[0].real_ms = 111;
    app.p.tcp_only = false;
    app.delay_method_changed(&ctx);
    app.poll(&ctx);
    assert_eq!(app.p.current().unwrap().real_ms, 111);
    assert!(app.delay_job.is_none() && !app.delay_pending);
    eframe::App::on_exit(&mut app);
}

#[test]
#[ignore = "Explicit isolated single-node profile, real HTTPS, no Windows takeover"]
fn live_untested_node_auto_measures_and_refreshes_all_sites_on_reconnect() {
    let path =
        std::path::PathBuf::from(std::env::var_os("RAIN_PROBE_PROFILE").expect("isolated profile"));
    let original = fs::read(&path).unwrap();
    let mut app = RainApp::load(path.clone());
    assert!(!app.readonly && !app.p.system_proxy && !app.p.tun && !app.p.automatic);
    assert!(app.p.subs.is_empty() && app.p.nodes.len() == 1 && !app.p.tcp_only);
    assert_eq!(app.p.current().unwrap().delay_ms(), 0);
    app.readonly = true;
    app.p.restart_kernel = false;
    let ctx = Context::default();
    let started = Instant::now();
    let pump = |app: &mut RainApp| {
        app.tick = started.elapsed().as_secs_f64();
        app.poll(&ctx);
        assert!(app.dialog.is_none() && app.job.is_none());
        assert!(
            app.network
                .as_ref()
                .is_none_or(|n| !n.active.system && !n.active.tun)
        );
        assert!(!path.with_file_name("system-proxy.json").exists());
        assert!(started.elapsed() < Duration::from_secs(205));
        std::thread::sleep(Duration::from_millis(10));
    };
    for round in 0..3 {
        if round == 0 {
            let ports =
                crate::ingress::random_ports(&[app.p.http, app.p.socks], &Default::default())
                    .unwrap();
            // Exercise save -> immediate connect on an isolated copy only.
            app.path = path.with_file_name("pending-connect.json");
            assert!(!app.path.exists());
            app.readonly = false;
            edit(&mut app, ports);
            app.readonly = true;
        }
        if round < 2 {
            app.connect_ctx(&ctx);
            while !app.network.as_ref().is_some_and(|s| s.verified()) {
                pump(&mut app);
                assert!(
                    app.connect_after_ports.is_some()
                        || app.launching.is_some()
                        || app.core.is_some(),
                    "isolated connection failed"
                );
            }
        } else {
            // Exercise the real handoff with a new, unmeasured identity
            // without contacting any additional provider or saving that row.
            let old = app.core.as_ref().unwrap().child.id();
            let mut next = app.p.current().unwrap().clone();
            next.id.push_str("-isolated-handoff");
            next.real_ms = 0;
            next.tcp_ms = 0;
            let id = next.id.clone();
            app.p.nodes.push(next);
            app.switch_to(id.clone(), &ctx);
            while app.switching.is_some() || app.network.as_ref().is_some_and(|s| s.checking_route)
            {
                pump(&mut app);
            }
            assert!(app.p.selected.as_ref() == Some(&id));
            assert_ne!(app.core.as_ref().unwrap().child.id(), old);
        }
        assert_eq!(app.service_job.as_ref().unwrap().total, SITES.len());
        assert_eq!(app.display_ports(), (app.p.socks, app.p.http));
        let since = Instant::now();
        if round == 1 {
            assert!(app.delay_job.is_none());
        }
        while app.service_job.is_some() || app.exit_job.is_some() || app.delay_job.is_some() {
            pump(&mut app);
            assert!(since.elapsed() < Duration::from_secs(52));
        }
        let node = app.p.current().unwrap();
        let up = app.sites.iter().filter(|&&n| n > 0).count();
        let measured = app.sites.iter().filter(|&&n| n != 0).count();
        println!(
            "round={round} delay_ms={} services={measured} reachable={up} exit_detected={} elapsed_ms={} dialog_open=false",
            node.real_ms,
            app.exit.is_some(),
            since.elapsed().as_millis()
        );
        assert!(node.real_ms > 0 && node.tcp_ms == 0);
        assert!(app.sites_complete && up > 0 && measured == SITES.len());
        assert!(
            app.site_times
                .iter()
                .all(|at| at.is_some_and(|t| t >= since))
        );
        app.show_services(&ctx);
        assert!(app.service_job.is_none());
        app.dialog = None;
        if round != 1 {
            app.disconnect();
            while app.stopping.is_some() {
                pump(&mut app);
            }
        }
    }
    eframe::App::on_exit(&mut app);
    fs::remove_file(&app.path).unwrap();
    assert_eq!(fs::read(path).unwrap(), original);
}

#[test]
fn connected_port_edits_do_not_change_the_running_endpoints() {
    let (mut app, _server) = connected("live-ports");
    let active = app.display_ports();
    app.readonly = false;
    app.randomize_ports(&Context::default());
    let custom = finish_random(&mut app);
    assert!(
        ![active.0, active.1].contains(&custom.http)
            && ![active.0, active.1].contains(&custom.socks)
    );
    assert_eq!(app.display_ports(), active);
    app.save_ports();
    assert!(app.finish_mapping());
    assert!(app.toast.0.contains("下次连接"));
    assert_eq!(app.display_ports(), active);
    let saved = Profile::read(&app.path).unwrap();
    assert_eq!((saved.socks, saved.http), (custom.socks, custom.http));
    edit(
        &mut app,
        LocalPorts {
            socks: active.0,
            http: active.1,
        },
    );
    assert!(app.finish_mapping());
    let saved = Profile::read(&app.path).unwrap();
    assert_eq!((saved.socks, saved.http), active);
    assert!(app.network.as_ref().unwrap().verified());
    eframe::App::on_exit(&mut app);
    fs::remove_file(app.path).unwrap();
}
