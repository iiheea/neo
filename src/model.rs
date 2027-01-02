use crate::{
    engine::{Engine, LEGACY, PROTOCOLS},
    parser::ProxyNode,
};
use serde::{Deserialize, Serialize};
use std::{fs, io, path::Path};

pub const SUBSCRIPTION_HISTORY: usize = 50;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) struct LocalPorts {
    pub socks: u16,
    pub http: u16,
}
impl LocalPorts {
    pub const DEFAULT: Self = Self {
        socks: 10808,
        http: 10809,
    };
    const MIN: u16 = 1024;

    pub fn parse(socks: &str, http: &str) -> Result<Self, String> {
        let read = |name: &str, value: &str| {
            let text = value.trim();
            if text.is_empty() {
                return Err(format!("请填写 {name} 端口"));
            }
            if text.bytes().all(|c| c.is_ascii_digit())
                && let Ok(port) = text.parse::<u16>()
                && port >= Self::MIN
            {
                return Ok(port);
            }
            Err(format!("{name} 端口须为 {}–65535 的整数", Self::MIN))
        };
        let socks = read("SOCKS5", socks)?;
        let http = read("HTTP", http)?;
        if socks == http {
            return Err("SOCKS5 和 HTTP 端口不能相同".into());
        }
        Ok(Self { socks, http })
    }
    pub fn apply(self, p: &mut Profile) {
        (p.socks, p.http) = (self.socks, self.http);
    }
}

#[derive(Clone, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub enum Background {
    #[default]
    Rain,
    Plain,
    File(std::path::PathBuf),
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq)]
#[serde(default)]
pub struct Optics {
    pub dark: bool,
    pub background: Background,
    pub bezel: f32,
    pub blur: f32,
    pub tint: f32,
}
impl Default for Optics {
    fn default() -> Self {
        Self {
            dark: true,
            background: Background::Rain,
            bezel: 85.,
            blur: 0.,
            tint: 47.,
        }
    }
}

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct Subscription {
    pub id: String,
    pub name: String,
    pub url: String,
    pub enabled: bool,
    pub updated: u64,
    #[serde(default)]
    pub attempted: u64,
    /// Only a partial catalogue was imported. Do not relabel it as a full
    /// successful refresh if the UI is reopened or history is pruned.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub partial: bool,
    #[serde(flatten)]
    pub usage: SubscriptionUsage,
}

/// Keep the original JSON "quota": [used, total]. A balance is not a counter.
#[derive(Clone, Copy, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub struct SubscriptionUsage {
    pub quota: Option<(u64, u64)>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub remaining: Option<u64>,
}
impl SubscriptionUsage {
    pub fn from_counters(upload: Option<u64>, download: Option<u64>, total: Option<u64>) -> Self {
        let used = match (upload, download) {
            (Some(up), Some(down)) => up.checked_add(down),
            (u, d) => u.or(d),
        };
        Self {
            quota: used.map(|n| (n, total.unwrap_or_default())),
            remaining: None,
        }
    }
}
#[derive(Clone, Default, Serialize, Deserialize)]
pub struct Record {
    pub name: String,
    pub when: u64,
    pub source: String,
    pub count: usize,
    pub elapsed: u64,
    pub status: String,
    pub trigger: String,
}

