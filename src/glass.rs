use crate::{
    gpu_fx,
    icons::{IconKind, paint_icon},
    model::Optics,
};
use egui::*;
use std::hash::Hash;
use std::sync::{Arc, OnceLock};

pub const SKY: Color32 = Color32::from_rgb(4, 139, 215);
pub const GREEN: Color32 = Color32::from_rgb(22, 166, 110);
pub const RED: Color32 = Color32::from_rgb(220, 60, 66);
pub const GOLD: Color32 = Color32::from_rgb(201, 137, 5);
pub const CONTROL_BLUE: Color32 = Color32::from_rgb(50, 145, 255);
#[derive(Clone, Copy, PartialEq, Eq)]
pub enum ConnectionPhase {
    Idle,
    Starting,
    Online,
    Stopping,
}

#[derive(Clone)]
struct Flick {
    start: f32,
    moved: bool,
    trail: std::collections::VecDeque<(f64, f32)>,
}
#[derive(Clone, Copy)]
struct TabPress {
    index: usize,
    x: f32,
    since: f64,
    moved: bool,
    open: bool,
}

fn option_width(ui: &Ui, text: &str) -> f32 {
    let w = ui
        .painter()
        .layout_no_wrap(text.to_owned(), semibold(12.), Color32::WHITE)
        .size()
        .x;
    (w.ceil() + 24.).clamp(48., 154.)
}
pub fn tabs_width(ui: &Ui, items: &[&str]) -> f32 {
    8. + 4. * items.len().saturating_sub(1) as f32
        + items.iter().map(|s| option_width(ui, s)).sum::<f32>()
}
// Delay badges use opaque, vivid ink independent of the general status theme.
const FAST: Color32 = Color32::from_rgb(12, 255, 137);
const MEDIUM: Color32 = Color32::from_rgb(255, 222, 0);
const SLOW: Color32 = Color32::from_rgb(255, 86, 69);
pub fn latency(ms: i32) -> Color32 {
    match ms {
        1..=200 => FAST,
        201..=500 => MEDIUM,
        0 => Color32::GRAY,
        _ => SLOW,
    }
}
// Reachability is binary; a successful, slow response is still reachable.
pub(crate) fn service_ink(up: bool, result: i32, neutral: Color32) -> Color32 {
    match (up, result) {
        (false, _) | (_, 0) => neutral,
        (true, 1..) => FAST,
        _ => SLOW,
    }
}
// Reuse the wallpaper brightness cache. Only dim the badge, never the glass
// card. Its own backing also means we don't need a second outline on the type.
pub(crate) fn delay_backing(ui: &Ui, r: Rect, ink: Color32) {
    let edge = crate::contrast::title_edge(ui.ctx(), r);
    // Red has much lower relative luminance than green and yellow. Preserve
    // more of the scene behind the other readings, even on clear glass.
    let alpha = if ink == SLOW {
        200 + edge / 6
    } else {
        98 + edge / 2
    };
    ui.painter()
        .rect_filled(r, 11, Color32::from_rgba_unmultiplied(7, 15, 27, alpha));
}
pub fn delay(ms: i32) -> String {
    match ms {
        0 => "未测".into(),
        ..0 => "超时".into(),
        _ => format!("{ms} ms"),
    }
}
pub fn ease(t: f32) -> f32 {
    if t <= 0. {
        return 0.;
    }
    if t >= 1. {
        return 1.;
    }
    let (mut lo, mut hi) = (0., 1.);
    for _ in 0..13 {
        let s = (lo + hi) * 0.5;
        let u = 1. - s;
        let x = 3. * u * u * s * 0.22 + 3. * u * s * s * 0.36 + s * s * s;
        if x < t { lo = s } else { hi = s }
    }
    1. - (1. - lo).powi(3)
}
#[derive(Clone, Copy)]
struct Slide {
    src: f32,
    dst: f32,
    start: f64,
}
impl Slide {
    fn at(self, t: f64, d: f32, curve: fn(f32) -> f32) -> f32 {
        self.src + (self.dst - self.src) * curve((t - self.start) as f32 / d)
    }
}
pub fn slide(ui: &Ui, key: impl Hash, dst: f32, duration: f32) -> f32 {
    slide_with(ui, key, dst, duration, ease)
}
fn slide_with(ui: &Ui, key: impl Hash, dst: f32, duration: f32, curve: fn(f32) -> f32) -> f32 {
    let t = ui.input(|i| i.time);
    let id = ui.make_persistent_id(key);
    let enabled = motion_enabled(ui.ctx());
    let v = ui.ctx().data_mut(|data| {
        let anim = data.get_temp_mut_or_insert_with(id, || Slide {
            src: dst,
            dst,
            start: t,
        });
        if anim.src == dst && anim.dst == dst {
            return dst;
        }
        if !enabled {
            *anim = Slide {
                src: dst,
                dst,
                start: t,
            };
            return dst;
        }
        if dst != anim.dst {
            *anim = Slide {
                src: anim.at(t, duration, curve),
                dst,
                start: t,
            }
        }
        anim.at(t, duration, curve)
    });
    if (v - dst).abs() > 0.0001 {
        ui.ctx().request_repaint();
    }
    v
}
// LeiBox Liquid Glass: controls/physics.ts and engine.ts. Keep velocity on retarget.
pub fn spring(ui: &Ui, key: impl Hash, target: f32, omega: f32, zeta: f32) -> f32 {
    spring_state(ui, key, target, omega, zeta).0
}
pub fn spring_state(ui: &Ui, key: impl Hash, target: f32, omega: f32, zeta: f32) -> (f32, f32) {
    let id = ui.make_persistent_id(key);
    let time = ui.input(|i| i.time);
    let enabled = motion_enabled(ui.ctx());
    let pass = ui.ctx().cumulative_pass_nr();
    let (x, velocity, moving) = ui.ctx().data_mut(|d| {
        let state = d.get_temp_mut_or_insert_with(id, || (target, 0_f32, time, pass, target));
        advance_spring(state, (time, pass, enabled), target, omega, zeta)
    });
    if moving {
        ui.ctx().request_repaint()
    }
    (x, velocity)
}
type SpringState = (f32, f32, f64, u64, f32);
fn advance_spring(
    (x, v, last, seen, previous): &mut SpringState,
    (time, pass, enabled): (f64, u64, bool),
    target: f32,
    omega: f32,
    zeta: f32,
) -> (f32, f32, bool) {
    // Idle is not hidden: a stationary control's first hover after a long
    // pause must still animate from its last visible position.
    if !enabled || pass > *seen + 1 || time < *last {
        *x = target;
        *v = 0.;
    }
    let dt = if time - *last > 0.1 && *previous != target {
        0.
    } else {
        (time - *last).max(0.) as f32
    };
    *last = time;
    *seen = pass;
    *previous = target;
    crate::motion::advance(x, v, target, dt, omega, zeta);
    let moving = (*x - target).abs() > 0.0005 * target.abs().max(1.) || v.abs() > 0.005;
    if !moving {
        *v = 0.;
        *x = target
    }
    (*x, *v, moving)
}
/// The surface follows the page transition, never the pointer. Text and hit
/// rectangles stay at native size. A repeated click cannot restart this motion.
pub fn card_surface(bounds: Rect, phase: f32) -> Rect {
    bounds.shrink2(
        vec2(
            (bounds.width() * 0.006).min(2.4),
            (bounds.height() * 0.009).min(1.85),
        ) * phase,
    )
}

/// Only a change of selection/expansion on an existing tile gets a pulse.
pub fn switched_surface(ui: &Ui, key: impl Hash, bounds: Rect, active: bool) -> Rect {
    let id = ui.make_persistent_id(("card-switch", key));
    let now = ui.input(|i| i.time);
    let enabled = motion_enabled(ui.ctx()) && ui.is_enabled() && ui.is_rect_visible(bounds);
    let elapsed = ui.ctx().data_mut(|d| {
        let (old, since) = d.get_temp_mut_or_insert_with(id, || (active, f64::NEG_INFINITY));
        if !enabled || now < *since {
            *since = f64::NEG_INFINITY;
        } else if *old != active {
            *since = now;
        }
        *old = active;
        (now - *since) as f32
    });
    if elapsed >= 0.26 {
        return bounds;
    }
    ui.ctx().request_repaint();
    let t = elapsed / 0.26;
    card_surface(
        bounds,
        (t * std::f32::consts::TAU).sin() * (1. - t).powi(2) * 1.55,
    )
}
pub fn motion_enabled(ctx: &Context) -> bool {
    ctx.data(|d| d.get_temp::<bool>(Id::new("rain-motion-enabled")))
        .unwrap_or(true)
}

