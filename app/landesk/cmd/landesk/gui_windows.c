#define WINVER 0x0601
#define _WIN32_WINNT 0x0601
#define UNICODE
#define _UNICODE
#include <windows.h>
#include <windowsx.h>
#include <shellapi.h>
#include <commctrl.h>
#include <uxtheme.h>
#include <dwmapi.h>
#include <stdio.h>
#include <stdlib.h>
#include "gui.h"
#include "resource.h"
#include "_cgo_export.h"
DWORD landesk_set_service(HWND, int);

enum { NOTICE = WM_APP + 1, FRAME, SECRETS, ITEM, VIEW, CONTROLLED, TRAY_EVENT, HOST_MODE, CLIP_OPTIONS, UPDATE_RESULT,
       TASK_DONE, HOST_DONE };
static BOOL checking_update, installing_update, close_after_update;
static BOOL waiting_to_share, wait_for_host_service, start_hidden;
static UINT show_existing;
static HWND dialog, viewer, fullscreen_button, end_button, clipboard_button;
static unsigned clip_caps[2], clip_enabled[2];
HWND clipboard_owner(void) { return dialog; }
void ui_clipboard(int role, unsigned caps, unsigned enabled) { PostMessageW(dialog, CLIP_OPTIONS, MAKEWPARAM(caps, role), enabled); }
static HMENU clipboard_menu(int role)
{
    HMENU m = CreatePopupMenu();
    if (clip_caps[role] & 1) AppendMenuW(m, MF_STRING | (clip_enabled[role] & 1 ? MF_CHECKED : 0), role == MODE_CONNECT ? CLIP_TEXT : HOST_CLIP_TEXT, L"共享文本");
    if (clip_caps[role] & 2) AppendMenuW(m, MF_STRING | (clip_enabled[role] & 2 ? MF_CHECKED : 0), role == MODE_CONNECT ? CLIP_FILES : HOST_CLIP_FILES, L"共享文件");
    return m;
}
static WCHAR viewed_ip[261];
static WINDOWPLACEMENT placement = {.length = sizeof(WINDOWPLACEMENT)};
static BOOL fullscreen;
static int bar_height;
static HICON icon, small_icon, controlled_icon;
static CRITICAL_SECTION lock;
static uint8_t pixels[1280 * 720 * 4];
static LONG queued;
static int remote_w, remote_h;
static BOOL remote_vkeys;
static WCHAR high_surrogate;
static UINT buttons;
static POINT pointer;
static BOOL held[256], connecting, closing, hosting;
static BOOL sharing_ready;
static const WCHAR *stop_status;
static WCHAR *wide(const char *s)
{
    int n = MultiByteToWideChar(CP_UTF8, 0, s, -1, NULL, 0);
    WCHAR *v = calloc(n + 1, sizeof(*v));
    if (v)
        MultiByteToWideChar(CP_UTF8, 0, s, -1, v, n);
    return v;
}
static void post_text(UINT msg, WPARAM id, const char *text)
{
    WCHAR *v = wide(text);
    if (v && !PostMessageW(dialog, msg, id, (LPARAM)v))
        free(v);
}
void ui_update(int state, const char *s) { post_text(UPDATE_RESULT, state, s); }
void ui_host_mode(int service) { PostMessageW(dialog, HOST_MODE, service, 0); }
void ui_controlled(unsigned session, const char *peer) { post_text(CONTROLLED, session, peer); }
void ui_notice(const char *s) { post_text(NOTICE, 0, s); }
void ui_task_done(int mode, const char *s, int needs_password)
{
    post_text(mode == MODE_CONNECT ? TASK_DONE : HOST_DONE, needs_password, s);
}
void ui_add(int id, const char *s) { post_text(ITEM, id, s); }
void ui_password(const char *pass) { post_text(SECRETS, SHARE_PASSWORD, pass); }
void ui_dimensions(int w, int h, int vkeys) { PostMessageW(dialog, VIEW, MAKEWPARAM(w, vkeys), h); }
void ui_frame(const uint8_t *buf)
{
    EnterCriticalSection(&lock);
    memcpy(pixels, buf, sizeof(pixels));
    LeaveCriticalSection(&lock);
    if (!InterlockedExchange(&queued, 1))
        PostMessageW(viewer, FRAME, 0, 0);
}
static COLORREF accent, primary_color, ink, muted, canvas, paper, line, button_text;
static BOOL dark, high_contrast;
static int rail_width, footer_top;
static HFONT brand_font, value_font;
static COLORREF selection, inbound;
static int unit(HWND win, int px);
static HMENU adapters;
#ifdef LANDESK_SERVICE
static const BOOL service_host = TRUE;
#else
static const BOOL service_host = FALSE;
#endif


static RECT dialog_box(HWND win, int x, int y, int w, int h)
{
    RECT r = {x, y, x + w, y + h};
    MapDialogRect(win, &r);
    return r;
}
static void fill(HDC dc, RECT r, COLORREF color)
{
    SetDCBrushColor(dc, color);
    FillRect(dc, &r, GetStockObject(DC_BRUSH));
}
static void panel(HDC dc, RECT r, COLORREF bg, COLORREF border, int radius)
{
    HGDIOBJ brush = SelectObject(dc, GetStockObject(DC_BRUSH));
    HGDIOBJ pen = SelectObject(dc, GetStockObject(DC_PEN));
    SetDCBrushColor(dc, bg);
    SetDCPenColor(dc, border);
    RoundRect(dc, r.left, r.top, r.right, r.bottom, radius, radius);
    SelectObject(dc, pen);
    SelectObject(dc, brush);
}
static void paint_entry_border(HWND win, HDC dc, int id)
{
    HWND edit = GetDlgItem(win, id);
    RECT entry;
    GetWindowRect(edit, &entry);
    MapWindowPoints(NULL, win, (POINT *)&entry, 2);
    InflateRect(&entry, unit(win, 8), unit(win, 6));
    panel(dc, entry, paper, GetFocus() == edit ? accent : line, unit(win, 7));
}
static void paint_home(HWND win)
{
    PAINTSTRUCT ps;
    HDC dc = BeginPaint(win, &ps);
    RECT client;
    GetClientRect(win, &client);
    fill(dc, client, paper);
    fill(dc, (RECT){0, 0, rail_width, client.bottom}, canvas);
    fill(dc, (RECT){rail_width-1, 0, rail_width, client.bottom}, line);
    fill(dc, (RECT){0, footer_top, client.right, footer_top+1}, line);
    int inset = unit(win, 14);
    int section = unit(win, 67);
    fill(dc, (RECT){inset, section, rail_width - inset, section + 1}, line);
    paint_entry_border(win, dc, TARGET);
    int tabs_bottom = unit(win, 91);
    fill(dc, (RECT){rail_width + inset, tabs_bottom, client.right - inset, tabs_bottom + 1}, line);
    EndPaint(win, &ps);
}
static HFONT heading(HWND win, int points)
{
    LOGFONTW lf = {0};
    GetObjectW((HFONT)SendMessageW(win, WM_GETFONT, 0, 0), sizeof(lf), &lf);
    HDC dc = GetDC(win);
    lf.lfHeight = -MulDiv(points, GetDeviceCaps(dc, LOGPIXELSY), 72);
    ReleaseDC(win, dc);
    lf.lfWeight = FW_SEMIBOLD;
    return CreateFontIndirectW(&lf);
}

