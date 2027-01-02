//! Check Rain's own loopback listeners before publishing a port.
//! On Windows a successful bind can still leave every dial in SYN_SENT.
use crate::model::LocalPorts;
use std::{
    io::{self, Read},
    net::{Ipv4Addr, Shutdown, SocketAddr, TcpListener, TcpStream},
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};

pub(crate) struct Checked {
    pub socket: TcpListener,
    pub port: u16,
    // Keep the test connections identifiable until the relay accepts them.
    // A client may have connected before us, so never discard the first peer.
    pub probes: Vec<TcpStream>,
}

// Windows can allocate adjacent ports from the same unusable range.
// After an OS allocation fails a handshake, spread the remaining attempts
// over the dynamic/private range. Always reserve before attempting a dial.
fn spare_port() -> u16 {
    use std::hash::BuildHasher;
    let rng = std::collections::hash_map::RandomState::new();
    49152 + (rng.hash_one(std::time::Instant::now()) % 16384) as u16
}

// A block of adjacent Windows source ports can time out together, even
// against a healthy listener. Only bind a new *outgoing* socket on loopback.
// Never reuse a busy port or let the source connect to itself.
pub(crate) fn spare_source(destination: u16) -> io::Result<socket2::Socket> {
    use socket2::{Domain, Protocol, Socket, Type};
    let socket = Socket::new(Domain::IPV4, Type::STREAM, Some(Protocol::TCP))?;
    for _ in 0..12 {
        let port = spare_port();
        if port != destination
            && socket
                .bind(&SocketAddr::from((Ipv4Addr::LOCALHOST, port)).into())
                .is_ok()
        {
            return Ok(socket);
        }
    }
    Err(io::ErrorKind::AddrNotAvailable.into())
}

fn transient(e: &io::Error) -> bool {
    matches!(
        e.kind(),
        io::ErrorKind::TimedOut
            | io::ErrorKind::WouldBlock
            | io::ErrorKind::ConnectionReset
            | io::ErrorKind::ConnectionAborted
            | io::ErrorKind::Interrupted
    )
}

// Keep the original time budget. The bool tells the watchdog whether an
// ordinary client using Windows source selection could actually get in.
pub(crate) fn dial(port: u16, timeout: Duration) -> io::Result<(TcpStream, bool)> {
    let addr = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
    dial_with(addr, timeout, TcpStream::connect_timeout)
}

fn dial_with(
    addr: SocketAddr,
    timeout: Duration,
    first: impl FnOnce(&SocketAddr, Duration) -> io::Result<TcpStream>,
) -> io::Result<(TcpStream, bool)> {
    let start = Instant::now();
    let initial = (timeout / 2).max(Duration::from_millis(1)).min(timeout);
    let error = match first(&addr, initial) {
        Ok(s) => return Ok((s, false)),
        Err(e) if transient(&e) => e,
        Err(e) => return Err(e),
    };
    for remaining_attempts in [3, 2, 1] {
        let Ok(socket) = spare_source(addr.port()) else {
            return Err(error);
        };
        let remaining = timeout.saturating_sub(start.elapsed()) / remaining_attempts;
        if remaining.is_zero() {
            break;
        }
        match socket.connect_timeout(&addr.into(), remaining) {
            Ok(()) => return Ok((socket.into(), true)),
            Err(e) if transient(&e) => continue,
            Err(e) => return Err(e),
        }
    }
    Err(error)
}

// Kernel sockets must ultimately be bound by the child process. Check its
// temporary reservations too, keeping a paired UDP reservation for SOCKS.
pub(crate) fn internal<T>(
    port: u16,
    limit: crate::kernel_process::LaunchLimit<'_>,
    reserve: impl Fn(u16) -> Result<(TcpListener, T), String>,
) -> Result<(TcpListener, T), String> {
    if port != 0 {
        return reserve(port);
    }
    let mut attempts = 0;
    for i in 0..12 {
        if limit.stopped() {
            return Err("已取消".into());
        }
        let Ok(pair) = reserve(if i == 0 { 0 } else { spare_port() }) else {
            continue;
        };
        let addr = pair.0.local_addr().map_err(|_| "无法读取内核端口")?;
        let usable = (0..2).all(|_| {
            let timeout = limit.remaining(Duration::from_millis(160));
            !limit.stopped() && !timeout.is_zero() && dial(addr.port(), timeout).is_ok()
        });
        if usable {
            return Ok(pair);
        }
        attempts += 1;
        if attempts == 5 {
            break;
        }
    }
    Err("内核本机端口无响应，未启动网络接管".into())
}

