// Temporarily own the selected Zero display for one foreground session.
#define _GNU_SOURCE
#if __has_include(<drm/drm.h>)
#include <drm/drm.h>
#else
#include <drm.h>
#endif
#include <errno.h>
#include <fcntl.h>
#include <glob.h>
#include <limits.h>
#include <linux/fb.h>
#include "framebuffer.h"
#include <linux/videodev2.h>
int h264_play(const char *, const char *, int, struct drm_mode_crtc);
#include <linux/kd.h>
#include <linux/vt.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/wait.h>
#include <unistd.h>

struct hdmi {
    int fd;
    uint32_t connector;
    struct drm_mode_crtc original;
    struct drm_mode_modeinfo mode;
};

static int hdmi_modes(struct hdmi *hdmi, int width, int height)
{
    uint32_t ids[32];
    struct drm_mode_card_res res = {.connector_id_ptr = (uintptr_t)ids, .count_connectors = 32};
    if (ioctl(hdmi->fd, DRM_IOCTL_MODE_GETRESOURCES, &res) < 0 || res.count_connectors > 32)
        return -1;
    for (unsigned i = 0; i < res.count_connectors; ++i) {
        struct drm_mode_modeinfo modes[256];
        struct drm_mode_get_connector c = {
            .connector_id = ids[i], .count_modes = 256, .modes_ptr = (uintptr_t)modes};
        if (ioctl(hdmi->fd, DRM_IOCTL_MODE_GETCONNECTOR, &c) < 0)
            return -1;
        if (c.connection != 1 || c.connector_type != DRM_MODE_CONNECTOR_HDMIA || !c.encoder_id)
            continue;
        if (hdmi->connector || c.count_modes > 256)
            return -1;
        hdmi->connector = ids[i];
        struct drm_mode_get_encoder enc = {.encoder_id = c.encoder_id};
        if (ioctl(hdmi->fd, DRM_IOCTL_MODE_GETENCODER, &enc) < 0)
            return -1;
        hdmi->original.crtc_id = enc.crtc_id;
        if (ioctl(hdmi->fd, DRM_IOCTL_MODE_GETCRTC, &hdmi->original) < 0 || !hdmi->original.mode_valid ||
            !hdmi->original.fb_id)
            return -1;
        for (unsigned n = 0; n < c.count_modes; ++n) {
            struct drm_mode_modeinfo *m = &modes[n];
            if (m->hdisplay == width && m->vdisplay == height && !(m->flags & DRM_MODE_FLAG_INTERLACE) &&
                (!hdmi->mode.clock || m->vrefresh > hdmi->mode.vrefresh))
                hdmi->mode = *m;
        }
    }
    return hdmi->mode.clock ? 0 : -1;
}

static int set_crtc(struct hdmi *hdmi, int restore)
{
    struct drm_mode_crtc crtc = hdmi->original;
    crtc.count_connectors = 1;
    crtc.set_connectors_ptr = (uintptr_t)&hdmi->connector;
    if (!restore) {
        crtc.x = crtc.y = 0;
        crtc.mode = hdmi->mode;
    }
    return ioctl(hdmi->fd, DRM_IOCTL_MODE_SETCRTC, &crtc);
}

static volatile sig_atomic_t stopping;

// fbcon can repaint the cursor or tmux over video on either display.
// Bind to the numbered VT so cleanup restores the same console even after a VT switch.
static int active_console(void)
{
    struct vt_stat state;
    int control = open("/dev/tty0", O_RDONLY | O_NOCTTY | O_CLOEXEC);
    if (control < 0)
        return -1;
    int status = ioctl(control, VT_GETSTATE, &state);
    close(control);
    if (status < 0)
        return -1;
    char path[32];
    snprintf(path, sizeof(path), "/dev/tty%u", (unsigned)state.v_active);
    return open(path, O_RDWR | O_NOCTTY | O_CLOEXEC);
}
static void stop(int sig) { stopping = sig; }

