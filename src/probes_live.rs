//! Opt-in, read-only integration test. Runs only with a profile path selected
//! by the operator. Nothing in that profile is logged, saved or refreshed.
use super::*;
use crate::{
    model::{Profile, SITES},
    runtime::{Event, Job, Worker},
};
use std::collections::BTreeSet;

// Compare the first warm response with later requests on that *same* tunnel.
// Emit only positions and intervals. Never log the node or its credentials.
#[test]
#[ignore = "Explicit four-node warm HTTPS trace; isolated listeners only"]
fn warm_trace() {
    let path = std::env::var_os("RAIN_PROBE_PROFILE").expect("select test profile");
    let p = Profile::read(std::path::Path::new(&path)).unwrap();
    let nodes: Vec<_> = p.nodes().take(4).collect();
    assert_eq!(nodes.len(), 4);
    let session = Profile {
        http: 0,
        socks: 0,
        route: 1,
        system_proxy: false,
        tun: false,
        ..p.session()
    };
    for round in 0..3 {
        for offset in 0..4 {
            let i = (round + offset) % 4;
            let core = crate::core::spawn(&session, nodes[i]).unwrap();
            let mut cmd = crate::runtime::system_curl();
            cmd.args([
                "--connect-timeout",
                "6",
                "--max-time",
                "8",
                "--header",
                "Cache-Control: no-cache, no-store",
                "--user-agent",
                UA,
                "--proxy",
                &format!("http://127.0.0.1:{}", core.probe),
                "--noproxy",
                "",
                "--fail-early",
                "--max-filesize",
                "4096",
                "--write-out",
                STATS,
            ]);
            for _ in 0..8 {
                cmd.args(["--output", "NUL", "--url", TARGETS[0]]);
            }
            let output = cmd.output().unwrap();
            let stats: Vec<_> = std::str::from_utf8(&output.stdout)
                .unwrap()
                .lines()
                .map(sample)
                .collect();
            let readings = stats
                .iter()
                .enumerate()
                .map(|(index, s)| match s {
                    Some(s)
                        if s.code == 204
                            && (if index == 0 {
                                s.tunnel == 200 && s.connections > 0
                            } else {
                                s.connections == 0 && matches!(s.tunnel, 0 | 200)
                            }) =>
                    {
                        s.ms
                    }
                    _ => -1,
                })
                .collect::<Vec<_>>();
            println!(
                "trace round={round} node={i} engine={} exit={:?} cold_then_warm_ms={readings:?}",
                core.name,
                output.status.code()
            );
        }
    }
}

