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
    layout(offset = 312) float U10;
    layout(offset = 316) float U11;
    layout(offset = 320) float U12;
    layout(offset = 324) float U13;
    layout(offset = 328) float U14;
    layout(offset = 332) float U15;
    layout(offset = 336) vec4 U16;
    layout(offset = 352) vec4 U17;
    layout(offset = 368) vec3 U18;
    layout(offset = 384) vec4 U19;
    layout(offset = 400) vec4 U20;
    layout(offset = 416) vec4 U21;
    layout(offset = 432) float U22;
    layout(offset = 440) vec2 U23;
};























layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F0(in vec2 l0);
float F1(in vec2 l0, in vec2 l1, in float l2);
vec2 F14(void);
vec2 F15(void);
vec4 F18(in vec2 l0);
vec4 F34(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec2 l0) {
	vec2 l1 = vec2(0);
	vec2 l2 = vec2(0);
	vec2 l3 = vec2(0);
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	l1 = (l0) - (5.0000000000e-01);
	l2 = (floor(l1)) + (5.0000000000e-01);
	l3 = fract(l1);
	l4 = (F14()) + (5.0000000000e-01);
	l5 = ((F14()) + (F15())) - (5.0000000000e-01);
	return mix(mix(F18(clamp(l2, l4, l5)), F18(clamp((l2) + (vec2(1.0, 0.0)), l4, l5)), (l3).x), mix(F18(clamp((l2) + (vec2(0.0, 1.0)), l4, l5)), F18(clamp((l2) + (1.0), l4, l5)), (l3).x), (l3).y);
}

float F1(in vec2 l0, in vec2 l1, in float l2) {
	vec2 l3 = vec2(0);
	l3 = ((abs((l0) - ((l1) * (5.0000000000e-01)))) - ((l1) * (5.0000000000e-01))) + (l2);
	return ((length(max(l3, 0.0))) + (min(max((l3).x, (l3).y), 0.0))) - (l2);
}

vec2 F14(void) {
	return (U4)[0];
}

vec2 F15(void) {
	return (U5)[0];
}

vec4 F18(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F34(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	float l5 = float(0);
	float l6 = float(0);
	vec4 l7 = vec4(0);
	vec4 l8 = vec4(0);
	float l9 = float(0);
	float l10 = float(0);
	float l11 = float(0);
	float l12 = float(0);
	l4 = (l1) - (F14());
	l5 = F1(l4, U7, U10);
	l6 = (1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l5));
	l7 = vec4(0.0);
	if ((U14) > (0.0)) {
		l7 = F0((((U8) + (l4)) * (U9)) + (F14()));
	}
	if (((l7).a) > (0.0)) {
		vec3 l8 = vec3(0);
		l8 = ((l7).rgb) / ((l7).a);
		l8 = mix(vec3(dot(l8, vec3(2.1300000000e-01, 7.1500000000e-01, 7.2000000000e-02))), l8, (U18).x);
		l8 = (((l8) - (5.0000000000e-01)) * ((U18).y)) + (5.0000000000e-01);
		(l7).rgb = (clamp((l8) * ((U18).z), 0.0, 1.0)) * ((l7).a);
	}
	l8 = U16;
	if ((U22) > (0.0)) {
		vec2 l9 = vec2(0);
		float l10 = float(0);
		float l11 = float(0);
		l9 = U23;
		if ((length(l9)) < (1.0000000000e-01)) {
			l9 = vec2(0.0, 1.0);
		}
		l10 = dot(abs(l9), U7);
		l11 = clamp(((dot((l4) - ((U7) * (5.0000000000e-01)), l9)) / (l10)) + (5.0000000000e-01), 0.0, 1.0);
		if ((l11) < (U22)) {
			l8 = mix(U19, U20, (l11) / (U22));
		} else {
			l8 = mix(U20, U21, ((l11) - (U22)) / ((1.0) - (U22)));
		}
	}
	l7 = (vec4(((l8).rgb) * ((l8).a), (l8).a)) + ((l7) * ((1.0) - ((l8).a)));
	l9 = F1((l4) - (vec2(0.0, U11)), U7, U10);
	l10 = ((smoothstep(-5.0000000000e-01, 5.0000000000e-01, l9)) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l5))) * (U12);
	l7 = (vec4(vec3(l10), l10)) + ((l7) * ((1.0) - (l10)));
	l9 = F1((l4) + (vec2(0.0, U11)), U7, U10);
	l10 = ((smoothstep(-5.0000000000e-01, 5.0000000000e-01, l9)) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l5))) * (U13);
	l7 = (vec4(vec3(l10), l10)) + ((l7) * ((1.0) - (l10)));
	l11 = (smoothstep((-(U11)) - (5.0000000000e-01), (-(U11)) + (5.0000000000e-01), l5)) * ((U17).a);
	l7 = (vec4(((U17).rgb) * (l11), l11)) + ((l7) * ((1.0) - (l11)));
	l12 = U15;
	if ((l12) <= (0.0)) {
		l12 = 1.0;
	}
	return ((l7) * (l6)) * (l12);
}

void main(void) {
	fragColor = F34(gl_FragCoord, V0, V1, V2);
}
