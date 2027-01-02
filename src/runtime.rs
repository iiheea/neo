use crate::{model::*, parser::*};
use std::{
    net::{TcpStream, ToSocketAddrs},
    os::windows::process::CommandExt,
    process::Command,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc::{self, Receiver},
    },
    time::{Duration, Instant},
};
use url::Url;

// A cancelled job may still be closing its private kernel when another starts.
// Share the cap across jobs so repeated clicks cannot multiply the workload.
const WEB_LANES: usize = 4;
const TCP_LANES: usize = 6;
static TCP_SLOTS: Slots = Slots::new(TCP_LANES);
static WEB_SLOTS: Slots = Slots::new(WEB_LANES);
pub(crate) struct Slots(std::sync::atomic::AtomicUsize);
pub(crate) struct Permit<'a>(&'a Slots);
impl Slots {
    pub(crate) const fn new(count: usize) -> Self {
        Self(std::sync::atomic::AtomicUsize::new(count))
    }
    pub(crate) fn try_take(&self) -> Option<Permit<'_>> {
        self.0
            .fetch_update(Ordering::AcqRel, Ordering::Acquire, |n| n.checked_sub(1))
            .ok()
            .map(|_| Permit(self))
    }
}
impl Drop for Permit<'_> {
    fn drop(&mut self) {
        self.0.0.fetch_add(1, Ordering::Release);
    }
}

fn run_nodes<T: Send>(
    nodes: Vec<T>,
    tcp_only: bool,
    stop: &AtomicBool,
    measure: impl Fn(T) + Sync,
) {
    let (limit, slots) = if tcp_only {
        (TCP_LANES, &TCP_SLOTS)
    } else {
        (WEB_LANES, &WEB_SLOTS)
    };
    let lanes = nodes.len().min(limit);
    let pending = std::sync::Mutex::new(nodes.into_iter());
    std::thread::scope(|scope| {
        for _ in 0..lanes {
            scope.spawn(|| {
                while !stop.load(Ordering::Acquire) {
                    let Some(node) = pending.lock().unwrap().next() else {
                        break;
                    };
                    let _slot = loop {
                        if stop.load(Ordering::Acquire) {
                            return;
                        }
                        if let Some(permit) = slots.try_take() {
                            break permit;
                        }
                        std::thread::sleep(Duration::from_millis(12));
                    };
                    if !stop.load(Ordering::Acquire) {
                        measure(node);
                    }
                }
            });
        }
    });
}

// The overview and the full sheet share a queue. Each lane owns its client.
// Tests inject an in-memory transport through the same dispatch and result path.
pub(crate) fn run_services<Check>(
    path: crate::probes::ServicePath,
    pending: [bool; SITES.len()],
    stagger: bool,
    stop: &AtomicBool,
    make: impl Fn(crate::probes::ServicePath) -> Check + Sync,
    send: impl Fn(Event) + Sync,
) where
    Check: FnMut(&str, &AtomicBool) -> i32,
{
    let total = pending.iter().filter(|&&needed| needed).count();
    let order = [0, 8, 1, 9, 2, 10, 3, 11, 4, 5, 6, 7];
    let queue = std::sync::Mutex::new(order.into_iter().filter(|&i| pending[i]));
    let lanes = if stagger && total <= OVERVIEW_SITES {
        2
    } else {
        4
    };
    std::thread::scope(|scope| {
        for lane in 0..total.min(lanes) {
            let (queue, make, send) = (&queue, &make, &send);
            scope.spawn(move || {
                if stagger {
                    for _ in 0..(20 + lane * 8) {
                        if stop.load(Ordering::Acquire) {
                            return;
                        }
                        std::thread::sleep(Duration::from_millis(50));
                    }
                }
                if stop.load(Ordering::Acquire) {
                    return;
                }
                let mut check = make(path);
                while !stop.load(Ordering::Acquire) {
                    let Some(i) = queue.lock().unwrap().next() else {
                        break;
                    };
                    let result = check(SITES[i].1, stop);
                    if !stop.load(Ordering::Acquire) {
                        send(Event::Site(i, result, Instant::now()));
                    }
                }
            });
        }
    });
}

