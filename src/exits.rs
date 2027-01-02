//! Node-page observations never share a receiver or port with the live exit.
use crate::{
    app::{Dialog, RainApp},
    glass::*,
    model::Profile,
    pages::badge_width,
    parser::{ProxyNode, fingerprint},
    runtime::Job,
    scroll::{Edges, SoftScroll},
};
use egui::*;
use std::sync::atomic::Ordering;
use std::time::{Duration, Instant};

const EXIT_TTL: Duration = Duration::from_secs(15 * 60);
pub(crate) const SITE_TTL: Duration = Duration::from_secs(120);
const SITE_COUNT: usize = crate::model::SITES.len();

mod cache;
const MAX_PATHS: usize = 32;

// Only short-lived exits survive a clean shutdown. Site results stay in RAM.
// A name, country flag or recycled listener port alone cannot identify a path.
#[derive(serde::Serialize, serde::Deserialize)]
struct ExitRecord {
    measured_ms: u64,
    ip: String,
    country: String,
}
#[derive(Default)]
pub(crate) struct LiveCache(std::collections::VecDeque<Observation>);
struct Observation {
    key: [u8; 32],
    exit: Option<(Instant, ExitRecord)>,
    sites: [Option<(Instant, i32)>; SITE_COUNT],
}
impl LiveCache {
    pub fn select(&mut self, p: &Profile, engine: &str, now: Instant) -> Option<(String, String)> {
        use sha2::{Digest, Sha256};
        let Some(node) = p.current() else {
            self.0.clear();
            return None;
        };
        let mut hash = Sha256::new();
        for field in [
            &node.id[..],
            &node.link,
            &node.proto,
            &node.server,
            engine,
            &p.dns,
        ] {
            hash.update(field.len().to_le_bytes());
            hash.update(field.as_bytes());
        }
        hash.update(node.port.to_le_bytes());
        let (china, rules) = p.routing();
        hash.update([
            p.route as u8,
            china as u8,
            p.system_proxy as u8,
            p.tun as u8,
        ]);
        for (host, path) in rules {
            hash.update(host.len().to_le_bytes());
            hash.update(host.as_bytes());
            hash.update([*path as u8]);
        }
        let key = hash.finalize().into();
        self.0.retain_mut(|o| {
            if o.exit
                .as_ref()
                .is_some_and(|(at, _)| now.saturating_duration_since(*at) >= EXIT_TTL)
            {
                o.exit = None;
            }
            for site in &mut o.sites {
                if site.is_some_and(|(at, _)| now.saturating_duration_since(at) >= SITE_TTL) {
                    *site = None;
                }
            }
            o.exit.is_some() || o.sites.iter().any(Option::is_some)
        });
        let entry = self
            .0
            .iter()
            .position(|o| o.key == key)
            .and_then(|i| self.0.remove(i))
            .unwrap_or(Observation {
                key,
                exit: None,
                sites: [None; SITE_COUNT],
            });
        let hit = entry
            .exit
            .as_ref()
            .map(|(_, sample)| (sample.ip.clone(), sample.country.clone()));
        self.0.push_front(entry);
        self.0.truncate(MAX_PATHS);
        hit
    }
    pub fn remember_exit(&mut self, now: Instant, ip: &str, country: &str) {
        if let Some(o) = self.0.front_mut() {
            o.exit = Some((
                now,
                ExitRecord {
                    measured_ms: cache::wall_ms(),
                    ip: ip.into(),
                    country: country.into(),
                },
            ));
        }
    }
    pub fn forget_exit(&mut self) {
        if let Some(o) = self.0.front_mut() {
            o.exit = None;
        }
    }
    pub fn forget_sites(&mut self) {
        if let Some(o) = self.0.front_mut() {
            o.sites = [None; SITE_COUNT];
        }
    }
    pub fn observed(&self) -> [Option<Instant>; SITE_COUNT] {
        self.0
            .front()
            .map_or([None; SITE_COUNT], |o| o.sites.map(|v| v.map(|(at, _)| at)))
    }
    pub fn sites(&self) -> [i32; SITE_COUNT] {
        self.0.front().map_or([0; SITE_COUNT], |o| {
            o.sites.map(|v| v.map_or(0, |(_, ms)| ms))
        })
    }
    pub fn remember_site(&mut self, i: usize, ms: i32, now: Instant) {
        if let Some(o) = self.0.front_mut() {
            o.sites[i] = (ms > 0).then_some((now, ms));
        }
    }
}

