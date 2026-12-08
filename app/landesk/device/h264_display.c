/* Run in a child of cpz-display. The parent owns and restores the console and CRTC. */
#include "framebuffer.h"
#include "desktop_region.h"
#include <drm.h>
#include <drm_fourcc.h>
#include <linux/videodev2.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <poll.h>
#include <errno.h>
#include <fcntl.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>

enum {
    WIDTH = 1920,
    HEIGHT = 1080,
    OUT = V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE,
    CAP = V4L2_BUF_TYPE_VIDEO_CAPTURE_MPLANE,
    MAX_SLOTS = 16
};
struct slot {
    uint8_t *data;
    unsigned bytes, fb;
};
struct decoder {
    int fd, drm;
    unsigned stride, rows, count[2];
    struct slot slots[2][MAX_SLOTS];
};

static void failed(const char *what)
{
    perror(what);
    _exit(1);
}
static void control(int fd, unsigned long op, void *arg, const char *name)
{
    int rc;
    do
        rc = ioctl(fd, op, arg);
    while (rc < 0 && errno == EINTR);
    if (rc < 0)
        failed(name);
}
static void queue(struct decoder *d, unsigned type, unsigned index, unsigned bytes)
{
    struct v4l2_plane plane = {.length = d->slots[type == CAP][index].bytes, .bytesused = bytes};
    struct v4l2_buffer b = {
        .type = type, .index = index, .memory = V4L2_MEMORY_MMAP, .length = 1, .m.planes = &plane};
    control(d->fd, VIDIOC_QBUF, &b, "queue video buffer");
}
static int dequeue(struct decoder *d, unsigned type, unsigned *bytes)
{
    struct v4l2_plane plane = {0};
    struct v4l2_buffer b = {.type = type, .memory = V4L2_MEMORY_MMAP, .length = 1, .m.planes = &plane};
    if (ioctl(d->fd, VIDIOC_DQBUF, &b) < 0) {
        if (errno == EAGAIN)
            return -1;
        failed("dequeue video buffer");
    }
    if (b.index >= d->count[type == CAP] || (b.flags & V4L2_BUF_FLAG_ERROR))
        _exit(1);
    *bytes = plane.bytesused;
    return b.index;
}
static unsigned import_frame(struct decoder *d, unsigned index)
{
    struct v4l2_exportbuffer exp = {.type = CAP, .index = index, .flags = O_CLOEXEC};
    control(d->fd, VIDIOC_EXPBUF, &exp, "export NV12");
    struct drm_prime_handle prime = {.fd = exp.fd};
    control(d->drm, DRM_IOCTL_PRIME_FD_TO_HANDLE, &prime, "import NV12");
    close(exp.fd);
    struct drm_mode_fb_cmd2 fb = {.width = WIDTH,
                                  .height = HEIGHT,
                                  .pixel_format = DRM_FORMAT_NV12,
                                  .handles = {prime.handle, prime.handle},
                                  .pitches = {d->stride, d->stride},
                                  .offsets = {0, d->stride * d->rows}};
    control(d->drm, DRM_IOCTL_MODE_ADDFB2, &fb, "NV12 scanout framebuffer");
    return fb.fb_id;
}
static void buffers(struct decoder *d, unsigned type, unsigned count)
{
    unsigned capture = type == CAP, format = capture ? V4L2_PIX_FMT_NV12 : V4L2_PIX_FMT_H264;
    struct v4l2_format f = {.type = type};
    f.fmt.pix_mp.width = WIDTH;
    f.fmt.pix_mp.height = HEIGHT;
    f.fmt.pix_mp.field = V4L2_FIELD_NONE;
    f.fmt.pix_mp.pixelformat = format;
    if (!capture)
        f.fmt.pix_mp.plane_fmt[0].sizeimage = 1024 * 1024;
    control(d->fd, VIDIOC_S_FMT, &f, "configure H.264 decoder");
    if (f.fmt.pix_mp.pixelformat != format || f.fmt.pix_mp.num_planes != 1)
        _exit(1);
    if (capture) {
        d->stride = f.fmt.pix_mp.plane_fmt[0].bytesperline;
        d->rows = f.fmt.pix_mp.height;
        if (d->stride < WIDTH || d->stride > 4096 || d->rows < HEIGHT || d->rows > 1088)
            _exit(1);
    }
    struct v4l2_requestbuffers r = {.type = type, .count = count, .memory = V4L2_MEMORY_MMAP};
    control(d->fd, VIDIOC_REQBUFS, &r, "allocate video buffers");
    if (r.count < count || r.count > MAX_SLOTS)
        _exit(1);
    d->count[capture] = r.count;
    for (unsigned i = 0; i < r.count; i++) {
        struct v4l2_plane plane = {0};
        struct v4l2_buffer b = {
            .type = type, .index = i, .memory = V4L2_MEMORY_MMAP, .length = 1, .m.planes = &plane};
        control(d->fd, VIDIOC_QUERYBUF, &b, "query video buffer");
        struct slot *s = &d->slots[capture][i];
        s->bytes = plane.length;
        if (capture && s->bytes < d->stride * d->rows * 3 / 2)
            _exit(1);
        if (capture && d->drm >= 0)
            s->fb = import_frame(d, i);
        else {
            s->data = mmap(NULL, s->bytes, PROT_READ | PROT_WRITE, MAP_SHARED, d->fd, plane.m.mem_offset);
            if (s->data == MAP_FAILED)
                failed("map video buffer");
        }
        if (capture)
            queue(d, CAP, i, 0);
    }
}

