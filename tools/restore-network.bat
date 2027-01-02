@echo off
setlocal EnableExtensions DisableDelayedExpansion
set "RAIN_BATCH=%~f0"
set "RAIN_MODE=restore"
if not "%~2"=="" exit /b 64
if /i "%~1"=="--check" (set "RAIN_MODE=check") else if not "%~1"=="" (exit /b 64)
pushd "%SystemRoot%\System32" || exit /b 1
"%SystemRoot%\System32\WindowsPowerShell\v1.0\powershell.exe" -NoLogo -NoProfile -NonInteractive -Command "$body=([IO.File]::ReadAllText($env:RAIN_BATCH) -split '(?m)^# PowerShell\r?$',2)[1]; & ([scriptblock]::Create($body))"
set "rc=%errorlevel%"
if /i "%RAIN_MODE%"=="restore" (
    if "%rc%"=="0" (timeout.exe /t 3 /nobreak >nul 2>nul) else (pause)
)
popd
exit /b %rc%

# PowerShell
# Single-file recovery for the installed Rain profile. No downloads, elevation or Rain.exe.
$ErrorActionPreference = 'Stop'
$check = $env:RAIN_MODE -eq 'check'
$dir = Join-Path ([Environment]::GetFolderPath('ApplicationData')) 'Rain\native'
$journal = Join-Path $dir 'system-proxy.json'
$key = 'Software\Microsoft\Windows\CurrentVersion\Internet Settings'
$names = 'ProxyEnable','ProxyServer','ProxyOverride','AutoConfigURL'
$bypass = '<local>;localhost;127.*;10.*;' + ((16..31 | ForEach-Object { "172.$_.*" }) -join ';') + ';192.168.*'

# Match the session name in src/recovery.rs. Open existing events only.
$sha = [Security.Cryptography.SHA256]::Create()
try {
    $id = [BitConverter]::ToString($sha.ComputeHash([Text.Encoding]::UTF8.GetBytes($dir.ToLowerInvariant()))).Replace('-','').ToLowerInvariant()
} finally { $sha.Dispose() }
function Test-RainEvent($kind, [bool]$send = $false) {
    $event = $null
    $right = [Security.AccessControl.EventWaitHandleRights]::Modify
    if (![Threading.EventWaitHandle]::TryOpenExisting("Local\Rain-$kind-$id", $right, [ref]$event)) { return $false }
    try {
        if ($send -and !$event.Set()) { throw '断开信号未送达。' }
        return $true
    } finally { $event.Dispose() }
}

function Test-Endpoint($value) {
    return $value -cmatch '\Ahttp=127\.0\.0\.1:([1-9][0-9]{0,4});https=127\.0\.0\.1:\1\z' -and [int]$Matches[1] -le 65535
}
function Test-Same($a, $b) {
    foreach ($i in 0..3) { if (![object]::Equals($a[$i], $b[$i])) { return $false } }
    return $true
}

# Each view contains flags, server, bypass list and PAC URL. Missing registry values
# must not become empty strings. Only accept the normal DWORD and REG_SZ formats.
function Read-Snapshot($s) {
    if ($s.values.Count -ne 3 -or $s.reg.Count -ne 4 -or $null -eq $s.flags -or [int]$s.flags -notin (0..15)) { throw '记录格式错误。' }
    $lan = @([int]$s.flags) + $s.values
    $reg = [object[]]::new(4)
    foreach ($i in 0..3) {
        if ($i -and ($lan[$i] -isnot [string] -or $lan[$i].Contains([char]0))) { throw '代理字段无效。' }
        $entry = $s.reg[$i]
        if ($null -eq $entry) { continue }
        $bytes = [byte[]]$entry[1]
        if ($i -eq 0) {
            if ($entry[0] -ne 4 -or $bytes.Length -ne 4) { throw '开关格式错误。' }
            $reg[$i] = [BitConverter]::ToInt32($bytes,0)
            if ($reg[$i] -notin 0,1) { throw '开关值无效。' }
        } else {
            if ($entry[0] -ne 1 -or $bytes.Length -lt 2 -or $bytes.Length % 2) { throw '字符串格式错误。' }
            $str = [Text.Encoding]::Unicode.GetString($bytes)
            if ($str.IndexOf([char]0) -ne $str.Length - 1) { throw '字符串未正确结束。' }
            $reg[$i] = $str.Substring(0,$str.Length - 1)
        }
    }
    return @{ Lan=$lan; Reg=$reg }
}
# A port or loopback address alone is not sufficient proof of ownership.
function Test-RainSignature($state) {
    $server = $state.Lan[1]
    return (Test-Endpoint $server) -and (Test-Same $state.Lan @(3,$server,$bypass,'')) -and
        (Test-Same $state.Reg @(1,$server,$bypass,''))
}
function Read-Journal {
    if (![IO.File]::Exists($journal)) { return }
    if ([IO.FileInfo]::new($journal).Length -gt 1MB) { throw '记录过大。' }
    $j = [IO.File]::ReadAllText($journal) | ConvertFrom-Json
    $owned = Read-Snapshot $j.owned
    if (!(Test-RainSignature $owned)) { throw '接管记录不匹配。' }
    return @{ Owned=$owned; Original=(Read-Snapshot $j.original) }
}

