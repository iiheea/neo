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
    layout(offset = 304) vec4 U9;
    layout(offset = 320) float U10;
    layout(offset = 324) float U11;
};











layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

float F0(in float l0);
vec2 F10(void);
vec4 F17(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

float F0(in float l0) {
	return (max(ceil((((floor((clamp(l0, 0.0, 1.0)) * (4096.0))) / (4096.0)) * (255.0)) - (5.0000000000e-01)), 0.0)) / (255.0);
}

vec2 F10(void) {
	return U2;
}

vec4 F17(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	float l5 = float(0);
	float l6 = float(0);
	vec2 l7 = vec2(0);
	float l8 = float(0);
	l4 = (((l0).xy) - (F10())) - (U7);
	l5 = clamp(((l3).x) + (1.0000000000e-05), 0.0, 1.0);
	l6 = ((l5) * ((U9).x)) + ((U9).y);
	if ((l5) >= (3.6000000000e-01)) {
		l6 = ((l5) * ((U9).z)) + ((U9).w);
	}
	if ((l5) >= (7.2000000000e-01)) {
		l6 = 1.0;
	}
	l7 = ((abs((l4) - ((U8) * (5.0000000000e-01)))) - ((U8) * (5.0000000000e-01))) + (U10);
	l8 = clamp((5.0000000000e-01) - (((length(max(l7, 0.0))) + (min(max((l7).x, (l7).y), 0.0))) - (U10)), 0.0, 1.0);
	l6 = F0((l6) * (l8));
	if ((U11) != (0.0)) {
		return vec4(l6);
	}
	return (floor((((F17(l1)) * (l6)) * (255.0)) + (5.0000000000e-01))) / (255.0);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
