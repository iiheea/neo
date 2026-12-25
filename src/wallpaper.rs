use crate::{app::RainApp, gpu_fx::VulkanFx, model::Background};
use eframe::egui_wgpu::RenderState;
use image::{ImageReader, RgbaImage};
use std::{
    path::PathBuf,
    sync::mpsc::{self, Receiver, TryRecvError},
};

type Loaded = Result<(PathBuf, RgbaImage), &'static str>;
pub struct Wallpaper {
    active: Option<Background>,
    pending: Option<Receiver<Loaded>>,
    pub contrast: Option<std::sync::Arc<crate::contrast::Backdrop>>,
}
impl Default for Wallpaper {
    fn default() -> Self {
        Self {
            active: None,
            pending: None,
            contrast: None,
        }
    }
}
pub fn decode(path: PathBuf) -> Loaded {
    let mut reader = ImageReader::open(&path)
        .map_err(|_| "壁纸文件不可用")?
        .with_guessed_format()
        .map_err(|_| "图片格式无效")?;
    let mut limits = image::Limits::default();
    limits.max_image_width = Some(12288);
    limits.max_image_height = Some(12288);
    limits.max_alloc = Some(160 * 1024 * 1024);
    reader.limits(limits);
    let image = reader.decode().map_err(|_| "无法读取图片或尺寸过大")?;
    let img = if image.width().max(image.height()) > 2560 {
        image.thumbnail(2560, 2560)
    } else {
        image
    };
    Ok((path, img.into_rgba8()))
}
impl Wallpaper {
    pub fn loading(&self) -> bool {
        self.pending.is_some()
    }
    pub fn request(&mut self, path: PathBuf, ctx: &egui::Context) {
        let (tx, rx) = mpsc::channel();
        self.pending = Some(rx);
        let ctx = ctx.clone();
        std::thread::spawn(move || {
            let _ = tx.send(decode(path));
            ctx.request_repaint();
        });
    }
    pub fn cancel(&mut self) {
        self.pending = None;
    }
}
impl RainApp {
    pub fn update_wallpaper(&mut self, ctx: &egui::Context, rs: &RenderState) {
        let state = &mut self.wall;
        if let Some(rx) = state.pending.take() {
            match rx.try_recv() {
                Ok(Ok((path, img))) => {
                    state.contrast = Some(crate::contrast::Backdrop::new(&img));
                    VulkanFx::set_wallpaper(rs, &img, img.width(), img.height());
                    let choice = Background::File(path);
                    state.active = Some(choice.clone());
                    if self.p.optics.background != choice {
                        self.p.optics.background = choice;
                        self.dirty = true;
                    }
                }
                Err(TryRecvError::Empty) => {
                    state.pending = Some(rx);
                    ctx.request_repaint_after(std::time::Duration::from_millis(60));
                }
                other => {
                    // A failed replacement keeps the loaded image. On startup the
                    // current texture is Rain until the saved file decodes.
                    if let Some(active) = &state.active {
                        if self.p.optics.background != *active {
                            self.p.optics.background = active.clone();
                            self.dirty = true;
                        }
                    }
                    let msg = other.ok().and_then(Result::err).unwrap_or("读取壁纸失败");
                    self.problem(msg);
                }
            }
        }
        let choice = &self.p.optics.background;
        let state = &mut self.wall;
        if state.active.as_ref() == Some(choice) || state.loading() {
            return;
        }
        if let Background::File(path) = choice {
            state.request(path.clone(), ctx);
            if state.active.is_some() {
                return;
            }
        }
        let img = if matches!(choice, Background::Plain) {
            RgbaImage::from_pixel(4, 4, image::Rgba([188, 203, 218, 255]))
        } else {
            let bytes: &[u8] = include_bytes!("../assets/rain-afterglow.png");
            image::load_from_memory(bytes)
                .expect("Rain background")
                .into_rgba8()
        };
        VulkanFx::set_wallpaper(rs, &img, img.width(), img.height());
        state.contrast = Some(crate::contrast::Backdrop::new(&img));
        state.active = Some(if matches!(choice, Background::Plain) {
            Background::Plain
        } else {
            Background::Rain
        });
    }
}