#[derive(Default)]
pub(crate) struct Batch {
    rows: Vec<Slot>,
    // Keep one result per node when moving between filters. Never persist IPs.
    hidden: std::collections::HashMap<String, Slot>,
    // Worker events index just the requested subset, not the visible rows.
    requests: Vec<usize>,
    completed: usize,
    changed: bool,
}
struct Slot {
    index: usize,
    id: String,
    source: Option<String>,
    link: u64,
    result: Outcome,
    queued: bool,
}
enum Outcome {
    Pending,
    Stopped,
    Failed,
    Saved,
    Measured(String, String),
}
fn saved_code(n: &ProxyNode) -> Option<&'static str> {
    n.exit
        .confirmed
        .then(|| crate::regions::lookup(&n.exit.country_code))
        .flatten()
        .map(|r| r.0)
}
impl Slot {
    fn new(index: usize, n: &ProxyNode) -> Self {
        Self {
            index,
            id: n.id.clone(),
            source: n.src_id.clone(),
            link: fingerprint(&n.link),
            result: Outcome::Pending,
            queued: false,
        }
    }
    fn matches(&self, n: &ProxyNode) -> bool {
        n.id == self.id && n.src_id == self.source && fingerprint(&n.link) == self.link
    }
    fn valid(&self, p: &Profile) -> bool {
        p.nodes
            .get(self.index)
            .is_some_and(|n| self.matches(n) && p.visible(n))
    }
    fn sync_saved(&mut self, n: &ProxyNode) {
        // A successful live lookup may have corrected an older batch.
        if let Some(code) = saved_code(n) {
            if !matches!(&self.result, Outcome::Measured(_, old) if old.eq_ignore_ascii_case(code))
            {
                self.result = Outcome::Saved;
            }
        } else if matches!(self.result, Outcome::Saved) {
            self.result = Outcome::Pending;
        }
    }
}
impl Batch {
    fn prepare(&mut self, p: &Profile, indices: &[usize], refresh: bool) {
        for slot in self.rows.drain(..) {
            self.hidden.insert(slot.id.clone(), slot);
        }
        self.completed = 0;
        self.requests.clear();
        for &i in indices {
            let n = &p.nodes[i];
            let previous = self.hidden.remove(&n.id).filter(|s| s.matches(n));
            let mut slot = previous.unwrap_or_else(|| Slot::new(i, n));
            slot.index = i;
            slot.sync_saved(n);
            slot.queued = refresh || matches!(slot.result, Outcome::Pending);
            if slot.queued {
                self.requests.push(self.rows.len());
            } else if !matches!(slot.result, Outcome::Stopped) {
                self.completed += 1;
            }
            self.rows.push(slot);
        }
    }

    pub(crate) fn receive(
        &mut self,
        p: &mut Profile,
        request: usize,
        result: Option<(String, String)>,
    ) {
        let Some(slot) = self
            .requests
            .get(request)
            .and_then(|&row| self.rows.get_mut(row))
        else {
            return;
        };
        if !slot.queued || !slot.valid(p) {
            return;
        }
        slot.queued = false;
        slot.result = match result {
            Some((ip, country)) => {
                self.changed |= Profile::record_exit(&mut p.nodes[slot.index], &country);
                Outcome::Measured(ip, country)
            }
            None => Outcome::Failed,
        };
        self.completed += 1;
    }
}

