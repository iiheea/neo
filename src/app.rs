use crate::{
    glass::*,
    gpu_fx::{VulkanFx, wallpaper_bg_callback},
    icons::IconKind as I,
    model::*,
    network::{ModeChange, Modes},
    parser,
    runtime::{Event, Job, Worker},
    scroll::SoftScroll,
    win32,
};
use egui::*;
use std::{
    path::PathBuf,
    time::{Duration, Instant},
};

#[derive(Clone, Debug, PartialEq, Eq, Hash)]
pub enum Dialog {
    Appearance,
    Kernel,
    Routing,
    Services,
    Import,
    Exit,
    Add,
    Backup,
    NodeGroup(Option<String>),
    Mapping,
    Details(String),
    Delete(String),
}
#[cfg(test)]
#[path = "auto_checks.rs"]
mod auto_checks;
#[cfg(test)]
#[path = "connection_checks.rs"]
mod connection_checks;

type EngineChoices = (
    [usize; crate::engine::LEGACY.len()],
    std::collections::BTreeMap<String, usize>,
);
fn choices(p: &Profile) -> EngineChoices {
    (p.engines, p.extra_engines.clone())
}

/// At most one filesystem writer. While it runs, the visible profile itself
/// holds the most recent choice, so a burst never grows a queue of snapshots.
struct ProfileWrite {
    previous: EngineChoices,
    submitted: EngineChoices,
    ports: Option<LocalPorts>,
    // A rejected port pair can still accompany a successful unrelated save.
    task: std::thread::JoinHandle<std::io::Result<Option<String>>>,
}
struct PortSearch {
    draft: (String, String),
    cancel: std::sync::Arc<std::sync::atomic::AtomicBool>,
    result: std::sync::mpsc::Receiver<Result<LocalPorts, String>>,
}
impl Drop for PortSearch {
    fn drop(&mut self) {
        self.cancel
            .store(true, std::sync::atomic::Ordering::Release);
    }
}
// An inbound may already have transferred bytes while the launch result is
// queued for the UI thread. Keep the receiver alive until the worker returns.
fn finish_launch(
    worker: std::thread::JoinHandle<()>,
    launch: Option<std::sync::mpsc::Receiver<Result<crate::core::Core, String>>>,
) -> (Result<(), String>, u64) {
    let result = worker.join().map_err(|_| "启动任务异常".to_owned());
    let tail = launch
        .and_then(|rx| rx.try_recv().ok())
        .and_then(Result::ok)
        .map_or(0, |mut c| c.unrecorded_bytes());
    (result, tail)
}

fn save_profile(p: &Profile, path: &std::path::Path) -> std::io::Result<()> {
    // A short-lived file reader (e.g. indexing) can block the atomic move.
    for millis in [35, 100, 250] {
        let result = p.save(path);
        if !matches!(
            result.as_ref().err().and_then(|e| e.raw_os_error()),
            Some(32 | 33)
        ) {
            return result;
        }
        std::thread::sleep(Duration::from_millis(millis));
    }
    p.save(path)
}

fn kernel_interruption(
    node_matches: bool,
    state: std::io::Result<Option<std::process::ExitStatus>>,
) -> Option<String> {
    if !node_matches {
        return Some("当前节点已变更，连接已结束".into());
    }
    match state {
        Ok(None) => None,
        Ok(Some(status)) => Some(match status.code() {
            Some(code) => format!("内核意外退出（退出码 {code}）"),
            None => "内核意外退出".into(),
        }),
        Err(e) => Some(format!("无法读取内核状态（{:?}）", e.kind())),
    }
}

