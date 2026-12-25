//! Fade the moving layer back into its own stationary surface. A deferred
//! paint slot lets dialogs supply their final bounds after laying out children.
use crate::glass::{Glass, card_surface};
use crate::gpu_fx::{ScrollBase, scroll_edge_callback};
use egui::{Painter, Rect, ScrollArea, Shape, Ui, layers::ShapeIdx, scroll_area::ScrollAreaOutput};
use std::ops::Range;

pub(crate) trait SoftScroll {
    fn soft(self, ui: &mut Ui, paint: impl FnOnce(&mut Ui)) -> Edges;
    fn soft_rows(
        self,
        ui: &mut Ui,
        height: f32,
        count: usize,
        paint: impl FnOnce(&mut Ui, Range<usize>),
    ) -> Edges;
}

// Both paths keep egui in charge of input, scrollbars and visible-row culling.
// State.offset already includes the *next* wheel/drag step at the end of show;
// use the coordinates that were actually painted in this frame instead.
impl SoftScroll for ScrollArea {
    fn soft(self, ui: &mut Ui, paint: impl FnOnce(&mut Ui)) -> Edges {
        Edges::from_output(self.show(ui, |ui| {
            let origin = ui.max_rect().top();
            paint(ui);
            End::reserve(ui, origin)
        }))
    }

    fn soft_rows(
        self,
        ui: &mut Ui,
        height: f32,
        count: usize,
        paint: impl FnOnce(&mut Ui, Range<usize>),
    ) -> Edges {
        let pitch = height + ui.spacing().item_spacing.y;
        Edges::from_output(self.show_rows(ui, height, count, |ui, rows| {
            let origin = ui.max_rect().top() - rows.start as f32 * pitch;
            paint(ui, rows);
            End::reserve(ui, origin)
        }))
    }
}

struct End {
    painter: Painter,
    slots: [ShapeIdx; 2],
    origin: f32,
}
impl End {
    fn reserve(ui: &Ui, origin: f32) -> Self {
        let painter = ui.painter().clone();
        // The scrollbar is painted after these slots, even while dragging.
        let slots = std::array::from_fn(|_| painter.add(Shape::Noop));
        Self {
            painter,
            slots,
            origin,
        }
    }
}

#[must_use]
pub(crate) struct Edges {
    end: End,
    view: Rect,
    hidden: [f32; 2],
}

impl Edges {
    fn from_output(out: ScrollAreaOutput<End>) -> Self {
        let mut view = out.inner_rect;
        let offset = view.top() - out.inner.origin;
        let overflow = (out.content_size.y - view.height()).max(0.);
        let offset = offset.clamp(0., overflow);
        // Account for egui's extra paint margin without moving the native
        // end of an inner list up/down when its parent is also scrolling.
        let clip = out.inner.painter.clip_rect();
        view.min.y = view.top().min(clip.top());
        view.max.y = view.bottom().max(clip.bottom());
        Self {
            end: out.inner,
            view,
            hidden: [offset, overflow - offset],
        }
    }

    pub fn wallpaper(self, g: &Glass, opacity: f32) {
        self.paint(g, ScrollBase::Wallpaper, opacity, 44.);
    }
    pub fn card(self, g: &Glass, bounds: Rect) {
        self.sheet(g, card_surface(bounds, g.card_phase), 20., g.alpha);
    }
    pub fn sheet(self, g: &Glass, bounds: Rect, radius: f32, opacity: f32) {
        self.paint(g, ScrollBase::Card(bounds, radius), opacity, 22.);
    }
    pub fn inset(self, g: &Glass, bounds: Rect, radius: f32) {
        self.paint(g, ScrollBase::Inset(bounds, radius), g.alpha, 20.);
    }

    fn paint(self, g: &Glass, base: ScrollBase, opacity: f32, reach: f32) {
        let End { painter, slots, .. } = self.end;
        let view = self.view;
        if opacity <= 0. || !view.is_positive() || !painter.clip_rect().intersects(view) {
            return;
        }
        let reach = reach.min(view.height() * 0.18);
        for (i, hidden) in self.hidden.into_iter().enumerate() {
            if hidden * painter.ctx().pixels_per_point() < 0.5 {
                continue;
            }
            // Grow and release the ramp with distance, never a timer. The
            // first/last item is fully opaque when resting against that end.
            let depth = reach * (1. - (-hidden * 0.12).exp());
            let signed = if i == 0 { depth } else { -depth };
            painter.set(
                slots[i],
                scroll_edge_callback(view, signed, base, &g.o, opacity),
            );
        }
    }
}
