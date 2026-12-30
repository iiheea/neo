use crate::{
    glass::*,
    gpu_fx::{VulkanFx, wallpaper_bg_callback},
    icons::IconKind as I,
    model::*,
    network::Modes,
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
    Steam,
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
    confirm_ports: bool,
    task: std::thread::JoinHandle<std::io::Result<()>>,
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
    confirm_ports: bool,
    unsaved: bool,
    save_retries: usize,
    tray: Option<bool>,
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
    pub(crate) batch: crate::exits::Batch,
    pub(crate) exit_job: Option<Worker>,
    pub(crate) service_job: Option<Worker>,
    pub(crate) steam: crate::steam::Diagnostics,
    pub sites: [i32; 12],
    pub service_mode: usize,
    site_times: [Option<Instant>; SITES.len()],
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
            confirm_ports: false,
            unsaved: false,
            save_retries: 0,
            tray: None,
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
            dirty: false,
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
            batch: Default::default(),
            exit_job: None,
            service_job: None,
            steam: Default::default(),
            sites: [0; 12],
            service_mode: 1,
            site_times: [None; SITES.len()],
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
            && crate::proxy::recover(&app.path.with_file_name("system-proxy.json")).is_err()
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
            self.node_motion = Default::default();
            // Do not move a previous page's feedback to another anchor.
            self.toast.1 = self.tick;
            self.page = page;
            self.entered = self.tick;
        }
    }
    pub(crate) fn stop_job(&mut self) {
        // A completed ping is already visible. Preserve that prefix on both
        // manual cancellation and window close; never mark pending rows failed.
        if let Some(work) = self.job.take() {
            self.finish_measurements(&work);
        }
    }
    fn finish_measurements(&mut self, work: &Worker) {
        if work.kind == "test" && work.done > 0 {
            self.dirty = true;
        }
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
    pub(crate) fn reset_services(&mut self) {
        // Drop the old receiver too: late replies must never colour a new path.
        self.service_job = None;
        self.steam.reset();
        self.sites = [0; SITES.len()];
        self.site_times.fill(None);
    }
    fn expire_sites(&mut self, now: Instant) {
        for (i, at) in self.site_times.iter().enumerate() {
            if at.is_some_and(|t| now.saturating_duration_since(t) >= crate::exits::SITE_TTL) {
                self.sites[i] = 0;
            }
        }
    }
    pub(crate) fn site_age(&self, index: usize) -> Option<u64> {
        self.site_times[index].map(|v| v.elapsed().as_secs())
    }
    pub(crate) fn service_path(&self) -> &'static str {
        if self.service_mode == 0 {
            "强制代理"
        } else {
            ROUTES[self.p.route]
        }
    }
    fn load_sites(&mut self) {
        self.sites = self.live_cache.sites(self.service_mode);
        self.site_times = self.live_cache.observed(self.service_mode);
        self.expire_sites(Instant::now());
    }
    pub(crate) fn change_service_mode(&mut self, ctx: &Context) {
        self.reset_services();
        if self.network.as_ref().is_some_and(|n| n.healthy) {
            self.load_sites();
            self.queue_services(ctx, false);
        }
    }
    pub fn services(&mut self, ui: &Ui) {
        if self.service_job.take().is_some() {
            return;
        }
        self.reset_services();
        self.live_cache.forget_mode(self.service_mode);
        if !self.queue_services(ui.ctx(), false) {
            self.notice("未连接，无法检测该路径", true)
        }
    }
    pub(crate) fn show_services(&mut self, ctx: &Context) {
        self.open(Dialog::Services);
        self.expire_sites(Instant::now());
        // If the overview is still measuring, its completion starts the rest.
        if self.service_job.is_none() {
            self.queue_services(ctx, false);
        }
    }
    fn pending_sites(&self, automatic: bool) -> [bool; SITES.len()] {
        let overview = automatic && self.dialog != Some(Dialog::Services);
        std::array::from_fn(|i| self.sites[i] == 0 && (!overview || i < OVERVIEW_SITES))
    }
    fn queue_services(&mut self, ctx: &Context, automatic: bool) -> bool {
        if let Some(c) = &self.core
            && self.network.as_ref().is_some_and(|n| n.healthy)
        {
            let port = if self.service_mode == 0 {
                c.probe
            } else {
                c.http
            };
            let pending = self.pending_sites(automatic);
            if pending.contains(&true) {
                self.service_job = Some(Worker::start(
                    Job::Services {
                        port,
                        pending,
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
    // A new path owns fresh receivers. Queued replies from the old path
    // (even A -> B -> A) cannot land on this connection.
    fn path_ready(&mut self, ctx: &Context) {
        self.exit_job = None;
        self.exit = None;
        self.country = "—".into();
        self.reset_services();
        if let Some(c) = &self.core
            && self.network.as_ref().is_some_and(|n| n.healthy)
        {
            if let Some((ip, country)) = self.live_cache.select(&self.p, c.name, Instant::now()) {
                self.exit = Some(ip);
                self.country = country;
            } else {
                self.refresh_exit(ctx);
            }
            self.load_sites();
            if !self.ingress_warning() {
                self.queue_services(ctx, true);
            }
        }
    }
    pub(crate) fn refresh_exit(&mut self, ctx: &Context) {
        if let Some(c) = &self.core
            && self.network.as_ref().is_some_and(|n| n.healthy)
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
            None => match crate::engine::Engine::selected(&self.p, &n) {
                Ok(e) => e,
                Err(e) => {
                    self.problem(&e);
                    return;
                }
            },
        };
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
            mapping,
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
        let net = self.network.as_ref().ok_or("连接已关闭")?;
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
        if net.healthy {
            self.network.as_mut().unwrap().degraded = false;
            self.path_ready(ctx);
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
        self.reset_services();
        self.exit_job = None;
    }
    pub fn connect(&mut self, ui: &Ui) {
        self.restarts = 0;
        self.connect_ctx(ui.ctx());
    }
    pub fn connect_ctx(&mut self, ctx: &Context) {
        self.retry_at = None;
        if self.core.is_some() || self.launching.is_some() {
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
        self.reset_services();
        self.live_cache.forget_sites();
        self.live_cache.forget_exit();
        self.exit_job = None;
        self.exit = None;
        self.country = "—".into();
        if !self.ingress_warning()
            && self
                .network
                .as_ref()
                .is_some_and(|n| n.healthy && !n.degraded)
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
        // Automatic continuations are one-way. A stale completion must never
        // turn a newer start into a disconnect or overlap a pending teardown.
        if self.core.is_some() || self.launching.is_some() || self.stopping.is_some() {
            return;
        }
        self.retry_at = None;
        // A connection must not consume a choice that failed to commit.
        if !self.finish_mapping() {
            return;
        }
        let Some(n) = self.p.current().cloned() else {
            self.notice("请先导入并选择节点", true);
            return;
        };
        match crate::engine::Engine::selected(&self.p, &n) {
            Ok(engine)
                if self.updating_route(engine)
                    || self
                        .download
                        .as_ref()
                        .is_some_and(|d| d.installing() && d.engine.supports(&n.proto)) =>
            {
                self.notice("内核更新中，请稍后连接", false);
                return;
            }
            Ok(engine) if !crate::core::binary(engine.file()).is_file() => {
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
            Err(e) => {
                self.problem(&e);
                return;
            }
            _ => {}
        }
        self.p.active_rules = Some((self.p.bypass_china, self.p.route_overrides.clone()));
        let p = self.p.session();
        let (tx, rx) = std::sync::mpsc::channel();
        self.launching = Some(rx);
        let ctx = ctx.clone();
        let stop = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
        self.launch_cancel = Some(stop.clone());
        self.launch_handle = Some(std::thread::spawn(move || {
            let result = crate::core::launch(&p, &n, &stop);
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
                Err(_) => {
                    self.reconnect = false;
                    self.retry_at = None;
                    self.problem("网络清理异常，请检查系统设置");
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
                Ok(Ok(c)) if Some(&c.node) == self.p.selected.as_ref() => {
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
                    self.notice("连接失败，请查看日志", true);
                    self.log(3, e);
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
                    let net = self.network.as_mut().unwrap();
                    let previous = net.active;
                    net.acknowledged(change, active);
                    self.retain_checks(active);
                    if let Some(e) = error {
                        self.problem(&e)
                    } else {
                        change.save(&mut self.p);
                        self.dirty = true;
                        self.log_modes(active)
                    }
                    if previous != active {
                        self.ingress_changed(ctx);
                    }
                }
                Net::Reachability { probe, issue } => {
                    if self.core.as_ref().is_some_and(|c| c.probe == probe) {
                        let net = self.network.as_mut().unwrap();
                        if net.degraded != issue.is_some() {
                            net.degraded = issue.is_some();
                            // Drop stale replies from before this transition. A failed
                            // path check does not prove that every service failed.
                            self.reset_services();
                            self.live_cache.forget_sites();
                            if let Some(reason) = issue {
                                self.log(3, format!("线路连续检测失败：{reason}"));
                            } else {
                                if !self.ingress_warning() {
                                    self.queue_services(ctx, true);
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
        if self.readonly || self.subscription_job.is_some() {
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
        if self
            .mapping_write
            .as_ref()
            .is_some_and(|write| write.task.is_finished())
        {
            self.accept_mapping_write();
        }
        self.poll_core(ctx);
        self.steam.poll(self.dialog == Some(Dialog::Steam));
        self.expire_sites(Instant::now());
        self.poll_download(ctx);
        self.update_poll(ctx);
        for mut work in [
            self.subscription_job.take(),
            self.service_job.take(),
            self.exit_job.take(),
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
                        }
                    }
                    Event::Site(i, ms, at) => {
                        self.site_times[i] = Some(at);
                        if at.elapsed() < crate::exits::SITE_TTL {
                            self.sites[i] = ms;
                            self.live_cache.remember_site(self.service_mode, i, ms, at);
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
            } else if work.done < work.total {
                if work.done - initial_done == 48 {
                    ctx.request_repaint();
                }
                if closed {
                    if work.kind == "sub" {
                        self.cancel_refresh(&work.scope);
                    }
                    self.finish_measurements(&work);
                    self.problem("任务中断")
                } else if work.kind == "sub" {
                    self.subscription_job = Some(work)
                } else if work.kind == "service" {
                    self.service_job = Some(work)
                } else if work.kind == "exit" {
                    self.exit_job = Some(work)
                } else {
                    self.job = Some(work)
                }
            } else if work.kind == "service" && self.dialog == Some(Dialog::Services) {
                self.queue_services(ctx, false);
            } else {
                self.finish_measurements(&work);
            }
        }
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
    pub(crate) fn save_ports(&mut self) {
        if self.readonly {
            self.notice("配置只读，未更改端口", true);
        } else if self.p.ports(&self.socks, &self.http) {
            self.confirm_ports = true;
            self.save_after = Some(self.tick);
        } else {
            self.notice("请输入两个不同的有效端口", true);
        }
    }
    fn write_mapping(&mut self, previous: EngineChoices) -> bool {
        self.usage_pending = false;
        let submitted = choices(&self.p);
        let confirm_ports = std::mem::take(&mut self.confirm_ports);
        self.save_after = None;
        let profile = self.p.clone();
        let path = self.path.clone();
        match std::thread::Builder::new()
            .name("rain-profile".into())
            .spawn(move || save_profile(&profile, &path))
        {
            Ok(task) => {
                self.mapping_write = Some(ProfileWrite {
                    previous,
                    submitted,
                    confirm_ports,
                    task,
                });
                true
            }
            Err(error) => self.save_failed(previous, error),
        }
    }
    fn save_failed(&mut self, previous: EngineChoices, error: std::io::Error) -> bool {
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
            confirm_ports,
            task,
        }) = self.mapping_write.take()
        else {
            return true;
        };
        let result = task
            .join()
            .unwrap_or_else(|_| Err(std::io::ErrorKind::Other.into()));
        let saved = result.is_ok();
        if saved {
            self.unsaved = false;
            self.save_retries = 0;
            if confirm_ports && !self.confirm_ports && self.page == 4 && self.dialog.is_none() {
                self.notice("端口已保存", false);
            }
        }
        if choices(&self.p) != submitted {
            // More input arrived. Keep only the newest complete mapping and
            // roll back to the last successful write if this one also fails.
            let committed = if saved { submitted } else { previous };
            if saved && choices(&self.p) == committed {
                return true;
            }
            self.confirm_ports |= confirm_ports && !saved;
            self.write_mapping(committed)
        } else {
            match result {
                Ok(()) => true,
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
            let (slot, align) = match notice_slot {
                Some(slot) if slot.width() >= 100. && ctx.screen_rect().contains_rect(slot) => {
                    (slot, Align2::RIGHT_CENTER)
                }
                _ => (layout.content.shrink(16.), Align2::CENTER_BOTTOM),
            };
            let max_width = slot.width().clamp(36., 302.);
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
            if dragging && !self.confirm_ports {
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
fn reconnect_reuses_exit_and_starts_only_missing_site_checks() {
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
    let now = Instant::now();
    assert!(app.live_cache.select(&app.p, "sing-box", now).is_none());
    app.live_cache.remember_exit(now, "192.0.2.1", "FR");
    for i in 0..SITES.len() {
        app.live_cache.remember_site(app.service_mode, i, 55, now);
    }
    for missing in [false, true] {
        if missing {
            app.live_cache.remember_site(app.service_mode, 3, -1, now);
        }
        app.core = Some(crate::core::spawn(&app.p, app.p.current().unwrap()).unwrap());
        app.network = Some(crate::network::Session::for_display());
        app.path_ready(&ctx);
        assert!(app.exit_job.is_none());
        assert_eq!(app.exit.as_deref(), Some("192.0.2.1"));
        assert_eq!(
            app.service_job.as_ref().map(|w| w.total),
            missing.then_some(1)
        );
        assert_eq!(app.sites[3], if missing { 0 } else { 55 });
        if missing {
            let started = app.service_job.as_ref().unwrap().cancel.clone();
            app.show_services(&ctx);
            assert!(std::sync::Arc::ptr_eq(
                &started,
                &app.service_job.as_ref().unwrap().cancel
            ));
        } else {
            app.sites.fill(0);
            assert!(app.queue_services(&ctx, true));
            assert_eq!(app.service_job.take().unwrap().total, OVERVIEW_SITES);
            app.sites[..OVERVIEW_SITES].fill(55);
            app.sites[0] = -1;
            app.open(Dialog::Services);
            assert_eq!(
                app.pending_sites(false),
                std::array::from_fn(|i| i >= OVERVIEW_SITES)
            );
            app.dialog = None;
        }
        app.disconnect();
        app.stopping.take().unwrap().join().unwrap().0.unwrap();
        assert!(app.exit.is_none() && app.service_job.is_none());
    }
    server.set_nonblocking(true).unwrap();
    assert!(server.accept().is_err());
}

#[test]
fn service_results_expire_in_the_open_view_including_failures() {
    let mut app =
        RainApp::load(std::env::temp_dir().join(format!("rain-ttl-{}.json", std::process::id())));
    assert_eq!(app.service_mode, 1);
    let t = Instant::now();
    app.sites[..3].copy_from_slice(&[220, -1, 160]);
    app.site_times[..3].copy_from_slice(&[Some(t), Some(t), Some(t + Duration::from_secs(1))]);
    app.expire_sites(t + Duration::from_millis(119999));
    assert_eq!(&app.sites[..3], &[220, -1, 160]);
    app.expire_sites(t + Duration::from_secs(120));
    assert_eq!(&app.sites[..3], &[0, 0, 160]);
    assert_eq!(&app.pending_sites(false)[..3], &[true, true, false]);
    app.reset_services();
    assert!(app.site_times.iter().all(Option::is_none));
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
        self.exit_job = None;
        self.service_job = None;
        self.steam.reset();
        self.switching = None;
        if let Some(worker) = self.launch_handle.take() {
            let (_, tail) = finish_launch(worker, self.launching.take());
            self.record_usage(tail);
        }
        if let Some(mut net) = self.network.take() {
            let _ = net.stop();
        }
        if let Some(task) = self.stopping.take() {
            if let Ok((_, tail)) = task.join() {
                self.record_usage(tail);
            }
        }
        if let Some(mut core) = self.core.take() {
            self.record_usage(core.unrecorded_bytes());
        }
        self.finish_mapping();
        if self.dirty || self.unsaved || self.save_after.is_some() || self.usage_pending {
            self.flush()
        }
    }
}
