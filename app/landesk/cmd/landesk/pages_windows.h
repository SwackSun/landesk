// Native device and session pages of the main dialog.
static int history_ip_width, max_ip_width;
static void layout_tables(HWND win);
static void init_pages(HWND win)
{
    HWND tabs = GetDlgItem(win, PAGES);
    TCITEMW tab = {.mask = TCIF_TEXT, .pszText = L"全部设备"};
    TabCtrl_InsertItem(tabs, 0, &tab);
    tab.pszText = L"最近连接";
    TabCtrl_InsertItem(tabs, 1, &tab);
    HWND devices = GetDlgItem(win, RECENT);
    ListView_SetExtendedListViewStyle(devices, LVS_EX_FULLROWSELECT | LVS_EX_DOUBLEBUFFER | LVS_EX_LABELTIP |
                                                   LVS_EX_INFOTIP);
    const WCHAR *labels[] = {L"计算机名", L"系统", L"上次连接时间", L"", L"", L"地址", L"", L""};
    const int widths[] = {120, 66, 135, 48, 48, 0, 0, 0};
    for (int i = 0; i < ARRAYSIZE(labels); ++i) {
        LVCOLUMNW col = {.mask = LVCF_WIDTH | LVCF_TEXT,
                         .pszText = (WCHAR *)labels[i],
                         .cx = dialog_box(win, 0, 0, widths[i], 1).right};
        ListView_InsertColumn(devices, i, &col);
    }
    HWND history = GetDlgItem(win, SESSIONS);
    ListView_SetExtendedListViewStyle(history, LVS_EX_FULLROWSELECT | LVS_EX_DOUBLEBUFFER | LVS_EX_LABELTIP | LVS_EX_INFOTIP);
    const WCHAR *history_labels[] = {L"方向", L"计算机名", L"IP", L"开始时间", L"时长", L"", L"", L""};
    for (int i = 0; i < 8; i++) {
        LVCOLUMNW col = {.mask = LVCF_TEXT | LVCF_WIDTH, .pszText = (WCHAR *)history_labels[i], .cx = 0};
        ListView_InsertColumn(history, i, &col);
    }
    SetWindowPos(tabs, HWND_BOTTOM, 0, 0, 0, 0, SWP_NOMOVE | SWP_NOSIZE | SWP_NOACTIVATE);
}

// Keep existing items when their key matches. Both tables have a stable sort order.
static int cursor_device, cursor_history;
static WCHAR device_top[261], history_top[530];

static int find_key(HWND list, int from, int column, const WCHAR *key)
{
    WCHAR current[530];
    for (int i = from; i < ListView_GetItemCount(list); i++) {
        ListView_GetItemText(list, i, column, current, ARRAYSIZE(current));
        if (!wcscmp(current, key))
            return i;
    }
    return -1;
}
static void remember_top(HWND list, int col, WCHAR *key, int size)
{
    int index = ListView_GetTopIndex(list);
    *key = 0;
    if (index > 0)
        ListView_GetItemText(list, index, col, key, size);
}
static void finish_table(HWND list, int count, int column, const WCHAR *top)
{
    for (int i = ListView_GetItemCount(list) - 1; i >= count; i--)
        ListView_DeleteItem(list, i);
    if (*top) {
        int row = find_key(list, 0, column, top);
        RECT r;
        if (row >= 0 && ListView_GetItemRect(list, row, &r, LVIR_BOUNDS))
            ListView_Scroll(list, 0, (row - ListView_GetTopIndex(list)) * (r.bottom - r.top));
    }
    InvalidateRect(list, NULL, TRUE);
}
static void sync_row(HWND list, int row, int key_col, WCHAR *key, WCHAR *label)
{
    int found = find_key(list, row, key_col, key);
    if (found < 0) {
        LVITEMW item = {.mask = LVIF_TEXT, .iItem = row, .pszText = label};
        ListView_InsertItem(list, &item);
        ListView_SetItemText(list, row, key_col, key);
    } else {
        while (found-- > row)
            ListView_DeleteItem(list, row);
        ListView_SetItemText(list, row, 0, label);
    }
}

// Both native lists keep the identity and disclosure state in hidden columns.
static int key_column(HWND list) { return GetDlgCtrlID(list) == RECENT ? 5 : 6; }
static int mark_column(HWND list) { return GetDlgCtrlID(list) == RECENT ? 6 : 5; }