/// Only presentation indices move. The profile and active jobs keep their
/// original order, even when a ping changes a node's rank mid-batch.
pub(crate) struct Catalog {
    total: usize,
    sources: Vec<(String, bool)>,
    pub active: usize,
    pub manual: bool,
    pub counts: std::collections::HashMap<String, usize>,
    pub groups: Vec<(Option<usize>, Vec<usize>)>,
    overview: Vec<(usize, usize)>,
    selected: Option<usize>,
}
impl Catalog {
    fn build(p: &Profile) -> Self {
        let sources: Vec<_> = p.subs.iter().map(|s| (s.id.clone(), s.enabled)).collect();
        let lookup: std::collections::HashMap<_, _> = p
            .subs
            .iter()
            .enumerate()
            .map(|(i, s)| (s.id.as_str(), i))
            .collect();
        let mut map = std::collections::HashMap::new();
        let mut groups: Vec<(Option<usize>, Vec<usize>)> = Vec::new();
        let mut counts = vec![0; p.subs.len()];
        let mut manual = false;
        let mut active = 0;
        for (i, n) in p.nodes.iter().enumerate() {
            let src = if let Some(id) = n.src_id.as_deref() {
                let Some(&idx) = lookup.get(id) else { continue };
                counts[idx] += 1;
                if !p.subs[idx].enabled {
                    continue;
                }
                Some(idx)
            } else {
                manual = true;
                None
            };
            let row = *map.entry(src).or_insert_with(|| {
                groups.push((src, vec![]));
                groups.len() - 1
            });
            groups[row].1.push(i);
            active += 1;
        }
        // Preserve the overview's original representative for inactive groups.
        let mut overview: Vec<_> = groups
            .iter()
            .enumerate()
            .map(|(row, (_, ids))| (row, ids[0]))
            .collect();
        overview.sort_unstable_by_key(|&(row, _)| groups[row].0.unwrap_or(usize::MAX));
        for (_, ids) in &mut groups {
            ids.sort_by_key(|&idx| p.nodes[idx].delay_order());
        }
        let selected = p
            .selected
            .as_ref()
            .and_then(|id| p.nodes.iter().position(|n| &n.id == id));
        Self {
            overview,
            selected,
            total: p.nodes.len(),
            sources,
            groups,
            manual,
            active,
            counts: p
                .subs
                .iter()
                .zip(counts)
                .map(|(s, count)| (s.id.clone(), count))
                .collect(),
        }
    }
    fn rerank(&mut self, p: &Profile, idx: usize, old: (u8, i32)) {
        let source = p.nodes[idx].src_id.as_deref();
        let Some((_, ids)) = self
            .groups
            .iter_mut()
            .find(|(s, _)| s.map(|i| p.subs[i].id.as_str()) == source)
        else {
            return; // The source may have been disabled while probing.
        };
        // The original profile index breaks ties exactly like the stable
        // initial sort, regardless of the order in which replies arrive.
        let Ok(at) = ids.binary_search_by_key(&(old, idx), |&i| {
            (
                if i == idx {
                    old
                } else {
                    p.nodes[i].delay_order()
                },
                i,
            )
        }) else {
            return;
        };
        let key = |i: usize| (p.nodes[i].delay_order(), i);
        let target = key(idx);
        if at > 0 && key(ids[at - 1]) > target {
            let start = ids[..at].partition_point(|&i| key(i) < target);
            ids[start..=at].rotate_right(1);
        } else if at + 1 < ids.len() && key(ids[at + 1]) < target {
            let end = at + 1 + ids[at + 1..].partition_point(|&i| key(i) < target);
            ids[at..end].rotate_left(1);
        }
    }
    pub(crate) fn summaries<'a>(
        &'a self,
        p: &'a Profile,
    ) -> impl ExactSizeIterator<Item = NodeGroupSummary<'a>> {
        self.overview.iter().map(|&(i, first)| {
            let (source, ids) = &self.groups[i];
            let (id, name) = source
                .map(|idx| (Some(p.subs[idx].id.as_str()), p.subs[idx].name.as_str()))
                .unwrap_or((None, "手动节点"));
            let pick = self
                .selected
                .filter(|&index| p.nodes[index].src_id.as_deref() == id)
                .unwrap_or(first);
            NodeGroupSummary {
                id,
                name,
                count: ids.len(),
                representative: &p.nodes[pick],
                indices: ids,
            }
        })
    }
    fn valid(&self, p: &Profile) -> bool {
        self.total == p.nodes.len()
            // A withdrawn node lives only in the session, not in any list row.
            && self.selected.map(|i| &p.nodes[i].id)
                == p.selected.as_ref().filter(|_| p.session_only.is_none())
            && self.sources.len() == p.subs.len()
            && self
                .sources
                .iter()
                .zip(&p.subs)
                .all(|((id, on), s)| *id == s.id && *on == s.enabled)
    }
}
pub struct RainApp {
    catalog: Option<std::sync::Arc<Catalog>>,
    pub(crate) delay_revision: u64,
    pub(crate) node_motion: crate::node_motion::Flip,
    pub(crate) picker_motion: crate::node_motion::Flip,
    mapping_write: Option<ProfileWrite>,
    pending_ports: Option<LocalPorts>,
    port_search: Option<PortSearch>,
    pub(crate) connect_after_ports: Option<String>,
    unsaved: bool,
    save_retries: usize,
    tray: Option<bool>,
    emergency: Option<crate::recovery::Signal>,
    restoring: bool,
    pub update_job: Option<crate::update::Update>,
    pub network: Option<crate::network::Session>,
    pub(crate) verification: crate::net_guard::Verification,
    pub stopping: Option<std::thread::JoinHandle<(Result<(), String>, u64)>>,
    pub reconnect: bool,
    restarts: u32,
    retry_at: Option<(Instant, String)>,
    pub(crate) switching: Option<crate::network::Switch>,
    launch_cancel: Option<std::sync::Arc<std::sync::atomic::AtomicBool>>,
    launch_handle: Option<std::thread::JoinHandle<()>>,
    last_usage_save: f64,
    usage_pending: bool,
    pub core: Option<crate::core::Core>,
    pub download: Option<crate::kernels::Download>,
    pub(crate) installed_hint: Option<(f64, [bool; crate::engine::Engine::ALL.len()])>,
    pub(crate) inventory: crate::kernels::Inventory,
    pub(crate) kernels: crate::kernels::Center,
    pub after_download: Option<(String, crate::engine::Engine)>,
    pub(crate) pending_engine: Option<crate::network::PendingEngine>,
    pub launching: Option<std::sync::mpsc::Receiver<Result<crate::core::Core, String>>>,
    pub exit: Option<String>,
    live_cache: crate::exits::LiveCache,
    pub country: String,
    pub rates: [Vec<f32>; 2],
    pub sampling: Option<std::sync::mpsc::Receiver<(Instant, Vec<crate::core::Sample>)>>,
    pub next_sample: f64,
    pub p: Profile,
    pub path: PathBuf,
    pub readonly: bool,
    pub dirty: bool,
    pub page: usize,
    pub entered: f64,
    pub setting: usize,
    pub(crate) rule_editor: crate::routing::Editor,
    pub page_motion: crate::motion::PageMotion,
    pub settings_motion: crate::motion::PageMotion,
    pub animations: bool,
    policy_checked: f64,
    pub(crate) was_minimized: bool,
    next_frame: Option<Instant>,
    viewport_metrics: Option<(Vec2, f32)>,
    pub dialog: Option<Dialog>,
    pub pending: Vec<String>,
    pub dialog_start: f64,
    pub closing: Option<(Dialog, f64)>,
    pub name: String,
    pub url: String,
    pub input: String,
    pub socks: String,
    pub http: String,
    pub interval: String,
    pub job: Option<Worker>,
    pub(crate) delay_job: Option<Worker>,
    delay_pending: bool,
    pub(crate) batch: crate::exits::Batch,
    pub(crate) exit_job: Option<Worker>,
    pub(crate) service_job: Option<Worker>,
    pub sites: [i32; SITES.len()],
    site_times: [Option<Instant>; SITES.len()],
    sites_complete: bool,
    pub mem: f32,
    memory_sample: Option<std::sync::mpsc::Receiver<Option<f32>>>,
    pub last_mem: f64,
    pub toast: (String, f64),
    toast_motion: crate::motion::NoticeMotion,
    pub logs: crate::logs::Reports,
    pub log_filter: usize,
    pub paused: Option<crate::logs::Reports>,
    pub expanded: Option<usize>,
    pub(crate) record_motion: Vec<(usize, f32)>,
    pub gpu: String,
    pub wall: crate::wallpaper::Wallpaper,
    frame_scale: Option<f32>,
    last_theme: Option<bool>,
    pub tick: f64,
    pub mark: Option<TextureHandle>,
    pub next_auto: u64,
    pub(crate) subscription_job: Option<Worker>,
    refresh_queue: std::collections::VecDeque<String>,
    pub save_after: Option<f64>,
}
impl RainApp {
    pub fn new(cc: &eframe::CreationContext<'_>) -> Self {
        let mut app = Self::load(parser::isolated_data_path());
        app.emergency = crate::recovery::Signal::listen(&app.path).ok();
        if app.emergency.is_none() {
            app.problem("无法初始化紧急断开功能，请检查当前用户权限");
        }
        if !app.readonly && app.path.is_file() {
            app.live_cache = crate::exits::LiveCache::open(&app.path);
        }
        if let Some(rs) = &cc.wgpu_render_state {
            app.gpu = VulkanFx::init(rs);
        }
        app
    }
    pub fn load(path: PathBuf) -> Self {
        let profile = crate::migrate::load(&path);
        let readonly = profile.is_err();
        let p = profile.unwrap_or_default();
        let mut app = Self {
            mapping_write: None,
            catalog: None,
            delay_revision: 0,
            node_motion: Default::default(),
            picker_motion: Default::default(),
            pending_ports: None,
            port_search: None,
            connect_after_ports: None,
            unsaved: false,
            save_retries: 0,
            tray: None,
            emergency: None,
            restoring: false,
            update_job: None,
            network: None,
            verification: Default::default(),
            stopping: None,
            reconnect: false,
            restarts: 0,
            retry_at: None,
            switching: None,
            launch_cancel: None,
            launch_handle: None,
            last_usage_save: 0.,
            usage_pending: false,
            core: None,
            download: None,
            installed_hint: None,
            inventory: Default::default(),
            kernels: Default::default(),
            after_download: None,
            pending_engine: None,
            launching: None,
            exit: None,
            live_cache: Default::default(),
            country: "—".into(),
            rates: Default::default(),
            sampling: None,
            next_sample: 0.,
            path,
            readonly,
            dirty: p.had_saved_delays,
            page: 0,
            entered: -1.,
            setting: 0,
            rule_editor: Default::default(),
            page_motion: Default::default(),
            settings_motion: Default::default(),
            animations: true,
            policy_checked: -2.,
            was_minimized: false,
            next_frame: None,
            viewport_metrics: None,
            dialog: None,
            pending: vec![],
            dialog_start: -1.,
            closing: None,
            name: String::new(),
            url: String::new(),
            input: String::new(),
            socks: p.socks.to_string(),
            http: p.http.to_string(),
            interval: p.interval.to_string(),
            job: None,
            delay_job: None,
            delay_pending: false,
            batch: Default::default(),
            exit_job: None,
            service_job: None,
            sites: [0; SITES.len()],
            site_times: [None; SITES.len()],
            sites_complete: false,
            mem: 0.,
            memory_sample: None,
            last_mem: -5.,
            toast: (String::new(), 0.),
            toast_motion: Default::default(),
            logs: Default::default(),
            log_filter: 0,
            paused: None,
            expanded: None,
            record_motion: Vec::new(),
            gpu: String::new(),
            wall: Default::default(),
            frame_scale: None,
            last_theme: None,
            tick: 0.,
            mark: None,
            next_auto: now() + p.interval as u64 * 3600,
            subscription_job: None,
            refresh_queue: Default::default(),
            save_after: None,
            p,
        };
        app.schedule_refresh();
        if !cfg!(test)
            && crate::recovery::recover(&app.path.with_file_name("system-proxy.json")).is_err()
        {
            app.problem("上次系统代理未能恢复，请检查系统设置")
        }
        if readonly {
            app.problem("配置读取失败，已保护原文件")
        }
        app
    }
    pub fn log(&mut self, level: usize, text: String) {
        self.logs.push(level, &text, now());
    }
    pub fn problem(&mut self, s: &str) {
        self.log(3, s.into());
        self.notice(s, true);
    }
    pub fn notice(&mut self, s: &str, _error: bool) {
        self.toast_motion.start(self.tick, self.toast.1);
        self.toast = (s.into(), self.tick + 2.6);
    }
    pub fn open(&mut self, id: Dialog) {
        use crate::motion::Sheet;
        if self.dialog.as_ref() == Some(&id) {
            return;
        }
        // An old page notice must never float over a newly opened sheet.
        self.toast.1 = self.tick;
        let mut progress = 0.;
        if let Some((previous, when)) = self.closing.take() {
            if previous == id && id != Dialog::Appearance && self.animations {
                progress = Sheet::sample(self.dialog_start, Some(when), self.tick).progress;
            }
            self.clear_dialog_inputs();
        }
        if id == Dialog::Backup {
            self.pending = self.p.backups.clone();
        }
        if id == Dialog::Mapping {
            self.installed_hint = None;
        }
        self.dialog = Some(id);
        self.dialog_start = self.tick - progress as f64 * Sheet::OPEN;
    }
    pub fn clear_dialog_inputs(&mut self) {
        self.picker_motion = Default::default();
        self.input.clear();
        self.rule_editor.clear();
        self.url.clear();
        self.name.clear();
    }
    pub fn go(&mut self, page: usize) {
        if page != self.page {
            self.cancel_port_search();
            self.node_motion = Default::default();
            // Do not move a previous page's feedback to another anchor.
            self.toast.1 = self.tick;
            self.page = page;
            self.entered = self.tick;
        }
    }
    pub(crate) fn stop_job(&mut self) {
        // Dropping the receiver cancels unfinished work. Completed readings
        // remain visible in this session only and never trigger a profile write.
        self.job = None;
    }
    fn receive_delay(&mut self, idx: usize, ms: i32, tcp: bool) {
        let n = &mut self.p.nodes[idx];
        let old = n.delay_order();
        (n.real_ms, n.tcp_ms) = if tcp { (0, ms) } else { (ms, 0) };
        if old == n.delay_order() {
            return;
        }
        self.delay_revision = self.delay_revision.wrapping_add(1);
        if let Some(index) = &mut self.catalog {
            if let Some(catalog) = std::sync::Arc::get_mut(index) {
                catalog.rerank(&self.p, idx, old);
            } else {
                // A reader still owns a snapshot. Leave it intact, rebuild
                // once on the next read, never once per pending reply.
                self.catalog = None;
            }
        }
    }
    pub fn start(&mut self, ui: &Ui, job: Job) {
        if self
            .download
            .as_ref()
            .is_some_and(|d| d.installing() && job.kernels()[d.engine.id()])
        {
            self.notice("内核更新中，请稍后重试", false);
            return;
        }
        if self.job.is_none() {
            if let Job::Test(nodes, _) = &job
                && nodes
                    .iter()
                    .any(|n| self.p.selected.as_ref() == Some(&n.id))
            {
                // An explicit measurement owns this row from now on.
                self.cancel_delay();
            }
            self.job = Some(Worker::start(job, ui.ctx().clone()));
            ui.ctx().request_repaint()
        } else {
            self.notice("已有任务进行中", true)
        }
    }
    pub fn matches(&self, n: &parser::ProxyNode) -> bool {
        let ms = n.delay_ms();
        let scope = self.p.node_scope();
        self.p.visible(n)
            && (scope.is_empty() || n.src_id.as_deref().unwrap_or("manual") == scope)
            && match self.p.node_filter {
                1 => ms > 0,
                2 => ms < 0,
                3 => ms == 0,
                _ => true,
            }
    }
    pub fn display_ports(&self) -> (u16, u16) {
        self.core
            .as_ref()
            .map_or((self.p.socks, self.p.http), |c| (c.socks, c.http))
    }
    fn cancel_delay(&mut self) {
        self.delay_pending = false;
        self.delay_job = None;
    }
    pub(crate) fn delay_method_changed(&mut self, ctx: &Context) {
        self.cancel_delay();
        self.delay_pending = self.core.is_some();
        self.schedule_delay(ctx);
    }
    fn schedule_delay(&mut self, ctx: &Context) {
        // A manual batch may already include this node. Let it finish first,
        // then fill in only a missing reading, without taking the toolbar job.
        if !self.delay_pending || self.job.as_ref().is_some_and(|j| j.kind == "test") {
            return;
        }
        self.delay_pending = false;
        if self.delay_job.is_some()
            || self.ingress_warning()
            || !self
                .network
                .as_ref()
                .is_some_and(|n| n.verified() && !n.degraded)
        {
            return;
        }
        let (Some(core), Some(node)) = (&self.core, self.p.current()) else {
            return;
        };
        let tcp = self.p.tcp_only;
        if core.node != node.id || (if tcp { node.tcp_ms } else { node.real_ms }) > 0 {
            return;
        }
        self.delay_job = Some(Worker::start(
            Job::LiveDelay {
                id: node.id.clone(),
                probe: core.probe,
                tcp_endpoint: tcp.then(|| (node.server.clone(), node.port)),
            },
            ctx.clone(),
        ));
        ctx.request_repaint();
    }
    pub(crate) fn reset_services(&mut self) {
        // Drop the old receiver too: late replies must never colour a new path.
        self.service_job = None;
        self.sites_complete = false;
        self.sites = [0; SITES.len()];
        self.site_times.fill(None);
    }
    fn expire_sites(&mut self, now: Instant) {
        for (i, at) in self.site_times.iter_mut().enumerate() {
            if at.is_some_and(|t| now.saturating_duration_since(t) >= crate::exits::SITE_TTL) {
                self.sites[i] = 0;
                *at = None;
            }
        }
    }
    pub(crate) fn site_age(&self, index: usize) -> Option<u64> {
        self.site_times[index].map(|v| v.elapsed().as_secs())
    }
    fn load_sites(&mut self) {
        self.sites = self.live_cache.sites();
        self.site_times = self.live_cache.observed();
        self.expire_sites(Instant::now());
    }
    pub fn services(&mut self, ui: &Ui) {
        self.service_action(false, |app| app.queue_services(ui.ctx(), false));
    }
    pub(crate) fn show_services(&mut self, ctx: &Context) {
        self.service_action(true, |app| app.queue_services(ctx, false));
    }
    fn service_action(&mut self, open: bool, queue: impl FnOnce(&mut Self) -> bool) {
        if open {
            self.open(Dialog::Services);
            // Inspect the same batch, including completed failures. Opening
            // the sheet must not discard a fresh reading or restart a stop.
            if self.service_job.is_some() || !self.sites_complete || !self.sites.contains(&0) {
                return;
            }
        } else if self.service_job.take().is_some() {
            // Dropping the receiver cancels the batch and keeps completed rows.
            self.sites_complete = false;
            return;
        }
        self.reset_services();
        self.live_cache.forget_sites();
        if !queue(self) && !open {
            self.notice("未连接", true);
        }
    }
    fn queue_services(&mut self, ctx: &Context, automatic: bool) -> bool {
        if let Some(c) = &self.core
            && self.network.as_ref().is_some_and(|n| n.verified())
        {
            let path = crate::probes::ServicePath {
                http: c.http,
                socks: c.socks,
            };
            if self.service_job.is_none() {
                // A same-path cache hit can paint immediately, but every new
                // connection gets its own fresh measurements for all 12 sites.
                self.sites_complete = false;
                self.service_job = Some(Worker::start(
                    Job::Services {
                        path,
                        pending: [true; SITES.len()],
                        stagger: automatic,
                    },
                    ctx.clone(),
                ));
            }
            ctx.request_repaint();
            true
        } else {
            false
        }
    }
    fn refresh_expired_services(&mut self, ctx: &Context) {
        // On return to the overview, fill expired rows without background
        // polling of twelve websites while the window is hidden or idle.
        if self.sites_complete
            && self.sites.contains(&0)
            && (self.dialog == Some(Dialog::Services) || (self.page == 0 && self.dialog.is_none()))
            && !self.was_minimized
            && !self.ingress_warning()
            && self
                .network
                .as_ref()
                .is_some_and(|n| n.verified() && !n.degraded)
            && ctx.input(|i| i.focused && !i.events.is_empty())
        {
            self.queue_services(ctx, true);
        }
    }
    // A new path owns fresh receivers. Queued replies from the old path
    // (even A -> B -> A) cannot land on this connection.
    fn path_ready(&mut self, ctx: &Context) {
        self.cancel_delay();
        self.exit_job = None;
        self.exit = None;
        self.country = "—".into();
        self.reset_services();
        if let Some(c) = &self.core
            && self.network.as_ref().is_some_and(|n| n.verified())
        {
            if let Some((ip, country)) = self.live_cache.select(&self.p, c.name, Instant::now()) {
                self.exit = Some(ip);
                self.country = country;
            } else {
                self.refresh_exit(ctx);
            }
            self.load_sites();
            if !self.ingress_warning() {
                self.delay_pending = true;
                self.schedule_delay(ctx);
                self.queue_services(ctx, true);
            }
        }
    }
    pub(crate) fn refresh_exit(&mut self, ctx: &Context) {
        if let Some(c) = &self.core
            && self.network.as_ref().is_some_and(|n| n.verified())
            && self.exit_job.is_none()
        {
            self.live_cache.forget_exit();
            self.exit_job = Some(Worker::start(
                Job::Exit(c.probe, c.node.clone()),
                ctx.clone(),
            ));
        }
    }
    pub fn switch_to(&mut self, id: String, ctx: &Context) {
        self.pending_engine = None;
        self.after_download = None;
        if self.stopping.is_some()
            || self.launching.is_some()
            || self.network.as_ref().is_some_and(|n| n.pending)
        {
            self.notice("请等待当前连接操作完成", false);
            return;
        }
        self.retry_at = None;
        if self.core.is_none() {
            self.p.selected = Some(id);
            self.check_scope();
            return;
        }
        let Some(n) = self.p.nodes().find(|n| n.id == id).cloned() else {
            return;
        };
        self.begin_switch(n, None, ctx);
    }
    fn begin_switch(
        &mut self,
        n: parser::ProxyNode,
        mapping: Option<crate::engine::Engine>,
        ctx: &Context,
    ) {
        self.prepare_change(n, mapping, self.p.route, ctx)
    }
    pub(crate) fn select_route(&mut self, route: usize, ctx: &Context) {
        if self.readonly || route >= crate::model::ROUTES.len() {
            return;
        }
        if self.launching.is_some() || self.stopping.is_some() {
            self.notice("请等待当前连接操作完成", false);
            return;
        }
        self.pending_engine = None;
        if self.core.is_none() {
            self.p.route = route;
            self.dirty = true;
            return;
        }
        if let Some(node) = self.p.current().cloned() {
            self.prepare_change(node, None, route, ctx);
        }
    }
    fn prepare_change(
        &mut self,
        n: parser::ProxyNode,
        mapping: Option<crate::engine::Engine>,
        route: usize,
        ctx: &Context,
    ) {
        if self.network.as_ref().is_some_and(|net| net.pending) || self.stopping.is_some() {
            self.notice("请等待当前连接操作完成", false);
            return;
        }
        let Some(current) = &self.core else { return };
        let unchanged = route == self.p.route
            && n.id == current.node
            && mapping.is_none_or(|e| e.file() == current.name);
        if let Some(check) = &mut self.switching {
            check.replace((!unchanged).then_some((n, mapping, route)));
            return;
        }
        if unchanged {
            return;
        }
        let engine = match mapping {
            Some(e) if e.supports(&n.proto) => e,
            Some(_) => {
                self.problem("指定内核不支持此协议");
                return;
            }
            None => match crate::engine::Engine::chosen(&self.p, &n) {
                Ok(e) => e,
                Err(e) => {
                    self.problem(&format!(
                        "{}：{e}（请把「{}」的协议内核改为 Xray，或换用兼容节点）",
                        self.p.engine_for(&n.proto).label(),
                        n.proto
                    ));
                    return;
                }
            },
        };
        if let Err(e) = engine.config(&self.p, &n, 1, 2, "check") {
            self.problem(&format!(
                "{}：{e}（请把「{}」的协议内核改为 Xray，或换用兼容节点）",
                engine.label(),
                n.proto
            ));
            return;
        }
        if !crate::core::binary(engine.file()).is_file() {
            let from = current.node.clone();
            if !self.updating(engine) {
                self.request_kernel(ctx, engine);
            }
            if self.updating(engine) {
                self.pending_engine = Some(crate::network::PendingEngine {
                    route,
                    from,
                    node: n,
                    mapping,
                    expected: engine,
                });
            }
            return;
        }
        if self.updating_route(engine) {
            self.notice("内核更新中，请稍后切换", false);
            return;
        }
        if current
            .relay
            .as_ref()
            .is_some_and(|r| r.retiring.iter().filter(|c| !c.drained()).count() >= 8)
        {
            self.notice("仍有多个旧连接正在传输，请稍后切换", false);
            return;
        }
        let mut staged = self.p.session();
        staged.route = route;
        self.switching = Some(crate::network::Switch::check(
            n,
            &staged,
            current.node.clone(),
            Some(engine),
            ctx.clone(),
        ));
    }
    pub(crate) fn resume_switch(&mut self, installed: crate::engine::Engine, ctx: &Context) {
        let Some(waiting) = self.pending_engine.take() else {
            return;
        };
        if waiting.expected == installed
            && self.p.selected.as_ref() == Some(&waiting.from)
            && self.core.as_ref().is_some_and(|c| c.node == waiting.from)
            && self
                .p
                .nodes()
                .any(|n| n.id == waiting.node.id && n.link == waiting.node.link)
            && crate::core::binary(installed.file()).is_file()
        {
            self.prepare_change(waiting.node, waiting.mapping, waiting.route, ctx);
        }
    }
    fn activate(
        &mut self,
        ready: crate::network::Prepared,
        automatic: bool,
        ctx: &Context,
    ) -> Result<(), String> {
        let crate::network::Prepared {
            core,
            route,
            node,
            from,
            mapping,
        } = ready;
        if self.p.selected.as_ref() != Some(&from)
            || !self
                .p
                .nodes()
                .any(|n| n.id == node.id && n.link == node.link)
            || (automatic && (!self.p.backups.contains(&node.id) || self.switching.is_some()))
        {
            return Err("节点已变更，已取消切换".into());
        }
        let net = self.network.as_mut().ok_or("连接已关闭")?;
        let active = self
            .core
            .as_mut()
            .filter(|c| c.node == from)
            .ok_or("原连接已变更")?;
        active.activate(core)?;
        self.p.route = route;
        if let Some(engine) = mapping {
            self.p.choose_engine(&node.proto, engine);
        }
        self.p.selected = Some(node.id.clone());
        if automatic {
            self.p.backups.retain(|id| id != &node.id);
            self.p.backups.push(from);
        }
        net.switched(node, active, &self.p);
        self.restarts = 0;
        if net.checking_route {
            net.degraded = false;
            // Bind any failure or manual results to this route. Display
            // cached observations only after the public handoff is verified.
            let _ = self.live_cache.select(&self.p, active.name, Instant::now());
            self.exit_job = None;
            self.cancel_delay();
            self.exit = None;
            self.country = "—".into();
            self.reset_services();
            ctx.request_repaint();
        }
        self.check_scope();
        if automatic {
            self.log(2, "当前线路不可用，已切换至备用节点".into());
        }
        Ok(())
    }
    #[cfg(test)]
    pub(crate) fn hold_pending_launch_for_test(&mut self, core: crate::core::Core) {
        let (tx, rx) = std::sync::mpsc::channel();
        self.launching = Some(rx);
        self.launch_handle = Some(std::thread::spawn(move || {
            let _ = tx.send(Ok(core));
        }));
    }
    pub fn disconnect(&mut self) {
        self.connect_after_ports = None;
        self.p.active_rules = None;
        self.rule_editor.invalidate();
        self.verification = Default::default();
        if self.p.release_session_node() {
            self.dirty = true;
        }
        if let Some(stop) = self.launch_cancel.take() {
            stop.store(true, std::sync::atomic::Ordering::Release);
        }
        let switching = self.switching.take();
        if let Some(sw) = &switching {
            sw.cancel()
        }
        self.retry_at = None;
        self.after_download = None;
        self.pending_engine = None;
        let launch = self.launching.take();
        self.sampling = None;
        self.reconnect = false;
        if let Some(worker) = self.launch_handle.take() {
            self.stopping = Some(std::thread::spawn(move || finish_launch(worker, launch)));
        }
        if let Some(mut network) = self.network.take() {
            network.cancel();
            let mut core = self.core.take();
            self.stopping = Some(std::thread::spawn(move || {
                let result = network.stop();
                drop(switching);
                let tail = core.as_mut().map_or(0, |c| c.unrecorded_bytes());
                (result, tail)
            }));
        } else {
            self.core = None;
        }
        self.exit = None;
        self.country = "—".into();
        self.rates = Default::default();
        self.cancel_delay();
        self.reset_services();
        self.exit_job = None;
    }
    pub fn connect(&mut self, ui: &Ui) {
        self.restarts = 0;
        self.connect_ctx(ui.ctx());
    }
    pub fn connect_ctx(&mut self, ctx: &Context) {
        self.retry_at = None;
        if self.core.is_some() || self.launching.is_some() || self.connect_after_ports.is_some() {
            self.disconnect();
            return;
        }
        if self.stopping.is_some() {
            self.reconnect = !self.reconnect;
            return;
        }
        self.start_connection(ctx);
    }
    // Before the connection is ready the switches show the saved choices,
    // not the temporary absence of a Windows proxy lease or a TUN adapter.
    pub(crate) fn displayed_modes(&self) -> Modes {
        self.network
            .as_ref()
            .filter(|n| n.healthy)
            .map_or_else(|| Modes::from(&self.p), |n| n.active)
    }
    pub(crate) fn mode_issue(&self, system: bool) -> Option<&'static str> {
        let net = self.network.as_ref().filter(|n| n.healthy)?;
        if system {
            if net.active.system && self.verification.system.uncertain() {
                return Some(self.verification.system.message());
            }
            if self.p.system_proxy && !net.active.system {
                return Some("系统代理已失效，点击重新接管");
            }
        } else {
            if net.active.tun && self.verification.tun_unverified {
                return Some("TUN 路由未生效，请检查网络");
            }
            if self.p.tun && !net.active.tun {
                return Some("TUN 已退出，点击重新接管");
            }
        }
        None
    }
    pub(crate) fn ingress_warning(&self) -> bool {
        self.mode_issue(true).is_some() || self.mode_issue(false).is_some()
    }
    fn ingress_changed(&mut self, ctx: &Context) {
        // A user or Windows changed the path. Do not accept measurements
        // from the previous owner, including replies queued while hidden.
        self.cancel_delay();
        self.reset_services();
        self.live_cache.forget_sites();
        // The forced exit probe is scoped to the original path. A different
        // path still misses, while returning to it can reuse a valid result.
        self.exit_job = None;
        self.exit = None;
        self.country = "—".into();
        if !self.ingress_warning()
            && self
                .network
                .as_ref()
                .is_some_and(|n| n.verified() && !n.degraded)
        {
            self.path_ready(ctx);
        }
    }
    fn retain_checks(&mut self, active: Modes) {
        if !active.system {
            self.verification.system = Default::default();
        }
        if !active.tun {
            self.verification.tun_unverified = false;
        }
    }
    fn acknowledge_mode(
        &mut self,
        change: ModeChange,
        active: Modes,
        error: Option<String>,
    ) -> bool {
        let net = self.network.as_mut().unwrap();
        let previous = net.active;
        net.acknowledged(change, active);
        self.retain_checks(active);
        let applied = match change {
            ModeChange::System(on) => active.system == on,
            ModeChange::Tun(on) => active.tun == on,
        };
        if let Some(e) = error {
            self.problem(&e);
            // A dead bridge can report an unrelated error in the same reply
            // that successfully applied the switch the user asked for. Save
            // the bit that took effect without pretending the other one did.
            if applied {
                change.save(&mut self.p);
                self.dirty = true;
            }
        } else {
            change.save(&mut self.p);
            self.dirty = true;
            self.log_modes(active);
        }
        previous != active
    }
    pub(crate) fn mode_enabled(&self, system: bool) -> bool {
        !self.readonly
            && self.stopping.is_none()
            && self.launching.is_none()
            && self.switching.is_none()
            && (system || !self.installing(crate::engine::Engine::SingBox))
            && self
                .network
                .as_ref()
                .is_none_or(|net| net.can_toggle(system))
    }
    pub(crate) fn toggle_mode(&mut self, system: bool) {
        if !self.mode_enabled(system) {
            return;
        }
        let shown = self.displayed_modes();
        if let Some(net) = self.network.as_mut() {
            net.toggle(system, shown);
        } else {
            let value = if system {
                &mut self.p.system_proxy
            } else {
                &mut self.p.tun
            };
            *value = !*value;
            self.dirty = true;
        }
    }
    pub(crate) fn start_connection(&mut self, ctx: &Context) {
        if self.restoring || self.emergency.as_ref().is_some_and(|s| s.requested()) {
            return;
        }
        // Automatic continuations are one-way. A stale completion must never
        // turn a newer start into a disconnect or overlap a pending teardown.
        if self.core.is_some() || self.launching.is_some() || self.stopping.is_some() {
            return;
        }
        self.retry_at = None;
        // A slow port check must never block rendering or emergency recovery.
        // A second click cancels this request just like a pending launch.
        if self.saving_ports()
            && let Some(id) = &self.p.selected
        {
            self.connect_after_ports = Some(id.clone());
            ctx.request_repaint_after(Duration::from_millis(16));
            return;
        }
        // A connection must not consume a choice that failed to commit.
        if !self.finish_mapping() {
            return;
        }
        let Some(n) = self.p.current().cloned() else {
            self.notice("请先导入并选择节点", true);
            return;
        };
        let preferred = self.p.engine_for(&n.proto);
        let engine = match crate::engine::Engine::chosen(&self.p, &n) {
            Ok(engine) => engine,
            Err(e) => {
                self.problem(&format!(
                    "{}：{e}（请把「{}」的协议内核改为 Xray，或换用兼容节点）",
                    preferred.label(),
                    n.proto
                ));
                return;
            }
        };
        if self.updating_route(engine)
            || self
                .download
                .as_ref()
                .is_some_and(|d| d.installing() && d.engine.supports(&n.proto))
        {
            self.notice("内核更新中，请稍后连接", false);
            return;
        }
        if !crate::core::binary(engine.file()).is_file() {
            if self.download.as_ref().is_some_and(|d| d.running) {
                self.notice("已有内核下载进行中", true);
                return;
            }
            self.request_kernel(ctx, engine);
            if self.updating(engine) {
                self.after_download = Some((n.id.clone(), engine));
            }
            return;
        }
        self.p.active_rules = Some((self.p.bypass_china, self.p.route_overrides.clone()));
        let p = self.p.session();
        let (tx, rx) = std::sync::mpsc::channel();
        self.launching = Some(rx);
        let ctx = ctx.clone();
        let stop = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
        self.launch_cancel = Some(stop.clone());
        self.launch_handle = Some(std::thread::spawn(move || {
            let result = crate::core::launch_engine(&p, &n, engine, &stop);
            let _ = tx.send(result);
            ctx.request_repaint()
        }));
    }
    fn log_modes(&mut self, active: Modes) {
        self.log(
            2,
            format!(
                "{} · 系统代理{} · TUN {}",
                self.core.as_ref().map_or("代理", |c| c.name),
                if active.system { "开启" } else { "关闭" },
                if active.tun { "开启" } else { "关闭" }
            ),
        )
    }
    fn poll_core(&mut self, ctx: &Context) {
        use std::sync::mpsc::{self, TryRecvError};
        if self.emergency.as_ref().is_some_and(|s| s.requested()) {
            if !self.restoring {
                self.restoring = true;
                self.disconnect();
                self.log(2, "已请求恢复网络，取消自动重连和待处理的切换".into());
            }
            self.reconnect = false;
            if self.stopping.is_none() {
                self.emergency.as_ref().unwrap().clear();
                self.restoring = false;
            } else {
                ctx.request_repaint_after(Duration::from_millis(50));
            }
        }
        if self.connect_after_ports.is_some()
            && !self.saving_ports()
            && self.connect_after_ports.take() == self.p.selected
        {
            self.start_connection(ctx);
        }
        if let Some(mut check) = self.switching.take() {
            match check.receiver.try_recv() {
                Err(TryRecvError::Empty) => self.switching = Some(check),
                result if check.cancelled() => {
                    if let Ok(Ok(stale)) = result {
                        if check.staged
                            && let Some(net) = &self.network
                        {
                            net.restore_route();
                        }
                        if let Some(c) = self.core.as_mut() {
                            c.dispose(stale.core);
                        }
                    }
                    if let Some((node, mapping, route)) = check.next.take()
                        && self
                            .p
                            .nodes()
                            .any(|n| n.id == node.id && n.link == node.link)
                    {
                        self.prepare_change(node, mapping, route, ctx);
                    }
                }
                Ok(Ok(candidate)) => {
                    if !check.staged
                        && candidate.route != self.p.route
                        && let Some(net) = self.network.as_ref().filter(|n| n.active.tun)
                    {
                        self.switching = Some(net.stage_route(candidate));
                    } else if let Err(e) = self.activate(candidate, false, ctx) {
                        if check.staged
                            && let Some(net) = &self.network
                        {
                            net.restore_route();
                        }
                        self.problem(&e);
                    }
                }
                Ok(Err(e)) if check.staged => self.problem(&e),
                _ => self.problem("目标节点不可用，已保留当前连接"),
            }
        }
        if let Some(task) = self.stopping.as_ref() {
            if !task.is_finished() {
                ctx.request_repaint_after(Duration::from_millis(40));
                return;
            }
            let (result, tail) = self
                .stopping
                .take()
                .unwrap()
                .join()
                .unwrap_or_else(|_| (Err("停止任务异常".into()), 0));
            self.record_usage(tail);
            if self.usage_pending {
                self.dirty = true;
            }
            match result {
                Ok(()) => {
                    self.log(2, "内核已停止".into());
                    if std::mem::take(&mut self.reconnect) {
                        self.start_connection(ctx)
                    }
                }
                Err(e) => {
                    self.reconnect = false;
                    self.retry_at = None;
                    self.problem(&format!("网络清理异常，{e}。请使用「断开并恢复网络」复查"));
                    return;
                }
            }
        }
        if let Some((at, ref target)) = self.retry_at {
            if !self.p.restart_kernel
                || self.core.is_some()
                || self.launching.is_some()
                || self.p.selected.as_ref() != Some(target)
            {
                self.retry_at = None;
            } else if Instant::now() < at {
                ctx.request_repaint_after(at.saturating_duration_since(Instant::now()));
                return;
            } else {
                self.start_connection(ctx);
            }
        }
        if let Some(rx) = self.launching.take() {
            let result = rx.try_recv();
            if !matches!(result, Err(TryRecvError::Empty)) {
                self.launch_handle.take();
                self.launch_cancel = None;
            }
            match result {
                Ok(Ok(mut c)) if Some(&c.node) == self.p.selected.as_ref() => {
                    if let Some(message) = c.port_notice.take() {
                        self.log(3, message.clone());
                        self.notice(&message, false);
                    }
                    self.network = Some(crate::network::Session::start(
                        &self.p,
                        &c,
                        self.path.with_file_name("system-proxy.json"),
                        ctx.clone(),
                    ));
                    self.core = Some(c);
                    self.next_sample = self.tick + 1.;
                }
                Ok(Err(e)) => {
                    self.disconnect();
                    self.problem(&e);
                }
                Err(TryRecvError::Empty) => {
                    self.launching = Some(rx);
                    ctx.request_repaint_after(Duration::from_millis(80));
                }
                _ => {
                    self.disconnect();
                    self.notice("连接已取消", true);
                }
            }
        }
        while let Some(ev) = self
            .network
            .as_ref()
            .and_then(crate::network::Session::next_event)
        {
            use crate::network::Event as Net;
            let backup = matches!(&ev, Net::Backup { .. });
            match ev {
                Net::Ready(active) => {
                    let net = self.network.as_mut().unwrap();
                    let initial = !net.healthy;
                    net.ready(active);
                    self.log_modes(active);
                    if initial {
                        if let Some(c) = &mut self.core {
                            c.start = Instant::now();
                        }
                        self.path_ready(ctx);
                    }
                }
                Net::OwnershipLost(active, error) => {
                    self.network.as_mut().unwrap().active = active;
                    self.retain_checks(active);
                    self.ingress_changed(ctx);
                    self.log_modes(active);
                    self.problem(&error);
                }
                Net::Verified(mut status) => {
                    let before = self.verification;
                    let repaired = status.system == crate::proxy::Check::Repaired;
                    if repaired || before.system != status.system {
                        self.log(
                            if status.system.uncertain() { 3 } else { 2 },
                            status.system.message().into(),
                        );
                    }
                    if repaired {
                        status.system = Default::default();
                    }
                    if before.tun_unverified != status.tun_unverified {
                        if status.tun_unverified {
                            self.problem("TUN 进程仍在，但路由未生效");
                        } else {
                            self.log(2, "TUN 路由已恢复".into());
                        }
                    }
                    self.verification = status;
                    if repaired || before != status {
                        self.ingress_changed(ctx);
                    }
                }
                Net::Modes(change, active, error) => {
                    if self.acknowledge_mode(change, active, error) {
                        self.ingress_changed(ctx);
                    }
                }
                Net::Reachability { probe, issue } => {
                    if self.core.as_ref().is_some_and(|c| c.probe == probe) {
                        let net = self.network.as_mut().unwrap();
                        let handoff = std::mem::take(&mut net.checking_route);
                        if handoff && issue.is_none() {
                            net.degraded = false;
                            self.path_ready(ctx);
                        } else if net.degraded != issue.is_some() {
                            net.degraded = issue.is_some();
                            // Drop stale replies from before this transition. A failed
                            // path check does not prove that every service failed.
                            self.cancel_delay();
                            self.reset_services();
                            self.live_cache.forget_sites();
                            if let Some(reason) = issue {
                                self.log(3, format!("线路连续检测失败：{reason}"));
                            } else {
                                if !self.ingress_warning() {
                                    if self.exit.is_none() && self.exit_job.is_none() {
                                        self.path_ready(ctx);
                                    } else {
                                        self.delay_pending = true;
                                        self.schedule_delay(ctx);
                                        self.queue_services(ctx, true);
                                    }
                                }
                                self.log(2, "线路已恢复".into());
                            }
                        }
                    }
                }
                Net::Problem(e) => self.log(3, e),
                Net::Failed(e) => {
                    self.disconnect();
                    self.problem(&e);
                    return;
                }
                // A manual route or engine change can keep the same node ID.
                // Switched already retires its old offer in the monitor. Do
                // not reject an unrelated new offer with the same target ID.
                Net::Backup { probe, ready }
                    if self.core.as_ref().is_none_or(|c| c.probe != probe) =>
                {
                    if let Some(active) = self.core.as_mut() {
                        active.dispose(ready.core);
                    }
                }
                Net::Backup { ready, .. } | Net::Compatible(ready) => {
                    let id = ready.node.id.clone();
                    if let Err(e) = self.activate(*ready, backup, ctx) {
                        if let Some(net) = &self.network {
                            net.declined(id);
                        }
                        self.log(3, e);
                    }
                }
            }
        }
        let Some(c) = self.core.as_mut() else { return };
        let same = self.p.selected.as_ref() == Some(&c.node);
        if let Some(reason) = kernel_interruption(same, c.child.try_wait()) {
            let node = c.node.clone();
            self.disconnect();
            if same
                && self.p.selected.as_ref() == Some(&node)
                && self.p.restart_kernel
                && self.restarts < 3
            {
                self.restarts += 1;
                let delay = Duration::from_secs(1 << self.restarts);
                self.retry_at = Some((Instant::now() + delay, node));
                ctx.request_repaint_after(delay);
                self.log(
                    3,
                    format!(
                        "{reason}，{} 秒后重试（{}/3）",
                        delay.as_secs(),
                        self.restarts
                    ),
                );
            } else {
                self.problem(&reason)
            }
            return;
        }
        if c.start.elapsed() >= Duration::from_secs(60) {
            self.restarts = 0;
        }
        let mut added = 0u64;
        if let Some(rx) = self.sampling.take() {
            match rx.try_recv().map(|(at, batch)| (at, c.record(&batch))) {
                Ok((at, Some(delta))) => {
                    // Window rendering may pause while a completed sample waits
                    // in the mailbox. Only time between counter reads belongs here.
                    let elapsed = at
                        .saturating_duration_since(c.sample)
                        .as_secs_f32()
                        .max(0.1);
                    for (i, delta) in delta.into_iter().enumerate() {
                        added = added.saturating_add(delta);
                        let r = &mut self.rates[i];
                        if r.len() >= 60 {
                            r.remove(0);
                        }
                        r.push(delta as f32 / elapsed)
                    }
                    c.sample = at;
                }
                Err(TryRecvError::Empty) => self.sampling = Some(rx),
                _ => {}
            }
        }
        if self.sampling.is_none() && self.tick >= self.next_sample {
            let sample = c.sampler();
            let (tx, rx) = mpsc::channel();
            self.sampling = Some(rx);
            let ctx = ctx.clone();
            std::thread::spawn(move || {
                let batch = sample();
                let _ = tx.send((Instant::now(), batch));
                ctx.request_repaint()
            });
            self.next_sample = self.tick + 1.;
        }
        self.record_usage(added);
        if self.usage_pending && self.tick - self.last_usage_save >= 30. {
            self.last_usage_save = self.tick;
            self.dirty = true;
        }
        ctx.request_repaint_after(Duration::from_secs(1));
    }
    fn record_usage(&mut self, added: u64) {
        if added == 0 {
            return;
        }
        let day = crate::migrate::today();
        self.p.daily.retain(|(t, _)| t.saturating_add(30) > day);
        if let Some((_, v)) = self.p.daily.iter_mut().find(|(d, _)| *d == day) {
            *v = v.saturating_add(added)
        } else {
            self.p.daily.push((day, added))
        }
        self.usage_pending = true;
    }
    pub(crate) fn catalog(&mut self) -> std::sync::Arc<Catalog> {
        if let Some(ref index) = self.catalog
            && index.valid(&self.p)
        {
            return index.clone();
        }
        let index = std::sync::Arc::new(Catalog::build(&self.p));
        self.catalog = Some(index.clone());
        index
    }
    // Manual refreshes (including first import) cannot be lost to an active latency test.
    pub(crate) fn refreshing(&self, id: &str) -> bool {
        self.subscription_job
            .as_ref()
            .is_some_and(|j| j.scope == id)
            || self.refresh_queue.iter().any(|q| q == id)
    }
    pub(crate) fn enqueue_refresh(&mut self, id: &str, ctx: &Context) {
        if self.readonly {
            self.notice("配置只读，无法更新订阅", true);
            return;
        }
        if !self.refreshing(id) {
            self.refresh_queue.push_back(id.to_owned());
        }
        self.poll_refresh(ctx);
    }
    pub(crate) fn cancel_refresh(&mut self, id: &str) {
        self.refresh_queue.retain(|q| q != id);
        if self
            .subscription_job
            .as_ref()
            .is_some_and(|j| j.scope == id)
        {
            self.subscription_job = None;
        }
        if let Some(s) = self.p.subs.iter_mut().find(|s| s.id == id) {
            s.attempted = now();
            self.dirty = true;
        }
        self.schedule_refresh();
    }
    pub(crate) fn clear_subscription_records(&mut self) {
        if !self.readonly && !self.p.records.is_empty() {
            self.p.records.clear();
            self.expanded = None;
            self.record_motion.clear();
            self.dirty = true;
        }
    }
    pub(crate) fn schedule_refresh(&mut self) {
        let active = |id: &str| self.p.subs.iter().any(|s| s.enabled && s.id == id);
        self.refresh_queue.retain(|id| active(id));
        if self
            .subscription_job
            .as_ref()
            .is_some_and(|j| !active(&j.scope))
        {
            self.subscription_job = None;
        }
        let time = now();
        let interval = u64::from(self.p.interval) * 3600;
        self.next_auto = self
            .p
            .subs
            .iter()
            .filter(|s| s.enabled)
            .map(|s| {
                s.updated
                    .max(s.attempted)
                    .min(time)
                    .saturating_add(interval)
            })
            .min()
            .unwrap_or(time + interval)
            .max(time);
    }
    fn poll_refresh(&mut self, ctx: &Context) {
        if self.readonly {
            self.refresh_queue.clear();
            return;
        }
        if self.subscription_job.is_some() {
            return;
        }
        let time = now();
        let due = self.p.automatic && self.next_auto <= time;
        if !due && self.refresh_queue.is_empty() {
            if self.p.automatic {
                ctx.request_repaint_after(Duration::from_secs(
                    self.next_auto.saturating_sub(time).clamp(1, 60),
                ));
            }
            return;
        }
        if self.launching.is_some() || self.stopping.is_some() {
            ctx.request_repaint_after(Duration::from_millis(150));
            return;
        }
        let pending = self.refresh_queue.pop_front();
        let next = if let Some(id) = &pending {
            self.p.subs.iter().find(|s| s.enabled && &s.id == id)
        } else {
            self.p
                .subs
                .iter()
                .filter(|s| s.enabled)
                .min_by_key(|s| s.updated.max(s.attempted))
        };
        if let Some(s) = next {
            let proxy = self.core.as_ref().map(|c| c.http);
            let job = Job::Refresh(s.clone(), pending.is_none(), proxy);
            self.subscription_job = Some(Worker::start(job, ctx.clone()));
        } else {
            self.schedule_refresh();
        }
        ctx.request_repaint();
    }
    pub fn check_scope(&mut self) {
        self.schedule_refresh();
        self.catalog = None;
        self.node_motion.invalidate();
        self.picker_motion.invalidate();
        self.invalidate_batch();
        if let Some(work) = &mut self.job {
            work.ping_indices = None;
        }
        self.p.normalize();
        // A removed or disabled target must not come back to life if a
        // later subscription refresh reintroduces it before download ends.
        if self.pending_engine.as_ref().is_some_and(|w| {
            self.p.selected.as_ref() != Some(&w.from)
                || !self
                    .p
                    .nodes()
                    .any(|n| n.id == w.node.id && n.link == w.node.link)
        }) {
            self.pending_engine = None;
        }
        if self
            .after_download
            .as_ref()
            .is_some_and(|(id, _)| self.p.selected.as_ref() != Some(id))
        {
            self.after_download = None;
        }
        if let Some(net) = &self.network {
            net.refresh(&self.p)
        }
        self.dirty = true;
    }
    pub fn poll(&mut self, ctx: &Context) {
        self.poll_port_search();
        if self
            .mapping_write
            .as_ref()
            .is_some_and(|write| write.task.is_finished())
        {
            self.accept_mapping_write();
        }
        self.poll_core(ctx);
        self.expire_sites(Instant::now());
        self.refresh_expired_services(ctx);
        self.poll_download(ctx);
        self.update_poll(ctx);
        for mut work in [
            self.subscription_job.take(),
            self.service_job.take(),
            self.exit_job.take(),
            self.delay_job.take(),
            self.job.take(),
        ]
        .into_iter()
        .flatten()
        {
            let mut closed = false;
            let initial_done = work.done;
            while work.done - initial_done < 48 {
                let ev = match work.receiver.try_recv() {
                    Ok(ev) => ev,
                    Err(std::sync::mpsc::TryRecvError::Empty) => break,
                    Err(_) => {
                        closed = true;
                        break;
                    }
                };
                work.done += 1;
                match ev {
                    Event::NodeExit(index, result) => {
                        if !work.cancel.load(std::sync::atomic::Ordering::Acquire) {
                            self.batch.receive(&mut self.p, index, result);
                        }
                    }
                    Event::Ping(id, ms, tcp) => {
                        let current = self.p.selected.as_ref() == Some(&id)
                            && self.core.as_ref().is_some_and(|c| c.node == id);
                        if work.kind == "live-delay"
                            && (!current
                                || work.scope != id
                                || self.p.tcp_only != tcp
                                || self.ingress_warning()
                                || !self
                                    .network
                                    .as_ref()
                                    .is_some_and(|n| n.verified() && !n.degraded))
                        {
                            continue;
                        }
                        if current && tcp == self.p.tcp_only {
                            self.delay_pending = false;
                        }
                        let idx = if work.total > 32 {
                            let positions = work.ping_indices.get_or_insert_with(|| {
                                self.p
                                    .nodes
                                    .iter()
                                    .enumerate()
                                    .map(|(i, n)| (n.id.clone(), i))
                                    .collect()
                            });
                            positions.get(&id).copied()
                        } else {
                            self.p.nodes.iter().position(|n| n.id == id)
                        };
                        if let Some(i) = idx.filter(|&i| {
                            self.p
                                .nodes
                                .get(i)
                                .is_some_and(|n| n.id == id && self.p.visible(n))
                        }) {
                            self.receive_delay(i, ms, tcp);
                        } else if current
                            && let Some(n) =
                                self.p.session_only.as_deref_mut().filter(|n| n.id == id)
                        {
                            (n.real_ms, n.tcp_ms) = if tcp { (0, ms) } else { (ms, 0) };
                        }
                    }
                    Event::Site(i, ms, at) => {
                        self.site_times[i] = Some(at);
                        if at.elapsed() < crate::exits::SITE_TTL {
                            self.sites[i] = ms;
                            self.live_cache.remember_site(i, ms, at);
                        }
                    }
                    Event::Exit(id, _)
                        if self.p.selected.as_ref() != Some(&id)
                            || self.core.as_ref().is_none_or(|c| c.node != id) =>
                    {
                        continue;
                    }
                    Event::Exit(id, result) => match result {
                        Ok((ip, country)) => {
                            self.live_cache.remember_exit(Instant::now(), &ip, &country);
                            self.dirty |= self.p.confirm_exit(&id, &country);
                            self.exit = Some(ip);
                            self.country = country;
                            if self.page == 0 && self.dialog.is_none() {
                                self.notice("出口检测完成", false)
                            }
                        }
                        Err(e) => {
                            self.exit = None;
                            self.country = "—".into();
                            self.log(3, format!("出口检测：{e}"));
                            if self.page == 0 && self.dialog.is_none() {
                                self.notice(&e, true);
                            }
                        }
                    },
                    Event::Sub(id, mut record, result) => {
                        if !self.p.subs.iter().any(|s| s.id == id && s.enabled) {
                            continue;
                        }
                        let result = result.and_then(|(catalog, q)| {
                            if catalog.skipped > 0 {
                                // A partial first import is useful, but a partial
                                // response must never remove a working endpoint.
                                let known: std::collections::HashSet<_> =
                                    catalog.nodes.iter().map(|n| n.id.as_str()).collect();
                                if self.p.nodes.iter().any(|n| {
                                    n.src_id.as_deref() == Some(&id)
                                        && !known.contains(n.id.as_str())
                                }) {
                                    return Err(format!("保留原列表 · {}", catalog.first_issue));
                                }
                                record.status = format!(
                                    "部分导入 · 跳过 {} 项 · {}",
                                    catalog.skipped, catalog.first_issue
                                );
                            }
                            if !self.p.update_catalog(
                                &id,
                                catalog.nodes,
                                self.core.is_some() || self.launching.is_some(),
                            ) {
                                return Err("没有可用的订阅节点".to_owned());
                            }
                            record.count = self
                                .p
                                .nodes
                                .iter()
                                .filter(|n| n.src_id.as_deref() == Some(&id))
                                .count();
                            Ok((q, catalog.skipped))
                        });
                        if let Some(s) = self.p.subs.iter_mut().find(|s| s.id == id) {
                            s.attempted = record.when;
                        }
                        match result {
                            Ok((q, skipped)) => {
                                if let Some(s) = self.p.subs.iter_mut().find(|s| s.id == id) {
                                    s.usage = q;
                                    s.partial = skipped > 0;
                                    if skipped == 0 {
                                        s.updated = record.when;
                                    }
                                }
                                if skipped == 0 {
                                    self.notice("订阅已更新", false);
                                } else {
                                    self.log(3, record.status.clone());
                                    self.notice(
                                        &format!("已导入 {} 个，跳过 {skipped} 项", record.count),
                                        true,
                                    );
                                }
                            }
                            Err(e) => {
                                record.status = e.clone();
                                record.count = 0;
                                self.log(3, format!("更新订阅「{}」：{e}", record.name));
                                self.notice(&e, true)
                            }
                        }
                        self.p.records.insert(0, record);
                        self.p.records.truncate(SUBSCRIPTION_HISTORY);
                        self.expanded = None;
                        self.record_motion.clear();
                        self.check_scope();
                    }
                }
            }
            if work.kind == "node-exits" && (closed || work.done >= work.total) {
                self.finish_batch();
            } else if work.kind == "service" && work.done == SITES.len() {
                self.sites_complete = true;
            } else if work.done < work.total {
                if work.done - initial_done == 48 {
                    ctx.request_repaint();
                }
                if closed {
                    if work.kind == "sub" {
                        self.cancel_refresh(&work.scope);
                    }
                    self.problem("任务中断")
                } else if work.kind == "sub" {
                    self.subscription_job = Some(work)
                } else if work.kind == "service" {
                    self.service_job = Some(work)
                } else if work.kind == "exit" {
                    self.exit_job = Some(work)
                } else if work.kind == "live-delay" {
                    self.delay_job = Some(work)
                } else {
                    self.job = Some(work)
                }
            }
        }
        self.schedule_delay(ctx);
        self.poll_refresh(ctx);
    }
    pub fn select_live_engine(
        &mut self,
        protocol: &str,
        engine: crate::engine::Engine,
        ctx: &Context,
    ) {
        if self.readonly || self.p.current().is_none_or(|n| n.proto != protocol) {
            self.select_engine(protocol, engine);
            return;
        }
        self.pending_engine = None;
        if self.launching.is_some() || self.stopping.is_some() {
            self.notice("请等待当前连接操作完成", false);
            return;
        }
        if self.core.as_ref().is_some_and(|c| c.name != engine.file()) {
            let node = self.p.current().unwrap().clone();
            self.begin_switch(node, Some(engine), ctx);
        } else {
            if let Some(check) = &mut self.switching {
                check.replace(None);
            }
            self.select_engine(protocol, engine);
        }
    }
    pub fn select_engine(&mut self, protocol: &str, engine: crate::engine::Engine) {
        if self.p.engine_for(protocol) == engine {
            return;
        }
        if self.readonly {
            self.notice("配置只读，未更改内核", true);
            return;
        }
        let previous = choices(&self.p);
        if !self.p.choose_engine(protocol, engine) {
            return;
        }
        if self.p.current().is_some_and(|n| n.proto == protocol) {
            self.after_download = None;
        }
        if self.mapping_write.is_none() {
            self.write_mapping(previous);
        }
    }
    pub(crate) fn choosing_ports(&self) -> bool {
        self.port_search.is_some()
    }
    pub(crate) fn cancel_port_search(&mut self) {
        self.port_search = None;
    }
    pub(crate) fn randomize_ports(&mut self, ctx: &Context) {
        if self.choosing_ports() {
            self.cancel_port_search();
            return;
        }
        if self.readonly {
            self.notice("配置只读，未更改端口", true);
            return;
        }
        if self.saving_ports() {
            self.notice("端口保存中，请稍候", false);
            return;
        }
        let (socks, http) = self.display_ports();
        let exclude = [
            socks,
            http,
            self.p.socks,
            self.p.http,
            self.socks.trim().parse().unwrap_or(0),
            self.http.trim().parse().unwrap_or(0),
        ];
        let (sender, result) = std::sync::mpsc::channel();
        let search = PortSearch {
            draft: (self.socks.clone(), self.http.clone()),
            cancel: Default::default(),
            result,
        };
        let stop = search.cancel.clone();
        let ctx = ctx.clone();
        self.toast.1 = self.tick;
        match std::thread::Builder::new()
            .name("rain-ports".into())
            .spawn(move || {
                let ports = crate::ingress::random_ports(&exclude, &stop);
                if sender.send(ports).is_ok() {
                    ctx.request_repaint();
                }
            }) {
            Ok(_) => self.port_search = Some(search),
            Err(_) => self.notice("无法开始选择端口", true),
        }
    }
    fn poll_port_search(&mut self) {
        let Some(search) = &self.port_search else {
            return;
        };
        if self.readonly
            || self.page != 4
            || self.setting != 0
            || search.draft.0 != self.socks
            || search.draft.1 != self.http
        {
            self.cancel_port_search();
            return;
        }
        let result = match search.result.try_recv() {
            Ok(result) => result,
            Err(std::sync::mpsc::TryRecvError::Empty) => return,
            Err(_) => Err("选择端口中断，请重试".into()),
        };
        self.cancel_port_search();
        match result {
            Ok(ports) => {
                self.socks = ports.socks.to_string();
                self.http = ports.http.to_string();
                self.notice("端口可用，请点击保存端口", false);
            }
            Err(message) => self.notice(&message, true),
        }
    }
    pub(crate) fn save_ports(&mut self) {
        if self.choosing_ports() {
            self.notice("正在选择端口，请稍候", false);
            return;
        }
        if self.readonly {
            self.notice("配置只读，未更改端口", true);
            return;
        }
        if self.launching.is_some() || self.stopping.is_some() {
            self.notice("请在连接操作结束后保存端口", true);
            return;
        }
        let ports = match LocalPorts::parse(&self.socks, &self.http) {
            Ok(ports) => ports,
            Err(message) => {
                self.notice(&message, true);
                return;
            }
        };
        self.socks = ports.socks.to_string();
        self.http = ports.http.to_string();
        // Keep the committed profile, live listeners and recovery journal
        // intact until both the loopback check and the atomic write succeed.
        self.pending_ports = Some(ports);
        if self.mapping_write.is_none() {
            self.write_mapping(choices(&self.p));
        }
    }
    pub(crate) fn reset_ports(&mut self) {
        self.cancel_port_search();
        if !self.readonly {
            self.socks = LocalPorts::DEFAULT.socks.to_string();
            self.http = LocalPorts::DEFAULT.http.to_string();
        }
        self.save_ports();
    }
    pub(crate) fn saving_ports(&self) -> bool {
        self.pending_ports.is_some()
            || self
                .mapping_write
                .as_ref()
                .is_some_and(|w| w.ports.is_some())
    }
    fn write_mapping(&mut self, previous: EngineChoices) -> bool {
        let submitted = choices(&self.p);
        let ports = self.pending_ports.take();
        let live = self.core.as_ref().map(|c| LocalPorts {
            socks: c.socks,
            http: c.http,
        });
        let save_other = self.save_after.is_some()
            || self.usage_pending
            || self.dirty
            || self.unsaved
            || previous != submitted;
        self.usage_pending = false;
        self.save_after = None;
        let mut profile = self.p.clone();
        let path = self.path.clone();
        match std::thread::Builder::new()
            .name("rain-profile".into())
            .spawn(move || {
                let mut rejected = None;
                if let Some(ports) = ports {
                    match crate::ingress::check_settings(ports, live) {
                        Ok(()) => ports.apply(&mut profile),
                        Err(reason) => rejected = Some(reason),
                    }
                }
                if rejected.is_none() || save_other {
                    save_profile(&profile, &path)?;
                }
                Ok(rejected)
            }) {
            Ok(task) => {
                self.mapping_write = Some(ProfileWrite {
                    previous,
                    submitted,
                    ports,
                    task,
                });
                true
            }
            Err(error) => self.save_failed(previous, error),
        }
    }
    fn save_failed(&mut self, previous: EngineChoices, error: std::io::Error) -> bool {
        self.connect_after_ports = None;
        let first = !self.unsaved;
        self.unsaved = true;
        // Keep a single pending snapshot. Re-read the live profile when due,
        // so a delayed retry never overwrites a more recent user change.
        if !self.readonly
            && let Some(delay) = [1., 3., 10., 30., 60.].get(self.save_retries)
        {
            self.save_retries += 1;
            self.save_after.get_or_insert(self.tick + delay);
        }
        if previous != choices(&self.p) {
            (self.p.engines, self.p.extra_engines) = previous;
            self.notice("保存失败，已保留原内核", true);
        } else if first {
            self.notice("保存配置失败", true);
        } else {
            return false;
        }
        self.log(
            3,
            format!(
                "写入配置：{:?}（系统错误 {}）",
                error.kind(),
                error.raw_os_error().unwrap_or_default()
            ),
        );
        false
    }
    fn accept_mapping_write(&mut self) -> bool {
        let Some(ProfileWrite {
            previous,
            submitted,
            ports,
            task,
        }) = self.mapping_write.take()
        else {
            return true;
        };
        let result = task
            .join()
            .unwrap_or_else(|_| Err(std::io::ErrorKind::Other.into()));
        let saved = result.is_ok();
        if let Ok(rejected) = &result {
            self.unsaved = false;
            self.save_retries = 0;
            if let Some(ports) = ports {
                let current = self.pending_ports.is_none()
                    && LocalPorts::parse(&self.socks, &self.http) == Ok(ports);
                if let Some(reason) = rejected {
                    if self.pending_ports.is_none() {
                        self.connect_after_ports = None;
                    }
                    let message = format!("{reason}，未保存");
                    self.log(3, message.clone());
                    if current {
                        self.notice(&message, true);
                    }
                } else {
                    ports.apply(&mut self.p);
                    if current && self.page == 4 && self.dialog.is_none() {
                        let changed = self.display_ports() != (ports.socks, ports.http);
                        let message = match (ports == LocalPorts::DEFAULT, changed) {
                            (true, true) => "默认端口已保存，下次连接生效",
                            (true, false) => "已恢复默认端口",
                            (false, true) => "端口已保存，下次连接生效",
                            (false, false) => "端口已保存",
                        };
                        self.notice(message, false);
                    }
                }
            }
        }
        if choices(&self.p) != submitted || self.pending_ports.is_some() {
            // More input arrived. Keep only the newest complete mapping and
            // roll back to the last successful write if this one also fails.
            let committed = if saved { submitted } else { previous };
            self.write_mapping(committed)
        } else {
            match result {
                Ok(_) => true,
                Err(error) => self.save_failed(previous, error),
            }
        }
    }
    pub(crate) fn finish_mapping(&mut self) -> bool {
        while self.mapping_write.is_some() {
            if !self.accept_mapping_write() {
                return false;
            }
        }
        true
    }
    pub fn flush(&mut self) {
        self.finish_mapping();
        if self.readonly {
            return;
        }
        self.save_after = None;
        self.dirty = false;
        if let Err(error) = save_profile(&self.p, &self.path) {
            self.save_failed(choices(&self.p), error);
        } else {
            self.unsaved = false;
            self.save_retries = 0;
            self.usage_pending = false;
        }
    }
    pub fn paint(&mut self, ctx: &Context, rs: &eframe::egui_wgpu::RenderState) {
        self.tick = ctx.input(|i| i.time);
        if !cfg!(test) && self.tick - self.policy_checked >= 1. {
            self.animations = win32::animations_enabled();
            self.policy_checked = self.tick;
        }
        ctx.data_mut(|d| d.insert_temp(Id::new("rain-motion-enabled"), self.animations));
        let metrics = (ctx.screen_rect().size(), ctx.pixels_per_point());
        let minimized = ctx.input(|i| i.viewport().minimized.unwrap_or(false));
        // On Windows a restore may report a 1x1 client area before the real
        // bounds arrive. Keep the owner and settings responsive in that frame.
        let collapsed = minimized || !metrics.0.is_finite() || metrics.0.min_elem() <= 1.;
        if collapsed
            || self.was_minimized
            || self.viewport_metrics.is_some_and(|old| old != metrics)
        {
            self.node_motion = Default::default();
            self.picker_motion = Default::default();
            self.page_motion.settle(self.page, self.tick);
            self.settings_motion.settle(self.setting, self.tick);
        }
        self.viewport_metrics = Some(metrics);
        self.was_minimized = collapsed;
        if collapsed {
            self.poll(ctx);
            self.save_due(ctx);
            ctx.request_repaint_after(Duration::from_secs(1));
            return;
        }
        self.poll(ctx);
        self.update_wallpaper(ctx, rs);
        if self.last_theme != Some(self.p.optics.dark) {
            let mut v = if self.p.optics.dark {
                Visuals::dark()
            } else {
                Visuals::light()
            };
            v.panel_fill = Color32::TRANSPARENT;
            v.override_text_color = Some(Color32::WHITE);
            v.text_cursor.stroke.color = SKY;
            v.widgets.inactive.corner_radius = CornerRadius::same(10);
            v.widgets.hovered.corner_radius = CornerRadius::same(10);
            v.widgets.active.corner_radius = CornerRadius::same(10);
            ctx.set_visuals(v);
            self.last_theme = Some(self.p.optics.dark);
        }
        if self.mark.is_none() {
            if let Ok(img) = image::load_from_memory(include_bytes!("../assets/Rain-mark.png")) {
                let img = img
                    .resize_exact(80, 80, image::imageops::FilterType::Lanczos3)
                    .to_rgba8();
                self.mark = Some(ctx.load_texture(
                    "rain",
                    ColorImage::from_rgba_unmultiplied([80, 80], &img),
                    TextureOptions::LINEAR,
                ));
            }
        }
        if self.page == 0 || self.dialog == Some(Dialog::Kernel) {
            if let Some(rx) = self.memory_sample.take() {
                match rx.try_recv() {
                    Ok(value) => {
                        self.mem = value.unwrap_or_default()
                            + self.network.as_ref().map_or(0., |n| n.owner_memory())
                    }
                    Err(std::sync::mpsc::TryRecvError::Empty) => self.memory_sample = Some(rx),
                    _ => {}
                }
            }
            if self.memory_sample.is_none() && self.tick - self.last_mem >= 3. {
                self.last_mem = self.tick;
                let (tx, rx) = std::sync::mpsc::channel();
                self.memory_sample = Some(rx);
                let ctx = ctx.clone();
                std::thread::spawn(move || {
                    let _ = tx.send(win32::private_memory());
                    ctx.request_repaint();
                });
            }
            ctx.request_repaint_after(Duration::from_secs(3));
        }
        let g = Glass::new(&self.p.optics);
        let dim = if g.o.dark && g.o.background == Background::Plain {
            0.83
        } else {
            0.
        };
        // Plain dark glass has a known uniform background. No wallpaper
        // sampling, per-label contours or surface bookkeeping are needed.
        let backdrop = if dim > 0. {
            None
        } else {
            self.wall.contrast.clone()
        };
        crate::contrast::begin(ctx, backdrop, &g.o, dim);
        let mut notice_slot = None;
        let layout = CentralPanel::default()
            .frame(Frame::NONE)
            .show(ctx, |ui| {
                let area = ui.max_rect();
                let dim = match (&g.o.background, g.o.dark) {
                    (Background::Plain, true) => 0.83,
                    (Background::Plain, false) => 0.,
                    _ => 0.,
                };
                ui.painter().add(wallpaper_bg_callback(area, dim, g.o.blur));
                let layout = crate::layout::WindowLayout::new(area);
                let rail = layout.sidebar;
                self.rail(ui, &g, rail);
                let rect = layout.content;
                let selected = self.page;
                self.page_motion
                    .update(selected, self.tick, self.animations);
                if self.page_motion.moving() {
                    ctx.request_repaint();
                }
                for pane in self.page_motion.frames() {
                    let opacity = pane.separated_opacity();
                    if opacity == 0. && pane.page != selected {
                        continue;
                    }
                    let dx = (pane.main_offset() * ctx.pixels_per_point()).round()
                        / ctx.pixels_per_point();
                    let mut view = ui.new_child(
                        pane_builder(pane.page != selected || opacity < 0.05)
                            .id_salt(("page", pane.page))
                            .max_rect(rect.translate(vec2(dx, 0.)))
                            .layout(Layout::top_down(Align::Min)),
                    );
                    view.set_clip_rect(area);
                    view.set_opacity(opacity);
                    view.spacing_mut().item_spacing = vec2(0., 14.);
                    view.spacing_mut().scroll.floating = false;
                    view.spacing_mut().scroll.bar_width = 6.;
                    ScrollArea::vertical()
                        .id_salt(("scroll", pane.page))
                        .auto_shrink([false, false])
                        .soft(&mut view, |ui| {
                            ui.set_width(rect.width() - 12.);
                            let mut layer = g.clone();
                            layer.alpha = opacity;
                            layer.card_phase = pane.card_phase();
                            ui.set_opacity(opacity);
                            match pane.page {
                                0 => self.overview(ui, &layer),
                                1 => self.nodes(ui, &layer),
                                2 => self.subscriptions(ui, &layer),
                                3 => self.logs_page(ui, &layer),
                                _ => notice_slot = self.settings(ui, &layer),
                            }
                            // Overview and logs have their own fixed viewport.
                            // Empty trailing space must not create a scrollbar.
                            if matches!(pane.page, 1 | 2) {
                                ui.add_space(12.);
                            }
                        })
                        .wallpaper(&g, opacity);
                }
                if self.page != selected {
                    ctx.request_repaint();
                }
                layout
            })
            .inner;
        self.dialogs(ctx, &g, layout.sidebar);
        self.window_buttons(ctx, &g);
        if self.tick < self.toast.1 {
            let moving = self
                .toast_motion
                .update(self.tick, self.toast.1, self.animations);
            let a = self.toast_motion.alpha.clamp(0., 1.);
            // Fit the complete port error, including its "not saved" suffix.
            // A narrow settings header can use the wider bottom position.
            let fallback = layout.content.shrink(16.);
            let cap = if notice_slot.is_some() { 360. } else { 302. };
            let max_width = fallback.width().clamp(36., cap);
            let job = egui::text::LayoutJob {
                wrap: egui::text::TextWrapping {
                    max_width: max_width - 32.,
                    max_rows: 1,
                    break_anywhere: true,
                    ..Default::default()
                },
                ..egui::text::LayoutJob::simple_singleline(
                    self.toast.0.clone(),
                    semibold(13.),
                    Color32::PLACEHOLDER,
                )
            };
            let text = ctx.fonts(|f| f.layout_job(job));
            let width = (text.size().x.ceil() + 32.).max(100.).min(max_width);
            let (slot, align) = match notice_slot {
                Some(slot) if slot.width() >= width && ctx.screen_rect().contains_rect(slot) => {
                    (slot, Align2::RIGHT_CENTER)
                }
                _ => (fallback, Align2::CENTER_BOTTOM),
            };
            let travel = 1. - self.toast_motion.position;
            let offset = if align == Align2::RIGHT_CENTER {
                -12.
            } else {
                22.
            };
            let rect = align
                .align_size_within_rect(vec2(width, 36.), slot)
                .translate(vec2(0., travel * offset))
                .shrink2(vec2(travel * 8., travel * 3.));
            let p = ctx.layer_painter(LayerId::new(Order::Tooltip, Id::new("notice")));
            p.add(crate::gpu_fx::glass_card_callback(
                rect,
                rect.height() / 2.,
                &g.o,
                a,
            ));
            let ink = g.ink.gamma_multiply(a);
            let bounds = ink_bounds(ctx, &text);
            let origin = if bounds.is_positive() {
                rect.center() - bounds.center().to_vec2()
            } else {
                rect.center() - text.size() * 0.5
            };
            let ppp = ctx.pixels_per_point();
            p.galley(
                pos2(
                    (origin.x * ppp).round() / ppp,
                    (origin.y * ppp).round() / ppp,
                ),
                text,
                ink,
            );
            if moving {
                ctx.request_repaint()
            } else {
                let lead = if self.animations {
                    crate::motion::NoticeMotion::EXIT
                } else {
                    0.
                };
                ctx.request_repaint_after(Duration::from_secs_f64(
                    (self.toast.1 - self.tick - lead).max(0.),
                ))
            }
        }
        self.save_due(ctx);
    }
    pub(crate) fn save_due(&mut self, ctx: &Context) {
        if self.dirty {
            // Only a continuous gesture needs coalescing. A released click is
            // a committed change and should reach the writer on this frame.
            let dragging = self.dialog == Some(Dialog::Appearance)
                && ctx.input(|i| i.pointer.primary_down() && i.focused);
            if dragging && !self.saving_ports() {
                ctx.request_repaint_after(Duration::from_millis(100));
                return;
            }
            self.dirty = false;
            self.save_retries = 0;
            if !self.readonly {
                self.save_after = Some(self.tick);
            }
        }
        if self.mapping_write.is_some() {
            // Keep immediate-mode UI responsive even on a slow filesystem;
            // ordinary profile writes share this path and must wait their turn.
            ctx.request_repaint_after(Duration::from_millis(16));
        } else if let Some(t) = self.save_after {
            if self.tick >= t {
                self.write_mapping(choices(&self.p));
                ctx.request_repaint_after(Duration::from_millis(16));
            } else {
                ctx.request_repaint_after(Duration::from_secs_f64(t - self.tick))
            }
        }
    }
    fn window_buttons(&self, ctx: &Context, g: &Glass) {
        let boxes = crate::layout::window_buttons(ctx.screen_rect());
        let maximized = ctx.input(|i| i.viewport().maximized.unwrap_or(false));
        // A separate layer keeps the frame operable while a sheet is open.
        Area::new(Id::new("rain-window"))
            .order(Order::Tooltip)
            .fade_in(false)
            .constrain(false)
            .fixed_pos(boxes[0].min)
            .movable(false)
            .show(ctx, |ui| {
                ui.set_min_size(boxes[0].union(boxes[2]).size());
                for (i, r) in boxes.into_iter().enumerate() {
                    let hit = g.hit(ui, ("window", i), r);
                    let hover = slide(
                        ui,
                        ("window-hover", i),
                        u8::from(hit.hovered()) as f32,
                        0.12,
                    );
                    let p = ui.painter();
                    let center = r.center();
                    if hover > 0. {
                        p.rect_filled(
                            r.shrink2(vec2(4., 5.)),
                            12.,
                            Color32::from_white_alpha((hover * 32.) as u8),
                        );
                    }
                    let stroke =
                        Stroke::new(1.3_f32, crate::contrast::ink(ctx, ui.layer_id(), r, g.ink));
                    let line = |x, y| {
                        p.line_segment([center - vec2(x, y), center + vec2(x, y)], stroke);
                    };
                    match i {
                        0 => line(5., 0.),
                        1 => {
                            let side = if maximized { 8. } else { 10. };
                            let offset = if maximized { vec2(-1., 1.) } else { Vec2::ZERO };
                            p.rect_stroke(
                                Rect::from_center_size(center + offset, Vec2::splat(side)),
                                2.,
                                stroke,
                                StrokeKind::Inside,
                            );
                            if maximized {
                                p.add(Shape::line(
                                    vec![
                                        center + vec2(-2., -4.5),
                                        center + vec2(4.5, -4.5),
                                        center + vec2(4.5, 2.),
                                    ],
                                    stroke,
                                ));
                            }
                        }
                        _ => {
                            line(4.5, 4.5);
                            line(4.5, -4.5);
                        }
                    }
                    if hit.clicked() {
                        ctx.send_viewport_cmd(match i {
                            0 => ViewportCommand::Minimized(true),
                            1 => ViewportCommand::Maximized(!maximized),
                            _ if self.tray == Some(true)
                                && self.p.close_to_tray
                                && crate::tray::should_hide() =>
                            {
                                ViewportCommand::Visible(false)
                            }
                            _ => ViewportCommand::Close,
                        });
                    }
                }
            });
    }
    fn rail(&mut self, ui: &mut Ui, g: &Glass, r: Rect) {
        g.card(ui, r);
        if let Some(mark) = &self.mark {
            ui.painter().image(
                mark.id(),
                at(r, 13., 14., 34., 34.),
                Rect::from_min_max(Pos2::ZERO, pos2(1., 1.)),
                Color32::WHITE,
            );
        }
        let brand = at(r, 58., 14., 65., 34.);
        stacked_text(
            ui,
            brand,
            ("Rain", 15., g.ink),
            (env!("CARGO_PKG_VERSION"), 10.5, g.muted),
            6.,
            crate::contrast::title_edge(ui.ctx(), brand),
        );
        if g.icon(
            ui,
            "appearance",
            right(r, 14., 16., 30., 30.),
            I::Wallpaper,
            "外观与壁纸",
        ) {
            self.open(Dialog::Appearance)
        }
        let p = ui.painter();
        let names = [
            "概览".into(),
            format!("节点 ({})", self.catalog().active),
            "订阅与用量".into(),
            "日志".into(),
            "设置".into(),
        ];
        let mut page = self.page;
        if g.navigation(
            ui,
            "primary-nav",
            crate::layout::primary_navigation(r),
            &names,
            &mut page,
        ) {
            self.go(page);
        }
        let bar = at(r, 15., r.height() - 51., 176., 36.);
        let diag = g.hit(ui, "kernel", bar);
        let bright = slide(ui, "diag-hover", u8::from(diag.hovered()) as f32, 0.2);
        g.choice_surface(ui, bar.expand(bright * 0.6), 12., bright, 0.);
        if self.core.is_some() {
            let f = (self.tick as f32 / 1.6).fract();
            p.circle_filled(
                bar.left_center() + vec2(15., 0.),
                3. + 4. * ease(f),
                GREEN.gamma_multiply(0.36 * (1. - f)),
            );
            ui.ctx().request_repaint_after(Duration::from_millis(32));
        }
        p.circle_filled(
            bar.left_center() + vec2(15., 0.),
            3.,
            if self.core.is_some() { GREEN } else { g.muted },
        );
        fit_font(
            ui,
            at(bar, 24., 2., bar.width() - 34., 32.),
            self.core.as_ref().map_or("内核未运行", |c| c.name),
            semibold(12.),
            g.ink,
            Align2::LEFT_CENTER,
        );
        if diag.clicked() {
            self.open(Dialog::Kernel)
        }
    }
}
#[cfg(test)]
#[test]
fn reconnect_reuses_exit_but_refreshes_all_sites_even_with_a_warm_cache() {
    let ctx = Context::default();
    let server = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
    let mut app = RainApp::load(
        std::env::temp_dir().join(format!("rain-path-cache-{}.json", std::process::id())),
    );
    app.p = Profile {
        route: 1,
        http: 0,
        socks: 0,
        ..Default::default()
    };
    app.p.nodes = crate::parser::parse_share_links(
        &format!("socks5://{}#local", server.local_addr().unwrap()),
        None,
        "",
    );
    app.p.normalize();
    app.p.nodes[0].real_ms = 42;
    let now = Instant::now();
    assert!(app.live_cache.select(&app.p, "sing-box", now).is_none());
    app.live_cache.remember_exit(now, "192.0.2.1", "FR");
    for i in 0..SITES.len() {
        app.live_cache.remember_site(i, 55, now);
    }
    for missing in [false, true] {
        if missing {
            app.live_cache.remember_site(3, -1, now);
        }
        app.core = Some(crate::core::spawn(&app.p, app.p.current().unwrap()).unwrap());
        app.network = Some(crate::network::Session::for_display());
        app.path_ready(&ctx);
        assert!(app.exit_job.is_none());
        assert_eq!(app.exit.as_deref(), Some("192.0.2.1"));
        assert!(app.delay_job.is_none(), "already measured");
        assert_eq!(app.service_job.as_ref().unwrap().total, SITES.len());
        assert_eq!(app.sites[3], if missing { 0 } else { 55 });
        let started = app.service_job.as_ref().unwrap().cancel.clone();
        app.show_services(&ctx);
        assert!(!started.load(std::sync::atomic::Ordering::Acquire));
        assert!(app.queue_services(&ctx, true));
        assert!(std::sync::Arc::ptr_eq(
            &started,
            &app.service_job.as_ref().unwrap().cancel
        ));
        app.dialog = None;
        app.disconnect();
        assert!(started.load(std::sync::atomic::Ordering::Acquire));
        app.stopping.take().unwrap().join().unwrap().0.unwrap();
        assert!(app.exit.is_none() && app.service_job.is_none());
    }
    server.set_nonblocking(true).unwrap();
    assert!(server.accept().is_err());
}

