//! Optional session handoff for exits. The profile is independent: a missing
//! file, damaged data or unavailable Windows key is just a cache miss.
use super::{EXIT_TTL, ExitRecord, LiveCache, MAX_PATHS, Observation, SITE_COUNT};
use std::{
    fs,
    io::{Read, Write},
    path::Path,
    time::{Duration, Instant, SystemTime, UNIX_EPOCH},
};

const MAX_BYTES: usize = 32 * 1024;
type Saved = ([u8; 32], ExitRecord);

pub(super) fn wall_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .unwrap_or_default()
        .as_millis() as u64
}

fn valid_age(record: &ExitRecord, wall: u64) -> Option<Duration> {
    let age = Duration::from_millis(wall.checked_sub(record.measured_ms)?);
    (age < EXIT_TTL
        && record.ip.parse().is_ok_and(crate::probes::public)
        && (record.country == "—" || crate::regions::lookup(&record.country).is_some()))
    .then_some(age)
}

impl LiveCache {
    pub(crate) fn open(profile: &Path) -> Self {
        Self::read_with(
            &profile.with_extension("exits.v1"),
            Instant::now(),
            wall_ms(),
            |bytes| dpapi(bytes, false),
        )
    }

    pub(crate) fn store(&self, profile: &Path) {
        self.write_with(
            &profile.with_extension("exits.v1"),
            Instant::now(),
            wall_ms(),
            |bytes| dpapi(bytes, true),
        );
    }

    fn read_with(
        path: &Path,
        now: Instant,
        wall: u64,
        decrypt: impl FnOnce(&[u8]) -> Option<Vec<u8>>,
    ) -> Self {
        let mut cache = Self::default();
        let mut bytes = Vec::new();
        let Ok(mut file) = fs::File::open(path).map(|f| f.take(MAX_BYTES as u64 + 1)) else {
            return cache;
        };
        if file.read_to_end(&mut bytes).is_err() || bytes.is_empty() || bytes.len() > MAX_BYTES {
            return cache;
        }
        let Some(records) =
            decrypt(&bytes).and_then(|v| serde_json::from_slice::<Vec<Saved>>(&v).ok())
        else {
            return cache;
        };
        for (key, sample) in records.into_iter().take(MAX_PATHS) {
            let Some(at) = valid_age(&sample, wall).and_then(|age| now.checked_sub(age)) else {
                continue;
            };
            if !cache.0.iter().any(|o| o.key == key) {
                cache.0.push_back(Observation {
                    key,
                    exit: Some((at, sample)),
                    sites: [None; SITE_COUNT],
                });
            }
        }
        cache
    }

    fn write_with(
        &self,
        path: &Path,
        now: Instant,
        wall: u64,
        encrypt: impl FnOnce(&[u8]) -> Option<Vec<u8>>,
    ) {
        let records: Vec<_> = self
            .0
            .iter()
            .filter_map(|o| {
                let (at, sample) = o.exit.as_ref()?;
                valid_age(sample, wall)?;
                (now.checked_duration_since(*at)? < EXIT_TTL).then_some((o.key, sample))
            })
            .take(MAX_PATHS)
            .collect();
        // No plaintext fallback. Invalidate a previous snapshot on failure
        // rather than resurrecting an exit discarded by a manual refresh.
        if !records.is_empty()
            && let Ok(data) = serde_json::to_vec(&records)
            && let Some(sealed) = encrypt(&data)
            && !sealed.is_empty()
            && sealed.len() <= MAX_BYTES
            && replace(path, &sealed).is_ok()
        {
            return;
        }
        let _ = fs::remove_file(path);
    }
}

fn replace(path: &Path, sealed: &[u8]) -> std::io::Result<()> {
    let temp = path.with_extension(format!("{}.{}.tmp", std::process::id(), wall_ms()));
    let mut output = fs::File::create_new(&temp)?;
    let written = output.write_all(sealed);
    drop(output);
    let result = written.and_then(|_| fs::rename(&temp, path));
    if result.is_err() {
        let _ = fs::remove_file(&temp);
    }
    result
}

