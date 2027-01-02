//! Opt-in integration checks with real local engines. No UI, proxy lease or TUN
//! for the loopback case. Distinct upstreams identify routing by the payload.
use crate::{core, engine::Engine, model::Profile, parser::parse_share_links};
use std::{
    io::{self, Read, Write},
    net::{SocketAddr, TcpListener, TcpStream, UdpSocket},
    sync::{
        Arc,
        atomic::{AtomicBool, AtomicUsize, Ordering},
    },
    thread,
    time::{Duration, Instant},
};

fn local() -> TcpListener {
    // A fixture that can bind but cannot accept is not a usable upstream.
    crate::ingress::test_listener()
}
fn port(l: &TcpListener) -> u16 {
    l.local_addr().unwrap().port()
}
fn ports() -> (u16, u16) {
    let (a, b) = (local(), local());
    (port(&a), port(&b))
}
fn stream(p: u16) -> io::Result<TcpStream> {
    let c = TcpStream::connect_timeout(&([127, 0, 0, 1], p).into(), Duration::from_secs(2))?;
    c.set_read_timeout(Some(Duration::from_secs(3)))?;
    c.set_write_timeout(Some(Duration::from_secs(3)))?;
    c.set_nodelay(true)?;
    Ok(c)
}
fn header(s: &mut TcpStream) -> io::Result<Vec<u8>> {
    let mut data = vec![];
    while !data.ends_with(b"\r\n\r\n") {
        if data.len() >= 8192 {
            return Err(io::ErrorKind::InvalidData.into());
        }
        let mut one = [0];
        s.read_exact(&mut one)?;
        data.push(one[0]);
    }
    Ok(data)
}
fn socks(mut c: TcpStream, cmd: u8) -> io::Result<(TcpStream, SocketAddr)> {
    c.write_all(&[5, 1, 0])?;
    let mut ack = [0; 2];
    c.read_exact(&mut ack)?;
    assert_eq!(ack, [5, 0]);
    // The fake SOCKS server answers this documentation address locally.
    // A loopback destination would test the LAN bypass instead of handoff.
    let mut req = [5, cmd, 0, 1, 192, 0, 2, 14, 0x21, 0x35];
    if cmd == 3 {
        req[4..].fill(0)
    }
    c.write_all(&req)?;
    let mut addr = [0; 10];
    c.read_exact(&mut addr)?;
    assert_eq!(addr[0..4], [5, 0, 0, 1]);
    Ok((
        c,
        ([127, 0, 0, 1], u16::from_be_bytes([addr[8], addr[9]])).into(),
    ))
}
fn connect(p: u16, socks5: bool) -> io::Result<TcpStream> {
    let mut s = stream(p)?;
    if socks5 {
        return socks(s, 1).map(|(s, _)| s);
    }
    s.write_all(b"CONNECT 192.0.2.14:8501 HTTP/1.1\r\nHost: 192.0.2.14:8501\r\n\r\n")?;
    let h = header(&mut s)?;
    if !h.starts_with(b"HTTP/1.1 200") && !h.starts_with(b"HTTP/1.0 200") {
        return Err(io::ErrorKind::ConnectionRefused.into());
    }
    Ok(s)
}
fn send(s: &mut TcpStream, seq: usize) -> io::Result<u8> {
    let mut packet = [0u8; 4096];
    for (i, v) in packet.iter_mut().enumerate() {
        *v = (i ^ seq) as u8;
    }
    s.write_all(&packet)?;
    let mut reply = [0u8; 4096];
    s.read_exact(&mut reply)?;
    let marker = reply[0] ^ packet[0];
    assert!(reply.iter().zip(packet).all(|(a, b)| *a ^ b == marker));
    Ok(marker)
}
struct Fixture {
    p: u16,
    stop: Arc<AtomicBool>,
    task: Option<thread::JoinHandle<()>>,
}
impl Drop for Fixture {
    fn drop(&mut self) {
        self.stop.store(true, Ordering::Release);
        if let Some(t) = self.task.take() {
            t.join().unwrap()
        }
    }
}
impl Fixture {
    fn new(marker: u8) -> Self {
        let listener = local();
        let p = port(&listener);
        listener.set_nonblocking(true).unwrap();
        let stop = Arc::new(AtomicBool::new(false));
        let quit = stop.clone();
        let task = thread::spawn(move || {
            let mut clients: Vec<thread::JoinHandle<()>> = vec![];
            while !quit.load(Ordering::Acquire) {
                let Ok((mut s, _)) = listener.accept() else {
                    thread::sleep(Duration::from_millis(1));
                    continue;
                };
                s.set_nonblocking(false).unwrap();
                s.set_nodelay(true).unwrap();
                s.set_read_timeout(Some(Duration::from_secs(45))).unwrap();
                s.set_write_timeout(Some(Duration::from_secs(3))).unwrap();
                clients.retain(|c| !c.is_finished());
                clients.push(thread::spawn(move || {
                    let _ = (|| -> io::Result<()> {
                        let mut hello = [0; 2];
                        s.read_exact(&mut hello)?;
                        if hello[0] != 5 {
                            return Ok(());
                        }
                        let mut methods = vec![0; hello[1] as usize];
                        s.read_exact(&mut methods)?;
                        s.write_all(&[5, 0])?;
                        let mut req = [0; 4];
                        s.read_exact(&mut req)?;
                        let len = match req[3] {
                            1 => 4,
                            4 => 16,
                            3 => {
                                let mut b = [0];
                                s.read_exact(&mut b)?;
                                b[0] as usize
                            }
                            _ => return Ok(()),
                        };
                        let mut target=vec![0;len+2];
                        s.read_exact(&mut target)?;
                        if req[1]==1 && target==[192,0,2,14,0x21,0x36] {
                            s.write_all(&[5,0,0,1,127,0,0,1,0,1])?;
                            let h=header(&mut s)?;
                            assert!(String::from_utf8_lossy(&h).contains("/replacement"));
                            let body="socks5://192.0.2.9:12345#new-server";
                            thread::sleep(Duration::from_millis(120));
                            write!(s,"HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: {}\r\n\r\n{}",body.len(),body)?;
                            return Ok(());
                        }
                        if req[1] == 3 {
                            let udp = UdpSocket::bind("127.0.0.1:0")?;
                            let [hi, lo] = udp.local_addr()?.port().to_be_bytes();
                            s.write_all(&[5, 0, 0, 1, 127, 0, 0, 1, hi, lo])?;
                            udp.set_read_timeout(Some(Duration::from_millis(250)))?;
                            s.set_nonblocking(true)?;
                            let mut buf = [0; 2048];
                            while !matches!(s.peek(&mut [0]), Ok(0)) {
                                if let Ok((n, peer)) = udp.recv_from(&mut buf)
                                    && n > 10
                                {
                                    buf[n - 1] ^= marker;
                                    udp.send_to(&buf[..n], peer)?;
                                } else if let Err(e) = s.peek(&mut [0])
                                    && e.kind() != io::ErrorKind::WouldBlock
                                {
                                    break;
                                }
                            }
                            return Ok(());
                        }
                        s.write_all(&[5, 0, 0, 1, 127, 0, 0, 1, 0, 1])?;
                        let mut chunk = [0u8; 8192];
                        loop {
                            let n = s.read(&mut chunk)?;
                            if n == 0 {
                                break;
                            }
                            for b in &mut chunk[..n] {
                                *b ^= marker;
                            }
                            s.write_all(&chunk[..n])?;
                        }
                        Ok(())
                    })();
                }));
            }
            for c in clients {
                let _ = c.join();
            }
        });
        Self {
            p,
            stop,
            task: Some(task),
        }
    }
}
fn datagram(p: u16) -> io::Result<u8> {
    let (_control, addr) = socks(stream(p)?, 3)?;
    let udp = UdpSocket::bind("127.0.0.1:0")?;
    udp.set_read_timeout(Some(Duration::from_secs(2)))?;
    udp.send_to(&[0, 0, 0, 1, 192, 0, 2, 14, 0x21, 0x35, 21, 22, 0], addr)?;
    let mut buf = [0u8; 2000];
    let (n, _) = udp.recv_from(&mut buf)?;
    assert!(n >= 13 && buf[n - 3..n - 1] == [21, 22]);
    Ok(buf[n - 1])
}
#[test]
#[ignore = "isolated HTTP, SOCKS and UDP cross-kernel handoff; needs both runtime binaries"]
fn live_handoff() {
    let a = Fixture::new(0x21);
    let b = Fixture::new(0x63);
    let (http, socks) = ports();
    let mut p = Profile {
        route: 1,
        system_proxy: false,
        tun: false,
        http,
        socks,
        ..Profile::default()
    };
    p.nodes = parse_share_links(
        &format!(
            "socks5://127.0.0.1:{}#first\nsocks5://127.0.0.1:{}#second",
            a.p, b.p
        ),
        None,
        "test",
    );
    p.normalize();
    assert_eq!(p.nodes.len(), 2);
    p.choose_engine("SOCKS5", Engine::Xray);
    let stop = AtomicBool::new(false);
    let start = Instant::now();
    let mut c = core::launch(&p, &p.nodes[0], &stop).unwrap();
    println!(
        "launch_ms={} engine={}",
        start.elapsed().as_millis(),
        c.name
    );
    assert_eq!(c.name, Engine::Xray.file());
    let mut persistent = connect(http, false).unwrap();
    assert_eq!(send(&mut persistent, 0).unwrap(), 0x21);
    assert_eq!(datagram(socks).unwrap(), 0x21);
    let packets = AtomicUsize::new(0);
    let short = AtomicUsize::new(0);
    let baselines = c.sampler()();
    c.record(&baselines);
    let mut total = 0;
    thread::scope(|scope| {
        struct Finish<'a>(&'a AtomicBool);
        impl Drop for Finish<'_> {
            fn drop(&mut self) {
                self.0.store(true, Ordering::Release)
            }
        }
        let _finish = Finish(&stop);
        scope.spawn(|| {
            while !stop.load(Ordering::Acquire) {
                let n = packets.fetch_add(1, Ordering::Relaxed);
                assert_eq!(send(&mut persistent, n).unwrap(), 0x21);
                thread::sleep(Duration::from_millis(3));
            }
        });
        for (port, sock) in [(socks, true), (http, false)] {
            scope.spawn({
                let short = &short;
                let stop = &stop;
                move || {
                    while !stop.load(Ordering::Acquire) {
                        let mut request = connect(port, sock).unwrap();
                        let n = short.fetch_add(1, Ordering::Relaxed);
                        assert!(matches!(send(&mut request, n).unwrap(), 0x21 | 0x63));
                        thread::sleep(Duration::from_millis(17));
                    }
                }
            });
        }
        let mut current = 0;
        for (i, engine) in [Engine::Xray, Engine::SingBox, Engine::SingBox, Engine::Xray]
            .into_iter()
            .cycle()
            .take(12)
            .enumerate()
        {
            let next = 1 - current;
            let mark = [0x21, 0x63];
            let clean = Instant::now();
            p.choose_engine("SOCKS5", engine);
            let candidate = core::prepare(&p, &p.nodes[next], &stop).unwrap();
            assert_eq!(candidate.name, engine.file());
            assert_eq!(
                send(&mut connect(candidate.http, false).unwrap(), i).unwrap(),
                mark[next]
            );
            assert_eq!(
                send(&mut connect(http, false).unwrap(), i).unwrap(),
                mark[current]
            );
            let t = Instant::now();
            c.activate(candidate).unwrap();
            let commit = t.elapsed();
            assert!(
                c.relay
                    .as_ref()
                    .unwrap()
                    .old_connections(Engine::Xray.file())
                    >= 1
            );
            assert_eq!((c.http, c.socks), (http, socks));
            assert_eq!(
                send(&mut connect(socks, true).unwrap(), i).unwrap(),
                mark[next]
            );
            assert_eq!(
                send(&mut connect(http, false).unwrap(), i).unwrap(),
                mark[next]
            );
            let udp = datagram(socks).unwrap();
            assert_eq!(udp, mark[next]);
            let sample = c.sampler()();
            total += c.record(&sample).unwrap().into_iter().sum::<u64>();
            println!(
                "round={i} engine={} candidate+io_ms={} commit_us={} retained={}",
                engine.file(),
                clean.elapsed().as_millis(),
                commit.as_micros(),
                c.relay.as_ref().unwrap().retiring.len()
            );
            assert!(c.relay.as_ref().unwrap().retiring.len() <= 4);
            current = next;
        }
    });
    drop(persistent);
    let until = Instant::now() + Duration::from_secs(4);
    while !c.relay.as_ref().unwrap().retiring.is_empty() && Instant::now() < until {
        thread::sleep(Duration::from_millis(60));
        let sample = c.sampler()();
        total += c.record(&sample).unwrap().into_iter().sum::<u64>();
    }
    assert!(c.relay.as_ref().unwrap().retiring.is_empty());
    let packets = packets.into_inner();
    let short = short.into_inner();
    total = total.saturating_add(c.unrecorded_bytes());
    println!("old_frames={packets} new_connections={short} meter_bytes={total}");
    // Four explicit exchanges per round in addition to the two running
    // workloads. The initial exchange was settled before measurement.
    let expected = 2 * 4096 * (packets + short + 4 * 12) as u64;
    println!("verified_bidirectional_payload={expected}");
    assert!(packets > 30 && short > 10 && total >= expected && total < expected + 512 * 1024);
    let closing = Instant::now();
    drop(c);
    for p in [http, socks] {
        TcpListener::bind((std::net::Ipv4Addr::LOCALHOST, p)).unwrap();
    }
    println!(
        "shutdown_and_port_test_ms={}",
        closing.elapsed().as_millis()
    );
    for p in [http, socks] {
        assert!(stream(p).is_err());
    }
}

