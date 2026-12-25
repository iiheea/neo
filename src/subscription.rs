//! Fetch only the subscribed node catalogue; never import server-side application settings.
use crate::{
    catalog_import::Catalog,
    model::{Subscription, SubscriptionUsage},
    runtime::quota,
};
use reqwest::{Client, StatusCode, Url, header::LOCATION};
#[cfg(test)]
#[path = "subscription_checks.rs"]
mod checks;
use std::{
    io::Read,
    sync::atomic::{AtomicBool, Ordering},
    time::Duration,
};

const MAX: usize = 8 * 1024 * 1024;
type Payload = (Vec<u8>, Option<(u64, u64)>, Url);
pub(crate) type Update = (Catalog, SubscriptionUsage);

fn allowed(u: &Url) -> bool {
    matches!(u.scheme(), "https" | "http")
        && u.host_str().is_some()
        && u.username().is_empty()
        && u.password().is_none()
        && u.port() != Some(0)
}

fn endpoint(raw: &str) -> Result<Url, String> {
    let raw = raw.trim();
    if raw.contains(['\n', '\r', '\\', '\0']) || !raw.contains("://") {
        return Err("订阅地址无效".into());
    }
    Url::parse(raw)
        .ok()
        .filter(allowed)
        .ok_or_else(|| "订阅地址无效".into())
}

pub fn valid_source(s: &str) -> bool {
    if s.contains("://") {
        endpoint(s).is_ok()
    } else {
        std::path::Path::new(s).is_file()
    }
}

pub(crate) fn load(
    s: &Subscription,
    proxy: Option<u16>,
    stop: &AtomicBool,
) -> Result<Update, String> {
    if s.url.contains("://") {
        return fetch(s, proxy, stop, Client::builder());
    }
    let mut body = Vec::new();
    std::fs::File::open(&s.url)
        .and_then(|f| f.take(MAX as u64 + 1).read_to_end(&mut body))
        .map_err(|_| "文件读取失败")?;
    let (catalog, _) = decode(s, &body, stop)?;
    Ok((catalog, SubscriptionUsage::default()))
}

#[derive(Default)]
struct Hints {
    traffic: bool,
    remaining: Option<u64>,
    conflict: bool,
}

impl Hints {
    fn observe(&mut self, text: &str) -> bool {
        for prefix in [
            "剩余流量",
            "剩餘流量",
            "流量剩余",
            "流量剩餘",
            "Traffic Left",
            "Remaining Traffic",
        ] {
            let Some(name) = text.get(..prefix.len()) else {
                continue;
            };
            if !name.eq_ignore_ascii_case(prefix) {
                continue;
            }
            self.traffic = true;
            let raw = text[prefix.len()..]
                .trim_start()
                .trim_start_matches([':', '：'])
                .trim();
            if let Some(bytes) = traffic_bytes(raw) {
                if self.remaining.is_some_and(|old| old != bytes) {
                    self.conflict = true;
                }
                self.remaining = Some(bytes);
            }
            return true;
        }
        false
    }
}

// Only consume a single explicit quantity. In particular, don't turn dates,
// ratios, annotations or arbitrary numbers in server names into account usage.
fn traffic_bytes(text: &str) -> Option<u64> {
    let split = text.find(|c: char| !c.is_ascii_digit() && c != '.')?;
    let scale = match text[split..].trim().to_ascii_uppercase().as_str() {
        "B" => 0,
        "K" | "KB" | "KIB" => 10,
        "M" | "MB" | "MIB" => 20,
        "G" | "GB" | "GIB" => 30,
        "T" | "TB" | "TIB" => 40,
        "P" | "PB" | "PIB" => 50,
        _ => return None,
    };
    let raw = &text[..split];
    let (whole, frac) = raw.split_once('.').unwrap_or((raw, ""));
    if frac.len() > 9 || raw.ends_with('.') {
        return None;
    }
    let mut bytes = u128::from(whole.parse::<u64>().ok()?) << scale;
    if !frac.is_empty() {
        let fraction = u128::from(frac.parse::<u32>().ok()?) << scale;
        let divisor = 10u128.pow(frac.len() as u32);
        bytes += (fraction + divisor / 2) / divisor;
    }
    u64::try_from(bytes).ok()
}

