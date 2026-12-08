#pragma once

#include <stdio.h>
#include <stdlib.h>

struct desktop_region {
    unsigned x, y, width, height;
};

// Both Windows encoders center the desktop on even I420 sample boundaries.
// Standalone recordings have no desktop metadata and use the whole frame.
static inline struct desktop_region desktop_region(unsigned width, unsigned height, int lcd)
{
    struct desktop_region full = {0, 0, width, height};
    const char *size = lcd ? getenv("LANDESK_LCD_DESKTOP") : NULL;
    unsigned w, h;
    char extra;
    if (!size || sscanf(size, "%4ux%4u%c", &w, &h, &extra) != 2 ||
        !w || !h || w > 8192 || h > 8192)
        return full;
    unsigned vw = width, vh = height;
    if (w * height > width * h)
        vh = (width * h / w) & ~1u;
    else
        vw = (height * w / h) & ~1u;
    if (vw < 2 || vh < 2)
        return full;
    return (struct desktop_region){((width - vw) / 2) & ~1u, ((height - vh) / 2) & ~1u, vw, vh};
}
