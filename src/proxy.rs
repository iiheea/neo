//! WinINet LAN settings and registry are a single reversible operation.
//! Keep missing values distinct from empty strings. Never reset an unrelated proxy.
use serde::{Deserialize, Serialize};
use std::{
    fs,
    io::{self, Read, Write},
    os::windows::fs::OpenOptionsExt,
    path::{Path, PathBuf},
    ptr::{null, null_mut},
};
use windows_sys::Win32::{
    Foundation::*,
    Networking::WinInet::*,
    System::{Registry::*, Threading::*},
};
type Result<T> = io::Result<T>;
const KEYS: [&str; 4] = [
    "ProxyEnable",
    "ProxyServer",
    "ProxyOverride",
    "AutoConfigURL",
];
const BYPASS: &str = "<local>;localhost;127.*;10.*;172.16.*;172.17.*;172.18.*;172.19.*;172.20.*;172.21.*;172.22.*;172.23.*;172.24.*;172.25.*;172.26.*;172.27.*;172.28.*;172.29.*;172.30.*;172.31.*;192.168.*";
fn wide(s: &str) -> Vec<u16> {
    s.encode_utf16().chain([0]).collect()
}
fn check(code: u32) -> Result<()> {
    if code == 0 {
        Ok(())
    } else {
        Err(io::Error::from_raw_os_error(code as i32))
    }
}
struct Lock(HANDLE);
impl Lock {
    fn get() -> Result<Self> {
        unsafe {
            let name = r"Local\Rain-System-Proxy-Lease";
            #[cfg(test)]
            let name = if tests::simulating() {
                r"Local\Rain-Offline-Test-Lease"
            } else {
                name
            };
            let h = CreateMutexW(null(), 0, wide(name).as_ptr());
            if h.is_null() {
                return Err(io::Error::last_os_error());
            }
            if !matches!(WaitForSingleObject(h, 3000), WAIT_OBJECT_0 | WAIT_ABANDONED) {
                CloseHandle(h);
                return Err(io::ErrorKind::WouldBlock.into());
            }
            Ok(Self(h))
        }
    }
}
impl Drop for Lock {
    fn drop(&mut self) {
        unsafe {
            ReleaseMutex(self.0);
            CloseHandle(self.0);
        }
    }
}
struct Key(HKEY);
impl Drop for Key {
    fn drop(&mut self) {
        unsafe {
            RegCloseKey(self.0);
        }
    }
}
impl Key {
    fn open(access: u32) -> Result<Self> {
        let mut k = null_mut();
        check(unsafe {
            RegOpenKeyExW(
                HKEY_CURRENT_USER,
                wide(r"Software\Microsoft\Windows\CurrentVersion\Internet Settings").as_ptr(),
                0,
                access,
                &mut k,
            )
        })?;
        Ok(Self(k))
    }
}
type Reg = Option<(u32, Vec<u8>)>;
#[derive(Clone, Serialize, Deserialize, PartialEq)]
struct State {
    flags: u32,
    values: [String; 3],
    reg: [Reg; 4],
}
fn options(opts: &mut [INTERNET_PER_CONN_OPTIONW; 4], set: bool) -> Result<()> {
    let mut size = size_of::<INTERNET_PER_CONN_OPTION_LISTW>() as u32;
    let mut list = INTERNET_PER_CONN_OPTION_LISTW {
        dwSize: size,
        pszConnection: null_mut(),
        dwOptionCount: 4,
        dwOptionError: 0,
        pOptions: opts.as_mut_ptr(),
    };
    let ptr = (&mut list as *mut INTERNET_PER_CONN_OPTION_LISTW).cast();
    let ok = unsafe {
        if set {
            InternetSetOptionW(null(), 75, ptr, size)
        } else {
            InternetQueryOptionW(null(), 75, ptr, &mut size)
        }
    };
    if ok == 0 {
        return Err(io::Error::last_os_error());
    }
    Ok(())
}
impl State {
    fn for_port(port: u16) -> Self {
        let values = [
            format!("http=127.0.0.1:{port};https=127.0.0.1:{port}"),
            BYPASS.into(),
            String::new(),
        ];
        let reg = std::array::from_fn(|i| {
            Some(if i == 0 {
                (REG_DWORD, 1u32.to_le_bytes().to_vec())
            } else {
                (
                    REG_SZ,
                    wide(&values[i - 1])
                        .into_iter()
                        .flat_map(u16::to_le_bytes)
                        .collect(),
                )
            })
        });
        Self {
            flags: 3,
            values,
            reg,
        }
    }
    fn read() -> Result<Self> {
        #[cfg(test)]
        if let Some(state) = tests::simulated_read() {
            return state;
        }
        let k = Key::open(KEY_QUERY_VALUE)?;
        let mut reg: [Reg; 4] = Default::default();
        for (i, key) in KEYS.iter().enumerate() {
            let mut buf = vec![0u8; 32768];
            let mut n = buf.len() as u32;
            let mut t = 0;
            let status = unsafe {
                RegQueryValueExW(
                    k.0,
                    wide(key).as_ptr(),
                    null(),
                    &mut t,
                    buf.as_mut_ptr(),
                    &mut n,
                )
            };
            if status == ERROR_FILE_NOT_FOUND {
                continue;
            }
            check(status)?;
            buf.truncate(n as usize);
            reg[i] = Some((t, buf));
        }
        let mut opts = std::array::from_fn(|i| INTERNET_PER_CONN_OPTIONW {
            dwOption: i as u32 + 1,
            Value: INTERNET_PER_CONN_OPTIONW_0 {
                pszValue: null_mut(),
            },
        });
        options(&mut opts, false)?;
        // WinINet owns the returned strings until the caller frees them with GlobalFree.
        let values = std::array::from_fn(|i| unsafe {
            let p = opts[i + 1].Value.pszValue;
            if p.is_null() {
                return String::new();
            }
            let mut n = 0;
            while *p.add(n) != 0 {
                n += 1
            }
            let s = String::from_utf16_lossy(std::slice::from_raw_parts(p, n));
            GlobalFree(p.cast());
            s
        });
        Ok(Self {
            flags: unsafe { opts[0].Value.dwValue },
            values,
            reg,
        })
    }
    #[cfg(test)]
    fn write(&self) -> Result<()> {
        self.write_changes(None)
    }
    fn write_changes(&self, before: Option<&Self>) -> Result<()> {
        #[cfg(test)]
        if let Some(result) = tests::simulated_write(self, before) {
            return result;
        }
        // WinINet mirrors writes into the legacy keys. Avoid touching WinINet
        // at all when only a legacy key is still owned by this lease.
        let lan = before.is_none_or(|s| self.flags != s.flags || self.values != s.values);
        let k = Key::open(KEY_SET_VALUE)?;
        let mut strings = self.values.each_ref().map(|s| wide(s));
        let mut opts = std::array::from_fn(|i| INTERNET_PER_CONN_OPTIONW {
            dwOption: i as u32 + 1,
            Value: if i == 0 {
                INTERNET_PER_CONN_OPTIONW_0 {
                    dwValue: self.flags,
                }
            } else {
                INTERNET_PER_CONN_OPTIONW_0 {
                    pszValue: strings[i - 1].as_mut_ptr(),
                }
            },
        });
        if let Some(old) = before
            && &Self::read()? != old
        {
            return Err(io::Error::other("代理设置正在变化，已保留恢复记录"));
        }
        if lan {
            options(&mut opts, true)?;
        }
        // Restore the endpoint last: after a failed earlier key write, the
        // lease still has proof of ownership for a retry on next launch.
        for i in [0, 2, 3, 1] {
            if !lan && before.is_some_and(|s| s.reg[i] == self.reg[i]) {
                continue;
            }
            let name = wide(KEYS[i]);
            match &self.reg[i] {
                Some((t, b)) => check(unsafe {
                    RegSetValueExW(k.0, name.as_ptr(), 0, *t, b.as_ptr(), b.len() as u32)
                })?,
                None => {
                    let rc = unsafe { RegDeleteValueW(k.0, name.as_ptr()) };
                    if rc != ERROR_FILE_NOT_FOUND {
                        check(rc)?
                    }
                }
            }
        }
        for id in [95, 39, 37] {
            unsafe {
                InternetSetOptionW(null(), id, null(), 0);
            }
        }
        if &Self::read()? != self {
            return Err(io::Error::other("代理回读不一致"));
        }
        Ok(())
    }
}

