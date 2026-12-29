use crate::ws_client::ComputeRuntime;
use std::sync::Arc;
use tracing::info;

/// Returns whether a desktop tray icon should be started for the given environment.
/// On headless Linux (neither `DISPLAY` nor `WAYLAND_DISPLAY` set), silently returns `false`.
pub fn should_start_tray_for_env(
    is_windows: bool,
    display: Option<&str>,
    wayland_display: Option<&str>,
) -> bool {
    if is_windows {
        return true;
    }
    let has_x11 = display.map(|s| !s.trim().is_empty()).unwrap_or(false);
    let has_wayland = wayland_display.map(|s| !s.trim().is_empty()).unwrap_or(false);
    has_x11 || has_wayland
}

pub fn should_start_tray() -> bool {
    let display = std::env::var("DISPLAY").ok();
    let wayland = std::env::var("WAYLAND_DISPLAY").ok();
    should_start_tray_for_env(cfg!(windows), display.as_deref(), wayland.as_deref())
}

pub fn maybe_start_tray(rt: Arc<ComputeRuntime>, gui_port: u16) -> bool {
    if !should_start_tray() {
        return false;
    }

    #[cfg(windows)]
    {
        std::thread::spawn(move || {
            run_windows_tray(rt, gui_port);
        });
        return true;
    }

    #[cfg(not(windows))]
    {
        let _ = rt;
        info!(
            port = gui_port,
            "desktop session detected; local compute GUI available on 127.0.0.1:{}",
            gui_port
        );
        true
    }
}

