//! Stable local HTTP and SOCKS ports. Like Rain's Go relayHub, assign the
//! upstream once, when accepting a stream, not once per read. One I/O thread
//! owns both listeners and every copy; stopping it closes all streams.
use crate::core::Core;
use std::{
    io,
    net::{Ipv4Addr, TcpListener},
    sync::{Arc, Mutex, Weak},
    thread::JoinHandle,
    time::Duration,
};
use tokio::{net::TcpStream, sync::oneshot};

struct Ports {
    http: u16,
    socks: u16,
}
impl From<&Core> for Ports {
    fn from(c: &Core) -> Self {
        Self {
            http: c.http,
            socks: c.socks,
        }
    }
}
type Target = Arc<Mutex<Arc<Ports>>>;

async fn serve(listener: tokio::net::TcpListener, target: Target, socks: bool) {
    loop {
        let Ok((mut peer, _)) = listener.accept().await else {
            tokio::time::sleep(Duration::from_millis(50)).await;
            continue;
        };
        // Reserve the old process before dispatch. In particular, a pending
        // connect and a half-closed response are still live sessions.
        let slot = target.lock().unwrap().clone();
        tokio::spawn(async move {
            let port = if socks { slot.socks } else { slot.http };
            let connect = TcpStream::connect((Ipv4Addr::LOCALHOST, port));
            if let Ok(Ok(mut upstream)) =
                tokio::time::timeout(Duration::from_secs(2), connect).await
            {
                let _ = upstream.set_nodelay(true);
                let _ = peer.set_nodelay(true);
                // SOCKS5 UDP ASSOCIATE returns the core's own loopback UDP
                // port. Its controlling TCP stream pins the same core.
                let _ = tokio::io::copy_bidirectional(&mut peer, &mut upstream).await;
            }
            drop(slot);
        });
    }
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

pub struct Relay {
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
        let (http, socks) = {
            let _enter = rt.enter();
            (
                tokio::net::TcpListener::from_std(http)?,
                tokio::net::TcpListener::from_std(socks)?,
            )
        };
        let target = Arc::new(Mutex::new(Arc::new(current.into())));
        let dest = target.clone();
        let (stop, quit) = oneshot::channel();
        let thread = std::thread::Builder::new()
            .name("rain-ingress".into())
            .spawn(move || {
                rt.block_on(async {
                    tokio::spawn(serve(http, dest.clone(), false));
                    tokio::spawn(serve(socks, dest, true));
                    let _ = quit.await;
                });
            })?;
        Ok(Self {
            target,
            stop: Some(stop),
            thread: Some(thread),
            retiring: Vec::new(),
            cleanup: Vec::new(),
            tail: [0; 2],
        })
    }
    pub fn activate(&mut self, old: Core, new: &Core) {
        let slot = {
            let mut dest = self.target.lock().unwrap();
            let slot = Arc::downgrade(&dest);
            *dest = Arc::new(new.into());
            slot
        };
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
