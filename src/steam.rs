//! Opt-in Steam diagnostics. No credentials, cookies, browser profile,
//! history, or requests to account endpoints. All requests stay on the
//! chosen local entry point, even on failure or redirect.
use reqwest::{Client, header, redirect::Policy};
use sha2::{Digest, Sha256};
use std::{
    sync::{
        Arc,
        atomic::{AtomicBool, Ordering},
        mpsc,
    },
    thread::JoinHandle,
    time::{Duration, Instant},
};
use url::Url;

const PAGES: [&str; 3] = [
    "https://store.steampowered.com/",
    "https://steamcommunity.com/",
    "https://store.steampowered.com/login/",
];
const DIRECTORY: &str = "https://api.steampowered.com/ISteamDirectory/GetCMListForConnect/v1/?cellid=0&cmtype=websockets";
const UPDATE_HOSTS: [&str; 2] = [
    "client-update.akamai.steamstatic.com",
    "client-update.fastly.steamstatic.com",
];
const ITEMS: [&str; 5] = ["商店", "社区", "登录页", "客户端连接", "更新下载"];
const MAX_FILE: usize = 768 * 1024;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub(crate) enum Outcome {
    Valid,
    Partial,
    Failed,
}
#[derive(Debug)]
pub(crate) struct Reading {
    local_timeout: bool,
    pub outcome: Outcome,
    pub text: String,
    pub ms: u64,
}
type Check = Result<String, (Outcome, String)>;
fn failed(text: impl Into<String>) -> (Outcome, String) {
    (Outcome::Failed, text.into())
}
fn partial(text: impl Into<String>) -> (Outcome, String) {
    (Outcome::Partial, text.into())
}

fn is_public(url: &Url) -> bool {
    if url.scheme() != "https"
        || !url.username().is_empty()
        || url.password().is_some()
        || url.fragment().is_some()
    {
        return false;
    }
    let Some(h) = url.host_str() else {
        return false;
    };
    if h == IMAGE_HOST {
        return preview_url(url);
    }
    if h.ends_with(".steamserver.net") {
        return cm_host(h)
            && matches!(url.port_or_known_default(), Some(443 | 27015..=27050))
            && url.path() == "/cmping/"
            && url.query().is_none();
    }
    url.port().is_none()
        && (matches!(
            h,
            "store.steampowered.com"
                | "steamcommunity.com"
                | "www.steamcommunity.com"
                | "api.steampowered.com"
        ) || h.ends_with(".steamstatic.com")
            || h.ends_with(".steamstatic.cn"))
}
fn client(port: u16) -> Option<Client> {
    if port == 0 {
        return None;
    }
    Client::builder()
        .https_only(true)
        .no_proxy()
        .proxy(reqwest::Proxy::all(format!("http://127.0.0.1:{port}")).ok()?)
        .redirect(Policy::custom(|attempt| {
            if attempt.previous().len() < 4 && is_public(attempt.url()) {
                attempt.follow()
            } else {
                attempt.stop()
            }
        }))
        .referer(false)
        .user_agent("Rain-Network-Diagnostics")
        .connect_timeout(Duration::from_secs(6))
        .timeout(Duration::from_secs(10))
        .build()
        .ok()
}
fn transport(error: reqwest::Error) -> String {
    if error.is_timeout() {
        "超时"
    } else if error.is_connect() {
        "连接失败"
    } else {
        "传输中断"
    }
    .into()
}
struct Sample {
    bytes: Vec<u8>,
    first_ms: u64,
    load: bool,
    kind: String,
}
async fn sample(client: &Client, addr: &str, max: usize, prefix: bool) -> Result<Sample, String> {
    let url = Url::parse(addr).map_err(|_| "地址异常")?;
    if !is_public(&url) {
        return Err("非预期资源地址".into());
    }
    let mut req = client
        .get(url)
        .header(header::CACHE_CONTROL, "no-cache, no-store");
    if prefix {
        req = req
            .header(header::RANGE, format!("bytes=0-{}", max - 1))
            .header(header::ACCEPT_ENCODING, "identity");
    }
    let start = Instant::now();
    let mut res = req.send().await.map_err(transport)?;
    let first_ms = start.elapsed().as_millis().max(1) as u64;
    let status = res.status().as_u16();
    if status != 200 && !(prefix && status == 206) {
        return Err(match status {
            401 | 403 | 429 => format!("站点限制 {status}"),
            300..=399 => "跳转未完成".to_owned(),
            _ => format!("HTTP {status}"),
        });
    }
    let load = res
        .headers()
        .get("x-steam-cmload")
        .and_then(|v| v.to_str().ok())
        .is_some_and(|v| v.trim().parse::<u32>().is_ok());
    let kind = res
        .headers()
        .get(header::CONTENT_TYPE)
        .and_then(|x| x.to_str().ok())
        .unwrap_or("")
        .to_ascii_lowercase();
    if !prefix && res.content_length().is_some_and(|len| len > max as u64) {
        return Err("响应过大".into());
    }
    let mut bytes = Vec::with_capacity(max.min(64 * 1024));
    while let Some(chunk) = res.chunk().await.map_err(transport)? {
        let room = max - bytes.len();
        if chunk.len() > room && !prefix {
            return Err("响应过大".into());
        }
        bytes.extend_from_slice(&chunk[..room.min(chunk.len())]);
        if prefix && bytes.len() == max {
            break;
        }
    }
    Ok(Sample {
        bytes,
        first_ms,
        load,
        kind,
    })
}
fn page_ok(index: usize, html: &str) -> bool {
    if html.len() < 4000 || !html.contains("<html") || !html.contains("steam") {
        return false;
    }
    match index {
        0 => html.contains("store.steampowered.com/app/") || html.contains("store_nav"),
        1 => {
            html.contains("apphub")
                || html.contains("community_home")
                || html.contains("steamcommunity.com/app/")
        }
        2 => html.contains("login") || html.contains("sign in"),
        _ => false,
    }
}
fn script(html: &str) -> Option<Url> {
    // Only accept a public static JS path and a short version/hash query.
    // Never follow arbitrary URLs embedded in page content.
    html.split("<script")
        .skip(1)
        .filter_map(|tag| {
            let attrs = tag.split_once('>')?.0;
            let src = attrs.split_once("src=")?.1.trim_start();
            let quote = src.chars().next().filter(|c| matches!(c, '"' | '\''))?;
            let raw = src[1..].split_once(quote)?.0;
            if raw.len() > 700 {
                return None;
            }
            let u = Url::parse(raw).ok()?;
            let h = u.host_str()?;
            if !is_public(&u)
                || !(h.ends_with(".steamstatic.com") || h.ends_with(".steamstatic.cn"))
                || !u.path().ends_with(".js")
                || !u
                    .path()
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b"/_-.~".contains(&b))
                || !u.query_pairs().all(|(k, v)| {
                    matches!(k.as_ref(), "v" | "contenthash" | "version" | "l")
                        && v.len() <= 96
                        && v.bytes()
                            .all(|b| b.is_ascii_alphanumeric() || b"_-.".contains(&b))
                })
            {
                return None;
            }
            Some(u)
        })
        .last()
}
// Only request the anonymous activity feed and public image previews.
// Discard the response and URL after this run, never send site cookies.
const ACTIVITY: &str =
    "https://steamcommunity.com/apps/allcontenthome?l=schinese&browsefilter=trend&forceanon=1";
