//! Launch a Rain kernel with stdin and our private kill-on-close Job attached
//! in CreateProcess itself. There is no unprotected child, even if Rain is
//! terminated before CreateProcess returns. The network owner stays separate.
use std::{
    fs::{File, OpenOptions},
    io::{self, Write},
    os::windows::{
        ffi::OsStrExt,
        io::{AsRawHandle, FromRawHandle, OwnedHandle},
        process::ExitStatusExt,
    },
    path::Path,
    process::ExitStatus,
    ptr::{null, null_mut},
    sync::atomic::{AtomicBool, Ordering},
    time::{Duration, Instant},
};
use windows_sys::Win32::{
    Foundation::*,
    System::{Pipes::CreatePipe, Threading::*},
};

/// One deadline covers validation, startup and probing of a candidate.
#[derive(Clone, Copy, Default)]
pub(crate) struct LaunchLimit<'a> {
    pub stop: Option<&'a AtomicBool>,
    pub until: Option<Instant>,
}
impl LaunchLimit<'_> {
    pub fn remaining(self, max: Duration) -> Duration {
        self.until.map_or(max, |t| {
            t.saturating_duration_since(Instant::now()).min(max)
        })
    }

    pub fn stopped(self) -> bool {
        self.stop.is_some_and(|s| s.load(Ordering::Acquire))
            || self
                .until
                .is_some_and(|deadline| Instant::now() >= deadline)
    }
}
struct Attributes(Vec<usize>);
impl Attributes {
    fn new() -> io::Result<Self> {
        unsafe {
            let mut bytes = 0;
            InitializeProcThreadAttributeList(null_mut(), 2, 0, &mut bytes);
            if bytes == 0 {
                return Err(io::Error::last_os_error());
            }
            let mut storage = vec![0usize; bytes.div_ceil(size_of::<usize>())];
            if InitializeProcThreadAttributeList(storage.as_mut_ptr().cast(), 2, 0, &mut bytes) == 0
            {
                return Err(io::Error::last_os_error());
            }
            Ok(Self(storage))
        }
    }
    fn ptr(&mut self) -> LPPROC_THREAD_ATTRIBUTE_LIST {
        self.0.as_mut_ptr().cast()
    }
}
impl Drop for Attributes {
    fn drop(&mut self) {
        unsafe {
            DeleteProcThreadAttributeList(self.ptr());
        }
    }
}

