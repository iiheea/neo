#version 450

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
layout(location = 0) in vec2 A0;
layout(location = 1) in vec2 A1;
layout(location = 2) in vec4 A2;
layout(location = 3) in vec4 A3;
layout(location = 0) out vec2 V0;
layout(location = 1) out vec4 V1;
layout(location = 2) out vec4 V2;

float touchUniforms() {
	return float(U1[3].x) + float(U4[3].x) + float(U5[3].x);
}

void main(void) {
	touchUniforms();
	gl_Position = (U6) * (vec4(A0, 0.0, 1.0));
	V0 = A1;
	V1 = A2;
	V2 = A3;
	return;
}
