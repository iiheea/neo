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
    layout(offset = 304) float U9;
    layout(offset = 308) float U10;
    layout(offset = 312) float U11;
    layout(offset = 316) float U12;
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
vec2 F14(void);
vec4 F17(in vec2 l0);
vec4 F22(in vec2 l0);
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
	l5 = ((F13()) + (F14())) - (5.0000000000e-01);
	return mix(mix(F17(clamp(l2, l4, l5)), F17(clamp((l2) + (vec2(1.0, 0.0)), l4, l5)), (l3).x), mix(F17(clamp((l2) + (vec2(0.0, 1.0)), l4, l5)), F17(clamp((l2) + (1.0), l4, l5)), (l3).x), (l3).y);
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

vec4 F22(in vec2 l0) {
	vec2 l1 = vec2(0);
	l1 = (step((U4)[0], l0)) - (step(((U4)[0]) + ((U5)[1]), l0));
	return ((texelFetch(T1, ivec2(floor(((l0) - ((U4)[0])) + ((U4)[1]))), 0)) * ((l1).x)) * ((l1).y);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec2 l4 = vec2(0);
	vec2 l5 = vec2(0);
	vec4 l6 = vec4(0);
	float l7 = float(0);
	l4 = (l1) - (F13());
	l5 = (l4) / (U7);
	l6 = F0((F13()) + (((5.0000000000e-01) + (((l5) - (5.0000000000e-01)) * (U8))) * (F14())));
	l7 = 1.0;
	if ((U9) > (0.0)) {
		l7 = (F22(l1)).a;
	} else {
		float l8 = float(0);
		l8 = (length(max(((abs((l4) - ((U7) * (5.0000000000e-01)))) - ((U7) * (5.0000000000e-01))) + (U10), 0.0))) - (U10);
		l7 = (1.0) - (smoothstep(-5.0000000000e-01, 5.0000000000e-01, l8));
		if ((U9) < (0.0)) {
			l7 = (l7) * (smoothstep((-(U12)) - (5.0000000000e-01), (-(U12)) + (5.0000000000e-01), l8));
		}
	}
	return ((l6) * (l7)) * (U11);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
