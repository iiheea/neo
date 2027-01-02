use crate::{
    app::{Dialog, RainApp},
    glass::*,
    icons::{IconKind as I, paint_flag},
    model::*,
    runtime::Job,
    scroll::SoftScroll,
};
use egui::*;

#[derive(Debug)]
pub(crate) struct NodeToolbar {
    pub header: f32,
    pub source: Rect,
    pub status: Rect,
    pub actions: [Rect; 3],
    pub pager: Option<[Rect; 2]>,
    pub per_page: usize,
}
impl NodeToolbar {
    pub fn new(width: f32, sources: usize) -> Self {
        let usable = width - 34.;
        // Progress changes the label only. Changing the budget here would
        // also move both filters and, near a breakpoint, the entire grid.
        let button = ((usable - 12.) / 3.).min(106.);
        let actions_width = button * 3. + 12.;
        let controls = 212. + 8. + actions_width;
        let source_min = if sources > 1 { 166. } else { 90. };
        let rows = if usable >= controls + 8. + source_min {
            1
        } else if usable >= controls {
            2
        } else {
            3
        };
        let source_y = if rows == 1 {
            17.
        } else {
            63. + if rows == 3 { 46. } else { 0. }
        };
        let source_budget = if rows == 1 {
            usable - controls - 8.
        } else {
            usable
        };
        let mut per_page = (source_budget / 124.).floor().clamp(1., 5.) as usize;
        let paged = sources > per_page;
        if paged {
            per_page = ((source_budget - 76.) / 124.).floor().clamp(1., 5.) as usize;
        }
        let source_width =
            (per_page as f32 * 124.).min(source_budget - if paged { 76. } else { 0. });
        let source = Rect::from_min_size(pos2(17., source_y), vec2(source_width, 36.));
        let pager = paged.then(|| {
            [
                Rect::from_min_size(pos2(source.right() + 6., source_y), vec2(32., 36.)),
                Rect::from_min_size(pos2(source.right() + 44., source_y), vec2(32., 36.)),
            ]
        });
        let status_x = if rows == 3 {
            17.
        } else {
            width - 17. - controls
        };
        let status = Rect::from_min_size(pos2(status_x, 17.), vec2(212., 36.));
        let action_x = width - 17. - actions_width;
        let action_y = if rows == 3 { 63. } else { 17. };
        Self {
            header: 68. + (rows - 1) as f32 * 46.,
            source,
            status,
            pager,
            per_page,
            actions: [
                Rect::from_min_size(pos2(action_x, action_y), vec2(button, 36.)),
                Rect::from_min_size(pos2(action_x + button + 6., action_y), vec2(button, 36.)),
                Rect::from_min_size(
                    pos2(action_x + 2. * (button + 6.), action_y),
                    vec2(button, 36.),
                ),
            ],
        }
    }
}

pub(crate) fn badge_width(ui: &Ui, text: &str, font: FontId) -> f32 {
    ui.painter()
        .layout_no_wrap(text.to_owned(), font, Color32::WHITE)
        .size()
        .x
        .ceil()
}
const DELAY_SIZE: f32 = 12.5;
pub(crate) fn delay_pill(ui: &Ui, g: &Glass, r: Rect, ms: i32) {
    if !ui.is_rect_visible(r) {
        return;
    }
    let color = if ms == 0 { g.muted } else { latency(ms) };
    let text = delay(ms);
    let dot = badge_width(ui, &text, semibold(DELAY_SIZE)) + 19. <= r.width();
    delay_badge(ui, r, &text, color, DELAY_SIZE, dot);
}
fn delay_badge(ui: &Ui, r: Rect, text: &str, color: Color32, size: f32, dot: bool) {
    delay_backing(ui, r, color);
    let (center, pos, galley) = paired_label(
        ui,
        r.shrink2(vec2(if dot { 4. } else { 2. }, 0.)),
        text,
        size,
        color,
        if dot { 6. } else { 0. },
        if dot { 5. } else { 0. },
    );
    if dot {
        ui.painter().circle_filled(center, 3., color);
    }
    text_painter(ui).galley(pos, galley, color);
}
pub(crate) fn service_reading(ui: &Ui, g: &Glass, r: Rect, up: bool, v: i32, size: f32) {
    let text = if up {
        crate::probes::service_label(v)
    } else {
        "未连接".into()
    };
    if !up || v == 0 {
        fit_font(ui, r, &text, semibold(size), g.muted, Align2::CENTER_CENTER);
        return;
    }
    let width = (badge_width(ui, &text, semibold(size)) + 12.).min(r.width());
    let badge = Rect::from_center_size(r.center(), vec2(width, 22.));
    delay_badge(ui, badge, &text, service_ink(up, v, g.muted), size, false);
}
fn stat(ui: &Ui, g: &Glass, r: Rect, label: &str, value: &str) {
    g.inset(ui, r, 12.);
    // Keep both baselines aligned across adjacent tiles. A missing value
    // (a short dash) must not move its heading or the next real reading.
    let inner = r.shrink2(vec2(10., 3.));
    let lane = inner.height() * 0.5;
    fit(
        ui,
        at(inner, 0., 0., inner.width(), lane),
        label,
        11.,
        g.muted,
        Align2::LEFT_CENTER,
    );
    fit(
        ui,
        at(inner, 0., lane, inner.width(), lane),
        value,
        12.,
        g.ink,
        Align2::LEFT_CENTER,
    );
}
pub fn amount(s: &Subscription) -> String {
    match (s.usage.quota, s.usage.remaining) {
        (Some((used, 0)), _) => bytes(used),
        (Some((used, total)), _) => format!("{} / {}", bytes(used), bytes(total)),
        (None, Some(left)) => format!("剩余 {}", bytes(left)),
        (None, None) => "无".into(),
    }
}
pub fn spline(vals: &[f32]) -> Vec<f32> {
    if vals.len() < 2 {
        return vals.to_vec();
    }
    let slope: Vec<_> = vals.windows(2).map(|p| p[1] - p[0]).collect();
    let mut m = vec![0.; vals.len()];
    m[0] = slope[0];
    m[vals.len() - 1] = *slope.last().unwrap();
    for i in 1..vals.len() - 1 {
        if slope[i - 1] * slope[i] > 0. {
            m[i] = (slope[i - 1] + slope[i]) * 0.5;
        }
    }
    for (i, &s) in slope.iter().enumerate() {
        if s == 0. {
            m[i] = 0.;
            m[i + 1] = 0.;
        } else {
            let h = (m[i] / s).hypot(m[i + 1] / s);
            if h > 3. {
                m[i] *= 3. / h;
                m[i + 1] *= 3. / h;
            }
        }
    }
    let mut out = Vec::with_capacity(slope.len() * 8 + 1);
    for i in 0..slope.len() {
        for j in 0..8 {
            let t = j as f32 / 8.;
            let u = 1. - t;
            out.push(
                (1. + 2. * t) * u * u * vals[i]
                    + t * u * u * m[i]
                    + t * t * (1. + 2. * u) * vals[i + 1]
                    - t * t * u * m[i + 1],
            );
        }
    }
    out.push(*vals.last().unwrap());
    out
}
// The time axis fills the card. Keep strokes and the end marker independent
// of its width, including when the window moves between monitors.
const DOWN: Color32 = Color32::from_rgb(10, 132, 255);
const UP: Color32 = Color32::from_rgb(48, 209, 88);
#[derive(Clone)]
struct TrafficPlot {
    bounds: Rect,
    series: [Vec<f32>; 2],
    shapes: Vec<Shape>,
}
fn traffic_plot(r: Rect, series: &[Vec<f32>; 2]) -> TrafficPlot {
    let scale = (r.height() / 104.).min(r.width() / 12.);
    let area = r.shrink2(vec2(6. * scale, 0.));
    let mut shapes = Vec::new();
    let mut lines = Vec::new();
    let max = series.iter().flatten().copied().fold(20_f32, f32::max) * 1.18;
    for (values, (c, alpha, line, halo, dot)) in series
        .iter()
        .zip([(DOWN, 0.30, 2.3, 5.5, 2.8), (UP, 0.22, 1.85, 4.5, 2.3)])
    {
        if values.is_empty() {
            continue;
        }
        let samples = spline(values);
        let last = samples.len() - 1;
        let step = area.width() / last.max(1) as f32;
        let points: Vec<_> = samples
            .into_iter()
            .enumerate()
            .map(|(i, v)| {
                pos2(
                    area.right() - step * (last - i) as f32,
                    area.top() + (94. - v / max * 84.) * scale,
                )
            })
            .collect();
        let mut wash = Mesh::default();
        let height = points
            .iter()
            .map(|p| area.bottom() - p.y)
            .fold(1_f32, f32::max);
        for (i, pt) in points.iter().enumerate() {
            wash.colored_vertex(
                *pt,
                c.gamma_multiply(0.01 + (alpha - 0.01) * (area.bottom() - pt.y) / height),
            );
            wash.colored_vertex(pos2(pt.x, area.bottom()), c.gamma_multiply(0.01));
            if i > 0 {
                let j = (i * 2 - 2) as u32;
                wash.add_triangle(j, j + 1, j + 2);
                wash.add_triangle(j + 1, j + 3, j + 2);
            }
        }
        let end = *points.last().unwrap();
        if points.len() > 1 {
            shapes.push(Shape::mesh(wash));
            lines.push(Shape::line(
                points,
                Stroke::new(
                    line * scale,
                    if c == UP { c.gamma_multiply(0.88) } else { c },
                ),
            ));
        }
        lines.push(Shape::circle_filled(
            end,
            halo * scale,
            c.gamma_multiply(0.2),
        ));
        lines.push(Shape::circle_filled(end, dot * scale, c));
    }
    shapes.extend(lines);
    TrafficPlot {
        bounds: r,
        series: series.clone(),
        shapes,
    }
}
#[test]
fn traffic_keeps_full_time_axis_and_end_markers_inside_card() {
    for width in [315., 460., 906., 1712.] {
        let rect = Rect::from_min_size(pos2(26.25, 60.), vec2(width, 104.));
        for count in [0, 1, 2, 7, 60] {
            let mut samples = vec![0.; count];
            if count > 0 {
                samples[count / 2] = 80_000_000.;
            }
            let plot = traffic_plot(rect, &[samples, vec![0.; count]]);
            let mut strokes = 0;
            let mut marks = 0;
            for shape in &plot.shapes {
                match shape {
                    Shape::Path(path) => {
                        strokes += 1;
                        assert!(path.points[0].x - rect.left() < 8.);
                        assert!(rect.right() - path.points.last().unwrap().x < 8.);
                        assert!(path.points.iter().all(|&point| rect.contains(point)));
                    }
                    Shape::Circle(dot) => {
                        marks += 1;
                        assert!(rect.right() - dot.center.x < 8.);
                        assert!(rect.contains_rect(shape.visual_bounding_rect()));
                    }
                    _ => {}
                }
            }
            assert_eq!(strokes, if count < 2 { 0 } else { 2 });
            assert_eq!(marks, if count == 0 { 0 } else { 4 });
        }
    }
}