const IMAGE_HOST: &str = "images.steamusercontent.com";
const IMAGE_PREFIX: &str = "https://images.steamusercontent.com/ugc/";
// A community page can wait for tens of MiB of images. A pair of tiny
// thumbnails cannot distinguish that delay from a healthy connection.
const IMAGE_LIMIT: usize = 1024 * 1024;
const IMAGE_BUDGET: usize = 2 * IMAGE_LIMIT;
const MIN_IMAGE_BYTES: usize = 768 * 1024;
const MAX_IMAGES: usize = 4;
fn preview_size(url: &Url) -> (u16, u16) {
    let mut size = (0, 0);
    for (key, value) in url.query_pairs() {
        let dimension = match key.as_ref() {
            "imw" => &mut size.0,
            "imh" => &mut size.1,
            _ => continue,
        };
        *dimension = value.parse().unwrap_or(0);
    }
    size
}
fn preview_url(url: &Url) -> bool {
    if url.host_str() != Some(IMAGE_HOST) || url.port().is_some() || url.as_str().len() > 640 {
        return false;
    }
    let Some((id, hash)) = url
        .path()
        .strip_prefix("/ugc/")
        .and_then(|p| p.split_once('/'))
    else {
        return false;
    };
    let hash = hash.strip_suffix('/').unwrap_or(hash);
    (1..=24).contains(&id.len())
        && id.bytes().all(|b| b.is_ascii_digit())
        && matches!(hash.len(), 40 | 64)
        && hash.bytes().all(|b| b.is_ascii_hexdigit())
        && preview_size(url) != (0, 0)
        && url.query_pairs().all(|(key, value)| {
            matches!(
                key.as_ref(),
                "ima" | "imcolor" | "imw" | "imh" | "impolicy" | "letterbox"
            ) && value.len() <= 36
                && value
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b"-_.,#".contains(&b))
        })
}
fn previews(body: &str) -> Vec<Url> {
    // Don't sample links from an error page, even if it returned HTTP 200.
    if !body.contains("apphub_Card ") || !body.contains("apphub_CardContent") {
        return Vec::new();
    }
    let mut selected = Vec::<Url>::new();
    for part in body.split(IMAGE_PREFIX).skip(1).take(128) {
        let tail = part
            .split(['"', '\'', '<', '>', ' ', '\r', '\n', '\\', ')'])
            .next()
            .unwrap_or("");
        if tail.len() > 560 {
            continue;
        }
        let Ok(url) = Url::parse(&format!("{IMAGE_PREFIX}{}", tail.replace("&amp;", "&"))) else {
            continue;
        };
        // Thumbnails and the full-size link can refer to the same file.
        if url.query().is_some()
            && is_public(&url)
            && !selected.iter().any(|prev| prev.path() == url.path())
        {
            selected.push(url);
        }
    }
    // Posts of the same type often appear in runs. A small square preview
    // can be animated and much larger than a wide JPEG. Include distinct
    // preview sizes first, then fill any gaps with evenly spaced samples.
    // Use only dimensions already in the feed. No extra metadata requests.
    let n = selected.len();
    if n <= MAX_IMAGES {
        return selected;
    }
    let positions = [0, n - 1, n / 3, 2 * n / 3];
    let mut picks = Vec::with_capacity(MAX_IMAGES);
    let mut sizes = Vec::with_capacity(MAX_IMAGES);
    for i in positions.into_iter().chain(0..n) {
        let size = preview_size(&selected[i]);
        if !sizes.contains(&size) {
            picks.push(i);
            sizes.push(size);
            if picks.len() == MAX_IMAGES {
                break;
            }
        }
    }
    for i in positions {
        if picks.len() == MAX_IMAGES {
            break;
        }
        if !picks.contains(&i) {
            picks.push(i);
        }
    }
    picks.into_iter().map(|i| selected[i].clone()).collect()
}
fn picture(data: &Sample) -> bool {
    let b = &data.bytes;
    b.len() >= 128
        && data.kind.starts_with("image/")
        && (b.starts_with(b"\xff\xd8\xff")
            || b.starts_with(b"\x89PNG\r\n\x1a\n")
            || b.starts_with(b"GIF87a")
            || b.starts_with(b"GIF89a")
            || b.starts_with(b"RIFF") && &b[8..12] == b"WEBP"
            || &b[4..12] == b"ftypavif")
}
#[derive(Default)]
struct ImageBatch {
    count: usize,
    bytes: usize,
    transfer_ms: u64,
}
impl ImageBatch {
    fn next_limit(&self) -> usize {
        if self.count >= MAX_IMAGES || (self.count >= 2 && self.bytes >= MIN_IMAGE_BYTES) {
            return 0;
        }
        IMAGE_BUDGET.saturating_sub(self.bytes).min(IMAGE_LIMIT)
    }
    fn collect(&mut self, image: &Sample, ms: u64) {
        self.count += 1;
        self.bytes += image.bytes.len();
        // A small file can arrive in the first read. Do not treat connection
        // setup, redirect or time to headers as sustained payload throughput.
        self.transfer_ms += ms.saturating_sub(image.first_ms).max(1);
    }
    fn reading(&self, elapsed_ms: u64) -> Check {
        if self.count < 2 || self.bytes < MIN_IMAGE_BYTES {
            return Err(partial(if elapsed_ms >= 6000 {
                "图片响应慢 · 样本不足，未测速"
            } else {
                "图片可读 · 样本不足，未测速"
            }));
        }
        let rate = self.bytes as u64 * 1000 / self.transfer_ms.max(1) / 1024;
        // A 43 MiB sample feed took over a minute at 768 KiB/s. This is
        // a warning about this sample only, never an estimate of page load.
        if rate < 1024 {
            return Err(partial(format!("图片偏慢 · {rate} KiB/s，可换节点后刷新")));
        }
        if elapsed_ms >= 6000 {
            return Err(partial("图片响应慢，可换节点后刷新"));
        }
        let detail = if self.transfer_ms < 100 {
            format!("取样 {} KiB", self.bytes / 1024)
        } else {
            format!("约 {:.1} MiB/s", rate as f64 / 1024.)
        };
        Ok(format!("动态和图片 {0}/{0} · {detail}", self.count))
    }
}
async fn activity(client: &Client) -> Check {
    let stream = sample(client, ACTIVITY, 640 * 1024, false)
        .await
        .map_err(|e| partial(format!("首页已响应，社区动态{e}")))?;
    let text = std::str::from_utf8(&stream.bytes).map_err(|_| partial("社区动态格式异常"))?;
    let urls = previews(text);
    if urls.is_empty() {
        return Err(partial("仅确认首页和脚本，未识别到动态预览"));
    }
    let start = Instant::now();
    let mut batch = ImageBatch::default();
    for url in urls {
        let limit = batch.next_limit();
        if limit == 0 {
            break;
        }
        let t = Instant::now();
        let data = sample(client, url.as_str(), limit, true)
            .await
            .map_err(|e| partial(format!("动态已响应 · 图片{e}")))?;
        if !picture(&data) {
            return Err(partial("动态已响应 · 图片格式异常"));
        }
        batch.collect(&data, t.elapsed().as_millis() as u64);
    }
    batch.reading(start.elapsed().as_millis() as u64)
}