#[derive(Serialize, Deserialize)]
struct Journal {
    original: State,
    owned: State,
}
impl Journal {
    fn owned_by_rain(&self) -> bool {
        let Some(port) = self.owned.values[0]
            .rsplit_once(':')
            .and_then(|(_, p)| p.parse::<u16>().ok())
            .filter(|&p| p != 0)
        else {
            return false;
        };
        let expected = State::for_port(port);
        self.owned.values[0] == expected.values[0] && self.owned.reg[1] == expected.reg[1]
    }
    fn restorable(&self, now: &State) -> bool {
        let (a, b) = (&self.original, &self.owned);
        (now.flags == a.flags || now.flags == b.flags)
            && now
                .values
                .iter()
                .enumerate()
                .all(|(i, v)| v == &a.values[i] || v == &b.values[i])
            && now
                .reg
                .iter()
                .enumerate()
                .all(|(i, v)| v == &a.reg[i] || v == &b.reg[i])
    }
    fn restore_target(&self, now: &State) -> State {
        let (a, b) = (&self.original, &self.owned);
        if self.restorable(now) {
            return a.clone();
        }
        // Another client may have changed just a PAC file or a bypass list,
        // or replaced the endpoint in one view only. Never switch off a new
        // proxy. A matching bypass list or enabled bit alone proves nothing.
        let mut dst = now.clone();
        if now.values[0] == b.values[0] && a.values[0] != b.values[0] {
            dst.values[0].clone_from(&a.values[0]);
            if now.flags == b.flags && now.values[2] == b.values[2] {
                dst.flags = a.flags;
            } else if now.flags & PROXY_TYPE_PROXY != 0 {
                dst.flags = (now.flags & !PROXY_TYPE_PROXY) | (a.flags & PROXY_TYPE_PROXY);
            }
            for i in 1..=2 {
                if now.values[i] == b.values[i] {
                    dst.values[i].clone_from(&a.values[i]);
                }
            }
        }
        if now.reg[1] == b.reg[1] && a.reg[1] != b.reg[1] {
            for i in 0..4 {
                if now.reg[i] == b.reg[i] {
                    dst.reg[i].clone_from(&a.reg[i]);
                }
            }
        }
        dst
    }
    fn restore(&self, path: &Path) -> Result<()> {
        self.finish(
            path,
            &State::read()?,
            |target, now| target.write_changes(Some(now)),
            |delay| {
                std::thread::sleep(std::time::Duration::from_millis(delay));
                State::read()
            },
        )
    }
    fn finish(
        &self,
        path: &Path,
        now: &State,
        mut apply: impl FnMut(&State, &State) -> Result<()>,
        mut recheck: impl FnMut(u64) -> Result<State>,
    ) -> Result<()> {
        let target = self.restore_target(now);
        if &target != now {
            apply(&target, now)?;
        }
        // A successful immediate read-back is insufficient. The LAN view
        // can be restored while only the legacy registry reverts to Rain.
        // Re-evaluate ownership on each read; never replay a stale snapshot
        // over another client's new endpoint. Bound retries and keep the
        // journal for recovery if writes do not settle.
        let mut clean = 0;
        for _ in 0..5 {
            let current = recheck(if clean == 0 { 40 } else { 120 })?;
            let target = self.restore_target(&current);
            if target == current {
                clean += 1;
                if clean == 2 {
                    return fs::remove_file(path);
                }
            } else {
                apply(&target, &current)?;
                clean = 0;
            }
        }
        Err(io::Error::other("系统代理还原后仍有变化，已保留恢复记录"))
    }
}
fn exclusive(path: &Path) -> Result<fs::File> {
    // The OS closes this handle on crash. The next process can recover the
    // journal only after the old owner has really exited, even with PID reuse.
    fs::OpenOptions::new()
        .read(true)
        .write(true)
        .create(true)
        .truncate(false)
        .share_mode(0)
        .custom_flags(0x04000000) // FILE_FLAG_DELETE_ON_CLOSE, also on process death.
        .open(path.with_extension("lock"))
}
// A pending record has never been applied: writes start only after rename.
// Only the holder of the exclusive file handle may remove this staging file.
fn discard_pending(path: &Path) -> Result<()> {
    match fs::remove_file(path.with_extension("pending")) {
        Err(e) if e.kind() == io::ErrorKind::NotFound => Ok(()),
        result => result,
    }
}
fn rollback(path: &Path) -> Result<()> {
    if path.try_exists()? {
        let last: Journal = serde_json::from_reader(fs::File::open(path)?.take(1024 * 1024))?;
        if !last.owned_by_rain() {
            return Err(io::Error::other("无法确认恢复记录中的代理属于 Rain"));
        }
        last.restore(path)?;
    }
    discard_pending(path)
}
pub fn recover(path: &Path) -> Result<()> {
    if !path.try_exists()? && !path.with_extension("pending").try_exists()? {
        return Ok(());
    }
    let _lock = Lock::get()?;
    let _owner = exclusive(path)?;
    rollback(path)
}
#[cfg(test)]
pub(crate) fn guest_active(port: u16) -> bool {
    State::read().is_ok_and(|state| state == State::for_port(port))
}
#[cfg(test)]
pub(crate) fn guest_external_restore(journal: &Path) {
    assert_eq!(std::env::var("COMPUTERNAME").as_deref(), Ok("RAIN032LAB"));
    assert_eq!(std::env::var("RAIN_GUEST_TEST").as_deref(), Ok("5BC76"));
    assert_eq!(journal, Path::new("C:/RainTest/system-proxy.json"));
    let _lock = Lock::get().unwrap();
    let j: Journal = serde_json::from_reader(fs::File::open(journal).unwrap()).unwrap();
    assert!(State::read().unwrap() == j.owned);
    j.original.write().unwrap();
}
// The active connection can have different settings from the LAN (e.g. a VPN).
// This view is diagnostic only. Never overwrite it to force a match.
#[derive(Clone, Copy, Default, Debug, Eq, PartialEq, Serialize, Deserialize)]
pub(crate) enum Check {
    #[default]
    Confirmed,
    Repaired,
    Unavailable,
    DifferentConnection,
    Disabled,
    AddressChanged,
    PolicyChanged,
}
impl Check {
    pub(crate) fn released(self) -> bool {
        matches!(
            self,
            Self::Disabled | Self::AddressChanged | Self::PolicyChanged
        )
    }
    pub(crate) fn uncertain(self) -> bool {
        matches!(self, Self::Unavailable | Self::DifferentConnection)
    }
    pub(crate) fn message(self) -> &'static str {
        match self {
            Self::Confirmed => "系统代理已核实",
            Self::Repaired => "系统代理开关已恢复，地址和自动配置未变",
            Self::Unavailable => "系统代理读取失败，暂时无法确认接管",
            Self::DifferentConnection => "当前网络与局域网代理设置不一致，部分应用可能直连",
            Self::Disabled => "系统代理已关闭，Rain 已释放接管",
            Self::AddressChanged => "代理地址已更改，已保留外部设置",
            Self::PolicyChanged => "自动配置或例外列表有变化，已保留外部设置",
        }
    }
}

