//! Native equivalent of HtmlShell/js/liquid-app.js renderProxies(true).
//! Positions are local to the scrolling content, never screen coordinates.
use egui::{Id, Pos2, Rect, Ui, Vec2};

const DURATION: f64 = 0.340;
const STAGGER: f64 = 0.012;

#[derive(Clone, Copy)]
struct Flight {
    from: Pos2,
    start: f64,
    measured: bool,
}
impl Flight {
    fn at(self, now: f64, target: Pos2) -> Pos2 {
        // GSAP power2.out is cubic ease-out.
        let left = (1. - (now - self.start) / DURATION).clamp(0., 1.) as f32;
        target + (self.from - target) * (left * left * left)
    }
}

#[derive(Clone, Copy)]
struct Slot {
    id: Id,
    ms: i32,
    target: Pos2,
    flight: Option<Flight>,
    generation: u64,
}

#[derive(Default)]
pub(crate) struct Flip {
    view: Option<Id>,
    changed: bool,
    generation: u64,
    revision: u64,
    slots: Vec<Option<Slot>>,
    moving: Vec<usize>,
}

pub(crate) struct Layout {
    pub view: Id,
    pub revision: u64,
    pub count: usize,
    pub viewport: Rect,
    pub size: Vec2,
    pub time: f64,
    pub enabled: bool,
}

impl Flip {
    pub fn invalidate(&mut self) {
        // Revalidate identities even after a same-size subscription refresh.
        self.changed = true;
    }

    pub fn update(
        &mut self,
        layout: Layout,
        targets: impl Iterator<Item = (usize, Id, i32, Pos2)>,
    ) {
        let Layout {
            view,
            revision,
            count,
            viewport,
            size,
            time,
            enabled,
        } = layout;
        if !enabled {
            if self.view.is_some() || !self.slots.is_empty() {
                *self = Self::default();
            }
            return;
        }
        let same = self.view == Some(view) && count == self.slots.len();
        if same && !self.changed && revision == self.revision {
            self.moving.retain(|&i| {
                let slot = self.slots[i].as_mut().unwrap();
                if time >= slot.flight.unwrap().start + DURATION {
                    slot.flight = None;
                    return false;
                }
                true
            });
            return;
        }
        self.moving.clear();
        self.slots.resize(count, None);
        let generation = self.generation.wrapping_add(1);
        let mut stagger = 0.;
        for (idx, id, ms, target) in targets {
            let previous =
                self.slots[idx].filter(|s| same && s.generation == self.generation && s.id == id);
            let flight = previous.and_then(|s| {
                let ongoing = s.flight.filter(|f| time < f.start + DURATION);
                if s.target == target {
                    return ongoing; // Another reply must not restart this card.
                }
                if self.revision == revision {
                    return None; // Content refresh, not a ping.
                }
                let from = ongoing.map_or(s.target, |f| f.at(time, s.target));
                // Clip the path, not the destination row. Offscreen-only
                // moves cost no animation frames or extra stagger.
                let path = Rect::from_min_size(from, size).union(Rect::from_min_size(target, size));
                if from == target || !viewport.intersects(path) {
                    return None;
                }
                let start = if ongoing.is_some() {
                    time
                } else {
                    time + stagger
                };
                stagger += STAGGER;
                let measured = s.ms != ms || ongoing.is_some_and(|f| f.measured);
                Some(Flight {
                    from,
                    start,
                    measured,
                })
            });
            self.slots[idx] = Some(Slot {
                id,
                ms,
                target,
                flight,
                generation,
            });
            if flight.is_some() {
                self.moving.push(idx);
            }
        }
        // A result moving to its new rank passes OVER the cards making room
        // for it. Keep the same paint order until it arrives.
        self.moving.sort_by_key(|&i| {
            let slot = self.slots[i].unwrap();
            let f = slot.flight.unwrap();
            (f.measured, (slot.target - f.from).length_sq().to_bits())
        });
        self.generation = generation;
        self.view = Some(view);
        self.changed = false;
        self.revision = revision;
    }

    pub fn in_flight(&self, idx: usize) -> bool {
        !self.moving.is_empty() && self.slots[idx].is_some_and(|s| s.flight.is_some())
    }

    pub fn moving(&self) -> bool {
        !self.moving.is_empty()
    }

    /// Draw the moving layer once, after the stationary cards, even when
    /// the destination row is outside the scroll area's virtual range.
    pub fn append_visible(
        &self,
        ui: &Ui,
        origin: Pos2,
        size: Vec2,
        tiles: &mut Vec<(usize, Rect)>,
    ) {
        if !self.moving() {
            return;
        }
        let now = ui.input(|i| i.time);
        ui.ctx().request_repaint();
        for &i in &self.moving {
            let s = self.slots[i].unwrap();
            let pos = s.flight.unwrap().at(now, s.target);
            let bounds = Rect::from_min_size(origin + pos.to_vec2(), size);
            if ui.is_rect_visible(bounds.expand(2.)) {
                tiles.push((i, bounds));
            }
        }
    }
}
