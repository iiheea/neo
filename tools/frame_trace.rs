//! Opt-in test build only. Keep window update times in memory; no per-frame I/O.
use std::{cell::RefCell, io::Write, time::Instant};
struct Sample {
    start: Instant,
    paint_us: u128,
    page: usize,
    section: usize,
    main: bool,
    settings: bool,
    picker: &'static str,
    age_ms: i64,
    sorting: bool,
    pointer: u16,
}
thread_local!(static SAMPLES:RefCell<Vec<Sample>>=RefCell::new(Vec::with_capacity(4096)));
pub(crate) fn record(app: &crate::app::RainApp, ctx: &egui::Context, start: Instant) {
    use crate::app::Dialog;
    let (picker, since) = match (&app.dialog, &app.closing) {
        (Some(Dialog::Mapping), _) => ("open", app.dialog_start),
        (None, Some((Dialog::Mapping, t))) => ("close", *t),
        _ => ("-", app.tick),
    };
    let sample = Sample {
        sorting: app.node_motion.moving() || app.picker_motion.moving(),
        pointer: ctx.input(|i| {
            let p = &i.pointer;
            let mut flag = u16::from(i.focused)
                | (u16::from(p.has_pointer()) << 1)
                | (u16::from(p.any_down()) << 2)
                | (u16::from(p.any_click()) << 3)
                | (u16::from(p.is_decidedly_dragging()) << 4);
            for e in &i.events {
                flag |= match e {
                    egui::Event::PointerGone => 32,
                    egui::Event::PointerButton { pressed: true, .. } => 64,
                    egui::Event::PointerButton { pressed: false, .. } => 128,
                    egui::Event::PointerMoved(_) => 256,
                    _ => 0,
                };
            }
            flag
        }),
        picker,
        age_ms: ((app.tick - since) * 1000.) as i64,
        start,
        paint_us: start.elapsed().as_micros(),
        page: app.page,
        section: app.setting,
        main: app.page_motion.moving(),
        settings: app.settings_motion.moving(),
    };
    SAMPLES.with_borrow_mut(|frames| {
        if frames.len() < 4096 {
            frames.push(sample)
        }
    });
}
pub(crate) fn save() {
    let Some(path) = std::env::var_os("RAIN_REVIEW_FRAME_CSV") else {
        return;
    };
    SAMPLES.with_borrow(|frames| {
        let Some(first) = frames.first() else {
            return;
        };
        let Ok(file) = std::fs::File::create(path) else {
            return;
        };
        let mut out = std::io::BufWriter::new(file);
        let _ = writeln!(
            out,
            "time_us,paint_us,page,section,main,settings,picker,age_ms,sorting,pointer"
        );
        for f in frames {
            let _ = writeln!(
                out,
                "{},{},{},{},{},{},{},{},{},{}",
                (f.start - first.start).as_micros(),
                f.paint_us,
                f.page,
                f.section,
                f.main,
                f.settings,
                f.picker,
                f.age_ms,
                f.sorting,
                f.pointer
            );
        }
    });
}
