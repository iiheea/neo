//! Analytic damped motion. Travel can rebound, opacity must stay monotone.
//! No screenshots, retained page trees, or perpetual frame timer.
#[derive(Clone, Copy, Debug)]
pub struct PaneFrame {
    pub page: usize,
    pub x: f32,
    pub opacity: f32,
}
impl PaneFrame {
    pub fn main_offset(self) -> f32 {
        // The sidebar gap is 16 pt. Ease into the boundary without clipping
        // the leading edge or reducing the spring's small rebound near zero.
        15. * (self.x * 42. / 15.).tanh()
    }
    /// Release with the page progress, never with the pointer.
    pub fn card_phase(self) -> f32 {
        let p = self.separated_opacity();
        (1. - p) * (1. - 2.35 * p)
    }
    pub fn separated_opacity(&self) -> f32 {
        // A short fade-through lets the wallpaper breathe between main pages
        // instead of printing two unrelated pages over one another.
        // Bounded slope through the handoff avoids a one-frame flash from
        // the square-root curve as the new pane first becomes visible.
        let x = (self.opacity * 2. - 1.).clamp(0., 1.);
        x * (1.4 - 0.4 * x)
    }
}
#[derive(Clone, Copy)]
struct Pane {
    page: usize,
    x: f32,
    velocity: f32,
    opacity: f32,
    fade_velocity: f32,
    destination: f32,
}
#[derive(Default)]
pub struct PageMotion {
    panes: Vec<Pane>,
    selected: Option<usize>,
    last: Option<f64>,
}
/// Exact time step. Keep velocity when the user reverses mid-transition.
pub fn advance(value: &mut f32, velocity: &mut f32, target: f32, dt: f32, omega: f32, zeta: f32) {
    if dt <= 0. || (*value == target && *velocity == 0.) {
        return;
    }
    let delta = *value - target;
    if zeta > 0.9995 {
        let b = *velocity + omega * delta;
        let e = (-omega * dt).exp();
        *value = target + (delta + b * dt) * e;
        *velocity = (*velocity - omega * b * dt) * e;
    } else {
        let wd = omega * (1. - zeta * zeta).sqrt();
        let b = (*velocity + zeta * omega * delta) / wd;
        let e = (-zeta * omega * dt).exp();
        let (sin, cos) = (wd * dt).sin_cos();
        let offset = (delta * cos + b * sin) * e;
        *value = target + offset;
        *velocity = e * wd * (b * cos - delta * sin) - zeta * omega * offset;
    }
}
fn approach(value: &mut f32, velocity: &mut f32, target: f32, dt: f32, travel: bool) {
    let (omega, zeta) = if travel { (32., 0.72) } else { (38., 1.) };
    advance(value, velocity, target, dt, omega, zeta);
    if (*value - target).abs() < 0.001 && velocity.abs() < 0.015 {
        *value = target;
        *velocity = 0.;
    }
}
impl PageMotion {
    pub fn settle(&mut self, page: usize, now: f64) {
        self.selected = Some(page);
        self.last = Some(now);
        self.panes.clear();
        self.panes.push(Pane {
            page,
            x: 0.,
            velocity: 0.,
            opacity: 1.,
            fade_velocity: 0.,
            destination: 0.,
        });
    }
    pub fn update(&mut self, page: usize, now: f64, animated: bool) {
        let Some(last) = self.last else {
            self.settle(page, now);
            return;
        };
        if !animated || now < last {
            self.settle(page, now);
            return;
        }
        // A first click after idling still starts a transition. A viewport
        // restore is explicitly settled by the caller before reaching here.
        let dt = (now - last).min(0.65) as f32;
        self.last = Some(now);
        for pane in &mut self.panes {
            approach(&mut pane.x, &mut pane.velocity, pane.destination, dt, true);
            approach(
                &mut pane.opacity,
                &mut pane.fade_velocity,
                if Some(pane.page) == self.selected {
                    1.
                } else {
                    0.
                },
                dt,
                false,
            );
        }
        if self.selected != Some(page) {
            let direction = if page > self.selected.unwrap_or(page) {
                1.
            } else {
                -1.
            };
            // Multiple clicks can leave opacity distributed across many nearly
            // invisible panes. Transfer the invisible share to the next target
            // while keeping the outgoing pane and the reversal velocity intact.
            if self.panes.len() > 1 && !self.panes.iter().any(|p| p.page == page) {
                let lead = self
                    .panes
                    .iter()
                    .copied()
                    .max_by(|a, b| a.opacity.total_cmp(&b.opacity))
                    .unwrap();
                self.panes.clear();
                self.panes.push(lead);
                self.panes.push(Pane {
                    page,
                    x: direction,
                    velocity: 0.,
                    opacity: 1. - lead.opacity,
                    fade_velocity: -lead.fade_velocity,
                    destination: 0.,
                });
            }
            for pane in &mut self.panes {
                pane.destination = if pane.page == page { 0. } else { -direction };
            }
            if !self.panes.iter().any(|p| p.page == page) {
                self.panes.push(Pane {
                    page,
                    x: direction,
                    velocity: 0.,
                    opacity: 0.,
                    fade_velocity: 0.,
                    destination: 0.,
                });
            }
            self.selected = Some(page);
        }
        self.panes.retain(|pane| {
            pane.page == page || pane.opacity > 0.001 || pane.fade_velocity.abs() > 0.015
        });
        self.panes.sort_by_key(|pane| pane.page == page);
    }
    pub fn frames(&self) -> Vec<PaneFrame> {
        self.panes
            .iter()
            .map(|p| PaneFrame {
                page: p.page,
                x: p.x,
                opacity: p.opacity.clamp(0., 1.),
            })
            .collect()
    }
    pub fn moving(&self) -> bool {
        self.panes.len() > 1
            || self.panes.iter().any(|p| {
                p.x != p.destination || p.opacity != 1. || p.velocity != 0. || p.fade_velocity != 0.
            })
    }
}