fn chart(ui: &Ui, r: Rect, series: &[Vec<f32>; 2]) {
    if !ui.is_rect_visible(r) {
        return;
    }
    let key = ui.make_persistent_id("rate-curves");
    let shapes = ui.ctx().data_mut(|data| {
        let cache = data.get_temp_mut_or_insert_with(key, || traffic_plot(r, series));
        if cache.bounds != r || &cache.series != series {
            *cache = traffic_plot(r, series);
        }
        cache.shapes.clone()
    });
    ui.painter().extend(shapes);
}

#[derive(Clone)]
struct UsageColumn {
    bounds: Rect,
    fraction: f32,
    hover: f32,
    shape: Shape,
}
fn usage_column(bar: Rect, fraction: f32, hover: f32) -> UsageColumn {
    let h = bar.height() * fraction;
    let radius = 6_f32.min(bar.width() * 0.5).min(h);
    let mut mesh = Mesh::default();
    let base = bar.bottom();
    let count = (h.ceil() as usize).max(1);
    mesh.reserve_vertices(2 * (count + 1));
    mesh.reserve_triangles(2 * count);
    for j in 0..=count {
        let t = j as f32 / count as f32;
        let color = heat(t * fraction).lerp_to_gamma(Color32::WHITE, 0.15 * hover);
        let depth = (radius - h * (1. - t)).max(0.);
        let inset = radius - (radius * radius - depth * depth).max(0.).sqrt();
        mesh.colored_vertex(pos2(bar.left() + inset, base - t * h), color);
        mesh.colored_vertex(pos2(bar.right() - inset, base - t * h), color);
        if j > 0 {
            let a = (2 * j - 2) as u32;
            mesh.add_triangle(a, a + 1, a + 2);
            mesh.add_triangle(a + 1, a + 3, a + 2)
        }
    }
    UsageColumn {
        bounds: bar,
        fraction,
        hover,
        shape: Shape::mesh(mesh),
    }
}

// The date in Profile.daily is a local calendar day since 1970, not a
// UTC timestamp. Do not shift it through the timezone a second time.
fn usage_label(day: u64, total: u64) -> Option<String> {
    let date =
        chrono::NaiveDate::from_ymd_opt(1970, 1, 1)?.checked_add_days(chrono::Days::new(day))?;
    Some(format!("{date}  ·  {}", bytes(total)))
}

#[test]
fn local_usage_date_and_uncapped_amount() {
    assert_eq!(usage_label(0, 1).as_deref(), Some("1970-01-01  ·  1 B"));
    assert_eq!(
        usage_label(19782, 73 << 30).as_deref(),
        Some("2024-02-29  ·  73.00 GB")
    );
    assert_eq!(
        usage_label(19783, 24 << 20).as_deref(),
        Some("2024-03-01  ·  24.0 MB")
    );
}
fn usage_tip(ui: &Ui, g: &Glass, graph: Rect, column: Rect, day: u64, total: u64) {
    let Some(label) = usage_label(day, total) else {
        return;
    };
    let painter = ui.painter();
    let text = painter.layout_no_wrap(label, semibold(13.), Color32::WHITE);
    let ink = ink_bounds(ui.ctx(), &text);
    let size = vec2(ink.width().ceil() + 24., 31.);
    // The scroll area's clip extends past the card. Constrain the tooltip
    // horizontally to the plot, while allowing for a partly scrolled row.
    let mut bounds = ui.clip_rect().intersect(ui.ctx().screen_rect()).shrink(3.);
    bounds.min.x = bounds.left().max(graph.left());
    bounds.max.x = bounds.right().min(graph.right());
    let right = column.right() + 7.;
    let left = column.left() - 7. - size.x;
    let x = if right + size.x <= bounds.right()
        || (left < bounds.left() && column.center().x < bounds.center().x)
    {
        right
    } else {
        left
    };
    let y = ui
        .input(|i| i.pointer.hover_pos())
        .map_or(graph.top(), |p| {
            if p.y > graph.center().y {
                graph.top()
            } else {
                graph.bottom() - size.y - 4.
            }
        });
    if bounds.width() < size.x || bounds.height() < size.y {
        return;
    }
    let tip = Rect::from_min_size(
        bounds.shrink2(size * 0.5).clamp(pos2(x, y) + size * 0.5) - size * 0.5,
        size,
    );
    g.inset(ui, tip, 11.);
    painter.galley(
        snap_text(ui, tip.center() - ink.center().to_vec2()),
        text,
        Color32::WHITE,
    );
    #[cfg(test)]
    ui.ctx()
        .data_mut(|d| d.insert_temp(Id::new("usage-tip"), (tip, day, total)));
}

#[derive(Clone)]
struct RateDigits {
    old: String,
    current: String,
    unit: String,
    up: bool,
    since: f64,
}
fn rate_digits(ui: &Ui, g: &Glass, r: Rect, index: usize, value: u64) {
    #[cfg(test)]
    ui.ctx()
        .data_mut(|d| d.insert_temp(Id::new(("test-rate", index)), r));
    let text = bytes(value);
    let (digits, unit) = text.split_once(' ').unwrap_or(("0", "B"));
    let unit = format!("{unit}/s");
    let now = ui.input(|i| i.time);
    let key = ui.make_persistent_id(("rate-digits", index));
    let state = ui.ctx().data_mut(|d| {
        let cell = d.get_temp_mut_or_insert_with(key, || RateDigits {
            old: digits.into(),
            current: digits.into(),
            unit: unit.clone(),
            up: true,
            since: now - 1.,
        });
        if cell.current != digits || cell.unit != unit {
            cell.up = digits.parse::<f32>().unwrap_or_default()
                >= cell.current.parse::<f32>().unwrap_or_default();
            cell.old = std::mem::replace(&mut cell.current, digits.into());
            cell.since = if cell.unit == unit && value != 0 {
                now
            } else {
                now - 1.
            };
            cell.unit = unit.clone();
        }
        cell.clone()
    });
    let unit_width = badge_width(ui, &unit, semibold(10.5));
    fit(
        ui,
        right(r, 0., 0., unit_width, r.height()),
        &unit,
        10.5,
        g.muted,
        Align2::RIGHT_CENTER,
    );
    let k = ease(((now - state.since) / 0.38) as f32);
    let available = r.width() - unit_width - 2.;
    let width = badge_width(ui, digits, semibold(18.));
    let font = semibold(18. * (available / width.max(1.)).min(1.));
    let p = text_painter(ui).with_clip_rect(r.intersect(ui.clip_rect()));
    // Keep the decimal point on the digits' baseline throughout the roll.
    let reference = p.layout_no_wrap("0123456789".into(), font.clone(), g.ink);
    let baseline = r.center().y - ink_bounds(ui.ctx(), &reference).center().y;
    let edge = crate::contrast::title_edge(ui.ctx(), r);
    let mut right = r.right() - unit_width - 2.;
    let mut prev = state.old.chars().rev();
    for c in digits.chars().rev() {
        let last = prev.next();
        let draw = |digit: char, y: f32| {
            let glyph = p.layout_no_wrap(digit.to_string(), font.clone(), g.ink);
            let left = right - glyph.size().x;
            title_text(
                &p,
                snap_text(ui, pos2(left, baseline + y)),
                glyph,
                g.ink,
                edge,
            );
            left
        };
        let changed = k < 1. && last != Some(c) && c != '.';
        let dy = if state.up { r.height() } else { -r.height() };
        if changed {
            if let Some(old) = last {
                draw(old, -dy * k);
            }
            ui.ctx().request_repaint();
        }
        right = draw(c, if changed { dy * (1. - k) } else { 0. });
    }
}
pub(crate) fn exit_address_text(ip: &str) -> String {
    let version = if ip.contains(':') { "IPv6" } else { "IPv4" };
    format!("公网出口 {version}\n{ip}")
}

