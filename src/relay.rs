//! Stable local HTTP and SOCKS ports. Like Rain's Go relayHub, assign the
//! upstream once, when accepting a stream, not once per read. One I/O thread
//! owns the public listeners, the current bridge's listeners and all copies.
use crate::core::Core;
use std::{
    io,
    net::Ipv4Addr,
    sync::{
        Arc, Mutex, Weak,
        atomic::{AtomicU64, Ordering},
    },
    thread::JoinHandle,
    time::Duration,
};
use tokio::{net::TcpStream, runtime::Handle, sync::oneshot, task::JoinSet};

struct Ports {
    http: u16,
    socks: u16,
    named: Option<u16>,
}
impl From<&Core> for Ports {
    fn from(c: &Core) -> Self {
        Self {
            http: c.http,
            socks: c.socks,
            named: c.named,
        }
    }
}
// Only local HTTP-to-engine dials are counted. A remote TLS failure or
// an unavailable website after a successful dial is not an ingress failure.
#[derive(Default)]
struct HttpDials {
    connected: AtomicU64,
    failed: AtomicU64,
}
#[derive(Default, Debug, Copy, Clone)]
pub(crate) struct DialSample {
    pub connected: u64,
    pub failed: u64,
}
impl HttpDials {
    fn sample(&self) -> DialSample {
        DialSample {
            failed: self.failed.load(Ordering::Relaxed),
            connected: self.connected.load(Ordering::Relaxed),
        }
    }
}

#[derive(Clone)]
struct Target(Arc<Mutex<Arc<Ports>>>, Arc<HttpDials>);

impl Target {
    fn new(ports: Ports) -> Self {
        Self(Arc::new(Mutex::new(Arc::new(ports))), Arc::default())
    }

    fn reserve(&self) -> Arc<Ports> {
        self.0.lock().unwrap().clone()
    }

    fn replace(&self, ports: Ports) -> Weak<Ports> {
        let mut active = self.0.lock().unwrap();
        let old = Arc::downgrade(&active);
        *active = Arc::new(ports);
        old
    }
}

impl Ports {
    // Keep the retiring engine alive until both directions have finished.
    async fn forward<S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin>(
        self: Arc<Self>,
        mut peer: S,
        mut upstream: S,
    ) -> io::Result<(u64, u64)> {
        let result = tokio::io::copy_bidirectional(&mut peer, &mut upstream).await;
        drop(self);
        result
    }
}

#[derive(Clone, Copy)]
enum Entry {
    Http,
    Socks,
    Named,
}

// A stalled Windows loopback handshake can stay in SYN_SENT long after
// another socket to the same listener is usable. A fresh attempt is safe
// only before handing the stream to the request code. Keep the original
// deadline and pinned destination even if the user switches in between.
async fn connect_local<T, F: Future<Output = io::Result<T>>>(
    mut open: impl FnMut() -> F,
) -> io::Result<T> {
    let started = tokio::time::Instant::now();
    for ms in [320, 840, 1_680, 2_000] {
        let until = started + Duration::from_millis(ms);
        if tokio::time::Instant::now() >= until {
            continue;
        }
        match tokio::time::timeout_at(until, open()).await {
            // The OS can report a failed handshake before Tokio's timer.
            // Retry only a transient connect, never a refusal or a write.
            Ok(Err(e))
                if ms < 2_000
                    && matches!(
                        e.kind(),
                        io::ErrorKind::ConnectionAborted
                            | io::ErrorKind::ConnectionReset
                            | io::ErrorKind::Interrupted
                            | io::ErrorKind::TimedOut
                    ) =>
            {
                tokio::time::sleep_until(
                    (tokio::time::Instant::now() + Duration::from_millis(15)).min(until),
                )
                .await
            }
            Ok(result) => return result,
            Err(_) => continue,
        }
    }
    Err(io::ErrorKind::TimedOut.into())
}

