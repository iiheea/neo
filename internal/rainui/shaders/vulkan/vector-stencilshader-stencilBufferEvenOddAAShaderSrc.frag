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
};






layout(set = 0, binding = 1) uniform sampler2D T0;
layout(set = 0, binding = 2) uniform sampler2D T1;
layout(set = 0, binding = 3) uniform sampler2D T2;
layout(set = 0, binding = 4) uniform sampler2D T3;
layout(location = 0) in vec2 V0;
layout(location = 1) in vec4 V1;
layout(location = 2) in vec4 V2;

vec4 F0(in vec4 l0);
vec4 F16(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F0(in vec4 l0) {
	return floor((l0) + (5.0000000000e-01));
}

vec4 F16(in vec2 l0) {
	return texelFetch(T0, ivec2(floor(l0)), 0);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec4 l4 = vec4(0);
	vec4 l5 = vec4(0);
	ivec4 l6 = ivec4(0);
	ivec4 l7 = ivec4(0);
	ivec4 l8 = ivec4(0);
	ivec4 l9 = ivec4(0);
	vec4 l10 = vec4(0);
	vec4 l11 = vec4(0);
	l4 = F16(l1);
	l5 = F16((l1) + ((l3).xy));
	l6 = ivec4(F0((l4) * (255.0)));
	l7 = ivec4(F0((l5) * (255.0)));
	l8 = abs(((l6) >> (4)) - ((l6) & (15)));
	l9 = abs(((l7) >> (4)) - ((l7) & (15)));
	l10 = vec4(modInt((l8), (2)));
	l11 = vec4(modInt((l9), (2)));
	return ((dot(l10, vec4(1.2500000000e-01))) + (dot(l11, vec4(1.2500000000e-01)))) * (l2);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
