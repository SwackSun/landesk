#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdlib.h>
#include <string.h>
#include "../../internal/scale/desktop_vp8.h"
#include "../../internal/scale/desktop_h264.h"
#include <vpx/vp8dx.h>
#include <vpx/vpx_decoder.h>
#include "gui.h"
#include "duplication_windows.h"

struct video {
    vpx_codec_ctx_t codec;
    vpx_image_t *yuv;
    HDC memory;
    HBITMAP bitmap;
    HGDIOBJ previous;
    uint8_t *pixels;
    int w, h, sw, sh, left, top, vw, vh;
    struct desktop_vp8 vp8;
    struct desktop_h264 h264;
#ifdef LANDESK_MEDIA_FOUNDATION
    struct duplication desktop;
#endif
    int paused, paused_ticks;
};
void video_free(video *v)
{
    if (!v)
        return;
    #ifdef LANDESK_MEDIA_FOUNDATION
    duplication_close(&v->desktop);
#endif
    h264_close(&v->h264);
    if (v->codec.iface)
        vpx_codec_destroy(&v->codec);
    if (v->yuv)
        vpx_img_free(v->yuv);
    if (v->previous)
        SelectObject(v->memory, v->previous);
    if (v->bitmap)
        DeleteObject(v->bitmap);
    if (v->memory)
        DeleteDC(v->memory);
    if (!v->bitmap)
        free(v->pixels);
    free(v);
}
video *capture_new(int w, int h, int *sw, int *sh)
{
    video *v = calloc(1, sizeof(*v));
    if (!v)
        return NULL;
    v->w = w;
    v->h = h;
    v->sw = GetSystemMetrics(SM_CXSCREEN);
    v->sh = GetSystemMetrics(SM_CYSCREEN);
    if (v->sw < 1 || v->sh < 1 || v->sw > 8192 || v->sh > 8192)
        goto fail;
    v->vw = w;
    v->vh = h;
    if (v->sw * h > w * v->sh)
        v->vh = (w * v->sh / v->sw) & ~1;
    else
        v->vw = (h * v->sw / v->sh) & ~1;
    if (v->vw < 2 || v->vh < 2)
        goto fail;
    v->left = ((w - v->vw) / 2) & ~1;
    v->top = ((h - v->vh) / 2) & ~1;
    v->memory = CreateCompatibleDC(NULL);
    if (!v->memory)
        goto fail;
    BITMAPINFO bmi = {0};
    bmi.bmiHeader = (BITMAPINFOHEADER){.biSize = sizeof(BITMAPINFOHEADER),
                                       .biWidth = w,
                                       .biHeight = -h,
                                       .biPlanes = 1,
                                       .biBitCount = 32,
                                       .biCompression = BI_RGB};
    v->bitmap = CreateDIBSection(v->memory, &bmi, DIB_RGB_COLORS, (void **)&v->pixels, NULL, 0);
    if (!v->memory || !v->bitmap || !v->pixels)
        goto fail;
    v->previous = SelectObject(v->memory, v->bitmap);
    if (!v->previous || v->previous == HGDI_ERROR)
        goto fail;
    memset(v->pixels, 0, (size_t)w * h * 4);
    IntersectClipRect(v->memory, v->left, v->top, v->left + v->vw, v->top + v->vh);
    SetStretchBltMode(v->memory, HALFTONE);
    SetBrushOrgEx(v->memory, 0, 0, NULL);
    v->yuv = vpx_img_alloc(NULL, VPX_IMG_FMT_I420, w, h, 32);
    if (!v->yuv || desktop_vp8_init(&v->vp8, &v->codec, w, h))
        goto fail;
    *sw = v->sw;
    *sh = v->sh;
    return v;
fail:
    video_free(v);
    return NULL;
}
// The ordinary host only shares the desktop its own thread is attached to.
int input_desktop_active(void)
{
    HDESK input = OpenInputDesktop(0, FALSE, DESKTOP_READOBJECTS);
    if (!input)
        return 0;
    WCHAR current_name[256], input_name[256];
    DWORD needed;
    HDESK current = GetThreadDesktop(GetCurrentThreadId());
    int same = GetUserObjectInformationW(current, UOI_NAME, current_name, sizeof(current_name), &needed) &&
               GetUserObjectInformationW(input, UOI_NAME, input_name, sizeof(input_name), &needed) &&
               lstrcmpiW(current_name, input_name) == 0;
    CloseDesktop(input);
    return same;
}

/* GetCursorInfo reports the hotspot in desktop coordinates. A monochrome
 * cursor stores its AND and XOR masks in the two halves of one bitmap. */
