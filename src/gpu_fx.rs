use std::sync::atomic::{AtomicUsize, Ordering};

use bytemuck::{Pod, Zeroable};
use eframe::egui_wgpu::{self, CallbackResources, CallbackTrait, RenderState};
use egui::{PaintCallback, PaintCallbackInfo, Rect};

const SLOT_ALIGN: usize = 256;
const MAX_GLASS_SLOTS: usize = 256;

#[repr(C)]
#[derive(Clone, Copy, Pod, Zeroable)]
struct BlurUniform {
    dir: [f32; 2],
    texel: [f32; 2],
    sat: f32,
    bri: f32,
    step_scale: f32,
    _pad: f32,
}

#[repr(C)]
#[derive(Clone, Copy, PartialEq, Pod, Zeroable)]
struct BgUniform {
    win: [f32; 2],
    tex: [f32; 2],
    dim: f32,
    is_srgb: f32,
    _pad: [f32; 2],
}

#[repr(C)]
#[derive(Clone, Copy, Pod, Zeroable)]
struct GlassUniform {
    card: [f32; 4],    // x, y, w, h in physical px
    win_tex: [f32; 4], // win_w, win_h, tex_w, tex_h
    optics: [f32; 4],  // tint, bezel fraction, dark theme, page opacity
    surface: [f32; 4], // radius, scale, blur mixing, wallpaper dim
    output: [f32; 4],  // target colour space, reserved, control type, press
    track: [f32; 4],   // unoccluded control track in framebuffer coordinates
    accent: [f32; 4],  // active rail colour, fill fraction
    motion: [f32; 4],  // velocity stretch / split, selected, resting height, reserved
    fade: [f32; 4],    // y origin, signed reciprocal depth, left and right (px)
}
const _: () = assert!(std::mem::size_of::<GlassUniform>() <= SLOT_ALIGN);

#[derive(Clone, Copy)]
pub struct ControlLens {
    pub track: Rect,
    pub fill: f32,
    pub color: egui::Color32,
    pub press: f32,
    pub stretch: f32,
    pub switch: bool,
}
#[derive(Clone, Copy)]
pub struct ButtonGlass {
    pub tint: Option<egui::Color32>,
    pub press: f32,
    pub split: f32,
    pub radius: f32,
    pub selected: f32,
}

#[derive(Clone, Copy)]
pub(crate) enum ScrollBase {
    Wallpaper,
    Card(Rect, f32),
    Inset(Rect, f32),
}

enum Layer {
    ScrollEdge {
        view: Rect,
        depth: f32,
        wallpaper: bool,
    },
    ButtonGrid {
        cell: egui::Vec2,
        stride: egui::Vec2,
        moving: [u16; crate::engine::Engine::ALL.len()],
        selected: [u16; crate::engine::Engine::ALL.len()],
    },
    Track,
    Tabs {
        track: Rect,
        motion: f32,
        rest_height: f32,
    },
}

struct BlurTargets {
    mid: wgpu::TextureView,
    result: wgpu::TextureView,
    vertical: wgpu::BindGroup,
}

pub struct VulkanFx {
    pub backend_label: String,
    is_srgb: bool,
    sampler: wgpu::Sampler,

    // Pipelines
    blur_pipeline: wgpu::RenderPipeline,
    blur_bgl: wgpu::BindGroupLayout,
    bg_pipeline: wgpu::RenderPipeline,
    bg_bgl: wgpu::BindGroupLayout,
    glass_pipeline: wgpu::RenderPipeline,
    glass_bgl: wgpu::BindGroupLayout,

    // Wallpaper & separable blur textures
    raw_tex: wgpu::Texture,
    raw_view: wgpu::TextureView,
    blur: Option<BlurTargets>,
    tex_size: [f32; 2],
    blur_w: u32,
    blur_h: u32,
    has_wallpaper: bool,
    wallpaper_dim: f32,
    blur_radius: f32,
    rendered_blur_radius: f32,
    blur_dirty: bool,

    // Cached bind groups (rebuilt only when textures are resized/recreated)
    blur_ubo_h: wgpu::Buffer,
    blur_ubo_v: wgpu::Buffer,
    blur_bg_h: wgpu::BindGroup,
    bg_ubo: wgpu::Buffer,
    last_bg: Option<BgUniform>,
    bg_bind_group: wgpu::BindGroup,
    glass_ubo: wgpu::Buffer,
    glass_bind_group: wgpu::BindGroup,

    // Per-frame slot cursors
    glass_cursor: usize,
    // Mirror the aligned dynamic uniform slots. Stage all changes before a
    // single upload, even on the 27-button protocol picker.
    glass_bytes: Vec<u8>,
    glass_dirty: std::ops::Range<usize>,
}

fn create_rgba_tex(
    device: &wgpu::Device,
    label: &str,
    w: u32,
    h: u32,
    render_target: bool,
) -> (wgpu::Texture, wgpu::TextureView) {
    let mut usage = wgpu::TextureUsages::TEXTURE_BINDING | wgpu::TextureUsages::COPY_DST;
    if render_target {
        usage |= wgpu::TextureUsages::RENDER_ATTACHMENT;
    }
    let tex = device.create_texture(&wgpu::TextureDescriptor {
        label: Some(label),
        size: wgpu::Extent3d {
            width: w.max(1),
            height: h.max(1),
            depth_or_array_layers: 1,
        },
        mip_level_count: 1,
        sample_count: 1,
        dimension: wgpu::TextureDimension::D2,
        format: wgpu::TextureFormat::Rgba8Unorm,
        usage,
        view_formats: &[],
    });
    let view = tex.create_view(&wgpu::TextureViewDescriptor::default());
    (tex, view)
}

fn premul_blend() -> wgpu::BlendState {
    wgpu::BlendState {
        color: wgpu::BlendComponent {
            src_factor: wgpu::BlendFactor::One,
            dst_factor: wgpu::BlendFactor::OneMinusSrcAlpha,
            operation: wgpu::BlendOperation::Add,
        },
        alpha: wgpu::BlendComponent {
            src_factor: wgpu::BlendFactor::One,
            dst_factor: wgpu::BlendFactor::OneMinusSrcAlpha,
            operation: wgpu::BlendOperation::Add,
        },
    }
}

fn make_fullscreen_pipeline(
    device: &wgpu::Device,
    label: &str,
    bgl: &wgpu::BindGroupLayout,
    wgsl: &str,
    format: wgpu::TextureFormat,
    blend: Option<wgpu::BlendState>,
) -> wgpu::RenderPipeline {
    let shader = device.create_shader_module(wgpu::ShaderModuleDescriptor {
        label: Some(label),
        source: wgpu::ShaderSource::Wgsl(wgsl.into()),
    });
    let layout = device.create_pipeline_layout(&wgpu::PipelineLayoutDescriptor {
        label: Some(label),
        bind_group_layouts: &[bgl],
        push_constant_ranges: &[],
    });
    device.create_render_pipeline(&wgpu::RenderPipelineDescriptor {
        label: Some(label),
        layout: Some(&layout),
        vertex: wgpu::VertexState {
            module: &shader,
            entry_point: Some("vs_main"),
            buffers: &[],
            compilation_options: wgpu::PipelineCompilationOptions::default(),
        },
        fragment: Some(wgpu::FragmentState {
            module: &shader,
            entry_point: Some("fs_main"),
            targets: &[Some(wgpu::ColorTargetState {
                format,
                blend,
                write_mask: wgpu::ColorWrites::ALL,
            })],
            compilation_options: wgpu::PipelineCompilationOptions::default(),
        }),
        primitive: wgpu::PrimitiveState::default(),
        depth_stencil: None,
        multisample: wgpu::MultisampleState::default(),
        multiview: None,
        cache: None,
    })
}

