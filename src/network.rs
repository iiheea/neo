//! Network ingress has one owner. Changes are serialized away from the renderer.
//! A live listener alone never counts as a healthy node.
use crate::{
    model::Profile,
    net_guard::{Action, Guard},
    parser::ProxyNode,
    runtime::health,
    tun::Bridge,
};
use std::{
    path::PathBuf,
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc::{self, Receiver, Sender},
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Modes {
    pub system: bool,
    pub tun: bool,
}
impl Modes {
    pub fn from(p: &Profile) -> Self {
        Self {
            system: p.system_proxy,
            tun: p.tun,
        }
    }
}
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ModeChange {
    System(bool),
    Tun(bool),
}
impl ModeChange {
    fn apply(self, mut active: Modes) -> Modes {
        match self {
            Self::System(on) => active.system = on,
            Self::Tun(on) => active.tun = on,
        }
        active
    }
    pub fn save(self, p: &mut Profile) {
        match self {
            Self::System(on) => p.system_proxy = on,
            Self::Tun(on) => p.tun = on,
        }
    }
}
pub enum Event {
    Ready(Modes),
    Modes(ModeChange, Modes, Option<String>),
    // A monitoring update is not a reply to a user command. In particular
    // it must not release a pending toggle or rewrite the preferred mode.
    OwnershipLost(Modes, String),
    Problem(String),
    Failed(String),
    Backup(Box<Prepared>),
    Compatible(Box<Prepared>),
}
enum Change {
    Set(ModeChange),
    StageRoute(Box<Prepared>, Sender<Result<Prepared, String>>),
    RestoreRoute,
    Switched(Box<(ProxyNode, &'static str, u16, Profile)>),
    Backups(Vec<ProxyNode>),
    Stop,
}
pub struct Session {
    pub events: Receiver<Event>,
    tx: Sender<Change>,
    stop: Arc<AtomicBool>,
    interrupt: Arc<AtomicBool>,
    worker: Option<JoinHandle<Result<(), String>>>,
    pub active: Modes,
    pub pending: bool,
    pub healthy: bool,
    resident: Arc<std::sync::atomic::AtomicU32>,
}
struct Ingress {
    path: PathBuf,
    guard: Option<Guard>,
    staged: Option<Result<serde_json::Value, String>>,
}
impl Ingress {
    fn route(&mut self, route: usize, stop: &AtomicBool) -> Result<(), String> {
        self.guard
            .as_mut()
            .filter(|g| g.modes.tun)
            .ok_or("TUN 桥接已停止")?
            .request(Action::Route(route), stop)
    }
    fn modes(&self) -> Modes {
        self.guard.as_ref().map_or_else(Modes::default, |g| g.modes)
    }
    fn close(&mut self) -> Result<(), String> {
        if let Some(mut owner) = self.guard.take() {
            owner.close()
        } else {
            Ok(())
        }
    }
    fn apply(
        &mut self,
        want: Modes,
        p: &Profile,
        n: &ProxyNode,
        kernel: &str,
        stop: &AtomicBool,
    ) -> Result<(), String> {
        if stop.load(Ordering::Acquire) {
            return Err("已取消".into());
        }
        if want == Modes::default() {
            return self.close();
        }
        let cfg = if want.tun && !self.modes().tun {
            Some(
                self.staged
                    .take()
                    .unwrap_or_else(|| Bridge::prepare(p, n, kernel, stop))?,
            )
        } else {
            None
        };
        if stop.load(Ordering::Acquire) {
            return Err("已取消".into());
        }
        if self.guard.is_none() {
            self.guard = Some(Guard::launch(&self.path)?);
        }
        let guard = self.guard.as_mut().unwrap();
        // Establish the incoming mode before releasing the outgoing one.
        if let Some(cfg) = cfg {
            guard.request(Action::Tunnel(Some(cfg)), stop)?;
        }
        if want.system != guard.modes.system {
            guard.request(Action::Proxy(want.system.then_some(p.http)), stop)?;
        }
        if !want.tun && guard.modes.tun {
            guard.request(Action::Tunnel(None), stop)?;
        }
        if guard.modes != want {
            return Err("网络接管状态不符".into());
        }
        Ok(())
    }
}

fn backups(p: &Profile) -> Vec<ProxyNode> {
    p.backups
        .iter()
        .filter_map(|id| p.nodes().find(|n| &n.id == id).cloned())
        .collect()
}
impl Session {
    pub fn start(
        profile: &Profile,
        c: &crate::core::Core,
        path: PathBuf,
        ctx: egui::Context,
    ) -> Self {
        let mut p = profile.session();
        (p.http, p.socks) = (c.http, c.socks);
        let mut candidates = backups(profile);
        let mut n = profile.current().unwrap().clone();
        let mut probe = c.probe;
        let mut kernel = c.name;
        let (tx, commands) = mpsc::channel();
        let (out, events) = mpsc::channel();
        let stop = Arc::new(AtomicBool::new(false));
        let cancel = stop.clone();
        let interrupt = Arc::new(AtomicBool::new(false));
        let monitor = interrupt.clone();
        let resident = Arc::new(std::sync::atomic::AtomicU32::new(0));
        let memory = resident.clone();
        let worker = std::thread::spawn(move || {
            let emit = |event| {
                let _ = out.send(event);
                ctx.request_repaint();
            };
            let mut net = Ingress {
                path,
                guard: None,
                staged: None,
            };
            let mut ready = false;
            let initial = Modes::from(&p);
            let mut failures = 0;
            let mut probe_due = Instant::now();
            let mut proxy_due = Instant::now() + Duration::from_secs(5);
            while !cancel.load(Ordering::Acquire) {
                if (!ready || !candidates.is_empty())
                    && Instant::now() >= probe_due
                    && !monitor.load(Ordering::Acquire)
                {
                    let checked = if !ready && initial.tun && net.staged.is_none() {
                        // Do pure preparation while testing the original path. No
                        // routes are touched before the proxy has actually worked.
                        std::thread::scope(|s| {
                            let probe = s.spawn(|| health(probe, &cancel));
                            net.staged = Some(Bridge::prepare(&p, &n, kernel, &cancel));
                            probe.join().unwrap_or_else(|_| Err("检测任务中断".into()))
                        })
                    } else if ready {
                        health(probe, &monitor)
                    } else {
                        health(probe, &cancel)
                    };
                    match checked {
                        Ok(()) => {
                            failures = 0;
                            if !ready {
                                if let Err(e) = net.apply(initial, &p, &n, kernel, &cancel) {
                                    emit(Event::Failed(e));
                                    break;
                                }
                                ready = true;
                                emit(Event::Ready(net.modes()));
                            }
                        }
                        Err(_) if cancel.load(Ordering::Acquire) => break,
                        Err(_) if ready && monitor.load(Ordering::Acquire) => continue,
                        Err(_) => {
                            failures += 1;
                            if !ready
                                && failures == 1
                                && let Ok(target) = Prepared::compatible(
                                    n.clone(),
                                    p.session(),
                                    n.id.clone(),
                                    None,
                                    Some(kernel),
                                    &cancel,
                                )
                            {
                                emit(Event::Compatible(Box::new(target)));
                                probe_due = Instant::now() + Duration::from_secs(5);
                                continue;
                            }
                            if failures >= 2 {
                                let mut next = None;
                                for node in &candidates {
                                    if cancel.load(Ordering::Acquire)
                                        || monitor.load(Ordering::Acquire)
                                    {
                                        break;
                                    }
                                    if let Ok(target) = Prepared::check(
                                        node.clone(),
                                        p.session(),
                                        n.id.clone(),
                                        None,
                                        if ready { &monitor } else { &cancel },
                                    ) {
                                        next = Some(target);
                                        break;
                                    }
                                }
                                if ready && monitor.load(Ordering::Acquire) {
                                    failures -= 1;
                                    continue;
                                }
                                if let Some(candidate) = next {
                                    emit(Event::Backup(Box::new(candidate)));
                                    // Keep the lease and the bridge alive while the UI
                                    // re-checks whether this candidate is still enabled.
                                    probe_due = Instant::now() + Duration::from_secs(30);
                                    continue;
                                }
                                if !ready {
                                    emit(Event::Failed("节点检测失败，未启用网络接管".into()));
                                    break;
                                }
                                if failures == 2 {
                                    emit(Event::Problem(
                                        "连续两次检测失败，未找到可用备用节点".into(),
                                    ))
                                }
                            }
                        }
                    }
                    probe_due = Instant::now()
                        + Duration::from_secs(if ready && failures >= 2 {
                            300
                        } else if !ready && failures == 1 {
                            2
                        } else if candidates.is_empty() {
                            60
                        } else {
                            30
                        });
                }
                let inspect = Instant::now() >= proxy_due;
                if inspect {
                    proxy_due = Instant::now() + Duration::from_secs(5);
                }
                if let Some(owner) = net.guard.as_mut() {
                    let before = owner.modes;
                    let result = if owner.running() {
                        if inspect || before.tun {
                            owner.request(
                                Action::Inspect(inspect.then_some(p.repair_proxy)),
                                &cancel,
                            )
                        } else {
                            Ok(())
                        }
                    } else {
                        Err("网络管理意外退出".to_owned())
                    };
                    if !owner.running() {
                        let _ = net.close();
                    }
                    if net.modes() != before {
                        emit(Event::OwnershipLost(
                            net.modes(),
                            result.err().unwrap_or_else(|| "网络接管已解除".into()),
                        ));
                    } else if let Err(e) = result {
                        emit(Event::Problem(e));
                    }
                }

                memory.store(
                    net.guard.as_ref().map_or(0., |g| g.private_mib).to_bits(),
                    Ordering::Relaxed,
                );
                match commands.recv_timeout(Duration::from_secs(1)) {
                    Ok(Change::Set(change)) => {
                        monitor.store(false, Ordering::Release);
                        if ready {
                            // An external release may have occurred since the UI click.
                            // Never re-enable the other switch from a stale snapshot.
                            let wanted = change.apply(net.modes());
                            let err = net.apply(wanted, &p, &n, kernel, &cancel).err();
                            emit(Event::Modes(change, net.modes(), err));
                        }
                    }
                    Ok(Change::StageRoute(candidate, reply)) => {
                        monitor.store(false, Ordering::Release);
                        // Do not publish the new kernel or persist a new route
                        // before the live TUN bridge accepts its DNS policy.
                        match net.route(candidate.route, &cancel) {
                            Ok(()) => {
                                if reply.send(Ok(*candidate)).is_err() {
                                    let _ = net.route(p.route, &cancel);
                                }
                            }
                            Err(e) => {
                                if let Err(restore) = net.route(p.route, &cancel) {
                                    emit(Event::Problem(restore));
                                }
                                let _ = reply.send(Err(e));
                            }
                        }
                        ctx.request_repaint();
                    }
                    Ok(Change::RestoreRoute) => {
                        if let Err(e) = net.route(p.route, &cancel) {
                            emit(Event::Problem(e));
                        }
                    }
                    Ok(Change::Switched(changed)) => {
                        monitor.store(false, Ordering::Release);
                        net.staged = None;
                        (n, kernel, probe, p) = *changed;
                        failures = 0;
                        probe_due = Instant::now() + Duration::from_secs(30);
                        if !ready {
                            if let Err(e) = net.apply(initial, &p, &n, kernel, &cancel) {
                                emit(Event::Failed(e));
                                break;
                            }
                            ready = true;
                            emit(Event::Ready(net.modes()));
                        }
                    }
                    Ok(Change::Backups(v)) => {
                        if candidates.is_empty() && !v.is_empty() {
                            probe_due = Instant::now() + Duration::from_secs(30);
                        }
                        candidates = v;
                    }
                    Err(mpsc::RecvTimeoutError::Timeout) => {}
                    _ => break,
                }
            }
            net.close()
        });
        Self {
            events,
            tx,
            stop,
            interrupt,
            worker: Some(worker),
            active: Modes::default(),
            pending: true,
            healthy: false,
            resident,
        }
    }
    pub fn owner_memory(&self) -> f32 {
        f32::from_bits(self.resident.load(Ordering::Relaxed))
    }
    pub fn stage_route(&self, candidate: Prepared) -> Switch {
        let (tx, receiver) = mpsc::channel();
        self.interrupt.store(true, Ordering::Release);
        let _ = self.tx.send(Change::StageRoute(Box::new(candidate), tx));
        Switch {
            receiver,
            next: None,
            cancelled: Arc::new(AtomicBool::new(false)),
            worker: None,
            staged: true,
        }
    }
    pub fn restore_route(&self) {
        let _ = self.tx.send(Change::RestoreRoute);
    }
    pub fn toggle(&mut self, system: bool) {
        let change = if system {
            ModeChange::System(!self.active.system)
        } else {
            ModeChange::Tun(!self.active.tun)
        };
        self.interrupt.store(true, Ordering::Release);
        if self.tx.send(Change::Set(change)).is_ok() {
            self.pending = true
        }
    }
    pub fn refresh(&self, p: &Profile) {
        let _ = self.tx.send(Change::Backups(backups(p)));
    }
    pub fn switched(&self, n: ProxyNode, c: &crate::core::Core, p: &Profile) {
        self.interrupt.store(true, Ordering::Release);
        let mut active = p.session();
        (active.http, active.socks) = (c.http, c.socks);
        let _ = self
            .tx
            .send(Change::Switched(Box::new((n, c.name, c.probe, active))));
    }
    pub fn cancel(&self) {
        if self.stop.swap(true, Ordering::AcqRel) {
            return;
        }
        self.interrupt.store(true, Ordering::Release);
        let _ = self.tx.send(Change::Stop);
    }
    pub fn stop(&mut self) -> Result<(), String> {
        self.cancel();
        if let Some(w) = self.worker.take() {
            w.join().map_err(|_| "网络任务中断")?
        } else {
            Ok(())
        }
    }
}
impl Drop for Session {
    fn drop(&mut self) {
        let _ = self.stop();
    }
}

pub struct Prepared {
    pub core: crate::core::Core,
    pub route: usize,
    pub node: ProxyNode,
    pub from: String,
    pub mapping: Option<crate::engine::Engine>,
}
impl Prepared {
    pub fn check(
        node: ProxyNode,
        profile: Profile,
        from: String,
        mapping: Option<crate::engine::Engine>,
        stop: &AtomicBool,
    ) -> Result<Self, String> {
        Self::compatible(node, profile, from, mapping, None, stop)
    }
    fn compatible(
        node: ProxyNode,
        profile: Profile,
        from: String,
        mapping: Option<crate::engine::Engine>,
        skip: Option<&str>,
        stop: &AtomicBool,
    ) -> Result<Self, String> {
        // A transport can pass the kernel's syntax check but fail the remote
        // handshake. Try only installed compatible engines, without changing
        // the user's protocol preference for other nodes.
        let until = Instant::now() + Duration::from_secs(12);
        if crate::core::missing_local_proxy(&node) {
            return Err("本机代理端口没有服务".into());
        }
        let installed = crate::engine::Engine::ordered(&profile, &node)
            .filter(|&engine| {
                skip != Some(engine.file())
                    && mapping.is_none_or(|chosen| chosen == engine)
                    && crate::core::binary(engine.file()).is_file()
            })
            .collect::<Vec<_>>();
        for (i, &engine) in installed.iter().enumerate() {
            if stop.load(Ordering::Acquire) || Instant::now() >= until {
                break;
            }
            // A cold TLS handshake can exceed four seconds. Give the user's
            // first choice up to six, without extending the overall budget
            // or starving the two installed alternatives (three seconds each).
            let now = Instant::now();
            let remaining = until.saturating_duration_since(now);
            let slice = if i == 0 && installed.len() > 1 {
                remaining / 2
            } else {
                remaining / (installed.len() - i) as u32
            };
            let deadline = now + slice.min(Duration::from_secs(6));
            let Ok(core) = crate::core::prepare_engine(&profile, &node, engine, stop) else {
                continue;
            };
            let deadline = deadline
                .max(Instant::now() + Duration::from_secs(1))
                .min(until);
            let ok = crate::probes::ready_until(core.probe, stop, deadline).is_ok();
            #[cfg(test)]
            if std::env::var_os("RAIN_TRACE_CANDIDATES").is_some() {
                println!(
                    "candidate={} budget_ms={} elapsed_ms={} ok={} cancelled={}",
                    engine.file(),
                    deadline.saturating_duration_since(now).as_millis(),
                    now.elapsed().as_millis(),
                    ok,
                    stop.load(Ordering::Acquire)
                );
            }
            if ok && !stop.load(Ordering::Acquire) {
                return Ok(Self {
                    core,
                    route: profile.route,
                    node,
                    from,
                    mapping,
                });
            }
        }
        Err("未找到通过实际连接检测的内核".into())
    }
}
pub struct PendingEngine {
    pub route: usize,
    pub from: String,
    pub node: ProxyNode,
    pub mapping: Option<crate::engine::Engine>,
    pub expected: crate::engine::Engine,
}
pub struct Switch {
    pub staged: bool,
    pub receiver: Receiver<Result<Prepared, String>>,
    pub next: Option<(ProxyNode, Option<crate::engine::Engine>, usize)>,
    cancelled: Arc<AtomicBool>,
    worker: Option<JoinHandle<()>>,
}
impl Switch {
    pub fn check(
        n: ProxyNode,
        profile: &Profile,
        from: String,
        mapping: Option<crate::engine::Engine>,
        ctx: egui::Context,
    ) -> Self {
        let cancelled = Arc::new(AtomicBool::new(false));
        let stop = cancelled.clone();
        let (tx, receiver) = mpsc::channel();
        let p = profile.session();
        let worker = std::thread::spawn(move || {
            let result = Prepared::check(n, p, from, mapping, &stop);
            let _ = tx.send(result);
            ctx.request_repaint();
        });
        Self {
            receiver,
            staged: false,
            next: None,
            cancelled,
            worker: Some(worker),
        }
    }
    pub fn cancelled(&self) -> bool {
        self.cancelled.load(Ordering::Acquire)
    }
    // Keep just one in-flight check and the latest intent. No join on click.
    pub fn replace(&mut self, next: Option<(ProxyNode, Option<crate::engine::Engine>, usize)>) {
        self.next = next;
        self.cancel();
    }
    pub fn cancel(&self) {
        self.cancelled.store(true, Ordering::Release);
    }
}
impl Drop for Switch {
    fn drop(&mut self) {
        self.cancel();
        if let Some(w) = self.worker.take() {
            let _ = w.join();
        }
    }
}

#[cfg(test)]
impl Session {
    // Render a connected UI without starting an owner, probes, or a real proxy.
    pub(crate) fn for_display() -> Self {
        Self {
            events: mpsc::channel().1,
            tx: mpsc::channel().0,
            stop: Default::default(),
            interrupt: Default::default(),
            worker: None,
            active: Modes::default(),
            pending: false,
            healthy: true,
            resident: Default::default(),
        }
    }
}

#[cfg(test)]
#[test]
fn independent_mode_commands_and_stale_owner_reports() {
    // Control the timing at the Windows owner boundary, without touching the
    // desktop proxy. Use the actual UI commands, event handling and disk writes.
    let ctx = egui::Context::default();
    let path = std::env::temp_dir().join(format!("rain-modes-{}.json", std::process::id()));
    let initial = Modes {
        system: true,
        tun: false,
    };
    let neither = Modes::default();
    let tunnel = Modes {
        system: false,
        tun: true,
    };
    let both = Modes {
        system: true,
        tun: true,
    };
    let mut app = crate::app::RainApp::load(path.clone());
    app.p.system_proxy = true;
    app.p.tun = false;
    app.flush();
    let (owner, events) = mpsc::channel();
    let (tx, commands) = mpsc::channel();
    app.network = Some(Session {
        events,
        tx,
        stop: Default::default(),
        interrupt: Default::default(),
        worker: None,
        active: neither,
        pending: true,
        healthy: false,
        resident: Default::default(),
    });
    assert_eq!(app.displayed_modes(), initial);
    owner.send(Event::Ready(initial)).unwrap();
    app.poll(&ctx);
    let click = |app: &mut crate::app::RainApp, system| {
        app.toggle_mode(system);
        assert!(app.network.as_ref().unwrap().pending);
        let Change::Set(change) = commands.try_recv().unwrap() else {
            panic!("unexpected command")
        };
        change
    };
    let change = click(&mut app, false);
    owner
        .send(Event::OwnershipLost(neither, "external release".into()))
        .unwrap();
    app.poll(&ctx);
    assert!(app.network.as_ref().unwrap().pending);
    assert_eq!(change.apply(neither), tunnel);
    assert_eq!(Modes::from(&app.p), initial);
    owner.send(Event::Modes(change, tunnel, None)).unwrap();
    app.poll(&ctx);
    assert_eq!(app.displayed_modes(), tunnel);
    assert_eq!(Modes::from(&app.p), both);
    app.save_due(&ctx);
    assert!(app.finish_mapping());
    assert_eq!(Modes::from(&Profile::read(&path).unwrap()), both);
    let change = click(&mut app, false);
    owner
        .send(Event::Modes(change, tunnel, Some("rejected".into())))
        .unwrap();
    app.poll(&ctx);
    assert_eq!(app.displayed_modes(), tunnel);
    assert_eq!(Modes::from(&app.p), both);
    for (system, expected) in [
        (true, both),
        (false, initial),
        (true, neither),
        (false, tunnel),
    ] {
        let change = click(&mut app, system);
        assert_eq!(change.apply(app.displayed_modes()), expected);
        owner.send(Event::Modes(change, expected, None)).unwrap();
        app.poll(&ctx);
        assert!(app.network.as_ref().unwrap().healthy);
        assert!(app.stopping.is_none() && app.launching.is_none());
        assert_eq!(app.displayed_modes(), expected);
        assert_eq!(Modes::from(&app.p), expected);
    }
    let change = click(&mut app, true);
    owner.send(Event::Modes(change, both, None)).unwrap();
    app.disconnect();
    eframe::App::on_exit(&mut app);
    let reopened = crate::app::RainApp::load(path.clone());
    assert_eq!(reopened.displayed_modes(), tunnel);
    assert!(reopened.network.is_none() && reopened.launching.is_none());
    std::fs::remove_file(path).unwrap();
}