async fn serve_peer<S, F>(
    slot: Arc<Ports>,
    entry: Entry,
    mut peer: S,
    activity: &HttpDials,
    mut open: impl FnMut(u16) -> F,
) -> io::Result<()>
where
    S: tokio::io::AsyncRead + tokio::io::AsyncWrite + Unpin,
    F: Future<Output = io::Result<S>>,
{
    let port = match entry {
        Entry::Http => slot.http,
        Entry::Socks => slot.socks,
        Entry::Named => slot.named.unwrap_or(slot.socks),
    };
    let result = connect_local(|| open(port)).await;
    if matches!(entry, Entry::Http) {
        let count = if result.is_ok() {
            &activity.connected
        } else {
            &activity.failed
        };
        count.fetch_add(1, Ordering::Relaxed);
    }
    let mut upstream = result?;
    // SOCKS5 UDP ASSOCIATE returns the core's own loopback UDP port.
    // Its controlling TCP stream pins the same core.
    if !matches!(entry, Entry::Named) {
        let initial =
            crate::authority::forward(&mut peer, &mut upstream, matches!(entry, Entry::Socks));
        tokio::time::timeout(Duration::from_secs(30), initial).await??;
    }
    slot.forward(peer, upstream).await.map(|_| ())
}

// Only retry a new connection to Rain's local core. Keep the selected
// destination and never replay an application's request.
async fn open_core(port: u16, retry: bool) -> io::Result<TcpStream> {
    let addr = (Ipv4Addr::LOCALHOST, port);
    let stream = if retry && let Ok(socket) = crate::ingress::spare_source(port) {
        socket.set_nonblocking(true)?;
        tokio::net::TcpSocket::from_std_stream(socket.into())
            .connect(addr.into())
            .await?
    } else {
        TcpStream::connect(addr).await?
    };
    let _ = stream.set_nodelay(true);
    Ok(stream)
}

async fn serve(
    listener: tokio::net::TcpListener,
    target: Target,
    entry: Entry,
    mut probes: Vec<std::net::TcpStream>,
) {
    let public_http = !probes.is_empty() && matches!(entry, Entry::Http);
    // Transfers belong to this listener. Reap them on completion, even when
    // there are no further accepts. Dropping the listener cancels its copies.
    let mut streams = JoinSet::new();
    loop {
        let incoming = std::future::poll_fn(|cx| {
            while let std::task::Poll::Ready(Some(_)) = streams.poll_join_next(cx) {}
            listener.poll_accept(cx)
        })
        .await;
        let Ok((peer, addr)) = incoming else {
            tokio::time::sleep(Duration::from_millis(50)).await;
            continue;
        };
        if let Some(i) = probes
            .iter()
            .position(|s| s.local_addr().ok() == Some(addr))
        {
            probes.swap_remove(i);
            continue;
        }
        // Reserve the old process before dispatch. In particular, a pending
        // connect and a half-closed response are still live sessions.
        let slot = target.reserve();
        let activity = target.1.clone();
        streams.spawn(async move {
            let _ = peer.set_nodelay(true);
            // The network owner sends an empty half-close to test the public
            // accept loop. Never connect to an engine for an empty request.
            // Peeking leaves every byte of real HTTP input untouched.
            if public_http
                && !matches!(
                    tokio::time::timeout(Duration::from_secs(30), peer.peek(&mut [0])).await,
                    Ok(Ok(1))
                )
            {
                return;
            }
            let mut retry = false;
            let _ = serve_peer(slot, entry, peer, &activity, |port| {
                open_core(port, std::mem::replace(&mut retry, true))
            })
            .await;
        });
    }
}

