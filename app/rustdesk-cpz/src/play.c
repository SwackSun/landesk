// Decode VP8 at the selected Zero display size. The IVF reader also accepts live pipes.
#define _POSIX_C_SOURCE 200809L
#include "framebuffer.h"
#include "desktop_region.h"

#include <errno.h>
#include <stdbool.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/stat.h>
#include <time.h>
#include <unistd.h>
#include <vpx/vp8dx.h>
#include <vpx/vpx_decoder.h>

struct display_mode {
    unsigned stream_width, stream_height;
    unsigned width, height;
};

enum { MAX_WIDTH = 1920 };

static const struct display_mode lcd = {640, 360, 320, 170};
static const struct display_mode hdmi = {1280, 720, 1280, 720};

static const struct display_mode hdmi1080 = {1920, 1080, 1920, 1080};

#ifdef __aarch64__
#include "hdmi_rgb565.h"
#endif

static uint32_t le32(const uint8_t *p)
{
    return p[0] | (uint32_t)p[1] << 8 | (uint32_t)p[2] << 16 | (uint32_t)p[3] << 24;
}

static uint8_t channel(int value)
{
    if (value <= 0)
        return 0;
    if (value >= 255 * 256)
        return 255;
    return (uint8_t)(value / 256);
}

static void render_rgb(const vpx_image_t *image, const struct display_mode *mode,
                       struct desktop_region region, const unsigned *source_x, uint8_t *rgb)
{
    for (unsigned y = 0; y < mode->height; ++y) {
        unsigned sy = region.y + y * (region.height - 1) / (mode->height - 1);
        const uint8_t *luma = image->planes[0] + sy * image->stride[0];
        const uint8_t *u = image->planes[1] + (sy / 2) * image->stride[1];
        const uint8_t *v = image->planes[2] + (sy / 2) * image->stride[2];
        uint8_t *pixel = rgb + y * mode->width * 3;
        for (unsigned x = 0; x < mode->width; ++x) {
            unsigned sx = source_x[x];
            int light = 298 * (luma[sx] - 16) + 128;
            int cb = u[sx / 2] - 128, cr = v[sx / 2] - 128;
            *pixel++ = channel(light + 409 * cr);
            *pixel++ = channel(light - 100 * cb - 208 * cr);
            *pixel++ = channel(light + 516 * cb);
        }
    }
}

static int present(const struct display_mode *mode, const struct cpz_framebuffer *fb,
                   const uint8_t *rgb, uint32_t colors[3][256])
{
    if (!fb) {
        size_t bytes = (size_t)mode->width * mode->height * 3;
        return printf("P6\n%u %u\n255\n", mode->width, mode->height) >= 0 &&
               fwrite(rgb, 1, bytes, stdout) == bytes && fflush(stdout) == 0;
    }
    const struct cpz_pixels *pixels = &fb->pixels;
    // Pack into cached RAM first. Small stores directly into the HDMI framebuffer
    // are expensive on the Zero. Copy each visible row in a single burst.
    union {
        uint16_t narrow[MAX_WIDTH];
        uint32_t wide[MAX_WIDTH];
    } row;
    size_t bytes = mode->width * pixels->pixel_bytes;
    for (unsigned y = 0; y < mode->height; ++y) {
        if (pixels->pixel_bytes == 2) {
            for (unsigned x = 0; x < mode->width; ++x, rgb += 3)
                row.narrow[x] = (uint16_t)(colors[0][rgb[0]] | colors[1][rgb[1]] | colors[2][rgb[2]]);
        } else {
            for (unsigned x = 0; x < mode->width; ++x, rgb += 3)
                row.wide[x] = colors[0][rgb[0]] | colors[1][rgb[1]] | colors[2][rgb[2]];
        }
        memcpy(fb->mapping + pixels->start + y * pixels->stride, &row, bytes);
    }
    return 1;
}

