//! Network ingress has one owner. Changes are serialized away from the renderer.
//! A live listener alone never counts as a healthy node.
use crate::{
    model::Profile,
    net_guard::{Action, Guard},
    parser::ProxyNode,
    probes::{RouteChecks, RouteFailure},
    relay::DialSample,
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
    Verified(crate::net_guard::Verification),
    // The owner can stay up while the outside path is unreachable. Tag the
    // observation with its private listener, never apply it to a newer route.
    Reachability { probe: u16, issue: Option<String> },
    Problem(String),
    Failed(String),
    Backup { probe: u16, ready: Box<Prepared> },
    Compatible(Box<Prepared>),
}
type LiveRoute = (ProxyNode, &'static str, u16, Profile);

enum Change {
    Set(ModeChange),
    StageRoute(Box<Prepared>, Sender<Result<Prepared, String>>),
    RestoreRoute,
    Switched(Box<LiveRoute>),
    Declined(String),
    Backups(Vec<ProxyNode>),
    Stop,
}
pub struct Session {
    events: Receiver<Event>,
    tx: Sender<Change>,
    stop: Arc<AtomicBool>,
    interrupt: Arc<AtomicBool>,
    worker: Option<JoinHandle<Result<(), String>>>,
    pub active: Modes,
    pub pending: bool,
    // One request per switch. The worker serializes the actual changes and
    // applies each to the owner's latest state, never to a UI snapshot.
    pending_modes: [Option<ModeChange>; 2],
    pub healthy: bool,
    pub(crate) checking_route: bool,
    pub degraded: bool,
    repair_proxy: Arc<AtomicBool>,
    resident: Arc<std::sync::atomic::AtomicU32>,
}
struct PendingBridge {
    config: serde_json::Value,
    ports: Option<crate::relay::BridgePorts>,
}
// Detect failures between the relay and the local engine separately from
// a dead upstream. In the former case a new local failure expedites recheck.
#[derive(Default)]
struct LocalOutage(Option<u64>);
impl LocalOutage {
    fn confirmed(&mut self, before: DialSample, after: DialSample) -> bool {
        let previous = self.0.take();
        if after.connected != before.connected || before.failed == after.failed {
            return false;
        }
        self.0 = Some(after.connected);
        previous == self.0
    }
}
struct Ingress {
    path: PathBuf,
    guard: Option<Guard>,
    target: Option<crate::relay::BridgeTarget>,
    staged: Option<Result<PendingBridge, String>>,
}
impl Ingress {
    fn dials(&self) -> DialSample {
        self.target
            .as_ref()
            .map_or_else(DialSample::default, |t| t.http_dials())
    }
    // Restore Windows here, even if the UI is hidden or has stopped polling.
    // The UI drops the relay only after the owner has had a chance to roll back.
    fn fail_open(&mut self, reason: &str, emit: impl FnOnce(Event)) -> Result<(), String> {
        let result = self.close();
        let message = match &result {
            Ok(()) => format!("{reason}，已解除 Rain 网络接管"),
            Err(e) => format!("{reason}，{e}"),
        };
        emit(Event::Failed(message));
        result
    }
    fn prepare_bridge(
        &self,
        p: &Profile,
        n: &ProxyNode,
        kernel: &str,
        stop: &AtomicBool,
    ) -> Result<PendingBridge, String> {
        let ports = self
            .target
            .as_ref()
            .map(|t| t.bind(stop))
            .transpose()
            .map_err(|_| {
                if stop.load(Ordering::Acquire) {
                    "已取消"
                } else {
                    "无法分配可用的 TUN 本地入口"
                }
            })?;
        let mut bridge = p.session();
        if let Some(entries) = &ports {
            bridge.socks = entries.socks;
            bridge.bridge_port = Some(entries.named);
        }
        let config = Bridge::prepare(&bridge, n, kernel, stop)?;
        Ok(PendingBridge { config, ports })
    }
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
        let pending = if want.tun && !self.modes().tun {
            Some(
                self.staged
                    .take()
                    .unwrap_or_else(|| self.prepare_bridge(p, n, kernel, stop))?,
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
        if let Some(tunnel) = pending {
            guard.open_tunnel(
                tunnel.config,
                RouteChecks::for_profile(p),
                tunnel.ports,
                stop,
            )?;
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

fn check_interval(ready: bool, failures: usize, backups: bool) -> Duration {
    Duration::from_secs(match (ready, failures) {
        (false, _) => 2,
        (true, 0) if backups => 30,
        (true, 0) => 60,
        (true, 1) => 5,
        (true, 2) => 15,
        (true, 3) => 30,
        (true, _) => 60,
    })
}

const ACTIVE_CHECK: Duration = Duration::from_secs(20);
const OUTAGE_BUDGET: Duration = Duration::from_secs(32);

// A failed public connection can also stop working before it reaches
// the relay. Such an outage never increments the local dial counters.
// Keep the original deadline across standby offers until real HTTP works.
#[derive(Default)]
struct Outage {
    deadline: Option<Instant>,
    consecutive: usize,
}
impl Outage {
    fn failed(&mut self, now: Instant, primary_failed: bool, modes: Modes) {
        if !primary_failed || modes == Modes::default() {
            *self = Self::default();
            return;
        }
        self.deadline.get_or_insert(now + OUTAGE_BUDGET);
        self.consecutive = self.consecutive.saturating_add(1);
    }
    fn expired(&self, now: Instant) -> bool {
        self.consecutive >= 2 && self.deadline.is_some_and(|end| now >= end)
    }
}
// Keep the preferred path authoritative for its entire health check. Only
// prepare a local alternative when it fails or is unusually slow. It never
// owns Windows settings. Both workers have returned before we leave here.
fn startup_check<T: Send>(
    stop: &AtomicBool,
    delay: Duration,
    primary: impl FnOnce() -> Result<(), RouteFailure>,
    alternate: impl FnOnce(&AtomicBool) -> Option<T> + Send,
) -> (Result<(), RouteFailure>, Option<T>) {
    let discard = AtomicBool::new(false);
    std::thread::scope(|scope| {
        let (tx, rx) = mpsc::channel();
        let cancel = &discard;
        let prepare = move || {
            match rx.recv_timeout(delay) {
                Ok(false) | Err(mpsc::RecvTimeoutError::Disconnected) => return None,
                _ => {}
            }
            if stop.load(Ordering::Acquire) || cancel.load(Ordering::Acquire) {
                return None;
            }
            alternate(cancel)
        };
        let Ok(worker) = std::thread::Builder::new().spawn_scoped(scope, prepare) else {
            return (primary(), None);
        };
        let result = primary();
        let needed = result.is_err() && !stop.load(Ordering::Acquire);
        discard.store(!needed, Ordering::Release);
        let _ = tx.send(needed);
        while needed && !worker.is_finished() {
            if stop.load(Ordering::Acquire) {
                discard.store(true, Ordering::Release);
                break;
            }
            std::thread::sleep(Duration::from_millis(15));
        }
        let prepared = worker.join().ok().flatten();
        let keep = needed && !stop.load(Ordering::Acquire);
        (result, prepared.filter(|_| keep))
    })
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
        let node = profile.current().unwrap().clone();
        Self::monitor(
            (node, c.name, c.probe, p),
            c.relay.as_ref().map(|r| r.bridge_target()),
            backups(profile),
            path,
            ctx,
            |port, profile, stop| {
                RouteChecks::for_profile(profile).observe_http(
                    port,
                    stop,
                    Instant::now() + Duration::from_secs(8),
                )
            },
            prepare_backup,
        )
    }

    fn monitor(
        (mut n, mut kernel, mut probe, mut p): LiveRoute,
        target: Option<crate::relay::BridgeTarget>,
        mut candidates: Vec<ProxyNode>,
        path: PathBuf,
        ctx: egui::Context,
        health: impl Fn(u16, &Profile, &AtomicBool) -> Result<(), RouteFailure> + Send + Sync + 'static,
        prepare_backup: impl Fn(
            &ProxyNode,
            &Profile,
            &str,
            u16,
            &AtomicBool,
            Option<Instant>,
        ) -> Option<Event>
        + Send
        + 'static,
    ) -> Self {
        let (tx, commands) = mpsc::channel();
        let (out, events) = mpsc::channel();
        let stop = Arc::new(AtomicBool::new(false));
        let cancel = stop.clone();
        let interrupt = Arc::new(AtomicBool::new(false));
        let monitor = interrupt.clone();
        let repair_proxy = Arc::new(AtomicBool::new(p.repair_proxy));
        let repair = repair_proxy.clone();
        let resident = Arc::new(std::sync::atomic::AtomicU32::new(0));
        let memory = resident.clone();
        let worker = std::thread::spawn(move || {
            let emergency = path
                .parent()
                .and_then(|_| crate::recovery::Signal::listen(&path).ok());
            let emit = |event| {
                let _ = out.send(event);
                ctx.request_repaint();
            };
            let mut net = Ingress {
                path,
                target,
                guard: None,
                staged: None,
            };
            let mut ready = false;
            // Wait for the UI to accept or reject one offer, even after startup.
            // A minimized UI must not accumulate additional candidate kernels.
            let mut offer: Option<String> = None;
            // A failed launch is not a change to the user's failover list.
            let mut rejected = Vec::new();
            let initial = Modes::from(&p);
            let mut failures = 0usize;
            let mut startup_alternate = true;
            let mut outage = LocalOutage::default();
            let mut loss = Outage::default();
            let mut degraded = false;
            let mut probe_due = Instant::now();
            let mut proxy_due = Instant::now();
            let mut previous = crate::net_guard::Verification::default();
            let mut last_dials = net.dials();
            let mut confirm_switch = false;
            while !cancel.load(Ordering::Acquire) {
                if emergency.as_ref().is_some_and(|e| e.requested()) {
                    return net.fail_open("收到紧急断开请求", emit);
                }
                if net.modes() == Modes::default() {
                    loss = Outage::default();
                } else if loss.expired(Instant::now()) {
                    return net.fail_open("线路持续不可用，备用切换超时", emit);
                }
                // A failed local HTTP dial can prompt a check before the next
                // periodic one. It cannot by itself drop the active lease.
                let current = net.dials();
                if ready
                    && net.modes().system
                    && current.connected == last_dials.connected
                    && current.failed != last_dials.failed
                {
                    probe_due = Instant::now();
                }
                last_dials = current;
                if offer.is_none()
                    && Instant::now() >= probe_due
                    && !monitor.load(Ordering::Acquire)
                {
                    let before_check = net.dials();
                    let mut check = || {
                        if !ready && initial.tun && net.staged.is_none() {
                            // Do pure preparation while testing the original path. No
                            // routes are touched before the proxy has actually worked.
                            std::thread::scope(|s| {
                                let probe = s.spawn(|| health(p.http, &p, &cancel));
                                net.staged = Some(net.prepare_bridge(&p, &n, kernel, &cancel));
                                probe.join().unwrap_or_else(|_| Err("检测任务中断".into()))
                            })
                        } else if ready {
                            health(p.http, &p, &monitor)
                        } else {
                            health(p.http, &p, &cancel)
                        }
                    };
                    let (checked, fallback) = if !ready && std::mem::take(&mut startup_alternate) {
                        startup_check(
                            &cancel,
                            Duration::from_secs(4),
                            check,
                            |_| -> Option<Prepared> {
                                // The configured engine is authoritative. A slow
                                // public check may not launch a different kernel
                                // in parallel and then offer it as a silent swap.
                                None
                            },
                        )
                    } else {
                        (check(), None)
                    };
                    if cancel.load(Ordering::Acquire) {
                        break;
                    }
                    if emergency.as_ref().is_some_and(|e| e.requested()) {
                        return net.fail_open("收到紧急断开请求", emit);
                    }
                    if ready && monitor.load(Ordering::Acquire) {
                        continue;
                    }
                    match checked {
                        Ok(()) => {
                            failures = 0;
                            outage = LocalOutage::default();
                            loss = Outage::default();
                            rejected.clear();
                            if degraded || confirm_switch {
                                degraded = false;
                                confirm_switch = false;
                                emit(Event::Reachability { probe, issue: None });
                            }
                            if !ready {
                                if let Err(e) = net.apply(initial, &p, &n, kernel, &cancel) {
                                    return net.fail_open(&e, emit);
                                }
                                ready = true;
                                emit(Event::Ready(net.modes()));
                            }
                        }
                        Err(issue) => {
                            let reason = issue.reason;
                            failures = failures.saturating_add(1);
                            let after_check = net.dials();
                            let local_outage =
                                net.modes().system && outage.confirmed(before_check, after_check);
                            loss.failed(Instant::now(), issue.primary_failed, net.modes());
                            if let Some(target) = fallback {
                                offer = Some(n.id.clone());
                                emit(Event::Compatible(Box::new(target)));
                                continue;
                            }
                            if failures >= 2 {
                                let mut next = None;
                                // With split routing, an outage confined to the
                                // direct group cannot be fixed by another node.
                                let try_backups = !ready
                                    || (issue.primary_failed
                                        && (net.modes() == Modes::default()
                                            || loss.consecutive >= 2));
                                for node in candidates.iter().filter(|_| try_backups) {
                                    if rejected.contains(&node.id) || node.id == n.id {
                                        continue;
                                    }
                                    if cancel.load(Ordering::Acquire)
                                        || monitor.load(Ordering::Acquire)
                                        || loss.expired(Instant::now())
                                        || emergency.as_ref().is_some_and(|e| e.requested())
                                    {
                                        break;
                                    }
                                    if let Some(target) = prepare_backup(
                                        node,
                                        &p,
                                        &n.id,
                                        probe,
                                        if ready { &monitor } else { &cancel },
                                        loss.deadline,
                                    ) {
                                        next = Some((node.id.clone(), target));
                                        break;
                                    }
                                    if loss.consecutive >= 2 {
                                        rejected.push(node.id.clone());
                                    }
                                }
                                if ready && monitor.load(Ordering::Acquire) {
                                    failures -= 1;
                                    continue;
                                }
                                if let Some((id, candidate)) = next {
                                    if loss.expired(Instant::now()) {
                                        return net.fail_open("线路持续不可用，备用切换超时", emit);
                                    }
                                    offer = Some(id);
                                    emit(candidate);
                                    // Keep the lease and the bridge alive while the UI
                                    // re-checks whether this candidate is still enabled.
                                    probe_due = Instant::now() + Duration::from_secs(30);
                                    continue;
                                }
                                if !ready {
                                    emit(Event::Failed(format!("{reason}，未启用网络接管")));
                                    break;
                                }
                                if loss.consecutive >= 2 {
                                    let why = if local_outage
                                        && net.dials().connected == after_check.connected
                                    {
                                        "本地 HTTP 入口无法连接内核".to_string()
                                    } else {
                                        format!("线路连续检测失败（{reason}）")
                                    };
                                    return net.fail_open(&why, emit);
                                }
                                if !degraded {
                                    confirm_switch = false;
                                    degraded = true;
                                    emit(Event::Reachability {
                                        probe,
                                        issue: Some(reason),
                                    });
                                }
                            }
                        }
                    }
                    probe_due =
                        Instant::now() + check_interval(ready, failures, !candidates.is_empty());
                    if net.modes() != Modes::default() {
                        probe_due = probe_due.min(Instant::now() + ACTIVE_CHECK);
                        if loss.consecutive == 1 {
                            probe_due = probe_due.min(Instant::now() + Duration::from_secs(3));
                        }
                    }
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
                                Action::Inspect(inspect.then(|| {
                                    loss.consecutive == 0 && repair.load(Ordering::Acquire)
                                })),
                                &cancel,
                            )
                        } else {
                            Ok(())
                        }
                    } else {
                        Err("网络管理意外退出".to_owned())
                    };
                    let verified = if inspect && owner.running() {
                        owner.verification
                    } else {
                        None
                    };
                    if !owner.running() {
                        if cancel.load(Ordering::Acquire) {
                            break;
                        }
                        let reason = owner.stopped_reason();
                        return net.fail_open(&reason, emit);
                    }
                    if net.modes() != before {
                        emit(Event::OwnershipLost(
                            net.modes(),
                            result.err().unwrap_or_else(|| "网络接管已解除".into()),
                        ));
                    } else if let Err(e) = result {
                        emit(Event::Problem(e));
                    }
                    if let Some(mut status) = verified {
                        if status != previous {
                            emit(Event::Verified(status));
                        }
                        if status.system == crate::proxy::Check::Repaired {
                            status.system = crate::proxy::Check::Confirmed;
                        }
                        previous = status;
                    } else if net.guard.is_none() {
                        previous = Default::default();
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
                            let before = net.modes();
                            outage = LocalOutage::default();
                            let wanted = change.apply(before);
                            // A successful check from an earlier local-only session
                            // is no authority to publish a broken HTTP port now.
                            let err = if (wanted.system && !before.system)
                                || (wanted.tun && !before.tun)
                            {
                                health(p.http, &p, &cancel).map_err(|e| e.reason)
                            } else {
                                Ok(())
                            }
                            .and_then(|_| net.apply(wanted, &p, &n, kernel, &cancel))
                            .err();
                            if err.is_none() && wanted != before {
                                if wanted == Modes::default()
                                    || (wanted.system && !before.system)
                                    || (wanted.tun && !before.tun)
                                {
                                    loss = Outage::default();
                                }
                                if wanted != Modes::default() {
                                    probe_due = probe_due.min(Instant::now() + ACTIVE_CHECK);
                                }
                            }
                            emit(Event::Modes(change, net.modes(), err));
                            proxy_due = Instant::now();
                            if !net.modes().system {
                                previous.system = Default::default();
                            }
                            if !net.modes().tun {
                                previous.tun_unverified = false;
                            }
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
                        if loss.consecutive >= 2 && !rejected.contains(&n.id) {
                            rejected.push(n.id.clone());
                        }
                        offer = None;
                        monitor.store(false, Ordering::Release);
                        net.staged = None;
                        (n, kernel, probe, p) = *changed;
                        failures = 0;
                        outage = LocalOutage::default();
                        degraded = false;
                        confirm_switch = ready;
                        // Preparation tested the new engine's ordinary inbound.
                        // The public listener is shared across handoffs. Verify it
                        // with the new target before any initial takeover.
                        probe_due = Instant::now();
                        if !ready {
                            startup_alternate = false;
                            if !rejected.contains(&n.id) {
                                rejected.push(n.id.clone());
                            }
                        }
                    }
                    Ok(Change::Declined(id)) => {
                        if offer.as_ref() == Some(&id) {
                            offer = None;
                            if !ready || loss.consecutive >= 2 {
                                rejected.push(id);
                                probe_due = Instant::now();
                            }
                        }
                    }
                    Ok(Change::Backups(v)) => {
                        rejected.retain(|id| v.iter().any(|b| &b.id == id));
                        if (!ready || loss.consecutive >= 2)
                            && offer
                                .as_ref()
                                .is_some_and(|id| id != &n.id && !v.iter().any(|b| &b.id == id))
                        {
                            offer = None;
                            probe_due = Instant::now();
                        }
                        // Adding backups must not delay an outstanding startup retry.
                        if ready && candidates.is_empty() && !v.is_empty() {
                            probe_due = probe_due.min(Instant::now() + Duration::from_secs(30));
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
            pending_modes: [None; 2],
            healthy: false,
            checking_route: false,
            degraded: false,
            repair_proxy,
            resident,
        }
    }
    pub(crate) fn next_event(&self) -> Option<Event> {
        match self.events.try_recv() {
            Ok(ev) => Some(ev),
            // A live worker holds the only sender. UI-only fixtures have none.
            Err(mpsc::TryRecvError::Disconnected) if self.worker.is_some() => {
                Some(Event::Failed("网络管理任务已中断".into()))
            }
            _ => None,
        }
    }
    pub(crate) fn set_proxy_repair(&self, enabled: bool) {
        self.repair_proxy.store(enabled, Ordering::Release);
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
    pub fn can_toggle(&self, system: bool) -> bool {
        self.pending_modes[system as usize].is_none()
    }
    pub(crate) fn reserves_tun(&self, requested: bool) -> bool {
        // Before Ready the worker may still be opening the requested bridge.
        // Later, a saved preference survives OwnershipLost for the next start.
        self.active.tun || !self.can_toggle(false) || (!self.healthy && requested)
    }
    pub fn ready(&mut self, active: Modes) {
        self.active = active;
        if !self.healthy {
            self.healthy = true;
            // Set commands received before Ready would be ignored by the
            // worker (or interrupt the initial health check). Dispatch now.
            let queued = std::mem::take(&mut self.pending_modes);
            for change in queued.into_iter().flatten() {
                self.send_mode(change);
            }
        }
        self.pending = self.pending_modes.iter().any(Option::is_some);
    }
    pub fn acknowledged(&mut self, change: ModeChange, active: Modes) {
        self.active = active;
        self.pending_modes[matches!(change, ModeChange::System(_)) as usize] = None;
        self.pending = self.pending_modes.iter().any(Option::is_some);
    }
    fn send_mode(&mut self, change: ModeChange) {
        let index = matches!(change, ModeChange::System(_)) as usize;
        if self.healthy {
            self.interrupt.store(true, Ordering::Release);
            if self.tx.send(Change::Set(change)).is_err() {
                return;
            }
        }
        self.pending_modes[index] = Some(change);
        self.pending = true;
    }
    pub fn toggle(&mut self, system: bool, shown: Modes) {
        if !self.can_toggle(system) {
            return;
        }
        let change = if system {
            ModeChange::System(!shown.system)
        } else {
            ModeChange::Tun(!shown.tun)
        };
        self.send_mode(change);
    }
    pub fn refresh(&self, p: &Profile) {
        let _ = self.tx.send(Change::Backups(backups(p)));
    }
    pub(crate) fn declined(&self, id: String) {
        let _ = self.tx.send(Change::Declined(id));
    }
    pub(crate) fn verified(&self) -> bool {
        self.healthy && !self.checking_route
    }
    pub fn switched(&mut self, n: ProxyNode, c: &crate::core::Core, p: &Profile) {
        self.checking_route = self.healthy;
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

fn prepare_backup(
    node: &ProxyNode,
    profile: &Profile,
    from: &str,
    probe: u16,
    stop: &AtomicBool,
    deadline: Option<Instant>,
) -> Option<Event> {
    let engine = crate::engine::Engine::chosen(profile, node).ok()?;
    Prepared::check_until(
        node.clone(),
        profile.session(),
        from.to_owned(),
        Some(engine),
        deadline,
        stop,
    )
    .ok()
    .map(|target| Event::Backup {
        probe,
        ready: Box::new(target),
    })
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
        Self::check_until(node, profile, from, mapping, None, stop)
    }
    fn check_until(
        node: ProxyNode,
        profile: Profile,
        from: String,
        mapping: Option<crate::engine::Engine>,
        deadline: Option<Instant>,
        stop: &AtomicBool,
    ) -> Result<Self, String> {
        // A transport can pass the kernel's syntax check but fail the remote
        // handshake. Try only installed compatible engines, without changing
        // the user's protocol preference for other nodes.
        let normal = Instant::now() + Duration::from_secs(12);
        let until = deadline.map_or(normal, |end| normal.min(end));
        if crate::core::missing_local_proxy(&node) {
            return Err("本机代理端口没有服务".into());
        }
        // Multiple HTTPS requests can share a stalled Hysteria2 transport.
        // For a hopping node a fresh instance can select another allowed
        // remote port without changing the node, its TLS pin or its mapping.
        let hopping = node.has_hop_range();
        let installed = crate::engine::Engine::ordered(&profile, &node)
            .filter(|&engine| {
                mapping.is_none_or(|chosen| chosen == engine)
                    && crate::core::binary(engine.file()).is_file()
            })
            .collect::<Vec<_>>();
        let mut candidates = installed.iter();
        let mut allow_retry = hopping;
        let mut retry = None;
        while let Some(engine) = candidates.next().copied().or_else(|| retry.take()) {
            if stop.load(Ordering::Acquire) || Instant::now() >= until {
                break;
            }
            let now = Instant::now();
            let Ok(core) =
                crate::core::prepare_engine_until(&profile, &node, engine, stop, Some(until))
            else {
                continue;
            };
            // Reserve time for an alternative only if it can represent this
            // node's transport. The final candidate gets the same HTTPS window
            // as a fresh connection, within the original total switch budget.
            let alternative = candidates
                .as_slice()
                .iter()
                .any(|other| other.config(&profile, &node, 1, 2, "check").is_ok());
            let prepared = Instant::now();
            let deadline = if alternative {
                (now + Duration::from_secs(6)).max(prepared + Duration::from_secs(1))
            } else {
                prepared + Duration::from_secs(8)
            }
            .min(until);
            let ok = RouteChecks::for_profile(&profile)
                .http(core.http, stop, deadline)
                .is_ok();
            // On a switch, allow one fresh transport if the first stalled.
            // The first attempt keeps its full window. Startup already has a
            // preferred path in flight and does not need a third attempt.
            if !ok
                && allow_retry
                && engine == crate::engine::Engine::Xray
                && prepared.elapsed() >= Duration::from_secs(4)
                && until.saturating_duration_since(Instant::now()) >= Duration::from_secs(2)
            {
                allow_retry = false;
                retry = Some(engine);
            }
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
#[test]
fn quick_start_does_not_open_a_second_kernel() {
    let stop = AtomicBool::new(false);
    let attempted = AtomicBool::new(false);
    let (result, fallback) = startup_check::<()>(
        &stop,
        Duration::from_secs(20),
        || Ok(()),
        |_| {
            attempted.store(true, Ordering::Release);
            None
        },
    );
    assert!(!attempted.load(Ordering::Acquire));
    assert!(result.is_ok() && fallback.is_none());
}

#[cfg(test)]
#[test]
fn preferred_path_wins_even_if_an_alternative_is_prepared() {
    let stop = AtomicBool::new(false);
    let (tx, rx) = mpsc::channel();
    let (result, fallback) = startup_check(
        &stop,
        Duration::from_millis(10),
        || {
            rx.recv_timeout(Duration::from_secs(2)).unwrap();
            Ok(())
        },
        |_| {
            tx.send(()).unwrap();
            Some(7)
        },
    );
    assert!(result.is_ok() && fallback.is_none());
}

#[cfg(test)]
#[test]
fn slow_primary_can_use_an_already_verified_alternative() {
    let stop = AtomicBool::new(false);
    let (tx, rx) = mpsc::channel();
    let (result, fallback) = startup_check(
        &stop,
        Duration::from_millis(10),
        || {
            rx.recv_timeout(Duration::from_secs(2)).unwrap();
            Err("timeout".into())
        },
        |_| {
            tx.send(()).unwrap();
            Some(7)
        },
    );
    assert!(result.is_err());
    assert_eq!(fallback, Some(7));
}

#[cfg(test)]
#[test]
fn stopping_during_alternative_cancels_the_worker_and_discards_late_success() {
    let stop = AtomicBool::new(false);
    let finished = AtomicBool::new(false);
    let (tx, rx) = mpsc::channel();
    let (result, fallback) = startup_check(
        &stop,
        Duration::from_millis(5),
        || {
            rx.recv_timeout(Duration::from_secs(2)).unwrap();
            stop.store(true, Ordering::Release);
            Err("stopped".into())
        },
        |discard| {
            tx.send(()).unwrap();
            let deadline = Instant::now() + Duration::from_secs(2);
            while !discard.load(Ordering::Acquire) && Instant::now() < deadline {
                std::thread::sleep(Duration::from_millis(1));
            }
            finished.store(discard.load(Ordering::Acquire), Ordering::Release);
            Some(7)
        },
    );
    assert!(finished.load(Ordering::Acquire));
    assert!(result.is_err() && fallback.is_none());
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
            pending_modes: [None; 2],
            healthy: true,
            checking_route: false,
            degraded: false,
            repair_proxy: Default::default(),
            resident: Default::default(),
        }
    }
}

#[cfg(test)]
#[test]
#[ignore = "offline endurance run with simulated network events"]
fn offline_monitor_soak() {
    use crate::app::RainApp;
    let ctx = egui::Context::default();
    let path = std::env::temp_dir().join(format!("rain-soak-{}.json", std::process::id()));
    let mut app = RainApp::load(path.clone());
    let mut total = 0usize;
    let mut accepted = 0usize;
    let mut refused = 0usize;
    let mut last = Modes::default();
    let started = Instant::now();
    for round in 0..600 {
        let (owner, events) = mpsc::channel();
        let (tx, commands) = mpsc::channel();
        let mut session = Session::for_display();
        session.healthy = false;
        session.pending = true;
        session.events = events;
        session.tx = tx;
        app.network = Some(session);
        app.toggle_mode(round % 2 == 0);
        app.toggle_mode(round % 2 != 0);
        owner.send(Event::Ready(last)).unwrap();
        app.poll(&ctx);
        let mut active = last;
        for i in 0..10 {
            if i >= 2 {
                app.toggle_mode(i % 2 == 0);
            }
            let Change::Set(change) = commands.try_recv().unwrap() else {
                panic!()
            };
            if (round + i) % 11 == 0 {
                active = Modes::default();
                owner
                    .send(Event::OwnershipLost(active, "simulated".into()))
                    .unwrap();
            }
            let error = if (round + i) % 7 == 0 {
                // Ownership loss can already have applied a requested
                // disable. The same reply may report the unrelated loss.
                if change.apply(active) == active {
                    last = change.apply(last);
                    accepted += 1;
                    Some("unrelated ownership loss".into())
                } else {
                    refused += 1;
                    Some("rejected".into())
                }
            } else {
                active = change.apply(active);
                last = change.apply(last);
                accepted += 1;
                None
            };
            owner.send(Event::Modes(change, active, error)).unwrap();
            app.poll(&ctx);
            assert_eq!(app.displayed_modes(), active);
            assert_eq!(Modes::from(&app.p), last);
            total += 1;
        }
        assert!(!app.network.as_ref().unwrap().pending);
        app.tick = started.elapsed().as_secs_f64();
        app.save_due(&ctx);
        assert!(app.finish_mapping());
        app.disconnect();
        assert!(app.stopping.take().unwrap().join().unwrap().0.is_ok());
        assert!(owner.send(Event::Ready(active)).is_err());
        assert_eq!(Modes::from(&Profile::read(&path).unwrap()), last);
        assert!(app.logs.len() <= 20);
        if round % 10 == 9 {
            eframe::App::on_exit(&mut app);
            app = RainApp::load(path.clone());
            assert_eq!(app.displayed_modes(), last);
            assert!(app.network.is_none() && app.launching.is_none());
        }
        if round % 60 == 59 {
            println!(
                "rounds={} elapsed={:?} events={total} accepted={accepted} refused={refused}",
                round + 1,
                started.elapsed()
            );
        }
        std::thread::sleep(Duration::from_millis(1000));
    }
    eframe::App::on_exit(&mut app);
    std::fs::remove_file(path).unwrap();
}

#[cfg(test)]
#[test]
#[ignore = "offline: real no-backup monitoring and recovery intervals"]
fn sole_route_recovers_without_reconnecting_or_resetting_modes() {
    let mut node =
        crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "test").remove(0);
    node.proto = "offline".into();
    let calls = std::sync::atomic::AtomicUsize::new(0);
    let start = Instant::now();
    let (tx, rx) = mpsc::channel();
    let mut s = Session::monitor(
        (node, "none", 0, Profile::default()),
        None,
        vec![],
        PathBuf::new(),
        egui::Context::default(),
        move |_, _, _| {
            let i = calls.fetch_add(1, Ordering::SeqCst);
            tx.send((i, start.elapsed())).unwrap();
            if (1..=3).contains(&i) {
                Err("unavailable".into())
            } else {
                Ok(())
            }
        },
        |_, _, _, _, _, _| panic!("no configured backup"),
    );
    let off = Modes::default();
    assert!(
        matches!(s.events.recv_timeout(Duration::from_secs(2)), Ok(Event::Ready(m)) if m == off)
    );
    s.ready(off);
    for (i, limit) in [2, 64, 12, 22, 35].into_iter().enumerate() {
        let (n, elapsed) = rx
            .recv_timeout(Duration::from_secs(limit))
            .expect("missing health check");
        println!("check={n} at={elapsed:?}");
        assert_eq!(i, n);
        if i == 1 {
            assert!(elapsed.as_secs() >= 59);
        }
    }
    // The fake probe sends its timestamp before returning its result. Wait
    // for the monitor to publish both events before cancelling the worker.
    assert!(matches!(
        s.events.recv_timeout(Duration::from_secs(2)),
        Ok(Event::Reachability {
            probe: 0,
            issue: Some(_)
        })
    ));
    assert!(matches!(
        s.events.recv_timeout(Duration::from_secs(2)),
        Ok(Event::Reachability {
            probe: 0,
            issue: None
        })
    ));
    s.stop().unwrap();
    assert!(
        s.events.try_recv().is_err(),
        "report outage and recovery only once"
    );
    assert!(s.healthy && !s.pending && s.active == off);
}

#[cfg(test)]
#[test]
fn refreshing_backups_cannot_postpone_startup_retry() {
    // Unsupported fixture protocol: no candidate can launch a real kernel.
    let mut n = crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "test").remove(0);
    n.proto = "offline".into();
    let backup = n.clone();
    let (start, started) = mpsc::channel();
    let first = AtomicBool::new(true);
    let mut session = Session::monitor(
        (n, "none", 0, Profile::default()),
        None,
        vec![],
        PathBuf::new(),
        egui::Context::default(),
        move |_, _, _| {
            if first.swap(false, Ordering::SeqCst) {
                start.send(()).unwrap();
                Err("first attempt rejected".into())
            } else {
                Ok(())
            }
        },
        prepare_backup,
    );
    started.recv_timeout(Duration::from_secs(2)).unwrap();
    session.tx.send(Change::Backups(vec![backup])).unwrap();
    let result = session.events.recv_timeout(Duration::from_secs(4));
    session.stop().unwrap();
    assert!(matches!(result, Ok(Event::Ready(m)) if m == Modes::default()));
}

#[cfg(test)]
fn startup_with_offered_backup() -> Session {
    let mut node =
        crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "test").remove(0);
    node.proto = "offline".into();
    let mut backup = node.clone();
    backup.id = "withdrawn".into();
    let attempts = std::sync::atomic::AtomicUsize::new(0);
    let session = Session::monitor(
        (node, "none", 0, Profile::default()),
        None,
        vec![backup],
        PathBuf::new(),
        egui::Context::default(),
        move |_, _, _| {
            if attempts.fetch_add(1, Ordering::SeqCst) != 2 {
                Err("unavailable".into())
            } else {
                Ok(())
            }
        },
        |_, _, _, _, _, _| Some(Event::Problem("simulated offer".into())),
    );
    assert!(matches!(
        session.events.recv_timeout(Duration::from_secs(4)),
        Ok(Event::Problem(_))
    ));
    session
}

#[cfg(test)]
#[test]
fn failed_candidates_are_tried_once_without_hiding_the_next_one() {
    let mut node =
        crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "test").remove(0);
    node.proto = "offline".into();
    let mut first = node.clone();
    first.id = "first".into();
    let mut second = node.clone();
    second.id = "second".into();
    let mut session = Session::monitor(
        (node, "none", 0, Profile::default()),
        None,
        vec![first, second],
        PathBuf::new(),
        egui::Context::default(),
        |_, _, _| Err("unavailable".into()),
        |n, _, _, _, _, _| Some(Event::Problem(n.id.clone())),
    );
    for expected in ["first", "second"] {
        let offered = session.events.recv_timeout(Duration::from_secs(4));
        assert!(matches!(offered, Ok(Event::Problem(ref id)) if id == expected));
        session.declined(expected.into());
    }
    let outcome = session.events.recv_timeout(Duration::from_secs(2));
    session.stop().unwrap();
    assert!(matches!(outcome, Ok(Event::Failed(_))));
}

#[cfg(test)]
#[test]
#[ignore = "offline: recovery and two real 30-second monitoring intervals"]
fn rejected_startup_candidate_is_still_eligible_after_recovery() {
    let mut session = startup_with_offered_backup();
    session.declined("withdrawn".into());
    assert!(matches!(
        session.events.recv_timeout(Duration::from_secs(2)),
        Ok(Event::Ready(m)) if m == Modes::default()
    ));
    session.ready(Modes::default());
    let start = Instant::now();
    let next = session.events.recv_timeout(Duration::from_secs(68));
    session.stop().unwrap();
    println!(
        "same standby after recovery: {}, elapsed: {:?}",
        next.is_ok(),
        start.elapsed()
    );
    assert!(matches!(next, Ok(Event::Problem(ref msg)) if msg == "simulated offer"));
}

#[cfg(test)]
#[test]
#[ignore = "offline: three real 30-second inspection intervals with a suspended UI"]
fn single_pending_offer_when_rendering_stops() {
    let mut node =
        crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "test").remove(0);
    node.proto = "offline".into();
    let mut backup = node.clone();
    backup.id = "standby".into();
    let first = AtomicBool::new(true);
    let started = Instant::now();
    let mut session = Session::monitor(
        (node, "none", 0, Profile::default()),
        None,
        vec![backup],
        PathBuf::new(),
        egui::Context::default(),
        move |_, _, _| {
            if first.swap(false, Ordering::SeqCst) {
                Ok(())
            } else {
                Err("unavailable".into())
            }
        },
        |_, _, _, _, _, _| Some(Event::Problem("simulated offer".into())),
    );
    let off = Modes::default();
    assert!(
        matches!(session.events.recv_timeout(Duration::from_secs(2)), Ok(Event::Ready(m)) if m == off)
    );
    session.ready(off);
    assert!(matches!(
        session.events.recv_timeout(Duration::from_secs(68)),
        Ok(Event::Problem(_))
    ));
    println!("first pending offer at {:?}", started.elapsed());
    // Keep the UI suspended for a complete inspection cycle.
    let pending = session.events.recv_timeout(Duration::from_secs(33));
    println!(
        "duplicate offer: {}, elapsed: {:?}",
        pending.is_ok(),
        started.elapsed()
    );
    session.declined("standby".into());
    let resumed = session.events.recv_timeout(Duration::from_secs(3));
    session.stop().unwrap();
    assert!(matches!(pending, Err(mpsc::RecvTimeoutError::Timeout)));
    assert!(
        matches!(resumed, Ok(Event::Problem(_))),
        "monitor did not resume after rejection"
    );
}

#[cfg(test)]
#[test]
fn startup_rejects_only_the_pending_candidate_and_stops_on_exit() {
    let mut session = startup_with_offered_backup();
    session.declined("different".into());
    assert!(matches!(
        session.events.recv_timeout(Duration::from_millis(150)),
        Err(mpsc::RecvTimeoutError::Timeout)
    ));
    session.declined("withdrawn".into());
    let event = session.events.recv_timeout(Duration::from_secs(2));
    session.stop().unwrap();
    assert!(matches!(event, Ok(Event::Ready(m)) if m == Modes::default()));
    let mut pending = startup_with_offered_backup();
    let start = Instant::now();
    pending.stop().unwrap();
    assert!(start.elapsed() < Duration::from_secs(2));
    assert!(matches!(
        pending.events.try_recv(),
        Err(mpsc::TryRecvError::Disconnected)
    ));
}

#[cfg(test)]
#[test]
fn withdrawn_backup_resumes_startup_without_waiting_for_periodic_check() {
    let mut session = startup_with_offered_backup();
    // The subscription withdrew this candidate before the UI could commit it.
    let start = Instant::now();
    session.refresh(&Profile::default());
    let result = session.events.recv_timeout(Duration::from_secs(2));
    session.stop().unwrap();
    println!("resumed after withdrawal: {:?}", start.elapsed());
    assert!(
        matches!(result, Ok(Event::Ready(m)) if m == Modes::default()),
        "no handoff after {:?}",
        start.elapsed()
    );
}

#[cfg(test)]
#[test]
fn settings_click_reaches_the_current_monitor_without_reconnecting() {
    use egui::{Event as Input, Id, Rect, pos2, vec2};
    let ctx = egui::Context::default();
    crate::load_windows_fonts(&ctx);
    let path = std::env::temp_dir().join(format!("rain-repair-{}.json", std::process::id()));
    let mut app = crate::app::RainApp::load(path.clone());
    let session = Session::for_display();
    let inspected = session.repair_proxy.clone();
    app.network = Some(session);
    let frame = |app: &mut crate::app::RainApp, events| {
        app.tick += 1. / 60.;
        let input = egui::RawInput {
            screen_rect: Some(Rect::from_min_size(pos2(0., 0.), vec2(1100., 1000.))),
            time: Some(app.tick),
            events,
            ..Default::default()
        };
        let _ = ctx.run(input, |ctx| {
            egui::CentralPanel::default().show(ctx, |ui| {
                app.settings(ui, &crate::glass::Glass::new(&app.p.optics));
            });
        });
    };
    frame(&mut app, vec![]);
    let pos = ctx
        .data(|d| d.get_temp::<Rect>(Id::new(("test-hit", ("network-setting", 2_usize)))))
        .unwrap()
        .center();
    for value in [true, false] {
        for pressed in [true, false] {
            frame(
                &mut app,
                vec![
                    Input::PointerMoved(pos),
                    Input::PointerButton {
                        pos,
                        button: egui::PointerButton::Primary,
                        pressed,
                        modifiers: Default::default(),
                    },
                ],
            );
        }
        assert_eq!(app.p.repair_proxy, value);
        assert_eq!(inspected.load(Ordering::Acquire), value);
        assert!(app.network.as_ref().unwrap().healthy && app.stopping.is_none());
        app.flush();
        assert_eq!(Profile::read(&path).unwrap().repair_proxy, value);
    }
    std::fs::remove_file(path).unwrap();
}

#[cfg(test)]
#[test]
fn outage_expires_green_sites_and_recovery_probes_once() {
    let ctx = egui::Context::default();
    let server = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let path = std::env::temp_dir().join(format!("rain-health-{}.json", std::process::id()));
    let mut app = crate::app::RainApp::load(path);
    app.readonly = true;
    app.p = Profile {
        route: 1,
        http: 0,
        socks: 0,
        nodes: crate::parser::parse_share_links(
            &format!("socks5://{}#fixture", server.local_addr().unwrap()),
            None,
            "",
        ),
        ..Default::default()
    };
    app.p.normalize();
    let core = crate::core::spawn(&app.p, app.p.current().unwrap()).unwrap();
    let probe = core.probe;
    let pid = core.child.id();
    app.core = Some(core);
    let (send, events) = mpsc::channel();
    let mut session = Session::for_display();
    session.events = events;
    app.network = Some(session);
    app.sites.fill(55);
    let report = |probe, issue| {
        send.send(Event::Reachability { probe, issue }).unwrap();
    };
    report(probe.wrapping_add(1), Some("stale".into()));
    app.poll(&ctx);
    assert!(app.sites.iter().all(|&ms| ms == 55));
    report(probe, Some("offline".into()));
    app.poll(&ctx);
    assert!(app.network.as_ref().unwrap().degraded);
    assert!(
        app.sites.iter().all(|&ms| ms == 0),
        "stale green sites during outage"
    );
    assert!(app.service_job.is_none());
    report(probe, None);
    app.poll(&ctx);
    let worker = app.service_job.as_ref().expect("recheck all sites");
    assert_eq!(worker.total, crate::model::SITES.len());
    let cancellation = worker.cancel.clone();
    report(probe, None);
    app.poll(&ctx);
    assert!(Arc::ptr_eq(
        &cancellation,
        &app.service_job.as_ref().unwrap().cancel
    ));
    assert_eq!(app.core.as_ref().unwrap().child.id(), pid);
    assert!(!app.network.as_ref().unwrap().degraded);
    eframe::App::on_exit(&mut app);
    assert!(cancellation.load(Ordering::Acquire));
    server.set_nonblocking(true).unwrap();
    assert!(server.accept().is_err());
}

#[cfg(test)]
#[test]
fn interrupted_monitor_does_not_leave_connected_ui() {
    let ctx = egui::Context::default();
    let mut app =
        crate::app::RainApp::load(std::env::temp_dir().join("rain-monitor-lost-test.json"));
    let mut session = Session::for_display();
    session.worker = Some(std::thread::spawn(|| Err("unexpected stop".into())));
    app.network = Some(session);
    app.poll(&ctx);
    assert!(app.network.is_none());
    assert!(app.stopping.is_some());
    eframe::App::on_exit(&mut app);
}

#[cfg(test)]
#[test]
fn tun_update_reservation_follows_the_bridge_and_pending_commands() {
    use crate::{
        app::RainApp,
        engine::Engine,
        kernels::{Download, State},
    };
    let ctx = egui::Context::default();
    let path = std::env::temp_dir().join(format!("rain-tun-update-{}.json", std::process::id()));
    let mut app = RainApp::load(path.clone());
    app.p.tun = true;
    app.p.system_proxy = false;
    let off = Modes::default();
    let on = Modes { tun: true, ..off };
    let (owner, events) = mpsc::channel();
    let (tx, commands) = mpsc::channel();
    let mut session = Session::for_display();
    session.events = events;
    session.tx = tx;
    session.healthy = false;
    session.pending = true;
    assert!(session.reserves_tun(true));
    assert!(!session.reserves_tun(false));
    app.network = Some(session);
    let reserved = |a: &RainApp| a.network.as_ref().unwrap().reserves_tun(a.p.tun);
    let report = |a: &mut RainApp, event| {
        owner.send(event).unwrap();
        a.poll(&ctx);
    };
    let command = || match commands.try_recv() {
        Ok(Change::Set(change)) => change,
        _ => panic!("missing mode request"),
    };
    report(&mut app, Event::Ready(on));
    assert!(reserved(&app));
    report(&mut app, Event::OwnershipLost(off, "bridge exited".into()));
    assert!(app.p.tun && app.mode_issue(false).is_some() && !reserved(&app));

    // Another switch cannot make an idle bridge busy. Publication still
    // blocks starting the bridge and a new connection which would require it.
    app.toggle_mode(true);
    let system = command();
    assert!(!reserved(&app));
    let mut install = Download::for_layout(State::Installing);
    install.engine = Engine::SingBox;
    app.download = Some(install);
    assert!(!app.mode_enabled(false) && app.updating_route(Engine::Xray));
    app.toggle_mode(false);
    assert!(commands.try_recv().is_err());
    app.download = None;
    report(&mut app, Event::Modes(system, off, Some("failed".into())));

    app.toggle_mode(false);
    let open = command();
    assert_eq!(open, ModeChange::Tun(true));
    assert!(reserved(&app));
    report(&mut app, Event::Modes(open, off, Some("failed".into())));
    assert!(app.p.tun && !reserved(&app));
    app.toggle_mode(false);
    report(&mut app, Event::Modes(command(), on, None));
    assert!(reserved(&app));
    app.toggle_mode(false);
    let close = command();
    assert_eq!(close, ModeChange::Tun(false));
    report(&mut app, Event::OwnershipLost(off, "closing".into()));
    assert!(reserved(&app));
    report(&mut app, Event::Modes(close, off, None));
    assert!(!app.p.tun && !reserved(&app));

    app.toggle_mode(false);
    assert!(reserved(&app));
    report(&mut app, Event::Modes(command(), on, None));
    assert!(app.p.tun && reserved(&app));
    eframe::App::on_exit(&mut app);
    std::fs::remove_file(path).unwrap();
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
        pending_modes: [None; 2],
        healthy: false,
        checking_route: false,
        degraded: false,
        repair_proxy: Default::default(),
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
    use crate::{net_guard::Verification, proxy::Check};
    for invalid in [Check::Unavailable, Check::DifferentConnection] {
        app.sites[7] = 345;
        app.exit = Some("192.0.2.1".into());
        owner
            .send(Event::Verified(Verification {
                system: invalid,
                tun_unverified: false,
            }))
            .unwrap();
        app.poll(&ctx);
        assert!(app.ingress_warning() && app.mode_issue(true).is_some());
        assert_eq!(app.displayed_modes(), initial);
        assert!(app.exit.is_none() && app.sites == [0; 12]);
        owner.send(Event::Verified(Default::default())).unwrap();
        app.poll(&ctx);
        assert!(!app.ingress_warning());
    }
    let change = click(&mut app, false);
    app.sites[7] = 345;
    owner
        .send(Event::OwnershipLost(neither, "external release".into()))
        .unwrap();
    app.poll(&ctx);
    assert!(app.network.as_ref().unwrap().pending);
    assert_eq!(change.apply(neither), tunnel);
    assert_eq!(app.sites, [0; 12]);
    assert!(app.ingress_warning() && app.network.as_ref().unwrap().healthy);
    assert_eq!(Modes::from(&app.p), initial);
    owner.send(Event::Modes(change, tunnel, None)).unwrap();
    app.poll(&ctx);
    assert_eq!(app.displayed_modes(), tunnel);
    assert_eq!(Modes::from(&app.p), both);
    app.save_due(&ctx);
    assert!(app.finish_mapping());
    assert_eq!(Modes::from(&Profile::read(&path).unwrap()), both);
    // A second click must reach the owner even before the first receipt.
    // A rejected TUN change must not discard the independent proxy request.
    let off = click(&mut app, false);
    assert!(!app.mode_enabled(false) && app.mode_enabled(true));
    let on = click(&mut app, true);
    assert!(!app.mode_enabled(false) && !app.mode_enabled(true));
    owner
        .send(Event::Modes(off, tunnel, Some("rejected".into())))
        .unwrap();
    app.poll(&ctx);
    assert!(app.network.as_ref().unwrap().pending && !app.mode_enabled(true));
    assert_eq!(on.apply(tunnel), both);
    owner.send(Event::Modes(on, both, None)).unwrap();
    app.poll(&ctx);
    assert_eq!(app.displayed_modes(), both);
    assert!(!app.ingress_warning());
    owner
        .send(Event::Verified(Verification {
            system: Check::Confirmed,
            tun_unverified: true,
        }))
        .unwrap();
    app.poll(&ctx);
    assert!(app.mode_issue(false).is_some() && app.mode_issue(true).is_none());
    owner.send(Event::Verified(Default::default())).unwrap();
    app.poll(&ctx);
    assert!(!app.ingress_warning());
    assert!(!app.network.as_ref().unwrap().pending);
    owner
        .send(Event::OwnershipLost(tunnel, "external release".into()))
        .unwrap();
    app.poll(&ctx);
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

#[cfg(test)]
#[test]
fn both_switches_queue_while_connecting_and_acknowledge_independently() {
    for first in [false, true] {
        let mut session = Session::for_display();
        let (tx, commands) = mpsc::channel();
        session.tx = tx;
        session.healthy = false;
        session.pending = true;
        let off = Modes::default();
        session.toggle(first, off);
        session.toggle(!first, off);
        assert!(commands.try_recv().is_err());
        assert!(!session.interrupt.load(Ordering::Acquire));
        session.ready(off);
        for remaining in [true, false] {
            let Change::Set(change) = commands.try_recv().unwrap() else {
                panic!()
            };
            session.acknowledged(change, change.apply(session.active));
            assert_eq!(session.pending, remaining);
        }
        assert_eq!(
            session.active,
            Modes {
                system: true,
                tun: true
            }
        );
        assert!(commands.try_recv().is_err());
    }
}

#[cfg(test)]
#[test]
#[ignore = "loopback: manual change and late standby ready in the same frame"]
fn standby_must_not_undo_a_committed_manual_change() {
    use std::net::TcpListener;
    let ctx = egui::Context::default();
    let path = std::env::temp_dir().join(format!("rain-stale-{}.json", std::process::id()));
    assert!(!path.exists());
    let mut app = crate::app::RainApp::load(path.clone());
    let listener = || TcpListener::bind("127.0.0.1:0").unwrap();
    let (a, b) = (listener(), listener());
    let (http, (socks, udp)) = (listener(), crate::core::socks_slot(0).unwrap());
    app.p = Profile {
        http: http.local_addr().unwrap().port(),
        socks: socks.local_addr().unwrap().port(),
        system_proxy: false,
        tun: false,
        route: 0,
        nodes: crate::parser::parse_share_links(
            &format!(
                "socks5://{}#a\nsocks5://{}#b",
                a.local_addr().unwrap(),
                b.local_addr().unwrap()
            ),
            None,
            "fixture",
        ),
        ..Default::default()
    };
    drop((http, socks, udp));
    let prior = app.p.nodes[0].clone();
    let standby = app.p.nodes[1].clone();
    app.p.selected = Some(prior.id.clone());
    app.p.backups = vec![standby.id.clone()];
    app.p.normalize();
    let stop = AtomicBool::new(false);
    app.core = Some(crate::core::launch(&app.p, &prior, &stop).unwrap());
    let origin = app.core.as_ref().unwrap().probe;
    let (send, events) = mpsc::channel();
    let mut session = Session::for_display();
    session.events = events;
    app.network = Some(session);
    let candidate = |node: &ProxyNode, route| {
        let mut settings = app.p.session();
        settings.route = route;
        Prepared {
            core: crate::core::prepare(&settings, node, &stop).unwrap(),
            from: prior.id.clone(),
            node: node.clone(),
            route,
            mapping: None,
        }
    };
    let delayed = candidate(&standby, 0);
    let manual = candidate(&prior, 1);
    let committed = manual.core.probe;
    assert_ne!(committed, origin);
    let (manual_tx, receiver) = mpsc::channel();
    manual_tx.send(Ok(manual)).unwrap();
    app.switching = Some(Switch {
        receiver,
        next: None,
        cancelled: Default::default(),
        worker: None,
        staged: false,
    });
    send.send(Event::Backup {
        probe: origin,
        ready: Box::new(delayed),
    })
    .unwrap();
    app.poll(&ctx);
    assert_eq!(app.p.route, 1, "late standby undid manual route");
    assert_eq!(app.p.selected.as_ref(), Some(&prior.id));
    assert_eq!(app.core.as_ref().unwrap().probe, committed);
    assert_eq!(app.p.backups, vec![standby.id.clone()]);
    app.flush();
    let saved = Profile::read(&path).unwrap();
    assert_eq!(saved.route, 1);
    assert_eq!(saved.selected, app.p.selected);
    assert_eq!(saved.backups, app.p.backups);
    // Failover for the new path must still work, even for the same standby.
    let valid = Prepared {
        core: crate::core::prepare(&app.p, &standby, &stop).unwrap(),
        from: prior.id.clone(),
        node: standby.clone(),
        route: 1,
        mapping: None,
    };
    let accepted = valid.core.probe;
    send.send(Event::Backup {
        probe: committed,
        ready: Box::new(valid),
    })
    .unwrap();
    app.poll(&ctx);
    assert_eq!(app.p.route, 1);
    assert_eq!(app.p.selected, Some(standby.id));
    assert_eq!(app.p.backups, vec![prior.id]);
    assert_eq!(app.core.as_ref().unwrap().probe, accepted);
    eframe::App::on_exit(&mut app);
    let saved = Profile::read(&path).unwrap();
    assert_eq!(saved.selected, app.p.selected);
    assert_eq!(saved.backups, app.p.backups);
    assert_eq!(saved.route, 1);
    std::fs::remove_file(path).unwrap();
}

#[cfg(test)]
#[test]
fn private_probe_cannot_mark_a_broken_application_path_ready() {
    let mut node = crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
    node.proto = "offline".into();
    let profile = Profile {
        http: 21009,
        socks: 21008,
        route: 1,
        ..Default::default()
    };
    let (tx, rx) = mpsc::channel();
    let mut session = Session::monitor(
        (node, "none", 21010, profile),
        None,
        vec![],
        PathBuf::new(),
        egui::Context::default(),
        move |port, _, _| {
            tx.send(port).unwrap();
            if port == 21010 {
                Ok(())
            } else {
                Err("application path unavailable".into())
            }
        },
        |_, _, _, _, _, _| panic!("no backup configured"),
    );
    let result = session.events.recv_timeout(Duration::from_secs(5));
    session.stop().unwrap();
    let ports = rx.try_iter().collect::<Vec<_>>();
    println!(
        "private=21010 http=21009 socks=21008 requested={ports:?} ready={} failed={}",
        matches!(result, Ok(Event::Ready(_))),
        matches!(result, Ok(Event::Failed(_)))
    );
    assert!(matches!(result, Ok(Event::Failed(_))));
    assert!(ports.contains(&21009));
}

#[cfg(test)]
#[test]
fn a_handoff_must_recheck_the_public_path_before_first_ready() {
    let mut node = crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
    node.proto = "offline".into();
    let next = node.clone();
    let profile = Profile {
        http: 21009,
        socks: 21008,
        route: 1,
        ..Default::default()
    };
    let (tx, rx) = mpsc::channel();
    let mut session = Session::monitor(
        (node, "none", 21010, profile.clone()),
        None,
        vec![],
        PathBuf::new(),
        egui::Context::default(),
        move |port, _, _| {
            tx.send(port).unwrap();
            Err("application path unavailable".into())
        },
        |_, _, _, _, _, _| panic!("no backup configured"),
    );
    let first = rx.recv_timeout(Duration::from_secs(2)).unwrap();
    session
        .tx
        .send(Change::Switched(Box::new((next, "none", 21011, profile))))
        .unwrap();
    let result = session.events.recv_timeout(Duration::from_secs(6));
    session.stop().unwrap();
    let later = rx.try_iter().collect::<Vec<_>>();
    println!(
        "first={first} next_private=21011 http=21009 after_switch={later:?} ready={} failed={}",
        matches!(result, Ok(Event::Ready(_))),
        matches!(result, Ok(Event::Failed(_)))
    );
    assert!(matches!(result, Ok(Event::Failed(_))));
    assert!(later.contains(&21009));
}

#[cfg(test)]
#[test]
fn public_check_precedes_lease_and_active_connection_mismatch_rolls_back() {
    for (works, mismatch) in [(false, false), (true, true), (true, false)] {
        crate::proxy::tests::simulated_profile(mismatch, |journal| {
            let mut n =
                crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
            n.proto = "offline".into();
            let profile = Profile {
                system_proxy: true,
                http: 21009,
                ..Default::default()
            };
            let path = journal.clone();
            let mut s = Session::monitor(
                (n, "none", 21010, profile),
                None,
                vec![],
                journal.clone(),
                egui::Context::default(),
                move |port, _, _| {
                    assert_eq!(port, 21009);
                    assert!(
                        !path.exists(),
                        "Windows lease requested before public health"
                    );
                    if works { Ok(()) } else { Err("broken".into()) }
                },
                |_, _, _, _, _, _| panic!("no backups"),
            );
            let event = s.events.recv_timeout(Duration::from_secs(6)).unwrap();
            let ready = matches!(
                event,
                Event::Ready(Modes {
                    system: true,
                    tun: false
                })
            );
            println!(
                "public={works} active_mismatch={mismatch} ready={ready} journal={}",
                journal.exists()
            );
            assert_eq!(ready, works && !mismatch);
            assert_eq!(journal.exists(), ready);
            if !ready {
                assert!(matches!(event, Event::Failed(_)))
            }
            s.stop().unwrap();
        });
    }
}

#[cfg(test)]
#[test]
fn later_toggle_rechecks_application_path_and_never_publishes_a_dead_port() {
    crate::proxy::tests::simulated_profile(false, |journal| {
        let mut n = crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
        n.proto = "offline".into();
        let first = AtomicBool::new(true);
        let mut s = Session::monitor(
            (
                n,
                "none",
                21010,
                Profile {
                    http: 21009,
                    ..Default::default()
                },
            ),
            None,
            vec![],
            journal.clone(),
            egui::Context::default(),
            move |port, _, _| {
                assert_eq!(port, 21009);
                if first.swap(false, Ordering::AcqRel) {
                    Ok(())
                } else {
                    Err("lost".into())
                }
            },
            |_, _, _, _, _, _| panic!(),
        );
        let off = Modes::default();
        assert!(
            matches!(s.events.recv_timeout(Duration::from_secs(2)),Ok(Event::Ready(m)) if m==off)
        );
        s.ready(off);
        s.toggle(true, off);
        assert!(matches!(s.events.recv_timeout(Duration::from_secs(3)),
            Ok(Event::Modes(ModeChange::System(true),m,Some(reason))) if m==off && reason=="lost"));
        s.stop().unwrap();
        assert!(!journal.exists());
    });
}

#[cfg(test)]
#[test]
fn local_outage_needs_two_new_failures_without_an_intervening_success() {
    let sample = |connected, failed| DialSample { connected, failed };
    let mut failure = LocalOutage::default();
    assert!(!failure.confirmed(sample(0, 0), sample(2, 0)));
    assert!(!failure.confirmed(sample(2, 0), sample(2, 1)));
    assert!(!failure.confirmed(sample(2, 1), sample(2, 1)));
    assert!(!failure.confirmed(sample(2, 1), sample(2, 3)));
    assert!(!failure.confirmed(sample(3, 3), sample(3, 4)));
    assert!(!failure.confirmed(sample(3, 4), sample(4, 5)));
    assert!(!failure.confirmed(sample(4, 5), sample(4, 6)));
    assert!(failure.confirmed(sample(4, 6), sample(4, 8)));
}

#[cfg(test)]
#[test]
fn two_failed_local_dials_end_the_session_after_releasing_the_simulated_lease() {
    use std::sync::{Mutex, atomic::AtomicUsize};
    crate::proxy::tests::simulated_profile(false, |journal| {
        let mut n = crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
        n.proto = "offline".into();
        let (target, refuse) = crate::relay::BridgeTarget::in_memory();
        let refuse = Arc::new(refuse);
        let disconnect = refuse.clone();
        let calls = AtomicUsize::new(0);
        let failures = Arc::new(Mutex::new(Vec::new()));
        let failure_times = failures.clone();
        let initial = Modes {
            system: true,
            tun: false,
        };
        let mut s = Session::monitor(
            (
                n,
                "none",
                21010,
                Profile {
                    http: 21009,
                    system_proxy: true,
                    ..Default::default()
                },
            ),
            Some(target),
            vec![],
            journal.clone(),
            egui::Context::default(),
            move |port, _, _| {
                assert_eq!(port, 21009);
                if calls.fetch_add(1, Ordering::AcqRel) == 0 {
                    return Ok(());
                }
                failure_times.lock().unwrap().push(Instant::now());
                refuse();
                Err("local refusal".into())
            },
            |_, _, _, _, _, _| panic!(),
        );
        assert!(
            matches!(s.events.recv_timeout(Duration::from_secs(3)), Ok(Event::Ready(m)) if m==initial)
        );
        s.ready(initial);
        assert!(journal.is_file());
        let start = Instant::now();
        disconnect();
        loop {
            let elapsed = start.elapsed();
            let e = s
                .events
                .recv_timeout(Duration::from_secs(12).saturating_sub(elapsed))
                .unwrap();
            match e {
                Event::Verified(_) => continue,
                Event::Failed(reason) => {
                    assert!(
                        reason.contains("本地 HTTP 入口")
                            && reason.contains("已解除 Rain 网络接管")
                    );
                    println!(
                        "restored=true local_failures=2 elapsed_ms={}",
                        start.elapsed().as_millis()
                    );
                    break;
                }
                _ => panic!("unexpected response"),
            }
        }
        // A fresh local dial failure must recheck before the normal 5 second
        // backoff. Otherwise a degraded path waits through another full
        // interval before the second failure can release the lease.
        let times = failures.lock().unwrap();
        assert!(times.len() >= 2);
        assert!(times[1].duration_since(times[0]) < Duration::from_secs(3));
        drop(times);
        assert!(!journal.exists());
        s.stop().unwrap();
    });
}

#[cfg(test)]
#[test]
fn live_handoff_rechecks_new_route_without_reopening_a_lease() {
    crate::proxy::tests::simulated_profile(false, |journal| {
        let mut n = crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
        n.proto = "offline".into();
        let next = n.clone();
        let mut profile = Profile {
            route: 0,
            http: 21009,
            system_proxy: true,
            ..Default::default()
        };
        let (tx, rx) = mpsc::channel();
        let mut s = Session::monitor(
            (n, "none", 21010, profile.clone()),
            None,
            vec![],
            journal.clone(),
            egui::Context::default(),
            move |port, p, _| {
                tx.send((port, p.route)).unwrap();
                Ok(())
            },
            |_, _, _, _, _, _| panic!(),
        );
        let active = Modes {
            system: true,
            tun: false,
        };
        assert!(
            matches!(s.events.recv_timeout(Duration::from_secs(3)), Ok(Event::Ready(m)) if m==active)
        );
        assert_eq!(rx.recv().unwrap(), (21009, 0));
        s.ready(active);
        assert!(s.verified());
        let lease = std::fs::read(&journal).unwrap();
        profile.route = 2;
        s.checking_route = true;
        assert!(!s.verified());
        s.tx.send(Change::Switched(Box::new((next, "none", 21011, profile))))
            .unwrap();
        assert_eq!(rx.recv_timeout(Duration::from_secs(3)).unwrap(), (21009, 2));
        loop {
            match s.events.recv_timeout(Duration::from_secs(3)).unwrap() {
                Event::Verified(_) => continue,
                Event::Reachability {
                    probe: 21011,
                    issue: None,
                } => break,
                _ => panic!("unexpected handoff result"),
            }
        }
        assert_eq!(lease, std::fs::read(&journal).unwrap());
        s.stop().unwrap();
    });
}

#[cfg(test)]
mod protection_tests {
    use super::*;
    use crate::proxy::tests::simulated_profile;
    use std::{path::Path, sync::atomic::AtomicUsize};

    fn route(id: &str, probe: u16) -> LiveRoute {
        let mut node =
            crate::parser::parse_share_links("socks5://192.0.2.1:1234", None, "").remove(0);
        node.id = id.to_owned();
        node.proto = "offline".into();
        (
            node,
            "none",
            probe,
            Profile {
                system_proxy: true,
                http: 21009,
                ..Default::default()
            },
        )
    }

    fn observe(
        journal: &Path,
        dial_works: bool,
        failures: impl Fn(usize) -> Result<(), RouteFailure> + Send + Sync + 'static,
        offer: impl Fn(Option<Instant>) -> Option<Event> + Send + 'static,
    ) -> Session {
        let calls = AtomicUsize::new(0);
        let (target, _) = crate::relay::BridgeTarget::in_memory();
        let mut session = Session::monitor(
            route("initial", 21010),
            Some(target.clone()),
            vec![route("backup", 21012).0],
            journal.to_owned(),
            egui::Context::default(),
            move |_, _, _| {
                let i = calls.fetch_add(1, Ordering::SeqCst);
                if i == 0 {
                    return Ok(());
                }
                if dial_works {
                    target.record_local_success();
                }
                failures(i)
            },
            move |_, _, _, _, _, deadline| offer(deadline),
        );
        let active = Modes {
            system: true,
            tun: false,
        };
        assert!(
            matches!(session.events.recv_timeout(Duration::from_secs(4)), Ok(Event::Ready(m)) if m == active)
        );
        session.ready(active);
        assert!(journal.exists());
        // Force the first runtime observation without waiting 20s.
        session
            .tx
            .send(Change::Switched(Box::new(route("live", 21011))))
            .unwrap();
        session
    }

    fn event(session: &Session, seconds: u64) -> Event {
        let start = Instant::now();
        loop {
            let remaining = Duration::from_secs(seconds).saturating_sub(start.elapsed());
            match session.events.recv_timeout(remaining).unwrap() {
                Event::Verified(_) => continue,
                e => return e,
            }
        }
    }

    fn dead(_: usize) -> Result<(), RouteFailure> {
        Err("upstream unreachable".into())
    }
    fn standby(deadline: Option<Instant>) -> Option<Event> {
        assert!(deadline.is_some_and(|d| d > Instant::now()));
        Some(Event::Problem("standby ready".into()))
    }

    #[test]
    fn dead_upstream_or_blackholed_ingress_both_release_without_gui_ack() {
        for dial_works in [true, false] {
            simulated_profile(false, |journal| {
                let mut session = observe(&journal, dial_works, dead, |limit| {
                    assert!(limit.is_some());
                    None
                });
                assert!(
                    matches!(event(&session, 9), Event::Failed(reason) if reason.contains("已解除 Rain 网络接管"))
                );
                assert!(!journal.exists());
                session.stop().unwrap();
            });
        }
    }

    #[test]
    fn transient_loss_and_direct_only_errors_keep_the_healthy_proxy() {
        for direct_only in [true, false] {
            simulated_profile(false, |journal| {
                let mut session = observe(
                    &journal,
                    true,
                    move |i| {
                        if direct_only {
                            Err(RouteFailure {
                                reason: "direct only".into(),
                                primary_failed: false,
                            })
                        } else if i == 1 {
                            dead(i)
                        } else {
                            Ok(())
                        }
                    },
                    |_| panic!("unused standby"),
                );
                assert!(
                    matches!(event(&session, 11), Event::Reachability { issue, .. } if issue.is_some() == direct_only)
                );
                assert!(journal.exists());
                session.stop().unwrap();
            });
        }
    }

    #[test]
    fn backup_must_restore_the_public_path_or_release_the_lease() {
        for accepted in [true, false] {
            simulated_profile(false, |journal| {
                let mut session = observe(
                    &journal,
                    true,
                    move |i| {
                        if accepted && i >= 3 { Ok(()) } else { dead(i) }
                    },
                    standby,
                );
                let lease = std::fs::read(&journal).unwrap();
                assert!(matches!(event(&session, 9), Event::Problem(_)));
                if accepted {
                    session
                        .tx
                        .send(Change::Switched(Box::new(route("backup", 21012))))
                        .unwrap();
                    assert!(matches!(
                        event(&session, 3),
                        Event::Reachability {
                            probe: 21012,
                            issue: None
                        }
                    ));
                    assert_eq!(std::fs::read(&journal).unwrap(), lease);
                } else {
                    session.declined("backup".into());
                    assert!(matches!(event(&session, 5), Event::Failed(_)));
                    assert!(!journal.exists());
                }
                session.stop().unwrap();
            });
        }
    }

    #[test]
    #[ignore = "offline: wait through real standby acceptance deadline"]
    fn suspended_renderer_cannot_leave_a_dead_lease_on_hold() {
        simulated_profile(false, |journal| {
            let mut session = observe(&journal, false, dead, standby);
            let t = Instant::now();
            assert!(matches!(event(&session, 9), Event::Problem(_)));
            assert!(journal.exists());
            assert!(
                matches!(event(&session, 37), Event::Failed(reason) if reason.contains("备用切换超时"))
            );
            assert!(t.elapsed() >= OUTAGE_BUDGET && !journal.exists());
            session.stop().unwrap();
        });
    }
}