pub enum Event {
    Ping(String, i32, bool),
    Site(usize, i32, Instant),
    Exit(String, Result<(String, String), String>),
    NodeExit(usize, Option<(String, String)>),
    Sub(String, Record, Result<crate::subscription::Update, String>),
}
pub enum Job {
    Test(Vec<ProxyNode>, Box<Profile>),
    LiveDelay {
        id: String,
        probe: u16,
        tcp_endpoint: Option<(String, u16)>,
    },
    NodeExits(Vec<ProxyNode>, Box<Profile>),
    Services {
        path: crate::probes::ServicePath,
        pending: [bool; SITES.len()],
        stagger: bool,
    },
    Refresh(Subscription, bool, Option<u16>),
    Exit(u16, String),
}
impl Job {
    // A config check can reject the preferred engine. Reserve every compatible
    // fallback for the lifetime of a real probe; TCP-only probes use none.
    pub fn kernels(&self) -> [bool; crate::engine::Engine::ALL.len()] {
        let mut used = [false; crate::engine::Engine::ALL.len()];
        let (nodes, profile) = match self {
            Job::Test(nodes, profile) if !profile.tcp_only => (nodes, profile),
            Job::NodeExits(nodes, profile) => (nodes, profile),
            _ => return used,
        };
        for n in nodes {
            for engine in crate::engine::Engine::ordered(profile, n) {
                used[engine.id()] = true;
            }
            if used == [true; crate::engine::Engine::ALL.len()] {
                break;
            }
        }
        used
    }
}
pub struct Worker {
    pub kernels: [bool; crate::engine::Engine::ALL.len()],
    pub receiver: Receiver<Event>,
    pub ping_indices: Option<std::collections::HashMap<String, usize>>,
    pub cancel: Arc<AtomicBool>,
    pub total: usize,
    pub done: usize,
    pub kind: &'static str,
    pub scope: String,
}
impl Drop for Worker {
    fn drop(&mut self) {
        self.cancel.store(true, Ordering::Release)
    }
}
impl Worker {
    pub fn start(job: Job, ctx: egui::Context) -> Self {
        let kernels = job.kernels();
        let (total, kind, scope) = match &job {
            Job::Test(nodes, _) => (nodes.len(), "test", String::new()),
            Job::LiveDelay { id, .. } => (1, "live-delay", id.clone()),
            Job::NodeExits(nodes, _) => (nodes.len(), "node-exits", String::new()),
            Job::Services { pending, .. } => (
                pending.iter().filter(|&&needed| needed).count(),
                "service",
                String::new(),
            ),
            Job::Refresh(s, ..) => (1, "sub", s.id.clone()),
            Job::Exit(..) => (1, "exit", String::new()),
        };
        // Back-pressure for very large batches if the UI thread is suspended.
        let (tx, receiver) = mpsc::sync_channel(96);
        let cancel = Arc::new(AtomicBool::new(false));
        let stop = cancel.clone();
        std::thread::spawn(move || {
            let send = |event| {
                if !stop.load(Ordering::Acquire) {
                    let _ = tx.send(event);
                    ctx.request_repaint();
                }
            };
            match job {
                Job::Exit(port, id) => {
                    send(Event::Exit(id, crate::probes::exit_probe(port, &stop)))
                }
                Job::NodeExits(nodes, p) => {
                    // At most one temporary core alongside the user's live connection.
                    for (index, node) in nodes.into_iter().enumerate() {
                        if stop.load(Ordering::Acquire) {
                            break;
                        }
                        let result = crate::core::node_exit(&p, &node, &stop);
                        send(Event::NodeExit(index, result));
                    }
                }
                Job::LiveDelay {
                    id,
                    probe,
                    tcp_endpoint,
                } => {
                    // The live kernel's private probe always uses the selected
                    // node, even in direct mode. No new kernel or lease needed.
                    let tcp_only = tcp_endpoint.is_some();
                    run_nodes(vec![id], tcp_only, &stop, |id| {
                        let ms = match &tcp_endpoint {
                            Some((host, port)) => tcp(host, *port),
                            None => crate::probes::latency_until(
                                probe,
                                &stop,
                                Instant::now() + Duration::from_secs(9),
                            )
                            .unwrap_or(-1),
                        };
                        send(Event::Ping(id, ms, tcp_only));
                    });
                }
                Job::Test(nodes, mut p) => {
                    p.socks = 0;
                    p.http = 0;
                    p.route = 1;
                    let tcp_only = p.tcp_only;
                    run_nodes(nodes, tcp_only, &stop, |n| {
                        let ms = if tcp_only {
                            tcp(&n.server, n.port)
                        } else {
                            crate::core::measure(&p, &n, &stop).unwrap_or(-1)
                        };
                        send(Event::Ping(n.id, ms, tcp_only));
                    });
                }
                Job::Services {
                    path,
                    pending,
                    stagger,
                } => {
                    run_services(
                        path,
                        pending,
                        stagger,
                        &stop,
                        |path| {
                            let mut probe = crate::probes::ServiceProbe::on_path(path);
                            move |url: &str, cancel: &AtomicBool| probe.check(url, cancel)
                        },
                        send,
                    );
                }
                Job::Refresh(s, automatic, proxy) => {
                    let start = Instant::now();
                    let when = now();
                    let source = Url::parse(&s.url)
                        .ok()
                        .and_then(|u| u.host_str().map(str::to_owned))
                        .unwrap_or_else(|| "本地文件".into());
                    let result = crate::subscription::load(&s, proxy, &stop);
                    let record = Record {
                        name: s.name,
                        when,
                        source,
                        count: result.as_ref().map_or(0, |v| v.0.nodes.len()),
                        elapsed: start.elapsed().as_millis() as u64,
                        status: result
                            .as_ref()
                            .map_or_else(|e| e.clone(), |_| "已更新".into()),
                        trigger: if automatic { "定时" } else { "手动" }.into(),
                    };
                    send(Event::Sub(s.id, record, result));
                }
            }
            drop(tx);
            ctx.request_repaint();
        });
        Self {
            kernels,
            receiver,
            ping_indices: None,
            cancel,
            total,
            done: 0,
            kind,
            scope,
        }
    }
}
fn tcp(host: &str, port: u16) -> i32 {
    let Ok(addrs) = (host, port).to_socket_addrs() else {
        return -1;
    };
    let begin = Instant::now();
    for a in addrs.take(4) {
        let Some(timeout) = Duration::from_secs(3).checked_sub(begin.elapsed()) else {
            break;
        };
        let start = Instant::now();
        if TcpStream::connect_timeout(&a, timeout).is_ok() {
            return start.elapsed().as_millis().max(1) as i32;
        }
    }
    -1
}
pub(crate) fn system_curl() -> Command {
    let mut cmd = Command::new(
        std::path::PathBuf::from(
            std::env::var_os("SystemRoot").unwrap_or_else(|| "C:\\Windows".into()),
        )
        .join("System32/curl.exe"),
    );
    cmd.creation_flags(0x08000000)
        .args(["-q", "--silent", "--globoff", "--proto", "=https"]);
    cmd
}
pub fn quota(header: &str) -> Option<(u64, u64)> {
    let (mut up, mut down, mut total) = (None, None, None);
    for part in header.split([';', ',']) {
        let Some((key, raw)) = part.split_once('=') else {
            continue;
        };
        let dst = match key.trim().to_ascii_lowercase().as_str() {
            "upload" => &mut up,
            "download" => &mut down,
            // Unlimited plans may leave total empty. This does not
            // invalidate the upload/download counters that are present.
            "total" if raw.trim().is_empty() => continue,
            "total" => &mut total,
            _ => continue,
        };
        let n = raw.trim().parse::<u64>().ok()?;
        if dst.replace(n).is_some_and(|before| before != n) {
            return None;
        }
    }
    crate::model::SubscriptionUsage::from_counters(up, down, total).quota
}