impl RainApp {
    fn exit_worker(&self) -> Option<&crate::runtime::Worker> {
        self.job.as_ref().filter(|w| w.kind == "node-exits")
    }
    pub(crate) fn finish_batch(&mut self) {
        self.dirty |= std::mem::take(&mut self.batch.changed);
        for &row in &self.batch.requests {
            let slot = &mut self.batch.rows[row];
            if slot.queued && matches!(slot.result, Outcome::Pending) {
                slot.result = Outcome::Stopped;
            }
            slot.queued = false;
        }
        self.batch.requests.clear();
    }
    pub(crate) fn invalidate_batch(&mut self) {
        self.batch.hidden.retain(|_, slot| slot.valid(&self.p));
        if self.batch.rows.iter().all(|slot| slot.valid(&self.p)) {
            return;
        }
        if let Some(w) = self.exit_worker() {
            w.cancel.store(true, Ordering::Release);
        }
        self.finish_batch();
        for slot in self.batch.rows.drain(..).filter(|s| s.valid(&self.p)) {
            self.batch.hidden.insert(slot.id.clone(), slot);
        }
        self.batch.requests.clear();
        self.batch.completed = 0;
    }
    pub(crate) fn show_node_exits(&mut self, ui: &Ui) {
        if self.exit_worker().is_none() {
            let indices = self.exit_indices();
            if indices.is_empty() {
                self.notice("当前范围没有节点", true);
                return;
            }
            self.request_exits(ui, &indices, false);
        }
        self.open(Dialog::Exit);
    }
    fn request_exits(&mut self, ui: &Ui, indices: &[usize], refresh: bool) {
        self.batch.prepare(&self.p, indices, refresh);
        if self.batch.requests.is_empty() {
            return;
        }
        let nodes = self
            .batch
            .requests
            .iter()
            .map(|&row| self.p.nodes[self.batch.rows[row].index].clone())
            .collect();
        self.start(ui, Job::NodeExits(nodes, Box::new(self.p.session())));
        if self.exit_worker().is_none() {
            // A busy download or a ping job did not actually start a scan.
            self.batch.prepare(&self.p, indices, false);
        }
    }
    fn recheck_exits(&mut self, ui: &Ui) {
        if self.job.is_some() {
            self.notice("已有任务进行中", true);
            return;
        }
        let indices = self.exit_indices();
        if indices.is_empty() {
            self.notice("当前范围没有节点", true);
            return;
        }
        self.request_exits(ui, &indices, true);
    }
    fn exit_indices(&mut self) -> Vec<usize> {
        self.catalog()
            .groups
            .iter()
            .flat_map(|(_, ids)| ids)
            .copied()
            .filter(|&i| self.matches(&self.p.nodes[i]))
            .collect()
    }

