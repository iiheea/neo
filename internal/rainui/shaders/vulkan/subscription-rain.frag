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

vec4 F0(in vec2 l0);
vec2 F13(void);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec2 l0) {
	float l1[10];
	l1[0] = float(0);
	l1[1] = float(0);
	l1[2] = float(0);
	l1[3] = float(0);
	l1[4] = float(0);
	l1[5] = float(0);
	l1[6] = float(0);
	l1[7] = float(0);
	l1[8] = float(0);
	l1[9] = float(0);
	float l2[10];
	l2[0] = float(0);
	l2[1] = float(0);
	l2[2] = float(0);
	l2[3] = float(0);
	l2[4] = float(0);
	l2[5] = float(0);
	l2[6] = float(0);
	l2[7] = float(0);
	l2[8] = float(0);
	l2[9] = float(0);
	float l3[10];
	l3[0] = float(0);
	l3[1] = float(0);
	l3[2] = float(0);
	l3[3] = float(0);
	l3[4] = float(0);
	l3[5] = float(0);
	l3[6] = float(0);
	l3[7] = float(0);
	l3[8] = float(0);
	l3[9] = float(0);
	float l4[10];
	l4[0] = float(0);
	l4[1] = float(0);
	l4[2] = float(0);
	l4[3] = float(0);
	l4[4] = float(0);
	l4[5] = float(0);
	l4[6] = float(0);
	l4[7] = float(0);
	l4[8] = float(0);
	l4[9] = float(0);
	vec4 l5 = vec4(0);
	(l1)[0] = -32.0;
	(l1)[1] = -8.0;
	(l1)[2] = 24.0;
	(l1)[3] = 48.0;
	(l1)[4] = 72.0;
	(l1)[5] = 96.0;
	(l1)[6] = 136.0;
	(l1)[7] = 160.0;
	(l1)[8] = 192.0;
	(l1)[9] = 224.0;
	l2[0] = l1[0];
	l2[1] = l1[1];
	l2[2] = l1[2];
	l2[3] = l1[3];
	l2[4] = l1[4];
	l2[5] = l1[5];
	l2[6] = l1[6];
	l2[7] = l1[7];
	l2[8] = l1[8];
	l2[9] = l1[9];
	(l3)[0] = 0.0;
	(l3)[1] = 2.5000000000e-01;
	(l3)[2] = 4.5000000000e-01;
	(l3)[3] = 3.5000000000e-01;
	(l3)[4] = 7.0000000000e-01;
	(l3)[5] = 2.5000000000e-01;
	(l3)[6] = 4.5000000000e-01;
	(l3)[7] = 3.5000000000e-01;
	(l3)[8] = 7.0000000000e-01;
	(l3)[9] = 0.0;
	l4[0] = l3[0];
	l4[1] = l3[1];
	l4[2] = l3[2];
	l4[3] = l3[3];
	l4[4] = l3[4];
	l4[5] = l3[5];
	l4[6] = l3[6];
	l4[7] = l3[7];
	l4[8] = l3[8];
	l4[9] = l3[9];
	l5 = vec4(0.0);
	for (int l6 = 0; l6 < 10; l6++) {
		float l7 = float(0);
		float l8 = float(0);
		l7 = (U10) - ((l4)[l6]);
		l8 = fract(l7);
		if (((l7) >= (0.0)) && ((l8) < (9.0000000000e-01))) {
			float l9 = float(0);
			vec2 l10 = vec2(0);
			vec2 l11 = vec2(0);
			vec2 l12 = vec2(0);
			float l13 = float(0);
			float l14 = float(0);
			float l15 = float(0);
			vec4 l16 = vec4(0);
			l9 = (l8) / (9.0000000000e-01);
			l10 = ((l0) - (vec2(1.2000000000e+00, -64.0))) - ((vec2(96.0, 280.0)) * (l9));
			l11 = (vec2(((9.3969262080e-01) * ((l10).x)) - ((3.4202014330e-01) * ((l10).y)), ((3.4202014330e-01) * ((l10).x)) + ((9.3969262080e-01) * ((l10).y)))) - (vec2((l2)[l6], 0.0));
			l12 = (abs(l11)) - (vec2(1.2000000000e+00, 16.0));
			l13 = (length(max(l12, 0.0))) + (min(max((l12).x, (l12).y), 0.0));
			l14 = (1.0) - (smoothstep((-5.0000000000e-01) / (U8), (5.0000000000e-01) / (U8), l13));
			l15 = ((((6.2745098039e-01) * ((1.0) - (clamp((((l11).y) + (16.0)) / (32.0), 0.0, 1.0)))) * (5.0000000000e-01)) * ((1.0) - (l9))) * (l14);
			l16 = vec4(((vec3(205.0, 216.0, 229.0)) / (255.0)) * (l15), l15);
			l5 = (l16) + ((l5) * ((1.0) - (l15)));
		}
	}
	return (l5) * ((U9) * (4.6000000000e-01));
}

vec2 F13(void) {
	return (U4)[0];
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	float l6 = float(0);
	vec2 l7 = vec2(0);
	float l8 = float(0);
	float l9 = float(0);
	vec4 l10 = vec4(0);
	float l11 = float(0);
	l4 = ((l1) - (F13())) / (U8);
	l5 = (U7) / (U8);
	l6 = min(24.0, (min((l5).x, (l5).y)) * (5.0000000000e-01));
	l7 = ((abs((l4) - ((l5) * (5.0000000000e-01)))) - ((l5) * (5.0000000000e-01))) + (l6);
	l8 = ((length(max(l7, 0.0))) + (min(max((l7).x, (l7).y), 0.0))) - (l6);
	l9 = (1.0) - (smoothstep((-5.0000000000e-01) / (U8), (5.0000000000e-01) / (U8), l8));
	if ((l9) == (0.0)) {
		return vec4(0.0);
	}
	l10 = vec4(0.0);
	if (((U9) > (0.0)) && (((l4).y) < (244.0))) {
		vec4 l11 = vec4(0);
		l11 = F0(l4);
		l10 = (l11) + ((l10) * ((1.0) - ((l11).a)));
	}
	l11 = (((l4).y) - (((l5).y) * (3.0000000000e-01))) - ((U9) * (32.0));
	if ((l11) >= (0.0)) {
		float l12 = float(0);
		vec4 l13 = vec4(0);
		l12 = ((U11) * (1.4000000000e-01)) * (clamp((l11) / (70.0), 0.0, 1.0));
		if ((l11) > (70.0)) {
			l12 = (U11) * (mix(1.4000000000e-01, 2.8000000000e-01, clamp(((l11) - (70.0)) / (100.0), 0.0, 1.0)));
		}
		l13 = vec4(((vec3(10.0, 12.0, 18.0)) / (255.0)) * (l12), l12);
		l10 = (l13) + ((l10) * ((1.0) - (l12)));
	}
	return (l10) * (l9);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
