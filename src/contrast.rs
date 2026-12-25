//! Foreground readability without an unrequested opaque veil on glass.
//! The tiny wallpaper map changes only with the image; no GPU readback.
use crate::model::Optics;
use egui::{Color32, Context, Id, LayerId, Rect, epaint::ahash::HashMap};
use std::sync::{Arc, Mutex};

pub struct Backdrop {
    rgb: image::RgbImage,
    aspect: f32,
}
impl Backdrop {
    pub fn new(image: &image::RgbaImage) -> Arc<Self> {
        Arc::new(Self {
            aspect: image.width() as f32 / image.height().max(1) as f32,
            rgb: image::DynamicImage::ImageRgba8(image::imageops::thumbnail(image, 96, 96))
                .into_rgb8(),
        })
    }
    fn sample(&self, screen: Rect, area: Rect) -> [f32; 3] {
        self.sample_grid(self.grid(screen, area))
    }
    // The map fits in 96 x 96. Two subpixel positions which sample the
    // same nine texels have exactly the same tone, even while sliding.
    fn grid(&self, screen: Rect, area: Rect) -> [[u8; 3]; 2] {
        let aspect = screen.width() / screen.height().max(1.);
        let crop = if aspect > self.aspect {
            egui::vec2(1., self.aspect / aspect)
        } else {
            egui::vec2(aspect / self.aspect, 1.)
        };
        let xs = [0.2, 0.5, 0.8].map(|x| {
            let p = area.left() + area.width() * x;
            let u = ((p - screen.left()) / screen.width() - 0.5) * crop.x + 0.5;
            (u.clamp(0., 1.) * (self.rgb.width() - 1) as f32).round() as u8
        });
        let ys = [0.25, 0.5, 0.75].map(|y| {
            let p = area.top() + area.height() * y;
            let v = ((p - screen.top()) / screen.height() - 0.5) * crop.y + 0.5;
            (v.clamp(0., 1.) * (self.rgb.height() - 1) as f32).round() as u8
        });
        [xs, ys]
    }
    fn sample_grid(&self, [xs, ys]: [[u8; 3]; 2]) -> [f32; 3] {
        let mut rgb = [0.; 3];
        // Keep the same accumulation order as the full sample.
        for y in ys {
            for x in xs {
                let pixel = self.rgb.get_pixel(x.into(), y.into());
                for i in 0..3 {
                    rgb[i] += pixel[i] as f32 / (255. * 9.);
                }
            }
        }
        rgb
    }
}
#[derive(Clone)]
struct Surface {
    layer: LayerId,
    bounds: Rect,
    sample_bounds: Rect,
    optics: Optics,
    dim: f32,
    solid: bool,
}
struct Frame {
    backdrop: Arc<Backdrop>,
    screen: Rect,
    optics: Optics,
    dim: f32,
    surfaces: Vec<Surface>,
    edges: HashMap<[u32; 4], u8>,
    tones: HashMap<[[u8; 3]; 2], u8>,
    cache: HashMap<([u32; 4], [u8; 4], u32, bool, u32), Color32>,
}
type SharedFrame = Arc<Mutex<Frame>>;
pub fn begin(ctx: &Context, backdrop: Option<Arc<Backdrop>>, optics: &Optics, dim: f32) {
    let screen = ctx.screen_rect();
    let id = Id::new("rain-foreground-contrast");
    if let (Some(backdrop), Some(frame)) = (&backdrop, ctx.data(|d| d.get_temp::<SharedFrame>(id)))
    {
        let mut frame = frame.lock().unwrap_or_else(|e| e.into_inner());
        if !Arc::ptr_eq(&frame.backdrop, backdrop)
            || frame.screen != screen
            || frame.optics != *optics
            || frame.dim != dim
        {
            frame.cache.clear();
            frame.edges.clear();
            frame.tones.clear();
        }
        frame.backdrop = backdrop.clone();
        frame.screen = screen;
        frame.optics = optics.clone();
        frame.dim = dim;
        frame.surfaces.clear();
        return;
    }
    ctx.data_mut(|d| {
        if let Some(backdrop) = backdrop {
            d.insert_temp(
                id,
                Arc::new(Mutex::new(Frame {
                    backdrop,
                    screen,
                    optics: optics.clone(),
                    dim,
                    surfaces: Vec::new(),
                    edges: Default::default(),
                    tones: Default::default(),
                    cache: Default::default(),
                })),
            );
        } else {
            d.remove::<SharedFrame>(id);
        }
    });
}
pub fn surface(
    ctx: &Context,
    layer: LayerId,
    bounds: Rect,
    optics: &Optics,
    dim: f32,
    solid: bool,
) {
    ctx.data(|d| {
        if let Some(frame) = d.get_temp::<SharedFrame>(Id::new("rain-foreground-contrast")) {
            let mut frame = frame.lock().unwrap_or_else(|e| e.into_inner());
            let parent = frame
                .surfaces
                .iter()
                .rev()
                .find(|s| s.layer == layer && s.bounds.contains_rect(bounds));
            let parent_dim = parent.map_or(frame.dim, |s| s.dim);
            // A control inherits its panel's tone, rather than independently
            // turning neighbouring neutral labels black and white.
            let sample_bounds =
                parent.map_or_else(|| bounds.intersect(frame.screen), |s| s.sample_bounds);
            frame.surfaces.push(Surface {
                layer,
                bounds,
                sample_bounds,
                optics: optics.clone(),
                dim: 1. - (1. - parent_dim) * (1. - dim),
                solid,
            });
        }
    });
}
fn material(mut bg: [f32; 3], o: &Optics, dim: f32) -> [f32; 3] {
    let gray = bg[0] * 0.2126 + bg[1] * 0.7152 + bg[2] * 0.0722;
    let amount = o.tint * 0.01;
    let amount = if o.dark {
        amount + 0.16 * amount * (1. - amount)
    } else {
        amount
    };
    let tint = if o.dark {
        [23. / 255., 28. / 255., 38. / 255.]
    } else {
        [1.; 3]
    };
    for i in 0..3 {
        bg[i] = (((gray + (bg[i] - gray) * 1.38).max(0.) * (1. - dim)) * (1. - amount)
            + tint[i] * amount)
            .clamp(0., 1.);
    }
    bg
}
fn luminance(c: [f32; 3]) -> f32 {
    let c = c.map(|v| {
        if v <= 0.04045 {
            v / 12.92
        } else {
            ((v + 0.055) / 1.055).powf(2.4)
        }
    });
    c[0] * 0.2126 + c[1] * 0.7152 + c[2] * 0.0722
}
// Sample just the label, not the whole card. Keep white ink independent of
// a moving lens, and don't shade the rest of the wallpaper for its sake.
pub fn title_edge(ctx: &Context, area: Rect) -> u8 {
    let frame = ctx.data(|d| d.get_temp::<SharedFrame>(Id::new("rain-foreground-contrast")));
    let Some(frame) = frame else { return 0 };
    let mut frame = frame.lock().unwrap_or_else(|e| e.into_inner());
    if matches!(frame.optics.background, crate::model::Background::Plain) || !area.is_positive() {
        return 0;
    }
    let key = [area.left(), area.top(), area.right(), area.bottom()].map(f32::to_bits);
    if let Some(edge) = frame.edges.get(&key) {
        return *edge;
    }
    let grid = frame.backdrop.grid(frame.screen, area);
    let edge = if let Some(&v) = frame.tones.get(&grid) {
        v
    } else {
        let scene = frame.backdrop.sample_grid(grid);
        let level = luminance(material(scene, &frame.optics, frame.dim));
        // Smooth onset for the contour; no extra tint on the rest of the lens.
        let value = if level <= 0.18 {
            0
        } else {
            ((1. - (0.18 / level).sqrt()) * 306.).round().min(178.) as u8
        };
        if frame.tones.len() >= 1024 {
            frame.tones.clear();
        }
        frame.tones.insert(grid, value);
        value
    };
    if frame.edges.len() >= 1024 {
        frame.edges.clear();
    }
    frame.edges.insert(key, edge);
    edge
}
fn ratio(a: f32, b: f32) -> f32 {
    (a.max(b) + 0.05) / (a.min(b) + 0.05)
}
fn readable(original: Color32, bg: [f32; 3]) -> Color32 {
    let rgb = [original.r(), original.g(), original.b()].map(|v| v as f32 / 255.);
    let light = luminance(bg);
    let minimum = rgb.into_iter().fold(1_f32, f32::min);
    let maximum = rgb.into_iter().fold(0_f32, f32::max);
    if maximum - minimum <= 0.15 {
        let dark_ink = ratio(0., light) >= ratio(1., light);
        let muted = minimum > 0.15 && maximum < 0.90;
        let tone = match (dark_ink, muted) {
            (true, false) => 0,
            (true, true) => 18,
            (false, false) => 255,
            (false, true) => 243,
        };
        let tone = if ratio(luminance([tone as f32 / 255.; 3]), light) >= 4.5 {
            tone
        } else if dark_ink {
            0
        } else {
            255
        };
        return Color32::from_rgba_unmultiplied(tone, tone, tone, original.a());
    }
    if ratio(luminance(rgb), light) >= 4.5 {
        return original;
    }
    let target = if ratio(0., light) >= ratio(1., light) {
        0.
    } else {
        1.
    };
    let (mut low, mut high) = (0., 1.);
    for _ in 0..8 {
        let mix = (low + high) * 0.5;
        if ratio(luminance(rgb.map(|v| v + (target - v) * mix)), light) < 4.6 {
            low = mix;
        } else {
            high = mix;
        }
    }
    let rgb = rgb.map(|v| ((v + (target - v) * high) * 255.).round() as u8);
    Color32::from_rgba_unmultiplied(rgb[0], rgb[1], rgb[2], original.a())
}
pub fn ink(ctx: &Context, layer: LayerId, area: Rect, original: Color32) -> Color32 {
    if original.a() < 180 {
        return original;
    }
    ctx.data(|d| {
        let Some(frame) = d.get_temp::<SharedFrame>(Id::new("rain-foreground-contrast")) else {
            return original;
        };
        let mut frame = frame.lock().unwrap_or_else(|e| e.into_inner());
        let surface = frame
            .surfaces
            .iter()
            .rev()
            .find(|s| s.layer == layer && s.bounds.contains(area.center()));
        if surface.is_some_and(|s| s.solid) {
            return original;
        }
        let (optics, dim, sample_bounds) = surface
            .map_or((&frame.optics, frame.dim, frame.screen), |s| {
                (&s.optics, s.dim, s.sample_bounds)
            });
        let key = (
            [
                sample_bounds.min.x.to_bits(),
                sample_bounds.min.y.to_bits(),
                sample_bounds.max.x.to_bits(),
                sample_bounds.max.y.to_bits(),
            ],
            original.to_array(),
            optics.tint.to_bits(),
            optics.dark,
            dim.to_bits(),
        );
        if let Some(color) = frame.cache.get(&key) {
            return *color;
        }
        let color = readable(
            original,
            material(
                frame.backdrop.sample(frame.screen, sample_bounds),
                optics,
                dim,
            ),
        );
        if frame.cache.len() >= 1024 {
            frame.cache.clear();
        }
        frame.cache.insert(key, color);
        color
    })
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn clear_endpoint_and_readable_ink() {
        for dark in [false, true] {
            let optics = Optics {
                dark,
                tint: 0.,
                ..Default::default()
            };
            for value in [0.02, 0.12, 0.4, 0.6, 0.92, 1.] {
                let bg = material([value; 3], &optics, 0.);
                assert!(
                    bg.iter().all(|v| (v - value).abs() < 0.00001),
                    "clear surface changed wallpaper"
                );
                for ink in [
                    Color32::WHITE,
                    Color32::BLACK,
                    Color32::from_rgb(194, 198, 205),
                ] {
                    let ink = readable(ink, bg);
                    assert!(
                        ratio(
                            luminance([ink.r(), ink.g(), ink.b()].map(|v| v as f32 / 255.)),
                            luminance(bg)
                        ) >= 4.49
                    );
                }
            }
        }
    }
    #[test]
    fn colour_map_and_solid_button_exclusion() {
        let image = image::RgbaImage::from_fn(200, 100, |x, _| {
            image::Rgba(if x < 100 {
                [10, 10, 10, 255]
            } else {
                [240, 240, 240, 255]
            })
        });
        let backdrop = Backdrop::new(&image);
        let ctx = Context::default();
        let optics = Optics {
            tint: 0.,
            ..Default::default()
        };
        let _ = ctx.run(
            egui::RawInput {
                screen_rect: Some(Rect::from_min_size(
                    egui::Pos2::ZERO,
                    egui::vec2(200., 100.),
                )),
                ..Default::default()
            },
            |ctx| {
                begin(ctx, Some(backdrop.clone()), &optics, 0.);
                let layer = LayerId::background();
                let area = Rect::from_min_size(egui::pos2(150., 20.), egui::vec2(20., 20.));
                assert_ne!(ink(ctx, layer, area, Color32::WHITE), Color32::WHITE);
                surface(ctx, layer, area, &optics, 0., true);
                assert_eq!(ink(ctx, layer, area, Color32::WHITE), Color32::WHITE);
                // A transparent control inherits the already dimmed scene;
                // it must not choose dark text using the original bright image.
                begin(ctx, Some(backdrop.clone()), &optics, 0.83);
                surface(ctx, layer, area, &optics, 0., false);
                assert_eq!(ink(ctx, layer, area, Color32::WHITE), Color32::WHITE);
                // Controls within a modal inherit its extra dim as well.
                begin(ctx, Some(backdrop.clone()), &optics, 0.);
                surface(ctx, layer, Rect::EVERYTHING, &optics, 0.83, false);
                surface(ctx, layer, area, &optics, 0., false);
                assert_eq!(ink(ctx, layer, area, Color32::WHITE), Color32::WHITE);
            },
        );
    }

    #[test]
    fn panel_tone_is_shared_by_labels_and_transparent_controls() {
        let picture = image::RgbaImage::from_fn(200, 100, |x, _| {
            image::Rgba(if x < 100 {
                [240, 240, 240, 255]
            } else {
                [80, 80, 80, 255]
            })
        });
        let backdrop = Backdrop::new(&picture);
        let ctx = Context::default();
        let screen = Rect::from_min_size(egui::Pos2::ZERO, egui::vec2(200., 100.));
        let optics = Optics {
            tint: 0.,
            ..Default::default()
        };
        let _ = ctx.run(
            egui::RawInput {
                screen_rect: Some(screen),
                ..Default::default()
            },
            |ctx| {
                let layer = LayerId::background();
                let left = Rect::from_min_size(egui::pos2(10., 20.), egui::vec2(40., 20.));
                let right = left.translate(egui::vec2(135., 0.));
                begin(ctx, Some(backdrop.clone()), &optics, 0.);
                surface(ctx, layer, screen, &optics, 0., false);
                assert_eq!(ink(ctx, layer, left, Color32::WHITE), Color32::BLACK);
                assert_eq!(ink(ctx, layer, right, Color32::WHITE), Color32::BLACK);
                surface(ctx, layer, right.expand(2.), &optics, 0., false);
                assert_eq!(ink(ctx, layer, right, Color32::WHITE), Color32::BLACK);
                begin(ctx, Some(backdrop.clone()), &optics, 0.83);
                surface(ctx, layer, screen, &optics, 0., false);
                assert_eq!(ink(ctx, layer, right, Color32::BLACK), Color32::WHITE);
            },
        );
    }
}
