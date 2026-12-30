use windows_sys::Win32::System::ProcessStatus::K32QueryWorkingSet;

static JOB: std::sync::OnceLock<Result<usize, u32>> = std::sync::OnceLock::new();
fn child_job() -> Result<usize, u32> {
    use windows_sys::Win32::{
        Foundation::{CloseHandle, GetLastError},
        System::JobObjects::*,
    };
    // SAFETY: no inherited handles, the struct is zero-initialized and its
    // size is passed explicitly. Windows closes this job at parent exit.
    unsafe {
        let job = CreateJobObjectW(std::ptr::null(), std::ptr::null());
        if job.is_null() {
            return Err(GetLastError());
        }
        let mut limits: JOBOBJECT_EXTENDED_LIMIT_INFORMATION = std::mem::zeroed();
        limits.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
        if SetInformationJobObject(
            job,
            JobObjectExtendedLimitInformation,
            (&limits as *const JOBOBJECT_EXTENDED_LIMIT_INFORMATION).cast(),
            std::mem::size_of_val(&limits) as u32,
        ) == 0
        {
            let error = GetLastError();
            CloseHandle(job);
            return Err(error);
        }
        Ok(job as usize)
    }
}
pub(crate) fn job_handle() -> Result<usize, u32> {
    *JOB.get_or_init(child_job)
}
/// Only children started by this Rain instance enter its private Windows job.
/// Normal cleanup still kills/waits each child; the job also covers crash/exit
/// while a connection worker or a cancellable curl request is still finishing.
pub fn track_handle(handle: windows_sys::Win32::Foundation::HANDLE) -> Result<(), u32> {
    use windows_sys::Win32::System::JobObjects::AssignProcessToJobObject;

    match job_handle() {
        Ok(job) => unsafe {
            if AssignProcessToJobObject(job as _, handle) != 0 {
                Ok(())
            } else {
                Err(windows_sys::Win32::Foundation::GetLastError())
            }
        },
        Err(e) => Err(e),
    }
}
pub fn track_child(child: &mut std::process::Child) -> Result<(), String> {
    use std::os::windows::io::AsRawHandle;
    let result = track_handle(child.as_raw_handle());
    if let Err(code) = result {
        if child.try_wait().is_ok_and(|status| status.is_some()) {
            return Ok(());
        }
        let _ = child.kill();
        let _ = child.wait();
        return Err(format!("无法建立内核退出保护（{code}）"));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    #[test]
    fn private_job_terminates_only_its_child() {
        use std::{
            os::windows::{io::AsRawHandle, process::CommandExt},
            process::{Command, Stdio},
            time::{Duration, Instant},
        };
        use windows_sys::Win32::{
            Foundation::CloseHandle, System::JobObjects::AssignProcessToJobObject,
        };
        // Both local children wait for EOF. Only one belongs to this job.
        let idle = || {
            let root = std::env::var_os("SystemRoot").unwrap();
            Command::new(std::path::PathBuf::from(root).join("System32/sort.exe"))
                .creation_flags(0x08000000)
                .stdin(Stdio::piped())
                .stdout(Stdio::null())
                .stderr(Stdio::null())
                .spawn()
                .unwrap()
        };
        let mut control = idle();
        let mut child = idle();
        let job = super::child_job().unwrap();
        let assigned = unsafe { AssignProcessToJobObject(job as _, child.as_raw_handle()) };
        unsafe {
            CloseHandle(job as _);
        }
        if assigned == 0 {
            let _ = child.kill();
            let _ = child.wait();
            panic!("test job assignment failed");
        }
        let start = Instant::now();
        while child.try_wait().unwrap().is_none() {
            if start.elapsed() > Duration::from_secs(2) {
                let _ = child.kill();
                let _ = child.wait();
                panic!("job close did not terminate its child");
            }
            std::thread::sleep(Duration::from_millis(10));
        }
        assert!(control.try_wait().unwrap().is_none());
        drop(control.stdin.take());
        assert!(control.wait().unwrap().success());
    }
}
pub fn animations_enabled() -> bool {
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        SPI_GETCLIENTAREAANIMATION, SystemParametersInfoW,
    };
    let mut enabled = 1_i32;
    // SAFETY: SPI_GETCLIENTAREAANIMATION writes a single BOOL and changes no setting.
    unsafe {
        SystemParametersInfoW(
            SPI_GETCLIENTAREAANIMATION,
            0,
            (&mut enabled as *mut i32).cast(),
            0,
        );
    }
    enabled != 0
}
// winit extends the client area across the frame and handles the monitor's
// work area on maximize. Give Windows only the move/resize hit tests so
// drag-to-snap, double-click and border cursors keep their native behaviour.
fn frame_hit(size: egui::Vec2, pt: egui::Pos2, maximized: bool) -> u32 {
    use windows_sys::Win32::UI::WindowsAndMessaging::*;
    let rect = egui::Rect::from_min_size(egui::Pos2::ZERO, size);
    if !maximized {
        let l = pt.x < 6.;
        let r = pt.x >= size.x - 6.;
        let t = pt.y < 4.;
        let b = pt.y >= size.y - 6.;
        match (l, r, t, b) {
            (true, _, true, _) => return HTTOPLEFT,
            (_, true, true, _) => return HTTOPRIGHT,
            (true, _, _, true) => return HTBOTTOMLEFT,
            (_, true, _, true) => return HTBOTTOMRIGHT,
            (true, _, _, _) => return HTLEFT,
            (_, true, _, _) => return HTRIGHT,
            (_, _, true, _) => return HTTOP,
            (_, _, _, true) => return HTBOTTOM,
            _ => {}
        }
    }
    if pt.y < crate::layout::CAPTION
        && !crate::layout::window_buttons(rect)
            .iter()
            .any(|r| r.contains(pt))
    {
        return HTCAPTION;
    }
    HTCLIENT
}
unsafe extern "system" fn frame_proc(
    hwnd: windows_sys::Win32::Foundation::HWND,
    msg: u32,
    w: usize,
    l: isize,
    id: usize,
    scale_bits: usize,
) -> isize {
    use windows_sys::Win32::{
        Foundation::{POINT, RECT},
        Graphics::Gdi::ScreenToClient,
        UI::{
            Shell::{DefSubclassProc, RemoveWindowSubclass},
            WindowsAndMessaging::*,
        },
    };
    // SAFETY: HWND is valid through WM_NCDESTROY. No application pointer is
    // retained; the subclass data is just the current physical pixel scale.
    unsafe {
        if msg == WM_NCHITTEST {
            let mut pt = POINT {
                x: l as i16 as i32,
                y: (l >> 16) as i16 as i32,
            };
            let mut bounds: RECT = std::mem::zeroed();
            if ScreenToClient(hwnd, &mut pt) != 0 && GetClientRect(hwnd, &mut bounds) != 0 {
                let scale = f32::from_bits(scale_bits as u32);
                return frame_hit(
                    egui::vec2(bounds.right as f32, bounds.bottom as f32) / scale,
                    egui::pos2(pt.x as f32 / scale, pt.y as f32 / scale),
                    IsZoomed(hwnd) != 0,
                ) as isize;
            }
        } else if msg == WM_NCDESTROY {
            RemoveWindowSubclass(hwnd, Some(frame_proc), id);
        }
        DefSubclassProc(hwnd, msg, w, l)
    }
}
pub fn style_frame(frame: &eframe::Frame, scale: f32) -> bool {
    use raw_window_handle::{HasWindowHandle, RawWindowHandle};
    use windows_sys::Win32::Graphics::Dwm::*;
    let Ok(handle) = frame.window_handle() else {
        return false;
    };
    let RawWindowHandle::Win32(handle) = handle.as_raw() else {
        return false;
    };
    // SAFETY: installed on the UI thread, alongside (not instead of) the tray.
    if unsafe {
        windows_sys::Win32::UI::Shell::SetWindowSubclass(
            handle.hwnd.get() as _,
            Some(frame_proc),
            2,
            scale.to_bits() as usize,
        )
    } == 0
    {
        return false;
    }
    for (attr, value) in [
        (DWMWA_USE_IMMERSIVE_DARK_MODE, 1u32),
        (DWMWA_BORDER_COLOR, DWMWA_COLOR_NONE),
        (DWMWA_WINDOW_CORNER_PREFERENCE, DWMWCP_ROUND as u32),
    ] {
        // SAFETY: the window handle is borrowed from this live frame; each
        // of these DWM attributes accepts a single 32-bit value.
        unsafe {
            DwmSetWindowAttribute(
                handle.hwnd.get() as _,
                attr as u32,
                (&value as *const u32).cast(),
                size_of::<u32>() as u32,
            );
        }
    }
    true
}
pub fn private_memory() -> Option<f32> {
    use windows_sys::Win32::{
        Foundation::CloseHandle,
        System::{JobObjects::*, Threading::*},
    };
    let mut total = unsafe { query_private_working_set_mb(GetCurrentProcess())? };
    if let Some(Ok(job)) = JOB.get() {
        #[repr(C)]
        struct Ids {
            assigned: u32,
            returned: u32,
            pids: [usize; 64],
        }
        let mut list = Ids {
            assigned: 0,
            returned: 0,
            pids: [0; 64],
        };
        unsafe {
            if QueryInformationJobObject(
                *job as _,
                JobObjectBasicProcessIdList,
                (&mut list as *mut Ids).cast(),
                size_of::<Ids>() as u32,
                std::ptr::null_mut(),
            ) == 0
            {
                return None;
            }
            for &id in list.pids.iter().take(list.returned as usize) {
                let h = OpenProcess(PROCESS_QUERY_INFORMATION | PROCESS_VM_READ, 0, id as u32);
                if !h.is_null() {
                    let mut owned = 0;
                    if IsProcessInJob(h, *job as _, &mut owned) != 0 && owned != 0 {
                        total += query_private_working_set_mb(h).unwrap_or_default();
                    }
                    CloseHandle(h);
                }
            }
        }
    }
    Some(total)
}
unsafe fn query_private_working_set_mb(
    proc: windows_sys::Win32::Foundation::HANDLE,
) -> Option<f32> {
    use windows_sys::Win32::System::ProcessStatus::{
        K32GetProcessMemoryInfo, PROCESS_MEMORY_COUNTERS_EX2,
    };
    // Read private resident bytes, not PrivateUsage (commit). Older Windows
    // versions may only fill the EX prefix, so keep the page walk as fallback.
    let mut info: PROCESS_MEMORY_COUNTERS_EX2 = unsafe { std::mem::zeroed() };
    let size = size_of::<PROCESS_MEMORY_COUNTERS_EX2>() as u32;
    info.cb = size;
    info.PrivateWorkingSetSize = usize::MAX;
    if unsafe {
        K32GetProcessMemoryInfo(
            proc,
            (&mut info as *mut PROCESS_MEMORY_COUNTERS_EX2).cast(),
            size,
        )
    } != 0
        && info.cb == size
        && info.PrivateWorkingSetSize <= info.WorkingSetSize
        && (info.PrivateWorkingSetSize != 0 || info.WorkingSetSize == 0)
    {
        return Some(info.PrivateWorkingSetSize as f32 / (1024. * 1024.));
    }
    // PSAPI_WORKING_SET_INFORMATION starts with usize NumberOfEntries followed by usize[N] blocks.
    // On 64-bit Windows, bit 8 (0x100) of each PSAPI_WORKING_SET_BLOCK is `Shared`.
    let mut cap: usize = 65536;
    for _ in 0..3 {
        let mut buf = vec![0usize; cap + 1];
        let bytes = (buf.len() * std::mem::size_of::<usize>()) as u32;
        let ok = unsafe { K32QueryWorkingSet(proc, buf.as_mut_ptr() as *mut _, bytes) };
        let count = buf[0];
        if ok != 0 {
            let n = count.min(cap);
            let mut private_pages: usize = 0;
            for &entry in &buf[1..=n] {
                // Bit 8 = Shared flag in PSAPI_WORKING_SET_BLOCK
                if (entry & (1usize << 8)) == 0 {
                    private_pages += 1;
                }
            }
            return Some((private_pages * 4096) as f32 / (1024.0 * 1024.0));
        }
        if count > cap && count < 4_000_000 {
            cap = count + 4096;
        } else {
            break;
        }
    }
    None
}
