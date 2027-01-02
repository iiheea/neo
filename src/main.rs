#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod app;
mod authority;
mod catalog_import;
#[cfg(test)]
mod check;
mod contrast;
mod core;
mod dialogs;
mod engine;
mod exits;
#[cfg(feature = "frame-trace")]
#[path = "../tools/frame_trace.rs"]
mod frame_trace;
mod geo;
mod glass;
mod gpu_fx;
#[cfg(test)]
mod guest_checks;
mod icons;
mod ingress;
mod kernel_process;
mod kernels;
mod layout;
mod logs;
mod migrate;
mod model;
mod motion;
mod net_guard;
mod network;
#[cfg(test)]
mod next_checks;
mod node_motion;
mod pages;
mod parser;
mod probes;
mod proxy;
mod recovery;
mod regions;
mod relay;
mod routing;
mod runtime;
mod scroll;
mod subscription;
#[cfg(test)]
mod switch_checks;
mod tray;
mod tun;
mod update;
mod wallpaper;
mod win32;
mod wireguard;

use eframe::egui_wgpu::{WgpuConfiguration, WgpuSetup, WgpuSetupCreateNew};
use egui::{FontData, FontDefinitions, FontFamily};
use std::sync::{Arc, OnceLock};

// egui retains font bytes for the life of its atlases. Borrow read-only Windows
// font pages instead of making a private copy of each entire TTC per face.
fn system_font(path: &'static str) -> Option<Arc<FontData>> {
    use std::fs::{File, OpenOptions};
    use std::os::windows::fs::OpenOptionsExt;
    type FontMap = (File, memmap2::Mmap);
    static FONTS: OnceLock<std::collections::HashMap<&'static str, FontMap>> = OnceLock::new();
    let maps = FONTS.get_or_init(|| {
        [
            r"C:\Windows\Fonts\msyh.ttc",
            r"C:\Windows\Fonts\msyhbd.ttc",
            r"C:\Windows\Fonts\SegUIVar.ttf",
            r"C:\Windows\Fonts\segoeui.ttf",
            r"C:\Windows\Fonts\CascadiaMono.ttf",
            r"C:\Windows\Fonts\consola.ttf",
            r"C:\Windows\Fonts\consolab.ttf",
            r"C:\Windows\Fonts\seguisb.ttf",
        ]
        .into_iter()
        .filter_map(|name| {
            // Deny writers while the immutable mapping lives. Allow replacement
            // by rename; the view still references the original file object.
            let file = OpenOptions::new()
                .read(true)
                .share_mode(1 | 4)
                .open(name)
                .ok()?;
            // SAFETY: fixed system font, opened without write sharing and kept
            // open in FONTS for the full lifetime of every borrowed slice.
            let map = unsafe { memmap2::Mmap::map(&file) }.ok()?;
            Some((name, (file, map)))
        })
        .collect()
    });
    if let Some((_, data)) = maps.get(path) {
        let mut face = FontData::from_static(data);
        // YaHei UI (the second face) has metrics intended for compact controls.
        // Some Windows editions have only one face in their CJK collection.
        if data.starts_with(b"ttcf")
            && data
                .get(8..12)
                .is_some_and(|bytes| u32::from_be_bytes(bytes.try_into().unwrap()) > 1)
        {
            face.index = 1;
        }
        return Some(Arc::new(face));
    }
    std::fs::read(path)
        .ok()
        .map(|bytes| Arc::new(FontData::from_owned(bytes)))
}

fn load_windows_fonts(ctx: &egui::Context) {
    let mut fonts = FontDefinitions::default();

    let cjk_candidates = [
        r"C:\Windows\Fonts\msyh.ttc",
        r"C:\Windows\Fonts\msyh.ttf",
        r"C:\Windows\Fonts\simhei.ttf",
    ];
    for path in cjk_candidates {
        if let Some(data) = system_font(path) {
            fonts.font_data.insert("win_cjk".to_owned(), data);
            fonts
                .families
                .entry(FontFamily::Proportional)
                .or_default()
                .insert(0, "win_cjk".to_owned());
            fonts
                .families
                .entry(FontFamily::Monospace)
                .or_default()
                .push("win_cjk".to_owned());
            break;
        }
    }

    let latin_candidates = [
        r"C:\Windows\Fonts\SegUIVar.ttf",
        r"C:\Windows\Fonts\segoeui.ttf",
    ];
    for path in latin_candidates {
        if let Some(data) = system_font(path) {
            fonts.font_data.insert("win_ui".to_owned(), data);
            fonts
                .families
                .entry(FontFamily::Proportional)
                .or_default()
                .insert(0, "win_ui".to_owned());
            break;
        }
    }

    let mono_candidates = [
        r"C:\Windows\Fonts\CascadiaMono.ttf",
        r"C:\Windows\Fonts\consola.ttf",
    ];
    for path in mono_candidates {
        if let Some(data) = system_font(path) {
            fonts.font_data.insert("win_mono".to_owned(), data);
            fonts
                .families
                .entry(FontFamily::Monospace)
                .or_default()
                .insert(0, "win_mono".to_owned());
            break;
        }
    }

    // Keep the regular font stack as fallback, including on machines without YaHei Bold.
    let mut strong = Vec::new();
    for (name, path) in [
        ("rain_semibold", r"C:\Windows\Fonts\seguisb.ttf"),
        ("rain_cjk_bold", r"C:\Windows\Fonts\msyhbd.ttc"),
    ] {
        if let Some(data) = system_font(path) {
            fonts.font_data.insert(name.into(), data);
            strong.push(name.to_owned());
        }
    }
    strong.extend(fonts.families[&FontFamily::Proportional].iter().cloned());
    fonts.families.insert(glass::semibold(13.).family, strong);
    let mut strong_mono = Vec::new();
    if let Some(data) = system_font(r"C:\Windows\Fonts\consolab.ttf") {
        fonts.font_data.insert("rain_mono_bold".into(), data);
        strong_mono.push("rain_mono_bold".to_owned());
    }
    if fonts.font_data.contains_key("rain_cjk_bold") {
        strong_mono.push("rain_cjk_bold".to_owned());
    }
    strong_mono.extend(fonts.families[&FontFamily::Monospace].iter().cloned());
    fonts.families.insert(glass::mono(12.5).family, strong_mono);
    ctx.set_fonts(fonts);
}

