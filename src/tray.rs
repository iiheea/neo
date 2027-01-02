//! Native tray menu, anchored to the cursor.
use std::{
    ptr::null,
    sync::atomic::{AtomicBool, Ordering},
};
use windows_sys::Win32::{
    Foundation::*,
    System::{LibraryLoader::GetModuleHandleW, Threading::*},
    UI::{Shell::*, WindowsAndMessaging::*},
};
const MSG: u32 = WM_APP + 0x352;
const SHOW: u32 = MSG + 1;
static QUIT: AtomicBool = AtomicBool::new(false);
fn wide(s: &str) -> Vec<u16> {
    s.encode_utf16().chain([0]).collect()
}
fn icon(hwnd: HWND, op: u32) -> bool {
    unsafe {
        let mut n: NOTIFYICONDATAW = std::mem::zeroed();
        n.cbSize = size_of::<NOTIFYICONDATAW>() as u32;
        n.uID = 1;
        n.hWnd = hwnd;
        n.uCallbackMessage = MSG;
        n.uFlags = NIF_ICON | NIF_TIP | NIF_MESSAGE;
        n.hIcon = LoadIconW(GetModuleHandleW(null()), 1usize as _);
        n.szTip[..5].copy_from_slice(&wide("Rain"));
        Shell_NotifyIconW(op, &n) != 0
    }
}
unsafe extern "system" fn procedure(
    hwnd: HWND,
    msg: u32,
    w: usize,
    l: isize,
    _: usize,
    recreate: usize,
) -> isize {
    unsafe {
        if recreate != 0 && msg == recreate as u32 {
            icon(hwnd, NIM_ADD);
            return 0;
        }
        if msg == SHOW {
            if IsIconic(hwnd) != 0 {
                ShowWindow(hwnd, SW_RESTORE);
            } else {
                ShowWindow(hwnd, SW_SHOW);
            }
            SetForegroundWindow(hwnd);
            return 0;
        }
        if msg == MSG {
            match l as u32 {
                WM_LBUTTONUP => {
                    PostMessageW(hwnd, SHOW, 0, 0);
                }
                WM_RBUTTONUP => {
                    let menu = CreatePopupMenu();
                    if menu.is_null() {
                        return 0;
                    }
                    AppendMenuW(menu, MF_STRING, 1, wide("打开软件").as_ptr());
                    AppendMenuW(menu, MF_STRING, 3, wide("断开并恢复网络").as_ptr());
                    AppendMenuW(menu, MF_STRING, 2, wide("退出软件").as_ptr());
                    let mut pt: POINT = std::mem::zeroed();
                    GetCursorPos(&mut pt);
                    SetForegroundWindow(hwnd);
                    let chosen = TrackPopupMenu(
                        menu,
                        TPM_RETURNCMD | TPM_NONOTIFY | TPM_RIGHTBUTTON,
                        pt.x,
                        pt.y,
                        0,
                        hwnd,
                        null(),
                    );
                    DestroyMenu(menu);
                    PostMessageW(hwnd, WM_NULL, 0, 0);
                    match chosen {
                        1 => {
                            PostMessageW(hwnd, SHOW, 0, 0);
                        }
                        2 => {
                            QUIT.store(true, Ordering::Release);
                            ShowWindow(hwnd, SW_SHOWNA);
                            PostMessageW(hwnd, WM_CLOSE, 0, 0);
                        }
                        3 => {
                            let path = crate::parser::isolated_data_path()
                                .with_file_name("system-proxy.json");
                            std::thread::spawn(move || crate::recovery::command(&path, false));
                            PostMessageW(hwnd, WM_NULL, 0, 0);
                        }
                        _ => {}
                    }
                }
                _ => {}
            }
            return 0;
        }
        if msg == WM_NCDESTROY {
            icon(hwnd, NIM_DELETE);
            RemoveWindowSubclass(hwnd, Some(procedure), 1);
        }
        DefSubclassProc(hwnd, msg, w, l)
    }
}

pub fn should_hide() -> bool {
    !QUIT.load(Ordering::Acquire)
}
pub fn quit() {
    QUIT.store(true, Ordering::Release)
}
pub fn isolated() -> bool {
    std::env::args_os().any(|a| a == "--data-dir")
}
pub struct Instance(HANDLE);
impl Drop for Instance {
    fn drop(&mut self) {
        unsafe {
            CloseHandle(self.0);
        }
    }
}
impl Instance {
    pub fn claim() -> Option<Self> {
        unsafe {
            let h = CreateMutexW(null(), 0, wide(r"Local\Rain-Native-Instance").as_ptr());
            if h.is_null() {
                return None;
            }
            if GetLastError() == ERROR_ALREADY_EXISTS {
                let window = FindWindowW(null(), wide("Rain").as_ptr());
                if !window.is_null()
                    && GetPropW(window, wide("Rain.instance.032").as_ptr()) as usize == 1
                {
                    PostMessageW(window, SHOW, 0, 0);
                }
                CloseHandle(h);
                return None;
            }
            Some(Self(h))
        }
    }
}
pub fn attach(frame: &eframe::Frame) -> bool {
    use raw_window_handle::{HasWindowHandle, RawWindowHandle};
    let Ok(handle) = frame.window_handle() else {
        return false;
    };
    let RawWindowHandle::Win32(handle) = handle.as_raw() else {
        return false;
    };
    unsafe {
        let h = handle.hwnd.get() as HWND;
        let restart = RegisterWindowMessageW(wide("TaskbarCreated").as_ptr());
        if SetWindowSubclass(h, Some(procedure), 1, restart as usize) == 0 {
            return false;
        }
        SetPropW(h, wide("Rain.instance.032").as_ptr(), 1usize as HANDLE);
        icon(h, NIM_ADD)
    }
}
