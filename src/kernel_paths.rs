//! Select a transport separately for metadata and the archive. Only a
//! foreground operation may borrow the selected node. Never touch WinINet.
use super::*;
use crate::{
    model::{Profile, now},
    parser::ProxyNode,
};
use std::sync::atomic::AtomicBool;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Access {
    Active,
    Temporary,
    System,
}
impl Access {
    pub(super) fn label(self) -> &'static str {
        match self {
            Self::Active => "当前节点",
            Self::Temporary => "临时节点",
            Self::System => "系统网络",
        }
    }
    pub(super) fn bucket(self) -> usize {
        usize::from(matches!(self, Self::System))
    }
}

pub(super) struct Plan {
    pub active: Option<u16>,
    pub borrow: Option<Box<(Profile, ProxyNode)>>,
    pub system: bool,
    pub retry: [u64; 2],
}
impl Plan {
    pub(super) fn empty() -> Self {
        Self {
            active: None,
            borrow: None,
            system: false,
            retry: [0; 2],
        }
    }
    // Use the ordinary official web link for files. A quota on the
    // release API need not prevent the CDN from delivering the archive.
    fn routes(&self, metadata: bool) -> Vec<Access> {
        let mut routes = Vec::with_capacity(2);
        if self.active.is_some() {
            routes.push(Access::Active);
        } else if self.borrow.is_some() {
            routes.push(Access::Temporary);
        }
        if self.system {
            if metadata && self.active.is_none() {
                routes.insert(0, Access::System);
            } else {
                routes.push(Access::System);
            }
        }
        routes
    }
}

pub(super) struct Issue {
    pub text: String,
    retry: u64,
}
fn issue(text: &str) -> Issue {
    Issue {
        text: text.to_owned(),
        retry: 0,
    }
}
fn limit(status: u16, headers: &reqwest::header::HeaderMap, at: u64) -> Option<Issue> {
    if !matches!(status, 403 | 429) {
        return None;
    }
    let header = |key: &str| headers.get(key)?.to_str().ok()?.trim().parse::<u64>().ok();
    let reset = header("x-ratelimit-reset");
    let wait = header("retry-after");
    let limited = status == 429 || header("x-ratelimit-remaining") == Some(0) || wait.is_some();
    let until = if limited {
        wait.map(|s| at.saturating_add(s))
            .into_iter()
            .chain(reset.filter(|_| header("x-ratelimit-remaining") == Some(0)))
            .max()
            .filter(|t| *t > at)
            .unwrap_or_else(|| at.saturating_add(300))
    } else {
        at.saturating_add(60)
    };
    Some(Issue {
        text: if limited {
            "官方接口限流"
        } else {
            "官方接口拒绝访问"
        }
        .into(),
        retry: until.max(at.saturating_add(60)),
    })
}

fn client(proxy: Option<u16>) -> Result<reqwest::Client, Issue> {
    let mut client = reqwest::Client::builder()
        .no_proxy()
        .https_only(true)
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(6))
        .timeout(Duration::from_secs(14))
        .user_agent(concat!("Rain/", env!("CARGO_PKG_VERSION")));
    if let Some(port) = proxy {
        client = client.proxy(
            reqwest::Proxy::all(format!("http://127.0.0.1:{port}"))
                .map_err(|_| issue("节点入口无效"))?,
        );
    }
    client.build().map_err(|_| issue("安全连接不可用"))
}