static void draw_sharing_mode(DRAWITEMSTRUCT *d)
{
    HDC dc = d->hDC;
    RECT row = d->rcItem;
    fill(dc, row, canvas);
    WCHAR label[32];
    int length = GetWindowTextW(d->hwndItem, label, ARRAYSIZE(label));
    HGDIOBJ previous = SelectObject(dc, (HFONT)SendMessageW(d->hwndItem, WM_GETFONT, 0, 0));
    SetBkMode(dc, TRANSPARENT);
    COLORREF state = sharing_ready ? inbound : muted;
    SetTextColor(dc, state);
    int dot = unit(dialog, 6);
    int top = (row.bottom - dot) / 2;
    panel(dc, (RECT){0, top, dot, top + dot}, state, state, dot);
    row.left += unit(dialog, 12);
    DrawTextW(dc, label, length, &row, DT_SINGLELINE | DT_VCENTER | DT_NOPREFIX);
    SelectObject(dc, previous);
}

static void draw_control(DRAWITEMSTRUCT *d)
{
    if (d->CtlID == MODE_LABEL) {
        draw_sharing_mode(d);
        return;
    }
    HDC dc = d->hDC;
    RECT r = d->rcItem;
    WCHAR label[261] = {0};
    int saved = SaveDC(dc);
    SelectObject(dc, (HFONT)SendMessageW(d->hwndItem, WM_GETFONT, 0, 0));
    BOOL selected = (d->itemState & ODS_SELECTED) != 0;
    SetBkMode(dc, TRANSPARENT);
    {
        BOOL disabled = (d->itemState & ODS_DISABLED) != 0;
        BOOL primary = d->CtlID == CONNECT || d->CtlID == IDOK;
        BOOL side = d->CtlID == PICK_ADAPTER || d->CtlID == REFRESH_PASSWORD || d->CtlID == CHECK_UPDATE ||
                    d->CtlID == INSTALL_UPDATE;
        COLORREF bg = primary && !disabled ? primary_color : side ? canvas : paper;
        if (selected && !disabled && !primary)
            bg = line;
        if (primary || d->CtlID == MORE) {
            fill(dc, r, paper);
            panel(dc, r, bg, primary ? bg : line, unit(dialog, 8));
        } else
            fill(dc, r, bg);
        GetWindowTextW(d->hwndItem, label, ARRAYSIZE(label));
        if (d->CtlID == REFRESH_PASSWORD) {
            // Keep the native button caption for screen readers.
            lstrcpyW(label, L"↻");
            SelectObject(dc, brand_font);
        }
        SetTextColor(dc, disabled ? muted : primary ? button_text : accent);
        DrawTextW(dc, label, -1, &r, DT_SINGLELINE | DT_VCENTER | DT_CENTER);
    }
    if (d->itemState & ODS_FOCUS) {
        InflateRect(&r, -3, -3);
        DrawFocusRect(dc, &r);
    }
    RestoreDC(dc, saved);
}

