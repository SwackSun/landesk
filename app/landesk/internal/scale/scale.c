#include "scale.h"
#include <stdlib.h>
#include <string.h>
#include "desktop_vp8.h"
#include "desktop_h264.h"
#include <vpx/vp8dx.h>
#include <vpx/vpx_decoder.h>

struct span {
    int first, last;
    unsigned first_weight, last_weight;
};

enum scale_method { COPY_ROWS, NEAREST, AREA_3_TO_2, AREA_2_TO_1, AREA_3_TO_1, AREA_WEIGHTED };

struct sampling {
    enum scale_method method;
    struct span *x, *y;
    unsigned x_unit, y_unit;
    double inverse_area, rounding;
};

struct scaler {
    vpx_codec_ctx_t decoder, encoder;
    vpx_image_t *canvas, *last;
    uint32_t *column_sums;
    struct sampling sampling[2]; // I420 has one luma geometry and one shared chroma geometry.
    int sw, sh, w, h, visible_w, visible_h, left, top;
    struct desktop_vp8 vp8;
    struct desktop_h264 h264;
};

int scale_h264(scaler *s) { return s->w == 1920 && s->h == 1080 && h264_open(&s->h264); }
void scale_rate(scaler *s, unsigned bps) { if (s->h264.encoder) s->h264.rate(s->h264.encoder, bps); }

void scale_close(scaler *s)
{
    if (!s)
        return;
    h264_close(&s->h264);
    if (s->decoder.iface)
        vpx_codec_destroy(&s->decoder);
    if (s->encoder.iface)
        vpx_codec_destroy(&s->encoder);
    if (s->canvas)
        vpx_img_free(s->canvas);
    free(s->column_sums);
    for (int i = 0; i < 2; ++i) {
        free(s->sampling[i].x);
        free(s->sampling[i].y);
    }
    free(s);
}

// Reduce the ratio first. Each source pixel covers 'unit' intervals and each
// output pixel covers 'step' intervals. Nearest sampling uses the first index.
static struct span *make_axis(int source, int output, unsigned *unit, unsigned *step)
{
    int a = source, b = output;
    while (b) {
        int rem = a % b;
        a = b;
        b = rem;
    }
    *unit = output / a;
    *step = source / a;
    struct span *axis = calloc(output, sizeof(*axis));
    if (!axis)
        return NULL;
    for (int i = 0; i < output; ++i) {
        uint64_t begin = (uint64_t)i * *step, end = begin + *step;
        struct span *v = &axis[i];
        v->first = (int)(begin / *unit);
        v->last = (int)((end - 1) / *unit);
        if (v->first == v->last) {
            v->first_weight = *step;
        } else {
            v->first_weight = *unit - begin % *unit;
            v->last_weight = (end - 1) % *unit + 1;
        }
    }
    return axis;
}

