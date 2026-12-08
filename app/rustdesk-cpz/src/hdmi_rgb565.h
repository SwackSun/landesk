// BT.601 limited-range I420 to RGB565. Six fractional bits keep the
// chroma products in 16-bit NEON lanes. Saturate before narrowing.
#include <arm_neon.h>
static uint16x8_t rgb565_eight(uint8x8_t y, int16x8_t cb, int16x8_t cr)
{
    int16x8_t light = vmulq_n_s16(vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(y)), vdupq_n_s16(16)), 74);
    int16x8_t red = vqaddq_s16(light, vmulq_n_s16(cr, 102));
    int16x8_t blue = vqaddq_s16(light, vmulq_n_s16(cb, 129));
    int16x8_t green = vsubq_s16(light, vmlaq_n_s16(vmulq_n_s16(cb, 25), cr, 52));
    uint8x8_t r = vqrshrun_n_s16(red, 6), g = vqrshrun_n_s16(green, 6), b = vqrshrun_n_s16(blue, 6);
    uint16x8_t result = vshll_n_u8(vand_u8(r, vdup_n_u8(248)), 8);
    result = vorrq_u16(result, vshll_n_u8(vand_u8(g, vdup_n_u8(252)), 3));
    return vorrq_u16(result, vmovl_u8(vshr_n_u8(b, 3)));
}
static void render_rgb565(const vpx_image_t *frame, const struct cpz_framebuffer *fb)
{
    uint16_t row[MAX_WIDTH];
    for (unsigned y = 0; y < frame->d_h; ++y) {
        const uint8_t *luma = frame->planes[0] + y * frame->stride[0];
        const uint8_t *u = frame->planes[1] + (y / 2) * frame->stride[1];
        const uint8_t *v = frame->planes[2] + (y / 2) * frame->stride[2];
        for (unsigned x = 0; x < frame->d_w; x += 16) {
            int16x8_t cb = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(vld1_u8(u + x / 2))), vdupq_n_s16(128));
            int16x8_t cr = vsubq_s16(vreinterpretq_s16_u16(vmovl_u8(vld1_u8(v + x / 2))), vdupq_n_s16(128));
            vst1q_u16(row + x, rgb565_eight(vld1_u8(luma + x), vzip1q_s16(cb, cb), vzip1q_s16(cr, cr)));
            vst1q_u16(row + x + 8,
                      rgb565_eight(vld1_u8(luma + x + 8), vzip2q_s16(cb, cb), vzip2q_s16(cr, cr)));
        }
        memcpy(fb->mapping + fb->pixels.start + y * fb->pixels.stride, row, frame->d_w * 2);
    }
}
