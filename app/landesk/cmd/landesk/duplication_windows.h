/* Desktop Duplication reads the composited desktop without a synchronous screen blit. */
#ifndef LANDESK_DUPLICATION_H
#define LANDESK_DUPLICATION_H
#ifdef LANDESK_MEDIA_FOUNDATION
#define COBJMACROS
#include <d3d11.h>
#include <dxgi1_2.h>

struct duplication {
    ID3D11Device *device;
    ID3D11DeviceContext *context;
    IDXGIOutputDuplication *output;
    ID3D11Texture2D *staging;
    BYTE *shape;
    UINT shape_size;
    DXGI_OUTDUPL_POINTER_SHAPE_INFO shape_info;
    POINT pointer_origin;
    ULONGLONG retry;
    int cached, pointer;
};
static void duplication_close(struct duplication *d)
{
    free(d->shape);
    if (d->staging)
        ID3D11Texture2D_Release(d->staging);
    if (d->output)
        IDXGIOutputDuplication_Release(d->output);
    if (d->context)
        ID3D11DeviceContext_Release(d->context);
    if (d->device)
        ID3D11Device_Release(d->device);
    memset(d, 0, sizeof(*d));
}
static int duplication_open(struct duplication *d, int w, int h, int scaled)
{
    IDXGIFactory1 *factory = NULL;
    if (FAILED(CreateDXGIFactory1(&IID_IDXGIFactory1, (void **)&factory)))
        return 0;
    HMONITOR primary = MonitorFromPoint((POINT){0, 0}, MONITOR_DEFAULTTOPRIMARY);
    for (UINT a = 0; !d->output; a++) {
        IDXGIAdapter1 *adapter = NULL;
        if (FAILED(IDXGIFactory1_EnumAdapters1(factory, a, &adapter)))
            break;
        for (UINT i = 0; !d->device; i++) {
            IDXGIOutput *out = NULL;
            DXGI_OUTPUT_DESC desc;
            if (FAILED(IDXGIAdapter1_EnumOutputs(adapter, i, &out)))
                break;
            if (SUCCEEDED(IDXGIOutput_GetDesc(out, &desc)) && desc.Monitor == primary &&
                desc.Rotation == DXGI_MODE_ROTATION_IDENTITY) {
                IDXGIOutput1 *out1 = NULL;
                if (SUCCEEDED(IDXGIOutput_QueryInterface(out, &IID_IDXGIOutput1, (void **)&out1))) {
                    if (SUCCEEDED(D3D11CreateDevice((IDXGIAdapter *)adapter, D3D_DRIVER_TYPE_UNKNOWN, NULL, 0,
                                                    NULL, 0, D3D11_SDK_VERSION, &d->device, NULL,
                                                    &d->context)))
                        IDXGIOutput1_DuplicateOutput(out1, (IUnknown *)d->device, &d->output);
                    IDXGIOutput1_Release(out1);
                }
            }
            IDXGIOutput_Release(out);
        }
        IDXGIAdapter1_Release(adapter);
    }
    IDXGIFactory1_Release(factory);
    if (!d->output)
        return 0;
    D3D11_TEXTURE2D_DESC staging = {.Width = w,
                                    .Height = h,
                                    .MipLevels = 1,
                                    .ArraySize = 1,
                                    .Format = DXGI_FORMAT_B8G8R8A8_UNORM,
                                    .SampleDesc = {1, 0},
                                    .Usage = D3D11_USAGE_STAGING,
                                    .CPUAccessFlags = D3D11_CPU_ACCESS_READ | (scaled ? D3D11_CPU_ACCESS_WRITE : 0)};
    return SUCCEEDED(ID3D11Device_CreateTexture2D(d->device, &staging, NULL, &d->staging));
}
/* Shape and position updates arrive independently. DXGI's position is the
 * top-left of the shape, including any transparent margin around the hotspot. */
static int duplication_pointer(struct duplication *d, const DXGI_OUTDUPL_FRAME_INFO *info)
{
    if (info->LastMouseUpdateTime.QuadPart) {
        d->pointer = info->PointerPosition.Visible;
        d->pointer_origin = info->PointerPosition.Position;
    }
    UINT bytes = info->PointerShapeBufferSize;
    if (!bytes) return !d->pointer || d->shape != NULL;
    if (bytes > d->shape_size) {
        BYTE *shape = realloc(d->shape, bytes);
        if (!shape) return 0;
        d->shape = shape;
        d->shape_size = bytes;
    }
    DXGI_OUTDUPL_POINTER_SHAPE_INFO *s = &d->shape_info;
    if (FAILED(IDXGIOutputDuplication_GetFramePointerShape(d->output, d->shape_size, d->shape, &bytes, s)))
        return 0;
    if (!s->Width || !s->Height || (uint64_t)s->Height * s->Pitch > bytes) return 0;
    if (s->Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME)
        return !(s->Height & 1) && (uint64_t)s->Pitch * 8 >= s->Width;
    return (s->Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_COLOR ||
            s->Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MASKED_COLOR) && (uint64_t)s->Width * 4 <= s->Pitch;
}