// Only the two public TCP sockets are configured by the user. SOCKS UDP
// is negotiated on a separate, dynamically allocated kernel socket.
pub(crate) fn check_settings(ports: LocalPorts, live: Option<LocalPorts>) -> Result<(), String> {
    check_pair(ports, live, &AtomicBool::new(false), None)
}

// Only propose a pair. Listeners are released after the check, so saving
// and connecting must each validate the pair again.
pub(crate) fn random_ports(exclude: &[u16], stop: &AtomicBool) -> Result<LocalPorts, String> {
    let until = Instant::now() + Duration::from_millis(2400);
    for _ in 0..32 {
        if stop.load(Ordering::Acquire) || Instant::now() >= until {
            break;
        }
        let ports = LocalPorts {
            socks: spare_port(),
            http: spare_port(),
        };
        if ports.socks == ports.http
            || exclude.contains(&ports.socks)
            || exclude.contains(&ports.http)
        {
            continue;
        }
        if check_pair(ports, None, stop, Some(until)).is_ok() {
            return Ok(ports);
        }
    }
    Err("未找到可用端口，请重试".into())
}

fn check_pair(
    ports: LocalPorts,
    live: Option<LocalPorts>,
    stop: &AtomicBool,
    until: Option<Instant>,
) -> Result<(), String> {
    let mut reserved = Vec::with_capacity(2);
    for (name, port) in [("SOCKS5", ports.socks), ("HTTP", ports.http)] {
        if live.is_some_and(|p| port == p.http || port == p.socks) {
            continue;
        }
        // Reserve both before dialing either. Never test another program's
        // listener, or let the first dial claim the other port as its source.
        let addr = SocketAddr::from((Ipv4Addr::LOCALHOST, port));
        let socket = TcpListener::bind(addr).map_err(|e| match e.kind() {
            io::ErrorKind::AddrInUse => format!("{name} 端口 {port} 已被占用"),
            _ => format!("{name} 端口 {port} 无法监听"),
        })?;
        socket
            .set_nonblocking(true)
            .map_err(|_| format!("{name} {port} 无法检查"))?;
        reserved.push((name, addr, socket));
    }
    for (name, addr, socket) in &reserved {
        // A random candidate is cheap to replace. Give an explicit user
        // choice extra attempts in case a source port is temporarily bad.
        let misses = if until.is_some() { 1 } else { 3 };
        let checked = stable(addr, misses, name, stop, &mut |addr, mut timeout| {
            if let Some(end) = until {
                timeout = timeout.min(end.saturating_duration_since(Instant::now()));
                if timeout.is_zero() {
                    return Err(io::ErrorKind::TimedOut.into());
                }
            }
            check_round_trip(socket, addr.port(), timeout)
        })?;
        if checked.is_none() {
            return Err(format!("{name} {} 本机连接超时", addr.port()));
        }
    }
    Ok(())
}

