//go:build landesk_service

#define WIN32_LEAN_AND_MEAN
#include <winsock2.h>
#include <windows.h>
#include <iphlpapi.h>
#include <tlhelp32.h>
#include <wtsapi32.h>
#include <stdlib.h>

static DWORD service_pid(void)
{
    SC_HANDLE manager = OpenSCManagerW(NULL, NULL, SC_MANAGER_CONNECT);
    if (!manager)
        return 0;
    SC_HANDLE service = OpenServiceW(manager, L"LANDeskHost", SERVICE_QUERY_STATUS);
    CloseServiceHandle(manager);
    if (!service)
        return 0;
    SERVICE_STATUS_PROCESS status;
    DWORD needed;
    BOOL ok = QueryServiceStatusEx(service, SC_STATUS_PROCESS_INFO, (BYTE *)&status, sizeof(status), &needed);
    CloseServiceHandle(service);
    return ok && status.dwCurrentState == SERVICE_RUNNING ? status.dwProcessId : 0;
}

static DWORD loopback_peer_pid(int client_port, int server_port)
{
    DWORD bytes = 0;
    if (GetExtendedTcpTable(NULL, &bytes, FALSE, AF_INET, TCP_TABLE_OWNER_PID_CONNECTIONS, 0) != ERROR_INSUFFICIENT_BUFFER)
        return 0;
    MIB_TCPTABLE_OWNER_PID *table = malloc(bytes);
    DWORD pid = 0;
    if (table && GetExtendedTcpTable(table, &bytes, FALSE, AF_INET, TCP_TABLE_OWNER_PID_CONNECTIONS, 0) == NO_ERROR) {
        for (DWORD i = 0; i < table->dwNumEntries; i++) {
            const MIB_TCPROW_OWNER_PID *row = &table->table[i];
            if (row->dwState == MIB_TCP_STATE_ESTAB &&
                row->dwLocalAddr == htonl(INADDR_LOOPBACK) && row->dwRemoteAddr == row->dwLocalAddr &&
                ntohs((u_short)row->dwLocalPort) == server_port && ntohs((u_short)row->dwRemotePort) == client_port) {
                pid = row->dwOwningPid;
                break;
            }
        }
    }
    free(table);
    return pid;
}

static BOOL peer_in_session(DWORD peer, DWORD session)
{
    DWORD peer_session;
    if (ProcessIdToSessionId(peer, &peer_session))
        return peer_session == session;
    // A normal frontend may not open the SYSTEM worker for process queries.
    if (GetLastError() != ERROR_ACCESS_DENIED)
        return FALSE;
    WTS_PROCESS_INFOW *rows = NULL;
    DWORD count = 0;
    if (!WTSEnumerateProcessesW(WTS_CURRENT_SERVER_HANDLE, 0, 1, &rows, &count))
        return FALSE;
    BOOL found = FALSE;
    for (DWORD i = 0; i < count; i++) {
        if (rows[i].ProcessId == peer) {
            found = rows[i].SessionId == session;
            break;
        }
    }
    WTSFreeMemory(rows);
    return found;
}

static DWORD installed_worker_pid(int client_port, int server_port)
{
    DWORD manager = service_pid(), peer = loopback_peer_pid(client_port, server_port);
    DWORD local_session;
    if (!manager || !peer || !ProcessIdToSessionId(GetCurrentProcessId(), &local_session) ||
        !peer_in_session(peer, local_session))
        return 0;
    HANDLE processes = CreateToolhelp32Snapshot(TH32CS_SNAPPROCESS, 0);
    if (processes == INVALID_HANDLE_VALUE)
        return 0;
    PROCESSENTRY32W entry = {.dwSize = sizeof(entry)};
    BOOL found = FALSE;
    for (BOOL ok = Process32FirstW(processes, &entry); ok; ok = Process32NextW(processes, &entry)) {
        if (entry.th32ProcessID == peer) {
            found = entry.th32ParentProcessID == manager && !_wcsicmp(entry.szExeFile, L"LANDeskHost.exe");
            break;
        }
    }
    CloseHandle(processes);
    return found ? peer : 0;
}

// Read one BytesCodec frame from the same installed worker that owns the TCP socket.
static int read_worker_password(const WCHAR *path, DWORD worker, char result[11])
{
    HANDLE pipe;
    for (int attempt = 0; attempt < 2; ++attempt) {
        pipe = CreateFileW(path, GENERIC_READ, 0, NULL, OPEN_EXISTING,
                           SECURITY_SQOS_PRESENT | SECURITY_IDENTIFICATION, NULL);
        if (pipe != INVALID_HANDLE_VALUE || GetLastError() != ERROR_PIPE_BUSY ||
            attempt || !WaitNamedPipeW(path, 1000))
            break;
    }
    if (pipe == INVALID_HANDLE_VALUE)
        return 0;
    DWORD owner = 0, available = 0, count = 0;
    BYTE frame[11] = {0};
    BOOL ok = GetNamedPipeServerProcessId(pipe, &owner) && owner == worker;
    ULONGLONG deadline = GetTickCount64() + 2000;
    while (ok && (ok = PeekNamedPipe(pipe, NULL, 0, NULL, &available, NULL))) {
        if (available >= sizeof(frame)) {
            ok = ReadFile(pipe, frame, sizeof(frame), &count, NULL);
            break;
        }
        if (GetTickCount64() >= deadline)
            break;
        Sleep(10);
    }
    CloseHandle(pipe);
    ok = ok && count == sizeof(frame) && frame[0] == (10 << 2);
    for (size_t i = 1; ok && i < sizeof(frame); ++i)
        ok = (frame[i] >= '0' && frame[i] <= '9') || (frame[i] >= 'a' && frame[i] <= 'z');
    if (ok) {
        memcpy(result, frame + 1, 10);
        result[10] = 0;
    }
    SecureZeroMemory(frame, sizeof(frame));
    return ok;
}

int landesk_worker_password(int client_port, int server_port, char result[11])
{
    DWORD worker = installed_worker_pid(client_port, server_port);
    return worker && read_worker_password(L"\\\\.\\pipe\\LANDeskHost\\query", worker, result);
}