impl VulkanFx {
    pub fn init(render_state: &RenderState) -> String {
        let info = render_state.adapter.get_info();
        let backend_label = format!("{:?} · {}", info.backend, info.name);

        let mut renderer = render_state.renderer.write();
        if let Some(existing) = renderer.callback_resources.get::<VulkanFx>() {
            return existing.backend_label.clone();
        }

        let device = &render_state.device;
        let queue = &render_state.queue;
        let target_format = render_state.target_format;
        let is_srgb = target_format.is_srgb();

        let sampler = device.create_sampler(&wgpu::SamplerDescriptor {
            label: Some("rain_linear_sampler"),
            address_mode_u: wgpu::AddressMode::ClampToEdge,
            address_mode_v: wgpu::AddressMode::ClampToEdge,
            mag_filter: wgpu::FilterMode::Linear,
            min_filter: wgpu::FilterMode::Linear,
            ..Default::default()
        });

        let (raw_tex, raw_view) = create_rgba_tex(device, "wp_raw", 4, 4, false);
        let dummy = [0u8; 4 * 4 * 4];
        queue.write_texture(
            raw_tex.as_image_copy(),
            &dummy,
            wgpu::TexelCopyBufferLayout {
                offset: 0,
                bytes_per_row: Some(4 * 4),
                rows_per_image: Some(4),
            },
            wgpu::Extent3d {
                width: 4,
                height: 4,
                depth_or_array_layers: 1,
            },
        );

        // 1. Blur pipeline (Rgba8Unorm offscreen target)
        let blur_bgl = device.create_bind_group_layout(&wgpu::BindGroupLayoutDescriptor {
            label: Some("blur_bgl"),
            entries: &[
                wgpu::BindGroupLayoutEntry {
                    binding: 0,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Texture {
                        sample_type: wgpu::TextureSampleType::Float { filterable: true },
                        view_dimension: wgpu::TextureViewDimension::D2,
                        multisampled: false,
                    },
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 1,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Sampler(wgpu::SamplerBindingType::Filtering),
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 2,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Buffer {
                        ty: wgpu::BufferBindingType::Uniform,
                        has_dynamic_offset: false,
                        min_binding_size: None,
                    },
                    count: None,
                },
            ],
        });
        let blur_pipeline = make_fullscreen_pipeline(
            device,
            "rain_blur",
            &blur_bgl,
            BLUR_WGSL,
            wgpu::TextureFormat::Rgba8Unorm,
            None,
        );

        // 2. Wallpaper BG pipeline
        let bg_bgl = device.create_bind_group_layout(&wgpu::BindGroupLayoutDescriptor {
            label: Some("bg_bgl"),
            entries: &[
                wgpu::BindGroupLayoutEntry {
                    binding: 0,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Texture {
                        sample_type: wgpu::TextureSampleType::Float { filterable: true },
                        view_dimension: wgpu::TextureViewDimension::D2,
                        multisampled: false,
                    },
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 1,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Sampler(wgpu::SamplerBindingType::Filtering),
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 2,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Buffer {
                        ty: wgpu::BufferBindingType::Uniform,
                        has_dynamic_offset: false,
                        min_binding_size: None,
                    },
                    count: None,
                },
            ],
        });
        let bg_pipeline = make_fullscreen_pipeline(
            device,
            "rain_bg",
            &bg_bgl,
            BG_WGSL,
            target_format,
            Some(premul_blend()),
        );

        // 3. Glass Card pipeline (samples BOTH raw_tex & blurred_tex + dynamic UBO)
        let glass_bgl = device.create_bind_group_layout(&wgpu::BindGroupLayoutDescriptor {
            label: Some("glass_bgl"),
            entries: &[
                wgpu::BindGroupLayoutEntry {
                    binding: 0,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Texture {
                        sample_type: wgpu::TextureSampleType::Float { filterable: true },
                        view_dimension: wgpu::TextureViewDimension::D2,
                        multisampled: false,
                    },
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 1,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Texture {
                        sample_type: wgpu::TextureSampleType::Float { filterable: true },
                        view_dimension: wgpu::TextureViewDimension::D2,
                        multisampled: false,
                    },
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 2,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Sampler(wgpu::SamplerBindingType::Filtering),
                    count: None,
                },
                wgpu::BindGroupLayoutEntry {
                    binding: 3,
                    visibility: wgpu::ShaderStages::FRAGMENT,
                    ty: wgpu::BindingType::Buffer {
                        ty: wgpu::BufferBindingType::Uniform,
                        has_dynamic_offset: true,
                        min_binding_size: wgpu::BufferSize::new(
                            std::mem::size_of::<GlassUniform>() as u64,
                        ),
                    },
                    count: None,
                },
            ],
        });
        let glass_pipeline = make_fullscreen_pipeline(
            device,
            "rain_glass",
            &glass_bgl,
            GLASS_CARD_WGSL,
            target_format,
            Some(premul_blend()),
        );

        let blur_ubo_h = device.create_buffer(&wgpu::BufferDescriptor {
            label: Some("blur_ubo_h"),
            size: std::mem::size_of::<BlurUniform>() as u64,
            usage: wgpu::BufferUsages::UNIFORM | wgpu::BufferUsages::COPY_DST,
            mapped_at_creation: false,
        });
        let blur_ubo_v = device.create_buffer(&wgpu::BufferDescriptor {
            label: Some("blur_ubo_v"),
            size: std::mem::size_of::<BlurUniform>() as u64,
            usage: wgpu::BufferUsages::UNIFORM | wgpu::BufferUsages::COPY_DST,
            mapped_at_creation: false,
        });
        let bg_ubo = device.create_buffer(&wgpu::BufferDescriptor {
            label: Some("bg_ubo"),
            size: std::mem::size_of::<BgUniform>() as u64,
            usage: wgpu::BufferUsages::UNIFORM | wgpu::BufferUsages::COPY_DST,
            mapped_at_creation: false,
        });
        let glass_ubo = device.create_buffer(&wgpu::BufferDescriptor {
            label: Some("glass_ubo"),
            size: (SLOT_ALIGN * MAX_GLASS_SLOTS) as u64,
            usage: wgpu::BufferUsages::UNIFORM | wgpu::BufferUsages::COPY_DST,
            mapped_at_creation: false,
        });
        let blur_bg_h = Self::make_tex_ubo_bg(device, &blur_bgl, &raw_view, &sampler, &blur_ubo_h);
        let bg_bind_group = Self::make_tex_ubo_bg(device, &bg_bgl, &raw_view, &sampler, &bg_ubo);
        let glass_bind_group = Self::make_glass_bg(
            device, &glass_bgl, &raw_view, &raw_view, &sampler, &glass_ubo,
        );

        renderer.callback_resources.insert(VulkanFx {
            backend_label: backend_label.clone(),
            is_srgb,
            sampler,
            blur_pipeline,
            blur_bgl,
            bg_pipeline,
            bg_bgl,
            glass_pipeline,
            glass_bgl,
            raw_tex,
            raw_view,
            blur: None,
            tex_size: [1.0, 1.0],
            blur_w: 4,
            blur_h: 4,
            has_wallpaper: false,
            wallpaper_dim: 0.40,
            blur_radius: 22.0,
            rendered_blur_radius: -1.0,
            blur_dirty: false,
            blur_ubo_h,
            blur_ubo_v,
            blur_bg_h,
            bg_ubo,
            last_bg: None,
            bg_bind_group,
            glass_ubo,
            glass_bind_group,
            glass_cursor: 0,
            glass_bytes: Vec::new(),
            glass_dirty: usize::MAX..0,
        });

        backend_label
    }

    fn make_tex_ubo_bg(
        device: &wgpu::Device,
        layout: &wgpu::BindGroupLayout,
        view: &wgpu::TextureView,
        sampler: &wgpu::Sampler,
        ubo: &wgpu::Buffer,
    ) -> wgpu::BindGroup {
        device.create_bind_group(&wgpu::BindGroupDescriptor {
            label: None,
            layout,
            entries: &[
                wgpu::BindGroupEntry {
                    binding: 0,
                    resource: wgpu::BindingResource::TextureView(view),
                },
                wgpu::BindGroupEntry {
                    binding: 1,
                    resource: wgpu::BindingResource::Sampler(sampler),
                },
                wgpu::BindGroupEntry {
                    binding: 2,
                    resource: ubo.as_entire_binding(),
                },
            ],
        })
    }

    fn make_glass_bg(
        device: &wgpu::Device,
        layout: &wgpu::BindGroupLayout,
        blurred_view: &wgpu::TextureView,
        raw_view: &wgpu::TextureView,
        sampler: &wgpu::Sampler,
        ubo: &wgpu::Buffer,
    ) -> wgpu::BindGroup {
        device.create_bind_group(&wgpu::BindGroupDescriptor {
            label: Some("glass_bg"),
            layout,
            entries: &[
                wgpu::BindGroupEntry {
                    binding: 0,
                    resource: wgpu::BindingResource::TextureView(blurred_view),
                },
                wgpu::BindGroupEntry {
                    binding: 1,
                    resource: wgpu::BindingResource::TextureView(raw_view),
                },
                wgpu::BindGroupEntry {
                    binding: 2,
                    resource: wgpu::BindingResource::Sampler(sampler),
                },
                wgpu::BindGroupEntry {
                    binding: 3,
                    resource: wgpu::BindingResource::Buffer(wgpu::BufferBinding {
                        buffer: ubo,
                        offset: 0,
                        size: wgpu::BufferSize::new(std::mem::size_of::<GlassUniform>() as u64),
                    }),
                },
            ],
        })
    }

