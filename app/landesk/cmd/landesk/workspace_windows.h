// The main dialog uses font-scaled logical pixels. Its native controls retain their IDs.
static int unit(HWND win, int px)
{
    RECT font = dialog_box(win, 0, 0, 100, 100);
    // 100 vertical dialog units = 12.5 lines of the current dialog font.
    return MulDiv(px, font.bottom, 212);
}

// Keep native keyboard navigation, sizing and accessibility while drawing the tab strip.
static LRESULT CALLBACK workspace_strip(HWND control, UINT msg, WPARAM wp, LPARAM lp, UINT_PTR id, DWORD_PTR data)
{
    if (msg == WM_ERASEBKGND)
        return TRUE;
    if (msg != WM_PAINT && msg != WM_PRINTCLIENT)
        return DefSubclassProc(control, msg, wp, lp);
    PAINTSTRUCT ps;
    HDC dc = msg == WM_PAINT ? BeginPaint(control, &ps) : (HDC)wp;
    RECT rect;
    GetClientRect(control, &rect);
    fill(dc, rect, paper);
    HGDIOBJ old = SelectObject(dc, (HFONT)SendMessageW(control, WM_GETFONT, 0, 0));
    SetBkMode(dc, TRANSPARENT);
    fill(dc, (RECT){0, rect.bottom - 1, rect.right, rect.bottom}, line);
    int selected = TabCtrl_GetCurSel(control);
    int count = TabCtrl_GetItemCount(control);
    for (int i = 0; i < count; i++) {
        WCHAR caption[128] = {0};
        RECT cell;
        TCITEMW item = {.mask = TCIF_TEXT, .pszText = caption, .cchTextMax = ARRAYSIZE(caption)};
        TabCtrl_GetItem(control, i, &item);
        TabCtrl_GetItemRect(control, i, &cell);
        SetTextColor(dc, selected == i ? accent : muted);
        DrawTextW(dc, caption, -1, &cell,
                  DT_CENTER | DT_SINGLELINE | DT_VCENTER | DT_END_ELLIPSIS);
        if (i == selected) {
            fill(dc, (RECT){cell.left + 3, rect.bottom - unit(dialog, 2), cell.right - 3, rect.bottom}, accent);
            if (GetFocus() == control) {
                InflateRect(&cell, -2, -3);
                DrawFocusRect(dc, &cell);
            }
        }
    }
    if (old)
        SelectObject(dc, old);
    if (msg == WM_PAINT)
        EndPaint(control, &ps);
    return 0;
}

static void table_spacing(HWND table, int height)
{
    HIMAGELIST old = ListView_GetImageList(table, LVSIL_SMALL);
    int w, h;
    if (old && ImageList_GetIconSize(old, &w, &h) && h == height)
        return;
    HIMAGELIST spacing = ImageList_Create(1, height, ILC_COLOR32, 1, 1);
    if (spacing) {
        old = ListView_SetImageList(table, spacing, LVSIL_SMALL);
        if (old)
            ImageList_Destroy(old);
    }
}

// Size secondary columns to their text. Extra width belongs to the computer name.
static void layout_tables(HWND win)
{
    HWND devices = GetDlgItem(win, RECENT), history = GetDlgItem(win, SESSIONS);
    int pad = 2 * unit(win, 5);
    int timestamp = ListView_GetStringWidth(devices, L"2000-00-00 00:00:00") + pad;
    int action = ListView_GetStringWidth(devices, L"连接") + 2 * pad;
    int os = max(ListView_GetStringWidth(devices, L"Windows"), ListView_GetStringWidth(devices, L"系统")) + pad;
    RECT bounds;
    GetClientRect(devices, &bounds);
    int device_widths[] = {max(unit(win, 70), bounds.right - timestamp - os - 2 * action - 1),
                           os, timestamp, action, action};
    for (int i = 0; i < ARRAYSIZE(device_widths); ++i)
        ListView_SetColumnWidth(devices, i, device_widths[i]);

    int direction = ListView_GetStringWidth(history, L"↙ 被控") + unit(win, 19) + pad;
    int elapsed = ListView_GetStringWidth(history, L"00:00:00") + pad;
    GetClientRect(history, &bounds);
    int name = max(unit(win, 70), bounds.right - direction - elapsed - timestamp - history_ip_width - pad - 1);
    int history_widths[] = {direction, name, history_ip_width + pad, timestamp, elapsed};
    for (int i = 0; i < ARRAYSIZE(history_widths); ++i)
        ListView_SetColumnWidth(history, i, history_widths[i]);
}

