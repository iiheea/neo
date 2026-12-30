//! Canonicalize the destination of a local proxy request before the two
//! engines apply their domain tables. Never rewrite TLS, HTTP payloads,
//! credentials, IP literals or the user's actual Host header.
use std::io;
use tokio::io::{AsyncRead, AsyncReadExt, AsyncWrite, AsyncWriteExt};

fn canonical(bytes: &mut [u8]) -> usize {
    // A single DNS root dot is optional. Do not repair malformed addresses.
    let name = bytes.strip_suffix(b".").unwrap_or(bytes);
    if name.is_empty()
        || name.len() > 253
        || name.ends_with(b".")
        || !name
            .iter()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'-' | b'_'))
        || name
            .split(|b| *b == b'.')
            .any(|v| v.is_empty() || v.len() > 63)
    {
        return bytes.len();
    }
    let len = name.len();
    bytes[..len].make_ascii_lowercase();
    len
}

fn http_target(line: &mut [u8]) -> Option<usize> {
    let left = line.iter().position(|&b| b == b' ')?;
    let start = left + 1;
    let end = start + line.get(start..)?.iter().position(|&b| b == b' ')?;
    let target = line.get(start..end)?;
    let offset = if line[..left].eq_ignore_ascii_case(b"CONNECT") {
        0
    } else if target
        .get(..7)
        .is_some_and(|s| s.eq_ignore_ascii_case(b"http://"))
    {
        7
    } else if target
        .get(..8)
        .is_some_and(|s| s.eq_ignore_ascii_case(b"https://"))
    {
        8
    } else {
        return None;
    };
    let host = &target[offset..];
    let size = host
        .iter()
        .position(|c| matches!(c, b'/' | b'?' | b'#'))
        .unwrap_or(host.len());
    let authority = &host[..size];
    if authority.contains(&b'@') || authority.starts_with(b"[") {
        return None;
    }
    let n = authority.iter().position(|&c| c == b':').unwrap_or(size);
    let pos = start + offset;
    let keep = canonical(&mut line[pos..pos + n]);
    (keep < n).then_some(pos + keep)
}

pub(crate) async fn forward<S: AsyncRead + AsyncWrite + Unpin>(
    peer: &mut S,
    upstream: &mut S,
    socks: bool,
) -> io::Result<()> {
    if socks {
        // Pass the greeting immediately. Only a successful NO AUTH negotiation
        // permits looking at the subsequent SOCKS5 destination.
        let mut head = [0; 2];
        peer.read_exact(&mut head).await?;
        if head[0] != 5 || head[1] == 0 {
            return upstream.write_all(&head).await;
        }
        let mut buf = [0; 257];
        let len = 2 + usize::from(head[1]);
        buf[..2].copy_from_slice(&head);
        peer.read_exact(&mut buf[2..len]).await?;
        upstream.write_all(&buf[..len]).await?;
        upstream.read_exact(&mut head).await?;
        peer.write_all(&head).await?;
        if head != [5, 0] {
            return Ok(());
        }
        peer.read_exact(&mut buf[..5]).await?;
        if buf[..4] != [5, 1, 0, 3] || buf[4] == 0 {
            return upstream.write_all(&buf[..5]).await;
        }
        let n = usize::from(buf[4]);
        let mut request = [0; 262];
        request[..5].copy_from_slice(&buf[..5]);
        peer.read_exact(&mut request[5..n + 7]).await?;
        let keep = canonical(&mut request[5..5 + n]);
        request[4] = keep as u8;
        request.copy_within(5 + n..7 + n, 5 + keep);
        return upstream.write_all(&request[..7 + keep]).await;
    }
    // Only buffer a bounded prefix of the first request. Unrecognized or
    // oversized targets are passed through for the core to handle normally.
    let mut bytes = [0; 1024];
    let mut end = 0;
    while end < bytes.len() {
        let read = peer.read(&mut bytes[end..]).await?;
        end += read;
        if read == 0
            || bytes[..end].iter().filter(|&&v| v == b' ').take(2).count() == 2
            || bytes[..end].contains(&b'\n')
        {
            break;
        }
    }
    let line = bytes[..end].iter().position(|v| *v == b'\n').unwrap_or(end);
    if let Some(dot) = http_target(&mut bytes[..line]) {
        bytes.copy_within(dot + 1..end, dot);
        end -= 1;
    }
    upstream.write_all(&bytes[..end]).await
}