fn decode(s: &Subscription, body: &[u8], stop: &AtomicBool) -> Result<(Catalog, Hints), String> {
    if stop.load(Ordering::Acquire) {
        return Err("已取消".into());
    }
    if body.len() > MAX {
        return Err("订阅过大".into());
    }
    let text = std::str::from_utf8(body).map_err(|_| "订阅编码错误")?;
    let mut catalog = crate::catalog_import::parse(text, s)?;
    let mut hints = Hints::default();
    if s.url.contains("://") {
        let mut notices = 0;
        catalog.nodes.retain(|n| {
            let label = n.name.trim_start();
            // A provider may prefix its own quota/expiry rows with "[type]".
            let label = label
                .strip_prefix('[')
                .and_then(|s| s.split_once(']'))
                .filter(|(prefix, _)| !prefix.is_empty() && prefix.len() <= 24)
                .map(|(_, s)| s.trim_start())
                .unwrap_or(label);
            let hint = hints.observe(label)
                || [
                    "设备过多",
                    "请去官网",
                    "获取新订阅",
                    "使用说明",
                    "订阅已过期",
                    "套餐已过期",
                    "流量已用尽",
                    "您的订阅已失效",
                ]
                .iter()
                .any(|hint| label.contains(hint))
                || [
                    "距离下次重置",
                    "套餐到期",
                    "到期时间",
                    "流量重置",
                    "下次重置时间",
                    "订阅到期",
                    "订阅已失效",
                    "该订阅已失效",
                    "Expire Date",
                ]
                .iter()
                .any(|hint| label.starts_with(hint));
            if hint {
                notices += 1;
                return false;
            }
            let local = n
                .server
                .trim_end_matches('.')
                .eq_ignore_ascii_case("localhost")
                || n.server
                    .parse::<std::net::IpAddr>()
                    .is_ok_and(|a| a.is_loopback() || a.is_unspecified());
            !local
        });
        if catalog.nodes.is_empty() {
            if notices > 0 {
                return Err("订阅返回服务商提示，请检查订阅状态".into());
            }
            return Err("订阅返回的节点全部指向本机".into());
        }
    }
    Ok((catalog, hints))
}

fn fetch(
    source: &Subscription,
    proxy: Option<u16>,
    stop: &AtomicBool,
    builder: reqwest::ClientBuilder,
) -> Result<Update, String> {
    let url = endpoint(&source.url)?;
    // Subscription servers negotiate the response format from the client token.
    // Do not inherit a stale HTTP_PROXY on first launch, or silently bypass a live session.
    let mut builder = builder
        .no_proxy()
        .redirect(reqwest::redirect::Policy::none())
        .connect_timeout(Duration::from_secs(8))
        .user_agent(concat!("v2rayN/7.24.8 Rain/", env!("CARGO_PKG_VERSION")));
    if let Some(port) = proxy {
        if port == 0 {
            return Err("订阅代理端口无效".into());
        }
        builder = builder.proxy(
            reqwest::Proxy::all(format!("http://127.0.0.1:{port}"))
                .map_err(|_| "订阅代理不可用")?,
        );
    }
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .map_err(|_| "订阅请求无法启动")?;
    let outcome = rt.block_on(async {
        let client = builder.build().map_err(|_| "订阅请求无法启动")?;
        let deadline = tokio::time::Instant::now() + Duration::from_secs(20);
        let mut pending = std::pin::pin!(async {
            let (body, mut quota, final_url) =
                tokio::time::timeout_at(deadline, request(&client, url))
                    .await
                    .map_err(|_| "订阅请求超时")??;
            let (catalog, hints) = decode(source, &body, stop)?;
            // Some link feeds give only a balance but expose full counters
            // with another format. Never download or apply a second catalogue.
            if quota.is_none() && hints.traffic && !stop.load(Ordering::Acquire) {
                let budget = deadline
                    .saturating_duration_since(tokio::time::Instant::now())
                    .min(Duration::from_secs(3));
                if !budget.is_zero() {
                    quota = client
                        .head(final_url)
                        .header(
                            "User-Agent",
                            concat!("Clash.Meta/1.19.35 Rain/", env!("CARGO_PKG_VERSION")),
                        )
                        .header("Cache-Control", "no-cache")
                        .timeout(budget)
                        .send()
                        .await
                        .ok()
                        .filter(|r| r.status() == StatusCode::OK)
                        .and_then(|r| usage_header(r.headers()));
                }
            }
            let remaining = hints
                .remaining
                .filter(|_| quota.is_none() && !hints.conflict);
            Ok((catalog, SubscriptionUsage { quota, remaining }))
        });
        loop {
            if stop.load(Ordering::Acquire) {
                return Err("已取消".into());
            }
            if let Ok(done) =
                tokio::time::timeout(Duration::from_millis(50), pending.as_mut()).await
            {
                if stop.load(Ordering::Acquire) {
                    return Err("已取消".into());
                }
                return done;
            }
        }
    });
    // Never wait for a stalled system name lookup on the cancel path.
    rt.shutdown_background();
    outcome
}