static RECT surface(HWND win)
{
    RECT rc;
    GetClientRect(win, &rc);
    int width = rc.right, height = max(0, rc.bottom - bar_height);
    int w = width, h = width * 720 / 1280;
    if (h > height) {
        h = height;
        w = height * 1280 / 720;
    }
    rc.left = (width - w) / 2;
    rc.top = bar_height + (height - h) / 2;
    rc.right = rc.left + w;
    rc.bottom = rc.top + h;
    return rc;
}
static int limit(int n, int max) { return n < 0 ? 0 : n >= max ? max - 1 : n; }
static BOOL mouse_position(HWND win, LPARAM pos, BOOL clamp)
{
    if (!remote_w || !remote_h)
        return FALSE;
    RECT rc = surface(win);
    if (rc.right == rc.left || rc.bottom == rc.top)
        return FALSE;
    POINT pt = {GET_X_LPARAM(pos), GET_Y_LPARAM(pos)};
    if (!clamp && !PtInRect(&rc, pt))
        return FALSE;
    int x = (pt.x - rc.left) * 1280 / (rc.right - rc.left);
    int y = (pt.y - rc.top) * 720 / (rc.bottom - rc.top);
    int w = 1280, h = 720;
    if (remote_w * 720 > 1280 * remote_h)
        h = (1280 * remote_h / remote_w) & ~1;
    else
        w = (720 * remote_w / remote_h) & ~1;
    if (w < 2 || h < 2)
        return FALSE;
    x -= ((1280 - w) / 2) & ~1;
    y -= ((720 - h) / 2) & ~1;
    if ((x < 0 || x >= w || y < 0 || y >= h) && !clamp)
        return FALSE;
    pointer.x = limit(x, w) * remote_w / w;
    pointer.y = limit(y, h) * remote_h / h;
    return TRUE;
}
static void release_button(UINT button)
{
    if (buttons & button) {
        buttons &= ~button;
        GoInput(0, button == MK_LBUTTON ? 10 : 18, pointer.x, pointer.y);
    }
}
static void toggle_fullscreen(HWND win)
{
    if (fullscreen) {
        SetWindowLongPtrW(win, GWL_STYLE, WS_OVERLAPPEDWINDOW | WS_VISIBLE | WS_CLIPCHILDREN);
        SetWindowPlacement(win, &placement);
        SetWindowPos(win, NULL, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOZORDER | SWP_FRAMECHANGED);
    } else {
        MONITORINFO mi = {.cbSize = sizeof(mi)};
        if (!GetMonitorInfoW(MonitorFromWindow(win, MONITOR_DEFAULTTONEAREST), &mi) ||
            !GetWindowPlacement(win, &placement))
            return;
        SetWindowLongPtrW(win, GWL_STYLE, WS_POPUP | WS_VISIBLE | WS_CLIPCHILDREN);
        SetWindowPos(win, HWND_TOP, mi.rcMonitor.left, mi.rcMonitor.top,
                     mi.rcMonitor.right - mi.rcMonitor.left, mi.rcMonitor.bottom - mi.rcMonitor.top,
                     SWP_FRAMECHANGED);
    }
    fullscreen = !fullscreen;
    SetWindowTextW(fullscreen_button, fullscreen ? L"退出全屏" : L"全屏");
}
static void position_toolbar(HWND win)
{
    RECT r;
    GetClientRect(win, &r);
    int w = 2 * bar_height;
    MoveWindow(clipboard_button, r.right - 3*w - 26, 4, w, bar_height - 8, TRUE);
    MoveWindow(fullscreen_button, r.right - 2*w - 18, 4, w, bar_height - 8, TRUE);
    MoveWindow(end_button, r.right - w - 10, 4, w, bar_height - 8, TRUE);
}
static LRESULT CALLBACK view_proc(HWND win, UINT msg, WPARAM wp, LPARAM lp)
{
    switch (msg) {
    case WM_SIZE:
        if (bar_height) {
            position_toolbar(win);
            InvalidateRect(win, NULL, FALSE);
        }
        break;
    case WM_DRAWITEM:
        draw_control((DRAWITEMSTRUCT *)lp);
        return TRUE;
    case WM_COMMAND:
        if ((HWND)lp == clipboard_button && clip_caps[MODE_CONNECT]) {
            RECT pos; GetWindowRect(clipboard_button, &pos);
            HMENU m = clipboard_menu(MODE_CONNECT);
            UINT cmd = TrackPopupMenu(m, TPM_LEFTALIGN | TPM_RETURNCMD, pos.left, pos.bottom, 0, win, NULL);
            DestroyMenu(m);
            if (cmd == CLIP_TEXT || cmd == CLIP_FILES) GoClipToggle(MODE_CONNECT, cmd == CLIP_TEXT ? 1 : 2);
            SetFocus(win);
        } else if ((HWND)lp == end_button)
            GoStop(MODE_CONNECT);
        else if ((HWND)lp == fullscreen_button) {
            toggle_fullscreen(win);
            SetFocus(win);
        }
        return 0;
    case WM_GETDLGCODE:
        return DLGC_WANTALLKEYS;
    case WM_ERASEBKGND:
        return TRUE;
    case FRAME: {
        RECT video = surface(win);
        InterlockedExchange(&queued, 0);
        InvalidateRect(win, &video, FALSE);
        return 0;
    }
    case WM_PAINT: {
        PAINTSTRUCT ps;
        HDC dc = BeginPaint(win, &ps);
        RECT r = surface(win);
        int saved = SaveDC(dc);
        ExcludeClipRect(dc, r.left, r.top, r.right, r.bottom);
        RECT margin = ps.rcPaint;
        margin.top = max(margin.top, bar_height);
        FillRect(dc, &margin, (HBRUSH)GetStockObject(BLACK_BRUSH));
        RestoreDC(dc, saved);
        BITMAPINFO bi = {0};
        bi.bmiHeader = (BITMAPINFOHEADER){.biSize = sizeof(BITMAPINFOHEADER),
                                          .biWidth = 1280,
                                          .biHeight = -720,
                                          .biPlanes = 1,
                                          .biBitCount = 32,
                                          .biCompression = BI_RGB};
        EnterCriticalSection(&lock);
        StretchDIBits(dc, r.left, r.top, r.right - r.left, r.bottom - r.top, 0, 0, 1280, 720, pixels,
                      &bi, DIB_RGB_COLORS, SRCCOPY);
        LeaveCriticalSection(&lock);
        if (ps.rcPaint.top < bar_height) {
            RECT bar;
            GetClientRect(win, &bar);
            bar.bottom = bar_height;
            fill(dc, bar, paper);
            bar.bottom -= 2;
            bar.top = bar.bottom;
            bar.bottom += 2;
            fill(dc, bar, accent);
            bar.top = 0;
            bar.left = 12;
            bar.right -= (clip_caps[MODE_CONNECT] ? 6 : 4) * bar_height + 26;
            SelectObject(dc, (HFONT)SendMessageW(dialog, WM_GETFONT, 0, 0));
            SetBkMode(dc, TRANSPARENT);
            SetTextColor(dc, ink);
            DrawTextW(dc, viewed_ip, -1, &bar, DT_SINGLELINE | DT_VCENTER | DT_END_ELLIPSIS);
        }
        EndPaint(win, &ps);
        return 0;
    }
    case WM_CLOSE:
        GoStop(MODE_CONNECT);
        return 0;
    case WM_MOUSEMOVE:
        if (mouse_position(win, lp, buttons != 0))
            GoInput(0, 0, pointer.x, pointer.y);
        return 0;
    case WM_LBUTTONDOWN:
    case WM_RBUTTONDOWN: {
        if (!mouse_position(win, lp, FALSE))
            return 0;
        SetFocus(win);
        if (GetCapture() != win)
            SetCapture(win);
        if (GetCapture() == win) {
            buttons |= msg == WM_LBUTTONDOWN ? MK_LBUTTON : MK_RBUTTON;
            GoInput(0, msg == WM_LBUTTONDOWN ? 9 : 17, pointer.x, pointer.y);
        }
        return 0;
    }
    case WM_LBUTTONUP:
    case WM_RBUTTONUP: {
        UINT button = msg == WM_LBUTTONUP ? MK_LBUTTON : MK_RBUTTON;
        if (buttons & button) {
            mouse_position(win, lp, TRUE);
            release_button(button);
            if (!buttons && GetCapture() == win)
                ReleaseCapture();
        }
        return 0;
    }
    case WM_CAPTURECHANGED:
        release_button(MK_LBUTTON);
        release_button(MK_RBUTTON);
        return 0;
    case WM_MOUSEWHEEL:
        GoInput(0, 3, 0, GET_WHEEL_DELTA_WPARAM(wp) > 0 ? 1 : -1);
        return 0;
    case WM_KEYDOWN:
    case WM_SYSKEYDOWN:
        if (msg == WM_SYSKEYDOWN && wp == VK_F4) {
            GoStop(MODE_CONNECT);
            return 0;
        }
        if (!remote_vkeys) {
            static const BYTE keys[256] = {
                [VK_BACK] = 2, [VK_DOWN] = 6, [VK_ESCAPE] = 8, [VK_LEFT] = 22,
                [VK_RETURN] = 27, [VK_RIGHT] = 28, [VK_TAB] = 31, [VK_UP] = 32
            };
            if (wp < 256 && keys[wp])
                GoInput(2, keys[wp], 0, 0);
            return 0;
        }
        if (wp < 256) {
            held[wp] = TRUE;
            GoInput(1, wp, 1, 0);
        }
        return 0;
    case WM_CHAR:
        if (!remote_vkeys) {
            unsigned ch = (unsigned)wp;
            if (IS_HIGH_SURROGATE(ch)) {
                high_surrogate = (WCHAR)ch;
                return 0;
            }
            if (IS_LOW_SURROGATE(ch)) {
                if (!high_surrogate) return 0;
                ch = 0x10000 + ((high_surrogate - 0xd800) << 10) + (ch - 0xdc00);
            }
            high_surrogate = 0;
            if (ch >= 32 && ch != 127)
                GoInput(3, ch, 0, 0);
        }
        return 0;
    case WM_KEYUP:
    case WM_SYSKEYUP:
        if (wp < 256 && held[wp]) {
            held[wp] = FALSE;
            GoInput(1, wp, 0, 0);
        }
        return 0;
    case WM_KILLFOCUS:
        if (GetCapture() == win)
            ReleaseCapture();
        for (int k = 1; k < 256; k++)
            if (held[k]) {
                held[k] = FALSE;
                GoInput(1, k, 0, 0);
            }
        return 0;
    }
    return DefWindowProcW(win, msg, wp, lp);
}
static BOOL sharing_enabled(void)
{
    return hosting || waiting_to_share;
}

static void refresh_connect_controls(void)
{
    const int ids[] = {TARGET, CONNECT};
    for (unsigned i = 0; i < sizeof(ids) / sizeof(ids[0]); i++)
        EnableWindow(GetDlgItem(dialog, ids[i]), !connecting && !installing_update && !closing);
    InvalidateRect(dialog, NULL, FALSE);
}
static void read_text(int id, char *buf, int n)
{
    WCHAR s[300] = {0};
    GetDlgItemTextW(dialog, id, s, 300);
    if (!WideCharToMultiByte(CP_UTF8, 0, s, -1, buf, n, NULL, NULL))
        buf[0] = 0;
    SecureZeroMemory(s, sizeof(s));
}
static NOTIFYICONDATAW tray;
static BOOL tray_ready, uac_sharing;
static UINT taskbar_created;
static WCHAR session_peer[64];
static unsigned session_id;
static ULONGLONG session_start;
static SYSTEMTIME session_start_local;
static WINDOWPLACEMENT home_before_control;
static HMENU opened_menu;

static void set_sharing_mode(HWND win, BOOL uac, BOOL ready)
{
    sharing_ready = ready;
    WCHAR label[32];
    swprintf(label, ARRAYSIZE(label), L"%ls %ls", uac ? L"UAC 共享" : L"桌面共享", ready ? L"已开启" : L"已关闭");
    SetDlgItemTextW(win, MODE_LABEL, label);
    InvalidateRect(GetDlgItem(win, MODE_LABEL), NULL, FALSE);
}

static void show_home(void)
{
    start_hidden = FALSE;
    ShowWindow(dialog, SW_RESTORE);
    SetForegroundWindow(dialog);
}

static void minimize_home(void)
{
    ShowWindow(dialog, tray_ready ? SW_HIDE : SW_MINIMIZE);
}