fn connection_matches(server: &str) -> Result<bool> {
    use windows_sys::Win32::Networking::WinHttp::{
        WINHTTP_CURRENT_USER_IE_PROXY_CONFIG, WinHttpGetIEProxyConfigForCurrentUser,
    };
    #[cfg(test)]
    if let Some(matched) = tests::simulated_connection() {
        return Ok(matched);
    }
    let expected = wide(server);
    // SAFETY: WinHTTP fills this structure with separately GlobalAlloc'd
    // null-terminated strings. Compare up to the terminator and release all three.
    unsafe {
        let mut cfg: WINHTTP_CURRENT_USER_IE_PROXY_CONFIG = std::mem::zeroed();
        if WinHttpGetIEProxyConfigForCurrentUser(&mut cfg) == 0 {
            return Err(io::Error::last_os_error());
        }
        let same = cfg.fAutoDetect == 0
            && (cfg.lpszAutoConfigUrl.is_null() || *cfg.lpszAutoConfigUrl == 0)
            && !cfg.lpszProxy.is_null()
            && expected
                .iter()
                .enumerate()
                .all(|(i, &unit)| *cfg.lpszProxy.add(i) == unit);
        for ptr in [cfg.lpszAutoConfigUrl, cfg.lpszProxy, cfg.lpszProxyBypass] {
            if !ptr.is_null() {
                GlobalFree(ptr.cast());
            }
        }
        Ok(same)
    }
}