scaler *scale_open(int w, int h, int sw, int sh)
{
    if (sw < 1 || sh < 1 || (int64_t)sw * sh > 33554432 || w < 2 || h < 2)
        return NULL;
    scaler *s = calloc(1, sizeof(*s));
    if (!s)
        return NULL;
    s->w = w;
    s->h = h;
    s->sw = sw;
    s->sh = sh;
    s->visible_w = w;
    s->visible_h = h;
    if ((int64_t)sw * h > (int64_t)w * sh)
        s->visible_h = (int)((int64_t)w * sh / sw) & ~1;
    else
        s->visible_w = (int)((int64_t)h * sw / sh) & ~1;
    if (s->visible_w < 2 || s->visible_h < 2)
        goto fail;
    s->left = ((w - s->visible_w) / 2) & ~1;
    s->top = ((h - s->visible_h) / 2) & ~1;
    s->canvas = vpx_img_alloc(NULL, VPX_IMG_FMT_I420, w, h, 32);
    vpx_codec_dec_cfg_t dec = {.threads = 2};
    if (!s->canvas || vpx_codec_dec_init(&s->decoder, vpx_codec_vp8_dx(), &dec, 0))
        goto fail;
    // Every active pixel is overwritten before encoding. The bars stay black.
    for (int p = 0; p < 3; ++p)
        memset(s->canvas->planes[p], p ? 128 : 16,
               (size_t)s->canvas->stride[p] * (h >> (p != 0)));
    int filtered = ((w == 1280 && h == 720) || (w == 1920 && h == 1080)) && sw >= s->visible_w && sh >= s->visible_h;
    for (int shift = 0; shift < 2; ++shift) {
        int src_w = (sw + shift) >> shift, src_h = (sh + shift) >> shift;
        int dst_w = s->visible_w >> shift, dst_h = s->visible_h >> shift;
        struct sampling *map = &s->sampling[shift];
        if (src_w == dst_w && src_h == dst_h)
            map->method = COPY_ROWS;
        else if (!filtered)
            map->method = NEAREST;
        else if (2 * src_w == 3 * dst_w && 2 * src_h == 3 * dst_h)
            map->method = AREA_3_TO_2;
        else if (src_w == 2 * dst_w && src_h == 2 * dst_h)
            map->method = AREA_2_TO_1;
        else if (src_w == 3 * dst_w && src_h == 3 * dst_h)
            map->method = AREA_3_TO_1;
        else
            map->method = AREA_WEIGHTED;
        if (map->method != NEAREST && map->method != AREA_WEIGHTED)
            continue;
        unsigned x_step, y_step;
        map->x = make_axis(src_w, dst_w, &map->x_unit, &x_step);
        map->y = make_axis(src_h, dst_h, &map->y_unit, &y_step);
        if (!map->x || !map->y)
            goto fail;
        if (map->method == NEAREST)
            continue;
        if (!s->column_sums) {
            s->column_sums = malloc((size_t)sw * sizeof(*s->column_sums));
            if (!s->column_sums)
                goto fail;
        }
        unsigned area = x_step * y_step;
        map->inverse_area = 1.0 / area;
        // The exact result is floor((sum + area/2) / area) with integer area/2.
        // Centre that integer in its unit interval so a floating-point reciprocal
        // cannot round a boundary down. The source is limited to 2^25 pixels.
        map->rounding = (area / 2) + 0.5;
    }
    if (desktop_vp8_init(&s->vp8, &s->encoder, w, h))
        goto fail;
    return s;
fail:
    scale_close(s);
    return NULL;
}

