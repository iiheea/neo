//! UI-thread policy and queue. A queued archive has no worker or open port.
//! Only an explicit install/download request can enter this queue.
use super::*;
use crate::model::now;
use egui::Align2;

const DAY: u64 = 24 * 60 * 60;
const TRUST: Duration = Duration::from_secs(20 * 60);
const ONLINE: Duration = Duration::from_secs(90);

#[derive(Default, Clone, Serialize, Deserialize)]
#[serde(default)]
struct Record {
    attempted: u64,
    checked: u64,
    latest: String,
    announced: String,
    skipped: String,
}
impl Record {
    fn due(&self, t: u64) -> bool {
        self.attempted == 0
            || t.saturating_sub(self.attempted) >= DAY
            || self.attempted > t.saturating_add(DAY)
    }
    fn newer(&self, local: Option<&str>) -> bool {
        let version = crate::update::version;
        match (local.and_then(version), version(&self.latest)) {
            (Some(current), Some(stable)) => stable > current,
            _ => false,
        }
    }
    fn available(&self, local: Option<&str>) -> bool {
        self.skipped != self.latest && self.newer(local)
    }
    fn remind(&self, local: Option<&str>) -> bool {
        self.announced != self.latest && self.available(local)
    }
}

#[derive(Clone, Serialize, Deserialize)]
#[serde(default)]
pub(crate) struct Preferences {
    history: [Record; 2],
    retry: [u64; 2],
}
impl Default for Preferences {
    fn default() -> Self {
        Self {
            history: Default::default(),
            retry: [0; 2],
        }
    }
}
#[derive(Default)]
pub(crate) struct Center {
    // These are never populated from the checkpoint or user preferences.
    trusted: [Option<(Instant, Manifest)>; 2],
    waiting: [Option<Manifest>; 2],
    paused: [bool; 2],
    error: [Option<String>; 2],
    notice: [bool; 2],
    scanned: bool,
    online: Option<Instant>,
}