#[cfg(test)]
mod result_tests {
    use super::*;
    fn pending(app: &mut crate::app::RainApp, total: usize) -> mpsc::Sender<Event> {
        let (tx, receiver) = mpsc::channel();
        app.job = Some(Worker {
            kernels: [false; crate::engine::Engine::ALL.len()],
            receiver,
            ping_indices: None,
            cancel: Arc::new(AtomicBool::new(false)),
            total,
            done: 0,
            kind: "test",
            scope: String::new(),
        });
        tx
    }

    #[test]
    fn legacy_results_clear_once_without_changing_subscriptions_or_exits() {
        let path =
            std::env::temp_dir().join(format!("rain-legacy-delays-{}.json", std::process::id()));
        let mut p = Profile::default();
        p.subs.push(Subscription {
            id: "one".into(),
            name: "source".into(),
            enabled: true,
            updated: 1,
            attempted: 1,
            partial: false,
            usage: Default::default(),
            url: "https://example.invalid/sub".into(),
        });
        p.nodes = parse_share_links(
            "socks5://192.0.2.1:31001#A\nsocks5://192.0.2.2:31002#B\nsocks5://192.0.2.3:31003#C",
            Some("one".into()),
            "source",
        );
        p.selected = Some(p.nodes[2].id.clone());
        p.node_scope = Some("one".into());
        p.tcp_only = true;
        p.backups = vec![p.nodes[0].id.clone()];
        assert!(Profile::record_exit(&mut p.nodes[1], "NZ"));
        p.normalize();
        let original = serde_json::to_value(&p).unwrap();
        let mut legacy = original.clone();
        legacy["node_filter"] = 2.into();
        for (i, (web, tcp)) in [(-1, 0), (0, 88), (178, -1)].into_iter().enumerate() {
            legacy["nodes"][i]["real_ms"] = web.into();
            legacy["nodes"][i]["tcp_ms"] = tcp.into();
        }
        std::fs::write(&path, serde_json::to_vec(&legacy).unwrap()).unwrap();
        let mut app = crate::app::RainApp::load(path.clone());
        assert!(!app.readonly && app.dirty && app.p.had_saved_delays);
        assert_eq!(app.p.node_filter, 0);
        assert!(app.p.nodes.iter().all(|n| (n.real_ms, n.tcp_ms) == (0, 0)));
        assert_eq!(app.catalog().groups[0].1, [0, 1, 2]);
        assert_eq!(serde_json::to_value(&app.p).unwrap(), original);
        app.p.nodes[0].tcp_ms = -1;
        app.p.nodes[1].real_ms = 60;
        app.p.nodes[2].tcp_ms = 25;
        app.p.node_filter = 1;
        eframe::App::on_exit(&mut app);
        let raw: serde_json::Value =
            serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
        assert_eq!(raw, original);
        let mut reopened = crate::app::RainApp::load(path.clone());
        std::fs::remove_file(path).unwrap();
        assert!(!reopened.dirty && !reopened.p.had_saved_delays);
        assert_eq!(reopened.catalog().groups[0].1, [0, 1, 2]);
        assert_eq!(reopened.p.selected, p.selected);
        assert!(reopened.p.nodes[1].exit.confirmed);
    }