# Compare each view separately. A change made by another client takes precedence.
function Get-Target($now, $record) {
    $out = @{ Lan=$now.Lan.Clone(); Reg=$now.Reg.Clone() }
    $direct = @{ Lan=@(1,'','',''); Reg=@(0,$null,$null,$null) }
    if (!$record) {
        if (Test-RainSignature $now) { return $direct }
        return $out
    }
    # Do not reactivate a stale Rain endpoint saved by an earlier session.
    $stale = Test-RainSignature $record.Original
    foreach ($view in 'Lan','Reg') {
        $cur = $now[$view]
        $old = $record.Original[$view]
        $owned = $record.Owned[$view]
        if ($stale) {
            if (Test-Same $cur $old) { $out[$view] = $direct[$view]; continue }
            $old = $direct[$view]
        }
        if (![object]::Equals($cur[1], $owned[1])) { continue }
        $dest = $out[$view]
        foreach ($i in 1..3) {
            if ([object]::Equals($cur[$i], $owned[$i])) { $dest[$i] = $old[$i] }
        }
        if ($cur[0] -eq $owned[0] -and ($view -eq 'Reg' -or $cur[3] -ceq $owned[3])) {
            $dest[0] = $old[0]
        } elseif ($view -eq 'Lan' -and ($cur[0] -band 2)) {
            $dest[0] = ($cur[0] -band (-bnot 2)) -bor ($old[0] -band 2)
        }
    }
    return $out
}

# WinINet's LAN settings are separate from the four legacy registry values.
function Initialize-WinInet {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;

public static class RainLan {
    [StructLayout(LayoutKind.Explicit, Size=8)]
    struct Value {
        [FieldOffset(0)] public int flags;
        [FieldOffset(0)] public IntPtr text;
    }
    [StructLayout(LayoutKind.Sequential)]
    struct Option { public int id; public Value value; }
    [StructLayout(LayoutKind.Sequential)]
    struct Options {
        public int size;
        public IntPtr connection;
        public int count, error;
        public IntPtr items;
    }
    [DllImport("wininet.dll", SetLastError=true)]
    static extern bool InternetQueryOptionW(IntPtr h, int id, ref Options data, ref int length);
    [DllImport("wininet.dll", SetLastError=true)]
    static extern bool InternetSetOptionW(IntPtr h, int id, ref Options data, int length);
    [DllImport("wininet.dll", EntryPoint="InternetSetOptionW")]
    static extern bool Notify(IntPtr h, int id, IntPtr data, int length);
    [DllImport("kernel32.dll")]
    static extern IntPtr GlobalFree(IntPtr memory);

    public static object[] Access(object[] input) {
        var items = new Option[4];
        var pin = GCHandle.Alloc(items, GCHandleType.Pinned);
        try {
            for (int i=0; i<4; i++) items[i].id = i+1;
            int size = Marshal.SizeOf(typeof(Options));
            var data = new Options {size=size, count=4, items=pin.AddrOfPinnedObject()};
            if (input != null) {
                items[0].value.flags = (int)input[0];
                for (int i=1; i<4; i++) items[i].value.text = Marshal.StringToHGlobalUni((string)input[i]);
                if (!InternetSetOptionW(IntPtr.Zero,75,ref data,size)) throw new Win32Exception();
                return null;
            }
            if (!InternetQueryOptionW(IntPtr.Zero,75,ref data,ref size)) throw new Win32Exception();
            var result = new object[4];
            result[0] = items[0].value.flags;
            for (int i=1; i<4; i++) result[i] = Marshal.PtrToStringUni(items[i].value.text) ?? "";
            return result;
        } finally {
            for (int i=1; i<4; i++) {
                var p = items[i].value.text;
                if (p == IntPtr.Zero) continue;
                if (input == null) GlobalFree(p); else Marshal.FreeHGlobal(p);
            }
            pin.Free();
        }
    }
    public static void Refresh() {
        foreach (int id in new int[]{95,39,37}) Notify(IntPtr.Zero,id,IntPtr.Zero,0);
    }
}
'@
}

