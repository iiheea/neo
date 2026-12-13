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
    layout(offset = 320) vec4 U14;
    layout(offset = 336) vec2 U15;
};















layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec3 F0(in vec3 l0);
float F1(in vec2 l0);
vec2 F2(in vec2 l0, in float l1);
float F3(in float l0, in float l1, in float l2, in vec3 l3, in float l4, in float l5, in float l6, in float l7);
vec2 F16(void);
vec4 F20(in vec2 l0);
vec4 F36(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec3 F0(in vec3 l0) {
	return mod((((l0) * (34.0)) + (1.0)) * (l0), 289.0);
}

float F1(in vec2 l0) {
	vec4 l1 = vec4(0);
	vec2 l2 = vec2(0);
	vec2 l3 = vec2(0);
	vec2 l4 = vec2(0);
	vec4 l5 = vec4(0);
	vec3 l6 = vec3(0);
	vec3 l7 = vec3(0);
	vec3 l8 = vec3(0);
	vec3 l9 = vec3(0);
	vec3 l10 = vec3(0);
	vec3 l11 = vec3(0);
	vec3 l12 = vec3(0);
	l1 = vec4(2.1132486541e-01, 3.6602540378e-01, -5.7735026919e-01, 2.4390243902e-02);
	l2 = floor((l0) + (dot(l0, (l1).yy)));
	l3 = ((l0) - (l2)) + (dot(l2, (l1).xx));
	l4 = vec2(0.0, 1.0);
	if (((l3).x) > ((l3).y)) {
		l4 = vec2(1.0, 0.0);
	}
	l5 = ((l3).xyxy) + ((l1).xxzz);
	(l5).xy = ((l5).xy) - (l4);
	l2 = mod(l2, 289.0);
	l6 = F0(((F0(((l2).y) + (vec3(0.0, (l4).y, 1.0)))) + ((l2).x)) + (vec3(0.0, (l4).x, 1.0)));
	l7 = max((5.0000000000e-01) - (vec3(dot(l3, l3), dot((l5).xy, (l5).xy), dot((l5).zw, (l5).zw))), 0.0);
	l7 = (l7) * (l7);
	l7 = (l7) * (l7);
	l8 = ((2.0) * (fract((l6) * ((l1).www)))) - (1.0);
	l9 = (abs(l8)) - (5.0000000000e-01);
	l10 = floor((l8) + (5.0000000000e-01));
	l11 = (l8) - (l10);
	l7 = (l7) * ((1.7928429140e+00) - ((8.5373472095e-01) * (((l11) * (l11)) + ((l9) * (l9)))));
	l12 = vec3((((l11).x) * ((l3).x)) + (((l9).x) * ((l3).y)), (((l11).y) * ((l5).x)) + (((l9).y) * ((l5).y)), (((l11).z) * ((l5).z)) + (((l9).z) * ((l5).w)));
	return (130.0) * (dot(l7, l12));
}

vec2 F2(in vec2 l0, in float l1) {
	return vec2(((cos(l1)) * ((l0).x)) - ((sin(l1)) * ((l0).y)), ((sin(l1)) * ((l0).x)) + ((cos(l1)) * ((l0).y)));
}

float F3(in float l0, in float l1, in float l2, in vec3 l3, in float l4, in float l5, in float l6, in float l7) {
	float l8 = float(0);
	float l9 = float(0);
	float l10 = float(0);
	l8 = mix(l1, l0, smoothstep(0.0, (2.0) * (l4), l2));
	l9 = (l3).x;
	l8 = mix(l8, l1, smoothstep(l9, (l9) + ((2.0) * (l4)), l2));
	l9 = ((l3).x) + (((4.0000000000e-01) * ((1.0) - (l5))) * ((l3).y));
	l8 = mix(l8, l0, smoothstep(l9, (l9) + ((2.0) * (l4)), l2));
	l9 = ((l3).x) + (((5.0000000000e-01) * ((1.0) - (l5))) * ((l3).y));
	l8 = mix(l8, l1, smoothstep(l9, (l9) + ((2.0) * (l4)), l2));
	l9 = ((l3).x) + ((l3).y);
	l8 = mix(l8, l0, smoothstep(l9, (l9) + ((2.0) * (l4)), l2));
	l10 = mix(l0, l1, smoothstep(0.0, 1.0, (((l2) - ((l3).x)) - ((l3).y)) / ((l3).z)));
	l8 = mix(l8, l10, smoothstep(l9, (l9) + ((5.0000000000e-01) * (l4)), l2));
	return mix(l8, (1.0) - (min(1.0, ((1.0) - (l8)) / (max(l6, 1.0000000000e-04)))), l7);
}

vec2 F16(void) {
	return (U4)[0];
}

vec4 F20(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F36(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	vec2 l6 = vec2(0);
	vec2 l7 = vec2(0);
	vec2 l8 = vec2(0);
	float l9 = float(0);
	float l10 = float(0);
	float l11 = float(0);
	float l12 = float(0);
	float l13 = float(0);
	float l14 = float(0);
	float l15 = float(0);
	float l16 = float(0);
	vec3 l17 = vec3(0);
	vec2 l18 = vec2(0);
	float l19 = float(0);
	float l20 = float(0);
	float l21 = float(0);
	float l22 = float(0);
	float l23 = float(0);
	float l24 = float(0);
	float l25 = float(0);
	float l26 = float(0);
	float l27 = float(0);
	float l28 = float(0);
	vec3 l29 = vec3(0);
	float l30 = float(0);
	float l31 = float(0);
	float l32 = float(0);
	vec3 l33 = vec3(0);
	float l34 = float(0);
	l4 = (l1) - (F16());
	l5 = (l4) / (U15);
	l6 = (F2((l5) - (5.0000000000e-01), -3.4906585040e-01)) + (5.0000000000e-01);
	l7 = min(l5, (1.0) - (l5));
	l8 = vec2(5.0000000000e-01);
	l9 = pow(smoothstep(0.0, (l8).x, (l7).x), 2.5000000000e-01);
	l10 = pow(smoothstep(0.0, (l8).y, (l7).y), 2.5000000000e-01);
	l11 = clamp((1.0) - ((l9) * (l10)), 0.0, 1.0);
	l12 = (1.0) - (smoothstep((9.0000000000e-01) - ((2.0) * (fwidth(l11))), 9.0000000000e-01, l11));
	l11 = (l11) * (1.2000000000e+00);
	l13 = (U11) * (2.0);
	l14 = (3.0000000000e-01) * ((U7) + (2.8000000000e+00));
	l15 = ((l6).x) - ((l6).y);
	l16 = ((l6).x) + ((l6).y);
	l17 = vec3(1.0000000000e-01, 1.0000000000e-01, (1.0000000000e-01) + ((1.0000000000e-01) * (smoothstep(7.0000000000e-01, 1.3000000000e+00, l16))));
	l18 = (l5) - (5.0000000000e-01);
	l19 = length((l18) + (vec2(0.0, (2.0000000000e-01) * (l15))));
	l18 = F2(l18, ((2.5000000000e-01) - ((2.0000000000e-01) * (l15))) * (3.1415926536e+00));
	l20 = (l18).x;
	l21 = ((1.0) - (pow((1.8000000000e+00) * (l19), 1.2000000000e+00))) * (pow((l5).y, 3.0000000000e-01));
	l22 = ((1.2000000000e-01) / (l13)) * ((1.0) - ((4.0000000000e-01) * (l21)));
	l23 = ((7.0000000000e-02) / (l13)) * ((1.0) + ((4.0000000000e-01) * (l21)));
	l24 = ((1.0) - (l22)) - (l23);
	l25 = F1((l5) - (l14));
	l11 = (l11) + ((((1.0) - (l11)) * (1.0000000000e-01)) * (l25));
	l20 = (l20) + (l15);
	l20 = (l20) - ((((2.0) * (l25)) * (l15)) * ((smoothstep(0.0, 1.0, l11)) * ((1.0) - (smoothstep(0.0, 1.0, l11)))));
	l20 = (l20) + (((2.0000000000e-01) * (pow(4.0000000000e-01, 4.0))) * ((1.0) - (smoothstep(0.0, 1.0, l11))));
	l21 = (l21) * (clamp(pow((l5).y, 1.0000000000e-01), 3.0000000000e-01, 1.0));
	l20 = (l20) * ((1.0000000000e-01) + (((1.1000000000e+00) - (l11)) * (l21)));
	l20 = (l20) * ((4.0000000000e-01) + ((6.0000000000e-01) * ((1.0) - (smoothstep(5.0000000000e-01, 1.0, l11)))));
	l20 = (l20) + (((1.8000000000e-01) * (smoothstep(1.0000000000e-01, 2.0000000000e-01, (l5).y))) * ((1.0) - (smoothstep(2.0000000000e-01, 4.0000000000e-01, (l5).y))));
	l20 = (l20) + (((3.0000000000e-02) * (smoothstep(1.0000000000e-01, 2.0000000000e-01, (1.0) - ((l5).y)))) * ((1.0) - (smoothstep(2.0000000000e-01, 4.0000000000e-01, (1.0) - ((l5).y)))));
	l20 = (l20) * ((5.0000000000e-01) + ((5.0000000000e-01) * (pow((l5).y, 2.0))));
	l20 = ((l20) * (l13)) - (l14);
	l26 = clamp((1.0) - (l21), 0.0, 1.0);
	l27 = (((l26) + (((3.0000000000e-02) * (l21)) * (l25))) + (((((5.0) * (smoothstep(-1.0000000000e-01, 2.0000000000e-01, (l5).y))) * ((1.0) - (smoothstep(1.0000000000e-01, 5.0000000000e-01, (l5).y)))) * (smoothstep(4.0000000000e-01, 6.0000000000e-01, l21))) * ((1.0) - (smoothstep(4.0000000000e-01, 1.0, l21))))) - (l15);
	l28 = (((l26) * (1.3000000000e+00)) + ((((smoothstep(0.0, 4.0000000000e-01, (l5).y)) * ((1.0) - (smoothstep(1.0000000000e-01, 8.0000000000e-01, (l5).y)))) * (smoothstep(4.0000000000e-01, 6.0000000000e-01, l21))) * ((1.0) - (smoothstep(4.0000000000e-01, 8.0000000000e-01, l21))))) - ((2.0000000000e-01) * (l11));
	l27 = (l27) * ((U13) / (20.0));
	l28 = (l28) * ((U13) / (20.0));
	l29 = vec3((l13) * (l22), (l13) * (l23), l24);
	(l29).y = ((l29).y) - ((2.0000000000e-02) * (smoothstep(0.0, 1.0, (l11) + (l21))));
	l30 = fract((l20) + (l27));
	l31 = fract(l20);
	l32 = fract((l20) - (l28));
	l33 = vec3(F3(9.8000000000e-01, (l17).r, l30, l29, ((U12) / (15.0)) + (fwidth(l30)), l21, (U14).r, (U14).a), F3(9.8000000000e-01, (l17).g, l31, l29, ((U12) / (15.0)) + (fwidth(l31)), l21, (U14).g, (U14).a), F3(1.0, (l17).b, l32, l29, ((U12) / (15.0)) + (fwidth(l32)), l21, (U14).b, (U14).a));
	l33 = (l33) + ((3.9062500000e-03) * ((fract((sin(dot((1.4000000000e-02) * (l4), vec2(1.2989800000e+01, 7.8233000000e+01)))) * (4.3758545312e+04))) - (5.0000000000e-01)));
	l34 = (U9) * (l12);
	if ((U8) > (0.0)) {
		l34 = (l34) * ((F20(l1)).a);
	} else {
		vec2 l35 = vec2(0);
		float l36 = float(0);
		l35 = ((abs((l4) - ((U15) * (5.0000000000e-01)))) - ((U15) * (5.0000000000e-01))) + (U10);
		l36 = ((length(max(l35, 0.0))) + (min(max((l35).x, (l35).y), 0.0))) - (U10);
		l34 = (l34) * ((1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l36)));
	}
	return vec4((clamp(l33, 0.0, 1.0)) * (l34), l34);
}

void main(void) {
	fragColor = F36(gl_FragCoord, V0, V1, V2);
}