    #[test]
    fn node_queue_handles_empty_single_cancelled_and_repeated_batches() {
        use std::sync::atomic::AtomicUsize;
        for tcp in [true, false] {
            let stop = AtomicBool::new(false);
            run_nodes(Vec::<u8>::new(), tcp, &stop, |_| panic!("empty"));
            let count = AtomicUsize::new(0);
            run_nodes(vec![42], tcp, &stop, |n| {
                assert_eq!(n, 42);
                count.fetch_add(1, Ordering::AcqRel);
            });
            assert_eq!(count.swap(0, Ordering::AcqRel), 1);
            for _ in 0..10 {
                stop.store(false, Ordering::Release);
                run_nodes((0..100).collect(), tcp, &stop, |_| {
                    count.fetch_add(1, Ordering::AcqRel);
                    stop.store(true, Ordering::Release);
                });
                assert!(
                    (1..=if tcp { TCP_LANES } else { WEB_LANES })
                        .contains(&count.swap(0, Ordering::AcqRel))
                );
                run_nodes(vec![1], tcp, &stop, |_| panic!("already cancelled"));
            }
        }
    }

    #[test]
    fn overlapping_jobs_share_limits_and_leave_no_running_work() {
        use std::sync::atomic::AtomicUsize;
        for tcp in [false, true] {
            let active = AtomicUsize::new(0);
            let peak = AtomicUsize::new(0);
            let finished = AtomicUsize::new(0);
            let measure = |_: usize| {
                let n = active.fetch_add(1, Ordering::SeqCst) + 1;
                peak.fetch_max(n, Ordering::SeqCst);
                std::thread::sleep(Duration::from_millis(8));
                active.fetch_sub(1, Ordering::SeqCst);
                finished.fetch_add(1, Ordering::SeqCst);
            };
            std::thread::scope(|scope| {
                for _ in 0..3 {
                    scope.spawn(|| {
                        run_nodes((0..16).collect(), tcp, &AtomicBool::new(false), measure)
                    });
                }
            });
            let limit = if tcp { TCP_LANES } else { WEB_LANES };
            assert!(peak.load(Ordering::Acquire) <= limit);
            assert_eq!(active.load(Ordering::Acquire), 0);
            assert_eq!(finished.load(Ordering::Acquire), 48);
            println!(
                "tcp={tcp} peak={} finished=48 active=0",
                peak.load(Ordering::Acquire)
            );
        }
    }