static void minimize_home_for_control(void)
{
    home_before_control.length = sizeof(home_before_control);
    if (!GetWindowPlacement(dialog, &home_before_control)) {
        home_before_control.length = 0;
        return;
    }
    if (!IsWindowVisible(dialog))
        home_before_control.showCmd = SW_HIDE;
    else if (!IsIconic(dialog))
        minimize_home();
}

static void restore_home_after_control(void)
{
    if (!home_before_control.length) return;
    WINDOWPLACEMENT previous = home_before_control;
    home_before_control.length = 0;
    if (previous.showCmd == SW_SHOWNORMAL)
        previous.showCmd = SW_SHOWNOACTIVATE;
    else if (previous.showCmd == SW_SHOWMINIMIZED || (previous.showCmd == SW_HIDE && !tray_ready))
        previous.showCmd = SW_SHOWMINNOACTIVE;
    if (previous.showCmd != SW_HIDE) start_hidden = FALSE;
    if (!SetWindowPlacement(dialog, &previous)) ShowWindow(dialog, previous.showCmd);
}

static void queue_sharing(HWND win, BOOL from_logon)
{
    waiting_to_share = TRUE;
    wait_for_host_service = from_logon;
    SetTimer(win, 2, 2500, NULL);
    PostMessageW(win, WM_TIMER, 2, 0);
}

static void cancel_queued_sharing(HWND win)
{
    waiting_to_share = FALSE;
    KillTimer(win, 2);
}

static void stop_sharing(HWND win, const WCHAR *status)
{
    cancel_queued_sharing(win);
    if (hosting) {
        stop_status = status;
        GoStop(MODE_NATIVE);
    } else if (!connecting && !hosting) {
        SetDlgItemTextW(win, STATUS, status);
    }
    refresh_connect_controls();
}

#ifdef LANDESK_SERVICE
static BOOL change_host_service(HWND win, BOOL start)
{
    DWORD error = landesk_set_service(win, start);
    if (!error) return TRUE;
    WCHAR message[128];
    swprintf(message, ARRAYSIZE(message), L"无法%ls LANDeskHost 服务（Windows 错误 %lu）。",
             start ? L"开启" : L"关闭", error);
    MessageBoxW(win, message, L"landesk", MB_OK | MB_ICONWARNING);
    return FALSE;
}
#endif

static void stop_tasks_or_close(HWND win)
{
    if (hosting) GoStop(MODE_NATIVE);
    if (connecting) GoStop(MODE_CONNECT);
    if (!hosting && !connecting) EndDialog(win, 0);
}

static void update_control_menu(HMENU menu)
{
    BOOL has_action = GetMenuState(menu, DISCONNECT_CONTROL, MF_BYCOMMAND) != (UINT)-1;
    if (session_id && !stop_status) {
        if (!has_action)
            InsertMenuW(menu, STOP_SHARING, MF_BYCOMMAND | MF_STRING, DISCONNECT_CONTROL, L"断开控制");
    } else if (has_action) {
        DeleteMenu(menu, DISCONNECT_CONTROL, MF_BYCOMMAND);
    }
}

static void update_sharing_menu(HMENU menu)
{
    BOOL sharing = sharing_enabled();
    BOOL enabled = sharing ? !stop_status && !installing_update : !installing_update && !closing;
    UINT action = sharing ? STOP_SHARING : START_SHARING;
    UINT previous = GetMenuState(menu, STOP_SHARING, MF_BYCOMMAND) != (UINT)-1 ? STOP_SHARING : START_SHARING;
    UINT flags = MF_STRING | (enabled ? MF_ENABLED : MF_GRAYED);
    const WCHAR *label = sharing ? L"停止共享" : L"开启共享";
    if (!ModifyMenuW(menu, previous, MF_BYCOMMAND | flags, action, label))
        AppendMenuW(menu, flags, action, label);
}

static void update_status(void)
{
    WCHAR label[128] = {0};
    if (session_id) {
        unsigned secs = (unsigned)((GetTickCount64() - session_start) / 1000);
        WCHAR duration[24];
        swprintf(duration, ARRAYSIZE(duration), L"%02u:%02u:%02u", secs / 3600, secs / 60 % 60, secs % 60);
        WCHAR details[128];
        swprintf(details, ARRAYSIZE(details), L"开始时间 %02u:%02u:%02u\r\n控制时长 %ls\r\n对方 IP %ls",
                 (unsigned)session_start_local.wHour, (unsigned)session_start_local.wMinute,
                 (unsigned)session_start_local.wSecond, duration, session_peer);
        SetDlgItemTextW(dialog, CONTROL_DETAILS, details);
        if (remote_w)
            swprintf(label, ARRAYSIZE(label), L"正在控制 %.40ls · 正被 %.40ls 控制 · %ls", viewed_ip, session_peer, duration);
        else
            swprintf(label, ARRAYSIZE(label), L"%ls · 正在被控制 · %ls · %ls",
                     uac_sharing ? L"UAC 共享" : L"普通共享", session_peer, duration);
        if (!installing_update && !checking_update) SetDlgItemTextW(dialog, STATUS, label);
    } else {
        SetDlgItemTextW(dialog, CONTROL_DETAILS, L"");
        GetDlgItemTextW(dialog, STATUS, label, 128);
    }
    ShowWindow(GetDlgItem(dialog, CONTROL_STATE), session_id ? SW_SHOWNA : SW_HIDE);
    ShowWindow(GetDlgItem(dialog, CONTROL_DETAILS), session_id ? SW_SHOWNA : SW_HIDE);
    if (opened_menu) {
        ModifyMenuW(opened_menu, TRAY_STATUS, MF_BYCOMMAND | MF_STRING | MF_GRAYED, TRAY_STATUS, label);
        update_sharing_menu(opened_menu);
        update_control_menu(opened_menu);
    }
    tray.hIcon = session_id && controlled_icon ? controlled_icon : small_icon;
    lstrcpynW(tray.szTip, L"landesk · ", ARRAYSIZE(tray.szTip));
    lstrcpynW(tray.szTip + wcslen(tray.szTip), label, ARRAYSIZE(tray.szTip) - wcslen(tray.szTip));
    if (tray_ready) Shell_NotifyIconW(NIM_MODIFY, &tray);
}

static void begin_sharing(HWND win, char *address)
{
    cancel_queued_sharing(win);
#ifdef LANDESK_SERVICE
    if (!change_host_service(win, TRUE)) {
        SetDlgItemTextW(win, STATUS, L"共享未开启");
        update_status();
        return;
    }
#endif
    hosting = TRUE;
    EnableWindow(GetDlgItem(win, REFRESH_PASSWORD), FALSE);
    SetDlgItemTextW(win, STATUS, L"正在开启共享…");
    update_status();
    GoBegin(service_host ? MODE_REQUIRE_UAC : MODE_NATIVE, address, "");
}

static void register_tray(void)
{
    tray = (NOTIFYICONDATAW){.cbSize = sizeof(tray), .hWnd = dialog, .uID = 1,
        .uFlags = NIF_ICON | NIF_MESSAGE | NIF_TIP | NIF_SHOWTIP, .uCallbackMessage = TRAY_EVENT,
        .hIcon = session_id && controlled_icon ? controlled_icon : small_icon};
    tray_ready = Shell_NotifyIconW(NIM_ADD, &tray);
    if (tray_ready) {
        tray.uVersion = NOTIFYICON_VERSION_4;
        Shell_NotifyIconW(NIM_SETVERSION, &tray);
    }
    update_status();
}

