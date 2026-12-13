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

vec4 F32(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3);

vec4 F32(in vec4 l0, in vec2 l1, in vec4 l2, in vec4 l3) {
	float l4 = float(0);
	l4 = ((l3).z) * ((1.0) - (length((l3).xy)));
	if (((l3).w) != (0.0)) {
		l4 = (l3).y;
		if (((l3).x) != (0.0)) {
			float l5 = float(0);
			vec2 l6 = vec2(0);
			vec2 l7 = vec2(0);
			vec2 l8 = vec2(0);
			vec2 l9 = vec2(0);
			vec2 l10 = vec2(0);
			vec2 l11 = vec2(0);
			float l12 = float(0);
			vec2 l13 = vec2(0);
			vec2 l14 = vec2(0);
			vec2 l15 = vec2(0);
			vec2 l16 = vec2(0);
			float l17 = float(0);
			float l18 = float(0);
			l5 = (((l3).x) * (((l3).x) - (2.0))) + (((l3).y) * ((l3).y));
			l6 = (l3).xy;
			l8 = dFdx(l6);
			l10 = dFdy(l6);
			l7 = l8;
			l9 = l10;
			l11 = ((l6) - ((l7) * (mod(floor((l0).x), 2.0)))) - ((l9) * (mod(floor((l0).y), 2.0)));
			l12 = (((l11).x) * (((l11).x) - (2.0))) + (((l11).y) * ((l11).y));
			l14 = (l11) + (l7);
			l16 = (l11) + (l9);
			l13 = l14;
			l15 = l16;
			l17 = (((l13).x) * (((l13).x) - (2.0))) + (((l13).y) * ((l13).y));
			l18 = (((l15).x) * (((l15).x) - (2.0))) + (((l15).y) * ((l15).y));
			l4 = (5.0000000000e-01) - ((l5) / ((abs((l17) - (l12))) + (abs((l18) - (l12)))));
		}
	}
	l4 = clamp(l4, 0.0, 1.0);
	return (l2) * (l4);
}

void main(void) {
	fragColor = F32(gl_FragCoord, V0, V1, V2);
}