fn animate_flag(ui: &Ui, id: Id, target: bool, duration: f32) -> f32 {
    // Keep egui's animation store in sync when the OS animation preference
    // changes, so re-enabling motion cannot revive a stale hover state.
    ui.ctx().animate_bool_with_time(
        id,
        target,
        if motion_enabled(ui.ctx()) {
            duration
        } else {
            0.
        },
    )
}
pub fn row(ui: &mut Ui, h: f32) -> Rect {
    ui.allocate_exact_size(vec2(ui.available_width(), h), Sense::hover())
        .0
}
pub fn at(r: Rect, x: f32, y: f32, w: f32, h: f32) -> Rect {
    Rect::from_min_size(r.min + vec2(x, y), vec2(w.max(1.), h.max(1.)))
}
pub fn right(r: Rect, margin: f32, y: f32, w: f32, h: f32) -> Rect {
    at(r, r.width() - w - margin, y, w, h)
}
pub fn tile(r: Rect, i: usize, n: usize, gap: f32) -> Rect {
    let w = (r.width() - gap * (n - 1) as f32) / n as f32;
    at(r, (w + gap) * i as f32, 0., w, r.height())
}
// The font mesh includes almost transparent edge pixels. Measure just the
// visible ink of the first line from egui's CPU atlas, without copying it.
// Cache by glyph placement/UV (independent of tint and surface motion).
#[derive(Clone, Copy)]
struct InkKey<'a>(&'a epaint::Fonts, &'a Galley);
impl Hash for InkKey<'_> {
    fn hash<H: std::hash::Hasher>(&self, state: &mut H) {
        self.1.pixels_per_point.to_bits().hash(state);
        for g in &self.1.rows[0].glyphs {
            g.chr.hash(state);
            g.uv_rect.min.hash(state);
            g.uv_rect.max.hash(state);
            g.pos.x.to_bits().hash(state);
            g.pos.y.to_bits().hash(state);
        }
    }
}
#[derive(Default)]
struct MeasureInk;
impl egui::cache::ComputerMut<InkKey<'_>, Rect> for MeasureInk {
    fn compute(&mut self, InkKey(fonts, galley): InkKey<'_>) -> Rect {
        let atlas = fonts.texture_atlas();
        let atlas = atlas.lock();
        let image = atlas.image();
        let line = &galley.rows[0].visuals;
        let mut ink = Rect::NOTHING;
        let px = 1. / galley.pixels_per_point;
        for quad in line.mesh.vertices[line.glyph_vertex_range.clone()].chunks_exact(4) {
            let first = quad[0];
            let last = quad[3];
            let (x0, y0) = (first.uv.x as usize, first.uv.y as usize);
            let (x1, y1) = (last.uv.x as usize, last.uv.y as usize);
            if x1 > image.width() || y1 > image.height() {
                return line.mesh_bounds;
            }
            for y in y0..y1 {
                let start = y * image.width();
                let row = &image.pixels[start + x0..start + x1];
                // egui applies gamma 0.55 to coverage: about 45% visible.
                if let Some(left) = row.iter().position(|a| *a >= 0.23) {
                    let right = row.iter().rposition(|a| *a >= 0.23).unwrap_or(left);
                    let origin = first.pos + vec2(0., (y - y0) as f32 * px);
                    ink.extend_with(origin + vec2(left as f32 * px, 0.));
                    ink.extend_with(origin + vec2((right + 1) as f32 * px, px));
                }
            }
        }
        if ink.is_positive() {
            ink
        } else {
            line.mesh_bounds
        }
    }
}
pub fn ink_bounds(ctx: &Context, galley: &Galley) -> Rect {
    if galley.rows.is_empty() || !galley.mesh_bounds.is_positive() {
        return galley.mesh_bounds;
    }
    let fonts = ctx.fonts(Clone::clone);
    ctx.memory_mut(|m| {
        m.caches
            .cache::<egui::cache::FrameCache<Rect, MeasureInk>>()
            .get(InkKey(&fonts, galley))
    })
}

// Keep the edit cursor, selection, placeholder and painted glyphs in the
// same layout. egui centers a line box; compensate its bearings with the
// editor's own margins, not a second copy of the text on top of the edit.
fn edit_margin(ui: &Ui, sample: &str, size: f32, align: Align) -> Margin {
    let g = ui
        .painter()
        .layout_no_wrap(sample.to_owned(), semibold(size), Color32::WHITE);
    let ink = ink_bounds(ui.ctx(), &g);
    let offset = if ink.is_positive() {
        g.size() * 0.5 - ink.center().to_vec2()
    } else {
        Vec2::ZERO
    };
    let dx = if align == Align::Center {
        (2. * offset.x).round().clamp(-4., 4.) as i8
    } else {
        0
    };
    let dy = (2. * offset.y).round().clamp(-6., 6.) as i8;
    Margin {
        left: 10 + dx / 2,
        right: 10 + dx / 2 - dx,
        top: 4 + dy / 2,
        bottom: 4 + dy / 2 - dy,
    }
}
// Reserve the contour below the editable text. Use what TextEdit actually
// drew (hint or content), including its horizontal scroll and exact clip.
// No copy of the input or another layout is kept.
pub fn glass_editor(ui: &mut Ui, r: Rect, add: impl FnOnce(&mut Ui) -> Response) -> Response {
    let edge = crate::contrast::title_edge(ui.ctx(), r);
    if edge == 0 || !ui.is_rect_visible(r) {
        return add(ui);
    }
    let slot = ui.painter().add(Shape::Noop);
    let response = add(ui);
    let line = ui.ctx().graphics(|layers| {
        let list = layers.get(ui.layer_id())?;
        list.all_entries().skip(slot.0 + 1).find_map(|s| {
            if let Shape::Text(line) = &s.shape {
                if line.galley.mesh_bounds.is_positive() {
                    return Some((s.clip_rect, line.pos, line.galley.clone()));
                }
            }
            None
        })
    });
    if let Some((clip, pos, text)) = line {
        let painter = ui.painter_at(clip);
        if let Some(mask) = contour_shape(&painter, pos, &text, edge) {
            painter.set(slot, mask);
        }
    }
    response
}
pub fn field(
    g: &Glass,
    ui: &mut Ui,
    r: Rect,
    text: &mut String,
    hint: &str,
    align: Align,
) -> Response {
    named_field(g, ui, r, text, hint, hint, align)
}
pub fn named_field(
    g: &Glass,
    ui: &mut Ui,
    r: Rect,
    text: &mut String,
    id: &str,
    hint: &str,
    align: Align,
) -> Response {
    #[cfg(test)]
    ui.ctx()
        .data_mut(|d| d.insert_temp(Id::new(("test-hit", id)), r));
    let margins = edit_margin(ui, if text.is_empty() { hint } else { text }, 13.5, align);
    let text_color = Color32::WHITE;
    let frame = ui.painter().add(Shape::Noop);
    let mut field = ui.new_child(
        UiBuilder::new()
            .id_salt(("field", id))
            .max_rect(r)
            .layout(Layout::left_to_right(Align::Center)),
    );
    field.set_clip_rect(r.expand(1.).intersect(ui.clip_rect()));
    let response = glass_editor(&mut field, r, |field| {
        field.add_sized(
            r.size(),
            TextEdit::singleline(text)
                .frame(false)
                .font(semibold(13.5))
                .text_color(text_color)
                .hint_text(
                    RichText::new(hint)
                        .font(semibold(13.5))
                        .color(Color32::from_white_alpha(210)),
                )
                .vertical_align(Align::Center)
                .horizontal_align(align)
                .margin(margins)
                .desired_width(r.width())
                .min_size(r.size()),
        )
    });
    g.edit_surface(ui, frame, r, &response);
    response
}
// Keep measurement, input and paint on exactly the same type ramp. Small
// captions need more ink than the old 10–11 pt row labels on a glass surface.
pub fn semibold(sz: f32) -> FontId {
    static FACE: OnceLock<FontFamily> = OnceLock::new();
    let size = if sz < 12. {
        sz + 1.5
    } else if sz <= 14. {
        sz + 1.
    } else {
        sz
    };
    FontId::new(
        size,
        FACE.get_or_init(|| FontFamily::Name("Rain Semibold".into()))
            .clone(),
    )
}
pub fn mono(sz: f32) -> FontId {
    FontId::new(sz.max(12.5), FontFamily::Name("Rain Mono Semibold".into()))
}
pub fn fit(ui: &Ui, r: Rect, s: &str, sz: f32, c: Color32, align: Align2) {
    fit_font(ui, r, s, semibold(sz), c, align)
}
// egui 0.31 tints every disabled widget gray. During a transition only
// the input is disabled; the pane opacity already controls the fade.
pub fn pane_builder(outgoing: bool) -> UiBuilder {
    if outgoing {
        UiBuilder::new()
            .ui_stack_info(UiStackInfo::default().with_tag("rain-leaving"))
            .disabled()
    } else {
        UiBuilder::new()
    }
}
pub fn text_painter(ui: &Ui) -> std::borrow::Cow<'_, Painter> {
    if !ui.is_enabled()
        && ui.is_visible()
        && ui.stack().iter().any(|s| s.tags().contains("rain-leaving"))
    {
        let mut painter = ui.painter().clone();
        painter.set_fade_to_color(None);
        std::borrow::Cow::Owned(painter)
    } else {
        std::borrow::Cow::Borrowed(ui.painter())
    }
}
// One native label, one cached 1-physical-pixel contour. A contour contains
// only the outside of the ink, never offset copies of the glyphs. Position
// and tone are not keys; the same mask survives a trip to another page.
#[derive(Clone, Copy)]
struct ContourKey<'a> {
    ink: InkKey<'a>,
    row: usize,
    bounds: Rect,
    manager: &'a Arc<epaint::mutex::RwLock<epaint::textures::TextureManager>>,
}
type ContourMask = Arc<(TextureHandle, Rect)>;
struct MaskEntry {
    mask: ContourMask,
    bytes: usize,
    last_used: u64,
}

// Per egui context. Keep neither the strings nor a strong reference to a
// discarded font atlas. Atlas UVs may be recycled after a DPI/font change.
#[derive(Default)]
struct Contours {
    atlas: std::sync::Weak<epaint::mutex::Mutex<epaint::TextureAtlas>>,
    entries: epaint::ahash::HashMap<u64, MaskEntry>,
    bytes: usize,
    clock: u64,
    idle_passes: u32,
}
impl egui::cache::CacheTrait for Contours {
    fn update(&mut self) {
        self.idle_passes += 1;
        if self.idle_passes > 240 || self.atlas.strong_count() == 0 {
            *self = Self::default();
        }
    }
    fn len(&self) -> usize {
        self.entries.len()
    }
    fn as_any_mut(&mut self) -> &mut dyn std::any::Any {
        self
    }
}
impl Contours {
    const MAX_ENTRIES: usize = 256;
    const MAX_BYTES: usize = 2 * 1024 * 1024;