async fn page(client: &Client, index: usize) -> Check {
    let data = sample(client, PAGES[index], 4 * 1024 * 1024, false)
        .await
        .map_err(|e| failed(format!("页面{e}")))?;
    let html = std::str::from_utf8(&data.bytes).map_err(|_| failed("页面格式异常"))?;
    if !page_ok(index, &html.to_ascii_lowercase()) {
        return Err(failed("收到响应，未识别到页面内容"));
    }
    let Some(url) = script(html) else {
        return Err(partial("页面已响应，未识别到脚本"));
    };
    let asset = sample(client, url.as_str(), 48 * 1024, true)
        .await
        .map_err(|e| partial(format!("页面已响应，脚本{e}")))?;
    let start = String::from_utf8_lossy(&asset.bytes[..asset.bytes.len().min(128)])
        .trim()
        .to_ascii_lowercase();
    if !asset.kind.contains("javascript")
        || start.starts_with('<')
        || !(asset.bytes.len() >= 100 || start.starts_with("import"))
    {
        return Err(partial("页面已响应，脚本内容异常"));
    }
    if index == 1 {
        return tokio::time::timeout(Duration::from_secs(17), activity(client))
            .await
            .unwrap_or_else(|_| Err(partial("首页已响应，动态或图片取样超时")));
    }
    Ok(format!("首响应 {} ms · 页面和脚本已取样", data.first_ms))
}