// Composite into the scaled I420 frame. Chroma samples represent four pixels,
// so transparent neighbours keep their share of the original background.
static void draw_cursor(scaler *s, int x, int y, const uint8_t *rgba, const uint8_t *invert, int cw, int ch, int hx, int hy)
{
    if (!rgba || x < 0 || y < 0 || x >= s->sw || y >= s->sh)
        return;
    int left = x - hx, top = y - hy;
    int x0 = left > 0 ? (left * s->visible_w / s->sw) & ~1 : 0;
    int y0 = top > 0 ? (top * s->visible_h / s->sh) & ~1 : 0;
    int x1 = ((left + cw) * s->visible_w + s->sw - 1) / s->sw;
    int y1 = ((top + ch) * s->visible_h + s->sh - 1) / s->sh;
    for (int row = y0; row < y1 && row < s->visible_h; row += 2) {
        for (int col = x0; col < x1 && col < s->visible_w; col += 2) {
            int alpha = 0, u = 0, v = 0;
            for (int dy = 0; dy < 2; dy++) {
                int cy = (row + dy) * s->sh / s->visible_h - top;
                if (cy < 0 || cy >= ch) continue;
                for (int dx = 0; dx < 2; dx++) {
                    int cx = (col + dx) * s->sw / s->visible_w - left;
                    if (cx < 0 || cx >= cw) continue;
                    const uint8_t *p = rgba + 4 * (cy * cw + cx);
                    if (invert && invert[cy * cw + cx]) {
                        // Limited-range YUV inverse of RGB (255-r, 255-g, 255-b).
                        int px = s->left + col + dx, py = s->top + row + dy;
                        uint8_t *l = s->canvas->planes[0] + py*s->canvas->stride[0] + px;
                        *l = *l > 251 ? 0 : 251 - *l;
                        int cb = s->canvas->planes[1][(py/2)*s->canvas->stride[1] + px/2];
                        int cr = s->canvas->planes[2][(py/2)*s->canvas->stride[2] + px/2];
                        alpha += 255;
                        u += 255 * (cb ? 256 - cb : 255);
                        v += 255 * (cr ? 256 - cr : 255);
                        continue;
                    }
                    int r = p[0], g = p[1], b = p[2], a = p[3];
                    int luma = ((66*r + 129*g + 25*b + 128) >> 8) + 16;
                    uint8_t *l = s->canvas->planes[0] + (s->top+row+dy)*s->canvas->stride[0] + s->left+col+dx;
                    *l = (a*luma + (255-a)*(*l) + 127)/255;
                    alpha += a;
                    u += a * (((-38*r - 74*g + 112*b + 128) >> 8) + 128);
                    v += a * (((112*r - 94*g - 18*b + 128) >> 8) + 128);
                }
            }
            for (int plane = 1; plane <= 2; plane++) {
                uint8_t *c = s->canvas->planes[plane] + ((s->top+row)/2)*s->canvas->stride[plane] + (s->left+col)/2;
                *c = ((plane == 1 ? u : v) + (1020-alpha)*(*c) + 510)/1020;
            }
        }
    }
}

int scale_decode(scaler *s, const uint8_t *data, size_t size)
{
    if (!size)
        return -1;
    if (!(data[0] & 1)) {
        vpx_codec_stream_info_t info = {.sz = sizeof(info)};
        if (vpx_codec_peek_stream_info(vpx_codec_vp8_dx(), data, size, &info) ||
            info.w != (unsigned)s->sw || info.h != (unsigned)s->sh)
            return -1;
    } else if (!s->last)
        return 0;
    if (vpx_codec_decode(&s->decoder, data, size, NULL, 0))
        return -1;
    vpx_codec_iter_t iter = NULL;
    s->last = vpx_codec_get_frame(&s->decoder, &iter);
    return 0;
}

// Horizontally reduce groups of three columns to pairs. The two rows have
// vertical coverage 2:1; the left and right output pixels have coverage 2:1
// and 1:2 respectively across the three source columns.
static void row_3_to_2(const uint8_t *outer, const uint8_t *middle, uint8_t *dst, int w)
{
    for (int x = 0; x < w; x += 2, outer += 3, middle += 3) {
        int left = 2 * outer[0] + middle[0];
        int center = 2 * outer[1] + middle[1];
        int right = 2 * outer[2] + middle[2];
        dst[x] = (uint8_t)((2 * left + center + 4) / 9);
        dst[x + 1] = (uint8_t)((center + 2 * right + 4) / 9);
    }
}