    #[test]
    fn synthetic_two_and_four_lane_queues_return_the_same_rows() {
        use std::sync::atomic::AtomicUsize;
        // Same synthetic per-node cost for both dispatchers. No sockets,
        // process launches or system settings are involved.
        let run = |legacy: bool| {
            let start = Instant::now();
            let results = std::sync::Mutex::new(Vec::new());
            let measure = |i: usize| {
                std::thread::sleep(Duration::from_millis([24, 32, 40][i % 3]));
                let ms = if i == 11 { -1 } else { i as i32 + 50 };
                results.lock().unwrap().push((i, ms));
            };
            if legacy {
                let index = AtomicUsize::new(0);
                std::thread::scope(|scope| {
                    for _ in 0..2 {
                        scope.spawn(|| {
                            loop {
                                let i = index.fetch_add(1, Ordering::AcqRel);
                                if i >= 18 {
                                    break;
                                }
                                measure(i);
                            }
                        });
                    }
                });
            } else {
                run_nodes((0..18).collect(), false, &AtomicBool::new(false), measure);
            }
            let elapsed = start.elapsed().as_millis();
            let mut rows = results.into_inner().unwrap();
            rows.sort_unstable();
            (elapsed, rows)
        };
        let (old, expected) = run(true);
        let (new, rows) = run(false);
        assert_eq!(expected, rows);
        assert_eq!(rows.len(), 18);
        assert_eq!(rows.iter().filter(|(_, ms)| *ms > 0).count(), 17);
        println!("synthetic 18 rows, identical outcomes, two_lanes_ms={old} four_lanes_ms={new}");
    }

    #[test]
    fn late_latencies_do_not_overwrite_disabled_subscriptions() {
        for count in [1, 48] {
            let mut a =
                crate::app::RainApp::load(std::env::temp_dir().join("rain-disabled-delay.json"));
            a.p.subs.push(Subscription {
                id: "s".into(),
                name: "source".into(),
                url: String::new(),
                enabled: true,
                partial: false,
                usage: Default::default(),
                attempted: 0,
                updated: 0,
            });
            a.p.nodes = parse_share_links("socks5://192.0.2.10:1234", Some("s".into()), "source");
            a.p.nodes[0].real_ms = 51;
            let tx = pending(&mut a, count);
            let id = a.p.nodes[0].id.clone();
            a.p.subs[0].enabled = false;
            a.check_scope();
            tx.send(Event::Ping(id, -1, false)).unwrap();
            a.poll(&egui::Context::default());
            assert_eq!(a.p.nodes[0].real_ms, 51);
            a.stop_job();
        }
    }