static void duplication_draw_pointer(const struct duplication *d, D3D11_MAPPED_SUBRESOURCE *map,
                                     int sw, int sh)
{
    if (!d->pointer) return; /* An embedded pointer is already in the desktop surface. */
    const DXGI_OUTDUPL_POINTER_SHAPE_INFO *s = &d->shape_info;
    int mono = s->Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME;
    int height = (int)s->Height / (mono ? 2 : 1);
    int left = d->pointer_origin.x, top = d->pointer_origin.y;
    for (int y = max(0, -top); y < min(height, sh - top); y++) {
        const BYTE *row = d->shape + (size_t)y * s->Pitch;
        for (int x = max(0, -left); x < min((int)s->Width, sw - left); x++) {
            BYTE *dst = (BYTE *)map->pData + (size_t)(top + y) * map->RowPitch + (left + x) * 4;
            if (mono) {
                BYTE bit = 0x80 >> (x & 7);
                BYTE and_mask = row[x / 8] & bit ? 255 : 0;
                BYTE xor_mask = row[(size_t)height * s->Pitch + x / 8] & bit ? 255 : 0;
                for (int c = 0; c < 3; c++) dst[c] = (dst[c] & and_mask) ^ xor_mask;
            } else {
                const BYTE *pixel = row + x * 4;
                for (int c = 0; c < 3; c++) {
                    if (s->Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MASKED_COLOR)
                        dst[c] = pixel[3] ? (dst[c] ^ pixel[c]) : pixel[c];
                    else
                        dst[c] = (pixel[c] * pixel[3] + dst[c] * (255 - pixel[3]) + 127) / 255;
                }
            }
        }
    }
}

/* 0 selects the ordinary GDI path, 1 is a new desktop and 2 reuses the last composed image. */
static int duplication_capture(struct duplication *d, int sw, int sh, HDC dc, uint8_t *dst, int width,
                               int left, int top, int vw, int vh)
{
    int scaled = sw != vw || sh != vh;
    if (!d->output) {
        if (GetTickCount64() < d->retry)
            return 0;
        if (!duplication_open(d, sw, sh, scaled))
            goto fallback;
    }
    DXGI_OUTDUPL_FRAME_INFO info;
    IDXGIResource *resource = NULL;
    HRESULT hr = IDXGIOutputDuplication_AcquireNextFrame(d->output, 0, &info, &resource);
    if (hr == DXGI_ERROR_WAIT_TIMEOUT)
        return d->cached ? 2 : 0;
    if (FAILED(hr))
        goto fallback;
    if (!duplication_pointer(d, &info)) {
        IDXGIResource_Release(resource);
        IDXGIOutputDuplication_ReleaseFrame(d->output);
        goto fallback;
    }
    ID3D11Texture2D *image = NULL;
    hr = IDXGIResource_QueryInterface(resource, &IID_ID3D11Texture2D, (void **)&image);
    IDXGIResource_Release(resource);
    if (SUCCEEDED(hr)) {
        D3D11_TEXTURE2D_DESC desc;
        ID3D11Texture2D_GetDesc(image, &desc);
        if (desc.Width != (UINT)sw || desc.Height != (UINT)sh || desc.Format != DXGI_FORMAT_B8G8R8A8_UNORM)
            hr = E_FAIL;
        else
            ID3D11DeviceContext_CopyResource(d->context, (ID3D11Resource *)d->staging,
                                             (ID3D11Resource *)image);
        ID3D11Texture2D_Release(image);
    }
    IDXGIOutputDuplication_ReleaseFrame(d->output);
    if (FAILED(hr))
        goto fallback;
    D3D11_MAPPED_SUBRESOURCE map;
    D3D11_MAP access = scaled ? D3D11_MAP_READ_WRITE : D3D11_MAP_READ;
    hr = ID3D11DeviceContext_Map(d->context, (ID3D11Resource *)d->staging, 0, access, 0, &map);
    if (FAILED(hr))
        goto fallback;
    GdiFlush();
    if (!scaled) {
        BYTE *origin = dst + ((size_t)top * width + left) * 4;
        for (int y = 0; y < vh; y++)
            memcpy(origin + (size_t)y * width * 4, (BYTE *)map.pData + (size_t)y * map.RowPitch, vw * 4);
        D3D11_MAPPED_SUBRESOURCE frame = {.pData = origin, .RowPitch = width * 4};
        duplication_draw_pointer(d, &frame, sw, sh);
    } else {
        duplication_draw_pointer(d, &map, sw, sh);
        BITMAPINFO bmi = {0};
        bmi.bmiHeader = (BITMAPINFOHEADER){.biSize = sizeof(BITMAPINFOHEADER),
                                           .biWidth = map.RowPitch / 4,
                                           .biHeight = -sh,
                                           .biPlanes = 1,
                                           .biBitCount = 32,
                                           .biCompression = BI_RGB};
        int rows =
            StretchDIBits(dc, left, top, vw, vh, 0, 0, sw, sh, map.pData, &bmi, DIB_RGB_COLORS, SRCCOPY);
        GdiFlush();
        if (rows == 0 || rows == GDI_ERROR)
            hr = E_FAIL;
    }
    ID3D11DeviceContext_Unmap(d->context, (ID3D11Resource *)d->staging, 0);
    if (FAILED(hr))
        goto fallback;
    d->cached = 1;
    return 1;
fallback:
    duplication_close(d);
    d->retry = GetTickCount64() + 2000;
    return 0;
}
#endif
#endif