/// One live notification. A new message inherits the current spring rather
/// than restarting below the window or layering text over the old one.
#[derive(Default)]
pub struct NoticeMotion {
    last: f64,
    pub position: f32,
    velocity: f32,
    pub alpha: f32,
    fade_speed: f32,
}
impl NoticeMotion {
    pub const EXIT: f64 = 0.24;
    pub fn start(&mut self, now: f64, previous_end: f64) {
        if now >= previous_end {
            *self = Self::default();
        }
        self.last = now;
    }
    pub fn update(&mut self, now: f64, end: f64, animated: bool) -> bool {
        let exit = end - Self::EXIT;
        let dt = (now - self.last).max(0.) as f32;
        self.last = now;
        if !animated {
            self.position = 1.;
            self.alpha = 1.;
            self.velocity = 0.;
            self.fade_speed = 0.;
            return false;
        }
        if now >= exit {
            // The last paint may have been seconds ago while resting.
            let dt = dt.min((now - exit) as f32);
            advance(&mut self.position, &mut self.velocity, 0., dt, 21., 1.);
            advance(&mut self.alpha, &mut self.fade_speed, 0., dt, 33., 1.);
            return true;
        }
        advance(&mut self.position, &mut self.velocity, 1., dt, 21., 0.60);
        advance(&mut self.alpha, &mut self.fade_speed, 1., dt, 36., 1.);
        if (self.position - 1.).abs() < 0.0015 && self.velocity.abs() < 0.025 {
            self.position = 1.;
            self.alpha = 1.;
            self.velocity = 0.;
            self.fade_speed = 0.;
            return false;
        }
        true
    }
}

