#pragma once

#include <linux/fb.h>
#include <stddef.h>
#include <stdint.h>

struct cpz_pixels {
    uint32_t width;
    uint32_t height;
    uint32_t pixel_bytes;
    uint32_t stride;
    size_t start;
    size_t end;
    struct fb_bitfield channels[3];
};

struct cpz_framebuffer {
    struct cpz_pixels pixels;
    uint8_t *mapping;
    char path[64];
    char driver[17];
};

int cpz_display_path(char *path, size_t capacity, int hdmi);
int cpz_pixels_init(struct cpz_pixels *pixels, const struct fb_fix_screeninfo *fixed,
                    const struct fb_var_screeninfo *mode);
void cpz_pixels_rgb(const struct cpz_pixels *pixels, const uint8_t *image,
                    uint32_t row, uint8_t *rgb);
int cpz_framebuffer_open(struct cpz_framebuffer *fb, const char *device);
int cpz_framebuffer_open_display(struct cpz_framebuffer *fb, const char *device);
void cpz_framebuffer_close(struct cpz_framebuffer *fb);