pub(crate) fn address_tip(ui: &mut Ui, text: String) {
    let font = TextStyle::Body.resolve(ui.style());
    let width = ui
        .painter()
        .layout_no_wrap(text.clone(), font, Color32::WHITE)
        .size()
        .x
        .ceil()
        + 2.;
    ui.set_width(width.min(420.).min(ui.ctx().screen_rect().width() - 32.));
    ui.label(text);
}

impl RainApp {
    pub fn toggle_auto(&mut self) {
        self.p.automatic = !self.p.automatic;
        self.schedule_refresh();
        self.dirty = true;
    }
    pub fn overview(&mut self, ui: &mut Ui, g: &Glass) {
        let panel = row(
            ui,
            crate::layout::OverviewLayout::height(ui.available_width()),
        );
        let layout = crate::layout::OverviewLayout::new(panel);
        #[cfg(test)]
        ui.ctx()
            .data_mut(|d| d.insert_temp(Id::new("overview-layout"), layout));
        let lw = layout.connection.width();
        let rw = layout.local_proxy.width();
        let c = layout.connection;
        g.card(ui, c);
        let up = self.network.as_ref().is_some_and(|n| n.verified());
        let (socks, http) = self.display_ports();
        let degraded = up && self.network.as_ref().is_some_and(|n| n.degraded);
        let warning = self.ingress_warning();
        let attention = degraded || warning;
        let modes = self.displayed_modes();
        let status = if degraded {
            "线路异常"
        } else if warning {
            if modes.system || modes.tun {
                "接管异常"
            } else {
                "接管已断"
            }
        } else if up {
            "节点可用"
        } else if self.core.is_some() {
            "验证中"
        } else {
            "出口 IP"
        };
        let color = if attention {
            g.ink
        } else if up {
            g.green
        } else {
            g.muted
        };
        let state = at(
            c,
            19.,
            19.,
            if up || status == "验证中" {
                83.
            } else {
                70.
            },
            21.,
        );
        ui.painter().rect_filled(
            state,
            11,
            if attention {
                GOLD.gamma_multiply(0.2)
            } else if up {
                GREEN.gamma_multiply(0.14)
            } else {
                g.faint
            },
        );
        let (pos, label_pos, label) = paired_label(ui, state, status, 11., color, 6., 6.);
        ui.painter().circle_filled(
            pos,
            3.,
            if attention {
                GOLD
            } else if up {
                GREEN
            } else {
                color
            },
        );
        if up && !attention {
            let k = (self.tick * 0.6).fract() as f32;
            ui.painter().circle_stroke(
                pos,
                4. + 5. * k,
                Stroke::new(2_f32, GREEN.gamma_multiply(1. - k)),
            );
            ui.ctx()
                .request_repaint_after(std::time::Duration::from_millis(32));
            if let Some(n) = self.p.current() {
                let ms = n.delay_ms();
                let badge = at(c, state.width() + 27., 19., 79., 21.);
                if self.delay_job.is_some() {
                    delay_badge(ui, badge, "测速中", g.muted, DELAY_SIZE, false);
                } else if ms != 0 {
                    delay_pill(ui, g, badge, ms);
                }
            }
        }
        glass_label(ui, label_pos, label, color);
        let phase = if up {
            ConnectionPhase::Online
        } else if self.stopping.is_some() {
            ConnectionPhase::Stopping
        } else if self.launching.is_some()
            || self.core.is_some()
            || self.connect_after_ports.is_some()
        {
            ConnectionPhase::Starting
        } else {
            ConnectionPhase::Idle
        };
        let ip = match phase {
            ConnectionPhase::Online if warning && !modes.system && !modes.tun => "仅本地端口可用",
            ConnectionPhase::Online if warning => "请检查接管状态",
            ConnectionPhase::Online => self.exit.as_deref().unwrap_or("出口未检测"),
            ConnectionPhase::Stopping => "断开中",
            ConnectionPhase::Starting => "连接中",
            ConnectionPhase::Idle => "未连接",
        };
        // Only an observation of this exact path may supply the flag and label.
        let region = if up && !warning && self.exit.is_some() {
            crate::regions::lookup(&self.country)
        } else {
            None
        };
        if let Some((code, _)) = region {
            paint_flag(ui.painter(), at(c, 19., 52., 28., 19.), code);
        }
        let inset = if region.is_some() { 57. } else { 19. };
        let addr = at(c, inset, 47., lw - inset - 110., 29.);
        let size = if ip.contains(':') { 14. } else { 20. };
        fit_font(
            ui,
            addr,
            ip,
            if ip.is_ascii() {
                mono(size)
            } else {
                semibold(size)
            },
            g.ink,
            Align2::LEFT_CENTER,
        );
        if up
            && !warning
            && ui
                .interact(addr, ui.id().with("ip"), Sense::click())
                .on_hover_cursor(CursorIcon::PointingHand)
                .on_hover_ui(|ui| {
                    if self.exit.is_some() {
                        address_tip(ui, exit_address_text(ip));
                    }
                    ui.label(if self.exit_job.is_some() {
                        "正在检测出口"
                    } else {
                        "点击重新检测出口"
                    });
                })
                .clicked()
        {
            self.refresh_exit(ui.ctx());
        }
        if g.connection_action(
            ui,
            right(
                c,
                19.,
                (state.top() + addr.bottom() - 2. * c.top() - 40.) * 0.5,
                84.,
                40.,
            ),
            phase,
        ) {
            self.connect(ui);
        }
        let n = self.p.current();
        let title = n.map_or("未选择", |n| n.display_name());
        let stats = at(c, 19., 91., lw - 38., 43.);
        let unit = (stats.width() - 16.) / 3.3;
        stat(
            ui,
            g,
            at(stats, 0., 0., unit * 1.35, 43.),
            "当前节点",
            title,
        );
        ui.interact(
            at(stats, 0., 0., unit * 1.35, 43.),
            ui.id().with("current"),
            Sense::hover(),
        )
        .on_hover_ui(|ui| {
            if let Some(node) = n {
                address_tip(ui, node.connection_details());
            }
        });
        stat(
            ui,
            g,
            at(stats, unit * 1.35 + 8., 0., unit * 0.95, 43.),
            "运行时长",
            &self
                .core
                .as_ref()
                .filter(|_| up)
                .map(|c| elapsed_hms(c.start.elapsed().as_secs()))
                .unwrap_or_else(|| "—".into()),
        );
        let area = right(stats, 0., 0., unit, 43.);
        let name = region.map_or("—", |(_, name)| name);
        stat(ui, g, area, "出口地区", name);
        if ui.rect_contains_pointer(area)
            && badge_width(ui, name, semibold(12.)) > area.width() - 20.
        {
            ui.interact(area, ui.id().with("exit-region"), Sense::hover())
                .on_hover_ui(|ui| address_tip(ui, name.to_owned()));
        }
        ui.painter().hline(
            c.left() + 19.0..=c.right() - 19.,
            c.top() + 147.,
            Stroke::new(1_f32, g.faint),
        );
        g.sub(ui, at(c, 19., 160., 67., 36.), "出站模式");
        let mut desired_route = self.p.route;
        if g.tabs_action(
            ui,
            "route",
            right(c, 19., 160., (lw - 102.).min(232.), 36.),
            &ROUTES,
            &mut desired_route,
            self.switching.is_some() || self.pending_engine.is_some(),
        ) {
            self.select_route(desired_route, ui.ctx());
        }
        let t = layout.rates;
        g.card(ui, t);
        g.text(ui, at(t, 17., 15., 125., 20.), "实时速率", 14.);
        let port_label = format!("SOCKS5 {socks} / HTTP {http}");
        let label_width = badge_width(ui, &port_label, semibold(10.5)).ceil() + 4.;
        let rate_width = (lw - 40. - label_width).clamp(156., 186.);
        fit(
            ui,
            at(t, 17., 32., lw - rate_width - 40., 24.),
            &port_label,
            10.5,
            g.muted,
            Align2::LEFT_CENTER,
        );
        for (i, (label, c)) in [("下载速率", g.blue), ("上传速率", g.green)]
            .into_iter()
            .enumerate()
        {
            let tile = tile(right(t, 17., 15., rate_width, 47.), i, 2, 12.);
            let width = badge_width(ui, label, semibold(11.));
            let caption = right(tile, 0., 0., width, 20.);
            fit(ui, caption, label, 11., c, Align2::RIGHT_CENTER);
            let speed = self.rates[i].last().copied().unwrap_or_default();
            rate_digits(ui, g, at(tile, 0., 17., tile.width(), 24.), i, speed as u64);
        }
        chart(ui, at(t, 17., 70., lw - 34., 104.), &self.rates);
        let s = self.p.primary();
        let used = s.map_or_else(
            || "无".into(),
            |s| s.usage.quota.map_or_else(|| amount(s), |(b, _)| bytes(b)),
        );
        let mem = if self.mem > 0. {
            format!("{:.1} MiB", self.mem)
        } else {
            "—".to_owned()
        };
        for (i, (k, v)) in [
            ("当前订阅", s.map_or("无", |s| s.name.as_str())),
            ("订阅用量", &used),
            ("内存占用", &mem),
        ]
        .into_iter()
        .enumerate()
        {
            stat(
                ui,
                g,
                tile(at(t, 17., 186.5, lw - 34., 50.), i, 3, 8.),
                k,
                v,
            );
        }
        let d = layout.services;
        g.card(ui, d);
        g.text(
            ui,
            at(d, 17., 14., d.width() - 103., 28.),
            "服务连通性",
            14.,
        );
        if let Some(job) = &self.service_job {
            fit(
                ui,
                at(d, 104., 14., d.width() - 196., 28.),
                &format!("检测中 {}/{}", job.done, job.total),
                12.,
                g.muted,
                Align2::RIGHT_CENTER,
            );
        }
        if g.icon(
            ui,
            "probe",
            right(d, 51., 13.5, 29., 29.),
            if self.service_job.is_some() {
                I::Stop
            } else {
                I::Refresh
            },
            if self.service_job.is_some() {
                "停止检测"
            } else {
                "重新检测"
            },
        ) {
            self.services(ui)
        }
        if g.icon(
            ui,
            "all",
            right(d, 16., 13.5, 29., 29.),
            I::ChevronRight,
            "全部 12 个站点",
        ) {
            self.show_services(ui.ctx())
        }
        for i in 0..OVERVIEW_SITES {
            let b = tile(
                at(d, 17., 57. + 46. * (i / 2) as f32, lw - 34., 38.),
                i % 2,
                2,
                8.,
            );
            let v = self.sites[i];
            g.inset(ui, b, 12.);
            ui.painter().circle_filled(
                b.left_center() + vec2(14., 0.),
                3.,
                service_ink(up, v, g.muted),
            );
            fit_font(
                ui,
                at(b, 25., 0., b.width() - 93., 38.),
                SITES[i].0,
                semibold(12.),
                g.ink,
                Align2::LEFT_CENTER,
            );
            service_reading(ui, g, right(b, 5., 0., 66., 38.), up, v, 12.);
            if let Some(age) = self.site_age(i) {
                ui.interact(b, ui.id().with(("site-age", i)), Sense::hover())
                    .on_hover_text(format!("{age} 秒前"));
            }
        }
        let net = layout.local_proxy;
        g.card(ui, net);
        g.text(ui, at(net, 18., 16., 84., 21.), "本机代理", 14.);
        if warning || (up && !modes.system && !modes.tun) {
            fit(
                ui,
                right(net, 18., 16., rw - 124., 21.),
                if warning {
                    "接管异常"
                } else {
                    "仅本地端口"
                },
                12.,
                if warning { GOLD } else { g.muted },
                Align2::RIGHT_CENTER,
            );
        }
        for (i, title) in ["系统代理", "TUN 模式"].into_iter().enumerate() {
            let line = at(net, 17., 54. + 76. * i as f32, rw - 34., 64.);
            g.inset(ui, line, 12.);
            let system = i == 0;
            let issue = self.mode_issue(system);
            let on = if system { modes.system } else { modes.tun };
            let pending = self.network.as_ref().is_some_and(|n| !n.can_toggle(system));
            let top = if pending || issue.is_some() {
                9.
            } else {
                (line.height() - 23.) * 0.5
            };
            g.text(ui, at(line, 14., top, line.width() - 98., 23.), title, 14.);
            let hint = at(line, 14., 32., line.width() - 98., 23.);
            if pending || issue.is_some() {
                let caption = if pending {
                    "正在切换"
                } else if !on {
                    "重新接管"
                } else if system {
                    "状态待确认"
                } else {
                    "路由未生效"
                };
                fit(
                    ui,
                    hint,
                    caption,
                    12.,
                    if issue.is_some() { GOLD } else { g.muted },
                    Align2::LEFT_CENTER,
                );
            }
            if let Some(reason) = issue {
                let action = !on && self.mode_enabled(system);
                let response = ui
                    .interact(
                        hint,
                        ui.id().with(("restore-ingress", i)),
                        if action {
                            Sense::click()
                        } else {
                            Sense::hover()
                        },
                    )
                    .on_hover_text(reason);
                if action && response.on_hover_cursor(CursorIcon::PointingHand).clicked() {
                    self.toggle_mode(system);
                }
            }
            let toggle = right(line, 16., 15., 54., 34.);
            // The main panel already allocated both rows. An enabled scope
            // here adds two extra line gaps to the outer scroll area.
            let mut control = ui.new_child(
                UiBuilder::new()
                    .id_salt(("mode-toggle", i))
                    .max_rect(toggle),
            );
            if self.readonly {
                control.disable();
            }
            if g.switch_input(
                &control,
                ("proxy-mode", i),
                toggle,
                on,
                self.mode_enabled(i == 0),
            ) {
                self.toggle_mode(i == 0);
            }
        }
        let group = layout.node_group;
        g.card(ui, group);
        let catalog = self.catalog();
        let groups = catalog.summaries(&self.p);
        g.text(ui, at(group, 18., 16., rw - 96., 22.), "订阅节点组", 14.);
        fit_font(
            ui,
            right(group, 18., 16., 60., 22.),
            &format!("{} 组", groups.len()),
            semibold(12.),
            g.muted,
            Align2::RIGHT_CENTER,
        );
        let rows = at(group, 17., 49., rw - 34., group.height() - 66.);
        if groups.len() == 0 {
            g.mid(ui, rows, "暂无节点", g.muted);
            return;
        }
        let mut list = ui.new_child(
            UiBuilder::new()
                .id_salt("overview-groups")
                .max_rect(rows)
                .layout(Layout::top_down(Align::Min)),
        );
        list.set_clip_rect(rows.intersect(ui.clip_rect()));
        list.spacing_mut().item_spacing.y = 7.;
        let mut open = None;
        ScrollArea::vertical()
            .id_salt("group-list")
            .auto_shrink([false, false])
            .soft_rows(&mut list, 54., groups.len(), |ui, range| {
                for source in groups.skip(range.start).take(range.len()) {
                    let n = source.representative;
                    let line = row(ui, 54.);
                    let selected = self.p.selected.as_ref() == Some(&n.id);
                    let hit = g
                        .hit(ui, ("overview-group", source.id), line)
                        .on_hover_text(format!(
                            "{} ({})\n{}",
                            source.name,
                            source.count,
                            n.display_name()
                        ));
                    let face = switched_surface(ui, hit.id, line, selected);
                    let hover = slide(
                        ui,
                        hit.id.with("hover"),
                        u8::from(hit.hovered()) as f32,
                        0.2,
                    );
                    g.choice_surface(
                        ui,
                        face.expand(hover * 0.5),
                        12.,
                        hover,
                        u8::from(selected) as f32,
                    );
                    let letter = at(line, 10., 12., 30., 30.);
                    ui.painter().rect_filled(letter, 10, g.faint);
                    g.mid(
                        ui,
                        letter,
                        source.name.trim().chars().next().unwrap_or('?').to_string(),
                        g.ink,
                    );
                    let ms = n.delay_ms();
                    let badge = right(
                        line,
                        10.,
                        16.,
                        (badge_width(ui, &delay(ms), semibold(DELAY_SIZE)) + 24.).max(56.),
                        22.,
                    );
                    delay_pill(ui, g, badge, ms);
                    let width = badge.left() - line.left() - 57.;
                    let count = format!("({})", source.count);
                    let tw = badge_width(ui, source.name, semibold(13.))
                        .min(width - badge_width(ui, &count, semibold(12.)) - 5.);
                    fit_font(
                        ui,
                        at(line, 49., 6., tw, 20.),
                        source.name,
                        semibold(13.),
                        g.ink,
                        Align2::LEFT_CENTER,
                    );
                    fit_font(
                        ui,
                        at(line, 54. + tw, 6., width - tw - 5., 20.),
                        &count,
                        semibold(12.),
                        g.ink,
                        Align2::LEFT_CENTER,
                    );
                    let flagged =
                        paint_flag(ui.painter(), at(line, 49., 32., 16., 11.), n.display_flag());
                    fit_font(
                        ui,
                        at(
                            line,
                            if flagged { 70. } else { 49. },
                            28.,
                            width - if flagged { 21. } else { 0. },
                            19.,
                        ),
                        n.display_name(),
                        semibold(11.5),
                        g.muted,
                        Align2::LEFT_CENTER,
                    );
                    if hit.clicked() {
                        open = Some(Dialog::NodeGroup(source.id.map(str::to_owned)));
                    }
                }
            })
            .card(g, group);
        if let Some(dialog) = open {
            self.open(dialog);
        }
    }
    pub(crate) fn select_node(&mut self, id: String, ctx: &Context) {
        if self.p.selected.as_ref() == Some(&id)
            && self.switching.is_none()
            && self.pending_engine.is_none()
        {
            return;
        }
        self.switch_to(id, ctx);
    }
    pub fn nodes(&mut self, ui: &mut Ui, g: &Glass) {
        let w = ui.available_width();
        // Fit six at the standard 1120 pt window. At snap widths keep
        // a minimum usable tile rather than shrinking labels or hit targets.
        let cols = (((w - 34. + 8.) / 132.).floor() as usize).clamp(1, 6);
        let catalog = self.catalog();
        let mut sections = Vec::new();
        let mut h = 0.;
        for (src, ids) in &catalog.groups {
            let (id, name) = src
                .map(|i| (&*self.p.subs[i].id, &*self.p.subs[i].name))
                .unwrap_or(("manual", "手动节点"));
            if !self.p.node_scope().is_empty() && id != self.p.node_scope() {
                continue;
            }
            let ids: std::borrow::Cow<'_, [usize]> = if self.p.node_filter == 0 {
                std::borrow::Cow::Borrowed(ids.as_slice())
            } else {
                std::borrow::Cow::Owned(
                    ids.iter()
                        .copied()
                        .filter(|&i| self.matches(&self.p.nodes[i]))
                        .collect(),
                )
            };
            if !ids.is_empty() {
                let top = h;
                h += 32. + ids.len().div_ceil(cols) as f32 * 104.;
                sections.push((name.to_owned(), ids, top));
            }
        }
        let mut groups = vec![(String::new(), "全部来源".to_string())];
        groups.extend(
            self.p
                .subs
                .iter()
                .filter(|s| s.enabled)
                .map(|s| (s.id.clone(), s.name.clone())),
        );
        if catalog.manual {
            groups.push(("manual".into(), "手动节点".into()));
        }
        let running = self.job.as_ref().filter(|j| j.kind == "test");
        let mut toolbar = NodeToolbar::new(w, groups.len());
        let caption = running
            .map(|j| {
                let progress = format!("停止 {}/{}", j.done, j.total);
                if badge_width(ui, &progress, semibold(13.)) <= toolbar.actions[2].width() - 14. {
                    progress
                } else {
                    format!("停止 {}%", j.done.saturating_mul(100) / j.total.max(1))
                }
            })
            .unwrap_or_else(|| {
                if self.p.tcp_only {
                    "TCP 测速"
                } else {
                    "节点测速"
                }
                .into()
            });
        let testing = running.is_some();
        if toolbar.pager.is_some() && groups.len() <= 5 {
            let required = tabs_width(ui, &groups.iter().map(|s| s.1.as_str()).collect::<Vec<_>>());
            let max_right = if toolbar.status.top() == toolbar.source.top() {
                toolbar.status.left() - 8.
            } else {
                w - 17.
            };
            if required <= max_right - toolbar.source.left() {
                toolbar.source.max.x = max_right;
                toolbar.pager = None;
                toolbar.per_page = groups.len();
            }
        }
        let outer = row(ui, toolbar.header + h.max(103.));
        g.card(ui, outer);
        let origin = outer.min + vec2(17., toolbar.header + 26.);
        let base = Rect::from_min_size(Pos2::ZERO, vec2(w - 34., 96.));
        let size = tile(base, 0, cols, 8.).size();
        let slot = |top: f32, rank: usize| {
            tile(base, rank % cols, cols, 8.).translate(vec2(0., top + (rank / cols) as f32 * 104.))
        };
        let nodes = &self.p.nodes;
        self.node_motion.update(
            crate::node_motion::Layout {
                view: Id::new((self.p.node_scope(), self.p.node_filter, cols, w.to_bits())),
                count: nodes.len(),
                revision: self.delay_revision,
                size,
                viewport: ui.clip_rect().translate(-origin.to_vec2()).expand(2.),
                time: self.tick,
                enabled: self.page == 1 && self.animations,
            },
            sections.iter().flat_map(|(_, ids, top)| {
                ids.iter().enumerate().map(move |(rank, &idx)| {
                    (
                        idx,
                        Id::new(&nodes[idx].id),
                        nodes[idx].delay_ms(),
                        slot(*top, rank).min,
                    )
                })
            }),
        );
        let locate = |r: Rect| r.translate(outer.min.to_vec2());
        #[cfg(test)]
        ui.ctx().data_mut(|d| {
            d.insert_temp(Id::new("node-import"), locate(toolbar.actions[0]));
            d.insert_temp(
                Id::new("node-toolbar"),
                [
                    locate(toolbar.status),
                    locate(toolbar.actions[0]),
                    locate(toolbar.actions[1]),
                    locate(toolbar.actions[2]),
                ],
            );
        });
        let active = groups
            .iter()
            .position(|s| s.0 == self.p.node_scope())
            .unwrap_or(0);
        let per_page = toolbar.per_page;
        let paged = groups.len() > per_page;
        let start = active / per_page * per_page;
        let visible = &groups[start..groups.len().min(start + per_page)];
        let mut local = active - start;
        let source_names = visible.iter().map(|s| s.1.as_str()).collect::<Vec<_>>();
        let mut source_rect = locate(toolbar.source);
        source_rect.max.x =
            source_rect.left() + tabs_width(ui, &source_names).min(source_rect.width());
        let mut new_source = None;
        if g.tabs_action(
            ui,
            ("scope", start),
            source_rect,
            &source_names,
            &mut local,
            self.p.node_scope.is_none(),
        ) {
            new_source = Some(start + local);
        }
        if let Some(pager) = toolbar.pager.filter(|_| paged) {
            if g.page_arrow(ui, "prev-source", locate(pager[0]), false) {
                new_source = Some(if start == 0 {
                    groups.len() - 1
                } else {
                    start - 1
                });
            }
            if g.page_arrow(ui, "next-source", locate(pager[1]), true) {
                new_source = Some((start + visible.len()) % groups.len());
            }
        }
        if let Some(i) = new_source
            && self.p.node_scope.as_deref() != Some(groups[i].0.as_str())
        {
            self.p.node_scope = Some(groups[i].0.clone());
            self.dirty = true;
            ui.ctx().request_repaint();
        }
        if g.tabs(
            ui,
            "status",
            locate(toolbar.status),
            &["全部", "可用", "超时", "未测"],
            &mut self.p.node_filter,
        ) {
            ui.ctx().request_repaint();
        }
        if g.button(ui, "import", locate(toolbar.actions[0]), "导入节点", false) {
            self.open(Dialog::Import)
        }
        let exit = locate(toolbar.actions[1]);
        if g.button(ui, "exit", exit, "出口检测", false) {
            self.show_node_exits(ui)
        }
        if g.accent(ui, "test", locate(toolbar.actions[2]), &caption) {
            if testing {
                self.stop_job();
                self.notice("测速已停止", false)
            } else {
                let list: Vec<_> = self
                    .p
                    .nodes()
                    .filter(|n| self.matches(n))
                    .cloned()
                    .collect();
                if list.is_empty() {
                    self.notice("当前范围没有节点", true)
                } else {
                    self.start(ui, Job::Test(list, Box::new(self.p.session())))
                }
            }
        }
        if sections.is_empty() {
            g.mid(
                ui,
                at(outer, 16., toolbar.header, w - 32., 91.),
                if catalog.active == 0 {
                    "暂无节点"
                } else {
                    "没有匹配的节点"
                },
                g.muted,
            );
        }
        let (mut del, mut test, mut choose) = (None, None, None);
        let mut tiles = Vec::new();
        for (name, ids, top) in sections {
            let y = toolbar.header + top;
            let title_w = badge_width(ui, &name, semibold(12.)).min(w - 100.);
            let heading = at(outer, 19., y, title_w, 18.);
            group_heading(ui, heading, &name, g.ink);
            let count = ids.len().to_string();
            let pill = at(
                outer,
                27. + title_w,
                y,
                badge_width(ui, &count, semibold(10.5)) + 16.,
                18.,
            );
            ui.painter().rect_filled(pill, 9, g.faint);
            fit_font(
                ui,
                pill,
                &count,
                semibold(10.5),
                g.muted,
                Align2::CENTER_CENTER,
            );
            for (row, chunk) in ids.chunks(cols).enumerate() {
                let line = at(outer, 17., y + 26. + row as f32 * 104., w - 34., 96.);
                if !ui.is_rect_visible(line.expand(2.)) {
                    continue;
                }
                for (j, &idx) in chunk.iter().enumerate() {
                    if !self.node_motion.in_flight(idx) {
                        tiles.push((idx, tile(line, j, cols, 8.)));
                    }
                }
            }
        }
        self.node_motion
            .append_visible(ui, origin, size, &mut tiles);
        for (idx, bounds) in tiles {
            let n = &self.p.nodes[idx];
            if self.node_motion.in_flight(idx) {
                // Cover the gaps between controls too: a click on
                // blank glass must not reach a badge underneath it.
                ui.interact(
                    bounds,
                    ui.make_persistent_id(("node-front", &n.id)),
                    Sense::click(),
                );
            }
            let manual = n.src_id.is_none();
            let selected = self.p.selected.as_ref() == Some(&n.id);
            let hover = slide(
                ui,
                ("node-hover", &n.id),
                u8::from(ui.rect_contains_pointer(bounds)) as f32,
                0.2,
            );
            let title = at(
                bounds,
                0.,
                0.,
                bounds.width() - if manual { 32. } else { 0. },
                61.,
            );
            let hit = g.hit(ui, ("node", &n.id), title).on_hover_ui(|ui| {
                address_tip(ui, n.connection_details());
            });
            let r = bounds;
            let face = switched_surface(ui, ("node-tile", &n.id), bounds, selected);
            let picked = slide(ui, ("pick", &n.id), u8::from(selected) as f32, 0.18);
            let press = slide(
                ui,
                ("node-down", &n.id),
                u8::from(hit.is_pointer_button_down_on()) as f32,
                0.14,
            );
            let face = face.expand(0.85 * hover - 1.2 * press);
            g.choice_surface(ui, face, 12., press, picked);
            fit_font(
                ui,
                at(
                    r,
                    10.,
                    6.,
                    title.width() - if manual { 12. } else { 20. },
                    22.,
                ),
                n.display_name(),
                semibold(13.),
                g.ink,
                Align2::LEFT_CENTER,
            );
            let flagged = paint_flag(ui.painter(), at(r, 10., 37., 18., 12.), n.display_flag());
            fit_font(
                ui,
                at(
                    r,
                    if flagged { 34. } else { 10. },
                    32.,
                    r.width() - if flagged { 42. } else { 18. },
                    22.,
                ),
                &n.proto,
                semibold(11.5),
                g.muted,
                Align2::LEFT_CENTER,
            );
            if hit.clicked() && !selected {
                choose = Some(n.id.clone());
            }
            let ms = n.delay_ms();
            let bw = (badge_width(ui, &delay(ms), semibold(DELAY_SIZE)) + 26.)
                .max(56.)
                .min(r.width() - 16.);
            let badge = at(r, 8., 65., bw, 22.);
            delay_pill(ui, g, badge, ms);
            if g.hit(ui, ("ping", &n.id), badge.expand(2.))
                .on_hover_text("单节点测速")
                .clicked()
            {
                test = Some(n.clone());
            }
            if manual
                && g.button(
                    ui,
                    ("manage", &n.id),
                    right(r, 5., 4., 26., 26.),
                    "···",
                    false,
                )
            {
                del = Some(n.id.clone());
            }
        }
        if let Some(id) = choose {
            self.select_node(id, ui.ctx());
        }
        if let Some(id) = del {
            self.open(Dialog::Delete(id))
        }
        if let Some(n) = test {
            self.start(ui, Job::Test(vec![n], Box::new(self.p.session())))
        }
    }
    pub fn subscriptions(&mut self, ui: &mut Ui, g: &Glass) {
        let narrow = ui.available_width() < 560.;
        let top = row(ui, if narrow { 282. } else { 236. });
        g.card(ui, top);
        let w = top.width();
        let add = right(top, 17., 19., 104., 32.);
        let heading = at(top, 17., add.top() - top.top(), w - 156., add.height());
        let title = "近 30 日流量 · 60 GB / 天";
        if g.accent(ui, "add-sub", add, "添加订阅") {
            self.open(Dialog::Add)
        }
        let today = crate::migrate::today();
        let mut sums = [0u64; 2];
        let mut graph = at(top, 17., 70., w - 34., 92.);
        let scale = ui.ctx().pixels_per_point();
        // The mesh and the rule share one device-pixel edge at every DPI.
        graph.max.y = (graph.bottom() * scale).round() / scale;
        ui.painter().rect_filled(
            Rect::from_min_max(
                graph.left_bottom(),
                graph.right_bottom() + vec2(0., 1. / scale),
            ),
            0,
            g.faint,
        );
        let mut tip = None;
        #[cfg(test)]
        ui.ctx().data_mut(|d| {
            d.remove::<(Rect, u64, u64)>(Id::new("usage-tip"));
            d.insert_temp(Id::new("usage-graph"), graph);
        });
        for i in 0..30 {
            let day = today.saturating_sub(29 - i as u64);
            let bar = tile(graph, i, 30, 4.);
            let value = self.p.daily.iter().find(|s| s.0 == day).map_or(0, |s| s.1);
            sums[1] = sums[1].saturating_add(value);
            if i >= 23 {
                sums[0] = sums[0].saturating_add(value);
            }
            if value > 0 && ui.is_rect_visible(graph) {
                let fraction = (value as f64 / (60. * 1073741824.)).min(1.) as f32;
                let resp = ui.interact(
                    bar.expand2(vec2(0., 3.)),
                    ui.id().with(("day", day)),
                    Sense::hover(),
                );
                if resp.hovered()
                    && ui
                        .input(|i| i.pointer.hover_pos())
                        .is_some_and(|p| resp.rect.contains(p))
                    && self.page == 2
                    && self.dialog.is_none()
                    && self.closing.is_none()
                    && !self.page_motion.moving()
                {
                    tip = Some((bar, day, value));
                }
                let hover = slide(
                    ui,
                    resp.id.with("hover"),
                    u8::from(resp.hovered()) as f32,
                    0.30,
                );
                // One shared mesh per visible slot, not per date or pointer
                // position. A changed value only invalidates its own column.
                let key = ui.make_persistent_id(("usage-bar", i));
                let shape = ui.ctx().data_mut(|d| {
                    let build = || usage_column(bar, fraction, hover);
                    let cached = d.get_temp_mut_or_insert_with(key, build);
                    if cached.bounds != bar || cached.fraction != fraction || cached.hover != hover
                    {
                        *cached = build();
                    }
                    cached.shape.clone()
                });
                ui.painter().add(shape);
            }
        }
        if let Some((bar, day, value)) = tip {
            usage_tip(ui, g, graph, bar, day, value)
        }
        if sums[1] == 0 {
            g.text(ui, heading, title, 14.);
            g.mid(ui, graph, "无", g.muted)
        } else {
            let summary = format!(
                "最近 7 天 {} · 最近 30 天 {}",
                bytes(sums[0]),
                bytes(sums[1])
            );
            if badge_width(ui, &summary, semibold(11.)) > heading.width() {
                g.text(ui, at(top, 17., 11., heading.width(), 24.), title, 14.);
                fit_font(
                    ui,
                    at(top, 17., 51., w - 34., 17.),
                    &summary,
                    semibold(11.),
                    g.muted,
                    Align2::LEFT_CENTER,
                );
            } else {
                stacked_label(
                    ui,
                    heading,
                    (title, 14., g.ink),
                    (&summary, 11., g.muted),
                    6.,
                );
            }
        }
        let label = at(top, 79., 187., 61., 32.);
        g.text(ui, label, "自动更新", 13.);
        if g.switch(ui, "auto", at(top, 16., 187., 52., 32.), self.p.automatic)
            || g.hit(ui, "auto-label", label).clicked()
        {
            self.toggle_auto();
        }
        g.sub(ui, at(top, 143., 187., 16., 32.), "每");
        let response = g.interval_input(ui, at(top, 161., 187., 64., 32.), &mut self.interval);
        if response.has_focus() && ui.input(|i| i.key_pressed(Key::Enter)) {
            response.surrender_focus();
        }
        if response.lost_focus() {
            if let Some(v) = self
                .interval
                .parse::<u16>()
                .ok()
                .filter(|v| (1..=720).contains(v))
            {
                self.p.interval = v;
                self.schedule_refresh();
                self.dirty = true;
            } else {
                self.interval = self.p.interval.to_string();
                self.notice("更新周期应为 1 至 720 小时", true)
            }
        }
        g.sub(ui, at(top, 231., 187., 49., 32.), "小时");
        let next = if self.p.automatic {
            format!("下次 {}", clock(self.next_auto))
        } else {
            "下次 —".into()
        };
        let schedule = self
            .p
            .records
            .first()
            .map(|rec| format!("上次 {} · {next}", clock(rec.when)))
            .unwrap_or(next);
        fit(
            ui,
            if narrow {
                at(top, 17., 231., w - 34., 32.)
            } else {
                right(top, 17., 187., (w - 300.).min(330.), 32.)
            },
            &schedule,
            11.,
            g.muted,
            Align2::RIGHT_CENTER,
        );
        if self.p.subs.is_empty() {
            let r = row(ui, 93.);
            g.mid(ui, r, "暂无订阅", g.muted)
        }
        let mut detail = None;
        let mut refresh = None;
        let catalog = self.catalog();
        let columns = if w >= 640. { 2 } else { 1 };
        for pair in self.p.subs.chunks(columns) {
            let r = row(ui, 155.);
            if !ui.is_rect_visible(r.expand(4.)) {
                continue;
            }
            for (i, s) in pair.iter().enumerate() {
                let b = tile(r, i, columns, 12.);
                g.card(ui, b);
                let w = b.width();
                let primary = s.enabled && self.p.primary.as_ref() == Some(&s.id);
                let show_tag = primary || !s.enabled;
                let max_title = w - 34. - if show_tag { 48. } else { 0. };
                let title_w = badge_width(ui, &s.name, semibold(14.)).min(max_title);
                let title = at(b, 17., 17., title_w, 20.);
                fit_font(
                    ui,
                    title,
                    &s.name,
                    semibold(14.),
                    g.ink,
                    Align2::LEFT_CENTER,
                );
                if g.hit(ui, ("sub-title", &s.id), at(b, 17., 17., w - 34., 77.))
                    .on_hover_text(&s.name)
                    .clicked()
                {
                    detail = Some(s.id.clone());
                }
                if show_tag {
                    let pill = at(b, 25. + title_w, 17., 38., 20.);
                    ui.painter().rect_filled(
                        pill,
                        10,
                        if primary {
                            GREEN.gamma_multiply(0.15)
                        } else {
                            g.faint
                        },
                    );
                    fit_font(
                        ui,
                        pill,
                        if primary { "主用" } else { "停用" },
                        semibold(10.5),
                        if primary { g.green } else { g.muted },
                        Align2::CENTER_CENTER,
                    );
                }
                // Display a source host, never a user name, path, query token or fragment.
                let host = url::Url::parse(&s.url)
                    .ok()
                    .and_then(|u| u.host_str().map(str::to_owned))
                    .unwrap_or_else(|| "本地文件".into());
                let count = catalog.counts.get(&s.id).copied().unwrap_or_default();
                let updated = if s.partial {
                    "部分导入".into()
                } else if s.updated > 0 {
                    format!("{}", clock(s.updated))
                } else {
                    "尚未更新".into()
                };
                let ratio = s
                    .usage
                    .quota
                    .and_then(|(used, total)| (total > 0).then(|| used as f64 / total as f64));
                let amount = if let Some(k) = ratio {
                    format!("{} ({:.0}%)", amount(s), 100. * k)
                } else if s.usage.quota.is_none() && s.usage.remaining.is_some() {
                    amount(s)
                } else {
                    format!("用量 {}", amount(s))
                };
                let aw = badge_width(ui, &amount, mono(12.5)).min(w - 101.);
                let meta = at(b, 17., 64., w - 42. - aw, 17.);
                let info = format!("{count} 个节点 · {updated}");
                let short = format!("{count} 个节点");
                let narrow = badge_width(ui, &info, semibold(11.)) > meta.width();
                fit_font(
                    ui,
                    at(b, 17., 41., w - 34. - if narrow { 123. } else { 0. }, 17.),
                    &host,
                    mono(12.5),
                    g.muted,
                    Align2::LEFT_CENTER,
                );
                fit(
                    ui,
                    meta,
                    if narrow { &short } else { &info },
                    11.,
                    g.muted,
                    Align2::LEFT_CENTER,
                );
                if narrow {
                    fit(
                        ui,
                        right(b, 17., 41., 115., 17.),
                        &updated,
                        11.,
                        g.muted,
                        Align2::RIGHT_CENTER,
                    );
                }
                fit_font(
                    ui,
                    right(b, 17., 64., aw, 17.),
                    &amount,
                    mono(12.5),
                    g.ink,
                    Align2::RIGHT_CENTER,
                );
                if let Some(k) = ratio {
                    let bar = at(b, 17., 88., w - 34., 6.);
                    ui.painter().rect_filled(bar, 3, g.ink.gamma_multiply(0.10));
                    let ratio = slide(ui, ("quota", &s.id), k.clamp(0., 1.) as f32, 0.5);
                    if ratio > 0. {
                        let mut mesh = Mesh::default();
                        let width = bar.width() * ratio;
                        let radius = 3_f32.min(width * 0.5);
                        let (from, to) = if k >= 1. {
                            (RED, Color32::from_rgb(255, 126, 68))
                        } else {
                            (
                                Color32::from_rgb(0, 158, 235),
                                Color32::from_rgb(0, 210, 235),
                            )
                        };
                        for j in 0..=14 {
                            let f = j as f32 / 14.;
                            let offset = if j < 7 {
                                radius * f * 2.
                            } else {
                                width - radius * (1. - f) * 2.
                            };
                            let dx = (radius - offset.min(width - offset)).max(0.);
                            let half = 3. - radius + (radius * radius - dx * dx).max(0.).sqrt();
                            let color = from.lerp_to_gamma(to, offset / width);
                            mesh.colored_vertex(bar.left_center() + vec2(offset, -half), color);
                            mesh.colored_vertex(bar.left_center() + vec2(offset, half), color);
                            if j > 0 {
                                let a = (j * 2 - 2) as u32;
                                mesh.add_triangle(a, a + 1, a + 2);
                                mesh.add_triangle(a + 1, a + 3, a + 2);
                            }
                        }
                        ui.painter().add(Shape::mesh(mesh));
                    }
                }
                let busy = self.refreshing(&s.id);
                if s.enabled
                    && g.update_button(ui, ("update", &s.id), right(b, 57., 106., 106., 32.), busy)
                {
                    refresh = Some((s.clone(), busy));
                }
                if g.detail_button(ui, ("detail", &s.id), right(b, 17., 106., 32., 32.)) {
                    detail = Some(s.id.clone());
                }
            }
        }
        if let Some(id) = detail {
            self.open(Dialog::Details(id))
        }
        if let Some((s, busy)) = refresh {
            if busy {
                self.cancel_refresh(&s.id);
            } else {
                self.enqueue_refresh(&s.id, ui.ctx())
            }
        }
        // Keep the outgoing fold(s) alive during rapid retargets. Closed
        // records have a fixed height; they need no per-frame animation state.
        if let Some(i) = self.expanded
            && !self.record_motion.iter().any(|entry| entry.0 == i)
        {
            self.record_motion.push((i, 0.));
        }
        self.record_motion.retain_mut(|(i, k)| {
            let Some(rec) = self.p.records.get(*i) else {
                return false;
            };
            let open = self.expanded == Some(*i);
            *k = slide(
                ui,
                ("record", rec.when, &rec.name, *i),
                u8::from(open) as f32,
                0.30,
            );
            open || *k > 0.0001
        });
        let h = if self.p.records.is_empty() {
            112.
        } else {
            70. + 39. * self.p.records.len() as f32
                + 72. * self.record_motion.iter().map(|entry| entry.1).sum::<f32>()
        };
        let log = row(ui, h);
        if !ui.is_rect_visible(log.expand(4.)) {
            return;
        }
        g.card(ui, log);
        g.text(ui, at(log, 17., 17., 185., 32.), "更新记录", 14.);
        if !self.readonly
            && !self.p.records.is_empty()
            && g.button(
                ui,
                "clear-sub",
                right(log, 83., 17., 58., 32.),
                "清空",
                false,
            )
        {
            self.clear_subscription_records();
            ui.ctx().request_repaint();
        }
        if g.button(
            ui,
            "export-sub",
            right(log, 17., 17., 58., 32.),
            "导出",
            false,
        ) {
            let text = self
                .p
                .records
                .iter()
                .map(|s| {
                    format!(
                        "{},{},{},{},{}\n",
                        s.when, s.trigger, s.status, s.count, s.elapsed
                    )
                })
                .collect::<String>();
            self.export(
                "subscriptions.csv",
                &format!("time,trigger,result,nodes,ms\n{text}"),
            );
        }
        if self.p.records.is_empty() {
            g.mid(ui, at(log, 16., 53., w - 32., 39.), "暂无更新记录", g.muted)
        }
        let mut y = 59.;
        for (i, rec) in self.p.records.iter().enumerate() {
            let r = at(log, 17., y, w - 34., 33.);
            if r.top() > ui.clip_rect().bottom() + 2. {
                break;
            }
            let k = self
                .record_motion
                .iter()
                .find(|entry| entry.0 == i)
                .map_or(0., |e| e.1);
            if r.bottom() + 72. * k < ui.clip_rect().top() - 2. {
                y += 39. + 72. * k;
                continue;
            }
            let hit = g.hit(ui, ("rec", i), r);
            let hover = slide(
                ui,
                hit.id.with("hover"),
                u8::from(hit.hovered()) as f32,
                0.18,
            );
            g.choice_surface(
                ui,
                switched_surface(
                    ui,
                    hit.id,
                    at(r, 0., 0., r.width(), 33. + 72. * k),
                    self.expanded == Some(i),
                ),
                11.,
                hover,
                0.,
            );
            let name_w = badge_width(ui, &rec.name, semibold(12.)).min(r.width() - 268.);
            fit_font(
                ui,
                at(r, 12., 0., name_w, 33.),
                &rec.name,
                semibold(12.),
                g.ink,
                Align2::LEFT_CENTER,
            );
            let ok = matches!(rec.status.as_str(), "已更新" | "成功");
            let partial = rec.status.starts_with("部分导入");
            let color = if ok {
                g.green
            } else if partial {
                GOLD
            } else {
                RED
            };
            let pill = at(r, name_w + 20., 8., 33., 17.);
            ui.painter()
                .rect_filled(pill, 6, if ok { GREEN } else { color }.gamma_multiply(0.15));
            fit_font(
                ui,
                pill,
                if ok {
                    "成功"
                } else if partial {
                    "部分"
                } else {
                    "失败"
                },
                semibold(10.),
                color,
                Align2::CENTER_CENTER,
            );
            let summary = format!("{} · {:.2} s", clock(rec.when), rec.elapsed as f64 / 1000.);
            fit_font(
                ui,
                right(r, 34., 0., 192., 33.),
                &summary,
                mono(12.5),
                g.muted,
                Align2::RIGHT_CENTER,
            );
            let center = r.right_center() - vec2(17., 0.);
            let angle = k * std::f32::consts::PI;
            let axis = vec2(-angle.sin(), angle.cos());
            crate::icons::chevron(
                ui.painter(),
                center,
                axis,
                3.5,
                Stroke::new(1.15_f32, g.muted),
            );
            if hit
                .on_hover_text(format!("{} · {}", rec.name, rec.status))
                .clicked()
            {
                self.expanded = if self.expanded == Some(i) {
                    None
                } else {
                    // Prime a new fold without snapping it open on first sight.
                    if !self.record_motion.iter().any(|entry| entry.0 == i) {
                        slide(ui, ("record", rec.when, &rec.name, i), 0., 0.30);
                    }
                    Some(i)
                };
                ui.ctx().request_repaint()
            }
            if k > 0.001 {
                let labels = [
                    format!("触发：{}", rec.trigger),
                    format!("节点：{}", rec.count),
                    format!("耗时：{} ms", rec.elapsed),
                    format!("时间：{}", clock(rec.when)),
                    format!("来源：{}", rec.source),
                    format!("结果：{}", rec.status),
                ];
                for (j, s) in labels.iter().enumerate() {
                    let col = tile(
                        at(r, 12., 37. + (j / 3) as f32 * 31., r.width() - 24., 26.),
                        j % 3,
                        3,
                        8.,
                    );
                    let reveal = ((k * 72. - (j / 3) as f32 * 31. - 20.) / 17.).clamp(0., 1.);
                    if reveal > 0. {
                        fit(
                            ui,
                            col,
                            s,
                            13.,
                            g.muted.gamma_multiply(reveal),
                            Align2::LEFT_CENTER,
                        );
                        if reveal >= 1. {
                            ui.interact(col, ui.id().with(("record-info", i, j)), Sense::hover())
                                .on_hover_text(s);
                        }
                    }
                }
            }
            y += 39. + 72. * k;
        }
    }
    pub fn export(&mut self, name: &str, text: &str) {
        if let Some(dir) = self.path.parent() {
            if std::fs::create_dir_all(dir).is_ok() && std::fs::write(dir.join(name), text).is_ok()
            {
                self.notice(&format!("已导出至配置目录：{name}"), false);
                return;
            }
        }
        self.problem("导出失败")
    }
    pub fn logs_page(&mut self, ui: &mut Ui, g: &Glass) {
        let narrow = ui.available_width() < 520.;
        let header = if narrow { 107. } else { 65. };
        let available = (ui.ctx().screen_rect().height() - 64.).max(320.);
        let count = self.paused.as_ref().unwrap_or(&self.logs).len();
        let outer = row(
            ui,
            (99. + count as f32 * 30.)
                .clamp(381., available.max(381.))
                .min(available),
        );
        g.card(ui, outer);
        let w = outer.width();
        let mut selected = match self.log_filter {
            1 => 2,
            2 => 1,
            n => n,
        };
        if g.tabs(
            ui,
            "log-filter",
            at(
                outer,
                17.,
                17.,
                if narrow {
                    w - 34.
                } else {
                    (w - 240.).min(253.)
                },
                36.,
            ),
            &["全部", "PROXY", "INFO", "WARN"],
            &mut selected,
        ) {
            self.log_filter = match selected {
                1 => 2,
                2 => 1,
                n => n,
            };
        }
        let action = g.button_group(
            ui,
            right(outer, 17., if narrow { 61. } else { 19. }, 154., 32.),
            &[
                if self.paused.is_some() {
                    "继续"
                } else {
                    "暂停"
                },
                "导出",
                "清空",
            ],
        );
        if action == Some(0) {
            self.paused = if self.paused.is_some() {
                None
            } else {
                Some(self.logs.clone())
            };
        }
        if action == Some(1) {
            let text = self
                .paused
                .as_ref()
                .unwrap_or(&self.logs)
                .export(self.log_filter);
            self.export("Rain-logs.txt", &text);
        }
        if action == Some(2) {
            self.logs.clear();
            self.paused = None;
        }
        let frame = at(outer, 17., header, w - 34., outer.height() - header - 17.);
        g.inset(ui, frame, 12.);
        let list = frame.shrink2(vec2(20., 13.));
        let mut inner = ui.new_child(
            UiBuilder::new()
                .id_salt("events")
                .max_rect(list)
                .layout(Layout::top_down(Align::Min)),
        );
        inner.set_clip_rect(list.intersect(ui.clip_rect()));
        inner.spacing_mut().item_spacing.y = 6.;
        let mut rows = self
            .paused
            .as_ref()
            .unwrap_or(&self.logs)
            .rows(self.log_filter)
            .peekable();
        if rows.peek().is_none() {
            g.mid(&inner, list, "暂无日志记录", g.muted);
            return;
        }
        ScrollArea::vertical()
            .stick_to_bottom(self.paused.is_none())
            .soft(&mut inner, |ui| {
                let width = (list.width() - 12.).max(220.);
                let ink = g.ink;
                for report in rows {
                    let text = ui.painter().layout(
                        report.display.clone(),
                        mono(14.),
                        ink,
                        (width - 132.).max(32.),
                    );
                    let r = row(ui, text.size().y.max(21.) + 5.);
                    if !ui.is_rect_visible(r) {
                        continue;
                    }
                    // Center the first visible line with its time and badge, while
                    // preserving native baselines and spacing on wrapped lines.
                    let first = text.rows.first().map_or(18., |line| line.rect.height());
                    let top = (r.height() - text.size().y) * 0.5;
                    let center = r.top() + top + first * 0.5;
                    let bounds = ink_bounds(ui.ctx(), &text);
                    let y = center
                        - if bounds.is_positive() {
                            bounds.center().y
                        } else {
                            first * 0.5
                        };
                    fit_font(
                        ui,
                        at(r, 0., top, 69., first),
                        &report.time,
                        mono(14.),
                        g.muted,
                        Align2::LEFT_CENTER,
                    );
                    let lev = report.level;
                    let hue = [
                        g.ink,
                        g.green,
                        g.blue,
                        if g.o.dark {
                            Color32::from_rgb(255, 199, 92)
                        } else {
                            Color32::from_rgb(157, 67, 5)
                        },
                    ][lev];
                    let badge = at(r, 72., top + (first - 19.) * 0.5, 48., 19.);
                    ui.painter().rect_filled(
                        badge,
                        4,
                        [g.faint, GREEN, SKY, GOLD][lev].gamma_multiply(0.17),
                    );
                    fit_font(
                        ui,
                        badge,
                        report.badge(),
                        semibold(10.),
                        hue,
                        Align2::CENTER_CENTER,
                    );
                    let ppp = ui.ctx().pixels_per_point();
                    text_painter(ui).galley(
                        pos2(
                            ((r.left() + 130.) * ppp).round() / ppp,
                            (y * ppp).round() / ppp,
                        ),
                        text,
                        ink,
                    );
                }
            })
            .inset(g, frame, 12.);
    }
}
pub fn heat(f: f32) -> Color32 {
    let x = f.clamp(0., 1.) * 3.;
    let colors = [
        [150., 216., 255.],
        [14., 100., 239.],
        [255., 201., 32.],
        [236., 46., 49.],
    ];
    let i = (x.floor() as usize).min(2);
    let a = x - i as f32;
    let t = a * a * (3. - 2. * a);
    let channel = |k: usize| (colors[i][k] * (1. - t) + colors[i + 1][k] * t).round() as u8;
    Color32::from_rgb(channel(0), channel(1), channel(2))
}
