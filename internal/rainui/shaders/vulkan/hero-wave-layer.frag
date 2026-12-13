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
    layout(offset = 296) vec2 U8;
    layout(offset = 304) vec2 U9;
    layout(offset = 312) vec2 U10;
    layout(offset = 320) vec4 U11;
    layout(offset = 336) float U12;
    layout(offset = 340) float U13;
    layout(offset = 344) float U14;
    layout(offset = 348) float U15;
    layout(offset = 352) float U16;
};
















layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F0(in vec4 l0);
vec2 F10(void);
vec2 F13(void);
vec4 F17(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec4 l0) {
	return (max(ceil((((floor((clamp(l0, 0.0, 1.0)) * (4096.0))) / (4096.0)) * (255.0)) - (5.0000000000e-01)), 0.0)) / (255.0);
}

vec2 F10(void) {
	return U2;
}

vec2 F13(void) {
	return (U4)[0];
}

vec4 F17(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	vec2 l6 = vec2(0);
	float l7 = float(0);
	vec4 l8 = vec4(0);
	vec4 l9 = vec4(0);
	float l10 = float(0);
	l4 = clamp((l3).xy, ((U11).xy) / (U8), ((U11).zw) / (U8));
	l4 = (floor((l4) * (2097152.0))) / (2097152.0);
	l5 = (((l4) * (U8)) + (U7)) - (5.0000000000e-01);
	l6 = floor(((fract(l5)) * (256.0)) + (5.0000000000e-01));
	l7 = floor(((((l6).x) * ((l6).y)) / (256.0)) + (5.0000000000e-01));
	l8 = (vec4((((256.0) - ((l6).x)) - ((l6).y)) + (l7), ((l6).x) - (l7), ((l6).y) - (l7), l7)) / (256.0);
	l5 = ((floor(l5)) + (5.0000000000e-01)) + (F13());
	l9 = (floor(((((((floor(((F17(l5)) * (255.0)) + (5.0000000000e-01))) * ((l8).x)) + ((floor(((F17((l5) + (vec2(1.0, 0.0)))) * (255.0)) + (5.0000000000e-01))) * ((l8).y))) + ((floor(((F17((l5) + (vec2(0.0, 1.0)))) * (255.0)) + (5.0000000000e-01))) * ((l8).z))) + ((floor(((F17((l5) + (vec2(1.0, 1.0)))) * (255.0)) + (5.0000000000e-01))) * ((l8).w))) * (257.0)) + (5.0000000000e-01))) / (65535.0);
	l10 = 1.0;
	if ((U14) != (0.0)) {
		vec2 l11 = vec2(0);
		vec2 l12 = vec2(0);
		l11 = (((l0).xy) - (F10())) - (U9);
		l12 = ((abs((l11) - ((U10) * (5.0000000000e-01)))) - ((U10) * (5.0000000000e-01))) + (U13);
		l10 = clamp((5.0000000000e-01) - (((length(max(l12, 0.0))) + (min(max((l12).x, (l12).y), 0.0))) - (U13)), 0.0, 1.0);
	}
	l10 = (l10) * (mix(1.0, clamp(((U16) + (5.0000000000e-01)) - (((l0).x) - ((F10()).x)), 0.0, 1.0), U15));
	return F0(((l9) * (U12)) * (l10));
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