impl State {
    fn difference(&self, owned: &Self) -> Check {
        if self == owned {
            return Check::Confirmed;
        }
        if self.values[0] != owned.values[0] || self.reg[1] != owned.reg[1] {
            return Check::AddressChanged;
        }
        let switch = self.reg[0].as_ref().is_some_and(|(kind, bytes)| {
            *kind == REG_DWORD && (bytes == &0u32.to_le_bytes() || bytes == &1u32.to_le_bytes())
        });
        if self.values[1..] != owned.values[1..]
            || self.reg[2..] != owned.reg[2..]
            || !matches!(self.flags, 1 | 3)
            || !switch
        {
            return Check::PolicyChanged;
        }
        Check::Disabled
    }
}

pub struct Lease {
    log: Journal,
    path: PathBuf,
    _owner: fs::File,
    // The exclusive owner lock serializes Rain processes. Keep the actual
    // rollback record readable but non-writable and non-deletable too.
    record: Option<fs::File>,
}
impl Lease {
    pub fn enable(path: &Path, port: u16, stop: &std::sync::atomic::AtomicBool) -> Result<Self> {
        let check_cancel = || {
            if stop.load(std::sync::atomic::Ordering::Acquire) {
                Err(io::Error::new(io::ErrorKind::Interrupted, "已取消"))
            } else {
                Ok(())
            }
        };
        check_cancel()?;
        let _lock = Lock::get()?;
        check_cancel()?;
        let dir = path.parent().ok_or(io::ErrorKind::InvalidInput)?;
        fs::create_dir_all(dir)?;
        // A packaged parent can virtualize new AppData directories to
        // another volume. Keep the journal and staging file on one volume.
        let resolved = dir
            .canonicalize()?
            .join(path.file_name().ok_or(io::ErrorKind::InvalidInput)?);
        let path = resolved.as_path();
        let owner = exclusive(path)?;
        rollback(path)?;
        let log = Journal {
            original: State::read()?,
            owned: State::for_port(port),
        };
        check_cancel()?;
        let tmp = path.with_extension("pending");
        let stage = || -> Result<()> {
            let mut f = fs::File::create_new(&tmp)?;
            f.write_all(&serde_json::to_vec(&log)?)?;
            f.sync_all()?;
            drop(f);
            check_cancel()?;
            fs::rename(&tmp, path)
        };
        if let Err(e) = stage() {
            let _ = discard_pending(path);
            return Err(e);
        }
        if let Err(e) = check_cancel() {
            fs::remove_file(path)?;
            return Err(e);
        }
        let record = fs::OpenOptions::new()
            .read(true)
            .share_mode(1) // FILE_SHARE_READ
            .open(path)?;
        let publish = || -> Result<()> {
            log.owned.write_changes(Some(&log.original))?;
            // The active Windows connection may use different settings
            // from the LAN. Do not acknowledge or overwrite that connection.
            for attempt in 0..3 {
                check_cancel()?;
                if connection_matches(&log.owned.values[0])? {
                    return check_cancel();
                }
                if attempt < 2 {
                    std::thread::sleep(std::time::Duration::from_millis(50));
                }
            }
            Err(io::Error::other("当前网络未采用 Rain 的代理地址"))
        };
        if let Err(e) = publish() {
            drop(record);
            log.restore(path)?;
            return Err(e);
        }
        Ok(Self {
            log,
            path: path.into(),
            _owner: owner,
            record: Some(record),
        })
    }
    pub(crate) fn inspect(&self, repair: bool) -> Result<Check> {
        let _lock = Lock::get()?;
        let now = State::read()?;
        let owned = &self.log.owned;
        let change = now.difference(owned);
        let status = match change {
            Check::Confirmed => Check::Confirmed,
            Check::Disabled if repair => {
                // Re-read immediately before the write. An external change
                // between inspection and repair must always win.
                owned.write_changes(Some(&now))?;
                Check::Repaired
            }
            other => return Ok(other),
        };
        Ok(if connection_matches(&owned.values[0])? {
            status
        } else {
            Check::DifferentConnection
        })
    }
    pub fn close(&mut self) -> Result<()> {
        if self.record.is_none() {
            return Ok(());
        }
        let _lock = Lock::get()?;
        drop(self.record.take());
        // Even if a cleanup tool races the handle release, restore from
        // the live snapshot. The owner retries any remaining journal.
        self.log.restore(&self.path)
    }
}
impl Drop for Lease {
    fn drop(&mut self) {
        let _ = self.close();
    }
}
#[cfg(test)]
pub(crate) mod tests {
    use super::*;
    // Only this test thread sees the temporary state. All production lease,
    // journal, owner/EOF and recovery code stays on its normal path.
    thread_local! {
        static SIM: std::cell::RefCell<Option<PathBuf>> = const { std::cell::RefCell::new(None) };
    }
    pub(crate) fn simulating() -> bool {
        SIM.with_borrow(Option::is_some)
    }
    pub(super) fn simulated_connection() -> Option<bool> {
        SIM.with_borrow(|p| p.as_ref().map(|dir| !dir.join("mismatch").exists()))
    }
    pub(super) fn simulated_read() -> Option<Result<State>> {
        SIM.with_borrow(|p| {
            let path = p.as_ref()?.join("views");
            Some((|| Ok(serde_json::from_slice(&fs::read(path)?)?))())
        })
    }
    pub(super) fn simulated_write(new: &State, old: Option<&State>) -> Option<Result<()>> {
        SIM.with_borrow(|p| {
            let root = p.as_ref()?;
            Some((|| {
                let path = root.join("views");
                let mut current: State = serde_json::from_slice(&fs::read(&path)?)?;
                if old.is_some_and(|o| *o != current) {
                    return Err(io::Error::other("views changed"));
                }
                if *new == State::for_port(13334) {
                    let mask = fs::read_to_string(root.join("phase"))?;
                    match mask.as_str() {
                        "before" => {}
                        "lan" => {
                            current.values.clone_from(&new.values);
                            current.flags = new.flags;
                        }
                        "enable" => {
                            current.reg[0] = new.reg[0].clone();
                            current.reg[2] = new.reg[2].clone();
                        }
                        "both" => current = new.clone(),
                        _ => unreachable!(),
                    }
                    fs::write(&path, serde_json::to_vec(&current)?)?;
                    fs::write(root.join("entered"), b"1")?;
                    let t = std::time::Instant::now();
                    while !root.join("release").exists() {
                        assert!(t.elapsed() < std::time::Duration::from_secs(10));
                        std::thread::sleep(std::time::Duration::from_millis(4))
                    }
                    if current != *new {
                        return Err(io::Error::other("partial write"));
                    }
                }
                fs::write(&path, serde_json::to_vec(new)?)
            })())
        })
    }