async fn fetch_release(engine: Engine, proxy: Option<u16>) -> Result<Manifest, Issue> {
    let api = format!(
        "https://api.github.com/repos/{}/releases/latest",
        engine.repo()
    );
    let reply = client(proxy)?
        .get(api)
        .header("Accept", "application/vnd.github+json")
        .send()
        .await
        .map_err(|e| {
            issue(if e.is_timeout() {
                "检查超时"
            } else {
                "无法连接官方接口"
            })
        })?;
    let status = reply.status().as_u16();
    if let Some(e) = limit(status, reply.headers(), now()) {
        return Err(e);
    }
    if status != 200 {
        return Err(issue(&format!("官方接口返回 {status}")));
    }
    let bytes = body(reply).await?;
    let value = serde_json::from_slice(&bytes).map_err(|_| issue("官方版本信息无效"))?;
    release_manifest(engine, &value).map_err(|e| issue(&e))
}
async fn body(mut reply: reqwest::Response) -> Result<Vec<u8>, Issue> {
    const MAX: usize = 4 * 1024 * 1024;
    if reply.content_length().is_some_and(|n| n > MAX as u64) {
        return Err(issue("版本清单过大"));
    }
    let mut bytes = Vec::new();
    while let Some(block) = reply.chunk().await.map_err(|_| issue("版本清单传输中断"))? {
        if block.len() > MAX - bytes.len() {
            return Err(issue("版本清单过大"));
        }
        bytes.extend_from_slice(&block);
    }
    Ok(bytes)
}

// A version notice never authorizes installation. Use the official latest
// redirect for a lightweight check without hitting the release API.
fn release_tag(engine: Engine, location: &str) -> Option<String> {
    let tag = location.strip_prefix(&format!(
        "https://github.com/{}/releases/tag/",
        engine.repo()
    ))?;
    crate::update::version(tag)?;
    Some(tag.to_owned())
}
async fn latest(engine: Engine, http: &reqwest::Client) -> Result<String, Issue> {
    let reply = http
        .head(format!(
            "https://github.com/{}/releases/latest",
            engine.repo()
        ))
        .send()
        .await
        .map_err(|_| issue("官方版本页不可用"))?;
    if !matches!(reply.status().as_u16(), 302 | 307) {
        return Err(issue("未取得稳定版跳转"));
    }
    reply
        .headers()
        .get(reqwest::header::LOCATION)
        .and_then(|v| v.to_str().ok())
        .and_then(|raw| release_tag(engine, raw))
        .ok_or_else(|| issue("稳定版地址不匹配"))
}