fn cm_host(host: &str) -> bool {
    let Some(prefix) = host
        .strip_suffix(".steamserver.net")
        .and_then(|s| s.strip_prefix("cmp"))
    else {
        return false;
    };
    prefix.split_once('-').is_some_and(|(n, region)| {
        !n.is_empty()
            && n.len() <= 5
            && n.bytes().all(|b| b.is_ascii_digit())
            && !region.is_empty()
            && region.len() < 24
            && region
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-')
    })
}
fn endpoints(bytes: &[u8]) -> Option<Vec<(String, u16)>> {
    let doc: serde_json::Value = serde_json::from_slice(bytes).ok()?;
    let response = &doc["response"];
    if response["success"] != true {
        return None;
    }
    let all = response["serverlist"]
        .as_array()?
        .iter()
        .take(256)
        .filter_map(|e| {
            if e["type"] != "websockets" {
                return None;
            }
            let (host, port) = e["endpoint"].as_str()?.rsplit_once(':')?;
            let port = port.parse::<u16>().ok()?;
            (cm_host(host) && matches!(port, 443 | 27015..=27050))
                .then_some((host.to_owned(), port))
        })
        .collect::<Vec<_>>();
    // Compare ports on the same server whenever the directory advertises
    // both. A different region could otherwise be mistaken for a port issue.
    for first in all.iter().filter(|v| v.1 == 443) {
        if let Some(other) = all.iter().find(|v| v.0 == first.0 && v.1 != first.1) {
            return Some(vec![first.clone(), other.clone()]);
        }
    }
    let first = all.iter().find(|v| v.1 == 443).or_else(|| all.first())?;
    let mut chosen = vec![first.clone()];
    if let Some(other) = all
        .iter()
        .find(|v| v.1 != first.1)
        .or_else(|| all.iter().find(|v| v.0 != first.0))
    {
        chosen.push(other.clone());
    }
    Some(chosen)
}
async fn connection(client: &Client) -> Check {
    let list = sample(client, DIRECTORY, 192 * 1024, false)
        .await
        .map_err(|e| failed(format!("连接目录{e}")))?;
    let targets = endpoints(&list.bytes).ok_or_else(|| failed("目录未返回可验证的服务器"))?;
    let mut checks = vec![];
    for (host, port) in targets {
        let url = format!("https://{host}:{port}/cmping/");
        let result = match sample(client, &url, 16 * 1024, false).await {
            Ok(v) if v.load => Ok(()),
            Ok(_) => Err("响应异常".to_string()),
            Err(e) => Err(e),
        };
        checks.push((port, result));
    }
    connection_reading(&checks)
}
fn connection_reading(checks: &[(u16, Result<(), String>)]) -> Check {
    let ok = checks.iter().filter(|(_, v)| v.is_ok()).count();
    let primary = checks.iter().any(|(port, _)| *port == 443);
    let alternate = checks.iter().any(|(port, _)| *port != 443);
    let text = checks
        .iter()
        .map(|(port, result)| {
            let status = result.as_ref().err().map_or("可用", String::as_str);
            format!("{port} {status}")
        })
        .collect::<Vec<_>>()
        .join(" · ");
    if ok == 0 {
        return Err(failed(text));
    }
    if !primary {
        return Err(partial(format!("{text} · 未测 443")));
    }
    if !alternate {
        return Err(partial(format!(
            "443 可用 {ok}/{} · 未测备用端口",
            checks.len()
        )));
    }
    if ok < checks.len() {
        return Err(partial(text));
    }
    Ok(text)
}

// Steam's public Win64 update list supplies a SHA-256 per file. Pick a
// small ZIP only. The bytes are discarded immediately after verification.
fn win64(bytes: &[u8]) -> Option<(&str, usize, &str)> {
    let text = std::str::from_utf8(bytes).ok()?;
    if !text.contains("\"version\"") {
        return None;
    }
    text.split("\"file\"")
        .skip(1)
        .filter_map(|block| {
            let mut fields = block.split('"').skip(1).step_by(2);
            let name = fields.next()?;
            let (base, hash) = name.split_once(".zip.")?;
            if base.len() > 128
                || base.is_empty()
                || !base
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'_' | b'-'))
                || hash.len() != 40
                || !hash.bytes().all(|c| c.is_ascii_hexdigit())
            {
                return None;
            }
            if fields.next()? != "size" {
                return None;
            }
            let size = fields.next()?.parse::<usize>().ok()?;
            if !(64 * 1024..=MAX_FILE).contains(&size) || fields.next()? != "sha2" {
                return None;
            }
            let sha = fields.next()?;
            (sha.len() == 64 && sha.bytes().all(|b| b.is_ascii_hexdigit()))
                .then_some((name, size, sha))
        })
        .max_by_key(|v| v.1)
}
async fn download(client: &Client) -> Check {
    let mut error = None;
    for host in UPDATE_HOSTS {
        let manifest = match sample(
            client,
            &format!("https://{host}/steam_client_win64"),
            512 * 1024,
            false,
        )
        .await
        {
            Ok(m) => m,
            Err(e) => {
                error = Some(format!("清单{e}"));
                continue;
            }
        };
        let Some((file, size, want)) = win64(&manifest.bytes) else {
            return Err(partial("清单已收到，无合适的校验样本"));
        };
        let t = Instant::now();
        let data = match sample(client, &format!("https://{host}/{file}"), size, false).await {
            Ok(f) => f,
            Err(e) => {
                error = Some(format!("取文件{e}"));
                continue;
            }
        };
        let ms = t.elapsed().as_millis().max(1) as u64;
        if size != data.bytes.len()
            || !format!("{:x}", Sha256::digest(&data.bytes)).eq_ignore_ascii_case(want)
        {
            return Err(failed("更新文件大小或校验值不符"));
        }
        let speed = size as u64 * 1000 / ms / 1024;
        return if let Some(e) = error {
            Err(partial(format!("{e} · 备用源通过 {speed} KiB/s")))
        } else {
            Ok(format!("{} KiB 校验通过 · {speed} KiB/s", size / 1024))
        };
    }
    Err(failed(format!(
        "两处更新源均失败 · {}",
        error.unwrap_or_default()
    )))
}
async fn check(client: &Client, index: usize) -> Check {
    match index {
        0..=2 => page(client, index).await,
        3 => connection(client).await,
        4 => download(client).await,
        _ => Err(failed("未知项目")),
    }
}

// Compare with an independent loopback exchange during a manual check.
// It never leaves the machine and never contacts the proxy or a Steam
// server. A completed site check, cancellation, or the global deadline
// drops the comparison immediately. Do not delay the site result.
async fn local_pair() -> std::io::Result<()> {
    use std::net::Ipv4Addr;
    use tokio::{
        io::{AsyncReadExt, AsyncWriteExt},
        net::{TcpListener, TcpStream},
    };
    let socket = TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).await?;
    let mut caller = TcpStream::connect(socket.local_addr()?).await?;
    let (mut peer, addr) = socket.accept().await?;
    if addr != caller.local_addr()? {
        return Err(std::io::ErrorKind::InvalidData.into());
    }
    caller.write_u8(1).await?;
    if peer.read_u8().await? != 1 {
        return Err(std::io::ErrorKind::InvalidData.into());
    }
    peer.write_u8(2).await?;
    if caller.read_u8().await? != 2 {
        return Err(std::io::ErrorKind::InvalidData.into());
    }
    Ok(())
}