pub(crate) struct KernelProcess {
    handle: OwnedHandle,
    pid: u32,
}
impl KernelProcess {
    pub fn start(
        engine: crate::engine::Engine,
        check: bool,
        bridge: bool,
        cfg: &serde_json::Value,
        stop: Option<&AtomicBool>,
        output: Option<File>,
    ) -> io::Result<Self> {
        Self::start_limited(
            engine,
            check,
            bridge,
            cfg,
            LaunchLimit { stop, until: None },
            output,
        )
    }
    /// The only arguments are fixed switches selected below. Configuration
    /// (including node metadata) never appears in argv or a temporary file.
    pub fn start_limited(
        engine: crate::engine::Engine,
        check: bool,
        bridge: bool,
        cfg: &serde_json::Value,
        limit: LaunchLimit<'_>,
        output: Option<File>,
    ) -> io::Result<Self> {
        Self::launch(
            &crate::core::binary(engine.file()),
            Self::arguments(engine, check),
            bridge,
            cfg,
            limit,
            output,
        )
    }
    /// A pending update can only be checked. It never listens or takes over routes.
    pub(crate) fn check_staged(
        engine: crate::engine::Engine,
        exe: &Path,
        cfg: &serde_json::Value,
        limit: LaunchLimit<'_>,
    ) -> io::Result<Self> {
        Self::launch(exe, Self::arguments(engine, true), false, cfg, limit, None)
    }
    fn arguments(engine: crate::engine::Engine, check: bool) -> &'static str {
        use crate::engine::Engine;
        match (engine, check) {
            (Engine::Xray, true) => "run -test -config stdin:",
            (Engine::Xray, false) => "run -config stdin:",
            (Engine::SingBox, true) => "check -c stdin",
            (Engine::SingBox, false) => "run -c stdin",
        }
    }
    fn launch(
        exe: &Path,
        suffix: &str,
        bridge: bool,
        cfg: &serde_json::Value,
        limit: LaunchLimit<'_>,
        output: Option<File>,
    ) -> io::Result<Self> {
        let cwd = exe.parent().ok_or(io::ErrorKind::InvalidInput)?;
        let bytes = serde_json::to_vec(cfg)?;
        if limit.stopped() {
            return Err(io::ErrorKind::Interrupted.into());
        }
        let output = match output {
            Some(f) => f,
            None => OpenOptions::new().write(true).open("NUL")?,
        };
        let (reader, mut writer) = unsafe {
            let (mut r, mut w) = (null_mut(), null_mut());
            if CreatePipe(&mut r, &mut w, null(), 65536) == 0 {
                return Err(io::Error::last_os_error());
            }
            (OwnedHandle::from_raw_handle(r), File::from_raw_handle(w))
        };
        let mut child = Self::create(exe, cwd, suffix, bridge, reader, output)?;
        // Keep the usual small configuration fast. A larger configuration
        // must stay cancellable even if an unhealthy kernel never reads it.
        if bytes.len() <= 4096 {
            writer.write_all(&bytes)?;
        } else {
            std::thread::scope(|scope| -> io::Result<()> {
                let task = std::thread::Builder::new()
                    .spawn_scoped(scope, move || writer.write_all(&bytes))?;
                let start = Instant::now();
                while !task.is_finished() {
                    if limit.stopped() || start.elapsed() >= Duration::from_secs(6) {
                        child.kill()?;
                        break;
                    }
                    std::thread::sleep(Duration::from_millis(5));
                }
                task.join()
                    .map_err(|_| io::Error::other("内核配置写入异常"))?
            })?;
        }
        Ok(child)
    }
    fn create(
        exe: &Path,
        cwd: &Path,
        suffix: &str,
        bridge: bool,
        reader: OwnedHandle,
        output: File,
    ) -> io::Result<Self> {
        let path: Vec<_> = exe.as_os_str().encode_wide().chain([0]).collect();
        let dir: Vec<_> = cwd.as_os_str().encode_wide().chain([0]).collect();
        let mut cmd: Vec<_> = "\""
            .encode_utf16()
            .chain(exe.as_os_str().encode_wide())
            .chain("\" ".encode_utf16())
            .chain(suffix.encode_utf16())
            .chain([0])
            .collect();
        let handles = [reader.as_raw_handle(), output.as_raw_handle()];
        let jobs =
            [crate::win32::job_handle().map_err(|n| io::Error::from_raw_os_error(n as i32))?];
        let mut attrs = Attributes::new()?;
        // SAFETY: arrays, handles, command line and attribute storage live
        // until after CreateProcess. Only the read end and output are inherited.
        // In particular the child cannot keep the owner's control pipe open.
        unsafe {
            for &h in &handles {
                if SetHandleInformation(h, HANDLE_FLAG_INHERIT, HANDLE_FLAG_INHERIT) == 0 {
                    return Err(io::Error::last_os_error());
                }
            }
            for (key, data, len) in [
                (
                    PROC_THREAD_ATTRIBUTE_JOB_LIST,
                    jobs.as_ptr().cast(),
                    size_of_val(&jobs),
                ),
                (
                    PROC_THREAD_ATTRIBUTE_HANDLE_LIST,
                    handles.as_ptr().cast(),
                    size_of_val(&handles),
                ),
            ] {
                if UpdateProcThreadAttribute(
                    attrs.ptr(),
                    0,
                    key as usize,
                    data,
                    len,
                    null_mut(),
                    null(),
                ) == 0
                {
                    return Err(io::Error::last_os_error());
                }
            }
            let mut startup: STARTUPINFOEXW = std::mem::zeroed();
            startup.StartupInfo.cb = size_of::<STARTUPINFOEXW>() as u32;
            startup.StartupInfo.dwFlags = STARTF_USESHOWWINDOW | STARTF_USESTDHANDLES;
            startup.StartupInfo.wShowWindow = 0;
            startup.StartupInfo.hStdInput = handles[0];
            startup.StartupInfo.hStdOutput = handles[1];
            startup.StartupInfo.hStdError = handles[1];
            startup.lpAttributeList = attrs.ptr();
            let mut info: PROCESS_INFORMATION = std::mem::zeroed();
            let flags = if bridge {
                CREATE_NEW_PROCESS_GROUP
            } else {
                CREATE_NO_WINDOW
            };
            if CreateProcessW(
                path.as_ptr(),
                cmd.as_mut_ptr(),
                null(),
                null(),
                1,
                flags | EXTENDED_STARTUPINFO_PRESENT,
                null(),
                dir.as_ptr(),
                &startup.StartupInfo,
                &mut info,
            ) == 0
            {
                return Err(io::Error::last_os_error());
            }
            CloseHandle(info.hThread);
            Ok(Self {
                handle: OwnedHandle::from_raw_handle(info.hProcess),
                pid: info.dwProcessId,
            })
        }
    }
    pub fn raw(&self) -> HANDLE {
        self.handle.as_raw_handle()
    }
    pub fn id(&self) -> u32 {
        self.pid
    }
    pub fn try_wait(&self) -> io::Result<Option<ExitStatus>> {
        unsafe {
            match WaitForSingleObject(self.raw(), 0) {
                WAIT_OBJECT_0 => {
                    let mut code = 0;
                    if GetExitCodeProcess(self.raw(), &mut code) == 0 {
                        return Err(io::Error::last_os_error());
                    }
                    Ok(Some(ExitStatus::from_raw(code)))
                }
                WAIT_TIMEOUT => Ok(None),
                _ => Err(io::Error::last_os_error()),
            }
        }
    }
    pub fn kill(&mut self) -> io::Result<()> {
        if unsafe { TerminateProcess(self.raw(), 1) } == 0 && self.try_wait()?.is_none() {
            return Err(io::Error::last_os_error());
        }
        Ok(())
    }
}
impl Drop for KernelProcess {
    fn drop(&mut self) {
        if !matches!(self.try_wait(), Ok(Some(_))) {
            let _ = self.kill();
            unsafe {
                WaitForSingleObject(self.raw(), 1500);
            }
        }
    }
}