    pub(crate) fn exit_sheet(&mut self, ui: &mut Ui, g: &Glass) -> Option<Edges> {
        let total = self.batch.rows.len();
        if total == 0 {
            let line = row(ui, 54.);
            g.mid(ui, line, "当前范围没有节点", g.muted);
            return None;
        }
        let worker = self.exit_worker();
        let stopping = worker.is_some_and(|w| w.cancel.load(Ordering::Acquire));
        let running = worker.is_some() && !stopping;
        let active = worker
            .and_then(|w| self.batch.requests.get(w.done))
            .copied();
        let gap = ui.spacing().item_spacing.y;
        let pitch = 54. + gap;
        let available = (ui.ctx().screen_rect().height() - 158.).max(pitch);
        let count = ((available / pitch).floor() as usize)
            .clamp(1, 7)
            .min(total);
        let height = count as f32 * pitch - gap;
        ui.spacing_mut().scroll.floating = false;
        ui.spacing_mut().scroll.bar_width = 5.;
        let edges = ScrollArea::vertical()
            .id_salt("exit-nodes")
            .min_scrolled_height(height)
            .max_height(height)
            .auto_shrink([false, false])
            .soft_rows(ui, 54., total, |ui, range| {
                for i in range {
                    let slot = &self.batch.rows[i];
                    let line = row(ui, 54.);
                    let Some(n) = self.p.nodes.get(slot.index).filter(|n| n.id == slot.id) else {
                        continue;
                    };
                    let width = line.width();
                    let split = (width * 0.48).min(220.);
                    g.inset(ui, line, 12.);
                    let name = at(line, 12., 5., split - 23., 23.);
                    fit_font(
                        ui,
                        name,
                        n.display_name(),
                        semibold(14.),
                        g.ink,
                        Align2::LEFT_CENTER,
                    );
                    let source = if n.src_id.is_none() {
                        "手动节点"
                    } else {
                        &n.src_name
                    };
                    fit(
                        ui,
                        at(line, 12., 29., split - 23., 18.),
                        source,
                        12.,
                        g.muted,
                        Align2::LEFT_CENTER,
                    );
                    ui.interact(
                        at(line, 0., 0., split, 54.),
                        ui.id().with(("node-exit-name", i)),
                        Sense::hover(),
                    )
                    .on_hover_ui(|ui| {
                        crate::pages::address_tip(
                            ui,
                            format!("{}\n{}", n.connection_details(), source),
                        );
                    });

                    let right_w = width - split - 12.;
                    let observation = match &slot.result {
                        Outcome::Measured(ip, code) => Some((code.as_str(), Some(ip))),
                        Outcome::Saved => saved_code(n).map(|code| (code, None)),
                        _ => None,
                    };
                    if let Some((code, ip)) = observation {
                        let region = crate::regions::lookup(code)
                            .map_or("地区未确认", |(_, name)| name);
                        let label = right(
                            line,
                            12.,
                            if ip.is_some() { 5. } else { 15.5 },
                            right_w,
                            23.,
                        );
                        let text_width = badge_width(ui, region, semibold(14.));
                        if text_width + 28. <= label.width() {
                            crate::icons::paint_flag(
                                ui.painter(),
                                right(label, text_width + 7., 5., 19., 13.),
                                code,
                            );
                        }
                        fit_font(
                            ui,
                            label,
                            region,
                            semibold(14.),
                            g.ink,
                            Align2::RIGHT_CENTER,
                        );
                        let Some(ip) = ip else { continue };
                        let addr = right(line, 12., 29., right_w, 18.);
                        fit_font(ui, addr, ip, mono(12.), g.muted, Align2::RIGHT_CENTER);
                        ui.interact(addr, ui.id().with(("exit-ip", i)), Sense::hover())
                            .on_hover_ui(|ui| {
                                crate::pages::address_tip(ui, crate::pages::exit_address_text(ip));
                            });
                    } else {
                        let (text, color) = match slot.result {
                            Outcome::Failed => ("检测失败", latency(-1)),
                            _ if !running || !slot.queued => ("未检测", g.muted),
                            _ if Some(i) == active => ("检测中", g.blue),
                            _ => ("等待检测", g.muted),
                        };
                        fit_font(
                            ui,
                            right(line, 12., 0., right_w, 54.),
                            text,
                            semibold(13.),
                            color,
                            Align2::RIGHT_CENTER,
                        );
                    }
                }
            });

        let bar = row(ui, 34.);
        let state = if stopping {
            "停止中"
        } else if running {
            "检测中"
        } else if self.batch.completed < total {
            "已停止"
        } else {
            "已完成"
        };
        let progress = format!("{state}  {} / {total}", self.batch.completed);
        fit_font(
            ui,
            at(bar, 0., 0., bar.width() - 130., 34.),
            &progress,
            semibold(13.),
            g.ink,
            Align2::LEFT_CENTER,
        );
        let target = right(bar, 0., 0., 116., 34.);
        let text = if stopping {
            "停止中"
        } else if running {
            "停止检测"
        } else {
            "重新检测"
        };
        if g.button(ui, "exit-go", target, text, true) && !stopping {
            if let Some(w) = worker {
                w.cancel.store(true, Ordering::Release);
            } else {
                self.recheck_exits(ui);
            }
        }
        Some(edges)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::{model::Subscription, parser::parse_share_links};

    fn fixture() -> RainApp {
        let mut app = RainApp::load(
            std::env::temp_dir().join(format!("rain-exit-test-{}-unused.json", std::process::id())),
        );
        app.p = Profile::default();
        app.p.node_scope = Some(String::new());
        for (tag, on, port) in [("a", true, 38001), ("b", false, 38002), ("c", true, 38003)] {
            app.p.subs.push(Subscription {
                id: tag.into(),
                name: tag.into(),
                enabled: on,
                updated: 0,
                attempted: 0,
                partial: false,
                usage: Default::default(),
                url: String::new(),
            });
            app.p.nodes.extend(parse_share_links(
                &format!("socks5://127.0.0.1:{port}#duplicate"),
                Some(tag.into()),
                tag,
            ));
        }
        app.p.nodes.extend(parse_share_links(
            "socks5://127.0.0.1:38004#duplicate",
            None,
            "",
        ));
        app.p.normalize();
        app.p.nodes[0].real_ms = 950;
        app.p.nodes[2].real_ms = -1;
        app.p.tcp_only = true;
        app
    }
    fn snapshot(app: &mut RainApp) {
        let indices = app.exit_indices();
        app.batch.prepare(&app.p, &indices, false);
    }
    #[test]
    fn live_samples_expire_without_refreshing_on_cache_hits() {
        let mut app = fixture();
        let p = &mut app.p;
        p.selected = Some(p.nodes[0].id.clone());
        let now = Instant::now();
        let mut cache = LiveCache::default();
        assert!(cache.select(p, "sing-box", now).is_none());
        cache.remember_exit(now, "192.0.2.1", "FR");
        cache.remember_site(1, 42, now);
        cache.remember_site(2, -1, now);
        assert_eq!(cache.sites()[1], 42);
        assert_eq!(cache.sites()[2], 0);
        assert_eq!(cache.observed()[1], Some(now));
        assert!(cache.select(p, "xray", now).is_none());
        p.route = 1;
        assert!(cache.select(p, "sing-box", now).is_none());
        p.route = 0;
        p.selected = Some(p.nodes[2].id.clone());
        assert!(cache.select(p, "sing-box", now).is_none());
        p.selected = Some(p.nodes[0].id.clone());
        assert_eq!(
            cache.select(p, "sing-box", now + SITE_TTL).unwrap().0,
            "192.0.2.1"
        );
        assert_eq!(cache.sites(), [0; SITE_COUNT]);
        assert!(cache.select(p, "sing-box", now + EXIT_TTL).is_none());
        cache.remember_exit(now + EXIT_TTL, "192.0.2.2", "US");
        p.nodes[0].link.push_str("#changed");
        assert!(cache.select(p, "sing-box", now + EXIT_TTL).is_none());
        assert!(!serde_json::to_string(p).unwrap().contains("192.0.2."));
    }
    #[test]
    fn loopback_exit_checks_only_skip_unused_ports() {
        let service = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = service.local_addr().unwrap();
        let n = parse_share_links(&format!("socks5://{addr}"), None, "").remove(0);
        assert!(!crate::core::missing_local_proxy(&n));
        drop(service);
        assert!(crate::core::missing_local_proxy(&n));
    }
    #[test]
    fn batch_filters_and_does_not_use_tcp_or_selected_only() {
        let mut a = fixture();
        assert_eq!(a.exit_indices(), [0, 2, 3]);
        let job = Job::NodeExits(a.p.nodes().cloned().collect(), Box::new(a.p.session()));
        assert_eq!(job.kernels(), [true; crate::engine::Engine::ALL.len()]);
        for (filter, index) in [(1, 0), (2, 2), (3, 3)] {
            a.p.node_filter = filter;
            assert_eq!(a.exit_indices(), [index]);
        }
        a.p.node_filter = 0;
        a.p.node_scope = Some("manual".into());
        assert_eq!(a.exit_indices(), [3]);
        a.p.node_scope = Some("c".into());
        assert_eq!(a.exit_indices(), [2]);
        a.p.node_filter = 1;
        assert!(a.exit_indices().is_empty());
        a.p.node_filter = 0;
        a.p.node_scope = Some("b".into());
        assert!(a.exit_indices().is_empty());
    }

    #[test]
    fn results_follow_their_nodes_without_clobbering_the_live_exit() {
        let mut a = fixture();
        let selected = a.p.selected.clone();
        a.exit = Some("current".into());
        a.country = "FR".into();
        snapshot(&mut a);
        a.batch
            .receive(&mut a.p, 1, Some(("2001:db8::1".into(), "NZ".into())));
        a.batch
            .receive(&mut a.p, 2, Some(("203.0.113.2".into(), "—".into())));
        a.batch.receive(&mut a.p, 0, None);
        a.batch
            .receive(&mut a.p, 1, Some(("203.0.113.3".into(), "HK".into())));
        assert_eq!(a.batch.completed, 3);
        assert_eq!(a.p.nodes[2].display_flag(), "nz");
        assert!(a.p.nodes[2].exit.ip.is_empty());
        assert!(a.p.nodes[2].exit.confirmed);
        for i in [0, 1, 3] {
            assert!(!a.p.nodes[i].exit.confirmed);
        }
        assert!(matches!(a.batch.rows[0].result, Outcome::Failed));
        assert_eq!(a.p.selected, selected);
        assert_eq!(a.exit.as_deref(), Some("current"));
        assert_eq!(a.country, "FR");
        assert!(!a.dirty);
        a.finish_batch();
        assert!(a.dirty);
        assert!(!a.batch.changed);
    }

    #[test]
    fn saved_regions_open_without_a_worker_including_after_restart() {
        let mut a = fixture();
        for i in a.exit_indices() {
            assert!(Profile::record_exit(&mut a.p.nodes[i], "NZ"));
        }
        let path =
            std::env::temp_dir().join(format!("rain-exit-saved-{}.json", std::process::id()));
        a.p.save(&path).unwrap();
        let mut reopened = RainApp::load(path.clone());
        std::fs::remove_file(path).unwrap();
        let ctx = egui::Context::default();
        for app in [&mut a, &mut reopened] {
            for scope in ["", "c", "manual", "", ""] {
                app.p.node_scope = Some(scope.into());
                let _ = ctx.run(Default::default(), |ctx| {
                    egui::CentralPanel::default().show(ctx, |ui| app.show_node_exits(ui));
                });
                assert!(app.job.is_none() && app.batch.requests.is_empty());
                assert_eq!(app.dialog, Some(Dialog::Exit));
                assert_eq!(app.batch.completed, if scope.is_empty() { 3 } else { 1 });
                assert!(
                    app.batch
                        .rows
                        .iter()
                        .all(|s| matches!(s.result, Outcome::Saved))
                );
                app.dialog = None;
            }
        }
    }

    #[test]
    fn cached_rows_do_not_shift_partial_results_and_force_is_explicit() {
        let mut a = fixture();
        Profile::record_exit(&mut a.p.nodes[0], "JP");
        Profile::record_exit(&mut a.p.nodes[3], "DE");
        // A plausible label or inferred flag isn't evidence of an actual measurement.
        a.p.nodes[2].exit.country_code = "fr".into();
        snapshot(&mut a);
        assert_eq!(a.batch.requests, [1]);
        assert_eq!(a.batch.completed, 2);
        a.batch
            .receive(&mut a.p, 0, Some(("203.0.113.1".into(), "NZ".into())));
        a.finish_batch();
        assert_eq!(a.batch.completed, 3);
        for (idx, code) in [(0, "jp"), (2, "nz"), (3, "de")] {
            assert_eq!(saved_code(&a.p.nodes[idx]), Some(code));
        }
        a.p.node_filter = 1;
        snapshot(&mut a);
        assert!(a.batch.requests.is_empty());
        a.p.node_filter = 0;
        snapshot(&mut a);
        assert!(a.batch.requests.is_empty());
        assert!(matches!(&a.batch.rows[1].result, Outcome::Measured(ip,_) if ip=="203.0.113.1"));
        let indices = a.exit_indices();
        a.batch.prepare(&a.p, &indices, true);
        assert_eq!(a.batch.requests, [0, 1, 2]);
        a.batch
            .receive(&mut a.p, 0, Some(("203.0.113.2".into(), "CA".into())));
        a.finish_batch();
        snapshot(&mut a);
        assert!(a.batch.requests.is_empty());
        assert_eq!(saved_code(&a.p.nodes[0]), Some("ca"));
        assert!(matches!(&a.batch.rows[1].result,Outcome::Measured(ip,_) if ip=="203.0.113.1"));
        Profile::record_exit(&mut a.p.nodes[2], "ES");
        snapshot(&mut a);
        assert!(matches!(a.batch.rows[1].result, Outcome::Saved));
        assert_eq!(saved_code(&a.p.nodes[2]), Some("es"));
    }

    #[test]
    fn opening_does_not_retry_failed_or_stopped_rows_but_new_nodes_are_checked() {
        let mut a = fixture();
        snapshot(&mut a);
        a.batch.receive(&mut a.p, 0, None);
        a.finish_batch();
        for _ in 0..3 {
            snapshot(&mut a);
            assert!(a.batch.requests.is_empty());
            assert_eq!(a.batch.completed, 1);
            assert!(matches!(a.batch.rows[0].result, Outcome::Failed));
            assert!(matches!(a.batch.rows[1].result, Outcome::Stopped));
        }
        a.p.nodes[2] = parse_share_links(
            "socks5://127.0.0.1:38888#duplicate",
            Some("c".to_string()),
            "c",
        )
        .remove(0);
        a.check_scope();
        snapshot(&mut a);
        assert_eq!(a.batch.requests, [1]);
        assert_eq!(a.batch.completed, 1);
    }

    #[test]
    fn stale_results_rejected_for_disabled_removed_or_replaced_nodes() {
        for change in 0..5 {
            let mut a = fixture();
            snapshot(&mut a);
            match change {
                0 => a.p.subs[2].enabled = false,
                1 => {
                    a.p.nodes.remove(2);
                }
                2 => a.p.nodes[2].link.push_str("#changed"),
                3 => a.p.nodes[2].src_id = None,
                _ => a.p.nodes.swap(2, 3),
            }
            a.batch
                .receive(&mut a.p, 1, Some(("203.0.113.9".into(), "CA".into())));
            assert_eq!(a.batch.completed, 0);
            assert!(a.p.nodes.iter().all(|n| !n.exit.confirmed));
            a.check_scope();
            assert!(a.batch.rows.is_empty());
        }
    }
}