#[test]
fn service_sheet_starts_stops_and_rechecks_without_accepting_old_replies() {
    use std::sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc,
    };
    let ctx = Context::default();
    let mut app =
        RainApp::load(std::env::temp_dir().join(format!("rain-sheet-{}.json", std::process::id())));
    let worker = |total| {
        let (tx, receiver) = mpsc::channel();
        let cancel = Arc::new(AtomicBool::new(false));
        let w = Worker {
            kernels: [false; crate::engine::Engine::ALL.len()],
            receiver,
            ping_indices: None,
            cancel: cancel.clone(),
            total,
            done: 0,
            kind: "service",
            scope: String::new(),
        };
        (w, tx, cancel)
    };
    let start = |app: &mut RainApp, w| {
        assert_eq!(app.sites, [0; SITES.len()]);
        assert!(app.site_times.iter().all(Option::is_none));
        app.service_job = Some(w);
        true
    };
    app.sites.fill(55);
    let (overview, old, cancelled) = worker(SITES.len());
    app.service_job = Some(overview);
    old.send(Event::Site(0, 99, Instant::now())).unwrap();
    app.reset_services();
    let (full, first, stopped) = worker(SITES.len());
    app.service_action(false, |app| start(app, full));
    app.show_services(&ctx);
    assert!(app.dialog == Some(Dialog::Services));
    assert!(cancelled.load(Ordering::Acquire));
    assert!(old.send(Event::Site(0, 99, Instant::now())).is_err());
    app.show_services(&ctx);
    assert!(!stopped.load(Ordering::Acquire));
    first.send(Event::Site(2, 72, Instant::now())).unwrap();
    app.poll(&ctx);
    assert_eq!(app.sites[2], 72);
    first.send(Event::Site(0, 999, Instant::now())).unwrap();
    app.service_action(false, |_| panic!("stop must never enqueue"));
    app.poll(&ctx);
    assert!(stopped.load(Ordering::Acquire));
    assert!(app.service_job.is_none());
    assert_eq!(app.sites[2], 72);
    assert_eq!(app.sites[0], 0);
    app.dialog = None;
    app.service_action(true, |_| panic!("opening must respect a manual stop"));
    let (second, tx, _) = worker(SITES.len());
    app.service_action(false, |app| start(app, second));
    assert!(first.send(Event::Site(0, 999, Instant::now())).is_err());
    for i in 0..SITES.len() {
        tx.send(Event::Site(i, 120, Instant::now())).unwrap();
    }
    app.poll(&ctx);
    assert_eq!(app.sites, [120; SITES.len()]);
    assert!(app.service_job.is_none());
    app.dialog = None;
    app.service_action(true, |_| panic!("opening must reuse the finished batch"));
    assert_eq!(app.sites, [120; SITES.len()]);
    app.dialog = None;
    app.expire_sites(Instant::now() + crate::exits::SITE_TTL);
    let (fresh, _tx, _) = worker(SITES.len());
    app.service_action(true, |app| start(app, fresh));
    assert_eq!(app.service_job.as_ref().unwrap().total, SITES.len());
    app.reset_services();
    app.show_services(&ctx);
    assert!(app.service_job.is_none());
}

