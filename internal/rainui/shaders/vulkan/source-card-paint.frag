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
    layout(offset = 328) float U12;
    layout(offset = 336) vec4 U13;
};













layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F0(in vec4 l0);
float F1(in vec2 l0);
vec4 F2(in vec2 l0);
vec2 F12(void);
vec4 F35(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec4 l0) {
	return (max(ceil((((floor((clamp(l0, 0.0, 1.0)) * (4096.0))) / (4096.0)) * (255.0)) - (5.0000000000e-01)), 0.0)) / (255.0);
}

float F1(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = ((abs((l0) - ((U9) * (5.0000000000e-01)))) - ((U9) * (5.0000000000e-01))) + (U12);
	return clamp((5.0000000000e-01) - (((length(max(l1, 0.0))) + (min(max((l1).x, (l1).y), 0.0))) - (U12)), 0.0, 1.0);
}

vec4 F2(in vec2 l0) {
	vec4 l1 = vec4(0);
	if ((((((l0).x) < (0.0)) || (((l0).y) < (0.0))) || (((l0).x) >= ((U10).x))) || (((l0).y) >= ((U10).y))) {
		return vec4(0.0);
	}
	l1 = (floor(((vec4(((U13).rgb) * ((U13).a), (U13).a)) * (255.0)) + (5.0000000000e-01))) / (255.0);
	return F0((l1) * (F1(l0)));
}

vec2 F12(void) {
	return U2;
}

vec4 F35(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	float l6 = float(0);
	vec2 l7 = vec2(0);
	vec2 l8 = vec2(0);
	vec2 l9 = vec2(0);
	float l10 = float(0);
	vec4 l11 = vec4(0);
	vec4 l12 = vec4(0);
	vec2 l13 = vec2(0);
	vec4 l14 = vec4(0);
	l4 = (((l0).xy) - (F12())) - (U7);
	l5 = (l4) - (U8);
	l6 = F1(l5);
	l7 = (l5) * ((1.0) / (U11));
	l7 = clamp(l7, (vec2(5.0000000000e-01)) / (U11), ((U10) - (5.0000000000e-01)) / (U11));
	l7 = (floor((l7) * (2097152.0))) / (2097152.0);
	l8 = ((l7) * (U11)) - (5.0000000000e-01);
	l9 = floor(((fract(l8)) * (256.0)) + (5.0000000000e-01));
	l10 = floor(((((l9).x) * ((l9).y)) / (256.0)) + (5.0000000000e-01));
	l11 = (vec4((((256.0) - ((l9).x)) - ((l9).y)) + (l10), ((l9).x) - (l10), ((l9).y) - (l10), l10)) / (256.0);
	l8 = (floor(l8)) + (5.0000000000e-01);
	l12 = (floor(((((((floor(((F2(l8)) * (255.0)) + (5.0000000000e-01))) * ((l11).x)) + ((floor(((F2((l8) + (vec2(1.0, 0.0)))) * (255.0)) + (5.0000000000e-01))) * ((l11).y))) + ((floor(((F2((l8) + (vec2(0.0, 1.0)))) * (255.0)) + (5.0000000000e-01))) * ((l11).z))) + ((floor(((F2((l8) + (vec2(1.0, 1.0)))) * (255.0)) + (5.0000000000e-01))) * ((l11).w))) * (257.0)) + (5.0000000000e-01))) / (65535.0);
	l13 = clamp((min(l5, (U10) - (l5))) + (5.0000000000e-01), 0.0, 1.0);
	l14 = F0((((l12) * (l6)) * ((l13).x)) * ((l13).y));
	return F0((l14) * (l6));
}

void main(void) {
	fragColor = F35(gl_FragCoord, V0, V1, V2);
}
