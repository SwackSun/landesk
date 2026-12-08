/* Optional Media Foundation encoder, loaded only for an H.264-capable viewer. */
#define COBJMACROS
#include <windows.h>
#include <mfapi.h>
#include <mfidl.h>
#include <mftransform.h>
#include <mferror.h>
#include <codecapi.h>
#include <strmif.h>
#include <wmcodecdsp.h>
#include <stdint.h>
#include <stdlib.h>
#include <string.h>

/* Property IDs supplied by the Windows SDK and MinGW codecapi.h. */
static const GUID prop_AVEncCommonMeanBitRate = {STATIC_CODECAPI_AVEncCommonMeanBitRate};
static const GUID prop_AVEncCommonQualityVsSpeed = {STATIC_CODECAPI_AVEncCommonQualityVsSpeed};
static const GUID prop_AVEncCommonRateControlMode = {STATIC_CODECAPI_AVEncCommonRateControlMode};
static const GUID prop_AVEncMPVDefaultBPictureCount = {STATIC_CODECAPI_AVEncMPVDefaultBPictureCount};
static const GUID prop_AVEncMPVGOPSize = {STATIC_CODECAPI_AVEncMPVGOPSize};
static const GUID prop_AVEncVideoForceKeyFrame = {STATIC_CODECAPI_AVEncVideoForceKeyFrame};
static const GUID prop_AVLowLatencyMode = {STATIC_CODECAPI_AVLowLatencyMode};

struct encoder {
    IMFTransform *transform;
    ICodecAPI *settings;
    IMFMediaBuffer *result;
    uint64_t frame;
    DWORD capacity;
    int com, mf;
};

static HRESULT setting(struct encoder *e, const GUID *name, VARTYPE type, ULONG value)
{
    VARIANT v = {.vt = type};
    if (type == VT_BOOL)
        V_BOOL(&v) = value ? VARIANT_TRUE : VARIANT_FALSE;
    else
        V_UI4(&v) = value;
    return ICodecAPI_SetValue(e->settings, name, &v);
}

__declspec(dllexport) void encoder_close(struct encoder *e)
{
    if (!e)
        return;
    if (e->result) {
        IMFMediaBuffer_Unlock(e->result);
        IMFMediaBuffer_Release(e->result);
    }
    if (e->settings)
        ICodecAPI_Release(e->settings);
    if (e->transform)
        IMFTransform_Release(e->transform);
    if (e->mf)
        MFShutdown();
    if (e->com)
        CoUninitialize();
    free(e);
}

static HRESULT media_type(IMFTransform *transform, int output)
{
    IMFMediaType *t = NULL;
    HRESULT hr = MFCreateMediaType(&t);
    if (FAILED(hr))
        return hr;
    hr = IMFMediaType_SetGUID(t, &MF_MT_MAJOR_TYPE, &MFMediaType_Video);
    if (SUCCEEDED(hr))
        hr = IMFMediaType_SetGUID(t, &MF_MT_SUBTYPE, output ? &MFVideoFormat_H264 : &MFVideoFormat_NV12);
    if (SUCCEEDED(hr))
        hr = IMFMediaType_SetUINT64(t, &MF_MT_FRAME_SIZE, ((UINT64)1920 << 32) | 1080);
    if (SUCCEEDED(hr))
        hr = IMFMediaType_SetUINT64(t, &MF_MT_FRAME_RATE, ((UINT64)30 << 32) | 1);
    if (SUCCEEDED(hr))
        hr = IMFMediaType_SetUINT32(t, &MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive);
    if (output && SUCCEEDED(hr))
        hr = IMFMediaType_SetUINT32(t, &MF_MT_AVG_BITRATE, 6000000);
    if (output && SUCCEEDED(hr))
        hr = IMFMediaType_SetUINT32(t, &MF_MT_MPEG2_PROFILE, 77); /* Main */
    if (SUCCEEDED(hr))
        hr = output ? IMFTransform_SetOutputType(transform, 0, t, 0)
                    : IMFTransform_SetInputType(transform, 0, t, 0);
    IMFMediaType_Release(t);
    return hr;
}