#[test]
fn service_results_expire_in_the_open_view_including_failures() {
    let mut app =
        RainApp::load(std::env::temp_dir().join(format!("rain-ttl-{}.json", std::process::id())));
    let t = Instant::now();
    app.sites[..3].copy_from_slice(&[220, -1, 160]);
    app.site_times[..3].copy_from_slice(&[Some(t), Some(t), Some(t + Duration::from_secs(1))]);
    app.expire_sites(t + Duration::from_millis(119999));
    assert_eq!(&app.sites[..3], &[220, -1, 160]);
    app.expire_sites(t + Duration::from_secs(120));
    assert_eq!(&app.sites[..3], &[0, 0, 160]);
    assert_eq!(&app.site_times[..2], &[None, None]);
    app.reset_services();
    assert!(app.site_times.iter().all(Option::is_none));
}

#[test]
fn applied_switch_is_saved_even_when_the_same_reply_reports_an_error() {
    let path = std::env::temp_dir().join(format!("rain-mode-ack-{}.json", std::process::id()));
    let mut app = RainApp::load(path);
    app.p = Profile::default();
    app.dirty = false;
    app.network = Some(crate::network::Session::for_display());

    // The bridge died before the user enabled the system proxy. The proxy
    // switch really took effect, so its preference must not be discarded just
    // because the same reply also reports the lost bridge.
    let changed = app.acknowledge_mode(
        ModeChange::System(true),
        Modes {
            system: true,
            tun: false,
        },
        Some("TUN 桥接意外退出".into()),
    );
    assert!(changed);
    assert!(app.p.system_proxy);
    assert!(app.dirty);
    assert!(app.toast.0.contains("TUN 桥接意外退出"));

    let mut app = RainApp::load(
        std::env::temp_dir().join(format!("rain-mode-ack-failed-{}.json", std::process::id())),
    );
    app.p = Profile::default();
    app.dirty = false;
    app.network = Some(crate::network::Session::for_display());
    let changed = app.acknowledge_mode(
        ModeChange::System(true),
        Modes::default(),
        Some("系统代理启动失败".into()),
    );
    assert!(!changed);
    assert!(!app.p.system_proxy);
    assert!(!app.dirty);
}