    pub(crate) fn test_owner(journal: &Path, cmd: &mut std::process::Command) -> bool {
        let Some(root) = journal.parent() else {
            return false;
        };
        if root.parent() != Some(std::env::temp_dir().as_path())
            || !root
                .file_name()
                .is_some_and(|n| n.to_string_lossy().starts_with("rain-sim-owner-"))
            || !root.join("views").is_file()
        {
            return false;
        }
        // A failed helper launch must also recover against the fixture.
        SIM.set(Some(root.to_owned()));
        cmd.args([
            "--exact",
            "--ignored",
            "proxy::tests::isolated_owner",
            "--nocapture",
        ])
        .env("RAIN_TEST_OWNER_DIR", root);
        true
    }

    pub(crate) fn simulated_profile(mismatch: bool, test: impl FnOnce(PathBuf)) {
        static NEXT: std::sync::atomic::AtomicUsize = std::sync::atomic::AtomicUsize::new(0);
        let id = NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
        let root = std::env::temp_dir().join(format!("rain-sim-owner-{}-{id}", std::process::id()));
        fs::create_dir(&root).unwrap();
        let journal = root.join("system-proxy.json");
        let original = State::for_port(21456);
        fs::write(root.join("views"), serde_json::to_vec(&original).unwrap()).unwrap();
        if mismatch {
            fs::write(root.join("mismatch"), b"1").unwrap();
        }
        let previous = SIM.replace(Some(root.clone()));
        test(journal.clone());
        SIM.set(previous);
        let restored: State =
            serde_json::from_slice(&fs::read(root.join("views")).unwrap()).unwrap();
        assert!(restored == original);
        for ext in ["json", "pending", "lock"] {
            assert!(!journal.with_extension(ext).exists());
        }
        fs::remove_file(root.join("views")).unwrap();
        if mismatch {
            fs::remove_file(root.join("mismatch")).unwrap();
        }
        fs::remove_dir(root).unwrap();
    }