#[test]
#[ignore = "Requires an explicitly supplied local Rain profile and online nodes"]
fn measured_profile() {
    let path = std::env::var_os("RAIN_PROBE_PROFILE").expect("select test profile");
    let original = std::fs::read(&path).unwrap();
    let p = Profile::read(std::path::Path::new(&path)).unwrap();
    let isolated = Profile {
        http: 0,
        socks: 0,
        route: 1,
        system_proxy: false,
        tun: false,
        ..p.session()
    };
    let stop = AtomicBool::new(false);
    let mut verified = 0;
    let mut compared = false;
    let mut tested = 0;
    let extended = std::env::var_os("RAIN_PROBE_EXTENDED").is_some();
    for (i, node) in p.nodes().take(4).enumerate() {
        let t = Instant::now();
        let Ok(core) = crate::core::spawn(&isolated, node) else {
            println!("node={i} launch=failed");
            continue;
        };
        let start_ms = t.elapsed().as_millis();
        let port = core.probe;
        let mut valid = 0;
        for round in 0..if extended { 3 } else { 1 } {
            for (j, url) in TARGETS.into_iter().enumerate() {
                let begin = Instant::now();
                match measure_series(url, port, &stop, begin + Duration::from_secs(9)) {
                    Ok((cold, warm)) => {
                        println!(
                            "node={i} round={round} target={j} launch_ms={start_ms} cold_ms={cold} warm_ms={warm} series_ms={}",
                            begin.elapsed().as_millis()
                        );
                        valid += 1;
                        break;
                    }
                    Err(e) => println!("node={i} round={round} target={j} error={e:?}"),
                }
            }
        }
        if valid > 0 {
            verified += 1;
        }
        if !extended || valid == 0 {
            continue;
        }
        let ms = latency_until(port, &stop, Instant::now() + Duration::from_secs(9)).unwrap_or(-1);
        let ok = health(port, &stop).is_ok();
        println!("node={i} latency_ms={ms} ready={ok}");
        let lookup = |url: &str| {
            query(
                url,
                port,
                &stop,
                Mode::Exit,
                Instant::now() + Duration::from_secs(5),
            )
            .ok()
            .and_then(|b| parse_exit(&b.body))
        };
        if let Ok((ip, cc)) = exit_probe(port, &stop) {
            let trace = lookup("https://www.cloudflare.com/cdn-cgi/trace");
            let second = lookup(&format!("https://api.country.is/{ip}"));
            let compare = |value: &Option<Location>| {
                value.as_ref().map(|loc| {
                    (
                        ip == loc.ip.to_string(),
                        loc.region.as_ref().map(|r| r == &cc),
                    )
                })
            };
            println!(
                "node={i} has_region={} trace_match={:?} region_match={:?}",
                cc != "—",
                compare(&trace),
                compare(&second)
            );
        } else {
            println!("node={i} exit_unavailable");
        }
        if !compared {
            let work = Worker::start(
                Job::Services {
                    path: ServicePath {
                        http: core.http,
                        socks: core.socks,
                    },
                    pending: [true; SITES.len()],
                    stagger: false,
                },
                egui::Context::default(),
            );
            let mut seen = BTreeSet::new();
            while let Ok(Event::Site(i, ms, _)) =
                work.receiver.recv_timeout(Duration::from_secs(15))
            {
                println!("service={} outcome={}", SITES[i].0, service_label(ms));
                assert!(seen.insert(i));
            }
            assert_eq!(seen.len(), SITES.len());
            compared = true;
        }
        tested += 1;
    }
    assert!(std::fs::read(&path).is_ok_and(|bytes| bytes == original));
    println!("verified={verified} extended={tested} unchanged=true");
    assert!(verified > 0, "no online node supplied a valid warm sample");
}

#[test]
#[ignore = "Explicit real single, batch, connected comparisons; no Windows proxy or TUN"]
fn button_matrix() {
    let path = std::env::var_os("RAIN_PROBE_PROFILE").expect("select test profile");
    let original = std::fs::read(&path).unwrap();
    let p = Profile::read(std::path::Path::new(&path)).unwrap();
    let nodes: Vec<_> = p.nodes().take(4).cloned().collect();
    assert!(nodes.len() == 4 && !p.tcp_only);
    let mut session = Profile {
        http: 0,
        socks: 0,
        system_proxy: false,
        tun: false,
        ..p.session()
    };
    let stop = AtomicBool::new(false);
    let available = || std::net::TcpListener::bind((std::net::Ipv4Addr::LOCALHOST, 0)).unwrap();
    let mut passed = [[0; 4]; 3];
    for r in 0..3 {
        for k in 0..3 {
            let mode = (r + k) % 3;
            let label = ["single", "batch", "connected"][mode];
            let connected = (mode == 2).then(|| {
                let http = available();
                let (socks, udp) = crate::core::socks_slot(0).unwrap();
                session.http = http.local_addr().unwrap().port();
                session.socks = socks.local_addr().unwrap().port();
                drop((http, socks, udp));
                let core = crate::core::launch(&session, p.current().unwrap(), &stop).unwrap();
                health(core.http, &stop).unwrap();
                core
            });
            let mut results = [0; 4];
            let start = Instant::now();
            for group in nodes.chunks(if mode == 0 { 1 } else { 4 }) {
                let job = Job::Test(group.to_vec(), Box::new(session.session()));
                let w = Worker::start(job, egui::Context::default());
                for _ in group {
                    let Ok(Event::Ping(id, ms, false)) =
                        w.receiver.recv_timeout(Duration::from_secs(35))
                    else {
                        panic!("missing HTTPS result")
                    };
                    let i = nodes.iter().position(|n| n.id == id).unwrap();
                    assert_eq!(results[i], 0);
                    results[i] = ms;
                    passed[mode][i] += usize::from(ms > 0);
                }
                assert!(matches!(
                    w.receiver.recv_timeout(Duration::from_secs(2)),
                    Err(std::sync::mpsc::RecvTimeoutError::Disconnected)
                ));
            }
            println!(
                "matrix round={r} mode={label} results_ms={results:?} elapsed_ms={}",
                start.elapsed().as_millis()
            );
            if let Some(core) = connected {
                health(core.http, &stop).unwrap();
                assert!(core.child.try_wait().unwrap().is_none());
                println!(
                    "connected round={r} relay_https_before_after=true engine={}",
                    core.name
                );
            }
        }
    }
    println!("valid_by_mode={passed:?}");
    assert!(
        std::fs::read(&path).is_ok_and(|bytes| bytes == original),
        "profile changed during test"
    );
    assert!(
        passed.iter().flatten().all(|n| *n == 3),
        "some HTTPS transfers failed"
    );
}