async fn compare_local<T>(
    request: impl Future<Output = T>,
    sample: impl Future<Output = std::io::Result<()>>,
) -> (T, bool) {
    let mut request = std::pin::pin!(request);
    let mut local = Some(Box::pin(tokio::time::timeout(
        Duration::from_secs(2),
        sample,
    )));
    let mut timed_out = false;
    std::future::poll_fn(|cx| {
        if let Some(task) = &mut local
            && let std::task::Poll::Ready(result) = task.as_mut().poll(cx)
        {
            timed_out = result.is_err();
            local = None;
        }
        request.as_mut().poll(cx).map(|r| (r, timed_out))
    })
    .await
}

pub(crate) fn run(port: u16, stop: &AtomicBool, report: impl Fn(usize, Reading) + Sync) {
    let until = Instant::now() + Duration::from_secs(55);
    // Keep normal browsing responsive: two concurrent requests at most,
    // short reads, no automatic background traffic.
    std::thread::scope(|scope| {
        for lane in [[0, 1, 2].as_slice(), [3, 4].as_slice()] {
            let report = &report;
            scope.spawn(move || {
                let rt = tokio::runtime::Builder::new_current_thread()
                    .enable_all()
                    .build()
                    .ok();
                let http = client(port);
                for &index in lane {
                    if stop.load(Ordering::Acquire) {
                        return;
                    }
                    let start = Instant::now();
                    let (result, local_timeout) = if let (Some(rt), Some(http)) = (&rt, &http) {
                        rt.block_on(compare_local(
                            async {
                                let mut task = std::pin::pin!(check(http, index));
                                loop {
                                    if stop.load(Ordering::Acquire) {
                                        return Err(failed("已取消"));
                                    }
                                    if Instant::now() >= until {
                                        return Err(failed("诊断总时限已到"));
                                    }
                                    if let Ok(res) = tokio::time::timeout(
                                        Duration::from_millis(40),
                                        task.as_mut(),
                                    )
                                    .await
                                    {
                                        return res;
                                    }
                                }
                            },
                            local_pair(),
                        ))
                    } else {
                        (Err(failed("本地入口不可用")), false)
                    };
                    if stop.load(Ordering::Acquire) {
                        return;
                    }
                    let (outcome, text) = result.map_or_else(|err| err, |s| (Outcome::Valid, s));
                    report(
                        index,
                        Reading {
                            local_timeout,
                            outcome,
                            text,
                            ms: start.elapsed().as_millis().max(1) as u64,
                        },
                    );
                }
            });
        }
    });
}

#[derive(Default)]
pub(crate) struct Diagnostics {
    pub(crate) forced: bool,
    pub(crate) local: bool,
    observation: crate::steam_client::Observation,
    started: Option<Instant>,
    at: u64,
    rows: [Option<Reading>; 5],
    pending: Option<Job>,
}
struct Job {
    stop: Arc<AtomicBool>,
    receiver: mpsc::Receiver<(usize, Reading)>,
    thread: Option<JoinHandle<()>>,
}
impl Drop for Job {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Release);
        if let Some(t) = self.thread.take() {
            let _ = t.join();
        }
    }
}
impl Diagnostics {
    pub(crate) fn running(&self) -> bool {
        self.pending.is_some() || self.observation.running()
    }
    pub(crate) fn reset(&mut self) {
        self.observation = Default::default();
        self.pending = None;
        self.rows = Default::default();
        self.started = None;
    }
    fn launch(&mut self, port: u16, ctx: egui::Context) {
        self.reset();
        self.at = crate::model::now();
        self.started = Some(Instant::now());
        let (tx, receiver) = mpsc::channel();
        let stop = Arc::new(AtomicBool::new(false));
        let cancel = stop.clone();
        let thread = std::thread::spawn(move || {
            run(port, &cancel, |i, v| {
                let _ = tx.send((i, v));
                ctx.request_repaint();
            });
            drop(tx);
            ctx.request_repaint();
        });
        self.pending = Some(Job {
            stop,
            receiver,
            thread: Some(thread),
        });
    }
    pub(crate) fn poll(&mut self, active: bool) {
        if !active {
            self.reset();
            self.local = false;
            return;
        }
        self.observation.poll();
        let Some(job) = &self.pending else {
            return;
        };
        loop {
            match job.receiver.try_recv() {
                Ok((index, value)) => self.rows[index] = Some(value),
                Err(mpsc::TryRecvError::Empty) => return,
                Err(mpsc::TryRecvError::Disconnected) => {
                    self.pending = None;
                    for row in &mut self.rows {
                        row.get_or_insert_with(|| Reading {
                            local_timeout: false,
                            outcome: Outcome::Failed,
                            text: "检测已中断".into(),
                            ms: 0,
                        });
                    }
                    break;
                }
            }
        }
    }
    fn stale(&self) -> bool {
        self.started
            .is_some_and(|s| s.elapsed() >= crate::exits::SITE_TTL)
    }
}