#[cfg(windows)]
fn run_windows_tray(rt: Arc<ComputeRuntime>, gui_port: u16) {
    use std::ffi::OsStr;
    use std::os::windows::ffi::OsStrExt;
    use windows_sys::Win32::Foundation::{HWND, LPARAM, LRESULT, POINT, WPARAM};
    use windows_sys::Win32::System::LibraryLoader::GetModuleHandleW;
    use windows_sys::Win32::UI::Shell::{
        Shell_NotifyIconW, NIF_ICON, NIF_MESSAGE, NIF_TIP, NIM_ADD, NIM_DELETE, NOTIFYICONDATAW,
    };
    use windows_sys::Win32::UI::WindowsAndMessaging::{
        AppendMenuW, CreatePopupMenu, CreateWindowExW, DefWindowProcW, DestroyMenu, DestroyWindow,
        DispatchMessageW, GetCursorPos, GetMessageW, LoadIconW, PostQuitMessage, RegisterClassW,
        SetForegroundWindow, TrackPopupMenu, TranslateMessage, IDI_APPLICATION, MF_STRING, MSG,
        TPM_RETURNCMD, TPM_RIGHTBUTTON, WM_DESTROY, WM_LBUTTONDBLCLK, WM_RBUTTONUP, WM_USER,
        WNDCLASSW,
    };

    const WM_TRAY_ICON: u32 = WM_USER + 1;
    const CMD_OPEN_GUI: usize = 1001;
    const CMD_TOGGLE_PAUSE: usize = 1002;
    const CMD_OPEN_DATA: usize = 1003;
    const CMD_QUIT: usize = 1004;
    const CMD_CHECK_UPDATE: usize = 1005;

    fn open_url_hidden(url: &str) {
        use windows_sys::Win32::UI::Shell::ShellExecuteW;
        use windows_sys::Win32::UI::WindowsAndMessaging::SW_SHOWNORMAL;
        let op = to_wide("open");
        let target = to_wide(url);
        unsafe {
            ShellExecuteW(
                0,
                op.as_ptr(),
                target.as_ptr(),
                std::ptr::null(),
                std::ptr::null(),
                SW_SHOWNORMAL,
            );
        }
    }

    static TRAY_CTX: std::sync::OnceLock<(Arc<ComputeRuntime>, u16)> = std::sync::OnceLock::new();

    fn to_wide(s: &str) -> Vec<u16> {
        OsStr::new(s).encode_wide().chain(std::iter::once(0)).collect()
    }

    unsafe extern "system" fn wnd_proc(
        hwnd: HWND,
        msg: u32,
        wparam: WPARAM,
        lparam: LPARAM,
    ) -> LRESULT {
        match msg {
            WM_TRAY_ICON => {
                let ev = lparam as u32;
                if ev == WM_LBUTTONDBLCLK {
                    if let Some((ref rt, port)) = TRAY_CTX.get() {
                        let tok = rt.cfg.blocking_read().gui_token.clone();
                        let url = format!("http://127.0.0.1:{}/?token={}", port, tok);
                        open_url_hidden(&url);
                    }
                    return 0;
                }
                if ev == WM_RBUTTONUP {
                    let menu = CreatePopupMenu();
                    let open_lbl = to_wide("Open Local Web GUI");
                    let paused = TRAY_CTX
                        .get()
                        .map(|(rt, _)| rt.cfg.blocking_read().paused)
                        .unwrap_or(false);
                    let pause_lbl = to_wide(if paused {
                        "Resume Accepting Jobs"
                    } else {
                        "Pause Accepting Jobs"
                    });
                    let data_lbl = to_wide("Open Data Directory");
                    let update_lbl = to_wide("Check for Updates");
                    let quit_lbl = to_wide("Quit");

                    AppendMenuW(menu, MF_STRING, CMD_OPEN_GUI, open_lbl.as_ptr());
                    AppendMenuW(menu, MF_STRING, CMD_TOGGLE_PAUSE, pause_lbl.as_ptr());
                    AppendMenuW(menu, MF_STRING, CMD_OPEN_DATA, data_lbl.as_ptr());
                    AppendMenuW(menu, MF_STRING, CMD_CHECK_UPDATE, update_lbl.as_ptr());
                    AppendMenuW(menu, MF_STRING, CMD_QUIT, quit_lbl.as_ptr());

                    let mut pt = POINT { x: 0, y: 0 };
                    GetCursorPos(&mut pt);
                    SetForegroundWindow(hwnd);
                    let cmd = TrackPopupMenu(
                        menu,
                        TPM_RETURNCMD | TPM_RIGHTBUTTON,
                        pt.x,
                        pt.y,
                        0,
                        hwnd,
                        std::ptr::null(),
                    ) as usize;
                    DestroyMenu(menu);

                    if let Some((ref rt, port)) = TRAY_CTX.get() {
                        match cmd {
                            CMD_OPEN_GUI => {
                                let tok = rt.cfg.blocking_read().gui_token.clone();
                                let url = format!("http://127.0.0.1:{}/?token={}", port, tok);
                                open_url_hidden(&url);
                            }
                            CMD_CHECK_UPDATE => {
                                let tok = rt.cfg.blocking_read().gui_token.clone();
                                let url = format!("http://127.0.0.1:{}/?token={}#updates", port, tok);
                                open_url_hidden(&url);
                            }
                            CMD_TOGGLE_PAUSE => {
                                let rt_c = rt.clone();
                                let next = !paused;
                                std::thread::spawn(move || {
                                    if let Ok(handle) = tokio::runtime::Handle::try_current() {
                                        let _ = handle.block_on(rt_c.set_paused(next));
                                    } else if let Ok(r) = tokio::runtime::Runtime::new() {
                                        let _ = r.block_on(rt_c.set_paused(next));
                                    }
                                });
                            }
                            CMD_OPEN_DATA => {
                                let dir = rt.cfg.blocking_read().data_root.clone();
                                let _ = std::process::Command::new("explorer.exe").arg(dir).spawn();
                            }
                            CMD_QUIT => {
                                DestroyWindow(hwnd);
                                std::process::exit(0);
                            }
                            _ => {}
                        }
                    }
                    return 0;
                }
            }
            WM_DESTROY => {
                PostQuitMessage(0);
                return 0;
            }
            _ => {}
        }
        DefWindowProcW(hwnd, msg, wparam, lparam)
    }

    unsafe {
        let _ = TRAY_CTX.set((rt, gui_port));
        let hinst = GetModuleHandleW(std::ptr::null());
        let cls_name = to_wide("InfoFlowComputeTrayClass");
        let wc = WNDCLASSW {
            style: 0,
            lpfnWndProc: Some(wnd_proc),
            cbClsExtra: 0,
            cbWndExtra: 0,
            hInstance: hinst,
            hIcon: LoadIconW(0, IDI_APPLICATION),
            hCursor: 0,
            hbrBackground: 0,
            lpszMenuName: std::ptr::null(),
            lpszClassName: cls_name.as_ptr(),
        };
        RegisterClassW(&wc);
        let title = to_wide("InfoFlow Compute Node");
        let hwnd = CreateWindowExW(
            0,
            cls_name.as_ptr(),
            title.as_ptr(),
            0,
            0,
            0,
            0,
            0,
            0,
            0,
            hinst,
            std::ptr::null(),
        );
        if hwnd == 0 {
            return;
        }

        let mut nid: NOTIFYICONDATAW = std::mem::zeroed();
        nid.cbSize = std::mem::size_of::<NOTIFYICONDATAW>() as u32;
        nid.hWnd = hwnd;
        nid.uID = 1;
        nid.uFlags = NIF_MESSAGE | NIF_ICON | NIF_TIP;
        nid.uCallbackMessage = WM_TRAY_ICON;
        nid.hIcon = LoadIconW(0, IDI_APPLICATION);
        let tip_str = format!("InfoFlow Compute v{}", crate::config::AGENT_VERSION);
        let tip = to_wide(&tip_str);
        let copy_len = tip.len().min(nid.szTip.len());
        nid.szTip[..copy_len].copy_from_slice(&tip[..copy_len]);

        Shell_NotifyIconW(NIM_ADD, &nid);
        info!(port = gui_port, "Windows system tray icon started");

        let mut msg: MSG = std::mem::zeroed();
        while GetMessageW(&mut msg, 0, 0, 0) > 0 {
            TranslateMessage(&msg);
            DispatchMessageW(&msg);
        }
        Shell_NotifyIconW(NIM_DELETE, &nid);
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn skips_tray_on_headless_linux() {
        assert!(!should_start_tray_for_env(false, None, None));
        assert!(!should_start_tray_for_env(false, Some(""), Some("   ")));
        assert!(should_start_tray_for_env(false, Some(":0"), None));
        assert!(should_start_tray_for_env(false, None, Some("wayland-0")));
        assert!(should_start_tray_for_env(true, None, None));
    }
}