static int show(const char *profile, const char *fb, const char *stream, struct hdmi *hdmi)
{
    char path[PATH_MAX];
    ssize_t n = readlink("/proc/self/exe", path, sizeof(path) - 1);
    if (n < 1 || n >= (ssize_t)sizeof(path) - 1)
        return 1;
    path[n] = 0;
    char *name = strrchr(path, '/');
    if (!name || (size_t)(name - path) + sizeof("/rustdesk-cpz-play-1080") > sizeof(path))
        return 1;
    int current_player = !strcmp(profile, "lcd") || (stream && !strcmp(stream, "hdmi1080"));
    strcpy(name, current_player ? "/rustdesk-cpz-play-1080" : "/rustdesk-cpz-play");
    pid_t child = fork();
    if (child < 0)
        return 1;
    if (!child) {
        if (stream && !strcmp(stream, "h264")) {
            signal(SIGTERM,SIG_DFL); signal(SIGHUP,SIG_DFL); signal(SIGINT,SIG_DFL);
            struct drm_mode_crtc crtc=hdmi->original;
            crtc.count_connectors=1;
            crtc.set_connectors_ptr=(uintptr_t)&hdmi->connector;
            crtc.x=crtc.y=0;
            crtc.mode=hdmi->mode;
            _exit(h264_play(profile,fb,hdmi->fd,crtc));
        }
        execl(path, path, profile, fb, stream, (char *)NULL);
        _exit(127);
    }
    int status;
    for (;;) {
        if (stopping)
            kill(child, SIGTERM);
        if (waitpid(child, &status, 0) == child)
            break;
        if (errno != EINTR)
            return 1;
    }
    return WIFEXITED(status) ? WEXITSTATUS(status) : 1;
}