static void layout_workspace(HWND win)
{
    RECT r;
    GetClientRect(win, &r);
    int u = unit(win, 100);
    if (u < 1)
        return;
    int width = MulDiv(r.right, 100, u), height = MulDiv(r.bottom, 100, u);
    int rail = width < 740 ? 164 : width < 860 ? 170 : 192, left = rail + 15, right = width - 15;
    int footer = height - 34, action = right - 119;
    int refresh_x = right - 54;
    rail_width = MulDiv(rail, u, 100);
    footer_top = MulDiv(footer, u, 100);
    struct placement {
        int id, x, y, w, h;
    } controls[] = {{HOST_LABEL, 14, 14, rail - 28, 18},
                    {BRAND, 14, 33, rail - 28, 29},
                    {LOCAL_LABEL, 14, 78, rail - 28, 18},
                    {LOCAL_IP, 14, 100, rail - 44, 25},
                    {PICK_ADAPTER, rail - 30, 97, 22, 26},
                    {PASSWORD_LABEL, 14, 139, rail - 28, 18},
                    {SHARE_PASSWORD, 14, 161, rail - 70, 24},
                    {REFRESH_PASSWORD, rail - 39, 158, 28, 25},
                    {SHARE_LABEL, 14, 200, rail - 28, 18},
                    {MODE_LABEL, 14, 220, rail - 23, 24},
                    {CONTROL_STATE, 14, 254, rail - 25, 18},
                    {CONTROL_DETAILS, 14, 274, rail - 22, 66},
                    {APP_VERSION, 13, footer + 3, 53, 28},
                    {CHECK_UPDATE, 69, footer + 3, rail - 76, 28},
                    {INSTALL_UPDATE, 64, footer + 3, rail - 71, 28},
                    {TARGET, left + 8, 20, action - left - 24, 21},
                    {CONNECT, action, 14, 65, 33},
                    {MORE, right - 47, 14, 47, 33},
                    {PAGES, left, 57, refresh_x - left, 35},
                    {REFRESH_DEVICES, refresh_x, 57, 54, 32},
                    {RECENT, left, 94, right - left, footer - 100},
                    {SESSIONS, left, 94, right - left, footer - 100},
                    {STATUS, left, footer + 3, right - left, 28}};
    for (unsigned i = 0; i < ARRAYSIZE(controls); ++i) {
        struct placement c = controls[i];
        HWND child = GetDlgItem(win, c.id);
        if (child)
            MoveWindow(child, MulDiv(c.x, u, 100), MulDiv(c.y, u, 100), MulDiv(c.w, u, 100),
                       MulDiv(max(1, c.h), u, 100), TRUE);
    }
    table_spacing(GetDlgItem(win, RECENT), unit(win, 35));
    table_spacing(GetDlgItem(win, SESSIONS), unit(win, 35));
    layout_tables(win);
    TabCtrl_SetItemSize(GetDlgItem(win, PAGES), unit(win, 84), unit(win, 31));
    InvalidateRect(win, NULL, FALSE);
}