impl crate::app::RainApp {
    pub(crate) fn steam_dialog(&mut self, ui: &mut egui::Ui, g: &crate::glass::Glass) {
        use crate::glass::*;
        use egui::Align2;
        let warning = self.ingress_warning();
        let up = self.network.as_ref().is_some_and(|s| s.healthy);
        let modes = self.displayed_modes();
        let ingress = crate::steam_client::Ingress::current(self);
        let d = &mut self.steam;
        let r = row(ui, 34.);
        let mut path = if d.local { 2 } else { usize::from(d.forced) };
        if g.tabs(
            ui,
            "steam-path",
            at(r, 0., 0., 296., 34.),
            &["当前分流", "强制代理", "本机接入"],
            &mut path,
        ) {
            d.reset();
            d.forced = path == 1;
            d.local = path == 2;
        }
        let status = if d.local {
            match (up, modes.system, modes.tun) {
                (false, _, _) => "Rain 已断开",
                (_, true, true) => "系统代理和 TUN",
                (_, false, true) => "仅 TUN",
                (_, true, false) => "系统代理",
                _ => "仅本机端口",
            }
            .into()
        } else if !up {
            "请先连接".into()
        } else if d.stale() {
            "已过期，请重测".into()
        } else if d.started.is_some() {
            format!("{} 开始", crate::model::clock(d.at))
        } else if d.forced {
            "仅测节点".into()
        } else {
            crate::model::ROUTES[self.p.route].to_owned()
        };
        fit(
            ui,
            right(r, 0., 0., r.width() - 300., 34.),
            &status,
            12.,
            g.muted,
            Align2::RIGHT_CENTER,
        );
        if d.local {
            if d.observation.panel(ui, g, ingress, warning) {
                d.reset();
                self.show_services(ui.ctx());
            }
            return;
        }
        let local_timeout = !d.stale() && d.rows.iter().flatten().any(|r| r.local_timeout);
        if warning || local_timeout {
            let r = row(ui, 22.);
            g.status_line(
                ui,
                r,
                if warning {
                    "接管异常"
                } else {
                    "本机通信超时"
                },
                12.,
                Some(GOLD),
            );
        }
        for (index, title) in ITEMS.iter().enumerate() {
            let b = row(ui, 48.);
            g.inset(ui, b, 12.);
            let (note, duration, ink) = match &d.rows[index] {
                Some(v) => {
                    let color = if d.stale() {
                        g.muted
                    } else {
                        match v.outcome {
                            Outcome::Valid => g.green,
                            Outcome::Partial => GOLD,
                            Outcome::Failed => RED,
                        }
                    };
                    let elapsed = if v.ms == 0 {
                        "—".into()
                    } else if v.ms < 1000 {
                        format!("{} ms", v.ms)
                    } else {
                        format!("{:.2} s", v.ms as f64 / 1000.)
                    };
                    (v.text.as_str(), elapsed, color)
                }
                None => (
                    "",
                    if d.pending.is_some() {
                        "检测中".into()
                    } else {
                        "—".into()
                    },
                    g.muted,
                ),
            };
            if d.rows[index].is_some() {
                ui.painter()
                    .circle_filled(b.left_center() + egui::vec2(14., 0.), 3., ink);
            }
            fit(
                ui,
                at(b, 26., 0., 80., 48.),
                title,
                13.,
                g.ink,
                Align2::LEFT_CENTER,
            );
            let details = at(b, 111., 0., b.width() - 213., 48.);
            if !note.is_empty() {
                fit(ui, details, note, 12., g.ink, Align2::LEFT_CENTER);
                ui.interact(
                    details,
                    ui.id().with(("steam-info", index)),
                    egui::Sense::hover(),
                )
                .on_hover_text(note);
            }
            fit(
                ui,
                right(b, 13., 0., 82., 48.),
                &duration,
                12.,
                g.muted,
                Align2::RIGHT_CENTER,
            );
        }
        let r = row(ui, 36.);
        if g.button(
            ui,
            "back-services",
            at(r, 0., 0., 100., 36.),
            "返回站点",
            false,
        ) {
            d.reset();
            self.show_services(ui.ctx());
            return;
        }
        let summary = if d.stale() {
            "结果已过期".to_owned()
        } else if d.started.is_none() {
            String::new()
        } else {
            format!(
                "正常 {} · 部分可用 {} · 异常 {}",
                d.rows
                    .iter()
                    .flatten()
                    .filter(|v| v.outcome == Outcome::Valid)
                    .count(),
                d.rows
                    .iter()
                    .flatten()
                    .filter(|v| v.outcome == Outcome::Partial)
                    .count(),
                d.rows
                    .iter()
                    .flatten()
                    .filter(|v| v.outcome == Outcome::Failed)
                    .count()
            )
        };
        fit(
            ui,
            at(r, 107., 0., r.width() - 235., 36.),
            &summary,
            12.,
            g.muted,
            Align2::CENTER_CENTER,
        );
        let action = if d.pending.is_some() {
            "停止诊断"
        } else if d.started.is_some() {
            "重新诊断"
        } else {
            "开始诊断"
        };
        if g.button(ui, "run-steam", right(r, 0., 0., 119., 36.), action, true) {
            if d.pending.is_some() {
                d.reset();
            } else if let Some(core) = self.core.as_ref().filter(|_| up) {
                d.launch(
                    if d.forced { core.probe } else { core.http },
                    ui.ctx().clone(),
                );
            } else {
                self.notice("请先连接节点", true);
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn loopback_control_neither_delays_nor_overrides_the_public_result() {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                tokio::time::timeout(Duration::from_secs(2), local_pair())
                    .await
                    .unwrap()
                    .unwrap();
                let fast = compare_local(std::future::ready(41), std::future::pending());
                assert_eq!(
                    tokio::time::timeout(Duration::from_millis(250), fast)
                        .await
                        .unwrap(),
                    (41, false)
                );
                let refused = std::future::ready(Err(std::io::ErrorKind::AddrInUse.into()));
                assert_eq!(
                    compare_local(std::future::ready(42), refused).await,
                    (42, false)
                );
                let slow_request = async {
                    tokio::time::sleep(Duration::from_millis(2150)).await;
                    partial("社区图片未完成")
                };
                let result = compare_local(slow_request, std::future::pending()).await;
                assert_eq!(result, (partial("社区图片未完成"), true));
            });
    }

    #[test]
    fn public_only_and_no_credential_requests() {
        for bad in [
            "http://store.steampowered.com/",
            "https://steamstatic.com.evil.example/a.js",
            "https://login:secret@store.steampowered.com/",
            "https://127.0.0.1/cmping/",
            "https://cmp5-local.steamserver.net:22/cmping/",
            "https://a.b.steamserver.net/cmping/",
            "https://api.steampowered.com:12345/",
            "https://evil.example.org/path",
        ] {
            assert!(!is_public(&Url::parse(bad).unwrap()));
        }
        for addr in PAGES
            .into_iter()
            .chain([DIRECTORY, "https://cmp1-abc.steamserver.net:443/cmping/"])
        {
            assert!(is_public(&Url::parse(addr).unwrap()));
        }
        assert!(script(r#"<script src="https://s.steamstatic.com/a.js?token=private">"#).is_none());
        assert!(
            script(r#"<script src="https://cdn.fastly.steamstatic.com/store/ssr/abc.js">"#)
                .is_some()
        );
        assert!(script(r#"<script src="https://store.akamai.steamstatic.com/public/main.js?contenthash=abc123">"#).is_some());
        assert!(!page_ok(0, "<html>steam store_nav</html>"));
    }
    #[test]
    fn anonymous_feed_samples_only_distinct_public_images() {
        let img = format!(
            "{IMAGE_PREFIX}878/{}/?imw=500&amp;letterbox=true",
            "a".repeat(40)
        );
        let other = img.replace("878", "993");
        let preview = format!(
            "<div class=\"apphub_Card \"><div class=\"apphub_CardContent\"><img src=\"{img}\"><img src=\"{img}\"><img src=\"{other}\">"
        );
        assert_eq!(previews(&preview).len(), 2);
        assert_eq!(previews(&preview.replace("993", "878")).len(), 1);
        assert!(previews(&preview.replace("apphub_Card ", "login")).is_empty());
        assert!(previews(&preview.replace(IMAGE_HOST, "other.steamusercontent.com")).is_empty());
        for bad in [
            img.replace("imw", "token"),
            img.split_once('?').unwrap().0.to_owned(),
            img.replace("imw=500", "imw=0"),
            img.replace("imw=500", "imw=bad"),
            img.replace("ugc", "login"),
            img.replace("878", "-1"),
            img.replace("https://", "https://a@"),
            img.replace("878", "878/9"),
            img.replace(IMAGE_HOST, "images.steamusercontent.com:9443"),
        ] {
            assert!(!is_public(&Url::parse(&bad.replace("&amp;", "&")).unwrap()));
        }
        let mut data = Sample {
            bytes: vec![0; 128],
            first_ms: 1,
            load: false,
            kind: "image/png".into(),
        };
        assert!(!picture(&data));
        data.bytes[..8].copy_from_slice(b"\x89PNG\r\n\x1a\n");
        assert!(picture(&data));
        data.kind = "text/html".into();
        assert!(!picture(&data));
        data.bytes.clear();
        assert!(!picture(&data));
    }
    #[test]
    fn community_images_are_spread_out_and_bounded() {
        let mut doc = String::from("apphub_Card apphub_CardContent ");
        for i in 0..30 {
            doc.push_str(&format!(
                "<img src=\"{IMAGE_PREFIX}{i}/{}/?imw=512\">",
                "f".repeat(40)
            ));
        }
        let picks = previews(&doc);
        assert_eq!(picks.len(), MAX_IMAGES);
        assert!(picks[0].path().starts_with("/ugc/0/"));
        assert!(picks[1].path().starts_with("/ugc/29/"));
        assert!(picks[2].path().starts_with("/ugc/10/"));
        assert!(picks[3].path().starts_with("/ugc/20/"));
        for size in [128, 32768, 512000, MIN_IMAGE_BYTES, IMAGE_LIMIT] {
            let mut batch = ImageBatch::default();
            for _ in 0..12 {
                let max = batch.next_limit();
                if max == 0 {
                    break;
                }
                batch.bytes += max.min(size);
                batch.count += 1;
            }
            assert!(batch.bytes <= IMAGE_BUDGET);
            assert!((2..=4).contains(&batch.count));
            assert_eq!(batch.next_limit(), 0);
            if size >= MIN_IMAGE_BYTES {
                assert_eq!(batch.count, 2);
            }
        }
    }
    #[test]
    fn different_preview_sizes_are_sampled_without_any_additional_requests() {
        for count in 1..=128 {
            let mut doc = String::from("apphub_Card apphub_CardContent ");
            let mut dimensions = std::collections::BTreeSet::new();
            for i in 0..count {
                let (w, h) = match i {
                    18..=19 | 21..=28 => (128, 128),
                    8..=10 | 12..=17 | 29 => (1024, 0),
                    30..=34 => (512, 512),
                    35.. => (640, 360),
                    _ => (512, 0),
                };
                dimensions.insert((w, h));
                doc.push_str(&format!(
                    "<img src=\"{IMAGE_PREFIX}{i}/{}/?imw={w}&amp;imh={h}\">",
                    "b".repeat(40)
                ));
            }
            let picks = previews(&doc);
            assert_eq!(picks.len(), count.min(MAX_IMAGES));
            let sizes = picks
                .iter()
                .map(preview_size)
                .collect::<std::collections::BTreeSet<_>>();
            let paths = picks
                .iter()
                .map(Url::path)
                .collect::<std::collections::BTreeSet<_>>();
            assert_eq!(sizes.len(), dimensions.len().min(MAX_IMAGES));
            assert_eq!(paths.len(), picks.len());
            assert!(sizes.is_subset(&dimensions));
            if count == 30 {
                assert_eq!(
                    picks.iter().map(preview_size).collect::<Vec<_>>(),
                    [(512, 0), (1024, 0), (128, 128), (1024, 0)]
                );
            }
        }
    }

    #[test]
    fn community_distinguishes_tiny_slow_and_stalled_samples() {
        let mut sample = Sample {
            bytes: vec![0; 36 * 1024],
            first_ms: 450,
            load: false,
            kind: "image/jpeg".into(),
        };
        let mut set = ImageBatch::default();
        for _ in 0..2 {
            set.collect(&sample, 480);
        }
        let (outcome, note) = set.reading(960).unwrap_err();
        assert_eq!(outcome, Outcome::Partial);
        assert!(note.contains("未测速") && !note.contains("响应慢"));
        let slow = set.reading(6000).unwrap_err();
        assert_eq!(slow.0, Outcome::Partial);
        assert!(slow.1.contains("响应慢") && slow.1.contains("未测速"));
        assert!(set.next_limit() > 0);
        sample.bytes.resize(IMAGE_LIMIT, 0);
        set.collect(&sample, 1784);
        let (outcome, note) = set.reading(2744).unwrap_err();
        assert_eq!(outcome, Outcome::Partial);
        assert!(note.contains("图片偏慢"));
        assert_eq!(set.next_limit(), 0);

        let mut fast = ImageBatch::default();
        fast.collect(&sample, 590);
        assert!(fast.reading(590).is_err());
        fast.collect(&sample, 590);
        assert_eq!(fast.transfer_ms, 280);
        assert!(fast.reading(1180).unwrap().contains("MiB/s"));
        assert!(fast.reading(6000).unwrap_err().1.contains("响应慢"));
        // The 1 MiB/s threshold is exactly 2 MiB over 2,000 ms.
        assert_eq!(fast.bytes, 2 * 1024 * 1024);
        for ms in [1999, 2000, 2001, 2048] {
            fast.transfer_ms = ms;
            assert_eq!(fast.reading(ms + 900).is_ok(), ms <= 2000);
        }
        fast.transfer_ms = 0;
        assert!(!fast.reading(900).unwrap().contains("/s"));
    }

    #[test]
    fn directory_uses_only_announced_websocket_endpoints() {
        let response = serde_json::json!({"response":{"success":true,"serverlist":[
          {"type":"websockets","endpoint":"127.0.0.1:443"},
          {"type":"websockets","endpoint":"not-cm.steamserver.net:27019"},
          {"type":"websockets","endpoint":"cmp2-foo.steamserver.net:27019"},
          {"type":"websockets","endpoint":"cmp3-bar.steamserver.net:443"},
          {"type":"tcp","endpoint":"cmp4-baz.steamserver.net:443"}]}});
        let found = endpoints(&serde_json::to_vec(&response).unwrap()).unwrap();
        assert_eq!(
            found,
            vec![
                ("cmp3-bar.steamserver.net".into(), 443),
                ("cmp2-foo.steamserver.net".into(), 27019)
            ]
        );
        assert!(endpoints(b"{}").is_none());
    }
    #[test]
    fn cm_compares_an_announced_pair_and_reports_missing_coverage() {
        let response = serde_json::json!({"response":{"success":true,"serverlist":[
            {"type":"websockets","endpoint":"cmp1-foo.steamserver.net:443"},
            {"type":"websockets","endpoint":"cmp2-foo.steamserver.net:27018"},
            {"type":"websockets","endpoint":"cmp2-foo.steamserver.net:443"},
            {"type":"websockets","endpoint":"cmp3-foo.steamserver.net:27020"}
        ]}});
        let selected = endpoints(&serde_json::to_vec(&response).unwrap()).unwrap();
        assert_eq!(selected[0].0, selected[1].0);
        assert_eq!((selected[0].1, selected[1].1), (443, 27018));
        let partial = connection_reading(&[(443, Ok(())), (443, Ok(()))]).unwrap_err();
        assert_eq!(partial.0, Outcome::Partial);
        assert!(partial.1.contains("未测备用端口"));
        let partial = connection_reading(&[(27019, Ok(()))]).unwrap_err();
        assert_eq!(partial.0, Outcome::Partial);
        assert!(partial.1.contains("未测 443"));
        assert_eq!(
            connection_reading(&[(443, Ok(())), (27020, Err("超时".into()))])
                .unwrap_err()
                .0,
            Outcome::Partial
        );
        assert_eq!(
            connection_reading(&[(443, Err("超时".into())), (27018, Err("超时".into()))])
                .unwrap_err()
                .0,
            Outcome::Failed
        );
        assert!(connection_reading(&[(443, Ok(())), (27018, Ok(()))]).is_ok());
    }
    #[test]
    fn win64_sample_is_bounded_and_validated() {
        let sample = format!(
            r#""version" "1" "file" "sample.zip.{}" "size" "90000" "sha2" "{}""#,
            "a".repeat(40),
            "f".repeat(64)
        );
        assert_eq!(win64(sample.as_bytes()).unwrap().1, 90000);
        for bad in [
            sample.replace("sample", "../sample"),
            sample.replace("90000", "999999999"),
            sample.replace("sha2", "sha1"),
            sample.replace("ffff", "qqqq"),
        ] {
            assert!(win64(bad.as_bytes()).is_none());
        }
    }
    #[test]
    fn unavailable_and_cancelled_do_not_claim_a_success() {
        let seen = std::sync::Mutex::new(Vec::new());
        run(0, &AtomicBool::new(false), |i, v| {
            assert_eq!(v.outcome, Outcome::Failed);
            seen.lock().unwrap().push(i);
        });
        assert_eq!(seen.lock().unwrap().len(), ITEMS.len());
        run(0, &AtomicBool::new(true), |_, _| panic!("cancelled"));
    }
}