impl RainApp {
    pub(crate) fn updating(&self, engine: Engine) -> bool {
        self.kernels.waiting[engine.id()].is_some()
            || self.download.as_ref().is_some_and(|d| {
                d.running && d.engine == engine && !matches!(d.purpose, Purpose::Check { .. })
            })
    }
    pub(crate) fn installing(&self, engine: Engine) -> bool {
        self.download
            .as_ref()
            .is_some_and(|d| d.installing() && d.engine == engine)
    }
    pub(crate) fn updating_route(&self, engine: Engine) -> bool {
        self.installing(engine) || (self.p.tun && self.installing(Engine::SingBox))
    }
    pub(crate) fn old_connections(&self, engine: Engine) -> usize {
        self.core
            .as_ref()
            .and_then(|c| c.relay.as_ref())
            .map_or(0, |r| r.old_connections(engine.file()))
    }
    fn busy_reason(&self, engine: Engine) -> Option<std::borrow::Cow<'static, str>> {
        use std::borrow::Cow::{Borrowed, Owned};
        if let Some(c) = &self.core {
            if c.name == engine.file() {
                return Some(Borrowed("当前主内核"));
            }
            if engine == Engine::SingBox
                && self
                    .network
                    .as_ref()
                    .map_or(self.p.tun, |n| n.reserves_tun(self.p.tun))
            {
                return Some(Borrowed("TUN 使用中"));
            }
            if let Some(relay) = &c.relay
                && relay.busy(engine.file())
            {
                let n = relay.old_connections(engine.file());
                return Some(if n == 0 {
                    Borrowed("旧内核退出中")
                } else {
                    Owned(format!("{n} 条旧连接"))
                });
            }
        }
        if self.stopping.is_some() {
            return Some(Borrowed("正在断开"));
        }
        if self.launching.is_some() {
            return Some(Borrowed("正在连接"));
        }
        if self.switching.is_some() {
            return Some(Borrowed("正在切换"));
        }
        if let Some(j) = self.job.as_ref().filter(|j| j.kernels[engine.id()]) {
            return Some(Borrowed(if j.kind == "node-exits" {
                "检测出口"
            } else {
                "兼容测速"
            }));
        }
        in_use(engine).then_some(Borrowed("正在使用或退出"))
    }
    pub(crate) fn kernel_busy(&self, engine: Engine) -> bool {
        self.busy_reason(engine).is_some()
    }

    pub(crate) fn installed_engines(&mut self) -> [bool; Engine::ALL.len()] {
        if let Some((when, values)) = self.installed_hint {
            if (0. ..1.).contains(&(self.tick - when)) {
                return values;
            }
        }
        let values = Engine::ALL.map(|e| crate::core::binary(e.file()).is_file());
        self.installed_hint = Some((self.tick, values));
        values
    }
    fn kernel_cache(&self, engine: Engine) -> PathBuf {
        self.path
            .parent()
            .unwrap_or(Path::new("."))
            .join("downloads")
            .join(engine.file())
    }
    fn plan(&self, automatic: bool) -> Plan {
        let prefs = &self.p.kernel_updates;
        let active = self
            .core
            .as_ref()
            .filter(|_| {
                self.network
                    .as_ref()
                    .is_some_and(|n| n.verified() && !n.degraded)
            })
            .map(|c| c.probe);
        let borrow = if self.core.is_none()
            && self.launching.is_none()
            && self.stopping.is_none()
            && !automatic
        {
            self.p
                .current()
                .map(|node| Box::new((self.p.session(), node.clone())))
        } else {
            None
        };
        Plan {
            active,
            borrow,
            system: false,
            retry: prefs.retry,
        }
    }
    // Only this process's recent official release can authorize an offline
    // recheck. The checkpoint itself is just a hint; verified() reads all bytes.
    fn cached_transfer(&self, engine: Engine, purpose: Purpose) -> (Option<Manifest>, bool) {
        if purpose != Purpose::Fetch {
            return (None, false);
        }
        let Some((_, release)) = self.kernels.trusted[engine.id()]
            .as_ref()
            .filter(|(t, _)| t.elapsed() < TRUST)
        else {
            return (None, false);
        };
        let full = fs::metadata(self.kernel_cache(engine).join("archive.zip.part"))
            .is_ok_and(|f| f.is_file() && f.len() == release.size);
        (Some(release.clone()), full)
    }
    fn begin(&mut self, ctx: &Context, engine: Engine, purpose: Purpose) -> bool {
        let i = engine.id();
        if self.readonly {
            self.notice("配置只读，无法更新内核", true);
            return false;
        }
        if self.download.as_ref().is_some_and(|d| d.running) {
            self.notice("已有内核任务进行中", false);
            return false;
        }
        let automatic = matches!(purpose, Purpose::Check { automatic: true });
        let mut plan = Plan::empty();
        let trusted = match purpose {
            Purpose::Install => {
                if self.kernel_busy(engine) {
                    return false;
                }
                let Some(m) = self.kernels.waiting[i].take() else {
                    return false;
                };
                Some(m)
            }
            _ => {
                let (trusted, complete) = self.cached_transfer(engine, purpose);
                if !complete {
                    plan = self.plan(automatic);
                }
                if !complete && plan.active.is_none() && plan.borrow.is_none() && !plan.system {
                    if !automatic {
                        self.notice("请先选择可用节点", true);
                        self.kernels.error[i] = Some("无可用节点".into());
                    }
                    return false;
                }
                if self.kernels.waiting[i].is_some() {
                    self.notice("已校验，空闲后自动安装", false);
                    return false;
                }
                trusted
            }
        };
        if trusted.is_none() {
            self.p.kernel_updates.history[i].attempted = now();
            self.dirty = true;
        }
        if !automatic {
            self.kernels.error[i] = None;
        }
        if purpose == Purpose::Fetch {
            self.kernels.paused[i] = false;
            if self
                .after_download
                .as_ref()
                .is_some_and(|(_, expected)| *expected != engine)
            {
                self.after_download = None
            }
            if self
                .pending_engine
                .as_ref()
                .is_some_and(|w| w.expected != engine)
            {
                self.pending_engine = None
            }
        }
        self.download = Some(Download::start(
            engine,
            self.kernel_cache(engine),
            crate::core::binary(engine.file()),
            ctx.clone(),
            purpose,
            plan,
            trusted,
        ));
        ctx.request_repaint();
        true
    }
    pub(crate) fn request_kernel(&mut self, ctx: &Context, engine: Engine) {
        self.begin(ctx, engine, Purpose::Fetch);
    }
    pub(crate) fn check_kernel(&mut self, ctx: &Context, engine: Engine) {
        self.begin(ctx, engine, Purpose::Check { automatic: false });
    }
    fn forget_continuation(&mut self, engine: Engine) {
        if self
            .pending_engine
            .as_ref()
            .is_some_and(|w| w.expected == engine)
        {
            self.pending_engine = None
        }
        if self
            .after_download
            .as_ref()
            .is_some_and(|(_, expected)| *expected == engine)
        {
            self.after_download = None
        }
    }
    fn discard(&mut self, engine: Engine) {
        let i = engine.id();
        self.forget_continuation(engine);
        self.kernels.waiting[i] = None;
        self.kernels.error[i] = None;
        self.kernels.paused[i] = false;
        clear_cache(&self.kernel_cache(engine));
        if self
            .download
            .as_ref()
            .is_some_and(|d| !d.running && d.engine == engine)
        {
            self.download = None
        }
    }
    fn finish_kernel(&mut self, ctx: &Context, state: State) {
        let work = self.download.take().unwrap();
        let engine = work.engine;
        let label = engine.label();
        let i = engine.id();
        let automatic = matches!(work.purpose, Purpose::Check { automatic: true });
        let check = matches!(work.purpose, Purpose::Check { .. });
        for (index, t) in work.retry.iter().copied().enumerate() {
            if t > 0 {
                self.p.kernel_updates.retry[index] = t;
                self.dirty = true;
            }
        }
        if let Some(m) = &work.known {
            let info = &mut self.p.kernel_updates.history[i];
            info.checked = now();
            info.latest = m.version.trim_start_matches('v').to_owned();
            if !automatic {
                info.announced = info.latest.clone();
                info.skipped.clear();
            }
            self.kernels.notice[i] = automatic;
            self.kernels.trusted[i] = Some((Instant::now(), m.clone()));
            self.dirty = true;
        }
        match state {
            State::Listed(version) => {
                let info = &mut self.p.kernel_updates.history[i];
                info.checked = now();
                info.latest = version.trim_start_matches('v').to_owned();
                if self.kernels.trusted[i]
                    .as_ref()
                    .is_some_and(|(_, m)| m.version != version)
                {
                    self.kernels.trusted[i] = None
                }
                self.kernels.notice[i] = true;
                self.dirty = true;
            }
            State::Checked => {
                if !automatic {
                    let v = &self.p.kernel_updates.history[i].latest;
                    let text = if self.p.kernel_updates.history[i].newer(self.inventory.get(engine))
                    {
                        format!("{label} {v} 可更新")
                    } else {
                        format!("{label} 官方稳定版 {v}")
                    };
                    self.notice(&text, false)
                }
            }
            State::Cached(m) => {
                self.kernels.waiting[i] = Some(m);
                self.kernels.paused[i] = false;
                if let Some(why) = self.busy_reason(engine) {
                    self.notice(&format!("{label} 已校验，{why}，空闲后安装"), false);
                    self.log(1, format!("{label} 已校验，{why}，等待空闲"));
                }
            }
            State::Installed(ref v) | State::Current(ref v) => {
                self.installed_hint = None;
                self.inventory.next_check = None;
                self.inventory.stamps[i] = None;
                self.inventory.versions[i] = Some(v.clone());
                self.kernels.waiting[i] = None;
                self.kernels.paused[i] = false;
                self.kernels.notice[i] = false;
                let message = if matches!(state, State::Installed(_)) {
                    "已安装"
                } else {
                    "无需更新"
                };
                self.log(1, format!("{label} {v} {message}"));
                self.notice(&format!("{label} {v} {message}"), false);
                self.resume_switch(engine, ctx);
                if let Some((id, expected)) = self.after_download.take()
                    && expected == engine
                    && self.p.current().is_some_and(|n| {
                        n.id == id && Engine::selected(&self.p, n).ok() == Some(engine)
                    })
                    && self.core.is_none()
                    && self.launching.is_none()
                    && self.stopping.is_none()
                {
                    self.start_connection(ctx)
                }
            }
            State::Failed(e) => {
                if !automatic {
                    self.kernels.error[i] = Some(e.clone());
                }
                if !check {
                    self.forget_continuation(engine);
                    self.kernels.paused[i] = work.cache.join("archive.zip.part").is_file();
                }
                if !automatic {
                    self.notice(
                        &format!("{label} {}失败", if check { "检查" } else { "更新" }),
                        true,
                    );
                    self.log(3, format!("{label} 内核管理 · {e}"));
                }
            }
            State::Paused => {
                self.forget_continuation(engine);
                if !check {
                    self.kernels.paused[i] = true;
                    self.log(1, format!("{label} 更新已暂停"));
                }
            }
            State::Cancelled => {
                if !check {
                    self.forget_continuation(engine);
                    self.kernels.paused[i] = false
                }
            }
            _ => {}
        }
    }
    fn remind_kernels(&mut self) {
        if self.was_minimized || self.tick < self.toast.1 || self.dialog.is_some() {
            return;
        }
        for engine in Engine::ALL {
            let i = engine.id();
            if !self.kernels.notice[i] {
                continue;
            }
            let Some(local) = self.inventory.get(engine) else {
                continue;
            };
            self.kernels.notice[i] = false;
            let info = &mut self.p.kernel_updates.history[i];
            if info.remind(Some(local)) {
                info.announced = info.latest.clone();
                let message = format!("{} {} 可更新", engine.label(), info.latest);
                self.dirty = true;
                self.notice(&message, false);
                self.log(1, message);
                break;
            }
        }
    }
    pub(crate) fn poll_download(&mut self, ctx: &Context) {
        if let Some(state) = self.download.as_mut().and_then(Download::poll) {
            self.finish_kernel(ctx, state);
        }
        if self.download.as_ref().is_some_and(|d| d.running) {
            ctx.request_repaint_after(Duration::from_millis(250));
            return;
        }
        for engine in Engine::ALL {
            if self.kernels.waiting[engine.id()].is_some()
                && !self.kernel_busy(engine)
                && self.begin(ctx, engine, Purpose::Install)
            {
                return;
            }
        }
        if cfg!(test) || self.readonly {
            return;
        }
        let online = self.p.route != 2
            && self
                .network
                .as_ref()
                .is_some_and(|n| n.verified() && !n.degraded)
            && self.core.is_some()
            && self.stopping.is_none()
            && self.switching.is_none();
        if !online {
            self.kernels.online = None;
            return;
        }
        if self
            .kernels
            .online
            .get_or_insert_with(Instant::now)
            .elapsed()
            < ONLINE
        {
            return;
        }
        let t = now();
        let needed = Engine::ALL.map(|e| {
            let i = e.id();
            self.p.kernel_updates.history[i].due(t) && self.kernels.waiting[i].is_none()
        });
        if needed.contains(&true) || self.kernels.notice.contains(&true) {
            self.inventory.refresh(ctx);
        }
        self.remind_kernels();
        if self.job.is_some() || self.service_job.is_some() || self.download.is_some() {
            return;
        }
        for engine in Engine::ALL {
            let i = engine.id();
            if needed[i]
                && self.inventory.get(engine).is_some()
                && self.begin(ctx, engine, Purpose::Check { automatic: true })
            {
                return;
            }
        }
    }

    pub(crate) fn scan_kernel_cache(&mut self) {
        if !self.kernels.scanned && !cfg!(test) {
            self.kernels.scanned = true;
            for e in Engine::ALL {
                if !self.updating(e) && self.kernel_cache(e).join("archive.zip.part").is_file() {
                    self.kernels.paused[e.id()] = true;
                }
            }
        }
    }
    pub(crate) fn kernel_tile_height(&self, engine: Engine, installed: bool) -> f32 {
        let i = engine.id();
        let local = self.inventory.get(engine);
        if self.kernels.waiting[i].is_some()
            || self.kernels.paused[i]
            || self.p.kernel_updates.history[i].newer(local)
            || self.kernels.error[i].is_some()
            || !installed
        {
            78.
        } else {
            52.
        }
    }
    pub(crate) fn kernel_tile(
        &mut self,
        ui: &mut Ui,
        g: &Glass,
        r: Rect,
        engine: Engine,
        installed: bool,
    ) {
        let i = engine.id();
        let here = self.download.as_ref().filter(|d| {
            d.running
                && d.engine == engine
                && !matches!(d.purpose, Purpose::Check { automatic: true })
        });
        let active = here.is_some();
        let waiting = self.kernels.waiting[i].is_some();
        let paused = self.kernels.paused[i];
        let local = self.inventory.get(engine);
        let meta = &self.p.kernel_updates.history[i];
        let available = meta.available(local);
        let newer = meta.newer(local);
        let title = match local {
            Some(v) if installed => format!("{}  {v}", engine.label()),
            _ => format!(
                "{}  {}",
                engine.label(),
                if installed { "已安装" } else { "未安装" }
            ),
        };
        let stage = here.map(|d| match d.purpose {
            Purpose::Check { .. } => "检查中",
            Purpose::Fetch => "更新中",
            Purpose::Install => "安装中",
        });
        let sub = if waiting {
            self.busy_reason(engine).map_or_else(
                || "等待安装".into(),
                |reason| format!("{reason} · 空闲后安装"),
            )
        } else if active {
            String::new()
        } else if let Some(error) = &self.kernels.error[i] {
            error.clone()
        } else if paused {
            "已暂停".into()
        } else if newer {
            format!(
                "{} {}",
                if available { "可更新" } else { "已跳过" },
                meta.latest
            )
        } else {
            String::new()
        };
        let secondary = if waiting || paused {
            "取消"
        } else if available && !active {
            "跳过此版"
        } else {
            "检查更新"
        };
        let primary = if let Some(stage) = stage {
            stage
        } else if waiting {
            "待安装"
        } else if paused {
            "继续"
        } else if !installed {
            "下载内核"
        } else if newer {
            "下载更新"
        } else if self.kernels.error[i].is_some() {
            "重试检查"
        } else {
            "检查更新"
        };
        let has_secondary = !active && (waiting || paused || newer || !installed);
        let id = ("kernel-download", i);
        let mut button = ui.new_child(egui::UiBuilder::new().id_salt(id).max_rect(r));
        if self.download.as_ref().is_some_and(|d| d.running) || self.readonly {
            button.disable()
        }
        g.inset(ui, card_surface(r, g.card_phase), 12.);
        let width = r.width() - 124.;
        let top = if sub.is_empty() {
            (r.height() - 20.) * 0.5
        } else {
            15.
        };
        g.text(ui, at(r, 13., top, width, 20.), &title, 14.);
        if !sub.is_empty() {
            let detail = at(r, 13., 42., width, 20.);
            let marker = if self.kernels.error[i].is_some() || waiting {
                Some(GOLD)
            } else {
                available.then_some(g.green)
            };
            g.status_line(ui, detail, &sub, 12., marker);
            if self.kernels.error[i].is_some() || waiting {
                ui.interact(
                    detail,
                    ui.id().with(("kernel-details", i)),
                    egui::Sense::hover(),
                )
                .on_hover_text(sub);
            }
        }
        let top = if has_secondary {
            7.
        } else {
            (r.height() - 32.) * 0.5
        };
        let clicked = if waiting {
            fit(
                ui,
                right(r, 11., top, 88., 32.),
                primary,
                12.,
                g.muted,
                Align2::CENTER_CENTER,
            );
            false
        } else {
            g.button(
                &button,
                id,
                right(r, 11., top, 88., 32.),
                primary,
                available,
            )
        };
        let extra = has_secondary
            && g.button(
                &button,
                ("kernel-other", i),
                right(r, 11., 41., 88., 29.),
                secondary,
                false,
            );
        if clicked {
            if paused || newer || !installed {
                self.request_kernel(ui.ctx(), engine)
            } else {
                self.check_kernel(ui.ctx(), engine)
            }
        } else if extra {
            if waiting || paused {
                self.discard(engine)
            } else if available {
                let info = &mut self.p.kernel_updates.history[i];
                info.skipped = info.latest.clone();
                self.dirty = true;
            } else {
                self.check_kernel(ui.ctx(), engine)
            }
        }
    }
    pub(crate) fn kernel_progress(&mut self, ui: &mut Ui, g: &Glass) {
        let Some(d) = self
            .download
            .as_ref()
            .filter(|d| !matches!(d.purpose, Purpose::Check { automatic: true }))
        else {
            return;
        };
        let engine = d.engine;
        let running = d.running;
        let can_pause = d.purpose == Purpose::Fetch;
        let text = match &d.state {
            State::Preparing => "检查官方版本…".into(),
            State::Downloading(n, t) => {
                format!("{} / {}", crate::model::bytes(*n), crate::model::bytes(*t))
            }
            State::Verifying => "正在校验…".into(),
            State::Installing => "正在备份和安装…".into(),
            State::Paused => "已暂停".into(),
            State::Failed(_) => "更新失败".into(),
            _ => String::new(),
        };
        let line = row(ui, 48.);
        let area = at(
            line,
            0.,
            0.,
            line.width() - if can_pause { 175. } else { 88. },
            48.,
        );
        let route = d.access.map(Access::label).unwrap_or("本机");
        let text = format!("{} · {route} · {text}", engine.label());
        fit(ui, area, &text, 13., g.ink, Align2::LEFT_CENTER);
        ui.interact(
            area,
            ui.id().with("kernel-progress-hint"),
            egui::Sense::hover(),
        )
        .on_hover_text(format!("{text}\n{}", d.fallback.as_deref().unwrap_or("")).trim());
        if can_pause
            && g.button(
                ui,
                "kernel-resume",
                right(line, 83., 7., 78., 34.),
                if running { "暂停" } else { "继续" },
                false,
            )
        {
            if running {
                self.download.as_ref().unwrap().pause();
                self.forget_continuation(engine);
            } else {
                self.request_kernel(ui.ctx(), engine)
            }
        }
        if g.button(
            ui,
            "kernel-cancel",
            right(line, 0., 7., 72., 34.),
            "取消",
            false,
        ) {
            if running {
                self.download.as_ref().unwrap().cancel();
                self.forget_continuation(engine);
            } else {
                self.discard(engine)
            }
        }
    }
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn offline_retry_requires_live_metadata_and_a_complete_verified_archive() {
        let p = std::env::temp_dir().join(format!("rain-offline-check-{}", std::process::id()));
        fs::create_dir(&p).unwrap();
        let mut app = RainApp::load(p.join("profile.json"));
        let engine = Engine::SingBox;
        let cache = app.kernel_cache(engine);
        let data = b"complete sample";
        let m = Manifest {
            version: "1.2.3".into(),
            size: data.len() as u64,
            url: "https://example.invalid/package".into(),
            sha256: format!("{:x}", Sha256::digest(data)),
            asset: None,
        };
        checkpoint(&cache, &m).unwrap();
        let part = cache.join("archive.zip.part");
        fs::write(&part, data).unwrap();
        let cached = |app: &RainApp| app.cached_transfer(engine, Purpose::Fetch);
        assert_eq!(cached(&app), (None, false));
        app.kernels.trusted[engine.id()] = Some((Instant::now() - TRUST, m.clone()));
        assert_eq!(cached(&app), (None, false));
        app.kernels.trusted[engine.id()] = Some((Instant::now(), m.clone()));
        assert_eq!(cached(&app), (Some(m.clone()), true));
        assert_eq!(
            app.cached_transfer(Engine::Xray, Purpose::Fetch),
            (None, false)
        );
        for automatic in [true, false] {
            assert_eq!(
                app.cached_transfer(engine, Purpose::Check { automatic }),
                (None, false)
            );
        }
        let stop = AtomicU8::new(0);
        assert_eq!(verified(&cache, &m, &stop).unwrap(), part);
        fs::write(&part, &data[1..]).unwrap();
        assert_eq!(cached(&app), (Some(m.clone()), false));
        fs::write(&part, vec![0; data.len()]).unwrap();
        assert!(cached(&app).1);
        assert!(verified(&cache, &m, &stop).is_err() && !part.exists());
        assert!(!cached(&app).1);
        drop(app);
        fs::remove_dir_all(p).unwrap();
    }
    #[test]
    fn frequency_version_and_announcement_are_distinct() {
        let mut info = Record::default();
        assert!(info.due(100));
        info.attempted = 100;
        assert!(!info.due(100 + DAY - 1));
        assert!(info.due(100 + DAY));
        assert!(!info.due(90));
        info.latest = "1.9.11".into();
        assert!(!info.remind(None));
        assert!(!info.remind(Some("1.10.1")));
        assert!(info.remind(Some("1.9.9")));
        info.announced = info.latest.clone();
        assert!(!info.remind(Some("1.9.9")));
        assert!(info.available(Some("1.9.9")));
        info.skipped = info.latest.clone();
        assert!(!info.available(Some("1.9.9")));
        info.latest = "1.10.2".into();
        assert!(info.remind(Some("1.9.9")));
    }
    #[test]
    fn update_route_is_automatic_without_opening_an_idle_node_in_background() {
        let mut app = RainApp::load(
            std::env::temp_dir().join(format!("rain-route-settings-{}.json", std::process::id())),
        );
        app.p.add_manual(crate::parser::parse_share_links(
            "socks5://127.0.0.1:9",
            None,
            "",
        ));
        app.p.normalize();
        let quiet = app.plan(true);
        assert!(quiet.active.is_none() && quiet.borrow.is_none() && !quiet.system);
        let manual = app.plan(false);
        assert!(manual.active.is_none() && manual.borrow.is_some() && !manual.system);
        assert!(app.download.is_none());
    }
    #[test]
    fn obsolete_switches_do_not_disable_checks_or_authorize_direct_downloads() {
        for was_enabled in [true, false] {
            let legacy = serde_json::json!({
                "daily": was_enabled, "temporary": !was_enabled, "direct": was_enabled,
                "retry": [52, 93],
                "history": [{"latest":"1.2.3","skipped":"1.2.3","attempted":12,"announced":"1.2.3"},{}]
            });
            let prefs: Preferences = serde_json::from_value(legacy).unwrap();
            let saved = serde_json::to_value(&prefs).unwrap();
            for key in ["daily", "temporary", "direct"] {
                assert!(saved.get(key).is_none());
            }
            let back: Preferences = serde_json::from_value(saved).unwrap();
            assert_eq!(back.retry, [52, 93]);
            assert_eq!(back.history[0].latest, "1.2.3");
            assert!(!back.history[0].due(13));
            assert!(back.history[0].due(12 + DAY));
            assert!(!back.history[0].available(Some("1.2.1")));
        }
    }
}
