#ifndef LANDESK_DESKTOP_H264_H
#define LANDESK_DESKTOP_H264_H
#include <stddef.h>
#include <stdint.h>
#include <vpx/vpx_image.h>

/* Keep VP8 available on editions of Windows without Media Foundation. */
struct desktop_h264 {
    void *module, *encoder;
    void (*close)(void *);
    int (*frame)(void *, unsigned char *const *, const int *, int, const unsigned char **, size_t *);
    int (*rate)(void *, unsigned);
};
#if defined(_WIN32) && defined(LANDESK_MEDIA_FOUNDATION)
#include <windows.h>
#include <wchar.h>
static inline int h264_open(struct desktop_h264 *h)
{
    WCHAR path[32768];
    DWORD n = GetModuleFileNameW(NULL, path, 32768);
    if (!n || n >= 32768)
        return 0;
    WCHAR *name = wcsrchr(path, L'\\');
    if (!name || (name - path) + 18 >= 32768)
        return 0;
    wcscpy(name + 1, L"landesk-h264.dll");
    HMODULE dll = LoadLibraryExW(path, NULL, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR | LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!dll)
        return 0;
    void *(*open_encoder)(void) = (void *)GetProcAddress(dll, "encoder_open");
    h->close = (void *)GetProcAddress(dll, "encoder_close");
    h->frame = (void *)GetProcAddress(dll, "encoder_frame");
    h->rate = (void *)GetProcAddress(dll, "encoder_rate");
    if (open_encoder && h->close && h->frame && h->rate)
        h->encoder = open_encoder();
    if (!h->encoder) {
        FreeLibrary(dll);
        return 0;
    }
    h->module = dll;
    return 1;
}
static inline void h264_close(struct desktop_h264 *h)
{
    if (h->encoder) {
        h->close(h->encoder);
        FreeLibrary(h->module);
    }
}
#else
static inline int h264_open(struct desktop_h264 *h)
{
    (void)h;
    return 0;
}
static inline void h264_close(struct desktop_h264 *h) { (void)h; }
#endif
#endif