// Never echo a URL, authentication token, or untrusted response text in the UI/log.
fn request_error(err: reqwest::Error) -> String {
    if err.is_timeout() {
        return "订阅请求超时".into();
    }
    let mut source = std::error::Error::source(&err);
    while let Some(e) = source {
        let cause = e.to_string().to_ascii_lowercase();
        if cause.contains("certificate") {
            return "订阅证书校验失败".into();
        }
        if cause.contains("dns error") {
            return "订阅域名解析失败".into();
        }
        source = e.source();
    }
    if err.is_connect() {
        "无法连接订阅服务"
    } else {
        "订阅响应不完整"
    }
    .into()
}

fn usage_header(headers: &reqwest::header::HeaderMap) -> Option<(u64, u64)> {
    let mut fields = String::new();
    for value in headers.get_all("subscription-userinfo") {
        fields.push_str(value.to_str().ok()?);
        fields.push(';');
    }
    quota(&fields)
}

async fn request(client: &Client, mut url: Url) -> Result<Payload, String> {
    for hop in 0..=4 {
        let mut response = client
            .get(url.clone())
            .header("Cache-Control", "no-cache")
            .send()
            .await
            .map_err(request_error)?;
        match response.status() {
            StatusCode::OK => (),
            StatusCode::MOVED_PERMANENTLY
            | StatusCode::FOUND
            | StatusCode::SEE_OTHER
            | StatusCode::TEMPORARY_REDIRECT
            | StatusCode::PERMANENT_REDIRECT => {
                let destination = response
                    .headers()
                    .get(LOCATION)
                    .and_then(|h| h.to_str().ok())
                    .and_then(|s| url.join(s).ok())
                    .filter(allowed)
                    .ok_or("订阅跳转地址无效")?;
                if url.scheme() == "https" && destination.scheme() != "https" {
                    return Err("拒绝不安全的订阅跳转".into());
                }
                if hop == 4 {
                    return Err("订阅跳转次数过多".into());
                }
                url = destination;
                continue;
            }
            code => return Err(format!("订阅服务器返回 HTTP {}", code.as_u16())),
        }
        if response.content_length().is_some_and(|n| n > MAX as u64) {
            return Err("订阅过大".into());
        }
        let info = usage_header(response.headers());
        let mut bytes = Vec::new();
        while let Some(chunk) = response.chunk().await.map_err(request_error)? {
            if chunk.len() > MAX - bytes.len() {
                return Err("订阅过大".into());
            }
            bytes.extend_from_slice(&chunk);
        }
        if bytes.is_empty() {
            return Err("订阅内容为空".into());
        }
        return Ok((bytes, info, url));
    }
    Err("订阅跳转次数过多".into())
}