static void workspace_theme(HWND win)
{
    HIGHCONTRASTW hc = {.cbSize = sizeof(hc)};
    SystemParametersInfoW(SPI_GETHIGHCONTRAST, sizeof(hc), &hc, 0);
    high_contrast = (hc.dwFlags & HCF_HIGHCONTRASTON) != 0;
    DWORD light = 1, size = sizeof(light);
    RegGetValueW(HKEY_CURRENT_USER, L"Software\\Microsoft\\Windows\\CurrentVersion\\Themes\\Personalize",
                 L"AppsUseLightTheme", RRF_RT_REG_DWORD, NULL, &light, &size);
    dark = !high_contrast && !light;
    paper = high_contrast ? GetSysColor(COLOR_WINDOW) : dark ? RGB(43, 36, 32) : RGB(255, 250, 245);
    canvas = high_contrast ? paper : dark ? RGB(35, 28, 24) : RGB(255, 241, 228);
    ink = high_contrast ? GetSysColor(COLOR_WINDOWTEXT) : dark ? RGB(251, 239, 230) : RGB(48, 37, 30);
    muted = high_contrast ? ink : dark ? RGB(205, 185, 170) : RGB(112, 92, 80);
    accent = high_contrast ? GetSysColor(COLOR_HOTLIGHT) : dark ? RGB(255, 172, 118) : RGB(170, 64, 11);
    line = high_contrast ? ink : dark ? RGB(88, 73, 63) : RGB(228, 212, 199);
    primary_color = high_contrast ? GetSysColor(COLOR_HIGHLIGHT) : dark ? RGB(169, 67, 17) : RGB(170, 64, 11);
    button_text = high_contrast ? GetSysColor(COLOR_HIGHLIGHTTEXT) : RGB(255, 255, 255);
    selection = high_contrast ? GetSysColor(COLOR_HIGHLIGHT) : dark ? RGB(80, 53, 36) : RGB(255, 229, 206);
    inbound = high_contrast ? ink : dark ? RGB(155, 220, 184) : RGB(33, 103, 77);
    DwmSetWindowAttribute(win, 20, &dark, sizeof(dark));
    HWND list = GetDlgItem(win, RECENT), tree = GetDlgItem(win, SESSIONS);
    const WCHAR *theme = dark ? L"DarkMode_Explorer" : NULL;
    SetWindowTheme(GetDlgItem(win, PAGES), L"", L"");
    SetWindowSubclass(GetDlgItem(win, PAGES), workspace_strip, 1, 0);
    SetWindowTheme(list, theme, NULL);
    SetWindowTheme(tree, theme, NULL);
    SetWindowTheme(GetDlgItem(win, TARGET), L"", L"");
    ListView_SetBkColor(list, paper);
    ListView_SetTextBkColor(list, paper);
    ListView_SetTextColor(list, ink);
    ListView_SetBkColor(tree, paper);
    ListView_SetTextBkColor(tree, paper);
    ListView_SetTextColor(tree, ink);
    RedrawWindow(win, NULL, NULL, RDW_INVALIDATE | RDW_ALLCHILDREN | RDW_ERASE);
}

static INT_PTR workspace_brush(HWND win, HDC dc, HWND control)
{
    RECT location;
    GetWindowRect(control, &location);
    MapWindowPoints(NULL, win, (POINT *)&location, 2);
    int id = GetDlgCtrlID(control);
    COLORREF bg = win == dialog && location.left < rail_width && control != win ? canvas : paper;
    SetTextColor(dc, id == APP_VERSION || id == HOST_LABEL || id == SHARE_LABEL || id == LOCAL_LABEL ||
                             id == PASSWORD_LABEL || id == CONTROL_DETAILS
                         ? muted
                         : ink);
    SetBkColor(dc, bg);
    SetDCBrushColor(dc, bg);
    return (INT_PTR)GetStockObject(DC_BRUSH);
}

struct connection_request {
    char address[1044], password[514];
    WCHAR peer[530];
    int cached;
    BOOL pairing_changed;
};
static struct connection_request requested;

