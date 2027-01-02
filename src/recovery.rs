//! A process-independent stop request, scoped to the profile. The GUI keeps
//! it latched until its old session and all deferred starts are cancelled.
//! The owner also listens directly, even when the renderer is unresponsive.
use sha2::{Digest, Sha256};
use std::{
    io,
    os::windows::io::{AsRawHandle, FromRawHandle, OwnedHandle},
    path::Path,
    ptr::null,
    time::{Duration, Instant},
};
use windows_sys::Win32::{
    Foundation::*,
    System::Threading::*,
    UI::WindowsAndMessaging::{MB_ICONINFORMATION, MB_ICONWARNING, MB_SETFOREGROUND, MessageBoxW},
};

fn name(path: &Path, kind: &str) -> Vec<u16> {
    let dir = path.parent().unwrap_or(path);
    let dir = dir
        .canonicalize()
        .or_else(|_| std::path::absolute(dir))
        .unwrap_or_else(|_| dir.to_owned());
    let dir = dir.to_string_lossy().replace('/', "\\").to_lowercase();
    let id = Sha256::digest(dir.trim_start_matches(r"\\?\").as_bytes());
    format!(r"Local\Rain-{kind}-{id:x}")
        .encode_utf16()
        .chain([0])
        .collect()
}

pub(crate) struct Signal(OwnedHandle);

impl Signal {
    fn create(path: &Path, kind: &str, exclusive: bool) -> io::Result<Self> {
        let key = name(path, kind);
        // SAFETY: a new, non-inheritable handle is owned solely by this object.
        unsafe {
            SetLastError(0);
            let h = CreateEventW(null(), 1, 0, key.as_ptr());
            if h.is_null() {
                return Err(io::Error::last_os_error());
            }
            let exists = GetLastError() == ERROR_ALREADY_EXISTS;
            let signal = Self(OwnedHandle::from_raw_handle(h));
            if exclusive && exists {
                return Err(io::ErrorKind::AlreadyExists.into());
            }
            Ok(signal)
        }
    }
    pub(crate) fn listen(path: &Path) -> io::Result<Self> {
        Self::create(path, "Disconnect", false)
    }
    pub(crate) fn owner(path: &Path) -> io::Result<Self> {
        Self::create(path, "NetworkOwner", true)
    }
    fn owner_present(path: &Path) -> io::Result<bool> {
        let key = name(path, "NetworkOwner");
        unsafe {
            let h = OpenEventW(EVENT_MODIFY_STATE, 0, key.as_ptr());
            if h.is_null() {
                let error = io::Error::last_os_error();
                return if error.kind() == io::ErrorKind::NotFound {
                    Ok(false)
                } else {
                    Err(error)
                };
            }
            CloseHandle(h);
        }
        Ok(true)
    }
    pub(crate) fn requested(&self) -> bool {
        self.wait(0)
    }
    pub(crate) fn wait(&self, millis: u32) -> bool {
        unsafe { WaitForSingleObject(self.0.as_raw_handle(), millis) != WAIT_TIMEOUT }
    }
    fn request(&self) -> io::Result<()> {
        if unsafe { SetEvent(self.0.as_raw_handle()) } == 0 {
            return Err(io::Error::last_os_error());
        }
        Ok(())
    }
    pub(crate) fn clear(&self) {
        unsafe {
            ResetEvent(self.0.as_raw_handle());
        }
    }
}

// A partial publish can fail before a Lease exists. Never infer that the
// journal was removed just because a helper exited successfully.
pub(crate) fn recover(path: &Path) -> io::Result<()> {
    let mut result = crate::proxy::recover(path);
    for delay in [80, 240, 600] {
        if result.is_ok() {
            break;
        }
        std::thread::sleep(Duration::from_millis(delay));
        result = crate::proxy::recover(path);
    }
    result
}

pub(crate) fn restore(path: &Path) -> io::Result<bool> {
    let stop = Signal::listen(path)?;
    stop.request()?;
    let start = Instant::now();
    let mut active = path.try_exists()? || path.with_extension("pending").try_exists()?;
    // The owner's marker outlives both the TUN bridge and the proxy lease.
    // Let it restore first. Never compete with a writer or kill a process.
    while Signal::owner_present(path)? {
        active = true;
        if start.elapsed() >= Duration::from_secs(12) {
            return Err(io::ErrorKind::TimedOut.into());
        }
        std::thread::sleep(Duration::from_millis(50));
    }
    recover(path)?;
    Ok(active)
}

pub(crate) fn owner_running(path: &Path) -> bool {
    Signal::owner_present(path).unwrap_or(true)
}

pub(crate) fn warn() {
    message_box(
        "Rain 无法确认网络已恢复。请稍后使用「Rain 恢复网络」重试，保留恢复记录。",
        false,
    );
}

fn message_box(message: &str, success: bool) {
    let flags = if success {
        MB_ICONINFORMATION
    } else {
        MB_ICONWARNING
    };
    let wide = |s: &str| s.encode_utf16().chain([0]).collect::<Vec<_>>();
    unsafe {
        MessageBoxW(
            std::ptr::null_mut(),
            wide(message).as_ptr(),
            wide("Rain · 恢复网络").as_ptr(),
            flags | MB_SETFOREGROUND,
        );
    }
}

pub(crate) fn command(path: &Path, quiet: bool) -> i32 {
    let (code, message) = match restore(path) {
        Ok(true) => (
            0,
            "已停止 Rain 网络接管并核对系统代理恢复记录。需要使用代理时，请重新连接。",
        ),
        Ok(false) => (0, "已请求 Rain 断开连接。未发现需要恢复的 Rain 网络设置。"),
        Err(_) => (
            1,
            "网络恢复尚未确认。请稍后以与 Rain 相同的权限重试，并检查 Windows 代理设置。请保留恢复记录。",
        ),
    };
    if !quiet {
        message_box(message, code == 0);
    }
    code
}