    #[test]
    fn live_ranks_match_stable_order_for_every_queued_result() {
        let ctx = egui::Context::default();
        let mut app = crate::app::RainApp::load(std::env::temp_dir().join("rain-unused-rank.json"));
        let raw = (0..73)
            .map(|i| format!("socks5://127.0.0.1:{}#row{i}\n", 27000 + i))
            .collect::<String>();
        app.p.nodes = parse_share_links(&raw, None, "");
        app.p.normalize();
        let selected = app.p.selected.clone();
        let n = app.p.nodes.len();
        let original: Vec<_> = app.p.nodes.iter().map(|n| n.id.clone()).collect();
        let mut scores = vec![0; n];
        let _ = app.catalog();
        for round in 0..4 {
            let tx = pending(&mut app, n);
            for k in 0..n {
                let idx = (k * 17 + round * 11) % n;
                let ms = [47, 51, -1, 52, 47, 220, 12000, 1, 0][(k + round) % 9];
                scores[idx] = ms;
                tx.send(Event::Ping(original[idx].clone(), ms, round % 2 == 0))
                    .unwrap();
                app.poll(&ctx);
                let mut expected: Vec<_> = (0..n).collect();
                expected.sort_by_key(|&i| match scores[i] {
                    v if v > 0 => v,
                    0 => i32::MAX - 1,
                    _ => i32::MAX,
                });
                assert_eq!(app.catalog().groups[0].1, expected, "{round} / {k}");
                assert_eq!(app.job.is_none(), k + 1 == n);
            }
        }
        assert_eq!(app.p.selected, selected);
        assert!(app.p.nodes.iter().map(|n| &n.id).eq(original.iter()));
    }