fn load_app_icon() -> Option<Arc<egui::IconData>> {
    let bytes = include_bytes!("../assets/Rain-mark.png");
    let img = image::load_from_memory(bytes).ok()?.to_rgba8();
    let (w, h) = img.dimensions();
    Some(Arc::new(egui::IconData {
        rgba: img.into_raw(),
        width: w,
        height: h,
    }))
}

fn main() -> eframe::Result<()> {
    if std::env::args_os()
        .nth(1)
        .is_some_and(|a| a == "--restore-network")
    {
        let journal = parser::isolated_data_path().with_file_name("system-proxy.json");
        let quiet = std::env::args_os().any(|a| a == "--quiet");
        std::process::exit(recovery::command(&journal, quiet));
    }
    if std::env::args_os()
        .nth(1)
        .is_some_and(|a| a == "--network-owner")
    {
        let journal = parser::isolated_data_path().with_file_name("system-proxy.json");
        std::process::exit(if net_guard::run(&journal) { 0 } else { 1 });
    }
    if std::env::args_os().any(|a| a == "--prepare-rules") {
        let ok = geo::compiled(false)
            .and_then(|_| geo::compiled(true))
            .is_ok();
        std::process::exit(if ok { 0 } else { 1 });
    }
    let _instance = if tray::isolated() {
        None
    } else {
        let Some(v) = tray::Instance::claim() else {
            return Ok(());
        };
        Some(v)
    };
    std::panic::set_hook(Box::new(|info| {
        let log_path = parser::isolated_data_path().with_file_name("crash.log");
        if let Some(p) = log_path.parent() {
            let _ = std::fs::create_dir_all(p);
        }
        let _ = std::fs::write(&log_path, format!("{info}\n"));
    }));

    let mut viewport = egui::ViewportBuilder::default()
        .with_title("Rain")
        .with_inner_size([1120.0, 760.0])
        .with_min_inner_size([640.0, 620.0])
        .with_decorations(false);

    if let Some(icon) = load_app_icon() {
        viewport = viewport.with_icon(icon);
    }

    // Modern Vulkan 1.3 backend via wgpu with MemoryUsage hints (minimizes driver heap bloat)
    let wgpu_options = WgpuConfiguration {
        present_mode: wgpu::PresentMode::AutoVsync,
        desired_maximum_frame_latency: Some(1),
        wgpu_setup: WgpuSetup::CreateNew(WgpuSetupCreateNew {
            instance_descriptor: wgpu::InstanceDescriptor {
                backends: wgpu::Backends::VULKAN,
                ..Default::default()
            },
            power_preference: wgpu::PowerPreference::LowPower,
            device_descriptor: Arc::new(|adapter| {
                let limits =
                    wgpu::Limits::downlevel_webgl2_defaults().using_resolution(adapter.limits());
                wgpu::DeviceDescriptor {
                    label: Some("RainVulkanDevice"),
                    required_features: wgpu::Features::empty(),
                    required_limits: limits,
                    memory_hints: wgpu::MemoryHints::MemoryUsage,
                }
            }),
            ..Default::default()
        }),
        ..Default::default()
    };

    let options = eframe::NativeOptions {
        viewport,
        renderer: eframe::Renderer::Wgpu,
        wgpu_options,
        vsync: true,
        multisampling: 0,
        depth_buffer: 0,
        stencil_buffer: 0,
        ..Default::default()
    };

    eframe::run_native(
        "Rain",
        options,
        Box::new(|cc| {
            load_windows_fonts(&cc.egui_ctx);
            Ok(Box::new(app::RainApp::new(cc)))
        }),
    )
}