    pub fn set_wallpaper(render_state: &RenderState, rgba: &[u8], width: u32, height: u32) {
        let mut renderer = render_state.renderer.write();
        let Some(fx) = renderer.callback_resources.get_mut::<VulkanFx>() else {
            return;
        };
        let device = &render_state.device;
        let queue = &render_state.queue;

        let (raw_tex, raw_view) = create_rgba_tex(device, "wp_raw", width, height, false);
        queue.write_texture(
            raw_tex.as_image_copy(),
            rgba,
            wgpu::TexelCopyBufferLayout {
                offset: 0,
                bytes_per_row: Some(width * 4),
                rows_per_image: Some(height),
            },
            wgpu::Extent3d {
                width,
                height,
                depth_or_array_layers: 1,
            },
        );

        let scale = (1280.0 / width.max(height).max(1) as f32).min(1.0);
        let bw = ((width as f32 * scale).round() as u32).max(16);
        let bh = ((height as f32 * scale).round() as u32).max(16);

        fx.blur = None;
        fx.blur_bg_h =
            Self::make_tex_ubo_bg(device, &fx.blur_bgl, &raw_view, &fx.sampler, &fx.blur_ubo_h);
        fx.bg_bind_group =
            Self::make_tex_ubo_bg(device, &fx.bg_bgl, &raw_view, &fx.sampler, &fx.bg_ubo);
        fx.glass_bind_group = Self::make_glass_bg(
            device,
            &fx.glass_bgl,
            &raw_view,
            &raw_view,
            &fx.sampler,
            &fx.glass_ubo,
        );

        fx.raw_tex = raw_tex;
        fx.raw_view = raw_view;
        fx.tex_size = [width as f32, height as f32];
        fx.blur_w = bw;
        fx.blur_h = bh;
        fx.has_wallpaper = true;
        fx.blur_dirty = false;
        fx.rendered_blur_radius = 0.0;
    }

    // The clear path binds the raw image in both slots. Only allocate the
    // two full-size scratch targets while glass actually uses the blur.
    fn set_blur_active(&mut self, device: &wgpu::Device, active: bool) {
        if self.blur.is_some() == active {
            return;
        }
        self.blur = active.then(|| {
            let (_, mid) = create_rgba_tex(device, "wp_mid", self.blur_w, self.blur_h, true);
            let (_, result) = create_rgba_tex(device, "wp_blur", self.blur_w, self.blur_h, true);
            let vertical = Self::make_tex_ubo_bg(
                device,
                &self.blur_bgl,
                &mid,
                &self.sampler,
                &self.blur_ubo_v,
            );
            BlurTargets {
                mid,
                result,
                vertical,
            }
        });
        let source = self
            .blur
            .as_ref()
            .map_or(&self.raw_view, |targets| &targets.result);
        self.glass_bind_group = Self::make_glass_bg(
            device,
            &self.glass_bgl,
            source,
            &self.raw_view,
            &self.sampler,
            &self.glass_ubo,
        );
        self.blur_dirty = active;
        self.rendered_blur_radius = 0.;
    }
    #[cfg(test)]
    pub(crate) fn blur_bytes(rs: &RenderState) -> usize {
        let renderer = rs.renderer.read();
        let fx = renderer.callback_resources.get::<Self>().unwrap();
        if fx.blur.is_none() {
            0
        } else {
            fx.blur_w as usize * fx.blur_h as usize * 8
        }
    }
    fn run_blur_passes(&mut self, queue: &wgpu::Queue, encoder: &mut wgpu::CommandEncoder) {
        let Some(targets) = &self.blur else {
            return;
        };
        // The separable kernel's standard deviation is about 2.58 texels per step.
        let step_scale = self.blur_radius / 2.58;
        let u_h = BlurUniform {
            dir: [1.0, 0.0],
            texel: [
                1.0 / self.blur_w.max(1) as f32,
                1.0 / self.blur_h.max(1) as f32,
            ],
            sat: 1.0,
            bri: 1.0,
            step_scale,
            _pad: 0.0,
        };
        let u_v = BlurUniform {
            dir: [0.0, 1.0],
            texel: [
                1.0 / self.blur_w.max(1) as f32,
                1.0 / self.blur_h.max(1) as f32,
            ],
            sat: 1.0,
            bri: 1.0,
            step_scale,
            _pad: 0.0,
        };
        queue.write_buffer(&self.blur_ubo_h, 0, bytemuck::bytes_of(&u_h));
        queue.write_buffer(&self.blur_ubo_v, 0, bytemuck::bytes_of(&u_v));

        {
            let mut rp = encoder.begin_render_pass(&wgpu::RenderPassDescriptor {
                label: Some("rain_blur_h"),
                color_attachments: &[Some(wgpu::RenderPassColorAttachment {
                    view: &targets.mid,
                    resolve_target: None,
                    ops: wgpu::Operations {
                        load: wgpu::LoadOp::Clear(wgpu::Color::TRANSPARENT),
                        store: wgpu::StoreOp::Store,
                    },
                })],
                depth_stencil_attachment: None,
                timestamp_writes: None,
                occlusion_query_set: None,
            });
            rp.set_pipeline(&self.blur_pipeline);
            rp.set_bind_group(0, &self.blur_bg_h, &[]);
            rp.draw(0..3, 0..1);
        }

        {
            let mut rp = encoder.begin_render_pass(&wgpu::RenderPassDescriptor {
                label: Some("rain_blur_v"),
                color_attachments: &[Some(wgpu::RenderPassColorAttachment {
                    view: &targets.result,
                    resolve_target: None,
                    ops: wgpu::Operations {
                        load: wgpu::LoadOp::Clear(wgpu::Color::TRANSPARENT),
                        store: wgpu::StoreOp::Store,
                    },
                })],
                depth_stencil_attachment: None,
                timestamp_writes: None,
                occlusion_query_set: None,
            });
            rp.set_pipeline(&self.blur_pipeline);
            rp.set_bind_group(0, &targets.vertical, &[]);
            rp.draw(0..3, 0..1);
        }

        self.rendered_blur_radius = self.blur_radius;
        self.blur_dirty = false;
    }
}

// ======================= Paint Callbacks =======================

struct BgCallback {
    dim: f32,
    blur_radius: f32,
}

impl CallbackTrait for BgCallback {
    fn prepare(
        &self,
        device: &wgpu::Device,
        queue: &wgpu::Queue,
        screen: &egui_wgpu::ScreenDescriptor,
        encoder: &mut wgpu::CommandEncoder,
        resources: &mut CallbackResources,
    ) -> Vec<wgpu::CommandBuffer> {
        if let Some(fx) = resources.get_mut::<VulkanFx>() {
            // Reset per-frame dynamic uniform ring cursors at start of frame
            fx.glass_cursor = 0;
            fx.glass_dirty = usize::MAX..0;
            fx.wallpaper_dim = self.dim;
            let cover = (screen.size_in_pixels[0] as f32 / fx.blur_w as f32)
                .max(screen.size_in_pixels[1] as f32 / fx.blur_h as f32)
                .max(0.01);
            fx.blur_radius = (self.blur_radius * screen.pixels_per_point / cover).clamp(0.0, 48.0);

            if fx.has_wallpaper {
                fx.set_blur_active(device, fx.blur_radius > 0.);
                if fx.blur_dirty || (fx.blur_radius - fx.rendered_blur_radius).abs() > 0.01 {
                    fx.run_blur_passes(queue, encoder);
                }
                let u = BgUniform {
                    win: [
                        screen.size_in_pixels[0] as f32,
                        screen.size_in_pixels[1] as f32,
                    ],
                    tex: fx.tex_size,
                    dim: self.dim,
                    is_srgb: if fx.is_srgb { 1.0 } else { 0.0 },
                    _pad: [0.0; 2],
                };
                // The wallpaper texture has its own bind group. A moving
                // foreground lens doesn't change the projection or exposure.
                if fx.last_bg != Some(u) {
                    queue.write_buffer(&fx.bg_ubo, 0, bytemuck::bytes_of(&u));
                    fx.last_bg = Some(u);
                }
            }
        }
        Vec::new()
    }