#[derive(Clone, Serialize, Deserialize)]
#[serde(default)]
pub struct Profile {
    pub optics: Optics,
    pub nodes: Vec<ProxyNode>,
    pub subs: Vec<Subscription>,
    pub primary: Option<String>,
    pub selected: Option<String>,
    // A missing preference is a legacy profile. An explicit "" means all
    // sources, even when a primary subscription is configured.
    pub node_scope: Option<String>,
    #[serde(skip)]
    pub node_filter: usize,
    #[serde(skip)]
    pub(crate) had_saved_delays: bool,
    // A provider can withdraw the current endpoint while its streams are live.
    // It belongs to this session only, never to the refreshed list on disk.
    #[serde(skip)]
    pub(crate) session_only: Option<Box<ProxyNode>>,
    pub backups: Vec<String>,
    pub route: usize,
    pub socks: u16,
    pub http: u16,
    pub dns: String,
    pub bypass_china: bool,
    pub(crate) route_overrides: crate::routing::Overrides,
    #[serde(skip)]
    pub(crate) bridge_port: Option<u16>,
    #[serde(skip)]
    pub(crate) active_rules: Option<(bool, crate::routing::Overrides)>,
    pub system_proxy: bool,
    pub tun: bool,
    pub close_to_tray: bool,
    pub restart_kernel: bool,
    pub(crate) kernel_updates: crate::kernels::Preferences,
    pub repair_proxy: bool,
    pub tcp_only: bool,
    pub interval: u16,
    pub automatic: bool,
    pub records: Vec<Record>,
    pub daily: Vec<(u64, u64)>,
    pub engines: [usize; LEGACY.len()],
    pub extra_engines: std::collections::BTreeMap<String, usize>,
    #[serde(default)]
    pub sing_box_defaults: bool,
}
impl Default for Profile {
    fn default() -> Self {
        Self {
            optics: Optics::default(),
            nodes: vec![],
            subs: vec![],
            primary: None,
            selected: None,
            node_scope: None,
            node_filter: 0,
            had_saved_delays: false,
            session_only: None,
            backups: vec![],
            route: 0,
            socks: LocalPorts::DEFAULT.socks,
            http: LocalPorts::DEFAULT.http,
            dns: "223.5.5.5".into(),
            bypass_china: true,
            route_overrides: Default::default(),
            bridge_port: None,
            active_rules: None,
            system_proxy: false,
            tun: false,
            close_to_tray: false,
            restart_kernel: false,
            kernel_updates: Default::default(),
            repair_proxy: false,
            tcp_only: false,
            interval: 12,
            automatic: false,
            records: vec![],
            daily: vec![],
            engines: [Engine::SingBox.id(); LEGACY.len()],
            extra_engines: Default::default(),
            sing_box_defaults: true,
        }
    }
}
pub(crate) struct NodeGroupSummary<'a> {
    pub id: Option<&'a str>,
    pub name: &'a str,
    pub count: usize,
    pub representative: &'a ProxyNode,
    pub indices: &'a [usize],
}

impl Profile {
    pub(crate) fn routing(&self) -> (bool, &crate::routing::Overrides) {
        self.active_rules.as_ref().map_or(
            (self.bypass_china, &self.route_overrides),
            |(enabled, list)| (*enabled, list),
        )
    }
    pub(crate) fn rules_pending(&self) -> bool {
        self.routing() != (self.bypass_china, &self.route_overrides)
    }
    pub fn session(&self) -> Self {
        let (china, rules) = self.routing();
        Self {
            http: self.http,
            socks: self.socks,
            dns: self.dns.clone(),
            route: self.route,
            bypass_china: china,
            route_overrides: rules.clone(),
            engines: self.engines,
            extra_engines: self.extra_engines.clone(),
            tcp_only: self.tcp_only,
            repair_proxy: self.repair_proxy,
            system_proxy: self.system_proxy,
            tun: self.tun,
            ..Default::default()
        }
    }
    pub fn engine_for(&self, protocol: &str) -> Engine {
        let id = LEGACY
            .iter()
            .position(|&p| p == protocol)
            .map(|i| self.engines[i])
            .or_else(|| self.extra_engines.get(protocol).copied());
        id.and_then(|id| Engine::ALL.get(id).copied())
            .filter(|engine| engine.supports(protocol))
            .unwrap_or(Engine::SingBox)
    }
    pub fn choose_engine(&mut self, protocol: &str, engine: Engine) -> bool {
        if !PROTOCOLS.contains(&protocol) || !engine.supports(protocol) {
            return false;
        }
        if let Some(i) = LEGACY.iter().position(|&p| p == protocol) {
            self.engines[i] = engine.id();
        } else {
            self.extra_engines.insert(protocol.to_owned(), engine.id());
        }
        true
    }