// Average each destination pixel's footprint, including partial source pixels.
static void shrink_plane(const uint8_t *src, int src_stride, int sw,
                         uint8_t *dst, int dst_stride, int w, int h, uint32_t *columns,
                         const struct sampling *map)
{
    if (map->method == AREA_3_TO_2) {
        for (int y = 0; y < h; y += 2) {
            const uint8_t *a = src + (size_t)(y / 2) * 3 * src_stride;
            uint8_t *out = dst + (size_t)y * dst_stride;
            row_3_to_2(a, a + src_stride, out, w);
            row_3_to_2(a + 2 * src_stride, a + src_stride, out + dst_stride, w);
        }
        return;
    }
    if (map->method == AREA_2_TO_1) {
        for (int y = 0; y < h; ++y) {
            uint8_t *out = dst + (size_t)y * dst_stride;
            const uint8_t *a = src + (size_t)(2 * y) * src_stride, *b = a + src_stride;
            for (int x = 0; x < w; ++x, a += 2, b += 2)
                out[x] = (uint8_t)((a[0] + a[1] + b[0] + b[1] + 2) / 4);
        }
        return;
    }
    if (map->method == AREA_3_TO_1) {
        for (int y = 0; y < h; ++y) {
            uint8_t *out = dst + (size_t)y * dst_stride;
            const uint8_t *a = src + (size_t)(3 * y) * src_stride;
            const uint8_t *b = a + src_stride, *c = b + src_stride;
            for (int x = 0; x < w; ++x, a += 3, b += 3, c += 3) {
                int sum = a[0] + a[1] + a[2] + b[0] + b[1] + b[2] + c[0] + c[1] + c[2];
                out[x] = (uint8_t)((sum + 4) / 9);
            }
        }
        return;
    }
    for (int y = 0; y < h; ++y) {
        uint8_t *out = dst + (size_t)y * dst_stride;
        const struct span *rows = &map->y[y];
        const uint8_t *first = src + (size_t)rows->first * src_stride;
        const uint8_t *last = src + (size_t)rows->last * src_stride;
        for (int x = 0; x < sw; ++x)
            columns[x] = first[x] * rows->first_weight + last[x] * rows->last_weight;
        for (int sy = rows->first + 1; sy < rows->last; ++sy) {
            const uint8_t *row = src + (size_t)sy * src_stride;
            for (int x = 0; x < sw; ++x)
                columns[x] += row[x] * map->y_unit;
        }
        for (int x = 0; x < w; ++x) {
            const struct span *cols = &map->x[x];
            int64_t sum = (int64_t)columns[cols->first] * cols->first_weight +
                          (int64_t)columns[cols->last] * cols->last_weight;
            for (int sx = cols->first + 1; sx < cols->last; ++sx)
                sum += (int64_t)columns[sx] * map->x_unit;
            out[x] = (uint8_t)((sum + map->rounding) * map->inverse_area);
        }
    }
}

int scale_frame(scaler *s, int x, int y, const uint8_t *rgba, const uint8_t *invert, int cw, int ch,
                int hx, int hy, const uint8_t **out, size_t *length)
{
    *length = 0;
    if (!s->last)
        return 0;
    if (s->last->fmt != VPX_IMG_FMT_I420 || s->last->d_w != (unsigned)s->sw ||
        s->last->d_h != (unsigned)s->sh)
        return -1;
    for (int plane = 0; plane < 3; plane++) {
        int shift = plane != 0, w = s->visible_w >> shift, h = s->visible_h >> shift;
        int stride = s->canvas->stride[plane], left = s->left >> shift, top = s->top >> shift;
        int sw = (s->sw + shift) >> shift;
        const struct sampling *map = &s->sampling[shift];
        if (map->method != COPY_ROWS && map->method != NEAREST) {
            shrink_plane(s->last->planes[plane], s->last->stride[plane], sw,
                         s->canvas->planes[plane] + top * stride + left, stride,
                         w, h, s->column_sums, map);
            continue;
        }
        for (int row = 0; row < h; row++) {
            uint8_t *dst = s->canvas->planes[plane] + (row + top) * stride + left;
            int sy = map->method == COPY_ROWS ? row : map->y[row].first;
            const uint8_t *src = s->last->planes[plane] + (size_t)sy * s->last->stride[plane];
            if (w == sw)
                memcpy(dst, src, w);
            else if (sw % w == 0) {
                int step = sw / w;
                for (int col = 0; col < w; col++)
                    dst[col] = src[col * step];
            } else
                for (int col = 0; col < w; col++)
                    dst[col] = src[map->x[col].first];
        }
    }
    draw_cursor(s, x, y, rgba, invert, cw, ch, hx, hy);
    if (s->h264.encoder) return s->h264.frame(s->h264.encoder, s->canvas->planes, s->canvas->stride, 0, out, length);
    return desktop_vp8_encode(&s->vp8, &s->encoder, s->canvas, 0, out, length);
}
