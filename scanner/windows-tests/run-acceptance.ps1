[CmdletBinding()]
param([string]$OutputDir = "")

$ErrorActionPreference = "Stop"
$scanner = Split-Path $PSScriptRoot -Parent
if (-not $OutputDir) { $OutputDir = Join-Path $scanner "windows-evidence" }
New-Item -ItemType Directory -Force -Path $OutputDir | Out-Null
$OutputDir = (Resolve-Path $OutputDir).Path
$summaryPath = Join-Path $OutputDir "run-summary.json"
$summary = [ordered]@{
    source = "actual-windows"
    windowsVerified = $false
    operatingSystem = [Environment]::OSVersion.VersionString
    uiRequired = $true
    coreTestsPassed = $false
    nativeBuildPassed = $false
    manifestAsInvoker = $false
    uiAcceptancePassed = $false
    executableSha256 = $null
    failure = $null
}

function Save-Summary {
    $summary | ConvertTo-Json -Depth 8 | Set-Content -Encoding utf8 $summaryPath
}

try {
    if ([Environment]::OSVersion.Platform -ne "Win32NT") {
        throw "This runner must execute on Windows, not a cross-compiler or compatibility layer."
    }
    Push-Location $scanner
    try {
        & go version | Tee-Object -FilePath (Join-Path $OutputDir "go-version.txt")
        if ($LASTEXITCODE -ne 0) { throw "Go is not available." }
        & go vet ./... 2>&1 | Tee-Object -FilePath (Join-Path $OutputDir "go-vet.txt")
        if ($LASTEXITCODE -ne 0) { throw "Windows go vet failed." }
        & go test -count=1 -v ./... 2>&1 | Tee-Object -FilePath (Join-Path $OutputDir "windows-core-tests.txt")
        if ($LASTEXITCODE -ne 0) { throw "Real Windows scanner acceptance tests failed." }
        $summary.coreTestsPassed = $true
        $exe = Join-Path $OutputDir "PC-Checker-Windows.exe"
        & go build -trimpath "-ldflags=-H windowsgui" -o $exe .
        if ($LASTEXITCODE -ne 0) { throw "Native Windows GUI build failed." }
        $summary.nativeBuildPassed = $true
        $summary.executableSha256 = (Get-FileHash -Algorithm SHA256 $exe).Hash
    } finally {
        Pop-Location
    }

    # Inspect the manifest in the actual binary, not merely its XML source.
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Text;
public static class PCCheckerManifest {
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern IntPtr LoadLibraryEx(string file, IntPtr reserved, uint flags);
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern IntPtr FindResource(IntPtr module, IntPtr name, IntPtr type);
    [DllImport("kernel32.dll")] static extern uint SizeofResource(IntPtr module, IntPtr resource);
    [DllImport("kernel32.dll")] static extern IntPtr LoadResource(IntPtr module, IntPtr resource);
    [DllImport("kernel32.dll")] static extern IntPtr LockResource(IntPtr resource);
    [DllImport("kernel32.dll")] static extern bool FreeLibrary(IntPtr module);
    public static string Read(string file) {
        IntPtr module = LoadLibraryEx(file, IntPtr.Zero, 0x00000002);
        if(module == IntPtr.Zero) throw new Exception("Cannot inspect executable resources.");
        try {
            IntPtr resource = FindResource(module, new IntPtr(1), new IntPtr(24));
            if(resource == IntPtr.Zero) throw new Exception("The EXE has no explicit execution manifest.");
            uint size = SizeofResource(module, resource);
            IntPtr bytesPtr = LockResource(LoadResource(module, resource));
            if(bytesPtr == IntPtr.Zero || size == 0) throw new Exception("Cannot read executable manifest.");
            byte[] bytes = new byte[size];
            Marshal.Copy(bytesPtr, bytes, 0, bytes.Length);
            return Encoding.UTF8.GetString(bytes);
        } finally { FreeLibrary(module); }
    }
}
'@
    $embeddedManifest = [PCCheckerManifest]::Read($exe)
    $embeddedManifest | Set-Content -Encoding utf8 (Join-Path $OutputDir "embedded-manifest.xml")
    [xml]$xml = $embeddedManifest.Trim([char]0).TrimStart([char]0xFEFF)
    $execution = $xml.SelectSingleNode("//*[local-name()='requestedExecutionLevel']")
    if (-not $execution -or $execution.level -ne "asInvoker" -or $execution.uiAccess -ne "false") {
        throw "The release EXE must explicitly request asInvoker and uiAccess=false."
    }
    $summary.manifestAsInvoker = $true
    Save-Summary

    # This launches the EXE and drives its actual embedded window. It does not
    # substitute a browser page, injected bridge, or scanner fake.
    # Windows PowerShell 5.1 has the framework UI Automation/WPF assemblies
    # available on Windows 10/11 and the Windows Server runner images.
    & powershell.exe -NoProfile -File (Join-Path $PSScriptRoot "acceptance-ui.ps1") -ExePath $exe -OutputDir $OutputDir 2>&1 |
        Tee-Object -FilePath (Join-Path $OutputDir "ui-harness.txt")
    $uiExitCode = $LASTEXITCODE
    $guiEvidence = Join-Path $OutputDir "acceptance-results.json"
    if (-not (Test-Path $guiEvidence)) { throw "UI acceptance produced no evidence." }
    $gui = Get-Content -Raw $guiEvidence | ConvertFrom-Json
    if ($uiExitCode -ne 0 -or $gui.overall -ne "passed") {
        throw "Windows UI acceptance failed or was blocked. Read acceptance-results.json."
    }
    $summary.uiAcceptancePassed = $true
    $summary.windowsVerified = $true
} catch {
    $summary.failure = $_.Exception.Message
    Write-Warning $summary.failure
} finally {
    Save-Summary
}
if (-not $summary.windowsVerified) {
    throw "Windows acceptance is NOT complete. Build/core success is not proof of the GUI checks."
}