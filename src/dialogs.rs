use crate::{
    app::{Dialog::*, RainApp},
    glass::*,
    model::*,
    parser::{fingerprint, parse_share_links},
    scroll::{Edges, SoftScroll},
    subscription::valid_source,
};
use egui::*;

// LeiBox glass-popup.tsx: the long dimension leads, the other springs
// past its destination. Closing from a partial opening starts where it was.
struct Popover {
    surface: Rect,
    radius: f32,
    opacity: f32,
    transform: egui::emath::TSTransform,
}
fn appearance_morph(target: Rect, anchor: Pos2, age: f32, closing: Option<f32>) -> Popover {
    let critical = |freq: f32, t: f32| (1. + freq * t) * (-freq * t).exp();
    let smooth = |v: f32| {
        let v = v.clamp(0., 1.);
        v * v * (3. - 2. * v)
    };
    let age = age.max(0.);
    let t = (age - 0.1).max(0.);
    let rest = closing.map_or(1., |s| critical(14., s));
    let lead = (1. - critical(30., t)) * rest;
    let wd = 16. * (1_f32 - 0.58 * 0.58).sqrt();
    let cross = (1. - (-9.28 * t).exp() * ((wd * t).cos() + 9.28 / wd * (wd * t).sin())) * rest;
    let calm = (1. - critical(12., t)) * rest;
    let drop = (1. - critical(9., (age - 0.2).max(0.))) * rest;
    let kick = 17.5 / 8_f32.sqrt();
    let recoil = 80. * (-kick * 0.6 * age).exp() * (kick * 0.8 * age).sin() / (kick * 0.8) * rest;
    let size = vec2(
        28. + (target.width() - 28.) * cross,
        28. + (target.height() - 28.) * lead,
    );
    let mut center = pos2(
        lerp(anchor.x..=target.center().x, cross),
        lerp((anchor.y + recoil)..=target.center().y, lead) - 60. * (lead - drop).max(0.),
    );
    center.y = center.y.max(size.y * 0.5 + 12.);
    let half = size.min_elem() * 0.5;
    let radius = lerp(half..=26., smooth((calm - 0.3) / 0.7)).min(half);
    let surface = Rect::from_center_size(center, size);
    // A still-round end cannot fit the final rectangular content box. Keep
    // its four corners in the glass instead of clipping a label mid-spring.
    let safe = size - Vec2::splat(2. * radius * (1. - std::f32::consts::FRAC_1_SQRT_2));
    let scale = (size / target.size())
        .min_elem()
        .min((safe / target.shrink(16.).size()).min_elem());
    let opacity = smooth(calm / 0.75) * closing.map_or(1., |s| (1. - s / 0.12).max(0.));
    Popover {
        surface,
        radius,
        opacity,
        transform: egui::emath::TSTransform::new(
            center.to_vec2() - target.center().to_vec2() * scale,
            scale,
        ),
    }
}