static void open_menu(BOOL from_tray, POINT position)
{
    HMENU menu = CreatePopupMenu();
    if (!menu) return;
    int adapter_pos = -1;
    const WCHAR *quit_label = L"关闭软件";
    if (from_tray) {
        WCHAR status[128];
        GetDlgItemTextW(dialog, STATUS, status, 128);
        AppendMenuW(menu, MF_GRAYED, TRAY_STATUS, status);
        AppendMenuW(menu, MF_SEPARATOR, 0, NULL);
        AppendMenuW(menu, MF_STRING, OPEN_HOME, L"打开主界面");
        SetMenuDefaultItem(menu, OPEN_HOME, FALSE);
    } else {
        if (adapters && GetMenuItemCount(adapters) > 1) {
            adapter_pos = GetMenuItemCount(menu);
            AppendMenuW(menu, MF_POPUP | (hosting || waiting_to_share ? MF_GRAYED : 0), (UINT_PTR)adapters, L"本机网卡");
        }

        AppendMenuW(menu, MF_STRING, MINIMIZE_HOME, tray_ready ? L"最小化到托盘" : L"最小化");
    }
    AppendMenuW(menu, MF_SEPARATOR, 0, NULL);
    update_sharing_menu(menu);
    update_control_menu(menu);
    if (connecting) AppendMenuW(menu, MF_STRING, VIEW_DISCONNECT, L"断开连接");
#ifdef LANDESK_SERVICE
    quit_label = L"关闭软件和服务";
    BOOL service_running = landesk_service_status() == ERROR_SUCCESS;
    if (!service_running)
        AppendMenuW(menu, MF_STRING | (installing_update ? MF_GRAYED : 0), START_SERVICE, L"开启服务");
    AppendMenuW(menu, MF_STRING | (!installing_update && (service_running || sharing_enabled()) ? 0 : MF_GRAYED),
                STOP_SERVICE, L"关闭服务");
    AppendMenuW(menu, MF_STRING | (GoSharingAtLogon() ? MF_CHECKED : 0), START_AT_LOGON, L"开机自启动（登录后）");
#endif
    if (clip_caps[MODE_NATIVE])
        AppendMenuW(menu, MF_POPUP, (UINT_PTR)clipboard_menu(MODE_NATIVE), L"本机共享剪贴板");
    if (clip_caps[MODE_CONNECT])
        AppendMenuW(menu, MF_POPUP, (UINT_PTR)clipboard_menu(MODE_CONNECT), L"远端连接剪贴板");
    AppendMenuW(menu, MF_STRING, HELP, L"使用帮助");
#ifdef LANDESK_SERVICE
    AppendMenuW(menu, MF_STRING, ABOUT_LANDESK, L"关于 LANDesk");
#endif
    AppendMenuW(menu, MF_SEPARATOR, 0, NULL);
    AppendMenuW(menu, MF_STRING, QUIT_APP, from_tray ? L"退出 landesk" : quit_label);
    SetForegroundWindow(dialog);
    opened_menu = menu;
    UINT command = TrackPopupMenu(menu, TPM_RETURNCMD | TPM_RIGHTBUTTON | TPM_RIGHTALIGN,
                                  position.x, position.y, 0, dialog, NULL);
    opened_menu = NULL;
    if (adapter_pos >= 0) RemoveMenu(menu, adapter_pos, MF_BYPOSITION);
    DestroyMenu(menu);
    PostMessageW(dialog, WM_NULL, 0, 0);
    if (command == DISCONNECT_CONTROL) SendMessageW(dialog, WM_COMMAND, command, 0);
    else if (command) PostMessageW(dialog, WM_COMMAND, command, 0);
}

#ifdef LANDESK_SERVICE
#define AS_TEXT_(value) #value
#define AS_TEXT(value) AS_TEXT_(value)
#define AS_WIDE_(value) L##value
#define AS_WIDE(value) AS_WIDE_(value)
#define RELEASE_TAG AS_WIDE(AS_TEXT(LANDESK_RELEASE_TAG))
#define SOURCE_URL L"https://github.com/SwackSun/landesk/releases/download/" RELEASE_TAG L"/landesk-" RELEASE_TAG L"-sources.tar.gz"

static HRESULT CALLBACK about_link(HWND win, UINT notification, WPARAM wp, LPARAM lp, LONG_PTR context)
{
    if (notification == TDN_HYPERLINK_CLICKED) {
        const wchar_t *url = (const wchar_t *)lp;
        if ((INT_PTR)ShellExecuteW(win, L"open", url, NULL, NULL, SW_SHOWNORMAL) <= 32)
            MessageBoxW(win, url, L"无法打开链接", MB_ICONWARNING);
    }
    return S_OK;
}

static void show_about(HWND win)
{
    TASKDIALOGCONFIG about = {
        .cbSize = sizeof(about), .hwndParent = win,
        .dwFlags = TDF_ENABLE_HYPERLINKS | TDF_POSITION_RELATIVE_TO_WINDOW,
        .dwCommonButtons = TDCBF_CLOSE_BUTTON,
        .pszWindowTitle = L"关于 LANDesk", .pszMainInstruction = L"LANDesk " RELEASE_TAG,
        .pszContent = L"This Application uses Sciter Engine (<a href=\"https://sciter.com/\">http://sciter.com/</a>), copyright Terra Informatica Software, Inc.\n\n"
            L"We thank the RustDesk project and its contributors for making their remote desktop software open source.\n\n"
            L"<a href=\"" SOURCE_URL L"\">下载此版本对应源码和构建脚本</a>",
        .pfCallback = about_link
    };
    TaskDialogIndirect(&about, NULL, NULL, NULL);
}

static void check_update(BOOL manual)
{
    if (checking_update || installing_update) return;
    char current[] = AS_TEXT(LANDESK_PACKAGE_VERSION);
    checking_update = TRUE;
    ShowWindow(GetDlgItem(dialog, INSTALL_UPDATE), SW_HIDE);
    ShowWindow(GetDlgItem(dialog, CHECK_UPDATE), SW_SHOWNA);
    EnableWindow(GetDlgItem(dialog, CHECK_UPDATE), FALSE);
    if (manual) SetDlgItemTextW(dialog, CHECK_UPDATE, L"检查中…");
    GoCheckUpdate(current, manual);
}
#endif

#include "pages_windows.h"
#include "workspace_windows.h"

