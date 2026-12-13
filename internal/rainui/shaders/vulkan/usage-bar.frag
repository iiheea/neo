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
    layout(offset = 296) float U8;
    layout(offset = 300) float U9;
    layout(offset = 304) float U10;
    layout(offset = 308) float U11;
};











layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec3 F0(in float l0);
vec2 F13(void);
vec2 F14(void);
vec4 F17(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec3 F0(in float l0) {
	float l1 = float(0);
	float l2 = float(0);
	vec2 l3 = vec2(0);
	l1 = (clamp(l0, 0.0, 1.0)) * (((F14()).x) - (1.0));
	l2 = floor(l1);
	l3 = (F13()) + (vec2(5.0000000000e-01, 5.0000000000e-01));
	return mix((F17((l3) + (vec2(l2, 0.0)))).rgb, (F17((l3) + (vec2(min((l2) + (1.0), ((F14()).x) - (1.0)), 0.0)))).rgb, fract(l1));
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
	float l5 = float(0);
	float l6 = float(0);
	float l7 = float(0);
	float l8 = float(0);
	vec3 l9 = vec3(0);
	l4 = (l1) - (F13());
	if ((U9) == (1.0)) {
		float l5 = float(0);
		vec2 l6 = vec2(0);
		float l7 = float(0);
		float l8 = float(0);
		vec3 l9 = vec3(0);
		float l10 = float(0);
		l5 = ((U7).y) * (5.0000000000e-01);
		l6 = ((abs((l4) - ((U7) * (5.0000000000e-01)))) - ((U7) * (5.0000000000e-01))) + (l5);
		l7 = ((length(max(l6, 0.0))) + (min(max((l6).x, (l6).y), 0.0))) - (l5);
		l8 = clamp((5.0000000000e-01) - (l7), 0.0, 1.0);
		l9 = (mix(vec3(91.0, 184.0, 255.0), vec3(152.0, 215.0, 255.0), clamp(((l4).x) / ((U7).x), 0.0, 1.0))) / (255.0);
		l10 = (6.0000000000e-01) * (clamp(((U10) - ((l4).y)) + (5.0000000000e-01), 0.0, 1.0));
		return vec4((mix(l9, vec3(1.0), l10)) * (l8), l8);
	}
	l5 = min(5.0, ((U7).x) / (2.0));
	if (((l4).y) > (((U7).y) / (2.0))) {
		l5 = min(2.0, l5);
	}
	l6 = ((length(max(((abs((l4) - ((U7) / (2.0)))) - ((U7) / (2.0))) + (vec2(l5)), vec2(0.0)))) + (min(max(((abs(((l4).x) - (((U7).x) / (2.0)))) - (((U7).x) / (2.0))) + (l5), ((abs(((l4).y) - (((U7).y) / (2.0)))) - (((U7).y) / (2.0))) + (l5)), 0.0))) - (l5);
	l7 = (1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l6));
	l8 = clamp((((U7).y) - ((l4).y)) / (max(U11, 1.0)), 0.0, 1.0);
	l9 = F0(l8);
	l9 = mix(l9, vec3(1.0), (U8) * (1.0000000000e-01));
	return (vec4(l9, 1.0)) * (l7);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
