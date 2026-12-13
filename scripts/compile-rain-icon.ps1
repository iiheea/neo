$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path -Parent $PSScriptRoot
$programFilesX86 = [Environment]::GetFolderPath('ProgramFilesX86')
$kitsRoot = Join-Path $programFilesX86 'Windows Kits\10\bin'
$visualStudioRoot = Join-Path $programFilesX86 'Microsoft Visual Studio'

$rc = Get-ChildItem -LiteralPath $kitsRoot -Directory -ErrorAction Stop |
    Sort-Object Name -Descending |
    ForEach-Object { Join-Path $_.FullName 'x64\rc.exe' } |
    Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } |
    Select-Object -First 1
$cvtres = Get-ChildItem -LiteralPath $visualStudioRoot -Filter 'cvtres.exe' -Recurse -File -ErrorAction Stop |
    Where-Object { $_.FullName -match '\\Hostx64\\x64\\cvtres\.exe$' } |
    Sort-Object FullName -Descending |
    Select-Object -First 1 -ExpandProperty FullName
if (-not $rc -or -not $cvtres) {
    throw 'Windows SDK rc.exe and Visual Studio x64 cvtres.exe are required to regenerate the Rain icon resource.'
}

$packageDir = Join-Path $projectRoot 'cmd\rain'
$resourceFile = Join-Path $packageDir 'rain-icon.res'
$objectFile = Join-Path $packageDir 'rain_icon_windows_amd64.syso'
Push-Location $packageDir
try {
    & $rc /nologo /fo rain-icon.res rain-icon.rc
    if ($LASTEXITCODE -ne 0) { throw 'Windows resource compilation failed.' }
    & $cvtres /nologo /MACHINE:X64 /OUT:rain_icon_windows_amd64.syso rain-icon.res
    if ($LASTEXITCODE -ne 0) { throw 'COFF resource conversion failed.' }

    # cvtres emits an absolute @comp.id marker. Go's PE linker rejects this
    # unused marker, so mark it as a debug-only symbol, which the linker skips.
    $objectBytes = [IO.File]::ReadAllBytes($objectFile)
    $symbolTable = [BitConverter]::ToUInt32($objectBytes, 8)
    $symbolCount = [BitConverter]::ToUInt32($objectBytes, 12)
    if ($symbolTable -eq 0 -or ($symbolTable + 18 * $symbolCount) -gt $objectBytes.Length) {
        throw 'The generated COFF symbol table is invalid.'
    }
    $patchedCompilerMarker = $false
    $symbolIndex = 0
    while ($symbolIndex -lt $symbolCount) {
        $symbolOffset = $symbolTable + 18 * $symbolIndex
        $symbolName = [Text.Encoding]::ASCII.GetString($objectBytes, $symbolOffset, 8).TrimEnd([char]0)
        $sectionNumber = [BitConverter]::ToInt16($objectBytes, $symbolOffset + 12)
        if ($symbolName -eq '@comp.id' -and $sectionNumber -eq -1) {
            [BitConverter]::GetBytes([int16]-2).CopyTo($objectBytes, $symbolOffset + 12)
            $patchedCompilerMarker = $true
        }
        $symbolIndex += 1 + $objectBytes[$symbolOffset + 17]
    }
    if (-not $patchedCompilerMarker) { throw 'The expected cvtres compiler marker was not found.' }
    [IO.File]::WriteAllBytes($objectFile, $objectBytes)
} finally {
    Pop-Location
    if (Test-Path -LiteralPath $resourceFile -PathType Leaf) {
        Remove-Item -LiteralPath $resourceFile -Force
    }
}
if (-not (Test-Path -LiteralPath $objectFile -PathType Leaf)) {
    throw 'Rain icon resource object was not created.'
}
Write-Output ('Generated ' + $objectFile)