    // egui-wgpu runs all prepare callbacks before any finish_prepare call.
    fn finish_prepare(
        &self,
        _device: &wgpu::Device,
        queue: &wgpu::Queue,
        _encoder: &mut wgpu::CommandEncoder,
        resources: &mut CallbackResources,
    ) -> Vec<wgpu::CommandBuffer> {
        if let Some(fx) = resources.get::<VulkanFx>() {
            let dirty = fx.glass_dirty.clone();
            if !dirty.is_empty() {
                queue.write_buffer(&fx.glass_ubo, dirty.start as u64, &fx.glass_bytes[dirty]);
            }
        }
        Vec::new()
    }

    fn paint(
        &self,
        _info: PaintCallbackInfo,
        render_pass: &mut wgpu::RenderPass<'static>,
        resources: &CallbackResources,
    ) {
        let Some(fx) = resources.get::<VulkanFx>() else {
            return;
        };
        if !fx.has_wallpaper {
            return;
        }
        render_pass.set_pipeline(&fx.bg_pipeline);
        render_pass.set_bind_group(0, &fx.bg_bind_group, &[]);
        render_pass.draw(0..3, 0..1);
    }
}

pub fn wallpaper_bg_callback(rect: Rect, dim: f32, blur_radius: f32) -> PaintCallback {
    egui_wgpu::Callback::new_paint_callback(rect, BgCallback { dim, blur_radius })
}

struct GlassCallback {
    rect: Rect,
    corner_radius: f32,
    optics: [f32; 4],
    control: Option<ControlLens>,
    button: Option<ButtonGlass>,
    layer: Option<Layer>,
    slot: AtomicUsize,
}

impl CallbackTrait for GlassCallback {
    fn prepare(
        &self,
        _device: &wgpu::Device,
        _queue: &wgpu::Queue,
        screen: &egui_wgpu::ScreenDescriptor,
        _encoder: &mut wgpu::CommandEncoder,
        resources: &mut CallbackResources,
    ) -> Vec<wgpu::CommandBuffer> {
        let Some(fx) = resources.get_mut::<VulkanFx>() else {
            return Vec::new();
        };
        if fx.glass_cursor >= MAX_GLASS_SLOTS {
            self.slot.store(usize::MAX, Ordering::Relaxed);
            return Vec::new();
        }
        let slot = fx.glass_cursor;
        fx.glass_cursor += 1;
        self.slot.store(slot, Ordering::Relaxed);

        let ppp = screen.pixels_per_point;
        let blur_mix = fx.blur_radius.clamp(0.0, 1.0);
        let mut u = GlassUniform {
            card: [
                self.rect.min.x * ppp,
                self.rect.min.y * ppp,
                self.rect.width().max(1.0) * ppp,
                self.rect.height().max(1.0) * ppp,
            ],
            win_tex: [
                screen.size_in_pixels[0] as f32,
                screen.size_in_pixels[1] as f32,
                fx.tex_size[0],
                fx.tex_size[1],
            ],
            optics: self.optics,
            surface: [self.corner_radius * ppp, ppp, blur_mix, fx.wallpaper_dim],
            output: [u8::from(fx.is_srgb) as f32, 0., 0., 0.],
            track: [0.; 4],
            accent: [0.; 4],
            motion: [0.; 4],
            fade: [0.; 4],
        };
        if let Some(c) = self.control {
            let t = c.track;
            u.track = [
                t.left() * ppp,
                t.top() * ppp,
                t.width() * ppp,
                t.height() * ppp,
            ];
            u.output[2] = if c.switch { 2. } else { 1. };
            u.output[3] = c.press.clamp(0., 1.);
            u.accent = [
                c.color.r() as f32 / 255.,
                c.color.g() as f32 / 255.,
                c.color.b() as f32 / 255.,
                c.fill.clamp(0., 1.),
            ];
            u.motion[0] = c.stretch;
        }
        if let Some(b) = self.button {
            u.output[2] = if b.tint.is_some() { 4. } else { 3. };
            u.output[3] = b.press.clamp(0., 1.);
            if let Some(col) = b.tint {
                u.accent = [
                    col.r() as f32 / 255.,
                    col.g() as f32 / 255.,
                    col.b() as f32 / 255.,
                    1.,
                ];
            }
            u.motion[0] = b.split;
            u.motion[1] = b.selected.clamp(0., 1.);
        }
        match &self.layer {
            Some(Layer::ScrollEdge {
                view,
                depth,
                wallpaper,
            }) => {
                // The sign selects the direction, independently of the parent
                // scissor. No texture allocations or whole-window copies.
                let y = if *depth > 0. {
                    view.top()
                } else {
                    view.bottom()
                };
                u.fade = [
                    (y * ppp).round(),
                    1. / (*depth * ppp),
                    view.left() * ppp,
                    view.right() * ppp,
                ];
                if *wallpaper {
                    u.output[2] = -1.;
                }
            }
            Some(Layer::ButtonGrid {
                cell,
                stride,
                moving,
                selected,
            }) => {
                u.track = [stride.x * ppp, stride.y * ppp, cell.x * ppp, cell.y * ppp];
                // Each column occupies one exact integer (16 row flags).
                u.accent[..moving.len()].copy_from_slice(&moving.map(f32::from));
                u.motion[1..=selected.len()].copy_from_slice(&selected.map(f32::from));
            }
            Some(Layer::Track) => u.output[2] = 8.,
            Some(Layer::Tabs {
                track,
                motion,
                rest_height,
            }) => {
                u.output[2] = 6.;
                u.output[3] = motion.clamp(0., 1.);
                u.motion[2] = rest_height * ppp;
                u.track = [
                    (track.min.x * ppp).round(),
                    (track.min.y * ppp).round(),
                    (track.width() * ppp).ceil(),
                    (track.height() * ppp).ceil(),
                ];
            }
            None => {}
        }
        let start = slot * SLOT_ALIGN;
        let data = bytemuck::bytes_of(&u);
        let end = start + data.len();
        if fx.glass_bytes.len() < end {
            fx.glass_bytes.resize(start + SLOT_ALIGN, 0);
        }
        if &fx.glass_bytes[start..end] != data {
            fx.glass_bytes[start..end].copy_from_slice(data);
            fx.glass_dirty.start = fx.glass_dirty.start.min(start);
            fx.glass_dirty.end = fx.glass_dirty.end.max(end);
        }
        Vec::new()
    }

    fn paint(
        &self,
        _info: PaintCallbackInfo,
        render_pass: &mut wgpu::RenderPass<'static>,
        resources: &CallbackResources,
    ) {
        let slot = self.slot.load(Ordering::Relaxed);
        if slot >= MAX_GLASS_SLOTS {
            return;
        }
        let Some(fx) = resources.get::<VulkanFx>() else {
            return;
        };
        render_pass.set_pipeline(&fx.glass_pipeline);
        render_pass.set_bind_group(0, &fx.glass_bind_group, &[(slot * SLOT_ALIGN) as u32]);
        render_pass.draw(0..3, 0..1);
    }
}