// Only use this on short-lived reservations. The live relay must preserve
// unrelated accepts, even if an application connected before its self-test.
fn check_round_trip(listener: &TcpListener, port: u16, timeout: Duration) -> io::Result<TcpStream> {
    let until = Instant::now() + timeout;
    let remaining = || {
        until
            .checked_duration_since(Instant::now())
            .filter(|t| !t.is_zero())
            .ok_or_else(|| io::Error::from(io::ErrorKind::TimedOut))
    };
    let (mut client, _) = dial(port, timeout)?;
    let source = client.local_addr()?;
    let mut peer = loop {
        let left = remaining()?;
        match listener.accept() {
            Ok((peer, from)) if from == source => break peer,
            Ok(_) => continue,
            Err(e) if e.kind() == io::ErrorKind::WouldBlock => {
                std::thread::sleep(left.min(Duration::from_millis(2)));
            }
            Err(e) => return Err(e),
        }
    };
    peer.set_nonblocking(false)?;
    // Neither end needs HTTP or SOCKS data. Actively close the client end
    // first so that it, rather than the chosen listener, holds TIME_WAIT.
    client.shutdown(Shutdown::Write)?;
    peer.set_read_timeout(Some(remaining()?))?;
    if peer.read(&mut [0])? != 0 {
        return Err(io::ErrorKind::InvalidData.into());
    }
    peer.shutdown(Shutdown::Write)?;
    client.set_read_timeout(Some(remaining()?))?;
    if client.read(&mut [0])? != 0 {
        return Err(io::ErrorKind::InvalidData.into());
    }
    Ok(client)
}

pub(crate) fn bind(http: u16, socks: u16, stop: &AtomicBool) -> Result<(Checked, Checked), String> {
    let reserve = |port| {
        TcpListener::bind((Ipv4Addr::LOCALHOST, port))
            .map_err(|_| format!("无法监听本机端口 {port}，请检查端口占用或更换端口"))
    };
    // Reserve both requested addresses first. Never contact a different
    // program on a busy port or silently move a user's occupied listener.
    let (http, socks) = (reserve(http)?, reserve(socks)?);
    let check = |socket, name| {
        verify(socket, name, stop, |addr, timeout| {
            dial(addr.port(), timeout).map(|(s, _)| s)
        })
    };
    Ok((check(http, "HTTP")?, check(socks, "SOCKS5")?))
}

fn stable(
    addr: &SocketAddr,
    max_misses: usize,
    name: &str,
    stop: &AtomicBool,
    dial: &mut impl FnMut(&SocketAddr, Duration) -> io::Result<TcpStream>,
) -> Result<Option<Vec<TcpStream>>, String> {
    // Some blocked ports occasionally complete a single handshake. Require
    // three consecutive successes, preserving every self-test peer across
    // intervening timeouts so the relay never forwards a self-test.
    let mut probes = Vec::with_capacity(3);
    let (mut streak, mut missed) = (0, 0);
    while missed < max_misses {
        if stop.load(Ordering::Acquire) {
            return Err("已取消".into());
        }
        match dial(addr, Duration::from_millis(180)) {
            Ok(peer) => {
                probes.push(peer);
                streak += 1;
                if streak == 3 {
                    return Ok(Some(probes));
                }
            }
            Err(e) if transient(&e) => {
                missed += 1;
                streak = 0;
            }
            Err(_) => return Err(format!("无法连接本机 {name} 端口 {}", addr.port())),
        }
    }
    Ok(None)
}

fn verify(
    original: TcpListener,
    name: &str,
    stop: &AtomicBool,
    mut dial: impl FnMut(&SocketAddr, Duration) -> io::Result<TcpStream>,
) -> Result<Checked, String> {
    let requested = original.local_addr().map_err(|_| "无法读取本机端口")?;
    if let Some(probes) = stable(&requested, 3, name, stop, &mut dial)? {
        return Ok(Checked {
            socket: original,
            port: requested.port(),
            probes,
        });
    }
    // Keep the original reserved while Windows picks a different port.
    // Publish the same verified socket, without a close/rebind race.
    let mut attempts = 0;
    for i in 0..12 {
        let port = if i == 0 { 0 } else { spare_port() };
        let Ok(socket) = TcpListener::bind((Ipv4Addr::LOCALHOST, port)) else {
            continue;
        };
        let addr = socket.local_addr().map_err(|_| "无法读取临时端口")?;
        if addr.port() >= 1024
            && let Some(probes) = stable(&addr, 1, name, stop, &mut dial)?
        {
            return Ok(Checked {
                socket,
                port: addr.port(),
                probes,
            });
        }
        attempts += 1;
        if attempts == 3 {
            break;
        }
    }
    Err(format!(
        "本机 {name} 端口 {} 和临时端口均无响应，请检查本机网络",
        requested.port()
    ))
}