/* Hot-unplug can move the same 1080p stream onto the LCD or a 720p display. */
static unsigned clip(int n) { return n < 0 ? 0 : n > 65280 ? 255 : (unsigned)n >> 8; }
static void scaled_frame(struct decoder *d, struct cpz_framebuffer *fb, uint8_t *yuv, struct desktop_region region)
{
    struct cpz_pixels *p = &fb->pixels;
    uint8_t *uv = yuv + d->rows * d->stride;
    for (unsigned y = 0; y < p->height; y++) {
        unsigned sy = region.y + y * (region.height - 1) / (p->height - 1);
        uint8_t *dst = fb->mapping + p->start + y * p->stride;
        for (unsigned x = 0; x < p->width; x++, dst += p->pixel_bytes) {
            unsigned sx = region.x + x * (region.width - 1) / (p->width - 1);
            unsigned chroma = (sy / 2) * d->stride + (sx & ~1u);
            int l = 298 * (yuv[sy * d->stride + sx] - 16) + 128, u = uv[chroma] - 128,
                v = uv[chroma + 1] - 128;
            unsigned rgb[] = {clip(l + 409 * v), clip(l - 100 * u - 208 * v), clip(l + 516 * u)}, packed = 0;
            for (int c = 0; c < 3; c++)
                packed |= ((rgb[c] * ((1u << p->channels[c].length) - 1) + 127) / 255)
                          << p->channels[c].offset;
            memcpy(dst, &packed, p->pixel_bytes);
        }
    }
}

static void present(int drm, struct drm_mode_crtc *crtc, unsigned fb, int first)
{
    if (first) {
        crtc->fb_id = fb;
        control(drm, DRM_IOCTL_MODE_SETCRTC, crtc, "set NV12 scanout");
    } else {
        struct drm_mode_crtc_page_flip flip = {
            .crtc_id = crtc->crtc_id, .fb_id = fb, .flags = DRM_MODE_PAGE_FLIP_EVENT};
        control(drm, DRM_IOCTL_MODE_PAGE_FLIP, &flip, "flip NV12 framebuffer");
        struct pollfd event = {.fd = drm, .events = POLLIN};
        if (poll(&event, 1, 1000) <= 0)
            failed("wait for HDMI vblank");
        struct drm_event_vblank ack;
        if (read(drm, &ack, sizeof(ack)) != sizeof(ack) || ack.base.type != DRM_EVENT_FLIP_COMPLETE)
            _exit(1);
    }
}