    fn get(&mut self, key: ContourKey<'_>) -> Option<ContourMask> {
        let atlas = key.ink.0.texture_atlas();
        if self.atlas.as_ptr() != Arc::as_ptr(&atlas) {
            *self = Self {
                atlas: Arc::downgrade(&atlas),
                ..Default::default()
            };
        }
        self.idle_passes = 0;
        self.clock += 1;
        let id = if key.row == 0 && key.bounds == key.ink.1.rows[0].visuals.mesh_bounds {
            egui::util::hash(key.ink)
        } else {
            let row = &key.ink.1.rows[key.row];
            // Long edits scroll in place. Only glyphs intersecting the visible
            // rectangle can contribute to this clipped mask.
            let ink = row.glyphs.iter().filter(|glyph| {
                let left = glyph.pos.x + glyph.uv_rect.offset.x;
                left + glyph.uv_rect.size.x >= key.bounds.left() && left <= key.bounds.right()
            });
            use std::hash::Hasher;
            let mut h = epaint::ahash::AHasher::default();
            key.ink.1.pixels_per_point.to_bits().hash(&mut h);
            [
                key.bounds.left(),
                key.bounds.top(),
                key.bounds.right(),
                key.bounds.bottom(),
            ]
            .map(f32::to_bits)
            .hash(&mut h);
            for g in ink {
                g.uv_rect.min.hash(&mut h);
                g.uv_rect.max.hash(&mut h);
                g.pos.x.to_bits().hash(&mut h);
                g.pos.y.to_bits().hash(&mut h);
            }
            h.finish()
        };
        if let Some(entry) = self.entries.get_mut(&id) {
            entry.last_used = self.clock;
            return Some(entry.mask.clone());
        }
        let mask = Self::compute(key)?;
        let bytes = mask.0.byte_size();
        // A single long, high-DPI log line must not evict the entire UI.
        if bytes > Self::MAX_BYTES / 4 {
            return Some(mask);
        }
        while self.entries.len() >= Self::MAX_ENTRIES || self.bytes + bytes > Self::MAX_BYTES {
            let (&oldest, _) = self.entries.iter().min_by_key(|(_, e)| e.last_used)?;
            self.bytes -= self.entries.remove(&oldest)?.bytes;
        }
        self.bytes += bytes;
        self.entries.insert(
            id,
            MaskEntry {
                mask: mask.clone(),
                bytes,
                last_used: self.clock,
            },
        );
        Some(mask)
    }

    fn compute(key: ContourKey<'_>) -> Option<ContourMask> {
        let InkKey(fonts, text) = key.ink;
        let row = &text.rows[key.row].visuals;
        let scale = text.pixels_per_point;
        let bounds = key.bounds;
        let origin = (bounds.min.to_vec2() * scale).floor() - Vec2::splat(1.);
        let size = (bounds.max.to_vec2() * scale).ceil() + Vec2::splat(1.) - origin;
        let (w, h) = (size.x as usize, size.y as usize);
        if !(3..=4096).contains(&w) || !(3..=128).contains(&h) {
            return None;
        }
        let mut ink = vec![0_f32; w * h];
        {
            let atlas = fonts.texture_atlas();
            let atlas = atlas.lock();
            let src = atlas.image();
            for glyph in row.mesh.vertices[row.glyph_vertex_range.clone()].chunks_exact(4) {
                let a = glyph[0];
                let b = glyph[3];
                if b.pos.x < bounds.left() || a.pos.x > bounds.right() {
                    continue;
                }
                let start = (a.pos.to_vec2() * scale - origin).round();
                let (x0, y0) = (a.uv.x as usize, a.uv.y as usize);
                let (x1, y1) = (b.uv.x as usize, b.uv.y as usize);
                if x1 > src.width() || y1 > src.height() {
                    return None;
                }
                for y in y0..y1 {
                    let dy = (start.y as isize + (y - y0) as isize) as usize;
                    if dy == 0 || dy >= h - 1 {
                        continue;
                    }
                    for x in x0..x1 {
                        let dx = (start.x as isize + (x - x0) as isize) as usize;
                        if dx > 0 && dx < w - 1 {
                            let i = dy * w + dx;
                            ink[i] = ink[i].max(src[(x, y)]);
                        }
                    }
                }
            }
        }
        let mut mask = ColorImage::new([w, h], Color32::TRANSPARENT);
        for y in 1..h - 1 {
            for x in 1..w - 1 {
                let i = y * w + x;
                let alpha = ink[i];
                if alpha <= 0. {
                    continue;
                }
                for j in [i - 1, i + 1, i - w, i + w] {
                    let coverage = (alpha.sqrt() * (1. - ink[j]) * 255.).round() as u8;
                    if coverage > mask.pixels[j].a() {
                        mask.pixels[j] = Color32::from_white_alpha(coverage);
                    }
                }
            }
        }
        let id =
            key.manager
                .write()
                .alloc("rain-contour".into(), mask.into(), TextureOptions::LINEAR);
        let rect = Rect::from_min_size((origin / scale).to_pos2(), size / scale);
        Some(Arc::new((
            TextureHandle::new(key.manager.clone(), id),
            rect,
        )))
    }
}
fn contour_shape(painter: &Painter, pos: Pos2, galley: &Galley, edge: u8) -> Option<Shape> {
    if edge == 0 || !galley.mesh_bounds.is_positive() {
        return None;
    }
    let ctx = painter.ctx();
    let fonts = ctx.fonts(Clone::clone);
    let manager = ctx.tex_manager();
    let clip = painter.clip_rect().translate(-pos.to_vec2()).expand(1.);
    ctx.memory_mut(|m| {
        let cache = m.caches.cache::<Contours>();
        let mut paint = |(row, line): (usize, &egui::epaint::text::Row)| {
            let full = line.visuals.mesh_bounds;
            let bounds = if full.width() > clip.width() || galley.rows.len() > 1 {
                full.intersect(clip)
            } else {
                full
            };
            if !bounds.is_positive() {
                return None;
            }
            let mask = cache.get(ContourKey {
                ink: InkKey(&fonts, galley),
                row,
                bounds,
                manager: &manager,
            })?;
            Some(Shape::image(
                mask.0.id(),
                mask.1.translate(pos.to_vec2()),
                Rect::from_min_max(Pos2::ZERO, pos2(1., 1.)),
                Color32::from_rgba_unmultiplied(5, 14, 25, edge),
            ))
        };
        if galley.rows.len() == 1 {
            return paint((0, &galley.rows[0]));
        }
        let lines = galley.rows.iter().enumerate().filter_map(paint).collect();
        Some(Shape::Vec(lines))
    })
}
pub(crate) fn title_text(
    painter: &Painter,
    pos: Pos2,
    galley: Arc<Galley>,
    color: Color32,
    edge: u8,
) {
    if let Some(shape) = contour_shape(painter, pos, &galley, edge) {
        painter.add(shape);
    }
    painter.galley(pos, galley, color);
}
#[cfg(test)]
mod contour_tests {
    use super::*;

    fn frame(ctx: &Context, ppp: f32, labels: &[String]) -> Vec<TextureId> {
        let mut input = RawInput::default();
        input
            .viewports
            .get_mut(&ViewportId::ROOT)
            .unwrap()
            .native_pixels_per_point = Some(ppp);
        let mut ids = Vec::new();
        let _ = ctx.run(input, |ctx| {
            ids.clear();
            let fonts = ctx.fonts(Clone::clone);
            let manager = ctx.tex_manager();
            for s in labels {
                let text = fonts.layout_no_wrap(s.clone(), semibold(13.), Color32::WHITE);
                let mask = ctx
                    .memory_mut(|m| {
                        m.caches.cache::<Contours>().get(ContourKey {
                            ink: InkKey(&fonts, &text),
                            row: 0,
                            bounds: text.rows[0].visuals.mesh_bounds,
                            manager: &manager,
                        })
                    })
                    .expect("test label should produce a contour");
                ids.push(mask.0.id());
            }
        });
        ids
    }