#[test]
#[ignore = "Explicit small on-tunnel batch check with the same worker as the node button"]
fn node_button_batch() {
    let path = std::env::var_os("RAIN_PROBE_PROFILE").expect("select test profile");
    let original = std::fs::read(&path).unwrap();
    let p = Profile::read(std::path::Path::new(&path)).unwrap();
    let nodes: Vec<_> = p.nodes().take(4).cloned().collect();
    assert!(!nodes.is_empty() && !p.tcp_only);
    let mut passed = vec![0; nodes.len()];
    for r in 0..3 {
        let job = Job::Test(nodes.clone(), Box::new(p.session()));
        let w = Worker::start(job, egui::Context::default());
        let mut results = vec![0; nodes.len()];
        let start = Instant::now();
        for _ in 0..nodes.len() {
            let Ok(Event::Ping(id, value, false)) =
                w.receiver.recv_timeout(Duration::from_secs(30))
            else {
                panic!("missing or wrong sample type");
            };
            let i = nodes.iter().position(|n| n.id == id).unwrap();
            assert_eq!(results[i], 0);
            results[i] = value;
            if value > 0 {
                passed[i] += 1;
            }
        }
        println!(
            "worker round={} results_ms={:?} elapsed_ms={}",
            r + 1,
            results,
            start.elapsed().as_millis()
        );
    }
    assert!(std::fs::read(&path).is_ok_and(|bytes| bytes == original));
    assert!(passed.iter().all(|n| *n > 0));
}
#[test]
#[ignore = "Explicit small on-tunnel comparisons with independent GETs, no desktop takeover"]
fn service_comparison() {
    let path = std::env::var_os("RAIN_PROBE_PROFILE").expect("select test profile");
    let original = std::fs::read(&path).unwrap();
    let p = Profile::read(std::path::Path::new(&path)).unwrap();
    let node = p.nodes().next().unwrap();
    let mut profile = Profile {
        http: 0,
        socks: 0,
        route: 1,
        system_proxy: false,
        tun: false,
        ..p.session()
    };
    let stop = AtomicBool::new(false);
    for engine in crate::engine::Engine::ALL {
        assert!(profile.choose_engine(&node.proto, engine));
        let core = crate::core::spawn(&profile, node).unwrap();
        let port = core.probe;
        let ms = latency_until(port, &stop, Instant::now() + Duration::from_secs(9)).unwrap_or(-1);
        println!("{} latency_ms={ms}", engine.label());
        let targets: &[usize] = if engine == crate::engine::Engine::Xray {
            &[2, 8, 0, 1, 3, 4, 5, 6, 7, 9, 10, 11]
        } else {
            &[2, 8]
        };
        for &idx in targets {
            let (name, url) = SITES[idx];
            let value = service(url, port, &stop);
            let out = crate::runtime::system_curl()
                .args([
                    "--proxy",
                    &format!("http://127.0.0.1:{port}"),
                    "--noproxy",
                    "",
                    "--max-time",
                    "12",
                    "--max-filesize",
                    "32768",
                    "--user-agent",
                    UA,
                    "--output",
                    "NUL",
                    "--write-out",
                    "%{response_code} %{time_starttransfer}",
                    "--url",
                    url,
                ])
                .output()
                .unwrap();
            println!(
                "{} {name}: {} GET {} exit={:?}",
                engine.label(),
                service_label(value),
                String::from_utf8_lossy(&out.stdout),
                out.status.code()
            );
        }
    }
    assert!(std::fs::read(&path).is_ok_and(|bytes| bytes == original));
}