#[cfg(test)]
#[test]
fn handoff_preserves_pending_and_half_closed_streams() {
    use tokio::io::{AsyncReadExt, AsyncWriteExt, duplex};
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .build()
        .unwrap();
    rt.block_on(async {
        tokio::time::timeout(Duration::from_secs(8), async {
            let ports = |i| Ports {
                http: 12000 + i,
                socks: 14000 + i,
                named: Some(16000 + i),
            };
            let target = Target::new(ports(0));
            for i in 0..256_u16 {
                let inflight = target.reserve();
                assert_eq!(inflight.http, 12000 + i);
                let (mut caller, peer) = duplex(64);
                let (mut remote, upstream) = duplex(64);
                let early = (i % 2 == 0).then(|| target.replace(ports(i + 1)));
                let task = tokio::spawn(inflight.forward(peer, upstream));
                caller.write_all(&i.to_be_bytes()).await.unwrap();
                caller.shutdown().await.unwrap();
                let mut request = Vec::new();
                remote.read_to_end(&mut request).await.unwrap();
                assert_eq!(request, i.to_be_bytes());
                let old = early.unwrap_or_else(|| target.replace(ports(i + 1)));
                assert_eq!(old.strong_count(), 1);
                assert!(old.upgrade().is_some());
                assert_eq!(target.reserve().socks, 14001 + i);
                let response = vec![i as u8; 8192];
                let sender = tokio::spawn(async move {
                    remote.write_all(&response).await.unwrap();
                    remote.shutdown().await.unwrap();
                });
                let mut body = Vec::new();
                caller.read_to_end(&mut body).await.unwrap();
                sender.await.unwrap();
                assert_eq!(task.await.unwrap().unwrap(), (2, 8192));
                assert_eq!(body, vec![i as u8; 8192]);
                assert_eq!(old.strong_count(), 0);
                assert!(old.upgrade().is_none());
            }
        })
        .await
        .expect("handoff stalled");
    });
}

pub struct Retiring {
    slot: Weak<Ports>,
    pub core: Core,
    pub missed: u8,
}
impl Retiring {
    pub fn drained(&self) -> bool {
        self.slot.strong_count() == 0
    }
}

// No bridge socket is shared with applications or reused across takeovers.
// An upstream handshake can still be pending long after the bridge has
// exited. Its SOCKS client cannot read a reply at that point. Scoping both
// entries to the bridge leaves ordinary half-closed requests untouched.
#[cfg_attr(test, derive(Clone))]
pub(crate) struct BridgeTarget {
    runtime: Handle,
    target: Target,
}

pub(crate) struct BridgePorts {
    pub socks: u16,
    pub named: u16,
    _listeners: JoinSet<()>,
}
impl BridgeTarget {
    pub(crate) fn http_dials(&self) -> DialSample {
        self.target.1.sample()
    }
    pub(crate) fn bind(&self, stop: &std::sync::atomic::AtomicBool) -> io::Result<BridgePorts> {
        let _enter = self.runtime.enter();
        let mut listeners = JoinSet::new();
        let mut listen = |entry| -> io::Result<u16> {
            let socket = crate::ingress::private_listener(stop)?;
            let port = socket.local_addr()?.port();
            let socket = tokio::net::TcpListener::from_std(socket)?;
            listeners.spawn(serve(socket, self.target.clone(), entry, Vec::new()));
            Ok(port)
        };
        Ok(BridgePorts {
            socks: listen(Entry::Socks)?,
            named: listen(Entry::Named)?,
            _listeners: listeners,
        })
    }
}