// Bridge listeners have no clients yet. Drain each self-test completely
// before passing the very same socket to the relay. Never wait indefinitely
// on a disabled range, or continue preparing a cancelled takeover.
pub(crate) fn private_listener(stop: &AtomicBool) -> io::Result<TcpListener> {
    let until = Instant::now() + Duration::from_millis(900);
    for _ in 0..12 {
        if stop.load(Ordering::Acquire) {
            return Err(io::ErrorKind::Interrupted.into());
        }
        if Instant::now() >= until {
            break;
        }
        let Ok(listener) = TcpListener::bind((Ipv4Addr::LOCALHOST, spare_port())) else {
            continue;
        };
        let port = listener.local_addr()?.port();
        listener.set_nonblocking(true)?;
        if (0..3).all(|_| {
            let remaining = until.saturating_duration_since(Instant::now());
            !remaining.is_zero()
                && !stop.load(Ordering::Acquire)
                && check_round_trip(&listener, port, remaining.min(Duration::from_millis(180)))
                    .is_ok()
        }) && !stop.load(Ordering::Acquire)
        {
            return Ok(listener);
        }
    }
    Err(io::ErrorKind::AddrNotAvailable.into())
}

#[cfg(test)]
pub(crate) fn test_listener() -> TcpListener {
    private_listener(&AtomicBool::new(false)).expect("no usable local listener for test")
}

#[cfg(test)]
mod tests {
    use super::*;
    fn listener() -> TcpListener {
        TcpListener::bind((Ipv4Addr::LOCALHOST, 0)).unwrap()
    }

    #[test]
    fn private_listeners_are_cancellable_clean_and_reusable() {
        let stop = AtomicBool::new(true);
        assert_eq!(
            private_listener(&stop).unwrap_err().kind(),
            io::ErrorKind::Interrupted
        );
        stop.store(false, Ordering::Release);
        let listener = private_listener(&stop).unwrap();
        let addr = listener.local_addr().unwrap();
        assert!(addr.ip().is_loopback() && addr.port() >= 49152);
        assert_eq!(
            listener.accept().unwrap_err().kind(),
            io::ErrorKind::WouldBlock
        );
        drop(listener);
        assert!(TcpListener::bind(addr).is_ok());
    }

    #[test]
    fn settings_never_dial_busy_sockets_or_rebind_rains_own_pair() {
        let (first, second) = (listener(), listener());
        let a = first.local_addr().unwrap().port();
        let b = second.local_addr().unwrap().port();
        let active = LocalPorts { socks: a, http: b };
        let swapped = LocalPorts { socks: b, http: a };
        assert!(check_settings(active, None).unwrap_err().contains("SOCKS5"));
        assert!(check_settings(active, Some(active)).is_ok());
        assert!(check_settings(swapped, Some(active)).is_ok());
        for s in [first, second] {
            s.set_nonblocking(true).unwrap();
            assert_eq!(s.accept().unwrap_err().kind(), io::ErrorKind::WouldBlock);
        }
    }

    #[test]
    fn retry_uses_an_independent_source_and_never_changes_the_destination() {
        let socket = test_listener();
        let addr = socket.local_addr().unwrap();
        let budget = Duration::from_millis(300);
        let (stream, spare) = dial_with(addr, budget, |dst, initial| {
            assert_eq!(addr, *dst);
            assert!(initial < budget);
            Err(io::ErrorKind::TimedOut.into())
        })
        .unwrap();
        assert!(spare);
        let src = stream.local_addr().unwrap();
        assert!(src.ip().is_loopback() && src.port() >= 49152 && src != addr);
        assert_eq!(stream.peer_addr().unwrap(), addr);
        assert_eq!(socket.accept().unwrap().1, src);
        for kind in [
            io::ErrorKind::ConnectionRefused,
            io::ErrorKind::PermissionDenied,
        ] {
            assert_eq!(
                dial_with(addr, budget, |_, _| Err(kind.into()))
                    .unwrap_err()
                    .kind(),
                kind
            );
        }
        assert_eq!(
            socket.accept().unwrap_err().kind(),
            io::ErrorKind::WouldBlock
        );
    }

