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
    layout(offset = 288) float U7;
    layout(offset = 292) float U8;
    layout(offset = 296) float U9;
    layout(offset = 300) float U10;
    layout(offset = 304) float U11;
    layout(offset = 308) float U12;
    layout(offset = 312) float U13;
    layout(offset = 320) vec2 U14;
    layout(offset = 328) vec2 U15;
};















layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F0(in vec2 l0);
vec2 F13(void);
vec4 F17(in vec2 l0);
vec4 F22(in vec2 l0);
vec2 F24(void);
vec4 F27(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec2 l0) {
	vec2 l1 = vec2(0);
	vec2 l2 = vec2(0);
	vec2 l3 = vec2(0);
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	l1 = (l0) - (5.0000000000e-01);
	l2 = (floor(l1)) + (5.0000000000e-01);
	l3 = fract(l1);
	l4 = (F13()) + (5.0000000000e-01);
	l5 = ((F13()) + (F24())) - (5.0000000000e-01);
	return mix(mix(F27(clamp(l2, l4, l5)), F27(clamp((l2) + (vec2(1.0, 0.0)), l4, l5)), (l3).x), mix(F27(clamp((l2) + (vec2(0.0, 1.0)), l4, l5)), F27(clamp((l2) + (1.0), l4, l5)), (l3).x), (l3).y);
}

vec2 F13(void) {
	return (U4)[0];
}

vec4 F17(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F22(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[1]), l0));
	return ((texelFetch(T1, ivec2(floor(((l0) - ((U4)[0])) + ((U4)[1]))), 0)) * ((l1).x)) * ((l1).y);
}

vec2 F24(void) {
	return (U5)[2];
}

vec4 F27(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[2]), l0));
	return ((texelFetch(T2, ivec2(floor(((l0) - ((U4)[0])) + ((U4)[2]))), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec4 l5 = vec4(0);
	vec3 l6 = vec3(0);
	float l7 = float(0);
	vec2 l8 = vec2(0);
	float l9 = float(0);
	float l10 = float(0);
	l4 = (l1) - (F13());
	if ((U7) > (2.5000000000e+00)) {
		float l5 = float(0);
		l5 = (((F17(l1)).a) * ((1.0) - ((F22(l1)).a))) * (U8);
		return vec4(l5);
	}
	if ((U7) < (5.0000000000e-01)) {
		vec2 l5 = vec2(0);
		vec4 l6 = vec4(0);
		float l7 = float(0);
		l5 = ((l4) - (U10)) / (U14);
		l6 = F0((F13()) + (((5.0000000000e-01) + (((l5) - (5.0000000000e-01)) * (U15))) * (F24())));
		l7 = (((1.0) - ((F22(l1)).a)) * (mix(1.0, (F17(l1)).a, U9))) * (U8);
		return (l6) * (l7);
	}
	if ((U7) < (1.5000000000e+00)) {
		float l5 = float(0);
		float l6 = float(0);
		vec4 l7 = vec4(0);
		l5 = (F17(l1)).a;
		l6 = (F22(l1)).a;
		l7 = F27(l1);
		return ((l7) * (((5.0000000000e-01) * ((1.0) - (l5))) + ((l5) * ((1.0) - (l6))))) * (U8);
	}
	l5 = F17(l1);
	if (((l5).a) <= (0.0)) {
		return vec4(0.0);
	}
	l6 = ((l5).rgb) / ((l5).a);
	l7 = dot(l6, vec3(2.1260000000e-01, 7.1520000000e-01, 7.2200000000e-02));
	l6 = clamp((mix(vec3(l7), l6, U12)) * (U13), 0.0, 1.0);
	l8 = ((abs((l4) - ((U14) * (5.0000000000e-01)))) - ((U14) * (5.0000000000e-01))) + (U11);
	l9 = ((length(max(l8, 0.0))) + (min(max((l8).x, (l8).y), 0.0))) - (U11);
	l10 = (((l5).a) * ((1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l9)))) * (U8);
	return vec4((l6) * (l10), l10);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