pub struct Relay {
    runtime: Handle,
    target: Target,
    stop: Option<oneshot::Sender<()>>,
    thread: Option<JoinHandle<()>>,
    pub retiring: Vec<Retiring>,
    cleanup: Vec<(&'static str, JoinHandle<[u64; 2]>)>,
    tail: [u64; 2],
}
impl Relay {
    pub fn start(
        http: crate::ingress::Checked,
        socks: crate::ingress::Checked,
        current: &Core,
    ) -> io::Result<Self> {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()?;
        http.socket.set_nonblocking(true)?;
        socks.socket.set_nonblocking(true)?;
        let (http_probes, socks_probes) = (http.probes, socks.probes);
        let runtime = rt.handle().clone();
        let (http, socks) = {
            let _enter = rt.enter();
            (
                tokio::net::TcpListener::from_std(http.socket)?,
                tokio::net::TcpListener::from_std(socks.socket)?,
            )
        };
        let target = Target::new(current.into());
        let dest = target.clone();
        let (stop, quit) = oneshot::channel();
        let thread = std::thread::Builder::new()
            .name("rain-ingress".into())
            .spawn(move || {
                rt.block_on(async {
                    tokio::spawn(serve(http, dest.clone(), Entry::Http, http_probes));
                    tokio::spawn(serve(socks, dest, Entry::Socks, socks_probes));
                    let _ = quit.await;
                });
            })?;
        Ok(Self {
            runtime,
            target,
            stop: Some(stop),
            thread: Some(thread),
            retiring: Vec::new(),
            cleanup: Vec::new(),
            tail: [0; 2],
        })
    }
    pub(crate) fn bridge_target(&self) -> BridgeTarget {
        BridgeTarget {
            runtime: self.runtime.clone(),
            target: self.target.clone(),
        }
    }
    pub fn activate(&mut self, old: Core, new: &Core) {
        let slot = self.target.replace(new.into());
        self.retiring.push(Retiring {
            slot,
            core: old,
            missed: 0,
        });
        // The old destination is no longer reachable to a new accept. A
        // drained core can take its final sample off-thread immediately.
        for i in (0..self.retiring.len()).rev() {
            if self.retiring[i].drained() {
                let old = self.retiring.swap_remove(i);
                self.finish(old.core, true);
            }
        }
    }
    // One reference per stream accepted before the handoff. No client
    // information is kept, and reading the count never holds a slot open.
    pub fn old_connections(&self, name: &str) -> usize {
        self.retiring
            .iter()
            .filter(|s| s.core.name == name)
            .map(|s| s.slot.strong_count())
            .sum()
    }
    pub fn busy(&self, name: &str) -> bool {
        self.retiring.iter().any(|s| s.core.name == name)
            || self
                .cleanup
                .iter()
                .any(|(n, t)| *n == name && !t.is_finished())
    }
    pub fn dispose(&mut self, core: Core) {
        self.finish(core, false);
    }
    fn finish(&mut self, core: Core, account: bool) {
        self.collect(false);
        let name = core.name;
        if let Ok(task) = std::thread::Builder::new()
            .name("rain-retire".into())
            .spawn(move || {
                if account {
                    for attempt in 0..3 {
                        if let Some(t) = crate::core::counters(core.name, core.stats, &core.secret)
                        {
                            return std::array::from_fn(|i| t[i].saturating_sub(core.totals[i]));
                        }
                        if attempt != 2 {
                            std::thread::sleep(Duration::from_millis(40));
                        }
                    }
                }
                [0; 2]
            })
        {
            self.cleanup.push((name, task));
        }
    }
    fn collect(&mut self, wait: bool) {
        for i in (0..self.cleanup.len()).rev() {
            if wait || self.cleanup[i].1.is_finished() {
                let (_, task) = self.cleanup.swap_remove(i);
                if let Ok(delta) = task.join() {
                    for (total, added) in self.tail.iter_mut().zip(delta) {
                        *total = total.saturating_add(added);
                    }
                }
            }
        }
    }
    pub fn take_tail(&mut self) -> [u64; 2] {
        self.collect(false);
        std::mem::take(&mut self.tail)
    }
    pub fn shutdown(&mut self) {
        self.stop.take();
        if let Some(thread) = self.thread.take() {
            let _ = thread.join();
        }
        self.collect(true);
    }
}
impl Drop for Relay {
    fn drop(&mut self) {
        self.shutdown()
    }
}

#[cfg(test)]
mod bridge_tests {
    use super::*;
    use std::net::TcpListener;
    use tokio::{
        io::{AsyncReadExt, AsyncWriteExt},
        net::TcpListener as Listener,
        time::timeout,
    };