#[cfg(test)]
mod tests {
    use super::*;
    use tokio::io::duplex;
    #[test]
    fn http_authority_only() {
        for (input, expected) in [
            (
                "CONNECT WWW.Baidu.Com.:443 HTTP/1.1",
                "CONNECT www.baidu.com:443 HTTP/1.1",
            ),
            (
                "GET http://WWW.BAIDU.COM./A?Value=UP. HTTP/1.1",
                "GET http://www.baidu.com/A?Value=UP. HTTP/1.1",
            ),
            ("CONNECT [::1]:80 HTTP/1.1", "CONNECT [::1]:80 HTTP/1.1"),
            (
                "GET http://user:P@www.Test.com.:80/ HTTP/1.1",
                "GET http://user:P@www.Test.com.:80/ HTTP/1.1",
            ),
            ("GET /Page HTTP/1.1", "GET /Page HTTP/1.1"),
            (
                "CONNECT bad..example.:80 HTTP/1.1",
                "CONNECT bad..example.:80 HTTP/1.1",
            ),
        ] {
            let mut buf = input.as_bytes().to_vec();
            if let Some(i) = http_target(&mut buf) {
                buf.remove(i);
            }
            assert_eq!(buf, expected.as_bytes());
        }
    }
    #[test]
    fn fragmented_destinations_preserve_port_and_data() {
        let rt = tokio::runtime::Builder::new_current_thread()
            .enable_time()
            .build()
            .unwrap();
        rt.block_on(async {
            for socks in [true,false] {
                let (mut source,mut peer)=duplex(32);
                let (mut relay,mut sink)=duplex(32);
                let w=tokio::spawn(async move {
                    forward(&mut peer,&mut relay,socks).await.unwrap();
                    tokio::io::copy_bidirectional(&mut peer,&mut relay).await.unwrap();
                });
                let writer=tokio::spawn(async move{
                    let payload:&[u8]=if socks {
                        for b in [5,1,0] { source.write_u8(b).await.unwrap(); }
                        let mut resp=[0;2];
                        source.read_exact(&mut resp).await.unwrap();
                        assert_eq!(resp,[5,0]);
                        b"\x05\x01\x00\x03\x0eWWW.Baidu.Com.\x01\xbb\x16opaque"
                    } else {
                        b"CONNECT WWW.Baidu.Com.:443 HTTP/1.1\r\nHost: WWW.Baidu.Com.:443\r\n\r\n\x16opaque"
                    };
                    for &b in payload {source.write_u8(b).await.unwrap();tokio::task::yield_now().await;}
                    source.shutdown().await.unwrap();
                    let mut res=vec![];
                    source.read_to_end(&mut res).await.unwrap();
                    assert_eq!(res,b"ok");
                });
                let expected:&[u8]=if socks {
                    let mut greeting=[0;3];
                    sink.read_exact(&mut greeting).await.unwrap();
                    assert_eq!(greeting,[5,1,0]);
                    sink.write_all(&[5,0]).await.unwrap();
                    b"\x05\x01\x00\x03\x0dwww.baidu.com\x01\xbb\x16opaque"
                } else {b"CONNECT www.baidu.com:443 HTTP/1.1\r\nHost: WWW.Baidu.Com.:443\r\n\r\n\x16opaque"};
                let mut data=vec![];
                sink.read_to_end(&mut data).await.unwrap();
                assert_eq!(data,expected);
                sink.write_all(b"ok").await.unwrap();
                sink.shutdown().await.unwrap();
                writer.await.unwrap();
                w.await.unwrap();
            }
        });
    }
}