#[test]
fn configured_singbox_is_not_replaced_by_xray_for_a_pinned_hysteria2_node() {
    let path = std::env::temp_dir().join(format!("rain-engine-choice-{}.json", std::process::id()));
    let mut app = RainApp::load(path);
    let pin = "a".repeat(64);
    app.p.nodes = crate::parser::parse_share_links(
        &format!("hysteria2://secret@example.com:443?pinSHA256={pin}&sni=example.com#pinned"),
        None,
        "",
    );
    app.p.normalize();
    app.p.selected = Some(app.p.nodes[0].id.clone());
    assert!(
        app.p
            .choose_engine("Hysteria2", crate::engine::Engine::SingBox)
    );
    app.start_connection(&Context::default());
    assert!(app.launching.is_none() && app.core.is_none());
    assert!(
        app.toast.0.contains("sing-box") && app.toast.0.contains("证书指纹"),
        "missing engine reason: {}",
        app.toast.0
    );
}

impl eframe::App for RainApp {
    fn raw_input_hook(&mut self, _: &Context, input: &mut RawInput) {
        // Pace only frames that winit already requested. No idle timer and no
        // catch-up burst after a missed frame, minimization or a long pause.
        const PERIOD: Duration = Duration::from_nanos(1_000_000_000 / 120);
        if input.viewport().minimized == Some(true) || input.viewport().close_requested() {
            self.next_frame = None;
            return;
        }
        let start = Instant::now();
        let deadline = self.next_frame.unwrap_or(start);
        if deadline > start {
            std::thread::sleep(deadline - start);
        }
        let now = Instant::now();
        let base = if now.saturating_duration_since(deadline) > Duration::from_millis(1) {
            now
        } else {
            deadline
        };
        self.next_frame = Some(base + PERIOD);
        input.predicted_dt = PERIOD.as_secs_f32();
        // eframe timestamps input before this hook, so account for the wait.
        if let Some(t) = &mut input.time {
            *t += (now - start).as_secs_f64();
        }
    }
    fn update(&mut self, ctx: &Context, frame: &mut eframe::Frame) {
        #[cfg(feature = "frame-trace")]
        let start = std::time::Instant::now();
        if self.tray.is_none() {
            self.tray = Some(!crate::tray::isolated() && crate::tray::attach(frame));
            if self.tray == Some(false) && !crate::tray::isolated() {
                self.log(3, "托盘初始化失败，关闭窗口将退出".into());
            }
        }
        if self.tray == Some(true)
            && self.p.close_to_tray
            && crate::tray::should_hide()
            && ctx.input(|i| i.viewport().close_requested())
        {
            ctx.send_viewport_cmd(ViewportCommand::CancelClose);
            ctx.send_viewport_cmd(ViewportCommand::Visible(false));
        }
        if let Some(rs) = frame.wgpu_render_state() {
            self.paint(ctx, rs);
            let scale = ctx.pixels_per_point();
            if self.frame_scale != Some(scale) && win32::style_frame(frame, scale) {
                self.frame_scale = Some(scale);
            }
        }
        #[cfg(feature = "frame-trace")]
        crate::frame_trace::record(self, ctx, start);
    }
    fn on_exit(&mut self) {
        self.cancel_port_search();
        // Signal cancellation before waiting on a downloader, profile write or
        // switch. A pending handoff must not start taking over Windows on exit.
        if let Some(stop) = self.launch_cancel.take() {
            stop.store(true, std::sync::atomic::Ordering::Release);
        }
        if let Some(net) = &self.network {
            net.cancel();
        }
        if let Some(sw) = &self.switching {
            sw.cancel();
        }
        #[cfg(feature = "frame-trace")]
        crate::frame_trace::save();
        self.download = None;
        self.after_download = None;
        self.stop_job();
        self.subscription_job = None;
        self.finish_batch();
        self.cancel_delay();
        self.exit_job = None;
        self.service_job = None;
        self.switching = None;
        if let Some(worker) = self.launch_handle.take() {
            let (_, tail) = finish_launch(worker, self.launching.take());
            self.record_usage(tail);
        }
        let mut incomplete = self
            .network
            .take()
            .is_some_and(|mut net| net.stop().is_err());
        if let Some(task) = self.stopping.take() {
            match task.join() {
                Ok((result, tail)) => {
                    incomplete |= result.is_err();
                    self.record_usage(tail);
                }
                Err(_) => incomplete = true,
            }
        }
        if !cfg!(test) {
            let journal = self.path.with_file_name("system-proxy.json");
            if crate::recovery::recover(&journal).is_err()
                || (incomplete && crate::recovery::owner_running(&journal))
            {
                crate::recovery::warn();
            }
        }
        if let Some(mut core) = self.core.take() {
            self.record_usage(core.unrecorded_bytes());
        }
        self.finish_mapping();
        if self.dirty || self.unsaved || self.save_after.is_some() || self.usage_pending {
            self.flush()
        }
        if !cfg!(test) && !self.readonly && self.path.is_file() {
            self.live_cache.store(&self.path);
        }
    }
}