    #[test]
    #[ignore = "subprocess only: file-backed simulated LAN and registry"]
    fn isolated_owner() {
        let root = PathBuf::from(std::env::var_os("RAIN_TEST_OWNER_DIR").unwrap());
        assert!(root.starts_with(std::env::temp_dir()) && root.join("views").is_file());
        SIM.set(Some(root.clone()));
        println!();
        assert!(crate::net_guard::run(&root.join("system-proxy.json")));
    }
    #[test]
    fn live_recovery_record_survives_cleanup_tools_and_is_released_on_close() {
        simulated_profile(false, |path| {
            let mut lease =
                Lease::enable(&path, 18892, &std::sync::atomic::AtomicBool::new(false)).unwrap();
            let record = fs::read(&path).unwrap();
            assert!(fs::remove_file(&path).is_err());
            assert!(fs::write(&path, b"").is_err());
            assert_eq!(fs::read(&path).unwrap(), record);
            lease.close().unwrap();
            lease.close().unwrap();
            assert!(!path.exists());
        });
    }

    #[test]
    fn recovery_refuses_unknown_endpoints_and_retries_transient_lock_failure() {
        simulated_profile(false, |path| {
            let mut log = sample();
            log.original = State::read().unwrap();
            log.owned.values[0] = "another-proxy.invalid:18892".into();
            fs::write(&path, serde_json::to_vec(&log).unwrap()).unwrap();
            assert!(recover(&path).is_err() && path.exists());
            assert!(State::read().unwrap() == log.original);
            log.owned = State::for_port(18892);
            fs::write(&path, serde_json::to_vec(&log).unwrap()).unwrap();
            log.owned.write().unwrap();
            let lock = exclusive(&path).unwrap();
            let release = std::thread::spawn(move || {
                std::thread::sleep(std::time::Duration::from_millis(120));
                drop(lock);
            });
            crate::recovery::recover(&path).unwrap();
            release.join().unwrap();
            assert!(State::read().unwrap() == log.original && !path.exists());
            crate::recovery::recover(&path).unwrap();
        });
    }