    async fn listener() -> Listener {
        let socket = tokio::task::spawn_blocking(crate::ingress::test_listener)
            .await
            .unwrap();
        Listener::from_std(socket).unwrap()
    }
    async fn client(port: u16) -> io::Result<TcpStream> {
        let (socket, _) = tokio::task::spawn_blocking(move || {
            crate::ingress::dial(port, Duration::from_millis(300))
        })
        .await
        .unwrap()?;
        socket.set_nonblocking(true)?;
        TcpStream::from_std(socket)
    }
    async fn pair(front: u16, destination: &Listener) -> (TcpStream, TcpStream) {
        let client = client(front).await.unwrap();
        let (server, _) = destination.accept().await.unwrap();
        (client, server)
    }
    async fn transferred(client: &mut TcpStream, server: &mut TcpStream, data: &[u8]) {
        client.write_all(data).await.unwrap();
        let mut buf = vec![0; data.len()];
        server.read_exact(&mut buf).await.unwrap();
        assert_eq!(buf, data);
    }
    async fn closed(stream: &mut TcpStream) {
        match stream.read(&mut [0]).await {
            Ok(0) => {}
            Err(e)
                if matches!(
                    e.kind(),
                    io::ErrorKind::ConnectionReset | io::ErrorKind::ConnectionAborted
                ) => {}
            other => panic!("bridge did not close: {other:?}"),
        }
    }
    async fn await_count(slot: &Weak<Ports>, count: usize) {
        timeout(Duration::from_secs(2), async {
            while slot.strong_count() != count {
                tokio::time::sleep(Duration::from_millis(5)).await;
            }
        })
        .await
        .expect("unexpected live stream count");
    }
    fn run(f: impl Future<Output = ()>) {
        tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()
            .unwrap()
            .block_on(async {
                timeout(Duration::from_secs(12), f)
                    .await
                    .expect("bridge test stalled")
            });
    }

    #[test]
    fn alternate_core_dial_uses_a_fresh_loopback_port() {
        run(async {
            let checked = crate::ingress::bind(0, 0, &std::sync::atomic::AtomicBool::new(false))
                .unwrap()
                .0;
            for p in checked.probes {
                assert_eq!(checked.socket.accept().unwrap().1, p.local_addr().unwrap());
            }
            checked.socket.set_nonblocking(true).unwrap();
            let dest = Listener::from_std(checked.socket).unwrap();
            let mut stream = connect_local(|| open_core(checked.port, true))
                .await
                .unwrap();
            let (mut server, src) = dest.accept().await.unwrap();
            assert!(src.ip().is_loopback() && src.port() >= 49152);
            assert_eq!(src, stream.local_addr().unwrap());
            transferred(&mut stream, &mut server, b"one request").await;
            transferred(&mut server, &mut stream, b"one response").await;
        });
    }

    #[test]
    fn first_client_precedes_self_test_and_empty_watchdog_never_contacts_backend() {
        run(async {
            let public = listener().await;
            let addr = public.local_addr().unwrap();
            let backend = listener().await;
            let target = Target::new(Ports {
                http: backend.local_addr().unwrap().port(),
                socks: 0,
                named: None,
            });
            let mut real = client(addr.port()).await.unwrap();
            let mut probes = Vec::new();
            for _ in 0..3 {
                probes.push(client(addr.port()).await.unwrap().into_std().unwrap());
            }
            let task = tokio::spawn(serve(public, target.clone(), Entry::Http, probes));
            let header = b"CONNECT example.org:443 HTTP/1.1\r\n\r\n";
            real.write_all(header).await.unwrap();
            let (mut remote, _) = backend.accept().await.unwrap();
            let mut bytes = vec![0; header.len()];
            remote.read_exact(&mut bytes).await.unwrap();
            assert_eq!(bytes, header);
            transferred(&mut remote, &mut real, b"received").await;
            for _ in 0..3 {
                assert_ne!(
                    tokio::task::spawn_blocking(move || crate::net_guard::responsive(addr.port()))
                        .await
                        .unwrap(),
                    crate::net_guard::Reach::Stalled
                );
            }
            assert!(
                timeout(Duration::from_millis(100), backend.accept())
                    .await
                    .is_err()
            );
            assert_eq!(target.1.sample().connected, 1);
            assert_eq!(target.1.sample().failed, 0);
            task.abort();
        });
    }

    #[test]
    fn slow_loopback_retries_only_before_writing_and_preserves_a_single_reply() {
        run(async {
            let dest = listener().await;
            let addr = dest.local_addr().unwrap();
            let mut attempts = 0;
            let mut sender = connect_local(|| {
                attempts += 1;
                let n = attempts;
                async move {
                    if n == 1 {
                        return std::future::pending().await;
                    }
                    client(addr.port()).await
                }
            })
            .await
            .unwrap();
            assert_eq!(attempts, 2);
            let (mut peer, _) = dest.accept().await.unwrap();
            transferred(&mut sender, &mut peer, b"one request").await;
            transferred(&mut peer, &mut sender, b"one response").await;
            assert!(
                timeout(Duration::from_millis(80), dest.accept())
                    .await
                    .is_err()
            );
        });
    }