    pub fn read(path: &Path) -> io::Result<Self> {
        if fs::metadata(path).is_ok_and(|m| m.len() > 64 * 1024 * 1024) {
            return Err(io::ErrorKind::InvalidData.into());
        }
        let mut p: Self = match fs::read(path) {
            Ok(bytes) => serde_json::from_slice(&bytes)?,
            Err(e) if e.kind() == io::ErrorKind::NotFound => return Ok(Self::default()),
            Err(e) => return Err(e),
        };
        // Retain the legacy field and all glass settings; Rain now has one theme.
        p.optics.dark = true;
        p.optics.tint = p.optics.tint.clamp(0., 100.);
        p.optics.blur = p.optics.blur.clamp(0., 16.);
        p.optics.bezel = p.optics.bezel.clamp(0., 200.);
        if p.socks < LocalPorts::MIN || p.http < LocalPorts::MIN || p.http == p.socks || p.route > 2
        {
            return Err(io::ErrorKind::InvalidData.into());
        }
        p.interval = p.interval.clamp(1, 720);
        // Native defaults, or the all-Xray preset written by the 0.3.1
        // importer. Once saved, explicit choices survive the next launch.
        if !p.sing_box_defaults
            && (p.engines == [0, 0, 0, 1, 0] || (p.engines == [0; 5] && p.extra_engines.is_empty()))
        {
            p.engines.fill(Engine::SingBox.id());
        }
        p.sing_box_defaults = true;
        for engine in &mut p.engines {
            if *engine >= Engine::ALL.len() {
                *engine = Engine::SingBox.id();
            }
        }
        p.extra_engines.retain(|name, id| {
            !LEGACY.contains(&name.as_str())
                && (!PROTOCOLS.contains(&name.as_str())
                    || Engine::ALL.get(*id).is_some_and(|e| e.supports(name)))
        });
        p.records.truncate(SUBSCRIPTION_HISTORY);
        for node in &mut p.nodes {
            // Loading a pre-0.3.5 profile performs a one-time removal of stale
            // readings. Do not clear confirmed exits or change the selection.
            p.had_saved_delays |= node.real_ms != 0 || node.tcp_ms != 0;
            node.real_ms = 0;
            node.tcp_ms = 0;
            node.restore_endpoint();
        }
        p.normalize();
        Ok(p)
    }
    pub fn save(&self, path: &Path) -> io::Result<()> {
        self.commit(path, false)
    }
    pub fn save_new(&self, path: &Path) -> io::Result<()> {
        self.commit(path, true)
    }
    fn commit(&self, path: &Path, create_only: bool) -> io::Result<()> {
        use std::io::Write;
        if self.session_only.is_some() {
            let mut saved = self.clone();
            saved.release_session_node();
            return saved.commit(path, create_only);
        }
        let name = path.file_name().ok_or(io::ErrorKind::InvalidInput)?;
        let dir = path
            .parent()
            .filter(|p| !p.as_os_str().is_empty())
            .unwrap_or(Path::new("."));
        fs::create_dir_all(dir)?;
        // Windows can virtualize AppData onto a different volume. Resolve the
        // directory once, before writing, so both names use the same volume.
        let target = dir.canonicalize()?.join(name);
        let nonce = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap_or_default()
            .as_nanos();
        let staging = target.with_extension(format!("{}.{}.new", std::process::id(), nonce));
        let mut file = fs::File::create_new(&staging)?;
        let result = (|| {
            file.write_all(&serde_json::to_vec(self)?)?;
            file.sync_all()?;
            drop(file);
            if create_only {
                // First import must never replace a concurrently created profile.
                fs::hard_link(&staging, &target)
            } else {
                fs::rename(&staging, &target)
            }
        })();
        if create_only || result.is_err() {
            let _ = fs::remove_file(&staging);
        }
        result
    }
    pub fn visible(&self, n: &ProxyNode) -> bool {
        n.src_id
            .as_ref()
            .is_none_or(|id| self.subs.iter().any(|s| s.enabled && &s.id == id))
    }
    pub fn nodes(&self) -> impl Iterator<Item = &ProxyNode> {
        self.nodes.iter().filter(|n| self.visible(n))
    }
    pub fn current(&self) -> Option<&ProxyNode> {
        let id = self.selected.as_ref()?;
        self.nodes
            .iter()
            .find(|n| &n.id == id && self.visible(n))
            .or_else(|| {
                self.session_only
                    .as_deref()
                    .filter(|n| &n.id == id && self.visible(n))
            })
    }
    pub fn add_manual(&mut self, mut incoming: Vec<ProxyNode>) -> usize {
        let mut ids: std::collections::HashSet<_> = self
            .nodes
            .iter()
            .filter(|n| n.src_id.is_none())
            .map(|n| n.id.clone())
            .collect();
        incoming.retain(|n| n.src_id.is_none() && ids.insert(n.id.clone()));
        let count = incoming.len();
        self.nodes.extend(incoming);
        count
    }
    pub fn confirm_exit(&mut self, id: &str, raw: &str) -> bool {
        if self.selected.as_deref() != Some(id) {
            return false;
        }
        let Some(node) = self.nodes.iter_mut().find(|n| n.id == id) else {
            return false;
        };
        Self::record_exit(node, raw)
    }
    pub(crate) fn record_exit(node: &mut ProxyNode, raw: &str) -> bool {
        let Some((country, _)) = crate::regions::lookup(raw) else {
            return false;
        };
        if node.exit.confirmed && node.exit.country_code == country {
            return false;
        }
        node.exit.confirmed = true;
        node.exit.country_code = country.to_owned();
        node.exit.ip.clear();
        node.refresh_region();
        true
    }
    pub fn primary(&self) -> Option<&Subscription> {
        self.subs
            .iter()
            .find(|s| Some(&s.id) == self.primary.as_ref() && s.enabled)
    }
    pub(crate) fn node_scope(&self) -> &str {
        self.node_scope
            .as_deref()
            .or(self.primary.as_deref())
            .unwrap_or_default()
    }
    pub fn normalize(&mut self) {
        crate::routing::normalize(&mut self.route_overrides);
        if self.session_only.as_ref().is_some_and(|n| {
            self.selected.as_ref() != Some(&n.id)
                || !self.visible(n)
                || self.nodes.iter().any(|live| live.id == n.id)
        }) {
            self.session_only = None;
        }
        if self.primary().is_none() {
            self.primary = self.subs.iter().find(|s| s.enabled).map(|s| s.id.clone());
        }
        if let Some(scope) = self.node_scope.as_deref()
            && !(scope.is_empty()
                || scope == "manual" && self.nodes.iter().any(|n| n.src_id.is_none())
                || self.subs.iter().any(|s| s.enabled && s.id == scope))
        {
            self.node_scope = Some(self.primary.clone().unwrap_or_default());
        }
        if self.node_filter > 3 {
            self.node_filter = 0;
        }
        if self.current().is_none() {
            let first = self
                .nodes()
                .min_by_key(|n| n.src_id != self.primary)
                .map(|n| n.id.clone());
            self.selected = first;
        }
        let old = std::mem::take(&mut self.backups);
        for id in old {
            if self.backups.len() < 5
                && self.selected.as_ref() != Some(&id)
                && !self.backups.contains(&id)
                && self.nodes().any(|n| n.id == id)
            {
                self.backups.push(id)
            }
        }
    }
    pub fn replace(&mut self, id: &str, mut new: Vec<ProxyNode>) -> bool {
        if new.is_empty() || !self.subs.iter().any(|s| s.id == id) {
            return false;
        }
        let mut ids = std::collections::HashSet::new();
        new.retain(|n| n.src_id.as_deref() == Some(id) && ids.insert(n.id.clone()));
        if new.is_empty() {
            return false;
        }
        // A subscription refresh re-parses its links. Carry observations only
        // across an exact match, never across a re-used display name.
        let old_nodes: std::collections::HashMap<_, _> = self
            .nodes
            .iter()
            .filter(|n| n.src_id.as_deref() == Some(id))
            .map(|n| (n.id.as_str(), n))
            .collect();
        for node in &mut new {
            if let Some(old) = old_nodes
                .get(node.id.as_str())
                .filter(|o| o.link == node.link)
            {
                node.real_ms = old.real_ms;
                node.tcp_ms = old.tcp_ms;
                if old.exit.confirmed || old.flag_origin != "名称推断" {
                    node.exit = old.exit.clone();
                    node.flag_origin.clone_from(&old.flag_origin);
                    node.flag.clone_from(&old.flag);
                    node.region.clone_from(&old.region);
                    node.refresh_region();
                }
            }
        }
        // Normalise connection parameters rather than matching display names. Never
        // guess when more than one refreshed node has the same configuration.
        let mut watch = self.backups.clone();
        watch.extend(self.selected.clone());
        for old in self
            .nodes
            .iter()
            .filter(|n| n.src_id.as_deref() == Some(id) && watch.contains(&n.id))
        {
            if new.iter().any(|n| n.id == old.id) {
                continue;
            }
            let mut matches = new.iter().filter(|n| crate::engine::same_endpoint(old, n));
            if let Some(next) = matches.next()
                && matches.next().is_none()
            {
                for target in self.backups.iter_mut().chain(self.selected.iter_mut()) {
                    if *target == old.id {
                        *target = next.id.clone()
                    }
                }
            }
        }
        self.nodes.retain(|n| n.src_id.as_deref() != Some(id));
        self.nodes.extend(new);
        self.normalize();
        true
    }
    pub(crate) fn release_session_node(&mut self) -> bool {
        let Some(old) = self.session_only.take() else {
            return false;
        };
        if self.selected.as_ref() == Some(&old.id) {
            // Only a unique equivalent endpoint may inherit a selection after a rename.
            self.selected = {
                let mut same = self
                    .nodes()
                    .filter(|n| n.src_id == old.src_id && crate::engine::same_endpoint(&old, n));
                let first = same.next().map(|n| n.id.clone());
                first.filter(|_| same.next().is_none())
            };
        }
        self.normalize();
        true
    }
    pub(crate) fn update_catalog(&mut self, id: &str, new: Vec<ProxyNode>, active: bool) -> bool {
        let current = self
            .current()
            .filter(|n| active && n.src_id.as_deref() == Some(id))
            .cloned();
        if !self.replace(id, new) {
            return false;
        }
        if let Some(old) = current
            && !self.nodes.iter().any(|n| n.id == old.id)
        {
            self.selected = Some(old.id.clone());
            self.session_only = Some(Box::new(old));
        }
        true
    }
    pub fn ordered(&self) -> Vec<&ProxyNode> {
        let mut list: Vec<_> = self
            .nodes()
            .filter(|n| Some(&n.id) != self.selected.as_ref())
            .collect();
        list.sort_by_key(|n| n.src_id != self.primary);
        list
    }
}
pub fn now() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap_or_default()
        .as_secs()
}
// Durations are not local times: never apply the UTC offset or wrap at midnight.
pub fn elapsed_hms(seconds: u64) -> String {
    format!(
        "{:02}:{:02}:{:02}",
        seconds / 3600,
        seconds / 60 % 60,
        seconds % 60
    )
}
#[test]
fn runtime_is_elapsed_time_even_across_midnight() {
    for (seconds, text) in [
        (0, "00:00:00"),
        (59, "00:00:59"),
        (60, "00:01:00"),
        (3599, "00:59:59"),
        (3600, "01:00:00"),
        (86400, "24:00:00"),
        (360061, "100:01:01"),
    ] {
        assert_eq!(elapsed_hms(seconds), text);
    }
}
pub fn clock(t: u64) -> String {
    chrono::DateTime::from_timestamp(t as i64, 0)
        .map(|dt| {
            dt.with_timezone(&chrono::Local)
                .format("%H:%M:%S")
                .to_string()
        })
        .unwrap_or_else(|| "—".into())
}
pub fn bytes(b: u64) -> String {
    if b >= 1073741824 {
        format!("{:.2} GB", b as f64 / 1073741824.)
    } else if b >= 1048576 {
        format!("{:.1} MB", b as f64 / 1048576.)
    } else if b >= 1024 {
        format!("{:.1} KB", b as f64 / 1024.)
    } else {
        format!("{b} B")
    }
}
pub const ROUTES: [&str; 3] = ["规则分流", "全局代理", "全部直连"];
pub const OVERVIEW_SITES: usize = 4;
pub const SITES: [(&str, &str); 12] = [
    ("Google", "https://www.google.com/generate_204"),
    ("YouTube", "https://www.youtube.com/"),
    ("X / Twitter", "https://x.com/"),
    ("GitHub", "https://github.com/"),
    ("Microsoft", "https://www.microsoft.com/"),
    ("Apple", "https://www.apple.com/library/test/success.html"),
    ("维基百科", "https://www.wikipedia.org/"),
    ("Steam 商店", "https://store.steampowered.com/"),
    ("百度", "https://www.baidu.com/"),
    ("哔哩哔哩", "https://www.bilibili.com/"),
    ("腾讯", "https://www.qq.com/"),
    ("京东", "https://www.jd.com/"),
];