    #[test]
    fn a_client_handshake_alone_cannot_validate_a_different_listener() {
        let a = test_listener();
        let b = test_listener();
        let port = b.local_addr().unwrap().port();
        let before = Instant::now();
        let err = check_round_trip(&a, port, Duration::from_millis(110)).unwrap_err();
        assert_eq!(err.kind(), io::ErrorKind::TimedOut);
        assert!(before.elapsed() < Duration::from_millis(700));
        drop(b);
        assert!(TcpListener::bind((Ipv4Addr::LOCALHOST, port)).is_ok());
    }

    #[test]
    fn kernel_slots_retain_udp_and_respect_cancelled_budget() {
        use crate::kernel_process::LaunchLimit;
        let (tcp, udp) = internal(0, LaunchLimit::default(), crate::core::socks_slot).unwrap();
        let addr = tcp.local_addr().unwrap();
        assert_eq!(udp.local_addr().unwrap(), addr);
        assert!(std::net::UdpSocket::bind(addr).is_err());
        drop((tcp, udp));
        let rebound = crate::core::socks_slot(addr.port()).unwrap();
        assert_eq!(rebound.0.local_addr().unwrap(), addr);
        let expired = LaunchLimit {
            stop: None,
            until: Some(std::time::Instant::now()),
        };
        assert!(internal::<()>(0, expired, |_| panic!("expired")).is_err());
    }

    #[test]
    fn transient_timeout_keeps_port_and_persistent_timeout_uses_verified_socket() {
        for timeouts in [0, 1, 2, 3] {
            let socket = test_listener();
            let old = socket.local_addr().unwrap();
            let mut tries = 0;
            let checked = verify(socket, "HTTP", &AtomicBool::new(false), |addr, timeout| {
                tries += 1;
                assert!(addr.ip().is_loopback());
                if tries <= timeouts {
                    assert_eq!(*addr, old);
                    return Err(io::ErrorKind::TimedOut.into());
                }
                dial(addr.port(), timeout).map(|(socket, _)| socket)
            })
            .unwrap();
            assert_eq!(checked.port == old.port(), timeouts < 3);
            assert_eq!(checked.socket.local_addr().unwrap().port(), checked.port);
            assert_eq!(checked.probes.len(), 3);
            checked.socket.set_nonblocking(true).unwrap();
            for peer in checked.probes {
                assert_eq!(
                    checked.socket.accept().unwrap().1,
                    peer.local_addr().unwrap()
                );
            }
        }
    }

    #[test]
    fn occasional_success_does_not_qualify_an_unstable_port() {
        let socket = test_listener();
        let old = socket.local_addr().unwrap();
        let mut attempts = 0;
        let checked = verify(
            socket,
            "SOCKS5",
            &AtomicBool::new(false),
            |addr, timeout| {
                if *addr == old {
                    attempts += 1;
                    if attempts % 2 == 0 {
                        return Err(io::ErrorKind::TimedOut.into());
                    }
                }
                dial(addr.port(), timeout).map(|(socket, _)| socket)
            },
        )
        .unwrap();
        assert_eq!(attempts, 6);
        assert_ne!(checked.port, old.port());
        assert_eq!(checked.probes.len(), 3);
    }

    #[test]
    fn busy_port_cancel_and_total_outage_do_not_publish_any_socket() {
        let busy = listener();
        let port = busy.local_addr().unwrap().port();
        let stop = AtomicBool::new(false);
        assert!(bind(port, 0, &stop).is_err());
        for cancel in [false, true] {
            let original = listener();
            let addr = original.local_addr().unwrap();
            let mut calls = 0;
            let result = verify(original, "SOCKS5", &stop, |_, _| {
                calls += 1;
                stop.store(cancel, Ordering::Release);
                Err(io::ErrorKind::TimedOut.into())
            });
            assert_eq!(calls, if cancel { 1 } else { 6 });
            assert!(
                result
                    .err()
                    .unwrap()
                    .contains(if cancel { "取消" } else { "SOCKS5" })
            );
            assert!(TcpListener::bind(addr).is_ok());
        }
    }
}
