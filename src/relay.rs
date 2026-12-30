//! Stable local HTTP and SOCKS ports. Like Rain's Go relayHub, assign the
//! upstream once, when accepting a stream, not once per read. One I/O thread
//! owns the public listeners, the current bridge's listeners and all copies.
use crate::core::Core;
use std::{
    io,
    net::{Ipv4Addr, TcpListener},
    sync::{Arc, Mutex, Weak},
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
#[derive(Clone)]
struct Target(Arc<Mutex<Arc<Ports>>>);

impl Target {
    fn new(ports: Ports) -> Self {
        Self(Arc::new(Mutex::new(Arc::new(ports))))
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
            Ok(result) => return result,
            Err(_) => continue,
        }
    }
    Err(io::ErrorKind::TimedOut.into())
}

async fn serve(listener: tokio::net::TcpListener, target: Target, entry: Entry) {
    // Transfers belong to this listener. Reap them on completion, even when
    // there are no further accepts. Dropping the listener cancels its copies.
    let mut streams = JoinSet::new();
    loop {
        let incoming = std::future::poll_fn(|cx| {
            while let std::task::Poll::Ready(Some(_)) = streams.poll_join_next(cx) {}
            listener.poll_accept(cx)
        })
        .await;
        let Ok((peer, _)) = incoming else {
            tokio::time::sleep(Duration::from_millis(50)).await;
            continue;
        };
        // Reserve the old process before dispatch. In particular, a pending
        // connect and a half-closed response are still live sessions.
        let slot = target.reserve();
        streams.spawn(async move {
            let port = match entry {
                Entry::Http => slot.http,
                Entry::Socks => slot.socks,
                Entry::Named => slot.named.unwrap_or(slot.socks),
            };
            let dest = (Ipv4Addr::LOCALHOST, port);
            if let Ok(upstream) = connect_local(|| TcpStream::connect(dest)).await {
                let _ = upstream.set_nodelay(true);
                let _ = peer.set_nodelay(true);
                // SOCKS5 UDP ASSOCIATE returns the core's own loopback UDP
                // port. Its controlling TCP stream pins the same core.
                let (mut peer, mut upstream) = (peer, upstream);
                if !matches!(entry, Entry::Named) {
                    let initial = crate::authority::forward(
                        &mut peer,
                        &mut upstream,
                        matches!(entry, Entry::Socks),
                    );
                    if !matches!(
                        tokio::time::timeout(Duration::from_secs(30), initial).await,
                        Ok(Ok(()))
                    ) {
                        return;
                    }
                }
                let _ = slot.forward(peer, upstream).await;
            }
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
    pub(crate) fn bind(&self) -> io::Result<BridgePorts> {
        let _enter = self.runtime.enter();
        let mut listeners = JoinSet::new();
        let mut listen = |entry| -> io::Result<u16> {
            let socket = TcpListener::bind((Ipv4Addr::LOCALHOST, 0))?;
            let port = socket.local_addr()?.port();
            socket.set_nonblocking(true)?;
            let socket = tokio::net::TcpListener::from_std(socket)?;
            listeners.spawn(serve(socket, self.target.clone(), entry));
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
    pub fn start(http: TcpListener, socks: TcpListener, current: &Core) -> io::Result<Self> {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_all()
            .build()?;
        http.set_nonblocking(true)?;
        socks.set_nonblocking(true)?;
        let runtime = rt.handle().clone();
        let (http, socks) = {
            let _enter = rt.enter();
            (
                tokio::net::TcpListener::from_std(http)?,
                tokio::net::TcpListener::from_std(socks)?,
            )
        };
        let target = Target::new(current.into());
        let dest = target.clone();
        let (stop, quit) = oneshot::channel();
        let thread = std::thread::Builder::new()
            .name("rain-ingress".into())
            .spawn(move || {
                rt.block_on(async {
                    tokio::spawn(serve(http, dest.clone(), Entry::Http));
                    tokio::spawn(serve(socks, dest, Entry::Socks));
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
    use tokio::{
        io::{AsyncReadExt, AsyncWriteExt},
        net::TcpListener as Listener,
        time::timeout,
    };

    async fn listener() -> Listener {
        Listener::bind((Ipv4Addr::LOCALHOST, 0)).await.unwrap()
    }
    async fn pair(front: u16, destination: &Listener) -> (TcpStream, TcpStream) {
        let client = TcpStream::connect((Ipv4Addr::LOCALHOST, front))
            .await
            .unwrap();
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
                    TcpStream::connect(addr).await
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
            let serve_public = tokio::spawn(serve(public, target.clone(), Entry::Http));
            let first = bridge.bind().unwrap();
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
            let second = bridge.bind().unwrap();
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
                let tunnel = owner.bind().unwrap();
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