/// The same path is sampled in reverse on dismiss. Geometry has one soft
/// overshoot; the glass masks the lower page before the first label appears.
#[derive(Clone, Copy, Debug)]
pub struct Sheet {
    pub progress: f32,
    pub offset: f32,
    pub inset: f32,
    pub veil: f32,
    pub glass: f32,
    pub content: f32,
}
impl Sheet {
    pub const OPEN: f64 = 0.265;
    pub const CLOSE: f64 = 0.195;
    pub fn sample(start: f64, closing: Option<f64>, now: f64) -> Self {
        let turn = closing.unwrap_or(now);
        let reached = ((turn - start) / Self::OPEN).clamp(0., 1.);
        let t = (reached - (now - turn).max(0.) / Self::CLOSE).clamp(0., 1.) as f32;
        let smooth = |x: f32| {
            let x = x.clamp(0., 1.);
            x * x * (3. - 2. * x)
        };
        let rest = (1. - t).powi(2) * (1. - 2.4 * t);
        Self {
            progress: t,
            offset: 18. * rest,
            inset: 16. * rest,
            veil: smooth(t / 0.9),
            glass: smooth(t / 0.32),
            content: smooth((t - 0.32) / 0.49),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn sheet_closes_from_actual_progress_and_never_shows_two_text_layers() {
        for hz in [30., 60., 90., 120., 144., 240.] {
            for cutoff in [0.03, 0.10, 0.19, 0.6] {
                let mut last = Sheet::sample(0., None, cutoff);
                let turn = Sheet::sample(0., Some(cutoff), cutoff);
                assert_eq!(turn.progress, last.progress);
                assert_eq!(turn.inset, last.inset);
                for frame in 1..=hz as usize {
                    let now = cutoff + frame as f64 / hz;
                    let sheet = Sheet::sample(0., Some(cutoff), now);
                    assert!(sheet.content <= last.content && sheet.glass <= last.glass);
                    assert!(sheet.content == 0. || sheet.glass == 1.);
                    assert!(sheet.offset.abs() <= 18. && sheet.inset.abs() <= 16.);
                    last = sheet;
                }
                assert_eq!(last.progress, 0.);
            }
        }
    }
    #[test]
    fn rebound_is_bounded_and_rapid_retarget_preserves_visible_layer() {
        for hz in [30., 60., 90., 120., 144.] {
            let mut transition = PageMotion::default();
            transition.settle(0, 0.);
            transition.update(1, 0., true);
            let mut min = 0_f32;
            let mut prev = 0.;
            for i in 1..=hz as usize {
                transition.update(1, i as f64 / hz, true);
                let panes = transition.frames();
                assert!(panes.iter().all(|p| p.main_offset().abs() < 16.));
                let p = panes.iter().find(|p| p.page == 1).unwrap();
                assert!(p.opacity >= prev - 0.00001);
                prev = p.opacity;
                if p.separated_opacity() > 0.9 {
                    min = min.min(p.main_offset());
                }
            }
            assert!(min < -0.7 && min > -2.5, "{hz}Hz: {min}");
            assert!(!transition.moving());
            for i in 0..70 {
                let time = 2. + i as f64 / hz;
                let selected = transition.selected.unwrap();
                transition.update(selected, time, true);
                let prior = transition.frames();
                transition.update([0, 4, 2, 3, 2, 1, 4][i % 7], time, true);
                let panes = transition.frames();
                assert!(panes.len() <= 2);
                for visible in prior.iter().filter(|p| p.separated_opacity() > 0.) {
                    let next = panes
                        .iter()
                        .find(|p| p.page == visible.page)
                        .expect("visible page dropped");
                    assert_eq!(visible.x, next.x);
                    assert_eq!(visible.opacity, next.opacity);
                }
            }
            transition.update(3, 5., false);
            assert!(!transition.moving());
            assert_eq!(transition.frames()[0].main_offset(), 0.);
        }
    }

    #[test]
    fn retarget_keeps_position_and_settles_without_a_queue() {
        let mut motion = PageMotion::default();
        motion.update(0, 0., true);
        motion.update(4, 0.01, true);
        motion.update(4, 0.08, true);
        let before = motion.frames();
        motion.update(0, 0.08, true);
        for frame in motion.frames() {
            let old = before.iter().find(|p| p.page == frame.page).unwrap();
            assert_eq!(frame.x, old.x);
            assert_eq!(frame.opacity, old.opacity);
        }
        for i in 1..=25 {
            motion.update(i % 5, 0.08 + i as f64 / 120., true);
            assert!(motion.frames().len() <= 5);
            assert!(
                motion
                    .frames()
                    .iter()
                    .filter(|p| p.separated_opacity() > 0.)
                    .count()
                    <= 1
            );
        }
        for i in 1..=90 {
            motion.update(0, 0.3 + i as f64 / 120., true);
        }
        assert!(!motion.moving());
        assert_eq!(motion.frames().len(), 1);
        assert_eq!(motion.frames()[0].x, 0.);
        motion.update(3, 1.1, false);
        assert!(!motion.moving());
        assert_eq!(motion.frames()[0].page, 3);
        motion.update(4, 1.11, true);
        motion.update(4, 5., true);
        assert!(!motion.moving());
        // Idle time must not swallow the first user-requested animation.
        motion.update(2, 9., true);
        assert!(motion.moving());
        assert_eq!(motion.frames().iter().find(|p| p.page == 2).unwrap().x, -1.);
    }
}