    #[test]
    fn local_retry_keeps_the_deadline_and_stops_on_refusal_or_cancellation() {
        run(async {
            let mut attempts = 0;
            let err = connect_local(|| {
                attempts += 1;
                std::future::ready(Err::<(), _>(io::ErrorKind::ConnectionRefused.into()))
            })
            .await
            .unwrap_err();
            assert_eq!(err.kind(), io::ErrorKind::ConnectionRefused);
            assert_eq!(attempts, 1);
            let mut attempts = 0;
            let wait = connect_local(|| {
                attempts += 1;
                std::future::pending::<io::Result<()>>()
            });
            assert!(timeout(Duration::from_millis(60), wait).await.is_err());
            assert_eq!(attempts, 1);
            let start = tokio::time::Instant::now();
            let mut attempts = 0;
            let err = connect_local(|| {
                attempts += 1;
                std::future::pending::<io::Result<()>>()
            })
            .await
            .unwrap_err();
            assert_eq!(err.kind(), io::ErrorKind::TimedOut);
            assert_eq!(attempts, 4);
            assert!(start.elapsed() >= Duration::from_secs(2));
            assert!(start.elapsed() < Duration::from_millis(2400));
        });
    }

    #[test]
    fn ending_one_bridge_releases_its_pending_requests_and_preserves_public_replies() {
        run(async {
            let (old, named, next, public) = (
                listener().await,
                listener().await,
                listener().await,
                listener().await,
            );
            let old_port = old.local_addr().unwrap().port();
            let next_port = next.local_addr().unwrap().port();
            let entry = public.local_addr().unwrap().port();
            let target = Target::new(Ports {
                http: old_port,
                socks: old_port,
                named: Some(named.local_addr().unwrap().port()),
            });
            let bridge = BridgeTarget {
                runtime: Handle::current(),
                target: target.clone(),
            };
            let serve_public = tokio::spawn(serve(public, target.clone(), Entry::Http, Vec::new()));
            let first = bridge.bind(&Default::default()).unwrap();
            let (mut app, mut reply) = pair(entry, &old).await;
            transferred(
                &mut app,
                &mut reply,
                b"CONNECT example.org:443 HTTP/1.1\r\n\r\n",
            )
            .await;
            app.shutdown().await.unwrap();
            closed(&mut reply).await;
            let (mut pending, mut greeting) = pair(first.socks, &old).await;
            transferred(&mut pending, &mut greeting, b"\x05\x01\x00").await;
            let (mut peer, mut upstream) = pair(first.named, &named).await;
            transferred(&mut peer, &mut upstream, b"named-before").await;
            let retired = target.replace(Ports {
                http: next_port,
                socks: next_port,
                named: None,
            });
            assert_eq!(retired.strong_count(), 3);
            transferred(&mut upstream, &mut peer, b"still on old core").await;
            peer.shutdown().await.unwrap();
            closed(&mut upstream).await;
            // Reopening immediately must not inherit a cancellation from the first bridge.
            let second = bridge.bind(&Default::default()).unwrap();
            let (mut live, mut backend) = pair(second.named, &next).await;
            transferred(&mut live, &mut backend, b"fresh").await;
            drop(first);
            await_count(&retired, 1).await;
            closed(&mut pending).await;
            closed(&mut greeting).await;
            closed(&mut peer).await;
            transferred(&mut backend, &mut live, b"new response").await;
            transferred(&mut reply, &mut app, b"public response").await;
            reply.shutdown().await.unwrap();
            closed(&mut app).await;
            await_count(&retired, 0).await;
            drop(second);
            closed(&mut live).await;
            closed(&mut backend).await;
            let (mut later, mut upstream) = pair(entry, &next).await;
            transferred(&mut later, &mut upstream, b"GET / HTTP/1.1\r\n\r\n").await;
            serve_public.abort();
        });
    }
    #[test]
    fn cancelled_tunnel_starts_drop_socks_and_named_listeners() {
        run(async {
            let dest = listener().await;
            let port = dest.local_addr().unwrap().port();
            let target = Target::new(Ports {
                http: port,
                socks: port,
                named: None,
            });
            let owner = BridgeTarget {
                runtime: Handle::current(),
                target: target.clone(),
            };
            for _ in 0..32 {
                let tunnel = owner.bind(&Default::default()).unwrap();
                let ports = [tunnel.socks, tunnel.named];
                let mut incoming = Vec::new();
                for p in ports {
                    incoming.push(pair(p, &dest).await);
                }
                let old = target.replace(Ports {
                    http: port,
                    socks: port,
                    named: None,
                });
                assert_eq!(old.strong_count(), 2);
                drop(tunnel);
                await_count(&old, 0).await;
                for (mut a, mut b) in incoming {
                    closed(&mut a).await;
                    closed(&mut b).await;
                }
                for p in ports {
                    assert!(TcpListener::bind((Ipv4Addr::LOCALHOST, p)).is_ok());
                }
            }
        });
    }
}

#[cfg(test)]
#[test]
fn transient_local_connect_failure_is_retryable_only_before_sending() {
    use tokio::io::{AsyncReadExt, AsyncWriteExt, duplex};
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .build()
        .unwrap();
    rt.block_on(async {
        for kind in [
            io::ErrorKind::ConnectionReset,
            io::ErrorKind::ConnectionAborted,
            io::ErrorKind::Interrupted,
            io::ErrorKind::TimedOut,
        ] {
            let mut calls = 0;
            let (incoming, mut oracle) = duplex(128);
            let mut backend = Some(incoming);
            let result = connect_local(|| {
                calls += 1;
                std::future::ready(if calls == 1 {
                    Err(kind.into())
                } else {
                    Ok(backend.take().expect("one successful connection only"))
                })
            })
            .await;
            println!(
                "initial_error={kind:?} attempts={calls} recovered={}",
                result.is_ok()
            );
            let mut connected = result.unwrap();
            assert_eq!(calls, 2);
            let bytes = b"CONNECT origin.invalid:443 HTTP/1.1\r\n\r\n";
            connected.write_all(bytes).await.unwrap();
            connected.shutdown().await.unwrap();
            let mut seen = vec![];
            oracle.read_to_end(&mut seen).await.unwrap();
            assert_eq!(seen, bytes);
        }
    });
}

#[cfg(test)]
#[test]
fn public_relay_handoff_retries_before_connect_and_never_replays_data() {
    use tokio::io::{AsyncReadExt, AsyncWriteExt, duplex};
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .build()
        .unwrap();
    rt.block_on(async {
        tokio::time::timeout(Duration::from_secs(8), async {
            let target = Target::new(Ports {
                http: 21009,
                socks: 21008,
                named: Some(21007),
            });
            let mut tasks = JoinSet::new();
            for id in 0..48_u8 {
                let slot = target.reserve();
                let stats = target.1.clone();
                tasks.spawn(async move {
                    let socks = id % 2 == 1;
                    let (mut app, peer) = duplex(31);
                    let (backend, mut core) = duplex(19);
                    let transfer = tokio::spawn(async move {
                        let mut calls = 0;
                        let mut socket = Some(backend);
                        let entry = if socks { Entry::Socks } else { Entry::Http };
                        serve_peer(slot, entry, peer, &stats, |port| {
                            assert_eq!(port, if socks { 21008 } else { 21009 });
                            calls += 1;
                            std::future::ready(if calls == 1 {
                                Err(io::ErrorKind::ConnectionReset.into())
                            } else {
                                Ok(socket.take().unwrap())
                            })
                        })
                        .await
                        .unwrap();
                        assert_eq!(calls, 2);
                    });
                    let writer = tokio::spawn(async move {
                        let request: &[u8] = if socks {
                            app.write_all(&[5, 1, 0]).await.unwrap();
                            let mut choice = [0; 2];
                            app.read_exact(&mut choice).await.unwrap();
                            assert_eq!(choice, [5, 0]);
                            b"\x05\x01\x00\x03\x0dRaIn.InVaLiD.\x01\xbb"
                        } else {
                            b"CONNECT RaIn.InVaLiD.:443 HTTP/1.1\r\nHost: RaIn.InVaLiD.:443\r\n\r\n"
                        };
                        for &b in request {
                            app.write_u8(b).await.unwrap();
                            tokio::task::yield_now().await;
                        }
                        app.write_all(&[id; 4096]).await.unwrap();
                        app.shutdown().await.unwrap();
                        let mut output = vec![];
                        app.read_to_end(&mut output).await.unwrap();
                        assert_eq!(output, vec![id + 1; 8193]);
                    });
                    let header: &[u8] = if socks {
                        let mut greeting = [0; 3];
                        core.read_exact(&mut greeting).await.unwrap();
                        assert_eq!(greeting, [5, 1, 0]);
                        core.write_all(&[5, 0]).await.unwrap();
                        b"\x05\x01\x00\x03\x0crain.invalid\x01\xbb"
                    } else {
                        b"CONNECT rain.invalid:443 HTTP/1.1\r\nHost: RaIn.InVaLiD.:443\r\n\r\n"
                    };
                    let mut actual = vec![];
                    core.read_to_end(&mut actual).await.unwrap();
                    assert_eq!(actual, [header, &[id; 4096]].concat());
                    core.write_all(&[id + 1; 8193]).await.unwrap();
                    core.shutdown().await.unwrap();
                    writer.await.unwrap();
                    transfer.await.unwrap();
                });
            }
            let old = target.replace(Ports {
                http: 21109,
                socks: 21108,
                named: None,
            });
            assert_eq!(old.strong_count(), 48);
            while let Some(r) = tasks.join_next().await {
                r.unwrap();
            }
            assert_eq!(old.strong_count(), 0);
            assert_eq!(target.1.sample().connected, 24);
            assert_eq!(target.1.sample().failed, 0);
            assert_eq!(target.reserve().http, 21109);
            println!("HTTP=24 SOCKS5=24 client_bytes=4096 reply_bytes=8193 old_remaining=0");
        })
        .await
        .unwrap();
    });
}
#[cfg(test)]
#[test]
fn failed_write_after_connect_cannot_start_a_second_tunnel() {
    use tokio::io::{AsyncWriteExt, duplex};
    let rt = tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .build()
        .unwrap();
    rt.block_on(async {
        let target = Target::new(Ports {
            http: 21009,
            socks: 21008,
            named: None,
        });
        let (mut app, peer) = duplex(256);
        app.write_all(b"POST http://rain.invalid/ HTTP/1.1\r\nContent-Length: 1\r\n\r\nx")
            .await
            .unwrap();
        app.shutdown().await.unwrap();
        let mut calls = 0;
        let r = serve_peer(target.reserve(), Entry::Http, peer, &target.1, |_| {
            calls += 1;
            let (broken, core) = duplex(128);
            drop(core);
            std::future::ready(Ok(broken))
        })
        .await;
        assert!(r.is_err());
        assert_eq!(calls, 1);
        assert_eq!(target.1.sample().connected, 1);
        assert_eq!(target.1.sample().failed, 0);
    });
}

#[cfg(test)]
impl BridgeTarget {
    pub(crate) fn record_local_success(&self) {
        self.target.1.connected.fetch_add(1, Ordering::Relaxed);
    }

    pub(crate) fn in_memory() -> (Self, impl Fn() + Send + Sync + 'static) {
        let target = Target::new(Ports {
            http: 25009,
            socks: 25008,
            named: None,
        });
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_time()
            .build()
            .unwrap();
        let handle = rt.handle().clone();
        let backend = target.clone();
        let refuse = move || {
            rt.block_on(async {
                let (app, peer) = tokio::io::duplex(64);
                let result = serve_peer(backend.reserve(), Entry::Http, peer, &backend.1, |port| {
                    assert_eq!(port, 25009);
                    std::future::ready(Err(io::ErrorKind::ConnectionRefused.into()))
                })
                .await;
                drop(app);
                assert_eq!(result.unwrap_err().kind(), io::ErrorKind::ConnectionRefused);
            })
        };
        (
            Self {
                runtime: handle,
                target,
            },
            refuse,
        )
    }
}
