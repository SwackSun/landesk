#define _POSIX_C_SOURCE 200809L

#include "framebuffer.h"

#include <errno.h>
#include <fcntl.h>
#include <glob.h>
#include <stdio.h>
#include <string.h>
#include <sys/ioctl.h>
#include <sys/mman.h>
#include <sys/stat.h>
#include <unistd.h>

static int is_lcd(const char *name)
{
    return strstr(name, "st7789") != NULL || strstr(name, "panel-mipi") != NULL;
}

int cpz_display_path(char *path, size_t capacity, int hdmi)
{
    glob_t entries = {0};
    int result = glob("/sys/class/graphics/fb[0-9]*/name", 0, NULL, &entries);
    int failure = result == GLOB_NOSPACE ? ENOMEM : ENODEV;
    if (result == 0) {
        for (size_t i = 0; i < entries.gl_pathc; ++i) {
            const char *entry = entries.gl_pathv[i];
            FILE *name_file = fopen(entry, "r");
            if (!name_file)
                continue;
            char name[128];
            int matches = 0;
            if (fgets(name, sizeof(name), name_file)) {
                name[strcspn(name, "\r\n")] = 0;
                matches = hdmi ? !strcmp(name, "vc4drmfb") : is_lcd(name);
            }
            fclose(name_file);
            if (!matches)
                continue;
            const char *base = entry + strlen("/sys/class/graphics/");
            size_t length = strcspn(base, "/");
            if (length + sizeof("/dev/") > capacity) {
                failure = ENAMETOOLONG;
                break;
            }
            snprintf(path, capacity, "/dev/%.*s", (int)length, base);
            failure = 0;
            break;
        }
    }
    globfree(&entries);
    if (failure) {
        errno = failure;
        return -1;
    }
    return 0;
}

int cpz_pixels_init(struct cpz_pixels *pixels, const struct fb_fix_screeninfo *fixed,
                    const struct fb_var_screeninfo *mode)
{
    if (fixed->type != FB_TYPE_PACKED_PIXELS || fixed->visual != FB_VISUAL_TRUECOLOR ||
        mode->nonstd || mode->grayscale ||
        (mode->bits_per_pixel != 16 && mode->bits_per_pixel != 32)) {
        errno = ENOTSUP;
        return -1;
    }

    const uint32_t pixel_bytes = mode->bits_per_pixel / 8;
    const uint64_t right = (uint64_t)mode->xoffset + mode->xres;
    const uint64_t bottom = (uint64_t)mode->yoffset + mode->yres;
    if (!mode->xres || !mode->yres || ((uint64_t)mode->xres * mode->yres > 1024 * 1024 &&
        (mode->xres != 1920 || mode->yres != 1080)) ||
        right > mode->xres_virtual || bottom > mode->yres_virtual ||
        !fixed->line_length || right * pixel_bytes > fixed->line_length || !fixed->smem_len ||
        bottom - 1 > (fixed->smem_len - 1) / fixed->line_length) {
        errno = EINVAL;
        return -1;
    }

    const uint64_t end = (bottom - 1) * fixed->line_length + right * pixel_bytes;
    if (end > fixed->smem_len) {
        errno = EINVAL;
        return -1;
    }

    const struct fb_bitfield channels[] = {mode->red, mode->green, mode->blue};
    uint32_t occupied = 0;
    for (size_t i = 0; i < 3; ++i) {
        struct fb_bitfield channel = channels[i];
        if (!channel.length || channel.length > 16 || channel.msb_right ||
            channel.offset > mode->bits_per_pixel - channel.length) {
            errno = ENOTSUP;
            return -1;
        }
        const uint32_t mask = ((1U << channel.length) - 1) << channel.offset;
        if (occupied & mask) {
            errno = ENOTSUP;
            return -1;
        }
        occupied |= mask;
    }

    *pixels = (struct cpz_pixels){
        .width = mode->xres,
        .height = mode->yres,
        .pixel_bytes = pixel_bytes,
        .stride = fixed->line_length,
        .start = (size_t)((uint64_t)mode->yoffset * fixed->line_length +
                          (uint64_t)mode->xoffset * pixel_bytes),
        .end = (size_t)end,
        .channels = {mode->red, mode->green, mode->blue},
    };
    return 0;
}

void cpz_pixels_rgb(const struct cpz_pixels *pixels, const uint8_t *image,
                    uint32_t row, uint8_t *rgb)
{
    const uint8_t *src = image + pixels->start + (size_t)row * pixels->stride;
    for (uint32_t x = 0; x < pixels->width; ++x) {
        uint32_t packed;
        if (pixels->pixel_bytes == 2) {
            uint16_t short_pixel;
            memcpy(&short_pixel, src, sizeof(short_pixel));
            packed = short_pixel;
        } else {
            memcpy(&packed, src, sizeof(packed));
        }
        for (size_t i = 0; i < 3; ++i) {
            const struct fb_bitfield channel = pixels->channels[i];
            const uint32_t mask = (1U << channel.length) - 1;
            const uint32_t value = (packed >> channel.offset) & mask;
            *rgb++ = (uint8_t)((value * 255 + mask / 2) / mask);
        }
        src += pixels->pixel_bytes;
    }
}

static int open_framebuffer(struct cpz_framebuffer *fb, const char *device, int writable)
{
    if (device) {
        if (strlen(device) >= sizeof(fb->path)) {
            errno = ENAMETOOLONG;
            return -1;
        }
        strcpy(fb->path, device);
    } else if (cpz_display_path(fb->path, sizeof(fb->path), 0) == -1) {
        return -1;
    }

    int fd = open(fb->path, (writable ? O_RDWR : O_RDONLY) | O_CLOEXEC | O_NOFOLLOW | O_NONBLOCK);
    if (fd == -1)
        return -1;
    struct stat info;
    struct fb_fix_screeninfo fixed;
    struct fb_var_screeninfo mode;
    if (fstat(fd, &info) == -1)
        goto error;
    if (!S_ISCHR(info.st_mode)) {
        errno = ENODEV;
        goto error;
    }
    if (ioctl(fd, FBIOGET_FSCREENINFO, &fixed) == -1 ||
        ioctl(fd, FBIOGET_VSCREENINFO, &mode) == -1 ||
        cpz_pixels_init(&fb->pixels, &fixed, &mode) == -1)
        goto error;

    int protection = writable ? PROT_READ | PROT_WRITE : PROT_READ;
    void *mapping = mmap(NULL, fb->pixels.end, protection, MAP_SHARED, fd, 0);
    if (mapping == MAP_FAILED)
        goto error;
    memcpy(fb->driver, fixed.id, sizeof(fixed.id));
    fb->driver[sizeof(fixed.id)] = '\0';
    fb->mapping = mapping;
    close(fd);
    return 0;

error:
    {
        int saved = errno;
        close(fd);
        errno = saved;
        return -1;
    }
}

int cpz_framebuffer_open(struct cpz_framebuffer *fb, const char *device)
{
    return open_framebuffer(fb, device, 0);
}

int cpz_framebuffer_open_display(struct cpz_framebuffer *fb, const char *device)
{
    return open_framebuffer(fb, device, 1);
}

void cpz_framebuffer_close(struct cpz_framebuffer *fb)
{
    munmap((void *)fb->mapping, fb->pixels.end);
}