// When a shared proxy has exhausted its REST quota, the public release
// page can still show the digest. Accept only one exact release/file row,
// with both the displayed SHA-256 and the matching copy control. Treat any
// markup change as unavailable. Never execute or follow HTML-supplied URLs.
fn published_digest(page: &str, relative: &str) -> Option<String> {
    let needle = format!("href=\"{relative}\"");
    let mut links = page.match_indices(&needle);
    let (pos, _) = links.next()?;
    if links.next().is_some() {
        return None;
    }
    let start = page[..pos].rfind("<li ")?;
    let row = page[start..].split_once("</li>")?.0;
    if !row.contains(&needle)
        || row.matches("href=\"").count() != 1
        || row.matches("<li ").count() != 1
    {
        return None;
    }
    let mut hashes = row.match_indices(" value=\"sha256:");
    let (at, marker) = hashes.next()?;
    let digest = row[at + marker.len()..].split_once('"')?.0;
    if hashes.next().is_some()
        || digest.len() != 64
        || !digest.bytes().all(|b| b.is_ascii_hexdigit())
        || !row.contains(&format!(">sha256:{digest}</span>"))
        || !row.contains(&format!(
            "<clipboard-copy id=\"clipboard-button-sha256:{digest}\""
        ))
    {
        return None;
    }
    Some(digest.to_ascii_lowercase())
}
fn asset_host(url: &url::Url) -> bool {
    url.scheme() == "https"
        && url.username().is_empty()
        && url.password().is_none()
        && url.port().is_none()
        && matches!(
            url.host_str(),
            Some("release-assets.githubusercontent.com" | "objects.githubusercontent.com")
        )
}
async fn public_release(engine: Engine, proxy: Option<u16>) -> Result<Manifest, Issue> {
    let http = client(proxy)?;
    let tag = latest(engine, &http).await?;
    let repo = engine.repo();
    let asset = asset_name(engine, &tag);
    let relative = format!("/{repo}/releases/download/{tag}/{asset}");
    let url = format!("https://github.com{relative}");
    let page = http
        .get(format!(
            "https://github.com/{repo}/releases/expanded_assets/{tag}"
        ))
        .send()
        .await
        .map_err(|_| issue("无法读取官方资源列表"))?;
    if page.status().as_u16() != 200 {
        return Err(issue("官方资源列表暂不可用"));
    }
    let bytes = body(page).await?;
    let sha256 = std::str::from_utf8(&bytes)
        .ok()
        .and_then(|s| published_digest(s, &relative))
        .ok_or_else(|| issue("官方资源校验信息不完整，已停止"))?;
    let head = http
        .head(&url)
        .send()
        .await
        .map_err(|_| issue("无法读取更新文件大小"))?;
    let location = head
        .headers()
        .get(reqwest::header::LOCATION)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| url::Url::parse(v).ok())
        .filter(asset_host)
        .filter(|_| matches!(head.status().as_u16(), 302 | 307))
        .ok_or_else(|| issue("官方文件地址不匹配"))?;
    let res = http
        .head(location)
        .send()
        .await
        .map_err(|_| issue("无法读取官方文件大小"))?;
    let size = res
        .headers()
        .get(reqwest::header::CONTENT_LENGTH)
        .and_then(|v| v.to_str().ok())
        .and_then(|v| v.parse::<u64>().ok())
        .filter(|v| res.status().as_u16() == 200 && (1..=MAX_ARCHIVE).contains(v))
        .ok_or_else(|| issue("官方文件大小无法确认"))?;
    Ok(Manifest {
        version: tag,
        url,
        asset: None,
        sha256,
        size,
    })
}

pub(super) fn read_release(
    engine: Engine,
    proxy: Option<u16>,
    stop: &AtomicU8,
) -> Result<Manifest, Issue> {
    cancellable(stop, fetch_release(engine, proxy))
}
fn cancellable<T>(
    stop: &AtomicU8,
    work: impl std::future::Future<Output = Result<T, Issue>>,
) -> Result<T, Issue> {
    if stopped(stop).is_err() {
        return Err(issue("已取消"));
    }
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|_| issue("无法启动检查"))?;
    rt.block_on(async {
        let mut work = std::pin::pin!(work);
        loop {
            if stopped(stop).is_err() {
                return Err(issue("已取消"));
            }
            if let Ok(r) = tokio::time::timeout(Duration::from_millis(40), work.as_mut()).await {
                return r;
            }
        }
    })
}