// Current user only. Restrict decoding to this format and never prompt.
fn dpapi(input: &[u8], protect: bool) -> Option<Vec<u8>> {
    use std::ptr::{null, null_mut};
    use windows_sys::Win32::{
        Foundation::LocalFree,
        Security::Cryptography::{
            CRYPT_INTEGER_BLOB, CRYPTPROTECT_UI_FORBIDDEN, CryptProtectData, CryptUnprotectData,
        },
    };
    let blob = |bytes: &[u8]| CRYPT_INTEGER_BLOB {
        cbData: bytes.len() as u32,
        pbData: bytes.as_ptr().cast_mut(),
    };
    if input.is_empty() || input.len() > MAX_BYTES {
        return None;
    }
    let data = blob(input);
    let purpose = blob(b"Rain/live-exits/v1");
    let mut out = CRYPT_INTEGER_BLOB {
        cbData: 0,
        pbData: null_mut(),
    };
    // SAFETY: Windows only reads the two input buffers. The output belongs
    // to LocalAlloc and is copied before it is freed, including on oversize.
    unsafe {
        let ok = if protect {
            CryptProtectData(
                &data,
                null(),
                &purpose,
                null(),
                null(),
                CRYPTPROTECT_UI_FORBIDDEN,
                &mut out,
            )
        } else {
            CryptUnprotectData(
                &data,
                null_mut(),
                &purpose,
                null(),
                null(),
                CRYPTPROTECT_UI_FORBIDDEN,
                &mut out,
            )
        };
        if ok == 0 || out.pbData.is_null() {
            return None;
        }
        let len = out.cbData as usize;
        let result = (1..=MAX_BYTES)
            .contains(&len)
            .then(|| std::slice::from_raw_parts(out.pbData, len).to_vec());
        LocalFree(out.pbData.cast());
        result
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn sample(name: &str) -> (crate::model::Profile, std::path::PathBuf) {
        let mut p = crate::model::Profile::default();
        p.nodes = crate::parser::parse_share_links("socks5://192.0.2.13:1200#sample", None, "");
        p.normalize();
        let path =
            std::env::temp_dir().join(format!("rain-cache-{name}-{}.bin", std::process::id()));
        assert!(!path.exists());
        (p, path)
    }

    // A reversible test codec keeps these tests independent of Windows keys.
    fn codec(data: &[u8]) -> Option<Vec<u8>> {
        Some(data.iter().rev().copied().collect())
    }

    #[test]
    fn exit_cache_survives_restart_without_extending_ttl_or_restoring_sites() {
        let (mut p, file) = sample("ttl");
        let now = Instant::now();
        let mut cache = LiveCache::default();
        assert!(cache.select(&p, "xray", now).is_none());
        cache.remember_site(0, 71, now);
        cache.remember_exit(now, "1.1.1.1", "NZ");
        let wall = cache.0[0].exit.as_ref().unwrap().1.measured_ms;
        cache.write_with(&file, now, wall, codec);
        assert!(
            !String::from_utf8(fs::read(&file).unwrap())
                .unwrap()
                .contains("NZ")
        );
        assert!(!serde_json::to_string(&p).unwrap().contains("1.1.1.1"));
        for elapsed in [1, 200, 455, 899] {
            let t = now + Duration::from_secs(elapsed);
            let current = wall + elapsed * 1000;
            let mut reopened = LiveCache::read_with(&file, t, current, codec);
            assert!(reopened.select(&p, "sing-box", t).is_none());
            p.tun = !p.tun;
            assert!(reopened.select(&p, "xray", t).is_none());
            p.tun = !p.tun;
            assert_eq!(
                reopened.select(&p, "xray", t).unwrap(),
                ("1.1.1.1".into(), "NZ".into())
            );
            assert_eq!(reopened.sites(), [0; SITE_COUNT]);
            assert!(reopened.observed().iter().all(Option::is_none));
            reopened.write_with(&file, t, current, codec);
            assert!(reopened.select(&p, "xray", now + EXIT_TTL).is_none());
        }
        for current in [wall - 1, wall + 900_000, u64::MAX] {
            assert!(
                LiveCache::read_with(&file, now + EXIT_TTL, current, codec)
                    .0
                    .is_empty()
            );
        }
        fs::remove_file(file).unwrap();
    }

    #[test]
    fn refresh_replaces_old_exit_and_failed_refresh_cannot_revive_it() {
        let (p, file) = sample("refresh");
        let now = Instant::now();
        let mut cache = LiveCache::default();
        cache.select(&p, "xray", now);
        cache.remember_exit(now, "1.1.1.1", "FR");
        cache.write_with(&file, now, wall_ms(), codec);
        let mut cache = LiveCache::read_with(&file, now, wall_ms(), codec);
        assert_eq!(cache.select(&p, "xray", now).unwrap().0, "1.1.1.1");
        cache.forget_exit();
        cache.remember_exit(now, "2606:4700:4700::1111", "JP");
        cache.write_with(&file, now, wall_ms(), codec);
        let mut cache = LiveCache::read_with(&file, now, wall_ms(), codec);
        assert_eq!(
            cache.select(&p, "xray", now).unwrap().0,
            "2606:4700:4700::1111"
        );
        cache.forget_exit();
        cache.write_with(&file, now, wall_ms(), codec);
        assert!(!file.exists());
        assert!(
            LiveCache::read_with(&file, now, wall_ms(), codec)
                .0
                .is_empty()
        );
    }

    #[test]
    fn invalid_or_unavailable_cache_is_ignored_without_plaintext_fallback() {
        let (p, file) = sample("invalid");
        let now = Instant::now();
        let mut cache = LiveCache::default();
        cache.select(&p, "xray", now);
        for (ip, country) in [("127.0.0.1", "US"), ("bad", "JP"), ("1.1.1.1", "bad")] {
            cache.remember_exit(now, ip, country);
            cache.write_with(&file, now, wall_ms(), codec);
            assert!(!file.exists());
        }
        cache.remember_exit(now, "1.1.1.1", "JP");
        cache.write_with(&file, now, wall_ms(), codec);
        assert!(
            LiveCache::read_with(&file, now, wall_ms(), |_| None)
                .0
                .is_empty()
        );
        fs::write(&file, b"junk").unwrap();
        assert!(
            LiveCache::read_with(&file, now, wall_ms(), codec)
                .0
                .is_empty()
        );
        fs::write(&file, vec![0; MAX_BYTES + 1]).unwrap();
        assert!(
            LiveCache::read_with(&file, now, wall_ms(), |_| panic!("oversize"))
                .0
                .is_empty()
        );
        cache.write_with(&file, now, wall_ms(), |_| None);
        assert!(!file.exists());
    }

    #[test]
    fn exit_cache_is_bounded_and_matches_the_effective_path() {
        let (mut p, file) = sample("cap");
        let now = Instant::now();
        let mut cache = LiveCache::default();
        for i in 0..50 {
            p.nodes[0].port = 1200 + i;
            assert!(cache.select(&p, "xray", now).is_none());
            cache.remember_exit(now, "1.1.1.1", "JP");
        }
        assert_eq!(cache.0.len(), MAX_PATHS);
        cache.write_with(&file, now, wall_ms(), codec);
        let mut cache = LiveCache::read_with(&file, now, wall_ms(), codec);
        fs::remove_file(&file).unwrap();
        assert_eq!(cache.0.len(), MAX_PATHS);
        assert!(cache.select(&p, "xray", now).is_some());
        p.nodes[0].port = 1200;
        assert!(cache.select(&p, "xray", now).is_none());
        p.nodes[0].port = 1249;
        p.dns.push('1');
        assert!(cache.select(&p, "xray", now).is_none());
        p.dns.pop();
        p.nodes[0].link.push_str("#new");
        assert!(cache.select(&p, "xray", now).is_none());
    }
}