    #[test]
    fn live_grid_retargets_midflight_and_click_follows_card_identity() {
        use egui::{Id, RawInput, Rect, pos2, vec2};
        let ctx = egui::Context::default();
        crate::load_windows_fonts(&ctx);
        let mut app = crate::app::RainApp::load(std::env::temp_dir().join("rain-unused-flip.json"));
        let raw = (0..12)
            .map(|i| format!("socks5://127.0.0.1:{}#row{i}\n", 28000 + i))
            .collect::<String>();
        app.p.nodes = parse_share_links(&raw, None, "");
        for (i, n) in app.p.nodes.iter_mut().enumerate() {
            n.real_ms = 250 + i as i32;
        }
        app.p.normalize();
        app.page = 1;
        let ids: Vec<_> = app.p.nodes.iter().map(|n| n.id.clone()).collect();
        let tx = pending(&mut app, 12);
        let render = |app: &mut crate::app::RainApp, time: f64, events: Vec<egui::Event>| {
            app.tick = time;
            let _ = ctx.run(
                RawInput {
                    time: Some(time),
                    events,
                    screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(855., 590.))),
                    ..Default::default()
                },
                |ctx| {
                    app.poll(ctx);
                    egui::CentralPanel::default().show(ctx, |ui| {
                        app.nodes(ui, &crate::glass::Glass::new(&app.p.optics))
                    });
                },
            );
        };
        let bounds = |i: usize| {
            ctx.data(|d| d.get_temp::<Rect>(Id::new(("test-hit", ("node", &ids[i])))))
                .unwrap()
        };
        render(&mut app, 0., vec![]);
        let first = bounds(0);
        let start = bounds(11);
        tx.send(Event::Ping(ids[11].clone(), 109, false)).unwrap();
        render(&mut app, 1., vec![]);
        assert_eq!(bounds(11), start);
        assert_eq!(app.catalog().groups[0].1[0], 11);
        render(&mut app, 1.085, vec![]);
        let mid = bounds(11);
        assert!(mid.left() > first.left() && mid.left() < start.left());
        assert!(mid.top() > first.top() && mid.top() < start.top());
        let pt = mid.center();
        let tap = |pressed| egui::Event::PointerButton {
            pos: pt,
            button: egui::PointerButton::Primary,
            pressed,
            modifiers: egui::Modifiers::NONE,
        };
        render(
            &mut app,
            1.085,
            vec![egui::Event::PointerMoved(pt), tap(true)],
        );
        tx.send(Event::Ping(ids[9].clone(), 44, false)).unwrap();
        render(&mut app, 1.085, vec![]);
        assert!((bounds(11).min - mid.min).length() < 0.01);
        assert_eq!(&app.catalog().groups[0].1[..2], &[9, 11]);
        render(&mut app, 1.109, vec![tap(false)]);
        assert_eq!(app.p.selected.as_ref(), Some(&ids[11]));
        render(&mut app, 1.13, vec![]);
        assert!(
            app.node_motion.moving(),
            "selection must not snap an active animation"
        );
        app.stop_job();
        render(&mut app, 2., vec![]);
        assert_eq!(bounds(9), first);
        assert!(!app.node_motion.moving());
        assert!(bounds(11).left() > first.right());
        assert_eq!(app.p.nodes[9].delay_ms(), 44);
        assert_eq!(app.p.nodes[11].delay_ms(), 109);
    }
    #[test]
    fn group_picker_tracks_real_results_outside_the_virtual_rows() {
        use egui::{Id, RawInput, Rect, pos2, vec2};
        let ctx = egui::Context::default();
        crate::load_windows_fonts(&ctx);
        let mut app =
            crate::app::RainApp::load(std::env::temp_dir().join("rain-unused-picker-move.json"));
        let raw = (0..50)
            .map(|i| format!("socks5://127.0.0.1:{}#row{i}\n", 29000 + i))
            .collect::<String>();
        app.p.nodes = parse_share_links(&raw, None, "");
        app.p.normalize();
        let ids: Vec<_> = app.p.nodes.iter().map(|n| n.id.clone()).collect();
        let tx = pending(&mut app, 50);
        app.open(crate::app::Dialog::NodeGroup(None));
        let glass = crate::glass::Glass::new(&app.p.optics);
        let render = |app: &mut crate::app::RainApp, t: f64| {
            app.tick = t;
            let _ = ctx.run(
                RawInput {
                    screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(1120., 760.))),
                    time: Some(t),
                    ..Default::default()
                },
                |ctx| {
                    app.poll(ctx);
                    app.dialogs(
                        ctx,
                        &glass,
                        Rect::from_min_size(pos2(38., 32.), vec2(206., 317.)),
                    );
                },
            );
        };
        let hit = |i: usize| {
            ctx.data(|d| d.get_temp::<Rect>(Id::new(("test-hit", ("group-choice", &ids[i])))))
        };
        render(&mut app, 1.);
        render(&mut app, 1.1);
        let first = hit(0).unwrap();
        assert!(hit(49).is_none());
        tx.send(Event::Ping(ids[49].clone(), 180, false)).unwrap();
        render(&mut app, 2.);
        assert!(app.picker_motion.moving());
        assert!(hit(49).is_none(), "never teleport to the destination");
        render(&mut app, 2.21);
        let mid = hit(49).unwrap();
        assert!(mid.top() > first.bottom() && mid.top() < first.top() + 7. * 54.);
        render(&mut app, 2.65);
        assert_eq!(first, hit(49).unwrap());
        assert!(!app.picker_motion.moving());
        // Same group changes again while the Windows animation policy is off.
        app.animations = false;
        tx.send(Event::Ping(ids[48].clone(), 108, true)).unwrap();
        render(&mut app, 3.);
        assert_eq!(first, hit(48).unwrap());
        assert!(!app.picker_motion.moving());
        app.animations = true;
        render(&mut app, 3.1);
        assert!(!app.picker_motion.moving());
        assert_eq!(app.p.selected.as_ref(), Some(&ids[0]));
    }
    #[test]
    fn partial_latency_stays_in_session_after_stop_or_interrupted_worker() {
        let ctx = egui::Context::default();
        for case in ["close", "stop", "closed"] {
            let path = std::env::temp_dir().join(format!(
                "rain-partial-{case}-{}-{}.json",
                std::process::id(),
                now()
            ));
            let mut p = Profile::default();
            p.nodes = parse_share_links(
                "socks5://127.0.0.1:39011#A\nsocks5://127.0.0.1:39012#B",
                None,
                "",
            );
            p.nodes[1].real_ms = 551;
            p.normalize();
            p.save_new(&path).unwrap();
            let mut app = crate::app::RainApp::load(path.clone());
            assert_eq!(app.p.nodes[1].real_ms, 0);
            app.p.nodes[1].real_ms = 551;
            let initial = app.catalog();
            assert_eq!(initial.groups[0].1, [1, 0]);
            let (tx, rx) = mpsc::channel();
            tx.send(Event::Ping(p.nodes[0].id.clone(), 284, false))
                .unwrap();
            let cancel = Arc::new(AtomicBool::new(false));
            app.job = Some(Worker {
                kernels: [false, true],
                receiver: rx,
                ping_indices: None,
                cancel: cancel.clone(),
                total: 2,
                done: 0,
                kind: "test",
                scope: String::new(),
            });
            app.poll(&ctx);
            assert_eq!(app.p.nodes[0].real_ms, 284);
            assert!(!app.dirty);
            assert_eq!(app.job.as_ref().unwrap().done, 1);
            assert_eq!(initial.groups[0].1, [1, 0], "snapshot must stay immutable");
            assert_eq!(app.catalog().groups[0].1, [0, 1], "still testing");
            if case == "stop" {
                app.stop_job();
            } else if case == "closed" {
                drop(tx);
                app.poll(&ctx);
                assert!(app.job.is_none());
            }
            eframe::App::on_exit(&mut app);
            assert!(cancel.load(Ordering::Acquire));
            assert_eq!(app.catalog().groups[0].1, [0, 1], "{case}");
            let saved = Profile::read(&path).unwrap();
            std::fs::remove_file(path).unwrap();
            assert_eq!(saved.nodes[0].real_ms, 0, "{case}");
            assert_eq!(saved.nodes[1].real_ms, 0, "{case}");
            assert!(!saved.had_saved_delays);
            assert_eq!(app.p.nodes[0].real_ms, 284);
        }
    }
    #[test]
    fn flood_then_delete_while_results_are_queued() {
        let mut app = crate::app::RainApp::load(
            std::env::temp_dir().join(format!("rain-batch-{}.json", std::process::id())),
        );
        let ctx = egui::Context::default();
        let n = 3000;
        let start = Instant::now();
        let data = (0..n)
            .map(|i| format!("socks5://127.0.0.1:{}#🇳🇿 Auckland {i}\n", i + 10000))
            .collect::<String>();
        let batch = parse_share_links(&data, None, "");
        assert_eq!(app.p.add_manual(batch.clone()), n);
        assert_eq!(app.p.add_manual(batch), 0);
        assert_eq!(app.catalog().active, n);
        assert_eq!(app.p.nodes[0].display_name(), "Auckland 0");
        let load = start.elapsed();
        let (tx, rx) = mpsc::channel();
        for (i, node) in app.p.nodes.iter().enumerate() {
            tx.send(Event::Ping(node.id.clone(), (n - i) as i32, false))
                .unwrap();
        }
        drop(tx);
        app.job = Some(Worker {
            kernels: [false, true],
            receiver: rx,
            ping_indices: None,
            cancel: Arc::new(AtomicBool::new(false)),
            total: n,
            done: 0,
            kind: "test",
            scope: String::new(),
        });
        app.poll(&ctx);
        assert_eq!(app.job.as_ref().unwrap().done, 48);
        assert!(
            app.catalog().groups[0].1[..48]
                .iter()
                .copied()
                .eq((0..48).rev())
        );
        app.p.nodes.remove(60);
        app.check_scope();
        assert_eq!(app.catalog().active, n - 1);
        for _ in 0..n {
            if app.job.is_none() {
                break;
            }
            app.poll(&ctx);
        }
        assert!(app.job.is_none());
        assert_eq!(app.logs.len(), 0);
        let order = app.catalog();
        assert!(order.groups[0].1.iter().copied().eq((0..n - 1).rev()));
        for node in &app.p.nodes {
            assert_eq!(node.real_ms, n as i32 - (i32::from(node.port) - 10000));
        }
        println!("3000 parse and duplicate import {load:?}");
    }
}
