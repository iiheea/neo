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

float F0(in float l0);
vec4 F16(in vec2 l0);
vec4 F21(in vec2 l0);
vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

float F0(in float l0) {
	return floor((l0) + (5.0000000000e-01));
}

vec4 F16(in vec2 l0) {
	return texelFetch(T0, ivec2(floor(l0)), 0);
}

vec4 F21(in vec2 l0) {
	return texelFetch(T1, ivec2(floor(((l0) - ((U4)[0])) + ((U4)[1]))), 0);
}

vec4 F33(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	vec4 l4 = vec4(0);
	int l5 = 0;
	float l6 = float(0);
	l4 = F16(l1);
	l5 = abs((int(F0(((l4).g) * (255.0)))) - (int(F0(((l4).r) * (255.0)))));
	l6 = float(modInt((l5), (2)));
	return ((l6) * (F21(l1))) * (l2);
}

void main(void) {
	fragColor = F33(gl_FragCoord, V0, V1, V2);
}