static int play(const struct display_mode *mode, const struct cpz_framebuffer *fb)
{
    uint8_t header[32];
    if (fread(header, 1, sizeof(header), stdin) != sizeof(header) ||
        memcmp(header, "DKIF\0\0\x20\0VP80", 12) != 0 ||
        (le32(header + 12) & 0xffff) != mode->stream_width ||
        (le32(header + 12) >> 16) != mode->stream_height) {
        fputs("Expected a VP8 IVF stream matching the selected display profile\n", stderr);
        return 1;
    }
    const uint32_t rate = le32(header + 16), time_scale = le32(header + 20);
    if (!rate || !time_scale) {
        fputs("Invalid IVF time base\n", stderr);
        return 1;
    }
    // Capture produces constant-rate IVF. Pace local recordings; live pipes already
    // arrive at capture speed and diagnostics should run as fast as decoding allows.
    struct stat input;
    bool pace = fb && fstat(STDIN_FILENO, &input) == 0 && S_ISREG(input.st_mode);
    uint64_t interval = 1000000000ULL * time_scale / rate;
    if (pace && (interval == 0 || interval > 1000000000ULL)) {
        fputs("Unsupported recording frame rate\n", stderr);
        return 1;
    }
    struct timespec next = {0};
    vpx_codec_ctx_t codec;
    vpx_codec_dec_cfg_t config = {.threads = 2};
    if (vpx_codec_dec_init(&codec, vpx_codec_vp8_dx(), &config, 0) != VPX_CODEC_OK) {
        fputs("Cannot initialize VP8 decoder\n", stderr);
        return 1;
    }
    unsigned source_x[MAX_WIDTH];
    struct desktop_region region = desktop_region(mode->stream_width, mode->stream_height, mode->width == lcd.width);
    for (unsigned x = 0; x < mode->width; ++x)
        source_x[x] = region.x + x * (region.width - 1) / (mode->width - 1);
    uint32_t colors[3][256] = {{0}};
    if (fb) {
        for (unsigned c = 0; c < 3; ++c) {
            const struct fb_bitfield field = fb->pixels.channels[c];
            for (unsigned i = 0; i < 256; ++i)
                colors[c][i] = ((i * ((1u << field.length) - 1) + 127) / 255) << field.offset;
        }
    }
    // The input side bounds each frame before allocation or decode.
    const size_t max_packet = 4 * 1024 * 1024;
    uint8_t *packet = malloc(max_packet);
    uint8_t *rgb = calloc((size_t)mode->width * mode->height, 3);
    bool displayed = false, success = false;
    while (packet && rgb) {
        size_t count = fread(header, 1, 12, stdin);
        if (count == 0 && feof(stdin) && !ferror(stdin)) {
            success = displayed;
            break;
        }
        if (count != 12)
            break;
        uint32_t size = le32(header);
        if (!size || size > max_packet || fread(packet, 1, size, stdin) != size)
            break;
        if (!(packet[0] & 1)) {
            vpx_codec_stream_info_t info = {.sz = sizeof(info)};
            if (vpx_codec_peek_stream_info(vpx_codec_vp8_dx(), packet, size, &info) ||
                info.w != mode->stream_width || info.h != mode->stream_height)
                break;
        }
        if (vpx_codec_decode(&codec, packet, size, NULL, 0) != VPX_CODEC_OK)
            break;
        vpx_codec_iter_t iterator = NULL;
        vpx_image_t *frame = vpx_codec_get_frame(&codec, &iterator);
        if (!frame)
            continue; // Invisible reference frame.
        if (frame->d_w != mode->stream_width || frame->d_h != mode->stream_height ||
            frame->fmt != VPX_IMG_FMT_I420)
            break;
        if (pace) {
            if (displayed) {
                int status;
                do {
                    status = clock_nanosleep(CLOCK_MONOTONIC, TIMER_ABSTIME, &next, NULL);
                } while (status == EINTR);
                if (status)
                    break;
            }
            if (clock_gettime(CLOCK_MONOTONIC, &next) < 0)
                break;
            next.tv_nsec += (long)interval;
            next.tv_sec += next.tv_nsec / 1000000000;
            next.tv_nsec %= 1000000000;
        }
#ifdef __aarch64__
        if (fb && mode == &hdmi1080 && fb->pixels.pixel_bytes == 2 &&
            fb->pixels.channels[0].offset == 11 && fb->pixels.channels[0].length == 5 &&
            fb->pixels.channels[1].offset == 5 && fb->pixels.channels[1].length == 6 &&
            fb->pixels.channels[2].offset == 0 && fb->pixels.channels[2].length == 5) {
            render_rgb565(frame, fb);
            displayed = true;
            continue;
        }
#endif
        render_rgb(frame, mode, region, source_x, rgb);
        if (!present(mode, fb, rgb, colors))
            break;
        displayed = true;
    }
    free(rgb);
    free(packet);
    vpx_codec_destroy(&codec);
    if (!success)
        fputs("Incomplete VP8 stream, invalid frame, or display write failure\n", stderr);
    return success ? 0 : 1;
}

static const struct display_mode *profile(const char *name)
{
    if (!strcmp(name, "lcd")) return &lcd;
    if (!strcmp(name, "hdmi")) return &hdmi;
    if (!strcmp(name, "hdmi1080")) return &hdmi1080;
    return NULL;
}

int main(int argc, char **argv)
{
    const struct display_mode *mode = argc >= 2 ? profile(argv[1]) : NULL;
    const struct display_mode *stream = argc == 4 ? profile(argv[3]) : mode;
    if (!mode || !stream || argc > 4 || (mode != &lcd && argc < 3)) {
        fputs("Usage: rustdesk-cpz-play OUTPUT [FRAMEBUFFER|--ppm [STREAM]] < video.ivf\n"
              "Profiles: lcd, hdmi, hdmi1080\n", stderr);
        return 2;
    }
    struct display_mode scaled;
    if (mode != stream) {
        scaled = *mode;
        scaled.stream_width = stream->stream_width;
        scaled.stream_height = stream->stream_height;
        mode = &scaled;
    }
    if (argc >= 3 && strcmp(argv[2], "--ppm") == 0)
        return play(mode, NULL);
    struct cpz_framebuffer fb = {0};
    if (cpz_framebuffer_open_display(&fb, argc >= 3 ? argv[2] : NULL) < 0) {
        perror("Cannot open output framebuffer");
        return 1;
    }
    int result = 1;
    if (fb.pixels.width == mode->width && fb.pixels.height == mode->height)
        result = play(mode, &fb);
    else
        fprintf(stderr, "Framebuffer %s is %ux%u; select a %ux%u output\n",
                fb.path, fb.pixels.width, fb.pixels.height, mode->width, mode->height);
    cpz_framebuffer_close(&fb);
    return result;
}
