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
    layout(offset = 304) float U9;
    layout(offset = 308) float U10;
    layout(offset = 312) vec2 U11;
    layout(offset = 320) vec2 U12;
    layout(offset = 328) float U13;
    layout(offset = 336) vec2 U14;
    layout(offset = 352) vec4 U15;
};















layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec2 F9(void);
vec2 F12(void);
vec4 F16(in vec2 l0);
vec4 F21(in vec2 l0);
vec4 F32(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec2 F9(void) {
	return U2;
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
	vec2 l5 = vec2(0);
	vec2 l6 = vec2(0);
	float l7 = float(0);
	vec4 l8 = vec4(0);
	float l9 = float(0);
	vec2 l10 = vec2(0);
	l4 = ((l0).xy) - (F9());
	l5 = ((l4) - (U7)) - (5.0000000000e-01);
	if ((U13) != (0.0)) {
		vec2 l6 = vec2(0);
		l6 = clamp((l3).xy, ((U15).xy) / (U14), ((U15).zw) / (U14));
		l6 = (floor((l6) * (2097152.0))) / (2097152.0);
		l5 = ((l6) * (U14)) - (5.0000000000e-01);
	}
	l6 = floor(((fract(l5)) * (256.0)) + (5.0000000000e-01));
	l7 = floor(((((l6).x) * ((l6).y)) / (256.0)) + (5.0000000000e-01));
	l8 = (vec4((((256.0) - ((l6).x)) - ((l6).y)) + (l7), ((l6).x) - (l7), ((l6).y) - (l7), l7)) / (256.0);
	l5 = ((floor(l5)) + (5.0000000000e-01)) + (F12());
	l9 = (floor(((((((floor((((F21(l5)).a) * (255.0)) + (5.0000000000e-01))) * ((l8).x)) + ((floor((((F21((l5) + (vec2(1.0, 0.0)))).a) * (255.0)) + (5.0000000000e-01))) * ((l8).y))) + ((floor((((F21((l5) + (vec2(0.0, 1.0)))).a) * (255.0)) + (5.0000000000e-01))) * ((l8).z))) + ((floor((((F21((l5) + (vec2(1.0, 1.0)))).a) * (255.0)) + (5.0000000000e-01))) * ((l8).w))) * (257.0)) + (5.0000000000e-01))) / (65535.0);
	l9 = (floor(((l9) * (255.0)) + (5.0000000000e-01))) / (255.0);
	l10 = vec2(1.0);
	if ((U9) != (0.0)) {
		vec2 l11 = vec2(0);
		float l12 = float(0);
		l11 = ((abs(((l4) - (U11)) - ((U12) * (5.0000000000e-01)))) - ((U12) * (5.0000000000e-01))) + (U10);
		l12 = clamp((5.0000000000e-01) - (((length(max(l11, 0.0))) + (min(max((l11).x, (l11).y), 0.0))) - (U10)), 0.0, 1.0);
		l12 = (max(ceil((((floor((l12) * (4096.0))) / (4096.0)) * (255.0)) - (5.0000000000e-01)), 0.0)) / (255.0);
		return (floor((((((vec4(l12)) * (l9)) * ((l10).x)) * ((l10).y)) * (255.0)) + (5.0000000000e-01))) / (255.0);
	}
	return (floor((((((F16((l4) + (F12()))) * (l9)) * ((l10).x)) * ((l10).y)) * (255.0)) + (5.0000000000e-01))) / (255.0);
}

void main(void) {
	fragColor = F32(gl_FragCoord, V0, V1, V2);
}