    #[test]
    fn editable_glass_stays_aligned_when_scrolled_or_selected() {
        let ctx = Context::default();
        crate::load_windows_fonts(&ctx);
        let wall = crate::contrast::Backdrop::new(&image::RgbaImage::from_pixel(
            8,
            8,
            image::Rgba([244, 244, 244, 255]),
        ));
        let optics = Optics {
            tint: 0.,
            ..Default::default()
        };
        let mut text = "Rain 节点 123 ".repeat(145);
        let mut offsets = Vec::new();
        for key in [None, Some(Key::End), Some(Key::Home), Some(Key::A)] {
            let mut input = RawInput::default();
            if let Some(key) = key {
                input.events.push(Event::Key {
                    key,
                    physical_key: None,
                    pressed: true,
                    repeat: false,
                    modifiers: if key == Key::A {
                        Modifiers::COMMAND
                    } else {
                        Modifiers::NONE
                    },
                });
            }
            let frame = ctx.run(input, |ctx| {
                crate::contrast::begin(ctx, Some(wall.clone()), &optics, 0.);
                CentralPanel::default().show(ctx, |ui| {
                    let r = Rect::from_min_size(pos2(24., 24.), vec2(180., 36.));
                    field(&Glass::new(&optics), ui, r, &mut text, "名称", Align::Min)
                        .request_focus();
                });
            });
            let mut mask = None;
            let mut labels = 0;
            for s in &frame.shapes {
                match &s.shape {
                    Shape::Mesh(m) if matches!(m.texture_id,TextureId::Managed(id) if id!=0) => {
                        assert!(m.calc_bounds().width() <= 186.);
                        mask = Some((s.clip_rect, m.calc_bounds()));
                    }
                    Shape::Text(line) if !line.galley.is_empty() => {
                        let (clip, bounds) = mask.expect("missing glass below edit");
                        assert_eq!(clip, s.clip_rect);
                        assert!(clip.expand(4.).contains_rect(bounds));
                        offsets.push(line.pos.x);
                        labels += 1;
                    }
                    _ => {}
                }
            }
            assert_eq!(labels, 1);
        }
        assert!(offsets[1] < offsets[2] - 1000., "{offsets:?}");
    }
    #[test]
    fn contour_page_return_scale_and_release() {
        let ctx = Context::default();
        crate::load_windows_fonts(&ctx);
        let label = [String::from("节点 191 ms")];
        let first = frame(&ctx, 1., &label)[0];
        let other = frame(&ctx, 1., &[String::from("设置")])[0];
        assert_ne!(other, first);
        assert_eq!(frame(&ctx, 1., &label)[0], first);
        let large = frame(&ctx, 1.5, &label)[0];
        assert_ne!(first, large);
        let live = |id| ctx.tex_manager().read().meta(id).is_some();
        assert!(!live(first) && !live(other) && live(large));
        for _ in 0..241 {
            frame(&ctx, 1.5, &[]);
        }
        assert!(!live(large));
    }

    #[test]
    fn contour_limits_evict_cold_text_and_protect_recent_labels() {
        let ctx = Context::default();
        crate::load_windows_fonts(&ctx);
        let short: Vec<_> = (0..Contours::MAX_ENTRIES)
            .map(|i| format!("{i:03}"))
            .collect();
        let first = frame(&ctx, 1., &short);
        let next = frame(&ctx, 1., &[short[0].clone(), String::from("new")]);
        assert_eq!(next[0], first[0]);
        assert!(ctx.tex_manager().read().meta(first[1]).is_none());
        let long: Vec<_> = (0..64)
            .map(|i| format!("{i}: {}", "W".repeat(110)))
            .collect();
        let added = frame(&ctx, 1., &long);
        let manager = ctx.tex_manager();
        let m = manager.read();
        assert!(m.meta(added[0]).is_none() && m.meta(*added.last().unwrap()).is_some());
        let textures: Vec<_> = m
            .allocated()
            .filter(|(_, t)| t.name == "rain-contour")
            .collect();
        assert!(textures.len() <= Contours::MAX_ENTRIES);
        assert!(textures.iter().map(|(_, t)| t.bytes_used()).sum::<usize>() <= Contours::MAX_BYTES);
    }
}

pub fn group_heading(ui: &Ui, r: Rect, s: &str, c: Color32) {
    if ui.is_rect_visible(r) {
        let (pos, g, _) = line_layout(ui, r, s, semibold(12.), c, Align2::LEFT_CENTER);
        title_text(
            &text_painter(ui),
            pos,
            g,
            c,
            crate::contrast::title_edge(ui.ctx(), r),
        );
    }
}
pub fn fit_font(ui: &Ui, r: Rect, s: &str, font: FontId, c: Color32, align: Align2) {
    if !ui.is_rect_visible(r) {
        return;
    }
    let (pos, galley, _) = line_layout(ui, r, s, font, c, align);
    glass_label(ui, pos, galley, c);
}
pub(crate) fn glass_label(ui: &Ui, pos: Pos2, galley: Arc<Galley>, color: Color32) {
    let bounds = galley.mesh_bounds.translate(pos.to_vec2());
    let edge = crate::contrast::title_edge(ui.ctx(), bounds);
    title_text(&text_painter(ui), pos, galley, color, edge);
}
fn line_layout(
    ui: &Ui,
    r: Rect,
    s: &str,
    font: FontId,
    c: Color32,
    align: Align2,
) -> (Pos2, Arc<Galley>, Rect) {
    let job = egui::text::LayoutJob {
        wrap: egui::text::TextWrapping {
            max_width: r.width(),
            max_rows: 1,
            break_anywhere: true,
            ..Default::default()
        },
        ..egui::text::LayoutJob::simple_singleline(s.into(), font, c)
    };
    let galley = ui.fonts(|f| f.layout_job(job));
    let ink = ink_bounds(ui.ctx(), &galley);
    let mut origin = align.align_size_within_rect(galley.size(), r).min;
    if ink.is_positive() {
        if align.y() == Align::Center {
            origin.y = r.center().y - ink.center().y;
        }
        if align.x() == Align::Center {
            origin.x = r.center().x - ink.center().x;
        }
    }
    (snap_text(ui, origin), galley, ink)
}

pub fn snap_text(ui: &Ui, pos: Pos2) -> Pos2 {
    let ppp = ui.ctx().pixels_per_point();
    pos2((pos.x * ppp).round() / ppp, (pos.y * ppp).round() / ppp)
}

/// A title and caption share one visual center with their neighboring control.
/// Keep a fixed gap between visible glyphs, including CJK/Latin combinations.
pub fn stacked_label(
    ui: &Ui,
    r: Rect,
    title: (&str, f32, Color32),
    caption: (&str, f32, Color32),
    gap: f32,
) -> Rect {
    stacked_text(
        ui,
        r,
        title,
        caption,
        gap,
        crate::contrast::title_edge(ui.ctx(), r),
    )
}
pub fn stacked_text(
    ui: &Ui,
    r: Rect,
    title: (&str, f32, Color32),
    caption: (&str, f32, Color32),
    gap: f32,
    edge: u8,
) -> Rect {
    let make = |(text, size, ink): (&str, f32, Color32)| {
        line_layout(ui, r, text, semibold(size), ink, Align2::LEFT_CENTER)
    };
    let (_, a, ab) = make(title);
    let (_, b, bb) = make(caption);
    let center = r.center().y;
    let bottom = center + (ab.height().max(0.) + gap) * 0.5;
    let top = center - (bb.height().max(0.) + gap) * 0.5;
    let detail = Rect::from_center_size(
        pos2(r.center().x, bottom),
        vec2(r.width(), bb.height().max(0.) + gap),
    );
    if ui.is_rect_visible(r) {
        let painter = text_painter(ui);
        for (g, y, ink, bounds) in [(a, top, title.2, ab), (b, bottom, caption.2, bb)] {
            if bounds.is_positive() {
                let pos = pos2(r.left(), y - bounds.center().y);
                title_text(&painter, snap_text(ui, pos), g, ink, edge);
            }
        }
    }
    detail
}

/// Lay out an icon + text as one centered object. Positive extent reserves
/// space on the left; a trailing activity indicator uses a negative extent.
pub(crate) fn paired_label(
    ui: &Ui,
    mut r: Rect,
    label: &str,
    size: f32,
    ink: Color32,
    icon: f32,
    gap: f32,
) -> (Pos2, Pos2, Arc<Galley>) {
    let center = r.center();
    let span = icon.abs() + gap;
    if icon > 0. {
        r.min.x += span;
    } else {
        r.max.x -= span;
    }
    let (pos, galley, ink) = line_layout(ui, r, label, semibold(size), ink, Align2::CENTER_CENTER);
    // Reflect the *snapped* text edge instead of centering an estimated
    // advance. Fractional DPI then cannot move the combined label off-axis.
    let glyph = if ink.is_positive() {
        let edge = pos.x + if icon > 0. { ink.right() } else { ink.left() };
        pos2(2. * center.x - edge + icon * 0.5, center.y)
    } else {
        center
    };
    (glyph, pos, galley)
}

pub struct EngineChoice {
    pub response: Response,
    pub label: &'static str,
    pub selected: bool,
    pub compatible: bool,
}