    #[test]
    fn interrupted_takeover_restores_both_views() {
        use std::{
            os::windows::process::CommandExt,
            process::{Command, Stdio},
            time::{Duration, Instant},
        };
        let root = std::env::temp_dir().join(format!(
            "rain-test-owner-{}-{}",
            std::process::id(),
            crate::model::now()
        ));
        fs::create_dir(&root).unwrap();
        let path = root.join("system-proxy.json");
        let mut original = off();
        original.reg[0] = State::for_port(18892).reg[0].clone();
        original.reg[1] = State::for_port(18892).reg[1].clone();
        SIM.set(Some(root.clone()));
        for kill in [false, true] {
            for phase in ["before", "lan", "enable", "both"] {
                fs::write(root.join("views"), serde_json::to_vec(&original).unwrap()).unwrap();
                fs::write(root.join("phase"), phase).unwrap();
                let mut child = Command::new(std::env::current_exe().unwrap())
                    .args([
                        "--exact",
                        "--ignored",
                        "proxy::tests::isolated_owner",
                        "--nocapture",
                    ])
                    .env("RAIN_TEST_OWNER_DIR", &root)
                    .creation_flags(0x08000000)
                    .stdin(Stdio::piped())
                    .stdout(Stdio::null())
                    .spawn()
                    .unwrap();
                let mut input = child.stdin.take().unwrap();
                input.write_all(b"{\"Proxy\":13334}\n").unwrap();
                let start = Instant::now();
                while !root.join("entered").exists() {
                    assert!(child.try_wait().unwrap().is_none());
                    assert!(start.elapsed() < Duration::from_secs(6));
                    std::thread::sleep(Duration::from_millis(3));
                }
                assert!(path.is_file() && exclusive(&path).is_err());
                if kill {
                    child.kill().unwrap();
                }
                drop(input);
                if !kill {
                    fs::write(root.join("release"), b"1").unwrap();
                }
                assert_eq!(child.wait().unwrap().success(), !kill);
                assert_eq!(path.exists(), kill);
                recover(&path).unwrap();
                assert!(State::read().unwrap() == original);
                assert!(
                    !path.exists()
                        && !path.with_extension("lock").exists()
                        && !path.with_extension("pending").exists()
                );
                fs::remove_file(root.join("entered")).unwrap();
                if !kill {
                    fs::remove_file(root.join("release")).unwrap();
                }
                println!("stage={phase} killed={kill} restored=true");
            }
        }
        fs::write(path.with_extension("pending"), b"partial").unwrap();
        recover(&path).unwrap();
        assert!(!path.with_extension("pending").exists() && State::read().unwrap() == original);
        SIM.set(None);
        for n in ["views", "phase"] {
            fs::remove_file(root.join(n)).unwrap();
        }
        fs::remove_dir(root).unwrap();
    }
    fn off() -> State {
        State {
            flags: PROXY_TYPE_DIRECT,
            values: Default::default(),
            reg: Default::default(),
        }
    }
    fn sample() -> Journal {
        Journal {
            original: off(),
            owned: State::for_port(18892),
        }
    }
    #[test]
    fn only_a_disabled_owned_switch_can_be_repaired() {
        let root = std::env::temp_dir().join(format!("rain-inspect-{}", std::process::id()));
        fs::create_dir_all(&root).unwrap();
        let path = root.join("system-proxy.json");
        let view = root.join("views");
        let observed = |v: &State| fs::write(&view, serde_json::to_vec(v).unwrap()).unwrap();
        observed(&off());
        SIM.set(Some(root.clone()));
        let mine = State::for_port(18892);
        let other = State::for_port(18999);
        let l = Lease::enable(&path, 18892, &std::sync::atomic::AtomicBool::new(false)).unwrap();
        for (lan, reg) in [(false, true), (true, false), (false, false)] {
            let mut now = mine.clone();
            if !lan {
                now.flags = 1;
            }
            if !reg {
                now.reg[0] = Some((REG_DWORD, 0u32.to_le_bytes().to_vec()));
            }
            observed(&now);
            assert_eq!(l.inspect(false).unwrap(), Check::Disabled);
            assert!(State::read().unwrap() == now);
            assert_eq!(l.inspect(true).unwrap(), Check::Repaired);
            assert!(State::read().unwrap() == mine);
            assert_eq!(l.inspect(true).unwrap(), Check::Confirmed);
        }
        for i in 0..8 {
            let mut now = mine.clone();
            match i {
                0 => now.reg[1] = other.reg[1].clone(),
                1 => now.values[0] = other.values[0].clone(),
                2 => now.flags |= PROXY_TYPE_AUTO_DETECT,
                3 => now.values[2] = "https://config.invalid/proxy.pac".into(),
                4 => now.reg[3] = None,
                5 => now.reg[0] = None,
                6 => now.reg[0] = Some((REG_DWORD, 7u32.to_le_bytes().to_vec())),
                _ => now.values[1] = "example.invalid".into(),
            }
            observed(&now);
            let result = l.inspect(true).unwrap();
            assert_eq!(
                result,
                if i < 2 {
                    Check::AddressChanged
                } else {
                    Check::PolicyChanged
                }
            );
            assert!(result.released() && State::read().unwrap() == now);
        }
        fs::remove_file(&view).unwrap();
        assert!(l.inspect(true).is_err() && path.exists());
        observed(&other);
        drop(l);
        assert!(State::read().unwrap() == other && !path.exists());
        SIM.set(None);
        fs::remove_file(&view).unwrap();
        fs::remove_dir(&root).unwrap();
    }

