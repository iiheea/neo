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
    layout(offset = 320) vec2 U11;
    layout(offset = 328) vec2 U12;
    layout(offset = 336) vec4 U13;
    layout(offset = 352) float U14;
    layout(offset = 356) float U15;
    layout(offset = 360) float U16;
    layout(offset = 368) vec2 U17;
    layout(offset = 376) vec2 U18;
    layout(offset = 384) float U19;
    layout(offset = 400) vec3 U20;
    layout(offset = 416) vec3 U21;
};





















layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F0(in vec4 l0);
float F1(in vec2 l0, in vec2 l1, in float l2);
vec2 F2(in vec2 l0, in vec2 l1, in vec2 l2, in vec3 l3);
vec4 F3(in vec2 l0);
vec4 F4(in vec2 l0);
vec2 F14(void);
vec2 F17(void);
vec2 F18(void);
vec4 F21(in vec2 l0);
vec2 F23(void);
vec4 F26(in vec2 l0);
vec4 F37(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec4 l0) {
	return (max(ceil((((floor((clamp(l0, 0.0, 1.0)) * (4096.0))) / (4096.0)) * (255.0)) - (5.0000000000e-01)), 0.0)) / (255.0);
}

float F1(in vec2 l0, in vec2 l1, in float l2) {
	vec2 l3 = vec2(0);
	l3 = ((abs((l0) - ((l1) * (5.0000000000e-01)))) - ((l1) * (5.0000000000e-01))) + (l2);
	return ((length(max(l3, 0.0))) + (min(max((l3).x, (l3).y), 0.0))) - (l2);
}

vec2 F2(in vec2 l0, in vec2 l1, in vec2 l2, in vec3 l3) {
	return vec2(((((l0).x) - ((l1).x)) - (((l3).x) * (U15))) / ((l2).x), ((((((l0).y) - ((l1).y)) - (((l3).y) * (U15))) - (((l2).y) * (5.0000000000e-01))) / (((l2).y) * ((l3).z))) + (5.0000000000e-01));
}

vec4 F3(in vec2 l0) {
	vec2 l1 = vec2(0);
	vec2 l2 = vec2(0);
	l1 = ((l0) * (F18())) - (5.0000000000e-01);
	if (((U17).x) != (0.0)) {
		l1 = (((l0) * (U11)) * ((U17) / (U15))) - (5.0000000000e-01);
	}
	l2 = fract(l1);
	l1 = ((floor(l1)) + (5.0000000000e-01)) + (F17());
	return mix(mix(F21(l1), F21((l1) + (vec2(1.0, 0.0))), (l2).x), mix(F21((l1) + (vec2(0.0, 1.0))), F21((l1) + (vec2(1.0, 1.0))), (l2).x), (l2).y);
}

vec4 F4(in vec2 l0) {
	vec2 l1 = vec2(0);
	vec2 l2 = vec2(0);
	l1 = ((l0) * (F23())) - (5.0000000000e-01);
	if (((U18).x) != (0.0)) {
		l1 = (((l0) * (U11)) * ((U18) / (U15))) - (5.0000000000e-01);
	}
	l2 = fract(l1);
	l1 = ((floor(l1)) + (5.0000000000e-01)) + (F17());
	return mix(mix(F26(l1), F26((l1) + (vec2(1.0, 0.0))), (l2).x), mix(F26((l1) + (vec2(0.0, 1.0))), F26((l1) + (vec2(1.0, 1.0))), (l2).x), (l2).y);
}

vec2 F14(void) {
	return U2;
}

vec2 F17(void) {
	return (U4)[0];
}

vec2 F18(void) {
	return (U5)[0];
}

vec4 F21(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec2 F23(void) {
	return (U5)[1];
}

vec4 F26(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[1]), l0));
	return ((texelFetch(T1, ivec2(floor(((l0) - ((U4)[0])) + ((U4)[1]))), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F37(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	float l5 = float(0);
	float l6 = float(0);
	float l7 = float(0);
	float l8 = float(0);
	float l9 = float(0);
	vec3 l10 = vec3(0);
	vec3 l11 = vec3(0);
	vec2 l12 = vec2(0);
	vec2 l13 = vec2(0);
	vec2 l14 = vec2(0);
	vec4 l15 = vec4(0);
	vec4 l16 = vec4(0);
	vec4 l17 = vec4(0);
	l4 = (((l0).xy) - (F14())) - (U9);
	l5 = clamp(((((l4).x) - ((U7).x)) / ((U7).y)) + (1.0000000000e-05), 0.0, 1.0);
	l6 = 5.0196078431e-01;
	l7 = (l5) * ((l6) / (3.6000000000e-01));
	if ((l5) >= (3.6000000000e-01)) {
		l7 = ((l5) * (((1.0) - (l6)) / (3.6000000000e-01))) + ((l6) - ((3.6000000000e-01) * (((1.0) - (l6)) / (3.6000000000e-01))));
	}
	if ((l5) >= (7.2000000000e-01)) {
		l7 = 1.0;
	}
	l8 = F1((l4) - (vec2((U7).x, (U8).x)), vec2((U7).y, (U8).y), U16);
	l9 = clamp((5.0000000000e-01) - (l8), 0.0, 1.0);
	l7 = (F0(vec4((l7) * (l9)))).a;
	l7 = (l7) * ((F0(vec4(l9))).a);
	l7 = (floor(((l7) * (255.0)) + (5.0000000000e-01))) / (255.0);
	if ((U14) != (0.0)) {
		vec2 l10 = vec2(0);
		l10 = clamp((min((l4) - ((U13).xy), ((U13).zw) - (l4))) + (5.0000000000e-01), 0.0, 1.0);
		l7 = (l7) * (((l10).x) * ((l10).y));
	}
	if ((U19) != (0.0)) {
		return vec4(l7);
	}
	l10 = U20;
	l11 = U21;
	l12 = U11;
	l13 = U10;
	l14 = F2(l4, l13, l12, l10);
	l15 = F3(l14);
	l14 = F2(l4, l13, l12, l11);
	l16 = F4(l14);
	l15 = F0((l15) * ((U12).x));
	l16 = F0((l16) * ((U12).y));
	l17 = (floor((((l16) + ((l15) * ((1.0) - ((l16).a)))) * (255.0)) + (5.0000000000e-01))) / (255.0);
	return (l17) * (l7);
}

void main(void) {
	fragColor = F37(gl_FragCoord, V0, V1, V2);
}