#[derive(Clone)]
pub struct Glass {
    pub o: Optics,
    pub ink: Color32,
    pub muted: Color32,
    pub faint: Color32,
    pub blue: Color32,
    pub green: Color32,
    pub alpha: f32,
    pub card_phase: f32,
    // egui transforms its meshes and callback viewports, but not the physical
    // track/knob coordinates captured inside a GPU callback.
    pub transform: egui::emath::TSTransform,
}
impl Glass {
    // Small colored text gets lost over the tinted background. Keep the
    // label legible and use a separate marker for the status.
    pub(crate) fn status_line(
        &self,
        ui: &Ui,
        mut r: Rect,
        text: &str,
        size: f32,
        marker: Option<Color32>,
    ) {
        if let Some(color) = marker {
            ui.painter()
                .circle_filled(r.left_center() + vec2(4., 0.), 3.5, color);
            r.min.x += 14.;
        }
        let ink = if marker.is_some() {
            self.ink
        } else {
            self.muted
        };
        fit(ui, r, text, size, ink, Align2::LEFT_CENTER)
    }
    pub fn new(o: &Optics) -> Self {
        let d = o.dark;
        let ink = Color32::WHITE;
        Self {
            o: o.clone(),
            ink,
            muted: Color32::from_white_alpha(235),
            faint: ink.gamma_multiply(if d { 0.085 } else { 0.047 }),
            blue: if d {
                Color32::from_rgb(122, 216, 255)
            } else {
                Color32::from_rgb(0, 59, 110)
            },
            green: if d {
                Color32::from_rgb(110, 240, 188)
            } else {
                Color32::from_rgb(0, 73, 53)
            },
            alpha: 1.,
            card_phase: 0.,
            transform: Default::default(),
        }
    }
    pub fn text(&self, ui: &Ui, r: Rect, s: impl AsRef<str>, size: f32) {
        fit_font(
            ui,
            r,
            s.as_ref(),
            semibold(size),
            self.ink,
            Align2::LEFT_CENTER,
        )
    }
    pub fn sub(&self, ui: &Ui, r: Rect, s: impl AsRef<str>) {
        fit(ui, r, s.as_ref(), 12., self.muted, Align2::LEFT_CENTER)
    }
    pub fn mid(&self, ui: &Ui, r: Rect, s: impl AsRef<str>, c: Color32) {
        fit_font(ui, r, s.as_ref(), semibold(13.), c, Align2::CENTER_CENTER)
    }
    pub fn card(&self, ui: &Ui, r: Rect) {
        if !ui.is_rect_visible(r) {
            return;
        }
        crate::contrast::surface(ui.ctx(), ui.layer_id(), r, &self.o, 0., false);
        let r = card_surface(r, self.card_phase);
        for (offset, blur) in [(17, 36), (26, 56)] {
            let shade = Shadow {
                offset: [0, offset],
                blur,
                spread: 0,
                color: Color32::from_black_alpha(20),
            };
            ui.painter().add(shade.as_shape(r, CornerRadius::same(20)));
        }
        ui.painter()
            .add(gpu_fx::glass_card_callback(r, 20., &self.o, self.alpha));
    }
    pub fn edit_surface(
        &self,
        ui: &Ui,
        frame: egui::layers::ShapeIdx,
        r: Rect,
        response: &Response,
    ) {
        let focus = animate_flag(ui, response.id.with("focus"), response.has_focus(), 0.16);
        ui.painter().set(
            frame,
            gpu_fx::button_callback(
                r,
                gpu_fx::ButtonGlass {
                    tint: None,
                    press: focus,
                    split: 0.,
                    radius: 12.,
                    selected: focus,
                },
                &self.o,
                self.alpha,
            ),
        );
    }
    // Static controls share the same optics as clear buttons, without a hit
    // target, hover animation or a separate black/white outline.
    pub fn inset(&self, ui: &Ui, r: Rect, radius: f32) {
        #[cfg(test)]
        ui.ctx().data_mut(|d| {
            d.get_temp_mut_or_default::<Vec<Rect>>(Id::new("glass-insets"))
                .push(self.transform * r)
        });
        self.choice_surface(ui, r, radius, 0., 0.);
    }
    pub fn hit(&self, ui: &Ui, id: impl Hash, r: Rect) -> Response {
        self.interact(ui, id, r, Sense::click())
    }
    pub fn button_hit(&self, ui: &Ui, id: impl Hash, r: Rect) -> Response {
        // The lens owns its pull gesture. A click-only target lets the outer
        // ScrollArea drag the whole page when the pointer leaves the button.
        self.interact(ui, id, r, Sense::click_and_drag())
    }
    fn interact(&self, ui: &Ui, id: impl Hash, r: Rect, sense: Sense) -> Response {
        #[cfg(test)]
        ui.ctx()
            .data_mut(|d| d.insert_temp(Id::new(("test-hit", &id)), r));
        ui.interact(r, ui.make_persistent_id(id), sense)
            .on_hover_cursor(CursorIcon::PointingHand)
    }
    pub fn button(&self, ui: &Ui, id: impl Hash, r: Rect, s: &str, _primary: bool) -> bool {
        // Ordinary actions share the theme glass; explicit coloured actions
        // use accent() or the connection control instead of a solid black fill.
        self.action(ui, id, r, s, false)
    }
    pub fn engine_grid(&self, ui: &Ui, choices: Vec<EngineChoice>, pitch: f32) {
        // Up to 16 visible rows per batch. The static grid skips
        // only cells whose lens is being drawn by the normal glass button path.
        const COLS: usize = crate::engine::Engine::ALL.len();
        for batch in choices.chunks(COLS * u16::BITS as usize) {
            let first = batch[0].response.rect;
            let grid = first.union(batch.last().unwrap().response.rect);
            let stride = vec2(batch[1].response.rect.left() - first.left(), pitch);
            let room = (stride - first.size()) * 0.5 - Vec2::splat(0.5);
            let mut moving = [0_u16; COLS];
            let mut surfaces = Vec::with_capacity(batch.len());
            let mut animated = Vec::new();
            for (i, choice) in batch.iter().enumerate() {
                let resp = &choice.response;
                let r = resp.rect;
                let (surface, press) = if choice.compatible {
                    let (lens, press) = self.button_motion(ui, resp, r);
                    // Keep the original spring and drag response, but fit them
                    // inside half the gap on each side. Hit targets never move.
                    let bounded = |d: f32, limit: f32| limit * (d / limit).tanh();
                    let extent = (lens.size() - r.size()) * 0.5;
                    let shift = lens.center() - r.center();
                    let offset = vec2(
                        bounded(shift.x, room.x * 0.6),
                        bounded(shift.y, room.y * 0.6),
                    );
                    let space = room - offset.abs();
                    let grow = vec2(bounded(extent.x, space.x), bounded(extent.y, space.y));
                    (r.expand2(grow).translate(offset), press)
                } else {
                    (r, 0.)
                };
                if surface != r || press != 0. || (resp.hovered() && choice.compatible) {
                    moving[i % COLS] |= 1 << (i / COLS);
                    animated.push((i, surface, press));
                } else {
                    ui.painter()
                        .add(Self::button_shadow().as_shape(r, CornerRadius::same(17)));
                }
                surfaces.push(surface);
            }
            let mut selected = [0_u16; COLS];
            let mut sliding = Vec::new();
            for (number, (row, rects)) in batch
                .chunks_exact(COLS)
                .zip(surfaces.chunks_exact(COLS))
                .enumerate()
            {
                // One moving glass selection, underneath the labels. A
                // rapid second change continues from the current position.
                if let Some(index) = row.iter().position(|c| c.selected) {
                    let x = slide_with(
                        ui,
                        row[0].response.id.with("selection"),
                        index as f32,
                        0.23,
                        |p| {
                            let t = p.clamp(0., 1.);
                            t * t * (3. - 2. * t)
                        },
                    );
                    let left = (x.floor() as usize).min(COLS - 1);
                    let right = (left + 1).min(COLS - 1);
                    let rim = rects[left].lerp_towards(&rects[right], x.fract());
                    let travel = (index as f32 - x).abs().min(1.);
                    if travel > 0.001 {
                        sliding.push((rim, travel));
                    } else {
                        selected[index] |= 1 << number;
                    }
                    #[cfg(test)]
                    ui.ctx().data_mut(|d| {
                        d.insert_temp(
                            Id::new(("review-rim", row[0].response.rect.top().to_bits())),
                            rim,
                        )
                    });
                }
            }
            ui.painter().add(gpu_fx::button_grid_callback(
                grid,
                first.size(),
                stride,
                moving,
                selected,
                &self.o,
                self.alpha,
            ));
            for (i, surface, press) in animated {
                let picked = (selected[i % COLS] >> (i / COLS)) & 1;
                self.choice_surface(
                    ui,
                    surface,
                    surface.height() * 0.5,
                    press,
                    f32::from(picked),
                );
            }
            for (rim, travel) in sliding {
                self.choice_surface(ui, rim, rim.height() * 0.5, travel, 1.);
            }
            for (row, rects) in batch.chunks_exact(COLS).zip(surfaces.chunks_exact(COLS)) {
                for (choice, &surface) in row.iter().zip(rects) {
                    let resp = &choice.response;
                    resp.widget_info(|| {
                        WidgetInfo::selected(
                            WidgetType::RadioButton,
                            resp.enabled(),
                            choice.selected,
                            choice.label,
                        )
                    });
                    if resp.has_focus() {
                        ui.painter().rect_stroke(
                            surface,
                            17,
                            Stroke::new(1_f32, self.ink.gamma_multiply(0.32)),
                            StrokeKind::Inside,
                        );
                    }
                    let ink = if choice.compatible {
                        self.ink
                    } else {
                        self.ink.gamma_multiply(0.48)
                    };
                    self.mid(ui, surface, choice.label, ink);
                    if !choice.compatible {
                        resp.clone().on_disabled_hover_text("当前内核未适配此协议");
                    }
                }
            }
        }
    }
    pub fn accent(&self, ui: &Ui, id: impl Hash, r: Rect, s: &str) -> bool {
        self.action(ui, id, r, s, true)
    }
    // GlassLayer: the pointer stretches the surface; the hit target stays put.
    fn button_motion(&self, ui: &Ui, resp: &Response, r: Rect) -> (Rect, f32) {
        let held = resp.is_pointer_button_down_on();
        let hover = u8::from(resp.hovered()) as f32;
        let long = r.width().max(r.height());
        let small = long <= 72.;
        let mut pull = Vec2::ZERO;
        if held {
            pull = ui.input(|i| {
                let pos = i.pointer.interact_pos().unwrap_or(r.center());
                let from = if small {
                    i.pointer.press_origin().unwrap_or(pos)
                } else {
                    r.clamp(pos)
                };
                let v = pos - from;
                let lim = if small {
                    4. + long * 0.15
                } else {
                    (3. + long * 0.04).min(10.)
                };
                v * (0.55 * lim / (lim + v.length() * 0.55))
            });
        }
        let (omega, zeta) = if held {
            (6. / (0.18 + long * 0.0005), 1.)
        } else {
            (12., 0.58)
        };
        // All five axes have the same lifetime. Read the clock and visit the
        // context store once per button, retaining independent velocities.
        let time = ui.input(|i| i.time);
        let pass = ui.ctx().cumulative_pass_nr();
        let targets = [
            (u8::from(held) as f32, 16., 0.6),
            (hover, 17., 0.42),
            (hover, 12., 0.34),
            (pull.x, omega, zeta),
            (pull.y, omega, zeta),
        ];
        let id = resp.id.with("button-springs");
        let axes = ui.ctx().data_mut(|d| {
            let enabled = d
                .get_temp::<bool>(Id::new("rain-motion-enabled"))
                .unwrap_or(true);
            let states = d.get_temp_mut_or_insert_with(id, || {
                targets.map(|(t, _, _)| (t, 0_f32, time, pass, t))
            });
            std::array::from_fn::<_, 5, _>(|i| {
                let (t, w, z) = targets[i];
                advance_spring(&mut states[i], (time, pass, enabled), t, w, z)
            })
        });
        if axes.iter().any(|a| a.2) {
            ui.ctx().request_repaint();
        }
        let press = axes[0].0.clamp(-0.12, 1.15);
        let grow = vec2(axes[1].0, axes[2].0);
        let axis = |(x, v, _): (f32, f32, bool), size: f32| {
            (
                x,
                1. + (0.5 * x.abs() / size.max(1.) + v.abs() * 0.00007).min(if small {
                    0.20
                } else {
                    0.12
                }),
            )
        };
        let (dx, sx) = axis(axes[3], r.width());
        let (dy, sy) = axis(axes[4], r.height());
        let scale = 1. + press * (0.08_f32.min(6. / long.max(1.)));
        let size =
            (r.size() * scale + grow * r.height() * 0.16) * vec2(sx / sy.sqrt(), sy / sx.sqrt());
        (
            Rect::from_center_size(r.center() + vec2(dx, dy), size),
            press,
        )
    }
    fn button_shadow() -> Shadow {
        Shadow {
            offset: [0, 3],
            blur: 8,
            spread: 0,
            color: Color32::from_black_alpha(27),
        }
    }
    fn button_surface(&self, ui: &Ui, r: Rect, tint: Option<Color32>, press: f32, split: f32) {
        self.control_surface(
            ui,
            r,
            gpu_fx::ButtonGlass {
                tint,
                press,
                split,
                radius: r.height() * 0.5,
                selected: 0.,
            },
        );
    }
    pub fn choice_surface(&self, ui: &Ui, r: Rect, radius: f32, press: f32, selected: f32) {
        self.control_surface(
            ui,
            r,
            gpu_fx::ButtonGlass {
                tint: None,
                press,
                split: 0.,
                radius,
                selected,
            },
        );
    }
    fn control_surface(&self, ui: &Ui, r: Rect, mut material: gpu_fx::ButtonGlass) {
        let gpu_fx::ButtonGlass {
            tint,
            split,
            radius,
            ..
        } = material;
        if !ui.is_rect_visible(r.expand(12.)) {
            return;
        }
        crate::contrast::surface(ui.ctx(), ui.layer_id(), r, &self.o, 0., tint.is_some());
        let shadow = Self::button_shadow();
        let mut body = r;
        body.max.x -= radius * 2.5 * split;
        ui.painter()
            .add(shadow.as_shape(body, CornerRadius::same(radius.round() as u8)));
        if split > 0.02 {
            let drop = Rect::from_center_size(
                r.right_center() - vec2(radius, 0.),
                Vec2::splat(radius * 2.),
            );
            ui.painter()
                .add(shadow.as_shape(drop, CornerRadius::same(radius.round() as u8)));
        }
        material.radius *= self.transform.scaling;
        let mut callback =
            gpu_fx::button_callback(self.transform * r, material, &self.o, self.alpha);
        callback.rect = r.expand(1.);
        ui.painter().add(callback);
    }
    fn action(&self, ui: &Ui, id: impl Hash, r: Rect, s: &str, accent: bool) -> bool {
        let resp = self.button_hit(ui, id, r);
        let (r, press) = self.button_motion(ui, &resp, r);
        let tint = if accent {
            Some(Color32::from_rgb(0, 158, 235))
        } else {
            None
        };
        self.button_surface(ui, r, tint, press, 0.);
        let ink = if accent { Color32::WHITE } else { self.ink };
        self.mid(ui, r.shrink2(vec2(4., 0.)), s, ink);
        resp.clicked()
    }
    pub fn update_button(&self, ui: &Ui, id: impl Hash, r: Rect, busy: bool) -> bool {
        let resp = self.button_hit(ui, id, r);
        let (r, press) = self.button_motion(ui, &resp, r);
        self.button_surface(ui, r, None, press, 0.);
        if busy {
            let (center, pos, galley) = paired_label(ui, r, "停止更新", 13., self.ink, 11.5, 7.);
            glass_label(ui, pos, galley, self.ink);
            let angle = ui.input(|i| (i.time * std::f64::consts::TAU) as f32);
            ui.painter().add(Shape::line(
                (0..=22)
                    .map(|i| center + Vec2::angled(angle + i as f32 * 0.215) * 5.)
                    .collect(),
                Stroke::new(
                    1.5_f32,
                    crate::contrast::ink(ui.ctx(), ui.layer_id(), r, self.ink),
                ),
            ));
            ui.ctx().request_repaint();
        } else {
            self.mid(ui, r, "更新订阅", self.ink);
        }
        resp.clicked()
    }
    pub fn interval_input(&self, ui: &mut Ui, r: Rect, text: &mut String) -> Response {
        self.button_surface(ui, r, None, 0., 0.);
        let mut child = ui.new_child(
            UiBuilder::new()
                .id_salt("interval")
                .max_rect(r)
                .layout(Layout::left_to_right(Align::Center)),
        );
        let margins = edit_margin(ui, text, 13., Align::Center);
        let response = glass_editor(&mut child, r, |child| {
            child.add_sized(
                r.size(),
                TextEdit::singleline(text)
                    .frame(false)
                    .font(semibold(13.))
                    .text_color(self.ink)
                    .char_limit(3)
                    .margin(margins)
                    .horizontal_align(Align::Center)
                    .vertical_align(Align::Center)
                    .min_size(r.size()),
            )
        });
        if response.changed() {
            text.retain(|v| v.is_ascii_digit());
        }
        let focus = slide(
            ui,
            response.id.with("focus"),
            u8::from(response.has_focus()) as f32,
            0.2,
        );
        if focus > 0.001 {
            ui.painter().rect_stroke(
                r.expand(1.),
                17,
                Stroke::new(1.4_f32, CONTROL_BLUE.gamma_multiply(0.75 * focus)),
                StrokeKind::Outside,
            );
        }
        response
    }
    pub fn page_arrow(&self, ui: &Ui, id: impl Hash, r: Rect, next: bool) -> bool {
        let resp =
            self.button_hit(ui, id, r)
                .on_hover_text(if next { "下一页" } else { "上一页" });
        let (glass, press) = self.button_motion(ui, &resp, r);
        self.button_surface(ui, glass, None, press, 0.);
        crate::icons::chevron(
            ui.painter(),
            glass.center(),
            if next { Vec2::X } else { -Vec2::X },
            4.,
            Stroke::new(1.5_f32, self.ink),
        );
        resp.clicked()
    }
    pub fn detail_button(&self, ui: &Ui, id: impl Hash, r: Rect) -> bool {
        let resp = self.button_hit(ui, id, r).on_hover_text("查看详细信息");
        let (r, press) = self.button_motion(ui, &resp, r);
        self.button_surface(ui, r, None, press, 0.);
        crate::icons::arrow(
            ui.painter(),
            r.center(),
            Vec2::X,
            11.,
            Stroke::new(1.4_f32, self.ink),
        );
        resp.clicked()
    }
    pub fn icon(&self, ui: &Ui, id: impl Hash, r: Rect, kind: IconKind, tip: &str) -> bool {
        let resp = self.button_hit(ui, id, r).on_hover_text(tip);
        if matches!(kind, IconKind::Wallpaper | IconKind::Close) {
            let (glass, press) = self.button_motion(ui, &resp, r.shrink(1.));
            self.button_surface(ui, glass, None, press, 0.);
            paint_icon(
                ui.painter(),
                glass.center(),
                if matches!(kind, IconKind::Close) {
                    16.
                } else {
                    13.
                },
                kind,
                self.ink,
            );
            return resp.clicked();
        }
        let k = animate_flag(ui, resp.id.with("hover"), resp.hovered(), 0.16);
        let press = animate_flag(
            ui,
            resp.id.with("down"),
            resp.is_pointer_button_down_on(),
            0.10,
        );
        let rr = r.expand(k - 2. * press);
        self.choice_surface(ui, rr, 11., press, 0.);
        paint_icon(
            ui.painter(),
            rr.center(),
            15. + k - 2. * press,
            kind,
            self.ink,
        );
        resp.clicked()
    }
    pub fn thumb(&self, ui: &Ui, r: Rect, mut c: gpu_fx::ControlLens) {
        if !ui.is_rect_visible(c.track.union(r).expand(12.)) {
            return;
        }
        let rail = c.track;
        let base = if self.o.dark {
            Color32::from_rgb(52, 53, 59)
        } else {
            Color32::from_rgb(198, 197, 201)
        };
        let radius = (rail.height() * 0.5).round() as u8;
        let fill = c.fill.clamp(0., 1.);
        ui.painter().rect_filled(
            rail,
            radius,
            if c.switch {
                base.lerp_to_gamma(c.color, fill)
            } else {
                base
            },
        );
        if !c.switch && fill > 0. {
            ui.painter().rect_filled(
                at(
                    rail,
                    0.,
                    0.,
                    (rail.width() * fill).max(rail.height()),
                    rail.height(),
                ),
                radius,
                c.color,
            );
        }
        c.track = self.transform * rail;
        let mut callback =
            gpu_fx::control_lens_callback(self.transform * r, c, self.o.dark, self.alpha);
        callback.rect = r.expand(20.);
        ui.painter().add(callback);
    }
    pub fn switch(&self, ui: &Ui, id: impl Hash, r: Rect, on: bool) -> bool {
        self.switch_input(ui, id, r, on, true)
    }
    // A busy owner only gates input. Ui::disable also tints the track,
    // while the GPU lens keeps its original colour.
    pub fn switch_input(&self, ui: &Ui, id: impl Hash, r: Rect, on: bool, ready: bool) -> bool {
        #[cfg(test)]
        ui.ctx()
            .data_mut(|d| d.insert_temp(Id::new(("test-hit", &id)), r));
        // Switch.tsx: 137x60 track, 81x51 knob, 4.5 padding, 47 travel.
        let ready = ready && ui.is_enabled();
        let id = ui.make_persistent_id(id);
        let resp = if ready {
            ui.interact(r, id, Sense::click_and_drag())
                .on_hover_cursor(CursorIcon::PointingHand)
        } else {
            ui.interact(r, id, Sense::hover())
        };
        let unit = 22. / 60.;
        let track = Rect::from_center_size(r.center(), vec2(137. * unit, 22.));
        let at_rest = u8::from(on) as f32;
        let drag_id = resp.id.with("switch-drag");
        let (now, pt, down, up, focus) = ui.input(|i| {
            (
                i.time,
                i.pointer.interact_pos(),
                i.pointer.primary_pressed(),
                i.pointer.primary_released(),
                i.focused,
            )
        });
        let mut gesture = ui.ctx().data(|d| d.get_temp::<Flick>(drag_id));
        let mut commit = ready && resp.clicked();
        if down && ready {
            gesture = pt
                .filter(|_| resp.is_pointer_button_down_on())
                .map(|p| Flick {
                    start: p.x,
                    moved: false,
                    trail: [(now, p.x)].into(),
                });
        }
        let mut target = at_rest;
        let mut dragging = false;
        if !ready || !focus || pt.is_none() || (!resp.is_pointer_button_down_on() && !up) {
            gesture = None;
        }
        if let (Some(d), Some(p)) = (&mut gesture, pt) {
            let dx = p.x - d.start;
            d.moved |= dx.abs() >= 3.;
            if d.trail.back().is_none_or(|v| v.1 != p.x) {
                d.trail.push_back((now, p.x));
                while d.trail.len() > 2 && now - d.trail[0].0 > 0.08 {
                    d.trail.pop_front();
                }
            }
            dragging = d.moved;
            if dragging {
                target = (at_rest + dx / (47. * unit)).clamp(0., 1.);
            }
            if up {
                let (time, x) = d.trail[0];
                let dt = (now - time) as f32;
                let speed = if dt > 0. && dt <= 0.16 {
                    (p.x - x) / dt
                } else {
                    0.
                };
                commit = !dragging
                    || (if speed.abs() >= 110. {
                        speed > 0.
                    } else {
                        target > 0.5
                    }) != on;
                gesture = None;
            }
        }
        let held = gesture.is_some();
        ui.ctx().data_mut(|data| {
            if let Some(d) = gesture {
                data.insert_temp(drag_id, d)
            } else {
                data.remove::<Flick>(drag_id)
            }
        });
        let (omega, zeta) = if dragging { (40., 1.) } else { (15., 0.7) };
        let k = spring(ui, resp.id.with("switch"), target, omega, zeta);
        let p = track.left_center() + vec2((45. + 47. * k) * unit, 0.);
        let stretch = spring(
            ui,
            resp.id.with("stretch"),
            if held || (k - target).abs() > 0.08 {
                1.
            } else {
                0.
            },
            16.,
            0.6,
        );
        let knob = Rect::from_center_size(p, vec2(81., 51.) * (unit * (1. + 0.55 * stretch)));
        self.thumb(
            ui,
            knob,
            gpu_fx::ControlLens {
                track,
                fill: k,
                color: CONTROL_BLUE,
                press: stretch,
                stretch: 0.,
                switch: true,
            },
        );
        commit
    }
    // One connection surface and hit target. Feedback stays inside the pill.
    pub fn connection_action(&self, ui: &Ui, r: Rect, phase: ConnectionPhase) -> bool {
        use ConnectionPhase::*;
        let connected = phase == Online;
        let pending = matches!(phase, Starting | Stopping);
        let resp = self.button_hit(ui, "connect", r);
        let now = ui.input(|i| i.time);
        let until = ui.ctx().data_mut(|d| {
            let (previous, deadline) =
                d.get_temp_mut_or_insert_with(resp.id.with("completion"), || (connected, 0_f64));
            if *previous != connected {
                *deadline = if connected { now + 0.74 } else { 0. };
                *previous = connected;
            }
            *deadline
        });
        let success = connected && now < until;
        let base = if connected {
            Color32::from_gray(40)
        } else {
            Color32::from_rgb(0, 158, 235)
        };
        let ink = self.ink;
        let (r, press) = self.button_motion(ui, &resp, r);
        let p = ui.painter();
        self.button_surface(ui, r, Some(base), press, 0.);
        let label = if phase == Stopping {
            "断开中"
        } else if pending {
            "连接中"
        } else if success {
            "已连接"
        } else if connected {
            "断开"
        } else {
            "连接"
        };
        let center = if pending || success {
            let indicator = if pending { 14.7 } else { 13.7 };
            let (center, pos, galley) = paired_label(ui, r, label, 14., ink, -indicator, 7.);
            text_painter(ui).galley(pos, galley, ink);
            center
        } else {
            fit_font(ui, r, label, semibold(14.), ink, Align2::CENTER_CENTER);
            r.center()
        };
        let stroke = Stroke::new(1.7_f32, ink);
        if pending {
            let arc: Vec<_> = (0..=24)
                .map(|i| center + Vec2::angled(now as f32 * 6. + i as f32 * 0.19) * 6.5)
                .collect();
            p.add(Shape::line(arc, stroke));
            ui.ctx().request_repaint();
        } else if success {
            p.add(Shape::line(
                vec![
                    center + vec2(-6., 0.),
                    center + vec2(-2., 4.),
                    center + vec2(6., -5.),
                ],
                stroke,
            ));
            ui.ctx()
                .request_repaint_after(std::time::Duration::from_secs_f64(until - now));
        }
        let clicked = resp.clicked();
        if phase == Starting {
            resp.on_hover_text("取消连接");
        }
        clicked
    }
    pub fn button_group(&self, ui: &Ui, r: Rect, labels: &[&str]) -> Option<usize> {
        let mut clicked = None;
        let hot = ui.rect_contains_pointer(r);
        let down = hot && ui.input(|i| i.pointer.primary_down());
        let press = spring(ui, "group-press", u8::from(down) as f32, 16., 0.6);
        self.button_surface(ui, r.expand(press), None, press, 0.);
        let inner = r.shrink(2.);
        for (i, label) in labels.iter().enumerate() {
            let item = tile(inner, i, labels.len(), 0.);
            let resp = self.hit(ui, ("log-actions", i), item);
            let hover = animate_flag(ui, resp.id.with("on"), resp.hovered(), 0.12);
            let down = animate_flag(
                ui,
                resp.id.with("press"),
                resp.is_pointer_button_down_on(),
                0.10,
            );
            if hover.max(down) > 0.001 {
                let lens = item.shrink(down);
                ui.painter().add(gpu_fx::tabs_callback(
                    lens,
                    r,
                    down,
                    item.height(),
                    &self.o,
                    self.alpha * hover.max(down),
                ));
            }
            fit_font(
                ui,
                item,
                label,
                semibold(13.),
                self.ink,
                Align2::CENTER_CENTER,
            );
            if resp.clicked() {
                clicked = Some(i);
            }
        }
        clicked
    }
    fn selection_lens(
        &self,
        _ui: &Ui,
        track: Rect,
        lens: Rect,
        motion: f32,
        rest_height: f32,
    ) -> PaintCallback {
        #[cfg(test)]
        _ui.ctx().data_mut(|d| {
            d.get_temp_mut_or_default::<Vec<(Rect, Rect, f32)>>(Id::new("glass-selections"))
                .push((track, lens, motion))
        });
        gpu_fx::tabs_callback(lens, track, motion, rest_height, &self.o, self.alpha)
    }
    pub fn navigation(
        &self,
        ui: &Ui,
        id: impl Hash,
        track: Rect,
        names: &[String],
        active: &mut usize,
    ) -> bool {
        if names.is_empty() {
            return false;
        }
        let before = *active;
        *active = (*active).min(names.len() - 1);
        let base = ui.make_persistent_id(&id);
        // Clicks, labels and glass share one grid, including during a retarget.
        let gap = 4.;
        let inner = track.shrink(gap);
        let pitch = (inner.height() + gap) / names.len() as f32;
        let rows = |i: f32| {
            Rect::from_min_size(
                inner.min + vec2(0., pitch * i),
                vec2(inner.width(), pitch - gap),
            )
        };
        ui.painter().add(gpu_fx::selection_track_callback(
            track,
            pitch * 0.5,
            &self.o,
            self.alpha,
        ));
        let mut hovering = Vec::new();
        for i in 0..names.len() {
            let response = self.hit(ui, base.with(i), rows(i as f32));
            hovering.push(slide(
                ui,
                base.with(("hover", i)),
                u8::from(response.hovered()) as f32,
                0.2,
            ));
            if response.clicked() {
                *active = i;
            }
        }
        // Sidebar glass only translates. No velocity overshoot, stretch or
        // press kick, including when the current tab is clicked repeatedly.
        let target = *active as f32 * pitch;
        let position = slide(ui, base.with("position"), target, 0.245);
        let lens = rows(0.).translate(vec2(0., position));
        let motion = ((target - position).abs() / (pitch * 0.5)).min(1.);
        let refracting = motion > 0.02;
        let glass = self.selection_lens(
            ui,
            track,
            lens,
            if refracting { motion } else { 0. },
            lens.height(),
        );
        ui.painter().add(glass);
        for (i, name) in names.iter().enumerate() {
            let line = rows(i as f32);
            let color = if i == *active && !refracting {
                self.ink
            } else {
                self.muted.lerp_to_gamma(self.ink, hovering[i])
            };
            self.mid(ui, line, name, color);
        }
        #[cfg(test)]
        ui.ctx().data_mut(|d| {
            d.insert_temp(Id::new("nav-glass"), (track, lens, motion));
        });
        before != *active
    }
    pub fn tabs(
        &self,
        ui: &Ui,
        id: impl Hash,
        r: Rect,
        items: &[&str],
        active: &mut usize,
    ) -> bool {
        self.tabs_action(ui, id, r, items, active, false)
    }
    pub fn tabs_action(
        &self,
        ui: &Ui,
        id: impl Hash,
        r: Rect,
        items: &[&str],
        active: &mut usize,
        accept_reselect: bool,
    ) -> bool {
        if items.is_empty() {
            return false;
        }
        let base = ui.make_persistent_id(&id);
        let mut committed = false;
        *active = (*active).min(items.len() - 1);
        let before = *active;
        let gap = 4. * (items.len() - 1) as f32;
        let key = base.with("finger");
        // A restore or DPI transition can yield a one-point track even on a
        // full-size window. Never send invalid geometry to the lens spring or
        // let a drag captured before the collapse commit when the bar returns.
        if !r.is_finite() || r.width() < 9. + gap || r.height() < 9. {
            ui.ctx().data_mut(|d| d.remove::<TabPress>(key));
            return false;
        }
        let widths: Vec<f32> = items.iter().map(|s| option_width(ui, s)).collect();
        let full = widths.iter().sum::<f32>();
        let r = Rect::from_min_size(r.min, vec2(r.width().min(full + 8. + gap), r.height()));
        let inner = r.shrink(4.);
        ui.painter().add(gpu_fx::selection_track_callback(
            r, 18., &self.o, self.alpha,
        ));
        let scale = (inner.width() - gap).max(1.) / full;
        let mut left = inner.left();
        let slots: Vec<_> = widths
            .iter()
            .map(|&width| {
                let slot = Rect::from_min_size(
                    pos2(left, inner.top()),
                    vec2(width * scale, inner.height()),
                );
                left = slot.right() + 4.;
                slot
            })
            .collect();
        #[cfg(test)]
        ui.ctx()
            .data_mut(|d| d.insert_temp(Id::new(("test-tabs", &id)), slots.clone()));
        let (time, pt, down, held, up, cancel) = ui.input(|i| {
            (
                i.time,
                i.pointer.interact_pos(),
                i.pointer.primary_pressed(),
                i.pointer.primary_down(),
                i.pointer.primary_released(),
                !i.focused
                    || i.key_pressed(Key::Escape)
                    || (i.events.contains(&Event::PointerGone) && !i.pointer.primary_released()),
            )
        });
        let mut finger = ui.ctx().data(|d| d.get_temp::<TabPress>(key));
        if down || cancel || (!held && !up) {
            finger = None;
        }
        let mut hovered = None;
        for (i, s) in items.iter().enumerate() {
            let resp = ui
                .interact(slots[i], base.with(i), Sense::click_and_drag())
                .on_hover_cursor(CursorIcon::PointingHand);
            if resp.hovered() {
                hovered = Some(i);
            }
            if resp.clicked() && !cancel {
                *active = i;
                committed = true;
            }
            if down && resp.is_pointer_button_down_on() && !cancel {
                finger = Some(TabPress {
                    index: i,
                    x: pt.unwrap_or(slots[i].center()).x,
                    since: time,
                    moved: false,
                    open: i == before,
                });
                resp.request_focus();
            }
            if resp.has_focus() && !held && !up && !cancel {
                let delta = ui.input_mut(|input| {
                    if input.consume_key(Modifiers::NONE, Key::ArrowRight) {
                        1
                    } else if input.consume_key(Modifiers::NONE, Key::ArrowLeft) {
                        items.len() - 1
                    } else {
                        0
                    }
                });
                if delta != 0 {
                    *active = (i + delta) % items.len();
                    ui.memory_mut(|m| m.request_focus(base.with(*active)));
                }
                if resp.clicked() {
                    *active = i;
                }
            }
            if slots[i].width() + 1. < widths[i] && !held {
                resp.on_hover_text(*s);
            }
        }
        let mut drag = None;
        let mut detached = false;
        let mut spawn = false;
        if let (Some(f), Some(pos)) = (&mut finger, pt) {
            f.moved |= (pos.x - f.x).abs() >= 4.;
            if !f.open && (f.moved || time - f.since >= 0.1) {
                f.open = true;
                spawn = true;
            }
            if !f.open {
                ui.ctx()
                    .request_repaint_after(std::time::Duration::from_secs_f64(
                        (0.1 - (time - f.since)).max(0.),
                    ));
            }
            let near = slots
                .iter()
                .enumerate()
                .min_by(|a, b| {
                    (a.1.center().x - pos.x)
                        .abs()
                        .total_cmp(&(b.1.center().x - pos.x).abs())
                })
                .unwrap()
                .0;
            if up {
                if f.moved || (r.contains(pos) && near == f.index) {
                    *active = near;
                    committed = true;
                    ui.memory_mut(|m| m.request_focus(base.with(near)));
                }
            } else if f.open {
                detached = f.index != before;
                let mut goal = slots[near];
                if f.moved || detached {
                    let h = goal.width().min(inner.width()) * 0.5;
                    let left = inner.left() + h;
                    goal.set_center(pos2(
                        pos.x.clamp(left, (inner.right() - h).max(left)),
                        inner.center().y,
                    ));
                }
                drag = Some(goal);
            }
        }
        if up || !held || pt.is_none() {
            finger = None;
        }
        ui.ctx().data_mut(|d| {
            if let Some(f) = finger {
                d.insert_temp(key, f)
            } else {
                d.remove::<TabPress>(key)
            }
        });
        let dest = drag.unwrap_or(slots[*active]);
        let (omega, zeta) = if drag.is_some() {
            (40., 0.999)
        } else {
            (14., 0.75)
        };
        if spawn && detached {
            let pass = ui.ctx().cumulative_pass_nr();
            for (name, v) in [
                ("position", dest.center().x - inner.left()),
                ("width", dest.width()),
                ("lens-travel", 1.),
                ("bud", 0.),
            ] {
                let id = ui.make_persistent_id(base.with(name));
                ui.ctx()
                    .data_mut(|data| data.insert_temp(id, (v, 0_f32, time, pass, v)));
            }
        }
        let x = spring(
            ui,
            base.with("position"),
            dest.center().x - inner.left(),
            omega,
            zeta,
        );
        let width =
            spring(ui, base.with("width"), dest.width(), omega, zeta).clamp(1., inner.width());
        let slot = Rect::from_center_size(
            pos2(inner.left() + x, inner.center().y),
            vec2(width, inner.height()),
        );
        let distance = (dest.center().x - slot.center().x).abs() / dest.width().max(1.);
        let travel = spring(
            ui,
            base.with("lens-travel"),
            if drag.is_some() || distance > 0.06 {
                1.
            } else {
                0.
            },
            16.,
            0.6,
        )
        .clamp(-0.12, 1.15);
        let bud = spring(ui, base.with("bud"), 1., 16., 0.6).clamp(0., 1.15);
        let lens = Rect::from_center_size(
            slot.center(),
            slot.size() * vec2(1. + 0.12 * travel, 1. + 0.35 * travel) * bud,
        );
        let visible = lens.height() > 0.5 && ui.is_rect_visible(lens.expand(20.));
        let refracting = travel > 0.02;
        let surface = ui.painter().add(Shape::Noop);
        for (i, s) in items.iter().enumerate() {
            let hot = slide(
                ui,
                base.with(("hot", i)),
                u8::from(hovered == Some(i) || (*active == i && travel < 0.12)) as f32,
                0.2,
            );
            let color = self.muted.lerp_to_gamma(self.ink, hot);
            let (pos, galley, _) = line_layout(
                ui,
                slots[i].shrink2(vec2(4., 0.)),
                s,
                semibold(12.),
                color,
                Align2::CENTER_CENTER,
            );
            glass_label(ui, pos, galley, color);
        }
        if visible {
            let glass = self.selection_lens(
                ui,
                r,
                lens,
                if refracting { travel } else { 0. },
                slot.height() * bud,
            );
            // Keep the native text above the moving glass on every frame.
            ui.painter().set(surface, glass);
        }
        before != *active || (accept_reselect && committed)
    }
}
