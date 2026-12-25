use egui::{Rect, pos2, vec2};

// Shared by the native drag area, window controls and the top of both panels.
pub const CAPTION: f32 = 34.;
const BOTTOM_INSET: f32 = 24.;
pub fn window_buttons(area: Rect) -> [Rect; 3] {
    std::array::from_fn(|i| {
        Rect::from_min_size(
            area.right_top() - vec2(10. + (3 - i) as f32 * 38., 0.),
            vec2(38., CAPTION),
        )
    })
}

/// Logical points: fill the client area without scaling fonts or hit targets.
pub struct WindowLayout {
    pub sidebar: Rect,
    pub content: Rect,
}
impl WindowLayout {
    pub fn new(area: Rect) -> Self {
        let margin = (area.width() * 0.022).clamp(16., 32.);
        let body = Rect::from_min_max(
            area.min + vec2(margin, CAPTION),
            area.max - vec2(margin, BOTTOM_INSET),
        );
        let sidebar_width = 206.;
        Self {
            sidebar: Rect::from_min_size(body.min, vec2(sidebar_width, body.height())),
            content: Rect::from_min_max(
                pos2(body.left() + sidebar_width + 16., body.top()),
                body.max,
            ),
        }
    }
}

pub fn primary_navigation(sidebar: Rect) -> Rect {
    Rect::from_min_size(
        sidebar.min + vec2(15., 56.),
        vec2(sidebar.width() - 30., 284.),
    )
}

#[derive(Clone, Copy, Debug)]
pub struct OverviewLayout {
    pub connection: Rect,
    pub rates: Rect,
    pub services: Rect,
    pub local_proxy: Rect,
    pub node_group: Rect,
}
impl OverviewLayout {
    pub fn height(width: f32) -> f32 {
        if width < 680. { 1322. } else { 654. }
    }
    pub fn new(panel: Rect) -> Self {
        let stacked = panel.width() < 680.;
        let left_width = if stacked {
            panel.width()
        } else {
            ((panel.width() + 14.) * 7. / 12. - 14.).round() + 0.5
        };
        let right_width = if stacked {
            panel.width()
        } else {
            panel.width() - left_width - 14.
        };
        let left = |y: f32, height: f32| {
            Rect::from_min_size(panel.min + vec2(0., y), vec2(left_width, height))
        };
        let right = |y: f32, height: f32| {
            Rect::from_min_size(
                panel.min
                    + vec2(
                        if stacked { 0. } else { left_width + 14. },
                        y + if stacked { 668. } else { 0. },
                    ),
                vec2(right_width, height),
            )
        };
        Self {
            connection: left(0., 214.5),
            rates: left(228.5, 253.5),
            services: left(496., 158.),
            local_proxy: right(0., 214.5),
            node_group: right(228.5, 425.5),
        }
    }
}