function Read-WindowsProxy {
    $reg = [object[]]::new(4)
    $k = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($key)
    try {
        foreach ($i in 0..3) {
            $reg[$i] = $k.GetValue($names[$i],$null,'DoNotExpandEnvironmentNames')
            if ($null -ne $reg[$i] -and $k.GetValueKind($names[$i]) -ne @('DWord','String','String','String')[$i]) {
                throw '遇到非标准代理设置，已停止。'
            }
        }
    } finally { $k.Dispose() }
    return @{ Lan=[RainLan]::Access($null); Reg=$reg }
}
function Test-Unchanged($a, $b) {
    return (Test-Same $a.Lan $b.Lan) -and (Test-Same $a.Reg $b.Reg)
}
function Write-WindowsProxy($before, $target) {
    $k = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey($key,$true)
    try {
        if (!(Test-Unchanged $before (Read-WindowsProxy))) { return $false }
        $lan = !(Test-Same $before.Lan $target.Lan)
        if ($lan) { [void][RainLan]::Access($target.Lan) }
        # Setting the LAN options can also rewrite the four legacy values.
        foreach ($i in 0,2,3,1) {
            $v = $target.Reg[$i]
            if (!$lan -and [object]::Equals($before.Reg[$i],$v)) { continue }
            if ($null -eq $v) { $k.DeleteValue($names[$i],$false) }
            elseif ($i -eq 0) { $k.SetValue($names[$i],$v,'DWord') }
            else { $k.SetValue($names[$i],$v,'String') }
        }
    } finally { $k.Dispose() }
    [RainLan]::Refresh()
    return $true
}

try {
    if (!$check) { Write-Host '正在断开 Rain 并还原系统代理…' }
    $record = $null
    try { $record = Read-Journal } catch { Write-Host '接管记录不可用，仅检查 Rain 的完整代理特征。' }
    $uncertain = $false
    $sent = $false
    try { $sent = Test-RainEvent 'Disconnect' (!$check) } catch { $uncertain = $true }
    $timer = [Diagnostics.Stopwatch]::StartNew()
    Initialize-WinInet
    if ($check) {
        $live = Read-WindowsProxy
        $match = !(Test-Unchanged $live (Get-Target $live $record))
        Write-Host "只读检查。断开信号可用 $sent，接管记录有效 $([bool]$record)，检测到可还原的 Rain 代理 $match。"
        return
    }

    # Give a responsive owner time to close TUN and roll back. An orphaned
    # proxy or a hung owner must not force the user to launch Rain again.
    try {
        while ($timer.ElapsedMilliseconds -lt 2000 -and (Test-RainEvent 'NetworkOwner')) {
            Start-Sleep -Milliseconds 80
        }
    } catch { $uncertain = $true }
    if (!$record) { try { $record = Read-Journal } catch {} }
    $mutex = [Threading.Mutex]::new($false,'Local\Rain-System-Proxy-Lease')
    $locked = $false
    $wrote = $false
    try {
        try { $locked = $mutex.WaitOne(1800) } catch [Threading.AbandonedMutexException] { $locked = $true }
        if (!$locked) {
            # A frozen owner may still hold Rain's mutex. Only allow one
            # return to a verified direct baseline, after a delivered stop,
            # two stable full matches, and a final comparison inside Write.
            $busy = '系统代理正在被写入，无法安全还原，请稍后重试。'
            if (!$sent -or !$record -or $record.Original.Lan[0] -ne 1 -or $record.Original.Reg[0] -eq 1 -or
                !(Test-RainEvent 'NetworkOwner') -or !(Test-Unchanged (Read-WindowsProxy) $record.Owned)) { throw $busy }
            Start-Sleep -Milliseconds 400
            if (!(Test-RainEvent 'NetworkOwner') -or !(Test-Unchanged (Read-WindowsProxy) $record.Owned) -or
                !(Write-WindowsProxy $record.Owned $record.Original)) { throw $busy }
            $wrote = $true
            $uncertain = $true
        }
        $clean = 0
        for ($n=0; $n -lt 6; $n++) {
            $now = Read-WindowsProxy
            $target = Get-Target $now $record
            if (Test-Unchanged $now $target) {
                $clean++
                if ($clean -eq 2) { break }
            } else {
                if (!$locked) { throw $busy }
                if (Write-WindowsProxy $now $target) { $wrote = $true }
                $clean = 0
            }
            Start-Sleep -Milliseconds 160
        }
        if ($clean -lt 2) { throw 'Windows 代理仍在变化，请稍后重试。' }
    } finally {
        if ($locked) { $mutex.ReleaseMutex() }
        $mutex.Dispose()
    }
    try { if (Test-RainEvent 'NetworkOwner') { $uncertain = $true } } catch { $uncertain = $true }
    if (($now.Lan[0] -band 2) -or $now.Reg[0] -eq 1 -or ($now.Lan[0] -band 12)) {
        Write-Host '已保留现有代理或自动配置，未强制切换为直连。'
    } elseif ($wrote -or $sent -or $record) {
        Write-Host '已还原。Windows 系统代理已关闭。'
    } else {
        Write-Host '系统代理已关闭，无需更改。'
    }
    if ($uncertain) { throw '未确认 Rain 已停止接管。若启用了 TUN，请检查其状态。' }
} catch {
    Write-Host ('未能确认完整恢复。' + $_.Exception.Message) -ForegroundColor Yellow
    exit 1
}