static void toggle_row(HWND list, int row, UINT key)
{
    if (row < 0)
        return;
    WCHAR identity[530], detail[1024], mark[3];
    int id_col = key_column(list), mark_col = mark_column(list);
    ListView_GetItemText(list, row, mark_col, mark, ARRAYSIZE(mark));
    if (!*mark)
        return;
    BOOL expanded = mark[0] == L'⌄';
    if ((expanded && key == VK_RIGHT) || (!expanded && key == VK_LEFT))
        return;
    if (expanded) {
        ListView_DeleteItem(list, row + 1);
        ListView_SetItemText(list, row, mark_col, L"›");
    } else {
        ListView_GetItemText(list, row, 7, detail, ARRAYSIZE(detail));
        ListView_GetItemText(list, row, id_col, identity + 1, ARRAYSIZE(identity) - 1);
        identity[0] = L'+';
        LVITEMW item = {.mask = LVIF_TEXT, .iItem = row + 1, .pszText = detail};
        if (ListView_InsertItem(list, &item) < 0)
            return;
        ListView_SetItemText(list, row + 1, id_col, identity);
        ListView_SetItemText(list, row, mark_col, L"⌄");
    }
    layout_tables(GetParent(list));
    ListView_RedrawItems(list, row, row);
}

static void sync_detail(HWND list, int row, WCHAR *identity, WCHAR *detail, int *cursor)
{
    WCHAR next[530] = {0};
    ListView_SetItemText(list, row, 7, detail);
    if (row + 1 < ListView_GetItemCount(list))
        ListView_GetItemText(list, row + 1, key_column(list), next, ARRAYSIZE(next));
    BOOL expanded = next[0] == L'+' && !wcscmp(next + 1, identity);
    if (expanded) {
        ListView_SetItemText(list, row + 1, 0, detail);
        (*cursor)++;
    }
    ListView_SetItemText(list, row, mark_column(list), expanded ? L"⌄" : L"›");
}
static void page_item(HWND win, int id, WCHAR *value)
{
    HWND list = GetDlgItem(win, RECENT), hist = GetDlgItem(win, SESSIONS);
    if (id == TABLE_END) {
        finish_table(list, cursor_device, 5, device_top);
        finish_table(hist, cursor_history, 6, history_top);
        layout_tables(win);
        BOOL devices = TabCtrl_GetCurSel(GetDlgItem(win, PAGES)) == 0;
        ShowWindow(list, devices ? SW_SHOWNA : SW_HIDE);
        ShowWindow(hist, devices ? SW_HIDE : SW_SHOWNA);
        return;
    }
    if (!*value) {
        cursor_device = cursor_history = 0;
        history_ip_width = ListView_GetStringWidth(hist, L"IP");
        max_ip_width = ListView_GetStringWidth(hist, L"255.255.255.255");
        remember_top(list, 5, device_top, ARRAYSIZE(device_top));
        remember_top(hist, 6, history_top, ARRAYSIZE(history_top));
        return;
    }
    WCHAR *fields[7] = {value};
    int count = 1;
    for (WCHAR *p = value; *p && count < 7; p++) {
        if (*p == L'\t') {
            *p = 0;
            fields[count++] = p + 1;
        }
    }
    if (id == TARGET && count == 4) {
        int row = cursor_device++;
        sync_row(list, row, 5, fields[0], fields[1]);
        ListView_SetItemText(list, row, 1, fields[2]);
        ListView_SetItemText(list, row, 2, fields[3]);
        ListView_SetItemText(list, row, 3, L"连接");
        ListView_SetItemText(list, row, 4, L"解绑");
        WCHAR detail[640];
        swprintf(detail, ARRAYSIZE(detail), L"设备地址  %ls", fields[0]);
        sync_detail(list, row, fields[0], detail, &cursor_device);
    } else if (id == RECENT && count == 7) {
        int row = cursor_history++;
        int width = ListView_GetStringWidth(hist, fields[3]);
        history_ip_width = max(history_ip_width, min(width, max_ip_width));
        sync_row(hist, row, 6, fields[0], fields[1]);
        for (int i = 1; i <= 4; i++)
            ListView_SetItemText(hist, row, i, fields[i + 1]);
        sync_detail(hist, row, fields[0], fields[6], &cursor_history);
    }
}
static void device_action(HWND win, int row, int column)
{
    if (row < 0 || installing_update)
        return;
    WCHAR target[261];
    ListView_GetItemText(GetDlgItem(win, RECENT), row, 5, target, ARRAYSIZE(target));
    if (!*target || *target == L'+')
        return;
    if (column == 4) {
        WCHAR prompt[360];
        swprintf(prompt, ARRAYSIZE(prompt), L"解除与 %ls 的绑定？下次连接需要重新输入对方的连接码。", target);
        if (MessageBoxW(win, prompt, L"解绑设备", MB_YESNO | MB_DEFBUTTON2) != IDYES)
            return;
        char utf8[1044];
        if (WideCharToMultiByte(CP_UTF8, 0, target, -1, utf8, sizeof(utf8), NULL, NULL))
            GoForget(utf8);
    } else {
        WCHAR current[261];
        GetDlgItemTextW(win, TARGET, current, ARRAYSIZE(current));
        if (wcscmp(current, target))
            SetDlgItemTextW(win, TARGET, target);
        if (column == 3)
            SendMessageW(win, WM_COMMAND, CONNECT, (LPARAM)GetDlgItem(win, RECENT));
    }
}