    #[test]
    fn independent_windows_views_release_only_owned_addresses() {
        let j = sample();
        let other = State::for_port(18999);
        for lan in [off(), other.clone(), j.owned.clone()] {
            for legacy in [off(), other.clone(), j.owned.clone()] {
                let mut now = lan.clone();
                now.reg.clone_from(&legacy.reg);
                let target = j.restore_target(&now);
                let expected_lan = if lan == j.owned { off() } else { lan.clone() };
                let expected_reg = if legacy == j.owned { off() } else { legacy };
                assert_eq!(
                    (target.flags, &target.values),
                    (expected_lan.flags, &expected_lan.values)
                );
                assert_eq!(target.reg, expected_reg.reg);
                assert!(j.restore_target(&target) == target);
            }
        }
    }
    #[test]
    fn external_pac_flags_and_bypass_survive_release() {
        let j = sample();
        let mut now = j.owned.clone();
        now.flags |= PROXY_TYPE_AUTO_PROXY_URL;
        now.values[1] = "keep-me".into();
        now.values[2] = "https://example.invalid/new.pac".into();
        now.reg[2] = Some((REG_SZ, vec![65, 0, 0, 0]));
        now.reg[3] = Some((REG_SZ, vec![66, 0, 0, 0]));
        let mut expected = now.clone();
        expected.flags &= !PROXY_TYPE_PROXY;
        expected.values[0].clear();
        expected.reg[0] = None;
        expected.reg[1] = None;
        assert!(j.restore_target(&now) == expected);
        // Changing both addresses transfers control, even if other fields
        // still look exactly like Rain and the other program is enabled.
        let other = State::for_port(18999);
        now.values[0].clone_from(&other.values[0]);
        now.reg[1].clone_from(&other.reg[1]);
        assert!(j.restore_target(&now) == now);
    }
    #[test]
    fn write_failure_retains_recovery_until_success() {
        let j = sample();
        let path = std::env::temp_dir().join(format!(
            "rain-restore-{}-{}.json",
            std::process::id(),
            crate::model::now()
        ));
        let mut file = fs::File::create_new(&path).unwrap();
        file.write_all(&serde_json::to_vec(&j).unwrap()).unwrap();
        drop(file);
        let mut now = j.owned.clone();
        now.values[1] = "external".into();
        assert!(
            j.finish(
                &path,
                &now,
                |_, _| Err(io::ErrorKind::PermissionDenied.into()),
                |_| unreachable!()
            )
            .is_err()
        );
        let retry: Journal = serde_json::from_slice(&fs::read(&path).unwrap()).unwrap();
        retry
            .finish(
                &path,
                &now,
                |target, _| {
                    let mut want = off();
                    want.values[1] = "external".into();
                    assert!(*target == want);
                    Ok(())
                },
                |_| Ok(j.restore_target(&now)),
            )
            .unwrap();
        assert!(!path.exists());
    }
    #[test]
    fn late_registry_replay_does_not_outlive_recovery_record() {
        let path = std::env::temp_dir().join(format!("rain-recheck-{}.json", std::process::id()));
        let j = sample();
        let mut late = j.original.clone();
        late.reg.clone_from(&j.owned.reg);
        let external = State::for_port(18999);
        let mut samples = [
            j.original.clone(),
            late.clone(),
            external.clone(),
            external.clone(),
        ]
        .into_iter();
        let mut writes = 0;
        fs::File::create_new(&path).unwrap();
        j.finish(
            &path,
            &j.owned,
            |dst, src| {
                assert!(*dst == j.original);
                assert!(
                    *src == if writes == 0 {
                        j.owned.clone()
                    } else {
                        late.clone()
                    }
                );
                writes += 1;
                Ok(())
            },
            |_| {
                assert!(path.exists());
                Ok(samples.next().unwrap())
            },
        )
        .unwrap();
        assert_eq!(writes, 2);
        assert!(!path.exists() && samples.next().is_none());

        fs::File::create_new(&path).unwrap();
        assert!(
            j.finish(&path, &late, |_, _| Ok(()), |_| Ok(late.clone()))
                .is_err()
        );
        assert!(path.exists());
        fs::remove_file(path).unwrap();
    }
    #[test]
    fn proxy_journal_checks_external_changes() {
        let original = State::read().unwrap();
        let j = Journal {
            original,
            owned: State::for_port(18921),
        };
        let mut partial = j.original.clone();
        partial.values[0] = j.owned.values[0].clone();
        assert!(j.restorable(&partial));
        partial.values[2] = "https://example.org/external.pac".into();
        assert!(!j.restorable(&partial));
        assert!(j.original == State::read().unwrap());
    }
}