static INT_PTR CALLBACK home(HWND win, UINT msg, WPARAM wp, LPARAM lp)
{
    if (taskbar_created && msg == taskbar_created) {
        register_tray();
        if (!tray_ready && !IsWindowVisible(win)) ShowWindow(win, SW_SHOWMINNOACTIVE);
        return TRUE;
    }
    if (show_existing && msg == show_existing) {
        show_home();
        return TRUE;
    }
    switch (msg) {
    case WM_INITDIALOG: {
        dialog = win;
        set_sharing_mode(win, service_host, FALSE);
        adapters = CreatePopupMenu();
        clip_watch_desktop(1);
        taskbar_created = RegisterWindowMessageW(L"TaskbarCreated");
        register_tray();
        brand_font = heading(win, 12);
        value_font = heading(win, 10);
        SendDlgItemMessageW(win, LOCAL_IP, WM_SETFONT, (WPARAM)value_font, FALSE);
        SendDlgItemMessageW(win, LOCAL_IP, EM_SETMARGINS, EC_LEFTMARGIN | EC_RIGHTMARGIN, 0);
        SendDlgItemMessageW(win, SHARE_PASSWORD, WM_SETFONT, (WPARAM)value_font, FALSE);
        SendDlgItemMessageW(win, BRAND, WM_SETFONT, (WPARAM)brand_font, FALSE);
        WCHAR hostname[MAX_COMPUTERNAME_LENGTH + 1];
        DWORD hostname_len = ARRAYSIZE(hostname);
        if (GetComputerNameW(hostname, &hostname_len)) SetDlgItemTextW(win, BRAND, hostname);
        HWND tip = CreateWindowExW(WS_EX_TOPMOST, TOOLTIPS_CLASSW, NULL, WS_POPUP | TTS_ALWAYSTIP,
                                   CW_USEDEFAULT, CW_USEDEFAULT, CW_USEDEFAULT, CW_USEDEFAULT,
                                   win, NULL, GetModuleHandleW(NULL), NULL);
        if (tip) {
            TOOLINFOW tool = {.cbSize = sizeof(tool), .uFlags = TTF_IDISHWND | TTF_SUBCLASS, .hwnd = win,
                              .uId = (UINT_PTR)GetDlgItem(win, REFRESH_PASSWORD), .lpszText = L"刷新连接码"};
            SendMessageW(tip, TTM_ADDTOOLW, 0, (LPARAM)&tool);
        }
        init_pages(win);
        workspace_theme(win);
        SetWindowPos(win, NULL, 0, 0, unit(win,780), unit(win,500), SWP_NOMOVE|SWP_NOZORDER);
        layout_workspace(win);
        SendMessageW(win, DM_SETDEFID, CONNECT, 0);
        SendMessageW(win, WM_SETICON, ICON_BIG, (LPARAM)icon);
        SendMessageW(win, WM_SETICON, ICON_SMALL, (LPARAM)small_icon);
        SendDlgItemMessageW(win, TARGET, EM_SETLIMITTEXT, 260, 0);
        SendDlgItemMessageW(win, TARGET, EM_SETCUEBANNER, TRUE, (LPARAM)L"IP 或域名");
        viewer =
            CreateWindowW(L"LANDeskViewer", L"landesk · 远程桌面", WS_OVERLAPPEDWINDOW | WS_CLIPCHILDREN, CW_USEDEFAULT,
                          CW_USEDEFAULT, 1000, 620, NULL, NULL, GetModuleHandleW(NULL), NULL);
        if (!viewer) {
            EndDialog(win, 1);
            return TRUE;
        }
        bar_height = dialog_box(win, 0, 0, 1, 22).bottom;
        fullscreen_button = CreateWindowW(L"BUTTON", L"全屏", WS_CHILD | WS_VISIBLE | BS_OWNERDRAW,
            0, 0, 0, 0, viewer, (HMENU)VIEW_FULLSCREEN, GetModuleHandleW(NULL), NULL);
        end_button = CreateWindowW(L"BUTTON", L"断开连接", WS_CHILD | WS_VISIBLE | BS_OWNERDRAW,
            0, 0, 0, 0, viewer, (HMENU)VIEW_DISCONNECT, GetModuleHandleW(NULL), NULL);
        clipboard_button = CreateWindowW(L"BUTTON", L"剪贴板", WS_CHILD | BS_OWNERDRAW, 0, 0, 0, 0,
            viewer, (HMENU)VIEW_CLIPBOARD, GetModuleHandleW(NULL), NULL);
        WPARAM font = (WPARAM)SendMessageW(win, WM_GETFONT, 0, 0);
        SendMessageW(clipboard_button, WM_SETFONT, font, TRUE);
        SendMessageW(fullscreen_button, WM_SETFONT, font, TRUE);
        SendMessageW(end_button, WM_SETFONT, font, TRUE);
        position_toolbar(viewer);
        refresh_connect_controls();
        GoInit();
#ifdef LANDESK_SERVICE
        DWORD service_start = 0, size = sizeof(service_start);
        RegGetValueW(HKEY_LOCAL_MACHINE, L"SYSTEM\\CurrentControlSet\\Services\\LANDeskHost",
                     L"Start", RRF_RT_REG_DWORD, NULL, &service_start, &size);
        if (service_start != SERVICE_DISABLED)
#endif
            queue_sharing(win, start_hidden && tray_ready);
#ifdef LANDESK_SERVICE
        check_update(FALSE);
#endif
        SetFocus(GetDlgItem(win, TARGET));
        return FALSE;
    }
    case WM_WINDOWPOSCHANGING:
        if (start_hidden && tray_ready)
            ((WINDOWPOS *)lp)->flags &= ~SWP_SHOWWINDOW;
        return FALSE;
    case WM_ERASEBKGND:
        return TRUE;
    case WM_PAINT:
        paint_home(win);
        return TRUE;
    case WM_SIZE:
        if (GetDlgItem(win, STATUS)) layout_workspace(win);
        return FALSE;
    case WM_GETMINMAXINFO:
        if (GetDlgItem(win, TARGET)) {
            MINMAXINFO *m = (MINMAXINFO *)lp;
            m->ptMinTrackSize.x = unit(win,700);
            m->ptMinTrackSize.y = unit(win,400);
            return TRUE;
        }
        return FALSE;
    case WM_SETTINGCHANGE:
    case WM_SYSCOLORCHANGE:
        workspace_theme(win);
        return FALSE;
    case WM_CTLCOLORDLG:
    case WM_CTLCOLOREDIT:
    case WM_CTLCOLORSTATIC:
    case WM_CTLCOLORLISTBOX:
        return workspace_brush(win, (HDC)wp, (HWND)lp);
    case WM_NOTIFY:
        return page_notify(win, (NMHDR *)lp);
    case WM_DRAWITEM:
        draw_control((DRAWITEMSTRUCT *)lp);
        return TRUE;
    case WM_COMMAND: {
        int id = LOWORD(wp);
        if (id == TARGET && (HIWORD(wp) == EN_SETFOCUS || HIWORD(wp) == EN_KILLFOCUS))
            InvalidateRect(win, NULL, FALSE);
        if (id == IDCANCEL || closing) return TRUE;
#ifdef LANDESK_SERVICE
        if (id == ABOUT_LANDESK) { show_about(win); return TRUE; }
        if (id == CHECK_UPDATE) {
            check_update(TRUE);
            return TRUE;
        }
        if (id == INSTALL_UPDATE) {
            if (!installing_update && !checking_update) {
                installing_update = TRUE;
                ShowWindow(GetDlgItem(win, INSTALL_UPDATE), SW_HIDE);
                EnableWindow(GetDlgItem(win, CHECK_UPDATE), FALSE);
                EnableWindow(GetDlgItem(win, CONNECT), FALSE);
                SetDlgItemTextW(win, STATUS, L"正在下载并校验安装包，安装完成后将重新打开 landesk");
                GoInstallUpdate();
            }
            return TRUE;
        }
        if (id == START_SERVICE || id == STOP_SERVICE) {
            if (installing_update) return TRUE;
            BOOL start = id == START_SERVICE;
            if (change_host_service(win, start)) {
                const WCHAR *status = start ? L"服务已开启" : L"服务已关闭";
                if (!start && sharing_enabled()) stop_sharing(win, status);
                else if (!connecting && !hosting) SetDlgItemTextW(win, STATUS, status);
                update_status();
            }
            return TRUE;
        }
        if (id == START_AT_LOGON) {
            int enabled = GoToggleSharingAtLogon();
            if (enabled < 0) {
                MessageBoxW(win, L"无法保存开机自启动设置。", L"landesk", MB_OK | MB_ICONWARNING);
            } else if (!hosting && !waiting_to_share && !installing_update) {
                SetDlgItemTextW(win, STATUS, enabled ? L"开机自启动已开启" : L"开机自启动已关闭");
                update_status();
            }
            return TRUE;
        }
#endif
        if (id >= FIRST_ADAPTER && adapters && id - FIRST_ADAPTER < GetMenuItemCount(adapters) &&
            !hosting && !waiting_to_share) {
            WCHAR address[32];
            if (GetMenuStringW(adapters, id, address, ARRAYSIZE(address), MF_BYCOMMAND)) {
                SetDlgItemTextW(win, LOCAL_IP, address);
                CheckMenuRadioItem(adapters, FIRST_ADAPTER, FIRST_ADAPTER + GetMenuItemCount(adapters) - 1, id, MF_BYCOMMAND);
            }
            return TRUE;
        }
        if (id == IDOK) id = CONNECT;
        if (id == STOP_SHARING) {
            if (sharing_enabled() && !stop_status) {
                stop_sharing(win, L"共享已停止");
                update_status();
            }
            return TRUE;
        }
        if (id == START_SHARING) {
            if (hosting || waiting_to_share || installing_update) return TRUE;
            char address[32];
            read_text(LOCAL_IP, address, sizeof(address));
            if (*address) begin_sharing(win, address);
            else queue_sharing(win, FALSE);
            return TRUE;
        }
        if (id == CONNECT) {
            if (installing_update || connecting || closing) return TRUE;
            if (!prepare_connection(win)) return TRUE;
            if (closing || installing_update || !IsWindow(win)) {
                SecureZeroMemory(&requested, sizeof(requested));
                return TRUE;
            }
            start_requested(win);
            return TRUE;
        }
        if (id == PICK_ADAPTER) {
            if (hosting || waiting_to_share) {
                SetDlgItemTextW(win, STATUS, L"请先停止共享，再切换本机网卡");
                return TRUE;
            }
            RECT r;
            GetWindowRect(GetDlgItem(win, PICK_ADAPTER), &r);
            UINT cmd = TrackPopupMenu(adapters, TPM_RETURNCMD, r.left, r.bottom, 0, win, NULL);
            if (cmd) PostMessageW(win, WM_COMMAND, cmd, 0);
            return TRUE;
        }
        if (id == MORE) {
            RECT r;
            GetWindowRect(GetDlgItem(win, MORE), &r);
            open_menu(FALSE, (POINT){r.right, r.bottom});
            return TRUE;
        }
        if (id == OPEN_HOME) { show_home(); return TRUE; }
        if (id == CLIP_TEXT || id == CLIP_FILES) { GoClipToggle(MODE_CONNECT, id == CLIP_TEXT ? 1 : 2); return TRUE; }
        if (id == HOST_CLIP_TEXT || id == HOST_CLIP_FILES) { GoClipToggle(MODE_NATIVE, id == HOST_CLIP_TEXT ? 1 : 2); return TRUE; }
        if (id == HELP) {
            MessageBoxW(win, L"共享自己的桌面\n打开程序时自动开启共享，首次连接时输入本机当前显示的连接码。「⋯」和托盘菜单可停止或开启共享。被控时可点「断开控制」结束本次会话。\n\n"
                L"连接其他设备\n输入对方的 IP 或域名并点击「连接」，也可在「全部设备」中连接已保存的设备。\n\n"
#ifdef LANDESK_SERVICE
                L"UAC 共享\n控制端输入本窗口显示的六位连接码。配对后自动换码，也可点击「刷新」。Zero 选择 Connect to PC 后自动连接 Windows UAC 桌面。",
#else
                L"普通共享\nLite 共享当前桌面，出现 UAC 提示时由本机用户操作。",
#endif
                L"landesk · 使用帮助", MB_OK | MB_ICONINFORMATION);
            return TRUE;
        }
        if (id == MINIMIZE_HOME) { minimize_home(); return TRUE; }
        if (id == REFRESH_PASSWORD) {
            GoRefresh(1);
            return TRUE;
        }
        if (id == VIEW_DISCONNECT) {
            if (connecting) GoStop(MODE_CONNECT);
            return TRUE;
        }
        if (id == DISCONNECT_CONTROL) {
            if (session_id && !stop_status) GoDisconnect(session_id);
            return TRUE;
        }
        if (id == REFRESH_DEVICES) { GoReload(); return TRUE; }
        if (id == QUIT_APP) {
#ifdef LANDESK_SERVICE
            if (!change_host_service(win, FALSE)) return TRUE;
#endif
            closing = TRUE;
            cancel_queued_sharing(win);
            if (installing_update) {
                close_after_update = TRUE;
                GoCancelUpdate();
            } else {
                stop_tasks_or_close(win);
            }
            return TRUE;
        }
        break;
    }
    case UPDATE_RESULT: {
        const WCHAR *text = (WCHAR *)lp;
        if (wp == UPDATE_PROGRESS) {
            if (installing_update && !close_after_update) SetDlgItemTextW(win, STATUS, text);
            free((void *)lp);
            return TRUE;
        }
        checking_update = FALSE;
        if (wp == UPDATE_EXIT || close_after_update) {
            close_after_update = FALSE;
            free((void *)lp);
            closing = TRUE;
            cancel_queued_sharing(win);
            stop_tasks_or_close(win);
            return TRUE;
        }
        if (installing_update) {
            installing_update = FALSE;
            refresh_connect_controls();
        }
        SetDlgItemTextW(win, CHECK_UPDATE, L"检查更新");
        EnableWindow(GetDlgItem(win, CHECK_UPDATE), TRUE);
        ShowWindow(GetDlgItem(win, CHECK_UPDATE), wp == UPDATE_OFFER || wp == UPDATE_RETRY ? SW_HIDE : SW_SHOWNA);
        if (wp == UPDATE_OFFER || wp == UPDATE_RETRY) {
            if (wp == UPDATE_OFFER) SetDlgItemTextW(win, INSTALL_UPDATE, text);
            ShowWindow(GetDlgItem(win, INSTALL_UPDATE), SW_SHOWNA);
            EnableWindow(GetDlgItem(win, INSTALL_UPDATE), TRUE);
        }
        if (wp != UPDATE_OFFER && *text) SetDlgItemTextW(win, STATUS, text);
        free((void *)lp);
        return TRUE;
    }
    case CONTROLLED:
        if (stop_status || closing) {
            free((void *)lp);
            return TRUE;
        }
        BOOL was_controlled = session_id != 0;
        session_id = (unsigned)wp;
        lstrcpynW(session_peer, (WCHAR *)lp, ARRAYSIZE(session_peer));
        free((void *)lp);
        if (!session_id) {
            KillTimer(win, 1);
            if (was_controlled) SetDlgItemTextW(win, STATUS, remote_w ? L"正在控制远端设备 · 本机共享已开启" : L"共享已开启 · 等待连接");
            update_status();
            if (was_controlled) restore_home_after_control();
            return TRUE;
        }
        session_start = GetTickCount64();
        GetLocalTime(&session_start_local);
        SetTimer(win, 1, 1000, NULL);
        update_status();
        if (!was_controlled) minimize_home_for_control();
        return TRUE;
    case WM_TIMER:
        if (wp == 2 && waiting_to_share) {
            if (!hosting && !closing && !installing_update) {
#ifdef LANDESK_SERVICE
                if (wait_for_host_service && service_host && landesk_service_status() != ERROR_SUCCESS) {
                    SetDlgItemTextW(win, STATUS, L"正在等待 LANDeskHost 服务开启");
                    update_status();
                    return TRUE;
                }
#endif
                char *addr = GoRestoreAddress();
                if (addr && *addr) {
                    WCHAR *v = wide(addr);
                    if (v) { SetDlgItemTextW(win, LOCAL_IP, v); free(v); }
                    begin_sharing(win, addr);
                } else {
                    SetDlgItemTextW(win, STATUS, L"等待共享网卡连接");
                    update_status();
                }
                free(addr);
            }
            return TRUE;
        }
        if (wp != 1) return FALSE;
        update_status();
        return TRUE;
    case WM_SYSCOMMAND:
        if ((wp & 0xfff0) == SC_MINIMIZE && tray_ready) {
            minimize_home();
            return TRUE;
        }
        break;
    case TRAY_EVENT:
        if (closing) return TRUE;
        switch (LOWORD(lp)) {
        case NIN_SELECT: case NIN_KEYSELECT: case WM_LBUTTONUP:
            show_home();
            break;
        case WM_CONTEXTMENU: case WM_RBUTTONUP: {
            POINT pos;
            GetCursorPos(&pos);
            open_menu(TRUE, pos);
            break;
        }
        }
        return TRUE;
    case VIEW:
        GetDlgItemTextW(win, TARGET, viewed_ip, 261);
        remote_w = LOWORD(wp);
        remote_vkeys = HIWORD(wp);
        high_surrogate = 0;
        remote_h = (int)lp;
        update_status();
        EnterCriticalSection(&lock);
        memset(pixels, 0, sizeof(pixels));
        LeaveCriticalSection(&lock);
        ShowWindow(viewer, SW_SHOWNORMAL);
        SetForegroundWindow(viewer);
        SetFocus(viewer);
        return TRUE;
    case ITEM: {
        WCHAR *v = (WCHAR *)lp;
        int id = (int)wp;
        if (id == LOCAL_IP && *v) {
            int n = adapters ? GetMenuItemCount(adapters) : 0;
            if (adapters) AppendMenuW(adapters, MF_STRING | (n == 0 ? MF_CHECKED : 0), FIRST_ADAPTER + n, v);
            if (!GetWindowTextLengthW(GetDlgItem(win, LOCAL_IP))) SetDlgItemTextW(win, LOCAL_IP, v);
        }
        if (id == TARGET || id == RECENT || id == TABLE_END) page_item(win, id, v);
        free(v);
        return TRUE;
    }
    case CLIP_OPTIONS:
        if (HIWORD(wp) > MODE_NATIVE) return TRUE;
        clip_caps[HIWORD(wp)] = LOWORD(wp);
        clip_enabled[HIWORD(wp)] = (unsigned)lp;
        ShowWindow(clipboard_button, clip_caps[MODE_CONNECT] ? SW_SHOWNA : SW_HIDE);
        InvalidateRect(viewer, NULL, FALSE);
        return TRUE;
    case HOST_MODE:
        if (!hosting || stop_status || closing) return TRUE;
        uac_sharing = (BOOL)wp;
        set_sharing_mode(win, uac_sharing, TRUE);
        EnableWindow(GetDlgItem(win, REFRESH_PASSWORD), TRUE);
        return TRUE;
    case SECRETS:
        SetDlgItemTextW(win, (int)wp, (WCHAR *)lp);
        free((void *)lp);
        return TRUE;
    case NOTICE:
        SetDlgItemTextW(win, STATUS, (WCHAR *)lp);
        free((void *)lp);
        update_status();
        return TRUE;
    case HOST_DONE:
        hosting = FALSE;
        KillTimer(win, 1);
        session_id = 0;
        set_sharing_mode(win, service_host, FALSE);
        EnableWindow(GetDlgItem(win, REFRESH_PASSWORD), TRUE);
        SetDlgItemTextW(win, STATUS, stop_status ? stop_status : (WCHAR *)lp);
        free((void *)lp);
        stop_status = NULL;
        update_status();
        if (!closing) restore_home_after_control();
        if (closing && !connecting && !close_after_update) EndDialog(win, 0);
        return TRUE;
    case TASK_DONE:
        connecting = FALSE;
        SetDlgItemTextW(win, STATUS, (WCHAR *)lp);
        free((void *)lp);
        if (fullscreen) toggle_fullscreen(viewer);
        ShowWindow(viewer, SW_HIDE);
        remote_w = remote_h = 0;
        refresh_connect_controls();
        update_status();
        if (closing) {
            if (!hosting && !close_after_update) EndDialog(win, 0);
        } else if (wp && !installing_update) {
            requested.pairing_changed = TRUE;
            requested.cached = 0;
            if (prompt_password(win) && !closing && !installing_update)
                start_requested(win);
            else
                SecureZeroMemory(&requested, sizeof(requested));
        } else {
            SecureZeroMemory(&requested, sizeof(requested));
        }
        return TRUE;
    case WM_DESTROY:
        SecureZeroMemory(&requested, sizeof(requested));
        clip_watch_desktop(0);
        if (adapters) DestroyMenu(adapters);
        KillTimer(win, 1);
        KillTimer(win, 2);
        if (tray_ready) Shell_NotifyIconW(NIM_DELETE, &tray);
        DeleteObject(brand_font);
        DeleteObject(value_font);
        return TRUE;
    case WM_ENDSESSION:
        if (wp) {
            closing = TRUE;
            stop_tasks_or_close(win);
        }
        return TRUE;
    case WM_CLOSE:
        if (!closing) minimize_home();
        return TRUE;
    }
    return FALSE;
}
int ui_run(int tray_start)
{
    start_hidden = tray_start != 0;
#ifdef LANDESK_SERVICE
    show_existing = RegisterWindowMessageW(L"LANDesk.ShowSharingWindow");
    HANDLE instance_lock = CreateMutexW(NULL, FALSE, L"Local\\LANDesk.SharingWindow");
    if (instance_lock && GetLastError() == ERROR_ALREADY_EXISTS) {
        if (!tray_start) {
            HWND existing = FindWindowW(L"#32770", L"landesk · 局域网远控");
            if (existing) PostMessageW(existing, show_existing, 0, 0);
            else {
                HWND update = FindWindowW(NULL, L"LANDesk 更新");
                if (update) {
                    ShowWindow(update, SW_RESTORE);
                    SetForegroundWindow(update);
                }
            }
        }
        CloseHandle(instance_lock);
        return 0;
    }
#endif
    INITCOMMONCONTROLSEX controls = { sizeof(controls), ICC_LISTVIEW_CLASSES | ICC_TREEVIEW_CLASSES | ICC_TAB_CLASSES };
    InitCommonControlsEx(&controls);
    SetProcessDPIAware();
    InitializeCriticalSection(&lock);
    HINSTANCE instance = GetModuleHandleW(NULL);
    icon = LoadIconW(instance, MAKEINTRESOURCEW(APP_ICON));
    small_icon = LoadImageW(instance, MAKEINTRESOURCEW(APP_ICON), IMAGE_ICON,
                            GetSystemMetrics(SM_CXSMICON), GetSystemMetrics(SM_CYSMICON), LR_SHARED);
    if (!small_icon) small_icon = icon;
    controlled_icon = LoadImageW(instance, MAKEINTRESOURCEW(CONTROLLED_ICON), IMAGE_ICON,
                                 GetSystemMetrics(SM_CXSMICON), GetSystemMetrics(SM_CYSMICON), LR_SHARED);
    WNDCLASSW cls = {.lpfnWndProc = view_proc,
                     .hInstance = instance,
                     .hIcon = icon,
                     .hCursor = LoadCursor(NULL, IDC_ARROW),
                     .lpszClassName = L"LANDeskViewer",
                     .hbrBackground = (HBRUSH)GetStockObject(BLACK_BRUSH)};
    if (!RegisterClassW(&cls))
        return 1;
    return DialogBoxParamW(instance, MAKEINTRESOURCEW(DLG_MAIN), NULL, home, 0) == -1 ? 1 : 0;
}