int main(int argc, char **argv)
{
    if (argc==2 && !strcmp(argv[1],"--probe-h264")) {
        int fd=open("/dev/video10",O_RDWR|O_NONBLOCK);
        if (fd<0) return 1;
        struct v4l2_fmtdesc f={.type=V4L2_BUF_TYPE_VIDEO_OUTPUT_MPLANE};
        while (ioctl(fd,VIDIOC_ENUM_FMT,&f)==0) {
            if (f.pixelformat==V4L2_PIX_FMT_H264) { close(fd); return 0; }
            f.index++;
        }
        close(fd); return 1;
    }
    if ((argc != 2 && argc != 3) || (argc == 3 && strcmp(argv[2], "hdmi1080") && strcmp(argv[2], "h264") &&
                                     strcmp(argv[2], "hdmi") && strcmp(argv[2], "lcd")) ||
        (strcmp(argv[1], "lcd") && strcmp(argv[1], "hdmi") && strcmp(argv[1], "hdmi1080")))
        return 2;
    int external = strcmp(argv[1], "lcd") != 0;
    int full_hd = !strcmp(argv[1], "hdmi1080");
    int width = full_hd ? 1920 : 1280, height = full_hd ? 1080 : 720;
    char path[64];
    if (cpz_display_path(path, sizeof(path), external) < 0) {
        fprintf(stderr, "Cannot locate %s framebuffer: %s\n", argv[1], strerror(errno));
        return 1;
    }
    int fb = open(path, O_RDWR | O_CLOEXEC);
    struct fb_var_screeninfo original;
    struct fb_fix_screeninfo fix;
    if (fb < 0 || ioctl(fb, FBIOGET_VSCREENINFO, &original) < 0 ||
        ioctl(fb, FBIOGET_FSCREENINFO, &fix) < 0) {
        perror(path);
        return 1;
    }
    fprintf(stderr, "Display %s uses %s (%.*s, %ux%u)\n", argv[1], path,
            (int)sizeof(fix.id), fix.id, original.xres, original.yres);
    size_t length = (size_t)fix.line_length * original.yres_virtual;
    if (!length || length > fix.smem_len || length > 64 * 1024 * 1024 ||
        (external && strncmp(fix.id, "vc4drmfb", sizeof(fix.id))))
        return 1;
    struct hdmi hdmi = {.fd = -1};
    if (external) {
        char pattern[128];
        snprintf(pattern, sizeof(pattern), "/sys/class/graphics/%s/device/drm/card[0-9]*", strrchr(path, '/') + 1);
        glob_t cards = {0};
        if (glob(pattern, 0, NULL, &cards) == 0) {
            for (size_t i = 0; i < cards.gl_pathc; ++i) {
                const char *card = strrchr(cards.gl_pathv[i], '/') + 1;
                if (card[4 + strspn(card + 4, "0123456789")] != '\0')
                    continue;
                char node[64];
                snprintf(node, sizeof(node), "/dev/dri/%s", card);
                hdmi = (struct hdmi){.fd = open(node, O_RDWR | O_CLOEXEC)};
                if (hdmi.fd >= 0 && hdmi_modes(&hdmi, width, height) == 0)
                    break;
                if (hdmi.fd >= 0)
                    close(hdmi.fd);
                hdmi.fd = -1;
            }
        }
        globfree(&cards);
        if (hdmi.fd < 0) {
            fprintf(stderr, "HDMI mode %dx%d is unavailable.\n", width, height);
            return 1;
        }
    }
    uint8_t *image = mmap(NULL, length, PROT_READ | PROT_WRITE, MAP_SHARED, fb, 0);
    uint8_t *saved = malloc(length);
    if (image == MAP_FAILED || !saved)
        return 1;
    memcpy(saved, image, length);
    struct sigaction action = {.sa_handler = stop};
    sigemptyset(&action.sa_mask);
    sigaction(SIGTERM, &action, NULL);
    sigaction(SIGHUP, &action, NULL);
    sigaction(SIGINT, &action, NULL);
    int result = 1, resized = 0, switched = 0;
    int console = active_console(), previous, restore_text = 0;
    if (console < 0 || ioctl(console, KDGETMODE, &previous) < 0 ||
        (previous == KD_TEXT && ioctl(console, KDSETMODE, KD_GRAPHICS) < 0)) {
        perror("display console graphics mode");
        goto restore;
    }
    restore_text = previous == KD_TEXT;
    fprintf(stderr, "Video owns %s on %s\n", argv[1], ttyname(console));
    if (external) {
        struct fb_var_screeninfo next = original;
        next.xres = width;
        if (next.xres_virtual < next.xres) next.xres_virtual = next.xres;
        next.yres = height;
        if (next.yres_virtual < next.yres) next.yres_virtual = next.yres;
        next.xoffset = next.yoffset = 0;
        next.activate = FB_ACTIVATE_NOW;
        if (ioctl(fb, FBIOPUT_VSCREENINFO, &next) < 0) {
            perror("HDMI framebuffer");
            goto restore;
        }
        resized = 1;
        if (set_crtc(&hdmi, 0) < 0) {
            perror("HDMI mode");
            goto restore;
        }
        switched = 1;
    }
    if (!stopping)
        result = show(argv[1], path, argc == 3 ? argv[2] : NULL, &hdmi);
restore:
    if (switched && set_crtc(&hdmi, 1) < 0) {
        perror("restore HDMI timing");
        result = 1;
    }
    if (resized && ioctl(fb, FBIOPUT_VSCREENINFO, &original) < 0) {
        perror("restore framebuffer");
        result = 1;
    }
    memcpy(image, saved, length);
    if (restore_text && ioctl(console, KDSETMODE, KD_TEXT) < 0) {
        perror("restore text console");
        result = 1;
    }
    if (console >= 0)
        close(console);
    free(saved);
    munmap(image, length);
    if (hdmi.fd >= 0)
        close(hdmi.fd);
    close(fb);
    return result;
}
