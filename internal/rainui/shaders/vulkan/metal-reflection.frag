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
    layout(offset = 328) float U12;
    layout(offset = 332) float U13;
    layout(offset = 336) float U14;
    layout(offset = 340) float U15;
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
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec2 l0) {
	vec2 l1 = vec2(0);
	vec2 l2 = vec2(0);
	vec2 l3 = vec2(0);
	l0 = (l0) + (F13());
	l1 = (l0) - (5.0000000000e-01);
	l2 = (floor(l1)) + (5.0000000000e-01);
	l3 = fract(l1);
	return mix(mix(F17(l2), F17((l2) + (vec2(1.0, 0.0))), (l3).x), mix(F17((l2) + (vec2(0.0, 1.0))), F17((l2) + (1.0)), (l3).x), (l3).y);
}

vec2 F13(void) {
	return (U4)[0];
}

vec4 F17(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[0]), l0));
	return ((texelFetch(T0, ivec2(floor(l0)), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	float l6 = float(0);
	float l7 = float(0);
	vec2 l8 = vec2(0);
	vec2 l9 = vec2(0);
	float l10 = float(0);
	vec4 l11 = vec4(0);
	l4 = (l1) - (F13());
	l5 = ((abs((l4) - ((U7) * (5.0000000000e-01)))) - ((U7) * (5.0000000000e-01))) + (U11);
	l6 = ((length(max(l5, 0.0))) + (min(max((l5).x, (l5).y), 0.0))) - (U11);
	l7 = (24.0) * (U10);
	if ((U12) > (5.0000000000e-01)) {
		l7 = max(1.0, floor((U10) + (5.0000000000e-01)));
	}
	if (((l6) > (0.0)) || ((l6) < (-(l7)))) {
		return vec4(0.0);
	}
	l8 = ((U9).xy) + (((U9).zw) * (5.0000000000e-01));
	l9 = (l8) - ((U7) * (5.0000000000e-01));
	l10 = (9.1000000000e-01) * (U14);
	l11 = vec4(0.0);
	for (int l12 = 0; l12 < 2; l12++) {
		bool l13 = false;
		float l14 = float(0);
		vec2 l15 = vec2(0);
		bool l16 = false;
		float l17 = float(0);
		float l18 = float(0);
		float l19 = float(0);
		float l20 = float(0);
		float l21 = float(0);
		vec4 l22 = vec4(0);
		float l23 = float(0);
		l13 = (l12) == (0);
		l14 = 0.0;
		l15 = vec2(0.0);
		l16 = false;
		l17 = 0.0;
		l18 = 0.0;
		l19 = ((235.0) * (max(1.0000000000e-01, (((U9).z) / (U10)) / (140.0)))) * (U10);
		if (l13) {
			float l20 = float(0);
			l14 = (l4).x;
			if (((l9).x) > (0.0)) {
				l14 = ((U7).x) - ((l4).x);
			}
			l20 = (1.0) - ((l14) / (l19));
			if (((l9).x) > (0.0)) {
				l20 = (l14) / (l19);
			}
			l15 = vec2(l20, (((l4).y) - ((U9).y)) / ((U9).w));
			l16 = (((l4).y) >= ((U9).y)) && (((l4).y) <= (((U9).y) + ((U9).w)));
			l17 = (U8).x;
			l18 = (U8).y;
		} else {
			float l20 = float(0);
			l14 = (l4).y;
			if (((l9).y) > (0.0)) {
				l14 = ((U7).y) - ((l4).y);
			}
			l20 = (1.0) - ((l14) / (l19));
			if (((l9).y) > (0.0)) {
				l20 = (l14) / (l19);
			}
			l15 = vec2((((l4).x) - ((U9).x)) / ((U9).z), l20);
			l16 = (((l4).x) >= ((U9).x)) && (((l4).x) <= (((U9).x) + ((U9).z)));
			l17 = (U8).y;
			l18 = (U8).x;
		}
		if ((!(l16)) || ((l14) > ((12.0) * (U10)))) {
			continue;
		}
		l20 = clamp((l14) / ((12.0) * (U10)), 0.0, 1.0);
		l21 = 0.0;
		if ((l20) < (5.0000000000e-01)) {
			l21 = mix(1.0, 8.5000000000e-01, (l20) * (2.0));
		} else {
			l21 = mix(8.5000000000e-01, 0.0, ((l20) - (5.0000000000e-01)) * (2.0));
		}
		l22 = F0((U13) + ((l15) * ((U9).zw)));
		l23 = (((l10) * (2.5350000000e+00)) * (7.0000000000e-01)) * (5.0000000000e-01);
		if ((U12) > (5.0000000000e-01)) {
			l23 = (l10) * (5.2000000000e-01);
		}
		l22 = (l22) * ((l23) * (l21));
		if ((U12) > (5.0000000000e-01)) {
			float l24 = float(0);
			l24 = (((4.4000000000e-02) * (l10)) * (max(0.0, mix(1.0, 4.5000000000e-01, min((l20) * (2.0), 1.0))))) * ((1.0) - (smoothstep(5.0000000000e-01, 1.0, l20)));
			l22 = (l22) + (vec4(vec3(l24), l24));
		}
		if ((U15) > (0.0)) {
			float l24 = float(0);
			float l25 = float(0);
			float l26 = float(0);
			float l27 = float(0);
			float l28 = float(0);
			float l29 = float(0);
			float l30 = float(0);
			float l31 = float(0);
			float l32 = float(0);
			float l33 = float(0);
			float l34 = float(0);
			float l35 = float(0);
			float l36 = float(0);
			float l37 = float(0);
			l25 = 0.0;
			l27 = 0.0;
			l29 = 0.0;
			l31 = 0.0;
			l24 = l25;
			l26 = l27;
			l28 = l29;
			l30 = l31;
			if (l13) {
				l24 = (U7).x;
				l26 = (U9).x;
				if (((U9).x) >= ((U7).x)) {
					l24 = (U7).x;
					l26 = (U9).x;
				} else {
					l24 = ((U9).x) + ((U9).z);
					l26 = 0.0;
				}
				l28 = (U9).y;
				l30 = ((U9).y) + ((U9).w);
			} else {
				l24 = (U7).y;
				l26 = (U9).y;
				if (((U9).y) >= ((U7).y)) {
					l24 = (U7).y;
					l26 = (U9).y;
				} else {
					l24 = ((U9).y) + ((U9).w);
					l26 = 0.0;
				}
				l28 = (U9).x;
				l30 = ((U9).x) + ((U9).z);
			}
			l33 = min(l24, l26);
			l35 = max(l24, l26);
			l32 = l33;
			l34 = l35;
			l36 = (1.1500000000e+01) * (U10);
			l37 = max(1.0, (l34) - (l32));
			if (((((l17) >= ((l32) - (l36))) && ((l17) <= ((l34) + (l36)))) && ((l18) >= ((l28) - (l36)))) && ((l18) <= ((l30) + (l36)))) {
				float l38 = float(0);
				float l39 = float(0);
				float l40 = float(0);
				float l41 = float(0);
				float l42 = float(0);
				float l43 = float(0);
				float l44 = float(0);
				float l45 = float(0);
				l38 = clamp((abs((l17) - (l24))) / (l37), 0.0, 1.0);
				l39 = max(5.0000000000e-01, (l36) * (7.0000000000e-01));
				l40 = (((5.7000000000e-01) * ((1.0) - ((2.1000000000e-01) * (l38)))) * (min(1.0, (min((l17) - ((l32) - (l36)), ((l34) + (l36)) - (l17))) / (l39)))) * (min(1.0, (min((l18) - ((l28) - (l36)), ((l30) + (l36)) - (l18))) / (l39)));
				l41 = (l36) * ((1.0) + ((5.5000000000e-01) * (l38)));
				l42 = (l4).y;
				if (!(l13)) {
					l42 = (l4).x;
				}
				l43 = ((l42) - ((l18) - (l41))) / ((2.0) * (l41));
				l44 = 3.8000000000e-01;
				l45 = 1.0;
				if ((l43) < (l44)) {
					l45 = (l43) / (l44);
				} else {
					if ((l43) > ((1.0) - (l44))) {
						l45 = ((1.0) - (l43)) / (l44);
					}
				}
				l22 = (l22) * ((1.0) - ((l40) * (clamp(l45, 0.0, 1.0))));
			}
		}
		l11 = (l11) + (l22);
	}
	return clamp(l11, 0.0, 1.0);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
