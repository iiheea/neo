param(
    [Parameter(Mandatory)][string]$ExePath,
    [Parameter(Mandatory)][string]$IconPath,
    [string]$SourcePng = (Join-Path $PSScriptRoot '..\internal\rainui\assets\Rain-mark.png')
)
$ErrorActionPreference = 'Stop'
$exeFullPath = (Resolve-Path -LiteralPath $ExePath).Path
$icoFullPath = (Resolve-Path -LiteralPath $IconPath).Path
$pngFullPath = (Resolve-Path -LiteralPath $SourcePng).Path

if (-not ('RainBuild.IconResources' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
namespace RainBuild {
    public static class IconResources {
        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        public static extern IntPtr LoadLibraryExW(string path, IntPtr reserved, uint flags);
        [DllImport("kernel32.dll", SetLastError = true)]
        public static extern bool FreeLibrary(IntPtr module);
        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, EntryPoint = "FindResourceW", SetLastError = true)]
        private static extern IntPtr FindNamedResource(IntPtr module, string name, IntPtr type);
        [DllImport("kernel32.dll", EntryPoint = "FindResourceW", SetLastError = true)]
        private static extern IntPtr FindIDResource(IntPtr module, IntPtr name, IntPtr type);
        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern uint SizeofResource(IntPtr module, IntPtr resource);
        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr LoadResource(IntPtr module, IntPtr resource);
        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr LockResource(IntPtr resource);
        private static byte[] Read(IntPtr module, IntPtr resource) {
            if (resource == IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
            var size = checked((int)SizeofResource(module, resource));
            var pointer = LockResource(LoadResource(module, resource));
            if (size == 0 || pointer == IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
            var result = new byte[size];
            Marshal.Copy(pointer, result, 0, size);
            return result;
        }
        public static byte[] Group(IntPtr module) {
            return Read(module, FindNamedResource(module, "IDI_RAIN", new IntPtr(14)));
        }
        public static byte[] Image(IntPtr module, int id) {
            return Read(module, FindIDResource(module, new IntPtr(id), new IntPtr(3)));
        }
    }
}
'@
}

$pngBytes = [IO.File]::ReadAllBytes($pngFullPath)
$icoBytes = [IO.File]::ReadAllBytes($icoFullPath)
if ($icoBytes.Length -lt 22 -or [BitConverter]::ToUInt16($icoBytes, 0) -ne 0 -or
    [BitConverter]::ToUInt16($icoBytes, 2) -ne 1 -or [BitConverter]::ToUInt16($icoBytes, 4) -ne 1) {
    throw 'Rain.ico must contain the single confirmed Rain PNG image.'
}
$imageLength = [BitConverter]::ToUInt32($icoBytes, 14)
$imageOffset = [BitConverter]::ToUInt32($icoBytes, 18)
if ($imageOffset -ne 22 -or $imageLength -ne $pngBytes.Length -or
    $imageOffset + $imageLength -ne $icoBytes.Length) { throw 'Rain.ico image bounds are invalid.' }
$icoImage = [byte[]]::new($imageLength)
[Array]::Copy($icoBytes, $imageOffset, $icoImage, 0, $imageLength)
$sha256 = [Security.Cryptography.SHA256]::Create()
try {
    $expectedHash = [BitConverter]::ToString($sha256.ComputeHash($pngBytes))
    if ([BitConverter]::ToString($sha256.ComputeHash($icoImage)) -ne $expectedHash) {
        throw 'Rain.ico differs from the confirmed Rain-mark.png.'
    }
    # AS_DATAFILE reads resources without executing the application.
    $module = [RainBuild.IconResources]::LoadLibraryExW($exeFullPath, [IntPtr]::Zero, 2)
    if ($module -eq [IntPtr]::Zero) { throw 'Windows could not load Rain.exe resources.' }
    try {
        $group = [RainBuild.IconResources]::Group($module)
        if ($group.Length -ne 20 -or [BitConverter]::ToUInt16($group, 2) -ne 1 -or
            [BitConverter]::ToUInt16($group, 4) -ne 1) { throw 'Rain.exe icon group is invalid.' }
        for ($index = 0; $index -lt 12; $index++) {
            if ($group[6 + $index] -ne $icoBytes[6 + $index]) { throw 'Rain.exe icon metadata differs from Rain.ico.' }
        }
        $resourceID = [BitConverter]::ToUInt16($group, 18)
        $exeImage = [RainBuild.IconResources]::Image($module, $resourceID)
        if ([BitConverter]::ToString($sha256.ComputeHash($exeImage)) -ne $expectedHash) {
            throw 'The Windows EXE icon differs from the confirmed Rain artwork.'
        }
    } finally { [void][RainBuild.IconResources]::FreeLibrary($module) }
} finally { $sha256.Dispose() }
Write-Output 'Rain EXE icon resource, ICO and confirmed PNG match exactly.'