static void draw_windows_cursor(video *v)
{
    CURSORINFO ci = {.cbSize = sizeof(ci)};
    ICONINFO icon;
    if (!GetCursorInfo(&ci) || !(ci.flags & CURSOR_SHOWING) || !GetIconInfo(ci.hCursor, &icon))
        return;
    BITMAP bmp;
    if (GetObjectW(icon.hbmColor ? icon.hbmColor : icon.hbmMask, sizeof(bmp), &bmp) == sizeof(bmp)) {
        int height = icon.hbmColor ? bmp.bmHeight : bmp.bmHeight / 2;
        int x = v->left + MulDiv(ci.ptScreenPos.x - (int)icon.xHotspot, v->vw, v->sw);
        int y = v->top + MulDiv(ci.ptScreenPos.y - (int)icon.yHotspot, v->vh, v->sh);
        int w = max(1, MulDiv(bmp.bmWidth, v->vw, v->sw));
        int h = max(1, MulDiv(height, v->vh, v->sh));
        DrawIconEx(v->memory, x, y, ci.hCursor, w, h, 0, NULL, DI_NORMAL);
    }
    if (icon.hbmColor) DeleteObject(icon.hbmColor);
    if (icon.hbmMask) DeleteObject(icon.hbmMask);
}

static int capture_pixels(video *v)
{
    if (!input_desktop_active()) {
#ifdef LANDESK_MEDIA_FOUNDATION
        duplication_close(&v->desktop);
#endif
        return 0;
    }
    if (GetSystemMetrics(SM_CXSCREEN) != v->sw || GetSystemMetrics(SM_CYSCREEN) != v->sh)
        return -1;
#ifdef LANDESK_MEDIA_FOUNDATION
    if (v->h264.encoder) {
        int updated=duplication_capture(&v->desktop,v->sw,v->sh,v->memory,v->pixels,v->w,
                                        v->left,v->top,v->vw,v->vh);
        if (updated && !input_desktop_active()) {duplication_close(&v->desktop);return 0;}
        if (updated) return 1;
    }
#endif
    HDC screen = GetDC(NULL);
    if (!screen)
        return 0;
    BOOL copied = StretchBlt(v->memory, v->left, v->top, v->vw, v->vh, screen, 0, 0,
                             v->sw, v->sh, SRCCOPY | CAPTUREBLT);
    ReleaseDC(NULL, screen);
    if (!copied || !input_desktop_active())
        return 0;
    draw_windows_cursor(v);
    GdiFlush();
    return 1;
}

int capture_h264(video *v) { return v->w == 1920 && v->h == 1080 && h264_open(&v->h264); }
void capture_rate(video *v, unsigned bps) { if (v->h264.encoder) v->h264.rate(v->h264.encoder, bps); }

