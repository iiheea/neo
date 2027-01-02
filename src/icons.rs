use egui::*;
fn rgba(r: u8, g: u8, b: u8, a: u8) -> Color32 {
    Color32::from_rgba_unmultiplied(r, g, b, a)
}
pub(crate) fn flag_pixels(i: usize) -> ColorImage {
    let pack = include_bytes!("../assets/flags.bin");
    let offset = |n: usize| u32::from_le_bytes(pack[n * 4..n * 4 + 4].try_into().unwrap()) as usize;
    let pixels = image::load_from_memory(&pack[offset(i)..offset(i + 1)])
        .expect("tested flag data")
        .into_rgba8();
    ColorImage::from_rgba_unmultiplied([48, 32], pixels.as_raw())
}
pub fn paint_flag(painter: &Painter, rect: Rect, code: &str) -> bool {
    let Some(i) = crate::regions::index(code) else {
        return false;
    };
    if !painter.clip_rect().intersects(rect) {
        return true;
    }
    // Use 32 slots per texture; invisible regions cost no pixel buffers.
    let ctx = painter.ctx();
    let id = Id::new(("flag", i));
    let (texture, uv) = ctx
        .data(|d| d.get_temp::<(TextureId, Rect)>(id))
        .unwrap_or_else(|| {
            let index = ctx.data_mut(|d| {
                let next = d.get_temp_mut_or_default::<usize>(Id::new("rain-flag-slot"));
                let n = *next;
                *next += 1;
                n
            });
            let page = Id::new(("rain-flag-page", index / 32));
            let mut texture = ctx
                .data(|d| d.get_temp::<TextureHandle>(page))
                .unwrap_or_else(|| {
                    let handle = ctx.load_texture(
                        "flags",
                        ColorImage::new([416, 144], Color32::TRANSPARENT),
                        TextureOptions::LINEAR,
                    );
                    ctx.data_mut(|d| d.insert_temp(page, handle.clone()));
                    handle
                });
            let x = index % 8 * 52 + 2;
            let y = index % 32 / 8 * 36 + 2;
            texture.set_partial([x, y], flag_pixels(i), TextureOptions::LINEAR);
            let min = pos2(x as f32, y as f32);
            let norm = |p: Pos2| (p.to_vec2() / texture.size_vec2()).to_pos2();
            let uv = Rect::from_min_max(norm(min), norm(min + vec2(48., 32.)));
            let cell = (texture.id(), uv);
            ctx.data_mut(|d| d.insert_temp(id, cell));
            cell
        });
    painter.image(texture, rect, uv, Color32::WHITE);
    if code.eq_ignore_ascii_case("np") {
        return true;
    }
    painter.rect_stroke(
        rect,
        (rect.height() * 0.18).round(),
        Stroke::new(0.65_f32, rgba(255, 255, 255, 42)),
        StrokeKind::Inside,
    );
    true
}

#[derive(Clone, Copy)]
pub enum IconKind {
    Wallpaper,
    Refresh,
    Stop,
    ChevronRight,
    Close,
}

// Quantize the axis once for the entire symbol. A horizontal/vertical
// LineSegment gets rounded by egui independently of the diagonal wings,
// so all parts below use paths with a shared tip instead.
fn arrow_center(painter: &Painter, center: Pos2) -> Pos2 {
    let scale = painter.ctx().pixels_per_point() * 2.;
    pos2(
        (center.x * scale).round() / scale,
        (center.y * scale).round() / scale,
    )
}
fn arrow_head(painter: &Painter, tip: Pos2, axis: Vec2, wing: f32, stroke: Stroke) {
    let root = tip - axis * wing;
    let side = axis.rot90() * wing;
    painter.add(Shape::line(vec![root - side, tip, root + side], stroke));
}

pub fn arrow(painter: &Painter, center: Pos2, axis: Vec2, length: f32, stroke: Stroke) {
    let mid = arrow_center(painter, center);
    let tip = mid + axis * (length * 0.5);
    painter.add(Shape::line(vec![mid - axis * (length * 0.5), tip], stroke));
    arrow_head(painter, tip, axis, length * 0.34, stroke);
}

pub fn chevron(painter: &Painter, center: Pos2, axis: Vec2, wing: f32, stroke: Stroke) {
    let mid = arrow_center(painter, center);
    arrow_head(painter, mid + axis * (wing * 0.5), axis, wing, stroke);
}

pub fn paint_icon(painter: &Painter, center: Pos2, size: f32, kind: IconKind, color: Color32) {
    let color = crate::contrast::ink(
        painter.ctx(),
        painter.layer_id(),
        Rect::from_center_size(center, Vec2::splat(size)),
        color,
    );
    let s = size * 0.5;
    let st = Stroke::new((size * 0.078).clamp(0.95, 1.6), color);
    let p = |nx: f32, ny: f32| Pos2::new(center.x + nx * s, center.y + ny * s);

    match kind {
        IconKind::Wallpaper => {
            for (x, y) in [(0.34, -0.38), (-0.34, 0.38)] {
                painter.line_segment([p(-0.77, y), p(x - 0.22, y)], st);
                painter.line_segment([p(x + 0.22, y), p(0.77, y)], st);
                painter.circle_stroke(p(x, y), s * 0.22, st);
            }
        }
        IconKind::Stop => {
            painter.rect_filled(
                Rect::from_center_size(center, Vec2::splat(size * 0.56)),
                2.,
                color,
            );
        }
        IconKind::Refresh => {
            let center = arrow_center(painter, center);
            let end = std::f32::consts::TAU - std::f32::consts::FRAC_PI_6;
            let tip = center + Vec2::angled(end) * (s * 0.72);
            let tangent = Vec2::angled(end + std::f32::consts::FRAC_PI_2);
            let mut arc = Vec::with_capacity(42);
            for i in 0..40 {
                let angle = lerp(0.56..=end - 0.21, i as f32 / 39.);
                arc.push(center + Vec2::angled(angle) * (s * 0.72));
            }
            // The final chord and the head now share the very same tangent.
            arc.push(tip - tangent * (s * 0.08));
            arc.push(tip);
            painter.add(Shape::line(arc, st));
            arrow_head(painter, tip, tangent, s * 0.30, st);
        }
        IconKind::ChevronRight => chevron(painter, center, Vec2::X, s * 0.48, st),
        IconKind::Close => {
            painter.line_segment([p(-0.47, -0.47), p(0.47, 0.47)], st);
            painter.line_segment([p(-0.47, 0.47), p(0.47, -0.47)], st);
        }
    }
}
