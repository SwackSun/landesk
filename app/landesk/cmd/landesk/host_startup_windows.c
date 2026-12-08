#define UNICODE
#define _UNICODE
#include <windows.h>
#include <shellapi.h>
#include "gui.h"

static DWORD query_service_state(DWORD *state)
{
    SC_HANDLE scm = OpenSCManagerW(NULL, NULL, SC_MANAGER_CONNECT);
    if (!scm) return GetLastError();
    SC_HANDLE svc = OpenServiceW(scm, L"LANDeskHost", SERVICE_QUERY_STATUS);
    SERVICE_STATUS status;
    DWORD error = ERROR_SUCCESS;
    if (!svc || !QueryServiceStatus(svc, &status))
        error = GetLastError();
    else
        *state = status.dwCurrentState;
    if (svc) CloseServiceHandle(svc);
    CloseServiceHandle(scm);
    return error;
}

DWORD landesk_service_status(void)
{
    DWORD state;
    DWORD error = query_service_state(&state);
    return error ? error : state == SERVICE_RUNNING ? ERROR_SUCCESS : ERROR_SERVICE_NOT_ACTIVE;
}

static DWORD configure_service_start(SC_HANDLE scm, DWORD startup_type)
{
    SC_HANDLE svc = OpenServiceW(scm, L"LANDeskHost", SERVICE_CHANGE_CONFIG);
    if (!svc) return GetLastError();
    DWORD error = ERROR_SUCCESS;
    if (!ChangeServiceConfigW(svc, SERVICE_NO_CHANGE, startup_type, SERVICE_NO_CHANGE,
                              NULL, NULL, NULL, NULL, NULL, NULL, NULL))
        error = GetLastError();
    CloseServiceHandle(svc);
    return error;
}

// Start and stop requests leave the configured startup type in place.
DWORD landesk_apply_service(int enabled)
{
    DWORD state;
    DWORD error = query_service_state(&state);
    if (error == ERROR_SERVICE_DOES_NOT_EXIST && !enabled) return ERROR_SUCCESS;
    if (error) return error;
    const DWORD desired = enabled ? SERVICE_RUNNING : SERVICE_STOPPED;
    if (state == desired) return ERROR_SUCCESS;

    SC_HANDLE scm = OpenSCManagerW(NULL, NULL, SC_MANAGER_CONNECT);
    if (!scm) return GetLastError();
    SC_HANDLE svc = OpenServiceW(scm, L"LANDeskHost", SERVICE_QUERY_STATUS | (enabled ? SERVICE_START : SERVICE_STOP));
    error = svc ? ERROR_SUCCESS : GetLastError();
    if (svc) {
        SERVICE_STATUS status;
        BOOL requested = FALSE;
        for (unsigned i = 0; ; ++i) {
            if (!QueryServiceStatus(svc, &status)) { error = GetLastError(); break; }
            if (status.dwCurrentState == desired) break;
            if (i == 150) { error = ERROR_SERVICE_REQUEST_TIMEOUT; break; }
            if (!requested && status.dwCurrentState != SERVICE_START_PENDING &&
                status.dwCurrentState != SERVICE_STOP_PENDING) {
                if (enabled && !StartServiceW(svc, 0, NULL)) {
                    error = GetLastError();
                    if (error == ERROR_SERVICE_DISABLED) {
                        error = configure_service_start(scm, SERVICE_AUTO_START);
                        if (!error && !StartServiceW(svc, 0, NULL)) error = GetLastError();
                    }
                    if (error == ERROR_SERVICE_ALREADY_RUNNING) error = ERROR_SUCCESS;
                } else if (!enabled && !ControlService(svc, SERVICE_CONTROL_STOP, &status)) {
                    error = GetLastError();
                    if (error == ERROR_SERVICE_NOT_ACTIVE) error = ERROR_SUCCESS;
                }
                if (error) break;
                requested = TRUE;
            }
            Sleep(100);
        }
        CloseServiceHandle(svc);
    }
    CloseServiceHandle(scm);
    return error;
}

// The MSI calls this when an upgrade finds a previously disabled service.
DWORD landesk_disable_service(void)
{
    SC_HANDLE scm = OpenSCManagerW(NULL, NULL, SC_MANAGER_CONNECT);
    if (!scm) return GetLastError();
    DWORD error = configure_service_start(scm, SERVICE_DISABLED);
    CloseServiceHandle(scm);
    return error ? error : landesk_apply_service(0);
}

DWORD landesk_set_service(HWND parent, int enabled)
{
    DWORD error = landesk_apply_service(enabled);
    if (error != ERROR_ACCESS_DENIED) return error;
    WCHAR exe[MAX_PATH];
    DWORD n = GetModuleFileNameW(NULL, exe, MAX_PATH);
    if (!n || n >= MAX_PATH) return ERROR_BAD_PATHNAME;
    SHELLEXECUTEINFOW info = {.cbSize = sizeof(info), .hwnd = parent, .fMask = SEE_MASK_NOCLOSEPROCESS,
        .lpVerb = L"runas", .lpFile = exe, .lpParameters = enabled ? L"--host-service-on" : L"--host-service-stop",
        .nShow = SW_HIDE};
    if (!ShellExecuteExW(&info)) return GetLastError();
    WaitForSingleObject(info.hProcess, INFINITE);
    if (!GetExitCodeProcess(info.hProcess, &error)) error = GetLastError();
    CloseHandle(info.hProcess);
    return error;
}