#[test]
#[ignore = "Explicit four-node check on isolated loopback listeners; no network takeover"]
fn batch_exit_and_service_switch() {
    use crate::{app::RainApp, model::elapsed_hms};
    let source = std::path::PathBuf::from(std::env::var_os("RAIN_PROBE_PROFILE").expect("profile"));
    let mut p = Profile::read(&source).unwrap();
    let nodes: Vec<_> = p.nodes().cloned().collect();
    assert_eq!(nodes.len(), 4);
    let selected = p.selected.clone().unwrap();
    let other = nodes.iter().find(|n| n.id != selected).unwrap().id.clone();
    p.system_proxy = false;
    p.tun = false;
    p.automatic = false;
    p.backups.clear();
    p.restart_kernel = false;
    p.tcp_only = true; // Exit discovery must still use the actual proxy.
    let http = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let (socks, udp) = crate::core::socks_slot(0).unwrap();
    p.http = http.local_addr().unwrap().port();
    p.socks = socks.local_addr().unwrap().port();
    drop((http, socks, udp));
    let dir = std::env::temp_dir().join(format!("rain-batch-check-{}", std::process::id()));
    std::fs::create_dir(&dir).unwrap();
    struct Clean(std::path::PathBuf);
    impl Drop for Clean {
        fn drop(&mut self) {
            let _ = std::fs::remove_file(self.0.join("test.json"));
            let _ = std::fs::remove_dir(&self.0);
        }
    }
    let _cleanup = Clean(dir.clone());
    let path = dir.join("test.json");
    p.save_new(&path).unwrap();
    let mut app = RainApp::load(path);
    assert!(!app.p.system_proxy && !app.p.tun && !app.p.automatic);
    let ctx = egui::Context::default();
    let begin = Instant::now();
    let pump = |a: &mut RainApp| {
        a.tick = begin.elapsed().as_secs_f64();
        a.poll(&ctx);
        a.save_due(&ctx);
        assert!(
            a.network
                .as_ref()
                .is_none_or(|n| !n.active.tun && !n.active.system)
        );
        assert!(!dir.join("system-proxy.json").exists());
        assert!(begin.elapsed() < Duration::from_secs(230));
        std::thread::sleep(Duration::from_millis(10));
    };

    let ready = |a: &mut RainApp, cached: bool| {
        a.connect_ctx(&ctx);
        while !a.network.as_ref().is_some_and(|n| n.healthy) {
            pump(a);
            assert!(
                a.core.is_some() || a.launching.is_some(),
                "isolated start failed"
            );
        }
        assert_eq!(
            elapsed_hms(a.core.as_ref().unwrap().start.elapsed().as_secs()),
            "00:00:00"
        );
        assert_eq!(a.exit_job.is_none(), cached);
        assert_eq!(a.exit.is_some(), cached);
        assert!(a.job.is_none());
        assert_eq!(a.service_job.as_ref().unwrap().total, SITES.len());
    };
    let finish = |a: &mut RainApp, label: &str| {
        let t = Instant::now();
        while a.service_job.is_some() || a.exit_job.is_some() || a.delay_job.is_some() {
            pump(a);
            assert!(t.elapsed() < Duration::from_secs(48));
        }
        let received = a.sites.iter().filter(|v| **v != 0).count();
        let ok = a.sites.iter().filter(|v| **v > 0).count();
        println!(
            "{label}: services={received} reachable={ok} has_exit={} elapsed_ms={}",
            a.exit.is_some(),
            t.elapsed().as_millis()
        );
        assert_eq!(received, 12);
        assert!(a.p.current().unwrap().tcp_ms > 0);
        a.show_services(&ctx);
        assert!(a.service_job.is_none());
        assert!(!a.sites.contains(&0));
        a.dialog = None;
        assert!(ok > 0 && a.exit.is_some());
        for (index, &ms) in a.sites.iter().enumerate().filter(|(_, ms)| **ms < 0) {
            let (name, url) = SITES[index];
            let port = a.core.as_ref().unwrap().probe;
            let stop = AtomicBool::new(false);
            let status = query(
                url,
                port,
                &stop,
                Mode::ServiceHeaders,
                Instant::now() + Duration::from_secs(8),
            )
            .map(|s| s.code);
            let again = service(url, port, &stop);
            println!(
                "{label} site={name} first={} check={status:?} repeat={}",
                service_label(ms),
                service_label(again)
            );
        }
    };
    ready(&mut app, false);
    let initial = app.core.as_ref().unwrap().start;
    let initial_pid = app.core.as_ref().unwrap().child.id();
    // Start while automatic discovery and service checks are still active.
    let mut set = nodes.clone();
    let vacant = std::net::TcpListener::bind("127.0.0.1:0")
        .unwrap()
        .local_addr()
        .unwrap();
    set.insert(
        1,
        crate::parser::parse_share_links(&format!("socks5://{vacant}#offline"), None, "").remove(0),
    );
    let work = Worker::start(Job::NodeExits(set, Box::new(p.session())), ctx.clone());
    let mut seen = Vec::new();
    let mut last = Instant::now();
    while seen.len() < nodes.len() + 1 {
        pump(&mut app);
        assert_eq!(initial_pid, app.core.as_ref().unwrap().child.id());
        assert!(app.p.selected.as_ref() == Some(&selected));
        if let Ok(Event::NodeExit(idx, value)) = work.receiver.try_recv() {
            assert_eq!(idx, seen.len());
            println!(
                "item={idx} success={} elapsed_ms={}",
                value.is_some(),
                last.elapsed().as_millis()
            );
            assert_eq!(value.is_none(), idx == 1);
            seen.push(value);
            last = Instant::now();
        }
    }
    seen.remove(1);
    finish(&mut app, "initial");
    assert!(health(app.core.as_ref().unwrap().http, &AtomicBool::new(false)).is_ok());
    let switch = |a: &mut RainApp, id: String| {
        let t = Instant::now();
        a.switch_to(id.clone(), &ctx);
        while a.switching.is_some() || a.network.as_ref().is_some_and(|n| n.checking_route) {
            pump(a);
        }
        assert!(a.p.selected.as_ref() == Some(&id));
        assert_eq!(a.core.as_ref().unwrap().start, initial);
        assert_eq!(a.exit_job.is_some(), id != selected);
        assert_eq!(a.exit.is_some(), id == selected);
        println!(
            "switch_ms={} preserved_runtime=true",
            t.elapsed().as_millis()
        );
    };
    switch(&mut app, other);
    finish(&mut app, "switched");
    switch(&mut app, selected.clone());
    let stale = app.service_job.as_ref().map(|w| w.cancel.clone());
    app.disconnect();
    assert!(stale.is_none_or(|flag| flag.load(Ordering::Acquire)));
    assert!(app.exit_job.is_none() && app.service_job.is_none());
    while app.stopping.is_some() {
        pump(&mut app);
    }
    assert!(app.sites == [0; 12] && app.exit.is_none());
    ready(&mut app, true);
    assert_ne!(initial, app.core.as_ref().unwrap().start);
    finish(&mut app, "reconnected");
    eframe::App::on_exit(&mut app);
    assert!(!dir.join("system-proxy.json").exists());

    let mut different = BTreeSet::new();
    let mut matching = 0;
    let mut same_region = 0;
    let stop = AtomicBool::new(false);
    for (i, (n, observed)) in nodes.iter().zip(seen).enumerate() {
        let (ip, cc) = observed.unwrap();
        let core = crate::core::prepare(&p, n, &stop).unwrap();
        let check_started = Instant::now();
        let response = query(
            "https://www.cloudflare.com/cdn-cgi/trace",
            core.probe,
            &stop,
            Mode::Exit,
            Instant::now() + Duration::from_secs(8),
        );
        println!(
            "crosscheck node={i} status={:?} elapsed_ms={}",
            response.as_ref().map(|r| r.code),
            check_started.elapsed().as_millis()
        );
        let alt = response
            .ok()
            .and_then(|v| parse_exit(&v.body))
            .expect("independent address unavailable");
        let address_ok = ip == alt.ip.to_string();
        let country_ok = alt.region.as_ref() == Some(&cc);
        different.insert(ip);
        matching += usize::from(address_ok);
        same_region += usize::from(country_ok);
        println!("node={i} same_ip={address_ok} same_region={country_ok}");
    }
    println!(
        "different_ips={} matches={matching} regions={same_region}",
        different.len()
    );
    assert!(different.len() > 1);
    assert_eq!(matching, 4);
    assert_eq!(same_region, 4);
}
