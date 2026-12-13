#version 450

#if defined(GL_ES)
precision highp float;
precision highp int;
#else
#define lowp
#define mediump
#define highp
#endif

layout(location = 0) out vec4 fragColor;

int modInt(int x, int y) {
	return x - y*(x/y);
}

ivec2 modInt(ivec2 x, int y) {
	return x - y*(x/y);
}

ivec3 modInt(ivec3 x, int y) {
	return x - y*(x/y);
}

ivec4 modInt(ivec4 x, int y) {
	return x - y*(x/y);
}

ivec2 modInt(ivec2 x, ivec2 y) {
	return x - y*(x/y);
}

ivec3 modInt(ivec3 x, ivec3 y) {
	return x - y*(x/y);
}

ivec4 modInt(ivec4 x, ivec4 y) {
	return x - y*(x/y);
}

layout(set = 0, binding = 0, std140) uniform RainUniforms {
    layout(offset = 0) vec2 U0;
    layout(offset = 16) vec2 U1[4];
    layout(offset = 80) vec2 U2;
    layout(offset = 88) vec2 U3;
    layout(offset = 96) vec2 U4[4];
    layout(offset = 160) vec2 U5[4];
    layout(offset = 224) mat4 U6;
    layout(offset = 288) vec2 U7;
    layout(offset = 304) vec4 U8;
};








layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F1(in vec2 l0);
vec2 F12(void);
vec4 F16(in vec2 l0);
vec4 F21(in vec2 l0);
vec4 F32(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F1(in vec2 l0) {
	return F21(l0);
}

vec2 F12(void) {
	return (U4)[0];
}

vec4 F16(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F21(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[1]), l0));
	return ((texelFetch(T1, ivec2(floor(((l0) - ((U4)[0])) + ((U4)[1]))), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F32(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	float l5 = float(0);
	float l6 = float(0);
	float l7 = float(0);
	float l8 = float(0);
	float l9 = float(0);
	l4 = (l1) - (F12());
	l5 = ((l4).x) / ((U7).x);
	l6 = (clamp((l5) / (1.4000000000e-01), 0.0, 1.0)) * (clamp(((1.0) - (l5)) / (1.4000000000e-01), 0.0, 1.0));
	l7 = (((F16(l1)).a) * (mix(2.6000000000e-01, 0.0, ((l4).y) / ((U7).y)))) * (l6);
	l8 = ((F1(l1)).a) * (clamp((l5) / (1.2000000000e-01), 0.0, 1.0));
	l9 = (clamp((l7) + (l8), 0.0, 1.0)) * ((U8).a);
	return vec4(((U8).rgb) * (l9), l9);
}

void main(void) {
	fragColor = F32(gl_FragCoord, V0, V1, V2);
}
