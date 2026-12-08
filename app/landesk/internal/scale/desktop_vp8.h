#ifndef LANDESK_DESKTOP_VP8_H
#define LANDESK_DESKTOP_VP8_H

#include <stdint.h>
#include <stdlib.h>
#include <vpx/vp8cx.h>

enum { KEYFRAME_INTERVAL = 30 };

struct desktop_vp8 {
    int64_t sequence, last_keyframe;
    unsigned default_max_quantizer;
};

static inline int desktop_vp8_init(struct desktop_vp8 *state, vpx_codec_ctx_t *encoder, int w, int h)
{
    vpx_codec_enc_cfg_t enc;
    if (vpx_codec_enc_config_default(vpx_codec_vp8_cx(), &enc, 0))
        return -1;
    enc.g_w = w;
    enc.g_h = h;
    enc.g_threads = 2;
    enc.g_lag_in_frames = 0;
    enc.g_timebase = (vpx_rational_t){1, 15};
    enc.rc_target_bitrate = 600;
    if (w == 1920 && h == 1080)
        enc.rc_target_bitrate = 4050;
    else if (w == 1280 && h == 720)
        enc.rc_target_bitrate = 1800;
    enc.kf_max_dist = KEYFRAME_INTERVAL;
    state->default_max_quantizer = enc.rc_max_quantizer;
    if (vpx_codec_enc_init(encoder, vpx_codec_vp8_cx(), &enc, 0))
        return -1;
    if (vpx_codec_control(encoder, VP8E_SET_CPUUSED, 8))
        return -1;
    return 0;
}

// Compare the image already visible to the receiver with the composed desktop.
// Include all I420 planes so motion that only changes colour also counts.
static inline int settled_picture(vpx_codec_ctx_t *encoder, const vpx_image_t *image)
{
    const vpx_image_t *previous = vpx_codec_get_preview_frame(encoder);
    if (!previous || previous->fmt != VPX_IMG_FMT_I420 ||
        previous->d_w != image->d_w || previous->d_h != image->d_h)
        return 0;
    // Up to three 8-bit levels of mean absolute error (including codec noise).
    int64_t budget = (int64_t)3 * image->d_w * image->d_h * 3 / 2;
    for (int p = 0; p < 3; ++p) {
        int w = image->d_w >> (p != 0), h = image->d_h >> (p != 0);
        for (int y = 0; y < h; ++y) {
            const uint8_t *a = image->planes[p] + (size_t)y * image->stride[p];
            const uint8_t *b = previous->planes[p] + (size_t)y * previous->stride[p];
            int row_error = 0;
            for (int x = 0; x < w; ++x)
                row_error += abs(a[x] - b[x]);
            budget -= row_error;
            if (budget < 0)
                return 0;
        }
    }
    return 1;
}

static inline int desktop_vp8_encode(struct desktop_vp8 *state, vpx_codec_ctx_t *encoder,
                                     vpx_image_t *image, vpx_enc_frame_flags_t flags,
                                     const uint8_t **out, size_t *length)
{
    *length = 0;
    // A restarted Zero renderer needs periodic keyframes. Protect the detail
    // already on screen when refreshing a settled HDMI picture, then return
    // delta frames and motion to the encoder's normal bitrate control.
    int refresh = !flags && (image->d_w == 1280 || image->d_w == 1920) &&
                  state->sequence - state->last_keyframe >= KEYFRAME_INTERVAL &&
                  settled_picture(encoder, image);
    const vpx_codec_enc_cfg_t *active = encoder->config.enc;
    unsigned max_q = refresh ? active->rc_min_quantizer : state->default_max_quantizer;
    if (active->rc_max_quantizer != max_q) {
        vpx_codec_enc_cfg_t cfg = *active;
        cfg.rc_max_quantizer = max_q;
        if (vpx_codec_enc_config_set(encoder, &cfg))
            return -1;
    }
    if (vpx_codec_encode(encoder, image, state->sequence++, 1,
                         refresh ? VPX_EFLAG_FORCE_KF : flags, VPX_DL_REALTIME))
        return -1;
    vpx_codec_iter_t iter = NULL;
    const vpx_codec_cx_pkt_t *pkt;
    while ((pkt = vpx_codec_get_cx_data(encoder, &iter))) {
        if (pkt->kind == VPX_CODEC_CX_FRAME_PKT) {
            if (pkt->data.frame.flags & VPX_FRAME_IS_KEY)
                state->last_keyframe = pkt->data.frame.pts;
            *out = pkt->data.frame.buf;
            *length = pkt->data.frame.sz;
            return 0;
        }
    }
    return 0;
}

#endif