// Draw inside native report cells so hit testing, column sizes and keyboard focus stay native.
static LRESULT draw_table(NMLVCUSTOMDRAW *draw, BOOL history)
{
    if (draw->nmcd.dwDrawStage == CDDS_PREPAINT)
        return CDRF_NOTIFYITEMDRAW | (dark ? CDRF_NOTIFYPOSTPAINT : 0);
    if (draw->nmcd.dwDrawStage == CDDS_POSTPAINT) {
        // DarkMode_Explorer draws column separators even below the last item.
        HWND list = draw->nmcd.hdr.hwndFrom;
        HDC dc = draw->nmcd.hdc;
        RECT client, first, last;
        GetClientRect(list, &client);
        int count = ListView_GetItemCount(list);
        int saved = SaveDC(dc);
        if (count && ListView_GetItemRect(list, 0, &first, LVIR_BOUNDS) &&
            ListView_GetItemRect(list, count - 1, &last, LVIR_BOUNDS))
            ExcludeClipRect(dc, first.left, first.top, last.right, last.bottom);
        fill(dc, client, paper);
        RestoreDC(dc, saved);
        return CDRF_DODEFAULT;
    }
    if (draw->nmcd.dwDrawStage != CDDS_ITEMPREPAINT)
        return CDRF_DODEFAULT;
    HWND list = draw->nmcd.hdr.hwndFrom;
    HDC dc = draw->nmcd.hdc;
    int row = (int)draw->nmcd.dwItemSpec;
    RECT bounds;
    if (!ListView_GetItemRect(list, row, &bounds, LVIR_BOUNDS))
        return CDRF_DODEFAULT;
    WCHAR key[3] = {0}, marker[3] = {0};
    ListView_GetItemText(list, row, key_column(list), key, ARRAYSIZE(key));
    ListView_GetItemText(list, row, mark_column(list), marker, ARRAYSIZE(marker));
    BOOL detail = key[0] == L'+';
    UINT state = ListView_GetItemState(list, row, LVIS_SELECTED | LVIS_FOCUSED);
    BOOL selected = (state & LVIS_SELECTED) != 0;
    fill(dc, bounds, selected ? selection : detail || marker[0] == L'⌄' ? canvas : paper);
    if (marker[0] != L'⌄')
        fill(dc, (RECT){bounds.left, bounds.bottom - 1, bounds.right, bounds.bottom}, line);
    int saved = SaveDC(dc);
    SetBkMode(dc, TRANSPARENT);
    HFONT regular = (HFONT)SendMessageW(list, WM_GETFONT, 0, 0);
    int next_left = bounds.left;
    int count = detail ? 1 : 5;
    for (int col = 0; col < count; ++col) {
        RECT cell = bounds;
        if (!detail) {
            cell.left = next_left;
            next_left += ListView_GetColumnWidth(list, col);
            cell.right = next_left;
        }
        int inset = unit(dialog, 5);
        cell.left += inset;
        cell.right -= inset;
        if (detail) {
            cell.left += unit(dialog, 19);
        } else if (col == 0) {
            RECT chevron = cell;
            chevron.right = chevron.left + unit(dialog, 15);
            SelectObject(dc, regular);
            SetTextColor(dc, selected && high_contrast ? button_text : muted);
            DrawTextW(dc, marker, -1, &chevron, DT_VCENTER | DT_CENTER | DT_SINGLELINE);
            cell.left = chevron.right + unit(dialog, 4);
        }
        WCHAR value[1024];
        ListView_GetItemText(list, row, col, value, ARRAYSIZE(value));
        BOOL name = !detail && col == (history ? 1 : 0);
        BOOL action = !history && col >= 3;
        COLORREF color = name ? ink : muted;
        if (history && col == 0 && !detail)
            color = value[0] == L'↙' ? inbound : accent;
        if (action && col == 3)
            color = accent;
        SetTextColor(dc, selected && high_contrast ? button_text : color);
        SelectObject(dc, name ? value_font : regular);
        if (detail) {
            RECT text = cell;
            DrawTextW(dc, value, -1, &text, DT_CALCRECT | DT_WORDBREAK | DT_NOPREFIX);
            cell.top += max(0, (cell.bottom - text.bottom) / 2);
            DrawTextW(dc, value, -1, &cell, DT_WORDBREAK | DT_END_ELLIPSIS | DT_NOPREFIX);
        } else {
            DrawTextW(dc, value, -1, &cell, (action ? DT_CENTER : DT_LEFT) | DT_SINGLELINE |
                                                DT_VCENTER | DT_END_ELLIPSIS | DT_NOPREFIX);
        }
    }
    if ((state & LVIS_FOCUSED) && GetFocus() == list && !(SendMessageW(list, WM_QUERYUISTATE, 0, 0) & UISF_HIDEFOCUS))
        DrawFocusRect(dc, &bounds);
    RestoreDC(dc, saved);
    return CDRF_SKIPDEFAULT;
}