static INT_PTR CALLBACK password_dialog(HWND win, UINT msg, WPARAM wp, LPARAM lp)
{
    struct connection_request *req = (void *)GetWindowLongPtrW(win, DWLP_USER);
    switch (msg) {
    case WM_INITDIALOG:
        req = (void *)lp;
        SetWindowLongPtrW(win, DWLP_USER, lp);
        DwmSetWindowAttribute(win, 20, &dark, sizeof(dark));
        SetWindowTheme(GetDlgItem(win, PASSWORD), L"", L"");
        SetDlgItemTextW(win, DESTINATION, req->peer);
        SendDlgItemMessageW(win, PASSWORD, EM_SETLIMITTEXT, 128, 0);
        ShowWindow(GetDlgItem(win, SAVED_HINT), req->pairing_changed ? SW_SHOW : SW_HIDE);
        EnableWindow(GetDlgItem(win, IDOK), req->cached);
        SetFocus(GetDlgItem(win, PASSWORD));
        return FALSE;
    case WM_PAINT: {
        PAINTSTRUCT ps;
        HDC dc = BeginPaint(win, &ps);
        fill(dc, ps.rcPaint, paper);
        paint_entry_border(win, dc, PASSWORD);
        EndPaint(win, &ps);
        return TRUE;
    }
    case WM_CTLCOLORDLG:
    case WM_CTLCOLORSTATIC:
    case WM_CTLCOLOREDIT:
        return workspace_brush(win, (HDC)wp, (HWND)lp);
    case WM_SETTINGCHANGE:
    case WM_SYSCOLORCHANGE:
        workspace_theme(dialog);
        DwmSetWindowAttribute(win, 20, &dark, sizeof(dark));
        RedrawWindow(win, NULL, NULL, RDW_ERASE | RDW_INVALIDATE | RDW_ALLCHILDREN);
        return FALSE;
    case WM_DRAWITEM:
        draw_control((DRAWITEMSTRUCT *)lp);
        return TRUE;
    case WM_CLOSE:
        EndDialog(win, IDCANCEL);
        return TRUE;
    case WM_COMMAND:
        if (!req)
            return FALSE;
        if (LOWORD(wp) == PASSWORD && (HIWORD(wp) == EN_SETFOCUS || HIWORD(wp) == EN_KILLFOCUS))
            InvalidateRect(win, NULL, FALSE);
        if (LOWORD(wp) == PASSWORD && HIWORD(wp) == EN_CHANGE) {
            EnableWindow(GetDlgItem(win, IDOK),
                         req->cached || GetWindowTextLengthW(GetDlgItem(win, PASSWORD)) > 0);
            return TRUE;
        }
        if (LOWORD(wp) == IDCANCEL) {
            EndDialog(win, IDCANCEL);
            return TRUE;
        }
        if (LOWORD(wp) == IDOK) {
            WCHAR value[129] = {0};
            GetDlgItemTextW(win, PASSWORD, value, ARRAYSIZE(value));
            if (!*value && !req->cached)
                return TRUE;
            int n = WideCharToMultiByte(CP_UTF8, 0, value, -1, req->password, sizeof(req->password), NULL, NULL);
            SecureZeroMemory(value, sizeof(value));
            if (n)
                EndDialog(win, IDOK);
            return TRUE;
        }
    }
    return FALSE;
}

static BOOL prompt_password(HWND win)
{
    return DialogBoxParamW(GetModuleHandleW(NULL), MAKEINTRESOURCEW(DLG_PASSWORD), win, password_dialog,
                           (LPARAM)&requested) == IDOK;
}

static BOOL prepare_connection(HWND win)
{
    SecureZeroMemory(&requested, sizeof(requested));
    char value[1044];
    read_text(TARGET, value, sizeof(value));
    if (!*value) {
        SetFocus(GetDlgItem(win, TARGET));
        SetDlgItemTextW(win, STATUS, L"请输入 IP 或域名");
        return FALSE;
    }
    char *canonical = GoPromptTarget(value, &requested.cached);
    if (!canonical) {
        SetFocus(GetDlgItem(win, TARGET));
        return FALSE;
    }
    lstrcpynA(requested.address, canonical, sizeof(requested.address));
    free(canonical);
    WCHAR addr[261];
    MultiByteToWideChar(CP_UTF8, 0, requested.address, -1, addr, ARRAYSIZE(addr));
    lstrcpynW(requested.peer, addr, ARRAYSIZE(requested.peer));
    HWND list = GetDlgItem(win, RECENT);
    for (int i = 0; i < ListView_GetItemCount(list); i++) {
        WCHAR target[261], name[150];
        ListView_GetItemText(list, i, 5, target, ARRAYSIZE(target));
        if (wcscmp(addr, target))
            continue;
        ListView_GetItemText(list, i, 0, name, ARRAYSIZE(name));
        if (*name && wcscmp(name, addr))
            swprintf(requested.peer, ARRAYSIZE(requested.peer), L"%ls · %ls", name, addr);
        break;
    }
    return requested.cached || prompt_password(win);
}
static void start_requested(HWND win)
{
    connecting = TRUE;
    refresh_connect_controls();
    SetDlgItemTextW(win, STATUS, L"正在准备…");
    GoBegin(MODE_CONNECT, requested.address, requested.password);
    SecureZeroMemory(requested.password, sizeof(requested.password));
}
