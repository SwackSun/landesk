#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdlib.h>
#include <string.h>
#include "gui.h"

extern HWND clipboard_owner(void);
static HWINEVENTHOOK hook;
static LONG desktop_changes;
static UINT marker(void) { return RegisterClipboardFormatW(L"landesk.ClipboardOrigin.v1"); }
unsigned clip_sequence(void) { return GetClipboardSequenceNumber(); }
unsigned clip_desktop_epoch(void) { return InterlockedCompareExchange(&desktop_changes, 0, 0); }
static void CALLBACK desktop_event(HWINEVENTHOOK h, DWORD event, HWND win, LONG obj, LONG child, DWORD tid, DWORD time)
{
    InterlockedIncrement(&desktop_changes);
}
void clip_watch_desktop(int enable)
{
    if (enable) hook = SetWinEventHook(EVENT_SYSTEM_DESKTOPSWITCH, EVENT_SYSTEM_DESKTOPSWITCH, NULL,
                                       desktop_event, 0, 0, WINEVENT_OUTOFCONTEXT);
    else if (hook) { UnhookWinEvent(hook); hook = NULL; }
}
// Zero means the clipboard is busy. A successful read may contain no eligible format.
int clip_read_text(unsigned seq, void **result, int *length)
{
    *result = NULL; *length = 0;
    UINT origin = marker();
    if (!origin || !input_desktop_active() || !OpenClipboard(NULL)) return 0;
    if (seq == clip_sequence() && !IsClipboardFormatAvailable(origin) &&
        !IsClipboardFormatAvailable(CF_HDROP) && IsClipboardFormatAvailable(CF_UNICODETEXT)) {
        HANDLE h = GetClipboardData(CF_UNICODETEXT);
        SIZE_T size = h ? GlobalSize(h) : 0;
        const WCHAR *s = size >= 2 && size <= 4*1024*1024+2 ? GlobalLock(h) : NULL;
        if (s) {
            size_t n = wcsnlen(s, size/sizeof(WCHAR));
            if (n && n < size/sizeof(WCHAR)) {
                *result = malloc(n*sizeof(WCHAR));
                if (*result) { memcpy(*result, s, n*sizeof(WCHAR)); *length = (int)n; }
            }
            GlobalUnlock(h);
        }
    }
    CloseClipboard();
    return 1;
}
int clip_write_text(const void *text, int length)
{
    if (!input_desktop_active() || length <= 0) return 0;
    UINT origin = marker();
    HGLOBAL data = GlobalAlloc(GMEM_MOVEABLE | GMEM_ZEROINIT, (length+1)*sizeof(WCHAR));
    HGLOBAL tag = GlobalAlloc(GMEM_MOVEABLE | GMEM_ZEROINIT, 1);
    BOOL ok = FALSE;
    WCHAR *p = data ? GlobalLock(data) : NULL;
    if (p) {
        memcpy(p, text, length*sizeof(WCHAR)); GlobalUnlock(data);
        if (origin && tag && OpenClipboard(clipboard_owner())) {
            if (input_desktop_active() && EmptyClipboard() && SetClipboardData(origin, tag)) {
                tag = NULL;
                if (SetClipboardData(CF_UNICODETEXT, data)) { data = NULL; ok = TRUE; }
            }
            CloseClipboard();
        }
    }
    if (data) GlobalFree(data);
    if (tag) GlobalFree(tag);
    return ok;
}