static INT_PTR page_notify(HWND win, NMHDR *note)
{
    if ((note->idFrom == RECENT || note->idFrom == SESSIONS) && note->code == NM_CUSTOMDRAW) {
        SetWindowLongPtrW(win, DWLP_MSGRESULT, draw_table((NMLVCUSTOMDRAW *)note, note->idFrom == SESSIONS));
        return TRUE;
    }
    if (note->idFrom == PAGES && note->code == TCN_SELCHANGE) {
        BOOL devices = TabCtrl_GetCurSel(note->hwndFrom) == 0;
        InvalidateRect(note->hwndFrom, NULL, FALSE);
        GoReload();
        ShowWindow(GetDlgItem(win, RECENT), devices ? SW_SHOW : SW_HIDE);
        ShowWindow(GetDlgItem(win, SESSIONS), devices ? SW_HIDE : SW_SHOW);
        ShowWindow(GetDlgItem(win, REFRESH_DEVICES), devices ? SW_SHOW : SW_HIDE);
        return TRUE;
    }
    if ((note->idFrom == RECENT || note->idFrom == SESSIONS) && note->code == LVN_GETINFOTIPW) {
        NMLVGETINFOTIPW *tip = (NMLVGETINFOTIPW *)note;
        HWND list = note->hwndFrom;
        WCHAR marker[3] = {0};
        ListView_GetItemText(list, tip->iItem, mark_column(list), marker, ARRAYSIZE(marker));
        if (*marker) {
            WCHAR name[261], detail[1024], caption[1320];
            ListView_GetItemText(list, tip->iItem, note->idFrom == RECENT ? 0 : 1, name, ARRAYSIZE(name));
            ListView_GetItemText(list, tip->iItem, 7, detail, ARRAYSIZE(detail));
            swprintf(caption, ARRAYSIZE(caption), L"%ls · %ls", name, detail);
            lstrcpynW(tip->pszText, caption, tip->cchTextMax);
        } else {
            ListView_GetItemText(list, tip->iItem, 0, tip->pszText, tip->cchTextMax);
        }
        return TRUE;
    }
    if (note->idFrom == RECENT || note->idFrom == SESSIONS) {
        HWND list = note->hwndFrom;
        if (note->code == NM_CLICK) {
            NMITEMACTIVATE *click = (NMITEMACTIVATE *)note;
            if (note->idFrom == RECENT && (click->iSubItem == 3 || click->iSubItem == 4))
                device_action(win, click->iItem, click->iSubItem);
            else
                toggle_row(list, click->iItem, 0);
        } else if (note->code == LVN_KEYDOWN) {
            UINT key = ((NMLVKEYDOWN *)note)->wVKey;
            int row = ListView_GetNextItem(list, -1, LVNI_SELECTED);
            if (note->idFrom == RECENT && (key == VK_DELETE || key == VK_RETURN))
                device_action(win, row, key == VK_DELETE ? 4 : 3);
            else if (key == VK_SPACE || key == VK_LEFT || key == VK_RIGHT || key == VK_RETURN)
                toggle_row(list, row, key);
        }
    }
    if ((note->idFrom == RECENT || note->idFrom == SESSIONS) && note->code == LVN_GETEMPTYMARKUP) {
        NMLVEMPTYMARKUP *empty = (NMLVEMPTYMARKUP *)note;
        empty->dwFlags = EMF_CENTERED;
        lstrcpynW(empty->szMarkup, note->idFrom == RECENT ? L"尚无已保存设备" : L"暂无连接记录",
                  ARRAYSIZE(empty->szMarkup));
        SetWindowLongPtrW(win, DWLP_MSGRESULT, TRUE);
        return TRUE;
    }
    return FALSE;
}
