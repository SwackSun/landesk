# Runs as the original desktop user so the upgraded UI retains that user's session.
$ErrorActionPreference = 'Stop'
$package = $env:LANDESK_UPDATE_FILE
$handedOff = $false
$result = '--update-failed'
$failure = $null

function Show-InstallProgress {
    Add-Type -AssemblyName System.Windows.Forms
    [Windows.Forms.Application]::EnableVisualStyles()
    $form = New-Object Windows.Forms.Form
    $form.Text = 'LANDesk 更新'
    $form.StartPosition = 'CenterScreen'
    $form.FormBorderStyle = 'FixedDialog'
    $form.ControlBox = $false
    $form.AutoScaleMode = 'Font'
    $form.Font = [Drawing.SystemFonts]::MessageBoxFont
    $form.ClientSize = [Drawing.Size]::new(400, 80)
    $form.Add_FormClosing({ param($sender, $eventArgs)
        if ($eventArgs.CloseReason -eq 'UserClosing' -and -not $sender.ControlBox) { $eventArgs.Cancel = $true }
    })
    $stage = New-Object Windows.Forms.Label
    $stage.Name = 'Stage'
    $stage.SetBounds(16, 14, 368, 24)
    $stage.Text = '正在准备更新'
    $elapsed = New-Object Windows.Forms.Label
    $elapsed.Name = 'Elapsed'
    $elapsed.SetBounds(16, 43, 368, 24)
    $elapsed.Text = '请稍候。'
    $form.Controls.AddRange(@($stage, $elapsed))
    $form.Show()
    $form.Refresh()
    return $form
}

try {
    # Deny changes or replacement between verification and Windows Installer's last read.
    $stream = [IO.File]::Open($package, 'Open', 'Read', 'Read')
    $hash = [Security.Cryptography.SHA256]::Create()
    $digest = [BitConverter]::ToString($hash.ComputeHash($stream)).Replace('-', '')
    if ($digest -ne $env:LANDESK_UPDATE_SHA256) { throw 'digest' }
    $installer = New-Object -ComObject WindowsInstaller.Installer
    $database = $installer.OpenDatabase($package, 0)
    function Read-Property($name) {
        $view = $database.OpenView("SELECT ``Value`` FROM ``Property`` WHERE ``Property``='$name'")
        [void]$view.Execute()
        $row = $view.Fetch()
        try { if ($row) { $row.StringData(1) } }
        finally {
            if ($row) { [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($row) }
            [void]$view.Close()
            [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($view)
        }
    }
    if ((Read-Property 'UpgradeCode') -ne '{40CBE2CF-560A-46AE-B1F4-3805870D49EF}' -or
        (Read-Property 'ProductVersion') -ne $env:LANDESK_UPDATE_VERSION) { throw 'identity' }
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($database)
    [void][Runtime.InteropServices.Marshal]::FinalReleaseComObject($installer)
    $parent = Get-Process -Id ([int]$env:LANDESK_UPDATE_PARENT)
    # Hold the same named object as the frontend until the new files and service are ready.
    # Open the parent handle before notifying it so even a quick exit remains waitable.
    $null = $parent.Handle
    $instance = [Threading.Mutex]::OpenExisting('Local\LANDesk.SharingWindow')
    $form = Show-InstallProgress
    $form.Controls['Stage'].Text = '正在关闭旧版 LANDesk'
    $form.Refresh()
    [Console]::WriteLine('ready')
    [Console]::Out.Flush()
    $handedOff = $true
    while (!$parent.WaitForExit(150)) { [Windows.Forms.Application]::DoEvents() }

    $form.Controls['Stage'].Text = '等待 Windows 管理员授权'
    $form.Controls['Elapsed'].Text = '安装程序将停止 LANDeskHost 服务并更新文件。'
    $form.Refresh()
    $info = New-Object Diagnostics.ProcessStartInfo
    $info.FileName = Join-Path ([Environment]::SystemDirectory) 'msiexec.exe'
    $info.Arguments = '/i "' + $package + '" /quiet /norestart LANDESKAUTOUPDATE=1'
    $info.UseShellExecute = $true
    $info.Verb = 'runas'
    $process = [Diagnostics.Process]::Start($info)
    $clock = [Diagnostics.Stopwatch]::StartNew()
    $form.Controls['Stage'].Text = "正在更新 LANDesk $env:LANDESK_UPDATE_VERSION"
    do {
        $form.Controls['Elapsed'].Text = '已用时 {0:mm\:ss}　·　安装程序将自动重启服务' -f $clock.Elapsed
        [Windows.Forms.Application]::DoEvents()
    } until ($process.WaitForExit(150))
    $code = $process.ExitCode
    if ($code -notin 0, 3010, 1641) { throw "Windows Installer 错误码 $code" }
    $form.Controls['Stage'].Text = '正在确认 LANDeskHost 服务状态'
    $form.Refresh()
    $timeout = [Diagnostics.Stopwatch]::StartNew()
    do {
        $service = Get-Service -Name LANDeskHost -ErrorAction SilentlyContinue
        if ($service -and ($service.Status -eq 'Running' -or
            ($service.StartType -eq 'Disabled' -and $service.Status -eq 'Stopped'))) { break }
        if ($timeout.Elapsed.TotalSeconds -ge 30) { throw '安装已完成，LANDeskHost 服务状态异常。' }
        [Windows.Forms.Application]::DoEvents()
        Start-Sleep -Milliseconds 150
    } while ($true)
    $result = '--update-complete'
} catch {
    if (!$handedOff) { [Console]::WriteLine('failed') }
    else { $failure = $_.Exception.GetBaseException().Message }
} finally {
    if ($stream) { $stream.Dispose() }
    if ($process) { $process.Dispose() }
    if ($parent) { $parent.Dispose() }
}

function Show-UpdateError($message) {
    $form.Controls['Stage'].Text = $message
    $form.Controls['Elapsed'].Text = '关闭此窗口以返回 LANDesk。'
    $form.ControlBox = $true
    $form.Refresh()
    while ($form.Visible) { [Windows.Forms.Application]::DoEvents(); Start-Sleep -Milliseconds 100 }
}

try {
    if ($handedOff) {
        if ($failure) { Show-UpdateError $failure }
        else {
            $form.Controls['Stage'].Text = '正在打开新版 LANDesk'
            $form.Refresh()
        }
        $frontend = $env:LANDESK_UPDATE_FRONTEND
        $install = Get-ItemPropertyValue -LiteralPath 'HKLM:\Software\LANDeskHost\InstallState\LANDeskHost' -Name InstallLocation -ErrorAction SilentlyContinue
        if ($install -and (Test-Path -LiteralPath (Join-Path $install 'landesk.exe'))) { $frontend = Join-Path $install 'landesk.exe' }
        if ($instance) { $instance.Dispose(); $instance = $null }
        try {
            Start-Process -FilePath $frontend -ArgumentList $result
        } catch {
            if ($form.IsDisposed) { $form = Show-InstallProgress }
            Show-UpdateError ('无法打开 LANDesk：' + $_.Exception.GetBaseException().Message)
        }
    }
} finally {
    if ($instance) { $instance.Dispose() }
    if ($form) { $form.Dispose() }
    if ($handedOff) {
        for ($attempt = 0; $attempt -lt 5; $attempt++) {
            try {
                [IO.File]::Delete($package)
                [IO.Directory]::Delete([IO.Path]::GetDirectoryName($package))
                break
            } catch [IO.IOException] { Start-Sleep -Milliseconds 200 }
        }
    }
}
