//! Derive the bridge DNS and sing-box routes from the exact bundled Xray data.
use crate::core::binary;
use serde_json::{Value, json};
use sha2::{Digest, Sha256};
use std::{
    fs,
    io::{self, Read, Write},
    os::windows::process::CommandExt,
    path::{Path, PathBuf},
    process::{Command, Stdio},
    time::{Duration, Instant},
};
fn var(b: &mut &[u8]) -> Option<u64> {
    let mut n = 0;
    for i in 0..10 {
        let x = *b.first()?;
        *b = &b[1..];
        if i == 9 && x > 1 {
            return None;
        }
        n |= u64::from(x & 127) << (7 * i);
        if x < 128 {
            return Some(n);
        }
    }
    None
}
fn field<'a>(b: &mut &'a [u8]) -> Option<(u64, &'a [u8], u64)> {
    let k = var(b)?;
    if k < 8 {
        return None;
    }
    let len = match k & 7 {
        0 => return Some((k, &[], var(b)?)),
        1 => 8,
        2 => usize::try_from(var(b)?).ok()?,
        5 => 4,
        _ => return None,
    };
    let (v, tail) = b.split_at_checked(len)?;
    *b = tail;
    Some((k, v, 0))
}
fn cn(mut data: &[u8], ip: bool) -> Option<Value> {
    while !data.is_empty() {
        let (10, entry, _) = field(&mut data)? else {
            continue;
        };
        let mut cursor = entry;
        let mut found = false;
        while !cursor.is_empty() {
            let (key, v, _) = field(&mut cursor)?;
            if key == 10 {
                found = v.eq_ignore_ascii_case(b"cn");
                break;
            }
        }
        if !found {
            continue;
        }
        let mut groups: [Vec<String>; 4] = Default::default();
        let mut body = entry;
        let mut count = 0;
        while !body.is_empty() {
            let (18, mut row, _) = field(&mut body)? else {
                continue;
            };
            count += 1;
            if count > 500_000 {
                return None;
            }
            let mut num = 0;
            let mut bytes = &[][..];
            while !row.is_empty() {
                let (k, v, n) = field(&mut row)?;
                match (ip, k) {
                    (false, 8) | (true, 16) => num = n,
                    (false, 18) | (true, 10) => bytes = v,
                    _ => {}
                }
            }
            if ip {
                let addr = match bytes.len() {
                    4 if num <= 32 => std::net::IpAddr::from(<[u8; 4]>::try_from(bytes).ok()?),
                    16 if num <= 128 => std::net::IpAddr::from(<[u8; 16]>::try_from(bytes).ok()?),
                    _ => return None,
                };
                groups[0].push(format!("{addr}/{num}"));
            } else {
                if bytes.is_empty() || bytes.len() > 4096 {
                    return None;
                }
                let text = std::str::from_utf8(bytes).ok()?;
                groups
                    .get_mut(usize::try_from(num).ok()?)?
                    .push(if num == 1 {
                        text.into()
                    } else {
                        text.to_ascii_lowercase()
                    });
            }
        }
        if count == 0 {
            return None;
        }
        let mut rule = json!({});
        for (mut list, key) in
            groups
                .into_iter()
                .zip(["domain_keyword", "domain_regex", "domain_suffix", "domain"])
        {
            if !list.is_empty() {
                list.sort_unstable();
                list.dedup();
                rule[if ip { "ip_cidr" } else { key }] =
                    Value::Array(list.into_iter().map(Value::String).collect());
            }
        }
        return Some(rule);
    }
    None
}

fn digest(paths: &[&Path]) -> io::Result<String> {
    let mut hash = Sha256::new();
    let mut buf = [0u8; 65536];
    for path in paths {
        let mut file = fs::File::open(path)?;
        hash.update(file.metadata()?.len().to_le_bytes());
        loop {
            let n = file.read(&mut buf)?;
            if n == 0 {
                break;
            }
            hash.update(&buf[..n])
        }
    }
    Ok(format!("{:x}", hash.finalize()))
}
pub fn compiled(ip: bool) -> Result<PathBuf, String> {
    static LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());
    let _lock = LOCK.lock().map_err(|_| "规则缓存异常")?;
    let exe = binary("sing-box");
    let dir = exe.parent().unwrap();
    let src = dir.join(if ip { "geoip.dat" } else { "geosite.dat" });
    let name = if ip { "cn-ip" } else { "cn-site" };
    let target = dir.join(format!("{name}.srs"));
    let stamp = target.with_extension("sha256");
    let key = digest(&[&src, &exe]).map_err(|_| "国内规则或 sing-box 缺失")?;
    if let Ok(old) = fs::read_to_string(&stamp)
        && old.starts_with(&key)
        && let Ok(d) = digest(&[&target])
        && old == format!("{key}:{d}")
    {
        return Ok(target);
    }
    let file = fs::File::open(&src).map_err(|_| "国内规则不可读")?;
    let mut data = Vec::new();
    const LIMIT: u64 = 64 * 1024 * 1024;
    file.take(LIMIT + 1)
        .read_to_end(&mut data)
        .map_err(|_| "国内规则读取失败")?;
    if data.len() as u64 > LIMIT {
        return Err("国内规则过大".into());
    }
    let rule = cn(&data, ip).ok_or("国内规则损坏或缺少 CN 分类")?;
    drop(data);
    let input = target.with_extension(format!("{}.json", std::process::id()));
    let tmp = target.with_extension(format!("{}.srs", std::process::id()));

    let result = (|| -> io::Result<()> {
        let mut w = io::BufWriter::new(fs::File::create(&input)?);
        w.write_all(br#"{"version":3,"rules":["#)?;
        serde_json::to_writer(&mut w, &rule)?;
        w.write_all(b"]}")?;
        w.flush()?;
        drop(w);
        drop(rule);
        let mut child = Command::new(&exe)
            .args(["rule-set", "compile"])
            .arg(&input)
            .arg("--output")
            .arg(&tmp)
            .creation_flags(0x08000000)
            .stdin(Stdio::null())
            .stderr(Stdio::null())
            .stdout(Stdio::null())
            .spawn()?;
        crate::win32::track_child(&mut child).map_err(io::Error::other)?;
        let start = Instant::now();
        while start.elapsed() < Duration::from_secs(10) {
            match child.try_wait() {
                Ok(Some(status)) if status.success() => {
                    let d = digest(&[&tmp])?;
                    fs::rename(&tmp, &target)?;
                    return fs::write(&stamp, format!("{key}:{d}"));
                }
                Ok(None) => std::thread::sleep(Duration::from_millis(20)),
                _ => break,
            }
        }
        let _ = child.kill();
        let _ = child.wait();
        Err(io::Error::other("编译失败"))
    })();
    let _ = fs::remove_file(input);
    let _ = fs::remove_file(tmp);
    result.map_err(|_| "无法生成国内分流规则")?;
    Ok(target)
}
pub fn attach(cfg: &mut Value, ip: bool) -> Result<(), String> {
    let mut sets =
        vec![json!({"type":"local","tag":"rain-cn","format":"binary","path":compiled(false)?})];
    if ip {
        sets.push(
            json!({"type":"local","tag":"rain-cn-ip","format":"binary","path":compiled(true)?}),
        )
    }
    cfg["route"]["rule_set"] = Value::Array(sets);
    Ok(())
}
#[cfg(test)]
#[test]
fn bad_rules_rejected() {
    for bytes in [&[0xff, 0xff][..], &[10, 20, 1], &[10, 4, 10, 2, b'C', b'N']] {
        assert!(cn(bytes, false).is_none())
    }
}