int h264_play(const char *profile, const char *path, int drm, struct drm_mode_crtc crtc)
{
    struct decoder d = {.fd = open("/dev/video10", O_RDWR | O_NONBLOCK), .drm = drm};
    if (d.fd < 0)
        failed("open H.264 decoder");
    int direct = !strcmp(profile, "hdmi1080");
    struct desktop_region region = desktop_region(WIDTH, HEIGHT, !strcmp(profile, "lcd"));
    struct cpz_framebuffer fb = {0};
    if (!direct) {
        d.drm = -1;
        if (cpz_framebuffer_open_display(&fb, path) < 0)
            failed(path);
        unsigned width = !strcmp(profile, "lcd") ? 320 : 1280;
        unsigned height = !strcmp(profile, "lcd") ? 170 : 720;
        if (fb.pixels.width != width || fb.pixels.height != height) {
            fprintf(stderr, "Expected %ux%u framebuffer for %s\n", width, height, profile);
            return 1;
        }
        memset(fb.mapping + fb.pixels.start, 0, fb.pixels.end - fb.pixels.start);
    }
    buffers(&d, OUT, 4);
    buffers(&d, CAP, 6);
    int capture = CAP, output = OUT, started = 0, displayed = -1;
    control(d.fd, VIDIOC_STREAMON, &capture, "start capture");
    unsigned freebits = (1u << d.count[0]) - 1, used = 0, length = 0, header_used = 0;
    uint8_t header[12];
    int slot = -1;
    for (;;) {
        if (slot < 0 && freebits) {
            slot = __builtin_ctz(freebits);
            freebits &= ~(1u << slot);
        }
        struct pollfd fds[] = {
            {.fd = slot >= 0 ? STDIN_FILENO : -1, .events = POLLIN},
            {.fd = started ? d.fd : -1, .events = POLLIN | (freebits || slot >= 0 ? 0 : POLLOUT)}};
        if (poll(fds, 2, -1) < 0) {
            if (errno == EINTR)
                continue;
            failed("poll decoder");
        }
        if (started) {
            unsigned bytes;
            int i;
            while ((i = dequeue(&d, OUT, &bytes)) >= 0)
                freebits |= 1u << i;
            int latest = -1;
            while ((i = dequeue(&d, CAP, &bytes)) >= 0) {
                if (bytes < d.stride * d.rows * 3 / 2)
                    return 1;
                // The decoder has already consumed the reference picture. If several
                // frames finished during one vblank, scan out only the newest one.
                if (latest >= 0)
                    queue(&d, CAP, latest, 0);
                latest = i;
            }
            if (latest >= 0) {
                i = latest;
                if (direct) {
                    present(d.drm, &crtc, d.slots[1][i].fb, displayed < 0);
                    if (displayed >= 0)
                        queue(&d, CAP, displayed, 0);
                } else {
                    scaled_frame(&d, &fb, d.slots[1][i].data, region);
                    queue(&d, CAP, i, 0);
                }
                displayed = i;
            }
        }
        if (!(fds[0].revents & (POLLIN | POLLHUP)))
            continue;
        int framing = header_used < sizeof(header);
        uint8_t *dst = framing ? header + header_used : d.slots[0][slot].data + used;
        size_t want = framing ? sizeof(header) - header_used : length - used;
        ssize_t n = read(STDIN_FILENO, dst, want);
        if (n < 0) {
            if (errno == EINTR)
                continue;
            failed("read video packet");
        }
        if (n == 0)
            return displayed >= 0 && !used && !header_used ? 0 : 1;
        if (framing) {
            header_used += n;
            if (header_used == sizeof(header)) {
                memcpy(&length, header, sizeof(length)); /* Zero is little endian. */
                if (!length || length > d.slots[0][slot].bytes)
                    return 1;
            }
        } else {
            used += n;
            if (used == length) {
                queue(&d, OUT, slot, length);
                if (!started) {
                    control(d.fd, VIDIOC_STREAMON, &output, "start H.264");
                    started = 1;
                }
                slot = -1;
                used = header_used = 0;
            }
        }
    }
}
