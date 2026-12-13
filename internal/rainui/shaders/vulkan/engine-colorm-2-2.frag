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
    layout(offset = 288) mat4 U7;
    layout(offset = 352) vec4 U8;
};








layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec2 F0(in vec2 l0);
vec2 F13(void);
vec2 F14(void);
vec4 F17(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec2 F0(in vec2 l0) {
	vec2 l1 = vec2(0);
	vec2 l2 = vec2(0);
	l1 = F13();
	l2 = F14();
	return (mod((l0) - (l1), l2)) + (l1);
}

vec2 F13(void) {
	return (U4)[0];
}

vec2 F14(void) {
	return (U5)[0];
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
	vec4 l7 = vec4(0);
	vec4 l8 = vec4(0);
	vec4 l9 = vec4(0);
	vec4 l10 = vec4(0);
	vec2 l11 = vec2(0);
	vec4 l12 = vec4(0);
	l4 = vec2(abs(dFdx((l1).x)), abs(dFdy((l1).y)));
	l4 = min(l4, vec2(1.0));
	l5 = (l1) - ((l4) / (2.0));
	l6 = (l1) + ((l4) / (2.0));
	l5 = F0(l5);
	l6 = F0(l6);
	l7 = F17(l5);
	l8 = F17(vec2((l6).x, (l5).y));
	l9 = F17(vec2((l5).x, (l6).y));
	l10 = F17(l6);
	l11 = clamp((fract(l6)) / (l4), 0.0, 1.0);
	l12 = mix(mix(l7, l8, (l11).x), mix(l9, l10, (l11).x), (l11).y);
	(l12).rgb = ((l12).rgb) / (((l12).a) + ((1.0) - (sign((l12).a))));
	l12 = ((U7) * (l12)) + (U8);
	(l12).rgb = ((l12).rgb) * ((l12).a);
	l12 = (l12) * (l2);
	(l12).rgb = min((l12).rgb, (l12).a);
	return l12;
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