int capture_frame(video *v, const uint8_t **data, unsigned *size)
{
    int copied = capture_pixels(v);
    if (copied < 0)
        return CAPTURE_RESIZED;
    int paused = copied != 1;
    int transition = v->paused != paused;
    v->paused = paused;
    if (paused) {
        *size = 0;
        // Periodic keyframes also let a Zero change its display while waiting.
        if (!transition && ++v->paused_ticks % 15 != 0)
            return CAPTURE_PAUSED;
        v->paused_ticks = 0;
        RECT rect = {v->left, v->top, v->left + v->vw, v->top + v->vh};
        FillRect(v->memory, &rect, GetStockObject(BLACK_BRUSH));
        SetBkMode(v->memory, TRANSPARENT);
        SetTextColor(v->memory, RGB(255, 255, 255));
        int height = min(v->vw / 18, v->vh / 12);
        HFONT font = CreateFontW(-height, 0, 0, 0, FW_NORMAL, FALSE, FALSE, FALSE,
                                 DEFAULT_CHARSET, OUT_DEFAULT_PRECIS, CLIP_DEFAULT_PRECIS,
                                 DEFAULT_QUALITY, DEFAULT_PITCH, L"Microsoft YaHei UI");
        HGDIOBJ previous = SelectObject(v->memory, font ? (HGDIOBJ)font : GetStockObject(DEFAULT_GUI_FONT));
        rect.bottom = v->top + v->vh / 2;
        DrawTextW(v->memory, L"普通共享：等待桌面恢复", -1, &rect, DT_CENTER | DT_BOTTOM | DT_SINGLELINE);
        rect.top = rect.bottom;
        rect.bottom = v->top + v->vh;
        DrawTextW(v->memory, L"请在本机处理安全提示", -1, &rect, DT_CENTER | DT_TOP | DT_SINGLELINE);
        SelectObject(v->memory, previous);
        if (font) DeleteObject(font);
    }
    GdiFlush();
    for (int y = 0; y < v->h; y++) {
        uint8_t *p = v->pixels + (size_t)y * v->w * 4;
        uint8_t *luma = v->yuv->planes[0] + y * v->yuv->stride[0];
        uint8_t *u = v->yuv->planes[1] + (y / 2) * v->yuv->stride[1],
                *cr = v->yuv->planes[2] + (y / 2) * v->yuv->stride[2];
        for (int x = 0; x < v->w; x++, p += 4) {
            int b = p[0], g = p[1], r = p[2];
            luma[x] = 16 + ((66 * r + 129 * g + 25 * b + 128) >> 8);
            if (!(y & 1) && !(x & 1)) {
                u[x / 2] = 128 + ((-38 * r - 74 * g + 112 * b + 128) >> 8);
                cr[x / 2] = 128 + ((112 * r - 94 * g - 18 * b + 128) >> 8);
            }
        }
    }
    size_t length;
    vpx_enc_frame_flags_t flags = (paused || transition) ? VPX_EFLAG_FORCE_KF : 0;
    if (v->h264.encoder ? v->h264.frame(v->h264.encoder, v->yuv->planes, v->yuv->stride, flags != 0, data, &length) :
        desktop_vp8_encode(&v->vp8, &v->codec, v->yuv, flags, data, &length))
        return 0;
    *size = (unsigned)length;
    return paused ? CAPTURE_PAUSED : CAPTURE_READY;
}
video *decoder_new(void)
{
    video *v = calloc(1, sizeof(*v));
    if (!v)
        return NULL;
    v->pixels = malloc(1280 * 720 * 4);
    vpx_codec_dec_cfg_t cfg = {.threads = 2};
    if (!v->pixels || vpx_codec_dec_init(&v->codec, vpx_codec_vp8_dx(), &cfg, 0)) {
        video_free(v);
        return NULL;
    }
    return v;
}
static uint8_t clip(int n) { return n < 0 ? 0 : n > 255 ? 255 : (uint8_t)n; }
int decode_frame(video *v, const uint8_t *bytes, unsigned size)
{
    if (!size)
        return 0;
    if (!(bytes[0] & 1)) {
        vpx_codec_stream_info_t si = {.sz = sizeof(si)};
        if (vpx_codec_peek_stream_info(vpx_codec_vp8_dx(), bytes, size, &si) || si.w != 1280 ||
            si.h != 720)
            return 0;
    }
    if (vpx_codec_decode(&v->codec, bytes, size, NULL, 0))
        return 0;
    vpx_codec_iter_t it = NULL;
    vpx_image_t *img = vpx_codec_get_frame(&v->codec, &it);
    if (!img)
        return 1;
    if (img->fmt != VPX_IMG_FMT_I420 || img->d_w != 1280 || img->d_h != 720)
        return 0;
    for (int y = 0; y < 720; y++) {
        uint8_t *dst = v->pixels + y * 1280 * 4;
        const uint8_t *l = img->planes[0] + y * img->stride[0];
        const uint8_t *u = img->planes[1] + (y / 2) * img->stride[1],
                      *cr = img->planes[2] + (y / 2) * img->stride[2];
        for (int x = 0; x < 1280; x++, dst += 4) {
            int c = 298 * (l[x] - 16) + 128, d = u[x / 2] - 128, e = cr[x / 2] - 128;
            dst[0] = clip((c + 516 * d) >> 8);
            dst[1] = clip((c - 100 * d - 208 * e) >> 8);
            dst[2] = clip((c + 409 * e) >> 8);
            dst[3] = 255;
        }
    }
    ui_frame(v->pixels);
    return 1;
}
int mouse_action(int mask, int x, int y)
{
    if (mask != 3 && !SetCursorPos(x, y))
        return 0;
    if (mask == 0)
        return 1;
    INPUT in = {.type = INPUT_MOUSE};
    switch (mask) {
    case 9:
        in.mi.dwFlags = MOUSEEVENTF_LEFTDOWN;
        break;
    case 10:
        in.mi.dwFlags = MOUSEEVENTF_LEFTUP;
        break;
    case 17:
        in.mi.dwFlags = MOUSEEVENTF_RIGHTDOWN;
        break;
    case 18:
        in.mi.dwFlags = MOUSEEVENTF_RIGHTUP;
        break;
    case 3:
        in.mi.dwFlags = MOUSEEVENTF_WHEEL;
        in.mi.mouseData = y * WHEEL_DELTA;
        break;
    default:
        return 0;
    }
    return SendInput(1, &in, sizeof(in)) == 1;
}
int key_action(int key, int down)
{
    INPUT in = {.type = INPUT_KEYBOARD};
    in.ki.wVk = key;
    in.ki.dwFlags = down ? 0 : KEYEVENTF_KEYUP;
    if ((key >= VK_PRIOR && key <= VK_DOWN) || key == VK_INSERT || key == VK_DELETE ||
        key == VK_RCONTROL || key == VK_RMENU)
        in.ki.dwFlags |= KEYEVENTF_EXTENDEDKEY;
    return SendInput(1, &in, sizeof(in)) == 1;
}
int text_action(const char *s)
{
    WCHAR text[130];
    int n = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, s, -1, text, 130);
    if (n < 2)
        return 0;
    for (int i = 0; i < n - 1; i++) {
        INPUT in[2] = {{.type = INPUT_KEYBOARD}, {.type = INPUT_KEYBOARD}};
        in[0].ki.wScan = in[1].ki.wScan = text[i];
        in[0].ki.dwFlags = KEYEVENTF_UNICODE;
        in[1].ki.dwFlags = KEYEVENTF_UNICODE | KEYEVENTF_KEYUP;
        if (SendInput(2, in, sizeof(INPUT)) != 2)
            return 0;
    }
    return 1;
}

int release_mouse_button(int press_mask)
{
    INPUT in = {.type = INPUT_MOUSE};
    in.mi.dwFlags = press_mask == 9 ? MOUSEEVENTF_LEFTUP : MOUSEEVENTF_RIGHTUP;
    return SendInput(1, &in, sizeof(in)) == 1;
}