fn slider(ui: &mut Ui, g: &Glass, label: &str, value: f32) -> Option<f32> {
    let r = row(ui, 52.);
    g.text(ui, at(r, 3., 0., r.width() - 64., 21.), label, 13.5);
    let rail = at(r, 0., 36., r.width(), 8.);
    #[cfg(test)]
    ui.ctx()
        .data_mut(|d| d.insert_temp(Id::new(("track", label)), rail));
    let handle = ui
        .interact(
            rail.expand2(vec2(2., 11.)),
            ui.id().with(label),
            Sense::click_and_drag(),
        )
        .on_hover_cursor(CursorIcon::PointingHand);
    let mut next = value;
    let (down, up, pos, focus, dt) = ui.input(|i| {
        (
            i.pointer.primary_pressed(),
            i.pointer.primary_released(),
            i.pointer.interact_pos(),
            i.focused,
            i.stable_dt,
        )
    });
    let held = handle.is_pointer_button_down_on() && focus;
    let pos = handle.interact_pointer_pos().or(pos);
    let grab = handle.id.with("grab");
    let lens = handle.id.with("knob");
    // A short click can press and release between two rendered frames.
    // It still selects the rail position without moving an already grabbed thumb.
    if down && (held || handle.clicked()) && focus {
        handle.request_focus();
        if let Some(p) = pos {
            let (cx, hx) = ui
                .ctx()
                .data(|d| d.get_temp::<(f32, f32)>(lens))
                .unwrap_or((rail.width() * value / 100., 16.5));
            let local = p.x - rail.left();
            let start = if (local - cx).abs() <= hx + 2. {
                value
            } else {
                (100. * local / rail.width()).clamp(0., 100.)
            };
            ui.ctx()
                .data_mut(|d| d.insert_temp(grab, (local, start, value)));
        }
    }
    if (held || up) && focus {
        if let (Some(p), Some((x, start, before))) =
            (pos, ui.ctx().data(|d| d.get_temp::<(f32, f32, f32)>(grab)))
        {
            let dx = p.x - rail.left() - x;
            next = if dx.abs() < 0.001 && start == before {
                before
            } else {
                (start + 100. * dx / rail.width()).round().clamp(0., 100.)
            };
        }
    }
    if !held || up {
        ui.ctx().data_mut(|d| d.remove::<(f32, f32, f32)>(grab));
    }
    if handle.has_focus() {
        ui.memory_mut(|m| {
            m.set_focus_lock_filter(
                handle.id,
                egui::EventFilter {
                    horizontal_arrows: true,
                    vertical_arrows: true,
                    ..Default::default()
                },
            )
        });
        next = ui.input_mut(|i| {
            let mut key = |k| i.consume_key(Modifiers::NONE, k);
            if key(Key::Home) {
                0.
            } else if key(Key::End) {
                100.
            } else if key(Key::ArrowRight) || key(Key::ArrowUp) {
                (next.floor() + 1.).min(100.)
            } else if key(Key::ArrowLeft) || key(Key::ArrowDown) {
                (next.ceil() - 1.).max(0.)
            } else {
                next
            }
        });
    }
    fit(
        ui,
        right(r, 3., 0., 60., 21.),
        &format!("{next:.0}%"),
        13.5,
        g.muted,
        Align2::RIGHT_CENTER,
    );
    let progress = next / 100.;
    let (smooth, velocity) = spring_state(ui, handle.id.with("smooth"), progress, 30., 1.);
    let stretch = ui.ctx().data_mut(|d| {
        let v = d.get_temp_mut_or_insert_with(handle.id.with("stretch"), || 0_f32);
        *v +=
            ((velocity * rail.width() * 4. * 0.00009).clamp(-0.04, 0.04) - *v) * (dt * 18.).min(1.);
        if v.abs() < 0.0001 {
            *v = 0.;
        }
        *v
    });
    if stretch != 0. {
        ui.ctx().request_repaint();
    }
    let press =
        spring(ui, handle.id.with("press"), u8::from(held) as f32, 16., 0.6).clamp(-0.12, 1.15);
    let color = match label {
        "玻璃通透" => Color32::from_rgb(34, 197, 94),
        "卡片模糊" => Color32::from_rgb(0, 132, 255),
        _ => CONTROL_BLUE,
    };
    let pc = press.clamp(0., 1.);
    let size = vec2(33., 17.) + vec2(28.25, 13.) * press;
    let inset = (size.x * 0.5 * (1. - 0.44 * pc)).min(rail.width() * 0.5);
    let x = (smooth * rail.width() - 5.5 * pc).clamp(inset, rail.width() - inset);
    ui.ctx()
        .data_mut(|d| d.insert_temp(lens, (x, size.x * 0.5)));
    let knob = Rect::from_center_size(rail.left_center() + vec2(x, 0.), size);
    g.thumb(
        ui,
        knob,
        crate::gpu_fx::ControlLens {
            track: rail,
            color,
            press,
            stretch,
            fill: smooth,
            switch: false,
        },
    );
    if next != value {
        ui.ctx().request_repaint();
        Some(next)
    } else {
        None
    }
}
impl RainApp {
    fn appearance_controls(&mut self, ui: &mut Ui, g: &Glass) {
        let line = row(ui, 31.);
        let loading = self.wall.loading();
        if g.button(
            ui,
            "choose-image",
            at(line, 0., 0., 119., 31.),
            if loading {
                "读取中…"
            } else {
                "更换壁纸"
            },
            false,
        ) && !loading
        {
            if let Some(path) = rfd::FileDialog::new()
                .add_filter("壁纸", &["png", "jpg", "jpeg", "webp", "bmp"])
                .pick_file()
            {
                self.wall.request(path, ui.ctx());
            }
        }
        let o = &mut self.p.optics;
        let plain = matches!(o.background, Background::Plain);
        if g.button(
            ui,
            "clear-image",
            right(line, 0., 0., 119., 31.),
            if plain { "默认图" } else { "移除" },
            false,
        ) {
            self.wall.cancel();
            o.background = if plain {
                Background::Rain
            } else {
                Background::Plain
            };
            self.dirty = true;
        }
        // Only translate edited values. Existing profiles may have fractional settings.
        if let Some(v) = slider(ui, g, "边缘倒角宽度", o.bezel * 0.5) {
            o.bezel = v * 2.;
            self.dirty = true;
        }
        if let Some(v) = slider(ui, g, "卡片模糊", o.blur * 6.25) {
            o.blur = v / 6.25;
            self.dirty = true;
        }
        if let Some(v) = slider(ui, g, "玻璃通透", 100. - o.tint) {
            o.tint = 100. - v;
            self.dirty = true;
        }
    }
    pub fn dialogs(&mut self, ctx: &Context, g: &Glass, rail: Rect) {
        let (dialog, closing_at) = if let Some(id) = self.dialog.clone() {
            (id, None)
        } else if let Some((id, when)) = self.closing.clone() {
            (id, Some(when))
        } else {
            return;
        };
        let id = Id::new(("modal", &dialog));
        let appearance = dialog == Appearance;
        let closing = closing_at.is_some();
        let closing_age = closing_at.map(|when| (self.tick - when) as f32);
        let age = if self.animations {
            (closing_at.unwrap_or(self.tick) - self.dialog_start) as f32
        } else {
            2.
        };
        let morph = self.animations && appearance && (closing || age < 1.2);
        let sheet = if self.animations && !appearance {
            crate::motion::Sheet::sample(self.dialog_start, closing_at, self.tick)
        } else {
            crate::motion::Sheet::sample(0., None, 1.)
        };
        if closing
            && (!self.animations
                || if appearance {
                    closing_age.unwrap_or_default() >= 0.72
                } else {
                    sheet.progress <= 0.
                })
        {
            self.closing = None;
            self.clear_dialog_inputs();
            return;
        }
        let k = if morph {
            closing_age.map_or(1., |t| 1. - ((t - 0.48) / 0.24).clamp(0., 1.))
        } else {
            sheet.content
        };
        if morph || sheet.progress < 1. || closing {
            ctx.request_repaint();
        }
        let mut close = false;
        let margin = if appearance { 16 } else { 22 };
        let frame = Frame::NONE.inner_margin(margin).corner_radius(20);
        let area = if appearance {
            Modal::default_area(id).anchor(
                Align2::LEFT_TOP,
                rail.min - ctx.screen_rect().min + vec2(3.5, 18.),
            )
        } else {
            Modal::default_area(id)
                .fade_in(false)
                .anchor(Align2::CENTER_CENTER, vec2(0., sheet.offset))
        };
        let modal = Modal::new(id)
            .area(area)
            .frame(frame)
            .backdrop_color(if appearance {
                Color32::TRANSPARENT
            } else {
                Color32::from_black_alpha((67. * sheet.veil) as u8)
            })
            .show(ctx, |ui| {
                let mut layer = g.clone();
                layer.alpha = k;
                let g = &layer;
                crate::contrast::surface(ctx, ui.layer_id(), Rect::EVERYTHING, &g.o, 0., false);
                ui.set_width(if appearance {
                    244.
                } else if dialog == Mapping {
                    472.
                } else if matches!(dialog, Services | Routing) {
                    524.
                } else if dialog == Exit {
                    (ctx.screen_rect().width() - 68.).clamp(290., 508.)
                } else {
                    432.
                });
                ui.set_opacity(k);
                ui.spacing_mut().item_spacing = vec2(0., 10.);
                let shadow = ui.painter().add(Shape::Noop);
                let surface = ui.painter().add(Shape::Noop);
                let popover = |bounds: Rect| {
                    appearance_morph(bounds, rail.right_top() + vec2(-29., 31.), age, closing_age)
                };
                let finish = |ui: &Ui, edges: Option<Edges>| {
                    let bounds = ui.min_rect().expand(margin as f32);
                    let (bounds, radius) = if morph {
                        let pop = popover(bounds);
                        (pop.surface, pop.radius)
                    } else {
                        (
                            bounds.shrink(sheet.inset),
                            if appearance {
                                26.
                            } else {
                                20. + sheet.inset * 0.32
                            },
                        )
                    };
                    let optics = g.o.clone();
                    let mut painter = ui.painter().clone();
                    painter.set_clip_rect(ctx.screen_rect());
                    if !appearance {
                        painter.set_opacity(sheet.glass);
                    }
                    painter.set(
                        shadow,
                        Shadow {
                            offset: [0, 7],
                            blur: 23,
                            spread: 0,
                            color: Color32::from_black_alpha(38),
                        }
                        .as_shape(bounds, CornerRadius::same(radius.round() as u8)),
                    );
                    // Sample the wallpaper only. Keep coverage complete while
                    // content fades, so lower-page text never ghosts through.
                    painter.set(
                        surface,
                        crate::gpu_fx::glass_card_callback(bounds, radius, &optics, sheet.glass),
                    );
                    if let Some(edges) = edges {
                        edges.sheet(g, bounds, radius, sheet.glass);
                    }
                    #[cfg(test)]
                    ctx.data_mut(|d| d.insert_temp(Id::new("modal-surface"), bounds));
                };
                if appearance {
                    ui.spacing_mut().item_spacing.y = 14.;
                    let mut content = g.clone();
                    if morph {
                        let bounds = Rect::from_min_size(
                            ui.cursor().min,
                            vec2(
                                244.,
                                20. + 31. + 3. * 52. + 40. + 5. * ui.spacing().item_spacing.y,
                            ),
                        )
                        .expand(margin as f32);
                        let pop = popover(bounds);
                        content.transform = pop.transform;
                        content.alpha = pop.opacity;
                    }
                    ui.with_visual_transform(content.transform, |ui| {
                        if closing || age < 0.31 {
                            ui.disable();
                        }
                        ui.set_opacity(content.alpha);
                        let g = &content;
                        let title = row(ui, 20.);
                        fit_font(
                            ui,
                            title,
                            "壁纸与玻璃质感",
                            semibold(13.),
                            g.ink,
                            Align2::LEFT_CENTER,
                        );
                        self.appearance_controls(ui, g);
                        let done = right(row(ui, 40.), 0., 0., 68., 40.);
                        #[cfg(test)]
                        ctx.data_mut(|d| d.insert_temp(Id::new("appearance-done"), done));
                        close = g.button(ui, "appearance-done", done, "完成", true);
                    });
                    finish(ui, None);
                    return;
                }
                let mut edges = None;
                ui.scope_builder(pane_builder(closing || k == 0.), |ui| {
                    let title = match &dialog {
                        Appearance => unreachable!(),
                        Kernel => "内核运行详情",
                        Routing => "分流规则",
                        Services => "连通性检测",
                        Import => "导入节点",
                        Exit => "出口地区检测",
                        Add => "添加订阅",
                        Backup => "选择备用节点",
                        NodeGroup(_) => "选择节点",
                        Mapping => "协议内核",
                        Details(_) => "订阅详情",
                        Delete(id) => {
                            if self.p.subs.iter().any(|s| &s.id == id) {
                                "删除订阅"
                            } else {
                                "删除手动节点"
                            }
                        }
                    };
                    let header = row(ui, 32.);
                    g.text(ui, header, title, 19.);
                    let dismiss = right(header, 0., 0., 32., 32.);
                    #[cfg(test)]
                    ctx.data_mut(|d| d.insert_temp(Id::new("dialog-close"), dismiss));
                    if g.icon(
                        ui,
                        "dismiss",
                        dismiss,
                        crate::icons::IconKind::Close,
                        "关闭",
                    ) {
                        close = true;
                    }
                    match dialog.clone() {
                        Appearance => unreachable!(),
                        Kernel => {
                            let status = self.core.as_ref().map_or("未运行", |c| c.name);
                            for (name, value) in [
                                ("所属引擎", status.to_string()),
                                ("旧连接", {
                                    let list = crate::engine::Engine::ALL
                                        .into_iter()
                                        .filter_map(|engine| {
                                            let n = self.old_connections(engine);
                                            (n > 0).then(|| format!("{} {n} 条", engine.label()))
                                        })
                                        .collect::<Vec<_>>();
                                    if list.is_empty() {
                                        "无".to_owned()
                                    } else {
                                        list.join(" · ")
                                    }
                                }),
                                ("界面内存", format!("{:.1} MB", self.mem)),
                                ("出站模式", ROUTES[self.p.route].into()),
                                ("本地端口", {
                                    let (socks, http) = self.display_ports();
                                    format!("SOCKS5 {socks} / HTTP {http}")
                                }),
                                (
                                    "Wintun 网卡",
                                    if self.verification.tun_unverified {
                                        "路由未生效"
                                    } else if self.network.as_ref().is_some_and(|n| n.active.tun) {
                                        "已接管"
                                    } else {
                                        "未启用"
                                    }
                                    .into(),
                                ),
                                ("渲染设备", self.gpu.clone()),
                            ] {
                                let line = row(ui, 37.);
                                g.sub(ui, at(line, 0., 0., 96., 37.), name);
                                fit(
                                    ui,
                                    right(line, 0., 0., 321., 37.),
                                    &value,
                                    14.,
                                    g.ink,
                                    Align2::RIGHT_CENTER,
                                );
                            }
                        }
                        Routing => self.routing_dialog(ui, g),
                        Services => {
                            let running = self.service_job.is_some();
                            let count = self.service_job.as_ref().map_or_else(
                                || self.sites.iter().filter(|&&v| v > 0).count(),
                                |job| job.done,
                            );
                            if self.network.as_ref().is_some_and(|n| n.verified()) {
                                fit(
                                    ui,
                                    right(header, 44., 0., 140., 32.),
                                    &if running {
                                        format!("检测中 {count} / {}", SITES.len())
                                    } else {
                                        format!("{count} / {} 有响应", SITES.len())
                                    },
                                    13.,
                                    g.muted,
                                    Align2::RIGHT_CENTER,
                                );
                            }
                            for j in 0..6 {
                                let line = row(ui, 43.);
                                for i in 0..2 {
                                    let idx = j * 2 + i;
                                    let b = tile(line, i, 2, 10.);
                                    g.inset(ui, b, 12.);
                                    let label = at(b, 12., 0., b.width() - 102., b.height());
                                    g.text(ui, label, SITES[idx].0, 13.);
                                    if let Some(secs) = self.site_age(idx) {
                                        ui.interact(
                                            label,
                                            ui.id().with(("probe-age", idx)),
                                            Sense::hover(),
                                        )
                                        .on_hover_text(format!("{secs} 秒前"));
                                    }
                                    let v = self.sites[idx];
                                    crate::pages::service_reading(
                                        ui,
                                        g,
                                        right(b, 7., 0., 85., 43.),
                                        self.network.as_ref().is_some_and(|n| n.verified()),
                                        v,
                                        13.,
                                    );
                                }
                            }
                            let r = row(ui, 35.);
                            if self.ingress_warning() {
                                fit(
                                    ui,
                                    at(r, 0., 0., r.width() - 124., 35.),
                                    "接管异常",
                                    12.,
                                    GOLD,
                                    Align2::CENTER_CENTER,
                                );
                            }
                            if g.button(
                                ui,
                                "check",
                                right(r, 0., 0., 112., 35.),
                                if running {
                                    "停止检测"
                                } else {
                                    "重新检测"
                                },
                                true,
                            ) {
                                self.services(ui)
                            }
                        }
                        Import => {
                            let frame = ui.painter().add(Shape::Noop);
                            let editor = glass_editor(ui, ui.available_rect_before_wrap(), |ui| {
                                ui.add(
                                    TextEdit::multiline(&mut self.input)
                                        .frame(false)
                                        .text_color(Color32::WHITE)
                                        .font(mono(14.))
                                        .desired_rows(7)
                                        .desired_width(f32::INFINITY)
                                        .margin(vec2(10., 8.))
                                        .hint_text(
                                            RichText::new("节点分享链接 / Base64 / WireGuard 配置")
                                                .font(mono(14.))
                                                .color(Color32::from_white_alpha(210)),
                                        ),
                                )
                            });
                            g.edit_surface(ui, frame, editor.rect, &editor);
                            let r = row(ui, 34.);
                            if g.button(ui, "import-go", right(r, 0., 0., 98., 34.), "导入", true)
                            {
                                let count = self.p.add_manual(parse_share_links(
                                    &self.input,
                                    None,
                                    "手动节点",
                                ));
                                if count == 0 {
                                    self.notice("没有可导入的新节点", true)
                                } else {
                                    self.p.node_scope = Some("manual".into());
                                    self.p.node_filter = 0;
                                    self.check_scope();
                                    self.input.clear();
                                    self.notice(&format!("已导入 {count} 个节点"), false);
                                    close = true
                                }
                            }
                        }
                        Exit => edges = self.exit_sheet(ui, g),
                        Add => {
                            let line = row(ui, 36.);
                            field(g, ui, line, &mut self.name, "名称", Align::Min);
                            let line = row(ui, 36.);
                            field(
                                g,
                                ui,
                                line,
                                &mut self.url,
                                "HTTP / HTTPS 订阅地址或本地文件路径",
                                Align::Min,
                            );
                            let line = row(ui, 36.);
                            if g.button(
                                ui,
                                "add-go",
                                right(line, 0., 0., 94., line.height()),
                                "保存",
                                true,
                            ) {
                                let url = self.url.trim().to_owned();
                                let id = format!("s{:016x}", fingerprint(&url));
                                if !valid_source(&url) || self.name.trim().is_empty() {
                                    self.notice("请填写名称和有效的订阅地址", true)
                                } else if self.p.subs.iter().any(|s| s.id == id || s.url == url) {
                                    self.notice("订阅已存在", true)
                                } else {
                                    let s = Subscription {
                                        id,
                                        name: self.name.trim().into(),
                                        url,
                                        enabled: true,
                                        updated: 0,
                                        attempted: 0,
                                        partial: false,
                                        usage: Default::default(),
                                    };
                                    self.p.subs.push(s.clone());
                                    self.check_scope();
                                    self.name.clear();
                                    self.url.clear();
                                    self.enqueue_refresh(&s.id, ui.ctx());
                                    close = true
                                }
                            }
                        }
                        NodeGroup(source) => {
                            let mut choice = None;
                            let catalog = self.catalog();
                            if let Some(group) = catalog
                                .summaries(&self.p)
                                .find(|s| s.id == source.as_deref())
                            {
                                let head = row(ui, 24.);
                                g.text(
                                    ui,
                                    at(head, 0., 0., head.width() - 80., 24.),
                                    group.name,
                                    14.,
                                );
                                fit_font(
                                    ui,
                                    right(head, 0., 0., 76., 24.),
                                    &format!("{} 个节点", group.count),
                                    semibold(12.),
                                    g.muted,
                                    Align2::RIGHT_CENTER,
                                );
                                let nodes = group.indices;
                                ui.spacing_mut().scroll.floating = false;
                                ui.spacing_mut().scroll.bar_width = 5.;
                                ui.spacing_mut().item_spacing.y = 6.;
                                let visible = ((ctx.screen_rect().height() - 164.) / 54.)
                                    .floor()
                                    .clamp(1., 7.)
                                    .min(nodes.len() as f32);
                                let height = visible * 54. - 6.;
                                let list_edges = ScrollArea::vertical()
                                    .id_salt(("group-picker", &source))
                                    .min_scrolled_height(height)
                                    .max_height(height)
                                    .auto_shrink([false, true])
                                    .soft_rows(ui, 48., nodes.len(), |ui, range| {
                                        let origin =
                                            ui.max_rect().min - vec2(0., range.start as f32 * 54.);
                                        let size = vec2(ui.available_width(), 48.);
                                        self.picker_motion.update(
                                            crate::node_motion::Layout {
                                                view: Id::new((
                                                    "picker",
                                                    &source,
                                                    size.x.to_bits(),
                                                )),
                                                revision: self.delay_revision,
                                                count: self.p.nodes.len(),
                                                size,
                                                viewport: ui
                                                    .clip_rect()
                                                    .translate(-origin.to_vec2()),
                                                time: self.tick,
                                                enabled: self.animations,
                                            },
                                            nodes.iter().enumerate().map(|(i, &idx)| {
                                                let n = &self.p.nodes[idx];
                                                (
                                                    idx,
                                                    Id::new(&n.id),
                                                    n.delay_ms(),
                                                    pos2(0., i as f32 * 54.),
                                                )
                                            }),
                                        );
                                        let mut lines = Vec::with_capacity(range.len());
                                        for i in range {
                                            let line = row(ui, 48.);
                                            if !self.picker_motion.in_flight(nodes[i]) {
                                                lines.push((nodes[i], line));
                                            }
                                        }
                                        self.picker_motion
                                            .append_visible(ui, origin, size, &mut lines);
                                        for (idx, line) in lines {
                                            let n = &self.p.nodes[idx];
                                            let selected = self.p.selected.as_ref() == Some(&n.id);
                                            let hit = g
                                                .hit(ui, ("group-choice", &n.id), line)
                                                .on_hover_ui(|ui| {
                                                    crate::pages::address_tip(
                                                        ui,
                                                        n.connection_details(),
                                                    );
                                                });
                                            let hover = slide(
                                                ui,
                                                hit.id.with("hover"),
                                                u8::from(hit.hovered()) as f32,
                                                0.16,
                                            );
                                            g.choice_surface(
                                                ui,
                                                line.expand(hover * 0.5),
                                                11.,
                                                hover,
                                                u8::from(selected) as f32,
                                            );
                                            let flagged = crate::icons::paint_flag(
                                                ui.painter(),
                                                at(line, 12., 17., 20., 14.),
                                                n.display_flag(),
                                            );
                                            stacked_label(
                                                ui,
                                                at(
                                                    line,
                                                    if flagged { 42. } else { 12. },
                                                    0.,
                                                    line.width()
                                                        - if flagged { 145. } else { 115. },
                                                    48.,
                                                ),
                                                (n.display_name(), 13., g.ink),
                                                (&n.proto, 11.5, g.muted),
                                                5.,
                                            );
                                            let ms = n.delay_ms();
                                            crate::pages::delay_pill(
                                                ui,
                                                g,
                                                right(line, 10., 13., 84., 22.),
                                                ms,
                                            );
                                            if hit.clicked() {
                                                choice = Some(n.id.clone());
                                                close = true;
                                            }
                                        }
                                    });
                                edges = Some(list_edges);
                            } else {
                                let empty = row(ui, 56.);
                                g.mid(ui, empty, "暂无节点", g.muted);
                            }
                            if let Some(id) = choice {
                                self.select_node(id, ctx);
                            }
                        }
                        Backup => {
                            let line = row(ui, 24.);
                            g.sub(ui, line, format!("已选 {} / 5", self.pending.len()));
                            let list = self.p.ordered();
                            if list.is_empty() {
                                let r = row(ui, 74.);
                                g.mid(ui, r, "暂无其他节点", g.muted)
                            }
                            ui.spacing_mut().scroll.floating = false;
                            ui.spacing_mut().scroll.bar_width = 5.;
                            let pitch = 45. + ui.spacing().item_spacing.y;
                            let height = (list.len().min(6) as f32 * pitch
                                - ui.spacing().item_spacing.y)
                                .max(1.);
                            let list_edges = ScrollArea::vertical()
                                .id_salt("backup-nodes")
                                .min_scrolled_height(height)
                                .max_height(height)
                                .soft_rows(ui, 45., list.len(), |ui, range| {
                                    for n in &list[range] {
                                        let line = row(ui, 45.);
                                        let b = right(line, 10., 0., 90., 45.);
                                        let idx = self.pending.iter().position(|id| *id == n.id);
                                        let pick =
                                            g.hit(ui, &n.id, line).on_hover_text(&n.src_name);
                                        let hover = slide(
                                            ui,
                                            pick.id.with("hover"),
                                            u8::from(pick.hovered()) as f32,
                                            0.16,
                                        );
                                        let selected = slide(
                                            ui,
                                            pick.id.with("picked"),
                                            u8::from(idx.is_some()) as f32,
                                            0.18,
                                        );
                                        g.choice_surface(
                                            ui,
                                            line.expand(hover * 0.5),
                                            12.,
                                            hover,
                                            selected,
                                        );
                                        let flagged = crate::icons::paint_flag(
                                            ui.painter(),
                                            at(line, 12., 15.5, 20., 14.),
                                            n.display_flag(),
                                        );
                                        g.text(
                                            ui,
                                            at(
                                                line,
                                                if flagged { 42. } else { 12. },
                                                0.,
                                                line.width() - if flagged { 157. } else { 127. },
                                                45.,
                                            ),
                                            n.display_name(),
                                            14.,
                                        );
                                        g.mid(
                                            ui,
                                            b,
                                            idx.map_or_else(
                                                || n.proto.clone(),
                                                |i| format!("备用 #{}", i + 1),
                                            ),
                                            g.blue,
                                        );
                                        if pick.clicked() {
                                            if let Some(i) = idx {
                                                self.pending.remove(i);
                                            } else if self.pending.len() < 5 {
                                                self.pending.push(n.id.clone())
                                            }
                                        }
                                    }
                                });
                            edges = Some(list_edges);
                            let line = row(ui, 34.);
                            if g.button(
                                ui,
                                "backup-save",
                                right(line, 0., 0., 95., 34.),
                                "保存",
                                true,
                            ) {
                                self.p.backups = self.pending.clone();
                                self.check_scope();
                                close = true
                            }
                        }
                        Mapping => {
                            use crate::engine::{Engine, PROTOCOLS};
                            let installed = self.installed_engines();
                            // Reserve whole rows on the initial sizing pass, independent of the default area height.
                            let available = (ctx.screen_rect().height() - 156.).max(100.);
                            let pitch =
                                (available / PROTOCOLS.len() as f32).floor().clamp(46., 54.);
                            let height =
                                (available / pitch).floor().min(PROTOCOLS.len() as f32) * pitch;
                            ui.spacing_mut().scroll.floating = false;
                            ui.spacing_mut().scroll.bar_width = 5.;
                            let list_edges = ScrollArea::vertical()
                                .id_salt("protocol-map")
                                .min_scrolled_height(height)
                                .max_height(height)
                                .auto_shrink([false, false])
                                .soft(ui, |ui| {
                                    ui.spacing_mut().item_spacing.y = 4.;
                                    let mut grid =
                                        Vec::with_capacity(PROTOCOLS.len() * Engine::ALL.len());
                                    for (index, &protocol) in PROTOCOLS.iter().enumerate() {
                                        let line = row(ui, pitch - 4.);
                                        if !ui.is_rect_visible(line) {
                                            continue;
                                        }
                                        let choices = right(
                                            line,
                                            4.,
                                            (line.height() - 34.) / 2.,
                                            line.width() - 134.,
                                            34.,
                                        );
                                        // Resolve the entire row before painting it so neither the
                                        // previous highlight nor a stale caption survives the click.
                                        let responses = Engine::ALL.map(|engine| {
                                            let i = engine.id();
                                            let id = ("engine", index, i);
                                            let r = tile(choices, i, Engine::ALL.len(), 6.);
                                            let enabled = engine.supports(protocol);
                                            let response = if enabled {
                                                g.button_hit(ui, id, r)
                                            } else {
                                                let disabled = ui.new_child(
                                                    UiBuilder::new()
                                                        .id_salt(id)
                                                        .max_rect(r)
                                                        .disabled(),
                                                );
                                                g.hit(&disabled, id, r)
                                            };
                                            if enabled && response.clicked() {
                                                self.select_live_engine(protocol, engine, ctx);
                                            }
                                            (engine, response, enabled)
                                        });
                                        let selected = self.p.engine_for(protocol);
                                        for (engine, response, enabled) in responses {
                                            grid.push(EngineChoice {
                                                response,
                                                label: engine.label(),
                                                selected: engine == selected,
                                                compatible: enabled,
                                            });
                                        }
                                        let title = at(line, 2., 0., 124., line.height());
                                        if installed[selected.id()] {
                                            g.text(ui, title, protocol, 14.);
                                        } else {
                                            stacked_label(
                                                ui,
                                                title,
                                                (protocol, 14., g.ink),
                                                ("待下载", 12., g.muted),
                                                7.,
                                            );
                                        }
                                    }
                                    g.engine_grid(ui, grid, pitch);
                                });
                            edges = Some(list_edges);
                        }
                        Details(id) => {
                            if let Some(s) = self.p.subs.iter().find(|s| s.id == id).cloned() {
                                let r = row(ui, 34.);
                                g.text(ui, at(r, 0., 0., 346., 34.), &s.name, 16.);
                                if g.switch(ui, "enable", right(r, 0., 0., 54., 34.), s.enabled) {
                                    if s.enabled
                                        && self
                                            .p
                                            .current()
                                            .is_some_and(|n| n.src_id.as_ref() == Some(&id))
                                    {
                                        self.disconnect()
                                    }
                                    self.p.subs.iter_mut().find(|s| s.id == id).unwrap().enabled =
                                        !s.enabled;
                                    self.check_scope();
                                }
                                let r = row(ui, 28.);
                                g.sub(ui, r, format!("订阅用量    {}", crate::pages::amount(&s)));
                                let r = row(ui, 28.);
                                g.sub(
                                    ui,
                                    r,
                                    format!(
                                        "节点数    {}",
                                        self.p
                                            .nodes
                                            .iter()
                                            .filter(|n| n.src_id.as_ref() == Some(&id))
                                            .count()
                                    ),
                                );
                                let r = row(ui, 34.);
                                let buttons = if s.enabled { 3 } else { 2 };
                                if s.enabled
                                    && g.button(
                                        ui,
                                        "primary",
                                        tile(r, 0, buttons, 10.),
                                        if self.p.primary.as_ref() == Some(&id) {
                                            "当前主用"
                                        } else {
                                            "设为主用"
                                        },
                                        false,
                                    )
                                {
                                    self.p.primary = Some(id.clone());
                                    self.dirty = true;
                                }
                                if g.button(
                                    ui,
                                    "copy-url",
                                    tile(r, buttons - 2, buttons, 10.),
                                    "复制地址",
                                    false,
                                ) {
                                    ctx.copy_text(s.url.clone());
                                    self.notice("地址已复制", false)
                                }
                                if g.button(
                                    ui,
                                    "del-sub",
                                    tile(r, buttons - 1, buttons, 10.),
                                    "删除订阅",
                                    false,
                                ) {
                                    self.open(Delete(id))
                                }
                            } else {
                                close = true
                            }
                        }
                        Delete(id) => {
                            let sub = self.p.subs.iter().any(|s| s.id == id);
                            let r = row(ui, 40.);
                            g.text(
                                ui,
                                r,
                                if sub {
                                    "确认删除此订阅及其节点？"
                                } else {
                                    "确认删除此手动节点？"
                                },
                                15.,
                            );
                            let r = row(ui, 34.);
                            if g.button(ui, "cancel", right(r, 102., 0., 92., 34.), "取消", false)
                            {
                                close = true
                            }
                            if g.button(ui, "yes", right(r, 0., 0., 92., 34.), "删除", true) {
                                if self
                                    .p
                                    .current()
                                    .is_some_and(|n| n.id == id || n.src_id.as_ref() == Some(&id))
                                {
                                    self.disconnect()
                                }
                                self.p
                                    .nodes
                                    .retain(|n| n.id != id && n.src_id.as_ref() != Some(&id));
                                self.p.subs.retain(|s| s.id != id);
                                self.check_scope();
                                close = true;
                            }
                        }
                    }
                });
                finish(ui, edges);
            });
        if !closing && (modal.should_close() || close) && self.dialog.as_ref() == Some(&dialog) {
            self.closing = Some((dialog.clone(), self.tick));
            self.dialog = None;
            if !self.animations {
                self.clear_dialog_inputs();
            }
        }
        if self.dialog != Some(dialog) {
            ctx.request_repaint()
        }
    }
    pub fn settings(&mut self, ui: &mut Ui, g: &Glass) -> Option<Rect> {
        let height = (ui.ctx().screen_rect().bottom() - ui.cursor().top() - 24.).max(300.);
        let card = row(ui, height);
        g.card(ui, card);
        self.setting = self.setting.min(1);
        let tabs = ["通用", "关于"];
        let header = at(card, 21., 21., card.width() - 42., 36.);
        g.tabs(ui, "settings", header, &tabs, &mut self.setting);
        self.settings_motion
            .update(self.setting, self.tick, self.animations);
        if self.settings_motion.moving() {
            ui.ctx().request_repaint();
        }
        let clip = Rect::from_min_max(card.min + vec2(16., 69.), card.max - vec2(16., 16.))
            .intersect(ui.clip_rect());
        for pane in self.settings_motion.frames() {
            // Same spring, with a bounded residual on a wide maximized window.
            let shift = pane.x * clip.width();
            let shift = if pane.x * (if pane.page == 1 { 1. } else { -1. }) < 0. {
                5. * (shift / 5.).tanh()
            } else {
                shift
            };
            let dx = (shift * ui.ctx().pixels_per_point()).round() / ui.ctx().pixels_per_point();
            let mut child = ui.new_child(
                pane_builder(pane.page != self.setting || pane.opacity < 0.05)
                    .id_salt(("settings-content", pane.page))
                    .max_rect(clip.translate(vec2(dx, 0.))),
            );
            child.set_clip_rect(clip);
            child.set_opacity(ui.opacity() * pane.opacity);
            let mut layer = g.clone();
            layer.alpha *= pane.opacity;
            layer.card_phase = pane.card_phase();
            ScrollArea::vertical()
                .id_salt(("settings-scroll", pane.page))
                .auto_shrink([false, false])
                .soft(&mut child, |ui| {
                    ui.set_width((clip.width() - 12.).max(1.));
                    self.settings_content(ui, &layer, pane.page);
                })
                .card(g, card);
        }
        // A save can start a notice during this very frame. Use the fixed
        // header, never the scrolling rows or the outer glass border.
        (self.tick < self.toast.1 && self.page == 4).then(|| {
            let mut slot = header;
            slot.min.x += tabs_width(ui, &tabs) + 12.;
            slot
        })
    }
    fn settings_content(&mut self, ui: &mut Ui, g: &Glass, section: usize) {
        ui.spacing_mut().item_spacing.y = 8.;
        fn group(ui: &mut Ui, g: &Glass, name: &str) {
            let r = row(ui, 22.);
            g.text(ui, r, name, 14.);
        }
        fn setting(ui: &Ui, g: &Glass, r: Rect, title: &str, width: f32) -> Rect {
            g.inset(ui, card_surface(r, g.card_phase), 12.);
            g.text(
                ui,
                at(r, 14., 0., r.width() - width - 36., r.height()),
                title,
                13.,
            );
            right(r, 12., (r.height() - 34.) * 0.5, width, 34.)
        }
        if section == 0 {
            let wide = ui.available_width() >= 684.;
            let line = row(ui, 48.);
            let fields = if wide {
                at(line, 0., 0., line.width() - 320., 48.)
            } else {
                line
            };
            let edit_width = if fields.width() < 356. { 68. } else { 78. };
            let socks = setting(ui, g, tile(fields, 0, 2, 12.), "SOCKS5", edit_width);
            let http = setting(ui, g, tile(fields, 1, 2, 12.), "HTTP", edit_width);
            let edit_socks = named_field(
                g,
                ui,
                socks,
                &mut self.socks,
                "socks-port",
                "",
                Align::Center,
            );
            let edit_http =
                named_field(g, ui, http, &mut self.http, "http-port", "", Align::Center);
            if edit_socks.changed() || edit_http.changed() {
                self.cancel_port_search();
                self.toast.1 = self.tick;
            }
            let buttons = if wide {
                right(line, 0., 7., 308., 34.)
            } else {
                row(ui, 34.)
            };
            let random = if self.choosing_ports() {
                "取消随机"
            } else {
                "随机端口"
            };
            if g.button(ui, "random-ports", tile(buttons, 0, 3, 10.), random, false) {
                self.randomize_ports(ui.ctx());
            }
            if g.button(
                ui,
                "reset-ports",
                tile(buttons, 1, 3, 10.),
                "恢复默认",
                false,
            ) {
                self.reset_ports();
            }
            let label = if self.saving_ports() {
                "检查中…"
            } else {
                "保存端口"
            };
            if g.button(ui, "save-ports", tile(buttons, 2, 3, 10.), label, false) {
                self.save_ports();
            }
            let (socks, http) = self.display_ports();
            let saved = (self.p.socks, self.p.http);
            let draft = LocalPorts::parse(&self.socks, &self.http).map(|p| (p.socks, p.http));
            if draft != Ok(saved) && !self.saving_ports() {
                let r = row(ui, 20.);
                g.text(
                    ui,
                    r,
                    format!("更改未保存　原配置 SOCKS5 {} · HTTP {}", saved.0, saved.1),
                    12.,
                );
            }
            if (socks, http) != saved {
                let r = row(ui, 20.);
                g.text(
                    ui,
                    r,
                    format!("本次 SOCKS5 {socks} · HTTP {http}　新端口下次连接生效"),
                    12.,
                );
            }

            ui.add_space(8.);
            group(ui, g, "内核更新");
            if !cfg!(test) {
                self.inventory.refresh(ui.ctx());
            }
            self.scan_kernel_cache();
            let installed = self.installed_engines();
            let columns = if ui.available_width() >= 580. { 2 } else { 1 };
            for engines in crate::engine::Engine::ALL.chunks(columns) {
                let height = engines
                    .iter()
                    .map(|&e| self.kernel_tile_height(e, installed[e.id()]))
                    .fold(52., f32::max);
                let line = row(ui, height);
                for (i, &e) in engines.iter().enumerate() {
                    self.kernel_tile(
                        ui,
                        g,
                        tile(line, i, engines.len(), 12.),
                        e,
                        installed[e.id()],
                    );
                }
            }
            self.kernel_progress(ui, g);

            ui.add_space(8.);
            group(ui, g, "连接选项");
            let actions = row(ui, 38.);
            if g.button(ui, "backup", tile(actions, 0, 3, 12.), "备用节点", false) {
                self.open(Backup);
            }
            if g.button(ui, "map", tile(actions, 1, 3, 12.), "协议内核", false) {
                self.open(Mapping);
            }
            if g.button(
                ui,
                "rule-editor",
                tile(actions, 2, 3, 12.),
                "分流规则",
                self.p.rules_pending(),
            ) {
                self.open(Routing);
            }
            let mut r = [Rect::NOTHING; 4];
            let titles = ["仅测 TCP", "内核异常重启", "修复系统代理", "关闭到托盘"];
            let cols = if ui.available_width() >= 392. { 2 } else { 1 };
            for (index, labels) in titles.chunks(cols).enumerate() {
                let line = row(ui, 48.);
                for (i, label) in labels.iter().enumerate() {
                    r[index * cols + i] = setting(ui, g, tile(line, i, cols, 12.), label, 54.);
                }
            }
            if g.switch(ui, "close-to-tray", r[3], self.p.close_to_tray) {
                self.p.close_to_tray = !self.p.close_to_tray;
                self.dirty = true;
            }
            let old_tcp_only = self.p.tcp_only;
            for (i, value) in [
                &mut self.p.tcp_only,
                &mut self.p.restart_kernel,
                &mut self.p.repair_proxy,
            ]
            .into_iter()
            .enumerate()
            {
                if g.switch(ui, ("network-setting", i), r[i], *value) {
                    *value = !*value;
                    if i == 2
                        && let Some(net) = &self.network
                    {
                        net.set_proxy_repair(*value);
                    }
                    self.dirty = true;
                }
            }
            if self.p.tcp_only != old_tcp_only {
                self.delay_method_changed(ui.ctx());
            }
        } else {
            let (label, status) = self
                .update_job
                .as_ref()
                .map_or(("检查更新", String::new()), |u| u.button());
            let line = row(ui, 50.);
            let update = setting(
                ui,
                g,
                line,
                concat!("Rain  ", env!("CARGO_PKG_VERSION")),
                98.,
            );
            if !status.is_empty() && status != "Windows" {
                fit(
                    ui,
                    right(line, 122., 0., line.width() - 242., 50.),
                    &status,
                    12.,
                    g.muted,
                    Align2::RIGHT_CENTER,
                );
            }
            if g.button(ui, "app-update", update, label, false) {
                self.update_action(ui.ctx())
            }
            if !self.gpu.is_empty() {
                let line = row(ui, 40.);
                g.text(
                    ui,
                    at(line, 14., 0., line.width() - 28., 40.),
                    &self.gpu,
                    13.,
                );
            }
            let actions = row(ui, 38.);
            if g.button(ui, "open-dir", tile(actions, 0, 2, 12.), "配置目录", false) {
                if let Some(dir) = self.path.parent() {
                    if std::fs::create_dir_all(dir)
                        .and_then(|_| std::process::Command::new("explorer.exe").arg(dir).spawn())
                        .is_err()
                    {
                        self.problem("无法打开配置目录");
                    }
                }
            }
            if g.button(ui, "releases", tile(actions, 1, 2, 12.), "发布记录", false) {
                ui.ctx().open_url(OpenUrl::new_tab(format!(
                    "https://github.com/{}/releases",
                    crate::update::REPO
                )));
            }
        }
    }
}