#[test]
#[ignore = "both real local engines, controlled loopback upstream only"]
fn subscription_replacement_keeps_established_stream() {
    use crate::{app::RainApp, model::Subscription};
    let source = Fixture::new(0x21);
    let ctx = egui::Context::default();
    for e in Engine::ALL {
        let (http, socks) = ports();
        let path = std::env::temp_dir().join(format!(
            "rain-live-refresh-{}-{}.json",
            std::process::id(),
            http
        ));
        assert!(!path.exists());
        let mut app = RainApp::load(path.clone());
        let p = &mut app.p;
        p.http = http;
        p.socks = socks;
        p.route = 1;
        p.subs.push(Subscription {
            id: "first".into(),
            name: "fixture".into(),
            url: "http://192.0.2.14:8502/replacement".into(),
            enabled: true,
            updated: 0,
            attempted: 0,
            partial: false,
            usage: Default::default(),
        });
        p.nodes = parse_share_links(
            &format!("socks5://127.0.0.1:{}#original", source.p),
            Some("first".into()),
            "fixture",
        );
        p.nodes[0].real_ms = 111;
        p.normalize();
        p.choose_engine("SOCKS5", e);
        let c = core::launch(p, p.current().unwrap(), &AtomicBool::new(false)).unwrap();
        assert_eq!(c.name, e.file());
        let pid = c.child.id();
        app.core = Some(c);
        let mut stream = connect(http, false).unwrap();
        assert_eq!(send(&mut stream, 0).unwrap(), 0x21);
        app.enqueue_refresh("first", &ctx);
        let started = Instant::now();
        let mut n = 0;
        while app.refreshing("first") {
            assert!(started.elapsed() < Duration::from_secs(7));
            app.poll(&ctx);
            n += 1;
            assert_eq!(send(&mut stream, n).unwrap(), 0x21);
            thread::sleep(Duration::from_millis(5));
        }
        app.poll(&ctx);
        assert_eq!(app.p.records[0].status, "已更新");
        assert_eq!(app.core.as_ref().unwrap().child.id(), pid);
        assert_eq!(app.p.current().unwrap().name, "original");
        assert_eq!(app.p.nodes.len(), 1);
        assert_eq!(app.p.nodes[0].name, "new-server");
        assert_eq!(app.p.nodes[0].real_ms, 0);
        app.flush();
        let raw: Profile = serde_json::from_slice(&std::fs::read(&path).unwrap()).unwrap();
        assert_eq!(raw.current().unwrap().name, "new-server");
        let reopened = Profile::read(&path).unwrap();
        assert_eq!(reopened.current().unwrap().name, "new-server");
        assert!(!std::fs::read_to_string(&path).unwrap().contains("original"));
        assert_eq!(send(&mut stream, n + 1).unwrap(), 0x21);
        drop(stream);
        app.disconnect();
        assert_eq!(app.p.current().unwrap().name, "new-server");
        assert!(TcpListener::bind(("127.0.0.1", http)).is_ok());
        std::fs::remove_file(path).unwrap();
        println!(
            "{}: {} frames, updated, same PID, reopened fresh, released",
            e.label(),
            n + 2
        );
    }
}