pub(super) struct Session<'a> {
    pub engine: Engine,
    pub plan: Plan,
    pub temporary: Option<crate::core::Core>,
    pub command: &'a AtomicU8,
    pub halt: &'a AtomicBool,
    pub tx: &'a Sender<State>,
    pub ctx: &'a Context,
}
impl Session<'_> {
    pub(super) fn emit(&self, state: State) {
        let _ = self.tx.send(state);
        self.ctx.request_repaint();
    }
    fn port(&mut self, route: Access) -> Result<Option<u16>, String> {
        stopped(self.command)?;
        match route {
            Access::Active => self
                .plan
                .active
                .map(Some)
                .ok_or_else(|| "当前节点已断开".to_owned()),
            Access::System if self.plan.system => Ok(None),
            Access::Temporary => {
                if self.temporary.is_none() {
                    let (p, n) = self
                        .plan
                        .borrow
                        .as_deref()
                        .ok_or("当前没有可用的临时节点")?;
                    let c = crate::core::for_update(p.clone(), n, self.halt)
                        .map_err(|_| "无法启动所选节点")?;
                    self.temporary = Some(c);
                }
                Ok(self.temporary.as_ref().map(|c| c.probe))
            }
            _ => Err("未开启直连".to_owned()),
        }
    }
    pub(super) fn version(&mut self) -> Result<String, String> {
        let mut last = "没有可用通道".to_owned();
        for route in self.plan.routes(true) {
            stopped(self.command)?;
            self.emit(State::Via(route));
            let port = self.port(route)?;
            let result = cancellable(self.command, async {
                latest(self.engine, &client(port)?).await
            });
            match result {
                Ok(version) => return Ok(version),
                Err(e) => {
                    last = e.text;
                    self.emit(State::Fallback(last.clone()));
                }
            }
        }
        Err(last)
    }
    pub(super) fn check(&mut self) -> Result<Manifest, String> {
        let mut web = Vec::new();
        let mut last = "没有可用节点".to_owned();
        for route in self.plan.routes(true) {
            stopped(self.command)?;
            let index = route.bucket();
            let until = self.plan.retry[index];
            if until > now() {
                last = format!(
                    "{}受限，{} 后再试",
                    route.label(),
                    crate::model::clock(until)
                );
                self.emit(State::Fallback(last.clone()));
                web.push(route);
                continue;
            }
            self.emit(State::Via(route));
            let port = match self.port(route) {
                Ok(port) => port,
                Err(e) => {
                    last = e;
                    self.emit(State::Fallback(last.clone()));
                    continue;
                }
            };
            match read_release(self.engine, port, self.command) {
                Ok(m) => return Ok(m),
                Err(e) => {
                    last = format!("{} · {}", route.label(), e.text);
                    if e.retry > 0 {
                        self.plan.retry[index] = e.retry;
                        web.push(route);
                        self.emit(State::Limited(index, e.retry));
                        last.push_str(&format!("，{} 后再试", crate::model::clock(e.retry)));
                    }
                    self.emit(State::Fallback(last.clone()));
                }
            }
        }
        for route in web {
            stopped(self.command)?;
            self.emit(State::Via(route));
            let port = match self.port(route) {
                Ok(v) => v,
                Err(e) => {
                    last = e;
                    continue;
                }
            };
            match cancellable(self.command, public_release(self.engine, port)) {
                Ok(m) => return Ok(m),
                Err(e) => last = format!("{} · {}", last, e.text),
            }
        }
        Err(last)
    }
    pub(super) fn archive(&mut self, cache: &Path, m: &Manifest) -> Result<(), String> {
        let file = cache.join("archive.zip.part");
        if fs::metadata(&file).is_ok_and(|f| f.len() > m.size) {
            fs::remove_file(&file).map_err(|_| "无法重置下载缓存")?;
        }
        let mut last = "没有可用节点".to_owned();
        let mut available = Vec::new();
        let routes = self.plan.routes(false);
        let length = || fs::metadata(&file).map_or(0, |f| f.len());
        if length() == m.size {
            return Ok(());
        }
        for route in routes {
            stopped(self.command)?;
            self.emit(State::Via(route));
            self.emit(State::Downloading(length(), m.size));
            let port = match self.port(route) {
                Ok(port) => port,
                Err(e) => {
                    last = e;
                    self.emit(State::Fallback(last.clone()));
                    continue;
                }
            };
            available.push((route, port));
            // Switching links never trusts a partial body. A verified
            // official length and digest are required before extraction.
            let result = transfer(&m.url, &file, true, m.size, self.command, port, |n| {
                self.emit(State::Downloading(n, m.size))
            });
            stopped(self.command)?;
            if length() == m.size {
                return Ok(());
            }
            last = result.err().unwrap_or_else(|| "传输中断，可继续".into());
            self.emit(State::Fallback(format!("{} · {last}", route.label())));
        }
        if let Some(api) = m.asset.as_deref() {
            for (route, port) in available {
                if self.plan.retry[route.bucket()] > now() {
                    continue;
                }
                stopped(self.command)?;
                self.emit(State::Via(route));
                let result = ranged_asset(api, &file, m.size, self.command, port, |n| {
                    self.emit(State::Downloading(n, m.size))
                });
                stopped(self.command)?;
                if result.is_ok() && length() == m.size {
                    return Ok(());
                }
                if let Err(e) = result {
                    last = e
                }
            }
        }
        Err(last)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn web_metadata_is_bound_to_one_official_asset() {
        let location = "https://github.com/XTLS/Xray-core/releases/tag/v26.12.22";
        assert_eq!(
            release_tag(Engine::Xray, location).as_deref(),
            Some("v26.12.22")
        );
        assert!(release_tag(Engine::SingBox, location).is_none());
        for suffix in [".extra", "-rc.1", "?download=1", "/other", "#fragment"] {
            assert!(release_tag(Engine::Xray, &format!("{location}{suffix}")).is_none());
        }
        let hash = "1".repeat(64);
        let path = "/XTLS/Xray-core/releases/download/v26.12.22/Xray-windows-64.zip";
        let row = format!(
            r#"<li class="asset"><a href="{path}">link</a><span>sha256:{hash}</span><clipboard-copy id="clipboard-button-sha256:{hash}" value="sha256:{hash}"></clipboard-copy></li>"#
        );
        assert_eq!(published_digest(&row, path), Some(hash.clone()));
        for invalid in [
            format!("{row}{row}"),
            row.replace(&hash, "0"),
            row.replacen(&hash, &"a".repeat(64), 1),
            row.replace("value=", "other="),
            row.replace("</li>", ""),
            row.replace(path, &format!("{path}.dgst")),
            row.replace("</a>", "</a></li><li class=\"other\">"),
            row.replace("</a>", "</a><a href=\"other\">x</a>"),
        ] {
            assert!(published_digest(&invalid, path).is_none());
        }
        for u in [
            "https://example.com/file",
            "https://release-assets.githubusercontent.com.evil.test/file",
            "http://release-assets.githubusercontent.com/file",
            "https://login@release-assets.githubusercontent.com/file",
            "https://release-assets.githubusercontent.com:8443/file",
        ] {
            assert!(!asset_host(&url::Url::parse(u).unwrap()))
        }
    }
    #[test]
    fn separate_paths_and_explicit_consent() {
        let mut plan = Plan::empty();
        assert!(plan.routes(true).is_empty() && plan.routes(false).is_empty());
        let mut nodes = crate::parser::parse_share_links("socks5://127.0.0.1:9", None, "");
        plan.borrow = Some(Box::new((Profile::default(), nodes.remove(0))));
        assert_eq!(plan.routes(true), [Access::Temporary]);
        plan.system = true;
        assert_eq!(plan.routes(true), [Access::System, Access::Temporary]);
        assert_eq!(plan.routes(false), [Access::Temporary, Access::System]);
        plan.active = Some(3128);
        assert_eq!(plan.routes(true), [Access::Active, Access::System]);
        plan.system = false;
        assert_eq!(plan.routes(false), [Access::Active]);
    }
    #[test]
    fn throttling_respects_api_reset_and_secondary_limits() {
        let mut headers = reqwest::header::HeaderMap::new();
        assert!(limit(200, &headers, 100).is_none());
        headers.insert("x-ratelimit-remaining", "0".parse().unwrap());
        headers.insert("x-ratelimit-reset", "1000".parse().unwrap());
        assert_eq!(limit(403, &headers, 100).unwrap().retry, 1000);
        headers.insert("retry-after", "1100".parse().unwrap());
        assert_eq!(limit(429, &headers, 100).unwrap().retry, 1200);
        headers.insert("retry-after", "invalid".parse().unwrap());
        assert!(limit(429, &headers, 1001).unwrap().retry >= 1061);
        assert!(read_release(Engine::Xray, None, &AtomicU8::new(1)).is_err());
    }
}