/// Repaint only the small strip of material behind the list. Using the exact
/// parent's geometry keeps refraction fixed while the contents move across it.
pub(crate) fn scroll_edge_callback(
    view: Rect,
    depth: f32,
    base: ScrollBase,
    optics: &crate::model::Optics,
    opacity: f32,
) -> PaintCallback {
    let mut strip = view;
    if depth > 0. {
        strip.max.y = view.top() + depth;
    } else {
        strip.min.y = view.bottom() + depth;
    }
    let (rect, radius) = match base {
        ScrollBase::Wallpaper => (view, 0.),
        ScrollBase::Card(r, radius) | ScrollBase::Inset(r, radius) => (r, radius),
    };
    egui_wgpu::Callback::new_paint_callback(
        strip.expand2(egui::vec2(12., 0.)),
        GlassCallback {
            rect,
            corner_radius: radius,
            control: None,
            button: matches!(base, ScrollBase::Inset(..)).then_some(ButtonGlass {
                radius,
                tint: None,
                press: 0.,
                selected: 0.,
                split: 0.,
            }),
            layer: Some(Layer::ScrollEdge {
                view,
                depth,
                wallpaper: matches!(base, ScrollBase::Wallpaper),
            }),
            optics: [
                optics.tint * 0.01,
                optics.bezel * 0.001,
                u8::from(optics.dark) as f32,
                opacity,
            ],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}

pub fn glass_card_callback(
    rect: Rect,
    corner_radius: f32,
    optics: &crate::model::Optics,
    opacity: f32,
) -> PaintCallback {
    egui_wgpu::Callback::new_paint_callback(
        rect,
        GlassCallback {
            rect,
            control: None,
            button: None,
            layer: None,
            corner_radius,

            optics: [
                optics.tint * 0.01,
                optics.bezel * 0.001,
                u8::from(optics.dark) as f32,
                opacity,
            ],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}

pub fn control_lens_callback(
    rect: Rect,
    control: ControlLens,
    dark: bool,
    opacity: f32,
) -> PaintCallback {
    // Leave space for the soft shadow; never use the hit rectangle as a scissor.
    egui_wgpu::Callback::new_paint_callback(
        rect.expand(20.),
        GlassCallback {
            rect,
            corner_radius: rect.height() * 0.5,
            control: Some(control),
            button: None,
            layer: None,
            optics: [0., 0., u8::from(dark) as f32, opacity],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}

pub fn button_callback(
    rect: Rect,
    button: ButtonGlass,
    o: &crate::model::Optics,
    opacity: f32,
) -> PaintCallback {
    egui_wgpu::Callback::new_paint_callback(
        rect.expand(1.),
        GlassCallback {
            rect,
            corner_radius: button.radius,
            control: None,
            button: Some(button),
            layer: None,
            optics: [
                o.tint * 0.01,
                o.bezel * 0.001,
                u8::from(o.dark) as f32,
                opacity,
            ],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}

/// One regular, clipped batch. Each fragment still goes through the same
/// round button material as a standalone control, in screen coordinates.
pub fn button_grid_callback(
    rect: Rect,
    cell: egui::Vec2,
    stride: egui::Vec2,
    moving: [u16; crate::engine::Engine::ALL.len()],
    selected: [u16; crate::engine::Engine::ALL.len()],
    o: &crate::model::Optics,
    opacity: f32,
) -> PaintCallback {
    egui_wgpu::Callback::new_paint_callback(
        rect.expand(1.),
        GlassCallback {
            rect,
            corner_radius: cell.y * 0.5,
            control: None,
            button: Some(ButtonGlass {
                tint: None,
                press: 0.,
                split: 0.,
                radius: cell.y * 0.5,
                selected: 0.,
            }),
            layer: Some(Layer::ButtonGrid {
                cell,
                stride,
                moving,
                selected,
            }),
            optics: [
                o.tint * 0.01,
                o.bezel * 0.001,
                u8::from(o.dark) as f32,
                opacity,
            ],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}

pub fn selection_track_callback(
    rect: Rect,
    radius: f32,
    o: &crate::model::Optics,
    opacity: f32,
) -> PaintCallback {
    egui_wgpu::Callback::new_paint_callback(
        rect,
        GlassCallback {
            rect,
            control: None,
            button: None,
            layer: Some(Layer::Track),
            corner_radius: radius,
            optics: [
                o.tint * 0.01,
                o.bezel * 0.001,
                u8::from(o.dark) as f32,
                opacity,
            ],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}
pub fn tabs_callback(
    rect: Rect,
    track: Rect,
    motion: f32,
    rest_height: f32,
    o: &crate::model::Optics,
    opacity: f32,
) -> PaintCallback {
    egui_wgpu::Callback::new_paint_callback(
        rect.expand(20.),
        GlassCallback {
            rect,
            corner_radius: rect.height() * 0.5,
            control: None,
            button: None,
            layer: Some(Layer::Tabs {
                track,
                motion,
                rest_height,
            }),
            optics: [
                o.tint * 0.01,
                o.bezel * 0.001,
                u8::from(o.dark) as f32,
                opacity,
            ],
            slot: AtomicUsize::new(usize::MAX),
        },
    )
}
const BLUR_WGSL: &str = r#"
struct BlurUbo {
    dir: vec2<f32>,
    texel: vec2<f32>,
    sat: f32,
    bri: f32,
    step_scale: f32,
    _pad: f32,
};

@group(0) @binding(0) var t_src: texture_2d<f32>;
@group(0) @binding(1) var s_lin: sampler;
@group(0) @binding(2) var<uniform> u: BlurUbo;

struct VsOut {
    @builtin(position) pos: vec4<f32>,
    @location(0) uv: vec2<f32>,
};

@vertex
fn vs_main(@builtin(vertex_index) vid: u32) -> VsOut {
    var p = array<vec2<f32>, 3>(
        vec2<f32>(-1.0, -3.0),
        vec2<f32>(-1.0,  1.0),
        vec2<f32>( 3.0,  1.0)
    );
    let xy = p[vid];
    var out: VsOut;
    out.pos = vec4<f32>(xy, 0.0, 1.0);
    // Exact Vulkan top-left texture UV: NDC y=+1 -> uv.y=0 (top), NDC y=-1 -> uv.y=1 (bottom)
    out.uv = vec2<f32>(xy.x * 0.5 + 0.5, 0.5 - xy.y * 0.5);
    return out;
}

@fragment
fn fs_main(in: VsOut) -> @location(0) vec4<f32> {
    // Paired bilinear Gaussian taps keep maximum frost continuous, instead
    // of spreading a fixed sparse kernel across large gaps. Cached per radius.
    let sigma = max(0.3, u.step_scale * 2.58);
    var acc = textureSample(t_src, s_lin, in.uv).rgb;
    var wsum = 1.;
    let pairs = min(48., ceil(sigma * 1.5));
    for (var i = 1; i <= 48; i = i + 1) {
        if(f32(i)>pairs){break;}
        let a = f32(2*i-1);
        let b = a+1.;
        let wa = exp(-0.5*a*a/(sigma*sigma));
        let wb = exp(-0.5*b*b/(sigma*sigma));
        let weight = wa+wb;
        let off = u.dir*u.texel*(a*wa+b*wb)/max(weight,0.000001);
        acc += (textureSample(t_src,s_lin,clamp(in.uv+off,vec2<f32>(0.),vec2<f32>(1.))).rgb
              +textureSample(t_src,s_lin,clamp(in.uv-off,vec2<f32>(0.),vec2<f32>(1.))).rgb)*weight;
        wsum += 2.*weight;
    }
    var col = acc / wsum;
    let luma = dot(col, vec3<f32>(0.2126, 0.7152, 0.0722));
    col = mix(vec3<f32>(luma), col, u.sat) * u.bri;
    return vec4<f32>(clamp(col, vec3<f32>(0.0), vec3<f32>(1.0)), 1.0);
}
"#;

const BG_WGSL: &str = r#"
struct BgUbo {
    win: vec2<f32>,
    tex: vec2<f32>,
    dim: f32,
    is_srgb: f32,
    _pad: vec2<f32>,
};

@group(0) @binding(0) var t_wp: texture_2d<f32>;
@group(0) @binding(1) var s_lin: sampler;
@group(0) @binding(2) var<uniform> u: BgUbo;

@vertex
fn vs_main(@builtin(vertex_index) vid: u32) -> @builtin(position) vec4<f32> {
    var p = array<vec2<f32>, 3>(
        vec2<f32>(-1.0, -3.0),
        vec2<f32>(-1.0,  1.0),
        vec2<f32>( 3.0,  1.0)
    );
    return vec4<f32>(p[vid], 0.0, 1.0);
}

fn cover_uv(uv: vec2<f32>, win: vec2<f32>, tex: vec2<f32>) -> vec2<f32> {
    let wa = win.x / max(win.y, 1.0);
    let ta = tex.x / max(tex.y, 1.0);
    var o = uv - vec2<f32>(0.5);
    if (wa > ta) {
        o.y = o.y * (ta / wa);
    } else {
        o.x = o.x * (wa / ta);
    }
    return clamp(o + vec2<f32>(0.5), vec2<f32>(0.0), vec2<f32>(1.0));
}

fn to_target(c: vec3<f32>, is_srgb: f32) -> vec3<f32> {
    if (is_srgb > 0.5) {
        return pow(max(c, vec3<f32>(0.0)), vec3<f32>(2.2));
    }
    return c;
}

@fragment
fn fs_main(@builtin(position) frag: vec4<f32>) -> @location(0) vec4<f32> {
    let uv = frag.xy / max(u.win, vec2<f32>(1.0));
    var col = textureSample(t_wp, s_lin, cover_uv(uv, u.win, u.tex)).rgb;
    col = col * (1.0 - clamp(u.dim, 0.0, 1.0));
    return vec4<f32>(to_target(col, u.is_srgb), 1.0);
}
"#;

const GLASS_CARD_WGSL: &str = r#"
// Bezel profile and fixed rim adapted from bilalgursen/liquid-glass (MIT).
struct GlassUbo {
    card: vec4<f32>,    // x, y, w, h px
    win_tex: vec4<f32>, // win_w, win_h, tex_w, tex_h
    optics:vec4<f32>,
    surface:vec4<f32>,
    output:vec4<f32>,
    track:vec4<f32>,
    accent:vec4<f32>,
    motion:vec4<f32>,
    fade:vec4<f32>,
};

@group(0) @binding(0) var t_blur: texture_2d<f32>;
@group(0) @binding(1) var t_raw: texture_2d<f32>;
@group(0) @binding(2) var s_lin: sampler;
@group(0) @binding(3) var<uniform> u: GlassUbo;

@vertex
fn vs_main(@builtin(vertex_index) vid: u32) -> @builtin(position) vec4<f32> {
    var p = array<vec2<f32>, 3>(
        vec2<f32>(-1.0, -3.0),
        vec2<f32>(-1.0,  1.0),
        vec2<f32>( 3.0,  1.0)
    );
    return vec4<f32>(p[vid], 0.0, 1.0);
}

fn sd_rounded_box(p: vec2<f32>, b: vec2<f32>, r: f32) -> f32 {
    let q = abs(p) - b + vec2<f32>(r);
    return min(max(q.x, q.y), 0.0) + length(max(q, vec2<f32>(0.0))) - r;
}

fn cover_uv(uv: vec2<f32>, win: vec2<f32>, tex: vec2<f32>) -> vec2<f32> {
    let wa = win.x / max(win.y, 1.0);
    let ta = tex.x / max(tex.y, 1.0);
    var o = uv - vec2<f32>(0.5);
    if (wa > ta) {
        o.y = o.y * (ta / wa);
    } else {
        o.x = o.x * (wa / ta);
    }
    return clamp(o + vec2<f32>(0.5), vec2<f32>(0.0), vec2<f32>(1.0));
}

fn to_target(c: vec3<f32>, is_srgb: f32) -> vec3<f32> {
    if (is_srgb > 0.5) {
        return pow(max(c, vec3<f32>(0.0)), vec3<f32>(2.2));
    }
    return c;
}

// Rain's LeiBox clear, single-body bezel path (engine.ts, glass-layer.tsx).
// All distances below are physical pixels.
fn bevel_height(d: f32, bevel: f32) -> f32 {
    let t = pow(clamp(-d/bevel, 0.0, 1.0), 1.0/1.4);
    return sqrt(t*(2.0-t));
}
fn dim_light(x: f32) -> f32 {return pow(clamp(x,0.0,1.0),1.0/2.2);}
fn glass_picture(base: vec2<f32>, spread: vec2<f32>) -> vec3<f32> {
    let size = u.win_tex.xy;
    let tex = u.win_tex.zw;
    let blur = u.surface.z;
    let m = read_wallpaper(base,size,tex,blur);
    if (u.surface.w>0. || dot(spread,spread)<0.04) {return m;}
    if (blur>0.0) {
        return vec3<f32>(read_wallpaper(base+spread*0.7778,size,tex,blur).r,m.g,
                         read_wallpaper(base-spread*0.7778,size,tex,blur).b);
    }
    let a = read_wallpaper(base+spread,size,tex,0.0);
    let b = read_wallpaper(base+spread*0.6667,size,tex,0.0);
    let c = read_wallpaper(base+spread*0.3333,size,tex,0.0);
    let f = read_wallpaper(base-spread*0.3333,size,tex,0.0);
    let g = read_wallpaper(base-spread*0.6667,size,tex,0.0);
    let k = read_wallpaper(base-spread,size,tex,0.0);
    return vec3<f32>((a.r+b.r*0.6667+c.r*0.3333)*0.5,
       ((b.g+g.g)*0.3333+(c.g+f.g)*0.6667+m.g)/3.0,(f.b*0.3333+g.b*0.6667+k.b)*0.5);
}
// LeiBox controls/glass/{draw,runtime,physics}.ts: evaluate the two rounded
// track fills directly at the displaced position, without a framebuffer readback.
fn track_picture(at:vec2<f32>, soft:f32) -> vec3<f32> {
    let dark=u.optics.z>0.5;
    let surface=select(vec3<f32>(222.,223.,226.),vec3<f32>(23.,24.,28.),dark)/255.;
    let base=select(vec3<f32>(198.,197.,201.),vec3<f32>(52.,53.,59.),dark)/255.;
    let b=u.track.zw*0.5;
    let p=at-u.track.xy;
    let cov=1.-smoothstep(-soft,soft,sd_rounded_box(p-b,b,b.y));
    let w=vec2<f32>(max(b.y,b.x*u.accent.w),b.y);
    let ink=select(1.-smoothstep(-soft,soft,sd_rounded_box(p-w,w,w.y)),0.,u.accent.w<=0.);
    let fill=select(ink,u.accent.w,u.output.z>1.5);
    return mix(surface,mix(base,u.accent.rgb,fill),cov);
}
fn selection_surface(bg:vec3<f32>)->vec3<f32>{
    let dark=u.optics.z>0.5;
    let tint=select(vec3<f32>(1.),vec3<f32>(23.,28.,38.)/255.,dark);
    let amount=select(u.optics.x,u.optics.x+0.16*u.optics.x*(1.-u.optics.x),dark);
    // A clear rail must preserve the scene, including its bright areas.
    return mix(bg,tint,amount);
}
fn control_pixel(frag:vec2<f32>,center:vec2<f32>,half_box:vec2<f32>)->vec4<f32>{
    let is_switch=u.output.z>1.5;
    let clear=u.output.w;
    let unit=select(0.25,22./60.,is_switch)*u.surface.y;
    let k=select(1.,51.*1.55/120.,is_switch);
    let stretch=abs(u.motion.x);
    let size=half_box/unit;
    let p=(frag-center)/unit/vec2<f32>(1.+stretch,1.-stretch*0.45);
    let rad=min(size.x,size.y)-1.;
    let d=sd_rounded_box(p,size,rad);
    let aa=max(fwidth(d),0.01);
    let mask=1.-smoothstep(-aa,aa,d);
    let off=22.*k*mix(0.5,1.,clear);
    let softness=34.*k*mix(0.6,1.,clear);
    let near=sd_rounded_box(p-vec2<f32>(0.,off),size,rad);
    let far=sd_rounded_box(p-vec2<f32>(0.,1.6*off),size,rad);
    let shade=(2.-smoothstep(-6.,softness,near)-smoothstep(-10.,1.5*softness,far))*0.12*mix(0.55,1.,clear)*clear;
    let shadow=1.-dim_light(1.-shade*(0.08+0.92*smoothstep(-0.1,0.9,p.y/size.y))*smoothstep(-4.,14.,d));
    if(mask<=0.) {return vec4<f32>(0.,0.,0.,shadow*u.optics.w);}
    let bevel=mix(select(68.,51.,is_switch)*0.42,62.*k,clear);
    let h=bevel_height(d,bevel);
    let depth=1.-h;
    let frost=mix(vec3<f32>(1.),vec3<f32>(233.,235.,239.)/255.,pow(depth,1.6));
    var col=frost;
    if(clear>0.0001){
        let dd=vec2<f32>(sd_rounded_box(p+vec2<f32>(1.25,0.),size,rad),sd_rounded_box(p+vec2<f32>(0.,1.25),size,rad));
        let dir=normalize(dd-vec2<f32>(d)+vec2<f32>(0.000001));
        let edge=1.-smoothstep(0.,bevel*0.35,-d);
        let bend=mix(6.*k,select(37.,26.,is_switch),clear)*mix(0.06,1.,clear);
        let offset=-dir*(bend*pow(edge,1.6)*unit);
        let origin=center+(p-vec2<f32>(u.motion.x*60.,0.))*unit+offset;
        let spread=offset*(0.12*clear*0.35);
        let soft=0.5*exp2(mix(4.,mix(0.35,2.2,pow(edge,1.3)),clear));
        let under=vec3<f32>(track_picture(origin+spread,soft).r,track_picture(origin,soft).g,track_picture(origin-spread,soft).b);
        let nx=p.x/size.x;
        let top=(1.-smoothstep(-0.05,0.75,p.y/size.y))*(1.-nx*0.12)*0.18*clear+0.02;
        col=mix(frost,under*vec3<f32>(dim_light(1.-top),dim_light(1.-top),dim_light(1.-top*0.72)),clear);
        let up=max(-dir.y,0.); let down=max(dir.y,0.);
        let left=max(-dir.x,0.); let right=max(dir.x,0.);
        let band=(d+bevel*0.45)/(bevel*0.26);
        col*=dim_light(1.-smoothstep(-0.19*bevel,-0.024*bevel,d)*(up+left*0.6+right*0.3+down*0.15)*0.22*clear);
        col*=dim_light(1.-smoothstep(-0.73*bevel,-0.13*bevel,d)*left*0.2*clear);
        col*=dim_light(1.-exp(-band*band)*(right*0.9+up*0.5+left*0.4+down*0.3)*0.15*clear);
    }
    let alpha=mask*u.optics.w;
    return vec4<f32>(to_target(clamp(col,vec3<f32>(0.),vec3<f32>(1.)),u.output.x)*alpha,alpha+shadow*(1.-mask)*u.optics.w);
}
// One field for the body and droplet. The bevel follows the combined silhouette,
// so no internal outline survives a merge or flickers as the neck opens.
fn button_distance(p:vec2<f32>,b:vec2<f32>)->f32 {
    let split=u.motion.x;
    let radius=min(u.surface.x,min(b.x,b.y));
    if(split<=0.001){return sd_rounded_box(p,b,radius);}
    let offset=vec2<f32>(b.y*1.25*split,0.);
    let body=sd_rounded_box(p+offset,b-offset,radius);
    let drop=length(p-vec2<f32>(b.x-radius,0.))-radius;
    let k=max(0.001,0.68*b.y*smoothstep(0.,0.15,split)*(1.-smoothstep(0.8,1.,split)));
    let weight=clamp(0.5+0.5*(drop-body)/k,0.,1.);
    return mix(drop,body,weight)-k*weight*(1.-weight);
}
// LeiBox liquid-glass: glass-layer.tsx, glass-lens.tsx and engine.ts (MIT).
// Keep the lookups on the wallpaper plane. Never sample the page's foreground.
fn scenery(at:vec2<f32>)->vec3<f32>{
    return read_wallpaper(at,u.win_tex.xy,u.win_tex.zw,u.surface.z);
}
// Difference of the surroundings and what the lens rests on. A flat scene has
// no reflected picture. The 3 distances come from MIRROR.near / mid / far.
fn reflected(rim:vec2<f32>,dir:vec2<f32>,look:f32,inside:f32)->vec3<f32>{
    let near=0.4*look;
    let mid=0.7*look;
    let a=scenery(rim+dir*near)-scenery(rim-dir*min(near,inside));
    let b=scenery(rim+dir*mid)-scenery(rim-dir*min(mid,inside));
    let c=scenery(rim+dir*look)-scenery(rim-dir*min(look,inside));
    return 1.8*(a*0.25+b*0.35+c*0.4);
}
fn lens_shadow(p:vec2<f32>,b:vec2<f32>,d:f32,unit:f32,press:f32)->f32{
    let off=22.*unit*mix(0.5,1.,press);
    let soft=34.*unit*mix(0.6,1.,press);
    let near=sd_rounded_box(p-vec2<f32>(0.,off),b,b.y);
    let far=sd_rounded_box(p-vec2<f32>(0.,1.6*off),b,b.y);
    let shade=(2.-smoothstep(-6.*unit,soft,near)-smoothstep(-10.*unit,1.5*soft,far))*0.12*mix(0.55,1.,press);
    let fade=(0.08+0.92*smoothstep(-0.1,0.9,p.y/b.y))*smoothstep(-4.*unit,14.*unit,d);
    return 1.-dim_light(1.-shade*fade*(1.-smoothstep(14.,20.,d/u.surface.y)));
}
// At rest a selected tab is a clear button, not the kit's opaque frost.
// During travel it continuously takes on the optics of the 80-unit moving lens.
fn button_pixel(frag:vec2<f32>,p:vec2<f32>,b:vec2<f32>,press:f32,picked:f32)->vec4<f32>{
    let tab=u.output.z==6.;
    let rail=u.output.z==8.;
    let solid=u.output.z==4.;
    let travel=select(0.,press,tab);
    let rest=select(b.y*2.,u.motion.z,tab);
    let unit=max(0.001,rest/120.);
    let moving_unit=rest/80.*0.9;
    let scale=mix(unit,moving_unit,travel);
    let d=button_distance(p,b);
    let aa=max(0.5,0.65*fwidth(d));
    let mask=1.-smoothstep(-aa,aa,d);
    var shadow=0.;
    if(tab && mask<1.){shadow=lens_shadow(p,b,d,scale,travel);}
    if(mask<=0.){return vec4<f32>(0.,0.,0.,shadow*u.optics.w);}
    let r=min(u.surface.x,min(b.x,b.y));
    let full=mix(50.4*unit,62.*scale,press);
    let bevel=max(0.01,select(min(full,r*1.2),full,r>=b.y-0.01));
    let delta=1.25*unit;
    let dx=vec2<f32>(delta,0.);
    let dy=dx.yx;
    let dd=vec2<f32>(button_distance(p+dx,b),button_distance(p+dy,b));
    let dir=normalize(dd-vec2<f32>(d)+vec2<f32>(0.000001));
    let h=bevel_height(d,bevel);
    let grad=vec2<f32>(bevel_height(dd.x,bevel)-h,bevel_height(dd.y,bevel)-h);
    let normal=normalize(vec3<f32>(-grad*(42./1.25),1.));
    let depth=1.-h;
    let light=select(1.,0.38,rail);
    let clear=1.-u.optics.x;
    var col=u.accent.rgb;
    if(!solid){
        // Corner radius limits shading only. Bend over the full height-derived
        // band and smooth its field separately to avoid diagonal seams.
        let band=max(0.001,full*0.35*clamp(u.optics.y/0.085,0.,2.35));
        var bend_dir=dir;
        var fd=d;
        if(r<band && u.motion.x<=0.001){
            let field=min(band,min(b.x,b.y));
            fd=sd_rounded_box(p,b,field);
            bend_dir=normalize(vec2<f32>(sd_rounded_box(p+dx,b,field),sd_rounded_box(p+dy,b,field))-vec2<f32>(fd)+vec2<f32>(0.000001));
        }
        let edge=1.-smoothstep(0.,band,-fd);
        let pull=mix(44.*unit,37.*scale,press)*select(1.,0.42,rail);
        let bend=-bend_dir*(pull*pow(edge,1.6));
        let zoom=0.12*travel+0.036*picked;
        let at=frag-p*(zoom*h/(1.+zoom*h))+bend;
        col=selection_surface(glass_picture(at,bend*0.042));
    }
    // Directional internal shading. Multiplication in linear space, no
    // uniform brightness clamp and no opaque fill over the centre.
    let up=max(-dir.y,0.); let down=max(dir.y,0.);
    let left=max(-dir.x,0.); let right=max(dir.x,0.);
    let top=((1.-smoothstep(-0.05,0.75,p.y/b.y))*(1.-p.x/b.x*0.12)*0.18+0.02)*light;
    let ring=(d+bevel*0.45)/(bevel*0.26);
    let inner=1.-smoothstep(-0.19*bevel,-0.024*bevel,d)*(up+left*0.6+right*0.3+down*0.15)*0.22*light;
    let deep=1.-smoothstep(-0.73*bevel,-0.13*bevel,d)*left*0.2*light;
    let valley=1.-exp(-ring*ring)*(right*0.9+up*0.5+left*0.4+down*0.3)*0.15*light;
    col*=pow((vec3<f32>(1.)-vec3<f32>(1.,1.,0.72)*top)*(inner*deep*valley),vec3<f32>(1./2.2));
    let slope=clamp(1.-normal.z,0.,1.);
    let fresnel=pow(slope,6.);
    let rim_w=max(1.1,scale);
    let rim=1.-smoothstep(0.,rim_w*1.6,abs(d+rim_w*1.8));
    let ly=p.y/(30.*scale);
    let studio=right*right*exp(-ly*ly)*0.9+down*down*0.2+left*left*0.55;
    // Broad studio reflection follows the curvature of the bevel; no
    // pointer light. The front-facing plane remains clear on a plain scene.
    let sky=clamp(dot(normal.xy,vec2<f32>(-0.44,-0.9)),0.,1.);
    let floor_light=clamp(dot(normal.xy,vec2<f32>(0.6,0.8)),0.,1.);
    let curved=sky*sky*0.14+floor_light*floor_light*0.09;
    let diffuse=curved*sqrt(slope)*select(1.,1.35,tab);
    col+=vec3<f32>(0.84,0.93,1.)*diffuse*light;
    let bounce=mix(vec3<f32>(1.),vec3<f32>(0.6),left*0.85);
    let strength=select(light,0.44,solid);
    col+=bounce*(rim*studio*0.55+fresnel*right*0.02)*strength;
    col+=vec3<f32>(1.,0.92,0.86)*smoothstep(0.72,0.98,depth)*down*0.08*strength;
    let reach=clamp(0.55*rest,24.*u.surface.y,96.*u.surface.y);
    let inside=min(b.x,b.y);
    let into=clamp(-d/(0.58*min(inside,reach)),0.,1.);
    if(!solid && clear>0. && into<1. && u.surface.w==0.){
        let diff=reflected(frag-dir*d,dir,reach*(1.-into),inside);
        let amount=max(max(abs(diff.x),abs(diff.y)),abs(diff.z));
        let hue=diff/max(amount,0.0001);
        let band=(1.-into)*0.7*smoothstep(0.,1.8*rim_w,-d);
        // The original gathers a broad patch; avoid mirroring sharp, unfiltered
        // texture at full strength when the wallpaper is at zero blur.
        let mirror=max(rim,band)*min(amount,1.)*clear*light*mix(0.36,1.,u.surface.z);
        col*=vec3<f32>(1.)-max(-hue,vec3<f32>(0.))*mirror*0.65;
        col+=min(max(hue,vec3<f32>(0.)),vec3<f32>(1.)-col)*mirror;
    }
    // Selected controls carry their blue through the curvature, not a stroke.
    if(picked>0.){
        let dye=vec3<f32>(0.0,0.56,1.);
        col=mix(col,dye,picked*(0.43*slope*slope+0.21*rim));
    }
    let alpha=mask*u.optics.w;
    return vec4<f32>(to_target(clamp(col,vec3<f32>(0.),vec3<f32>(1.)),u.output.x)*alpha,alpha+shadow*(1.-mask)*u.optics.w);
}
fn surface_pixel(frag: vec2<f32>) -> vec4<f32> {
    if(u.output.z<0.){
        let raw=read_wallpaper(frag,u.win_tex.xy,u.win_tex.zw,0.);
        return vec4<f32>(to_target(raw,u.output.x)*u.optics.w,u.optics.w);
    }
    let half_sz=u.card.zw*0.5;
    if(u.output.z>2.5){
        if(u.output.z==3. && u.track.x>0.){
            let half_cell=u.track.zw*0.5;
            let first=u.card.xy+half_cell;
            let cell=round((frag-first)/u.track.xy);
            let center=first+cell*u.track.xy;
            let moving=(u32(u.accent[u32(cell.x)]) & (1u << u32(cell.y))) != 0u;
            let selected=(u32(u.motion[1u+u32(cell.x)]) & (1u << u32(cell.y))) != 0u;
            let color=button_pixel(frag,frag-center,half_cell,0.,select(0.,1.,selected));
            return select(color,vec4<f32>(0.),moving);
        }
        return button_pixel(frag,frag-u.card.xy-half_sz,half_sz,u.output.w,u.motion.y);
    }
    if (u.output.z>0.5) {return control_pixel(frag,u.card.xy+half_sz,half_sz);}
    let small=min(half_sz.x,half_sz.y);
    let p=frag-u.card.xy-half_sz;
    let radius=min(u.surface.x,small);
    let dpi=u.surface.y;
    let d=sd_rounded_box(p,half_sz,radius);
    let aa=max(0.5*fwidth(d),0.5);
    let coverage=1.0-smoothstep(-aa,aa,d);
    if(coverage<=0.0){ discard; }
    let unit=small/60.0;
    let e=1.25*unit;
    let dx=vec2<f32>(e,0.0);
    let dy=dx.yx;
    let dd=vec2<f32>(sd_rounded_box(p+dx,half_sz,radius),sd_rounded_box(p+dy,half_sz,radius));
    let dir=normalize(dd-vec2<f32>(d)+vec2<f32>(0.000001));
    let width=small*u.optics.y;
    let field=max(radius,width);
    let fd=sd_rounded_box(p,half_sz,field);
    let way=normalize(vec2<f32>(sd_rounded_box(p+dx,half_sz,field),sd_rounded_box(p+dy,half_sz,field))-vec2<f32>(fd)+vec2<f32>(0.000001));
    let x=clamp(-d/max(width,0.0001),0.0,1.0);
    let pull=way*(0.5*1.15*width*(1.0-sqrt((2.0-x)*x)));
    var glass=glass_picture(frag-pull,pull*(0.2*0.18));
    let luma=dot(glass,vec3<f32>(0.2126,0.7152,0.0722));
    glass=max(mix(vec3<f32>(luma),glass,1.38),vec3<f32>(0.0));
    let top=(1.0-smoothstep(-0.05,0.75,p.y/half_sz.y))*(1.0-p.x/half_sz.x*0.12)*0.01056*0.6+0.000704;
    glass*=vec3<f32>(dim_light(1.0-top),dim_light(1.0-top),dim_light(1.0-top*0.72));
    let dark=u.optics.z>0.5;
    let tint=select(vec3<f32>(1.0),vec3<f32>(23.,28.,38.)/255.,dark);
    let dark_tint=u.optics.x+0.16*u.optics.x*(1.0-u.optics.x);
    glass=mix(glass,tint,select(u.optics.x,dark_tint,dark));
    // Foreground contrast is handled independently, without painting a veil.
    let bevel=max(2.0*unit,min(24.0*dpi,radius*1.2));
    let up=max(-dir.y,0.0);
    let down=max(dir.y,0.0);
    let left=max(-dir.x,0.0);
    let right=max(dir.x,0.0);
    let hx=(d+bevel*0.45)/(bevel*0.26);
    glass*=dim_light(1.0-smoothstep(-0.19*bevel,-0.024*bevel,d)*(up+left*0.6+right*0.3+down*0.15)*0.004*2.2);
    glass*=dim_light(1.0-smoothstep(-0.73*bevel,-0.13*bevel,d)*left*0.008);
    glass*=dim_light(1.0-exp(-hx*hx)*(right*0.9+up*0.5+left*0.4+down*0.3)*0.006);
    let border=1.25*dpi;
    glass=mix(glass,vec3<f32>(1.),smoothstep(-border-aa,-border+aa,d)*select(0.26,0.20,dark));
    glass*=1.0-smoothstep(-0.5*dpi-aa,-0.5*dpi+aa,d)*select(0.05,0.28,dark);
    let alpha=coverage*u.optics.w;
    return vec4<f32>(to_target(clamp(glass,vec3<f32>(0.),vec3<f32>(1.)),u.output.x)*alpha,alpha);
}
@fragment
fn fs_main(@builtin(position) coord: vec4<f32>) -> @location(0) vec4<f32> {
    let pixel=surface_pixel(coord.xy);
    if(u.fade.y==0.){return pixel;}
    let distance=(coord.y-u.fade.x)*u.fade.y;
    let outside=max(u.fade.z-coord.x,coord.x-u.fade.w);
    let side=1.-smoothstep(0.,12.*u.surface.y,outside);
    return pixel*((1.-smoothstep(0.,1.,distance))*side);
}
fn read_wallpaper(point: vec2<f32>, win: vec2<f32>, tex: vec2<f32>, blur: f32) -> vec3<f32> {
    let uv=cover_uv(point/max(win,vec2<f32>(1.0)),win,tex);
    var col:vec3<f32>;
    if (blur>=1.0){col=textureSampleLevel(t_blur,s_lin,uv,0.0).rgb;}
    else {
        col=textureSampleLevel(t_raw,s_lin,uv,0.0).rgb;
        if(blur>0.0){col=mix(col,textureSampleLevel(t_blur,s_lin,uv,0.0).rgb,blur);}
    }
    return col*(1.0-u.surface.w);
}
"#;
