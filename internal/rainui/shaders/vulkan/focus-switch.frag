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
    layout(offset = 320) float U11;
    layout(offset = 324) float U12;
    layout(offset = 328) float U13;
    layout(offset = 332) float U14;
};














layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

float F0(in vec2 l0, in vec2 l1, in float l2);
vec4 F1(in vec4 l0, in vec4 l1);
vec4 F2(in vec3 l0, in float l1);
vec2 F15(void);
vec4 F19(in vec2 l0);
vec4 F35(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

float F0(in vec2 l0, in vec2 l1, in float l2) {
	vec2 l3 = vec2(0);
	l3 = ((abs((l0) - ((l1) * (5.0000000000e-01)))) - ((l1) * (5.0000000000e-01))) + (l2);
	return ((length(max(l3, 0.0))) + (min(max((l3).x, (l3).y), 0.0))) - (l2);
}

vec4 F1(in vec4 l0, in vec4 l1) {
	return (l0) + ((l1) * ((1.0) - ((l0).a)));
}

vec4 F2(in vec3 l0, in float l1) {
	return vec4((l0) * (l1), l1);
}

vec2 F15(void) {
	return (U4)[0];
}

vec4 F19(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F35(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	float l5 = float(0);
	float l6 = float(0);
	float l7 = float(0);
	vec4 l8 = vec4(0);
	float l9 = float(0);
	float l10 = float(0);
	float l11 = float(0);
	float l12 = float(0);
	float l13 = float(0);
	vec4 l14 = vec4(0);
	vec2 l15 = vec2(0);
	float l16 = float(0);
	vec3 l17 = vec3(0);
	float l18 = float(0);
	vec4 l19 = vec4(0);
	float l21 = float(0);
	vec4 l22 = vec4(0);
	float l23 = float(0);
	float l24 = float(0);
	vec4 l25 = vec4(0);
	vec4 l26 = vec4(0);
	l4 = (l1) - (F15());
	l5 = F0(l4, U7, ((U7).y) * (5.0000000000e-01));
	l6 = (1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l5));
	l7 = (smoothstep((-1.5000000000e+00) * (U11), (-5.0000000000e-01) * (U11), l5)) * (l6);
	l8 = F2(vec3(1.0), 3.5000000000e-02);
	l9 = clamp(dot((l4) / (U7), vec2(2.5900000000e-01, 9.6600000000e-01)), 0.0, 1.0);
	l10 = (mix(1.2000000000e-01, 0.0, clamp((l9) / (4.8000000000e-01), 0.0, 1.0))) + (mix(0.0, 2.5000000000e-02, clamp(((l9) - (4.8000000000e-01)) / (5.2000000000e-01), 0.0, 1.0)));
	l8 = F1(F2(vec3(1.0), (l10) * (U13)), l8);
	l8 = F1(F2(vec3(8.8000000000e-01, 9.0000000000e-01, 9.3000000000e-01), (mix(2.4000000000e-01, 4.3000000000e-01, U12)) * (l7)), l8);
	l8 = F1(F2(vec3(0.0), ((3.6000000000e-01) * ((1.0) - (smoothstep(0.0, (3.0) * (U11), (l4).y)))) * (l6)), l8);
	l11 = F0((l4) - (U9), U10, ((U10).y) * (5.0000000000e-01));
	l12 = (1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l11));
	l13 = (exp((-(max(0.0, F0(((l4) - (U9)) - (vec2(0.0, (2.0) * (U11))), U10, ((U10).y) * (5.0000000000e-01))))) / ((2.0) * (U11)))) * (3.2000000000e-01);
	l14 = F1(F2(vec3(0.0), (l13) * (l6)), (l8) * (l6));
	l15 = clamp(((l4) - (U9)) / (U10), 0.0, 1.0);
	l16 = clamp(dot(l15, vec2(5.7400000000e-01, 8.1900000000e-01)), 0.0, 1.0);
	l17 = mix(vec3(9.2900000000e-01, 9.4500000000e-01, 9.6500000000e-01), vec3(6.2700000000e-01, 6.5900000000e-01, 6.9800000000e-01), clamp((l16) / (5.2000000000e-01), 0.0, 1.0));
	l18 = mix(3.0000000000e-01, 8.0000000000e-02, clamp((l16) / (5.2000000000e-01), 0.0, 1.0));
	if ((l16) > (5.2000000000e-01)) {
		l17 = mix(vec3(6.2700000000e-01, 6.5900000000e-01, 6.9800000000e-01), vec3(9.6100000000e-01, 9.6900000000e-01, 9.8000000000e-01), ((l16) - (5.2000000000e-01)) / (4.8000000000e-01));
		l18 = mix(8.0000000000e-02, 2.4000000000e-01, ((l16) - (5.2000000000e-01)) / (4.8000000000e-01));
	}
	l19 = vec4(0.0);
	for (int l20 = -3; l20 <= 3; l20++) {
		for (int l21 = -3; l21 <= 3; l21++) {
			float l22 = float(0);
			l22 = (exp((-(float(((l21) * (l21)) + ((l20) * (l20))))) * (5.0000000000e-01))) / (6.2797848000e+00);
			l19 = (l19) + ((F19((((U8) + (l4)) + ((vec2(float(l21), float(l20))) * (U11))) + (F15()))) * (l22));
		}
	}
	l21 = dot((l19).rgb, vec3(2.1260000000e-01, 7.1520000000e-01, 7.2200000000e-02));
	l19 = vec4(clamp(mix(vec3(l21), (l19).rgb, 1.3500000000e+00), vec3(0.0), vec3((l19).a)), (l19).a);
	l19 = F1(l14, l19);
	l22 = F1(F2(l17, l18), l19);
	l23 = (4.7000000000e-01) * ((1.0) - (smoothstep(0.0, 5.6000000000e-01, length(((l15) - (vec2(3.2000000000e-01, 2.0000000000e-01))) * (vec2(8.0000000000e-01, 1.2000000000e+00))))));
	l22 = F1(F2(vec3(1.0), l23), l22);
	l24 = (smoothstep((-1.5000000000e+00) * (U11), (-5.0000000000e-01) * (U11), l11)) * (l12);
	l22 = F1(F2(vec3(9.4100000000e-01, 9.5300000000e-01, 9.6900000000e-01), (6.2000000000e-01) * (l24)), l22);
	l22 = F1(F2(vec3(1.0), ((7.2000000000e-01) * ((1.0) - (smoothstep(0.0, (1.5000000000e+00) * (U11), ((l4).y) - ((U9).y))))) * (l12)), l22);
	l25 = F19(((U8) + (l4)) + (F15()));
	l26 = mix(F1(l14, l25), l22, l12);
	return mix(l25, l26, U14);
}

void main(void) {
	fragColor = F35(gl_FragCoord, V0, V1, V2);
}