__declspec(dllexport) struct encoder *encoder_open(void)
{
    struct encoder *e = calloc(1, sizeof(*e));
    if (!e)
        return NULL;
    HRESULT hr = CoInitializeEx(NULL, COINIT_MULTITHREADED);
    e->com = SUCCEEDED(hr);
    if (!e->com && hr != RPC_E_CHANGED_MODE)
        goto fail;
    if (FAILED(MFStartup(MF_VERSION, MFSTARTUP_LITE)))
        goto fail;
    e->mf = 1;
    if (FAILED(CoCreateInstance(&CLSID_CMSH264EncoderMFT, NULL, CLSCTX_INPROC_SERVER, &IID_IMFTransform,
                                (void **)&e->transform)))
        goto fail;
    if (FAILED(IMFTransform_QueryInterface(e->transform, &IID_ICodecAPI, (void **)&e->settings)))
        goto fail;
    if (FAILED(setting(e, &prop_AVLowLatencyMode, VT_BOOL, 1)))
        goto fail;
    setting(e, &prop_AVEncCommonRateControlMode, VT_UI4, eAVEncCommonRateControlMode_CBR);
    setting(e, &prop_AVEncMPVDefaultBPictureCount, VT_UI4, 0);
    setting(e, &prop_AVEncCommonQualityVsSpeed, VT_UI4, 25);
    setting(e, &prop_AVEncMPVGOPSize, VT_UI4, 60);
    if (FAILED(media_type(e->transform, 1)) || FAILED(media_type(e->transform, 0)))
        goto fail;
    MFT_OUTPUT_STREAM_INFO info;
    if (FAILED(IMFTransform_GetOutputStreamInfo(e->transform, 0, &info)))
        goto fail;
    e->capacity = info.cbSize;
    if (FAILED(IMFTransform_ProcessMessage(e->transform, MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0)) ||
        FAILED(IMFTransform_ProcessMessage(e->transform, MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0)))
        goto fail;
    return e;
fail:
    encoder_close(e);
    return NULL;
}

__declspec(dllexport) int encoder_rate(struct encoder *e, unsigned bps)
{
    return SUCCEEDED(setting(e, &prop_AVEncCommonMeanBitRate, VT_UI4, bps));
}

static HRESULT sample_buffer(DWORD size, IMFSample **s, IMFMediaBuffer **b)
{
    HRESULT hr = MFCreateSample(s);
    if (SUCCEEDED(hr))
        hr = MFCreateMemoryBuffer(size, b);
    if (SUCCEEDED(hr))
        hr = IMFSample_AddBuffer(*s, *b);
    return hr;
}

__declspec(dllexport) int encoder_frame(struct encoder *e, unsigned char *const *planes, const int *strides,
                                        int force, const unsigned char **out, size_t *length)
{
    IMFMediaBuffer *input = NULL, *buffer = NULL;
    IMFSample *sample = NULL;
    MFT_OUTPUT_DATA_BUFFER packet = {0};
    DWORD status, size;
    BYTE *ptr;
    const DWORD bytes = 1920 * 1080 * 3 / 2;
    *length = 0;
    if (e->result) {
        IMFMediaBuffer_Unlock(e->result);
        IMFMediaBuffer_Release(e->result);
        e->result = NULL;
    }
    HRESULT hr = sample_buffer(bytes, &sample, &input);
    if (FAILED(hr))
        goto done;
    hr = IMFMediaBuffer_Lock(input, &ptr, NULL, NULL);
    if (FAILED(hr))
        goto done;
    for (int y = 0; y < 1080; y++, ptr += 1920)
        memcpy(ptr, planes[0] + y * strides[0], 1920);
    for (int y = 0; y < 540; y++, ptr += 1920) {
        const BYTE *u = planes[1] + y * strides[1], *v = planes[2] + y * strides[2];
        for (int x = 0; x < 960; x++) {
            ptr[2 * x] = u[x];
            ptr[2 * x + 1] = v[x];
        }
    }
    IMFMediaBuffer_Unlock(input);
    IMFMediaBuffer_SetCurrentLength(input, bytes);
    IMFSample_SetSampleTime(sample, e->frame * 10000000 / 30);
    IMFSample_SetSampleDuration(sample, 10000000 / 30);
    if (force || e->frame % 60 == 0)
        setting(e, &prop_AVEncVideoForceKeyFrame, VT_UI4, 1);
    e->frame++;
    hr = IMFTransform_ProcessInput(e->transform, 0, sample, 0);
    if (FAILED(hr))
        goto done;
    if (e->capacity) {
        hr = sample_buffer(e->capacity, &packet.pSample, &buffer);
        if (FAILED(hr))
            goto done;
    }
    hr = IMFTransform_ProcessOutput(e->transform, 0, 1, &packet, &status);
    if (hr == MF_E_TRANSFORM_NEED_MORE_INPUT) {
        hr = S_OK;
        goto done;
    }
    if (FAILED(hr))
        goto done;
    hr = IMFSample_ConvertToContiguousBuffer(packet.pSample, &e->result);
    if (FAILED(hr))
        goto done;
    hr = IMFMediaBuffer_Lock(e->result, &ptr, NULL, &size);
    if (SUCCEEDED(hr)) {
        *out = ptr;
        *length = size;
    } else {
        IMFMediaBuffer_Release(e->result);
        e->result = NULL;
    }
done:
    if (packet.pEvents)
        IMFCollection_Release(packet.pEvents);
    if (packet.pSample)
        IMFSample_Release(packet.pSample);
    if (buffer)
        IMFMediaBuffer_Release(buffer);
    if (input)
        IMFMediaBuffer_Release(input);
    if (sample)
        IMFSample_Release(sample);
    return FAILED(hr) ? -1 : 0;
}
