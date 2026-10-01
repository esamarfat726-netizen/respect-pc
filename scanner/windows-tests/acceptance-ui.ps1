[CmdletBinding()]
param(
    [Parameter(Mandatory = $true)]
    [string] $ExePath,

    [Parameter(Mandatory = $true)]
    [string] $OutputDir,

    [ValidateRange(30, 900)]
    [int] $TimeoutSeconds = 300
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

$script:Checks = [ordered]@{}
$script:Evidence = [System.Collections.ArrayList]::new()
$script:FixtureRoot = $null
$script:FixtureProfile = $null
$script:AppProcess = $null
$script:AppWindow = $null
$script:AppWindowElement = $null
$script:ExeFullPath = $null
$script:AppDescendantHistory = @{}
$script:DeadlineUtc = [DateTime]::UtcNow.AddSeconds($TimeoutSeconds)
$script:ResultPath = $null
$script:StartedAt = [DateTime]::UtcNow
$script:NativeTypeLoaded = $false
$script:CallerIsAdmin = $false

$checkNames = @(
    'windows-platform',
    'interactive-desktop-session',
    'non-elevated-medium-integrity',
    'real-executable-and-sha256',
    'isolated-fixtures-and-child-environment',
    'actual-webview2-window',
    'entry-screen-screenshot',
    'default-folder-from-isolated-localappdata',
    'consent-gates-start',
    'invalid-folder-shows-real-error',
    'custom-folder-complete-scan',
    'complete-report-saved-and-read-from-disk',
    'cache-and-logs-excluded',
    'rendered-file-priority-order',
    'rendered-process-details-order',
    'partial-scan-visible-progress-and-cancel',
    'partial-report-warning-and-saved-json',
    'partial-scan-screenshot',
    'no-external-browser-child-or-network-listener',
    'close-during-scan-stops-app-and-associated-processes',
    'harness-execution',
    'fixture-cleanup'
)
foreach ($name in $checkNames) {
    $script:Checks[$name] = [ordered]@{
        status   = 'blocked'
        details  = 'Not reached.'
        evidence = @()
    }
}

function Set-Check {
    param(
        [Parameter(Mandatory = $true)][string] $Name,
        [Parameter(Mandatory = $true)][ValidateSet('passed', 'failed', 'blocked')][string] $Status,
        [Parameter(Mandatory = $true)][string] $Details,
        [string[]] $Evidence = @()
    )
    $script:Checks[$Name] = [ordered]@{
        status   = $Status
        details  = $Details
        evidence = @($Evidence)
    }
}

function Get-RemainingSeconds {
    $remaining = [int][Math]::Floor(($script:DeadlineUtc - [DateTime]::UtcNow).TotalSeconds)
    if ($remaining -lt 0) { return 0 }
    return $remaining
}

function Assert-WithinDeadline {
    param([string] $Operation)
    if ((Get-RemainingSeconds) -le 0) {
        throw "The acceptance harness exceeded its ${TimeoutSeconds}-second timeout while $Operation."
    }
}

function Get-SanitizedError {
    param([object] $ErrorRecord)
    $text = [string]$ErrorRecord
    if ($script:FixtureRoot) {
        $text = $text.Replace($script:FixtureRoot, '<fixture>')
    }
    if ($script:FixtureProfile) {
        $text = $text.Replace($script:FixtureProfile, '<isolated-profile>')
    }
    if ($script:ExeFullPath) {
        $text = $text.Replace($script:ExeFullPath, [IO.Path]::GetFileName($script:ExeFullPath))
    }
    return $text
}

function Initialize-WindowsLibraries {
    Add-Type -AssemblyName UIAutomationClient
    Add-Type -AssemblyName UIAutomationTypes
    Add-Type -AssemblyName System.Windows.Forms
    Add-Type -AssemblyName System.Drawing

    if (-not ('PcCheckerAcceptanceNative.NativeMethods' -as [type])) {
        Add-Type -Language CSharp -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Diagnostics;
using System.Runtime.InteropServices;

namespace PcCheckerAcceptanceNative {
    [StructLayout(LayoutKind.Sequential)]
    public struct RECT {
        public int Left;
        public int Top;
        public int Right;
        public int Bottom;
    }

    public static class NativeMethods {
        private const uint TOKEN_QUERY = 0x0008;
        private const uint PROCESS_QUERY_LIMITED_INFORMATION = 0x1000;
        private const int TokenIntegrityLevel = 25;

        [DllImport("user32.dll", SetLastError = true)]
        public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);

        [DllImport("user32.dll")]
        public static extern IntPtr GetForegroundWindow();

        [DllImport("user32.dll")]
        public static extern bool IsWindowVisible(IntPtr hWnd);

        [DllImport("user32.dll")]
        public static extern bool SetForegroundWindow(IntPtr hWnd);

        [DllImport("user32.dll")]
        public static extern bool ShowWindow(IntPtr hWnd, int nCmdShow);

        [DllImport("kernel32.dll", SetLastError = true)]
        private static extern IntPtr OpenProcess(uint access, bool inherit, int processId);

        [DllImport("kernel32.dll")]
        private static extern IntPtr GetCurrentProcess();

        [DllImport("kernel32.dll")]
        private static extern bool CloseHandle(IntPtr handle);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);

        [DllImport("advapi32.dll", SetLastError = true)]
        private static extern bool GetTokenInformation(
            IntPtr token, int informationClass, IntPtr information,
            uint informationLength, out uint returnLength);

        public static int GetCurrentIntegrityRid() {
            return GetIntegrityRid(GetCurrentProcess());
        }

        public static int GetProcessIntegrityRid(int processId) {
            IntPtr process = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, processId);
            if (process == IntPtr.Zero)
                throw new Win32Exception(Marshal.GetLastWin32Error(), "OpenProcess failed for the launched PC Checker process.");
            try { return GetIntegrityRid(process); }
            finally { CloseHandle(process); }
        }

        private static int GetIntegrityRid(IntPtr process) {
            IntPtr token;
            if (!OpenProcessToken(process, TOKEN_QUERY, out token))
                throw new Win32Exception(Marshal.GetLastWin32Error(), "OpenProcessToken failed.");
            try {
                uint needed;
                GetTokenInformation(token, TokenIntegrityLevel, IntPtr.Zero, 0, out needed);
                if (needed == 0)
                    throw new Win32Exception(Marshal.GetLastWin32Error(), "Could not size the integrity-token buffer.");
                IntPtr buffer = Marshal.AllocHGlobal((int)needed);
                try {
                    if (!GetTokenInformation(token, TokenIntegrityLevel, buffer, needed, out needed))
                        throw new Win32Exception(Marshal.GetLastWin32Error(), "GetTokenInformation failed.");
                    IntPtr sid = Marshal.ReadIntPtr(buffer);
                    int subAuthorityCount = Marshal.ReadByte(sid, 1);
                    if (subAuthorityCount < 1)
                        throw new InvalidOperationException("The process integrity SID has no sub-authority.");
                    return Marshal.ReadInt32(sid, 8 + ((subAuthorityCount - 1) * 4));
                }
                finally { Marshal.FreeHGlobal(buffer); }
            }
            finally { CloseHandle(token); }
        }
    }
}
'@
    }
    $script:NativeTypeLoaded = $true
}

function Get-ElementName {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return '' }
    try { return [string]$Element.Current.Name } catch { return '' }
}

function Get-ElementAutomationId {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return '' }
    try { return [string]$Element.Current.AutomationId } catch { return '' }
}

function Get-ElementIsVisible {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return $false }
    try { return -not [bool]$Element.Current.IsOffscreen } catch { return $false }
}

function Get-ElementIsEnabled {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return $false }
    try { return [bool]$Element.Current.IsEnabled } catch { return $false }
}

function Get-ElementControlType {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return '' }
    try { return [string]$Element.Current.ControlType.ProgrammaticName } catch { return '' }
}

function Find-UiElement {
    param(
        [string] $AutomationId,
        [string] $NameContains,
        [string] $ControlTypeName,
        [switch] $VisibleOnly
    )
    if ($null -eq $script:AppWindowElement) { return $null }
    $root = $script:AppWindowElement
    $all = $null
    try {
        $all = $root.FindAll(
            [System.Windows.Automation.TreeScope]::Descendants,
            [System.Windows.Automation.Condition]::TrueCondition
        )
    } catch {
        return $null
    }

    if ($AutomationId) {
        foreach ($candidate in $all) {
            if ((Get-ElementAutomationId $candidate) -ne $AutomationId) { continue }
            if ($ControlTypeName -and (Get-ElementControlType $candidate) -ne "ControlType.$ControlTypeName") { continue }
            if ($VisibleOnly -and -not (Get-ElementIsVisible $candidate)) { continue }
            return $candidate
        }
    }
    if ($NameContains) {
        foreach ($candidate in $all) {
            if ($ControlTypeName -and (Get-ElementControlType $candidate) -ne "ControlType.$ControlTypeName") { continue }
            if ($VisibleOnly -and -not (Get-ElementIsVisible $candidate)) { continue }
            if ((Get-ElementName $candidate).IndexOf($NameContains, [StringComparison]::OrdinalIgnoreCase) -ge 0) {
                return $candidate
            }
        }
    }
    return $null
}

function Get-AccessibleText {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return '' }
    $parts = [System.Collections.Generic.List[string]]::new()
    $ownName = Get-ElementName $Element
    if ($ownName) { $parts.Add($ownName) }
    try {
        $valuePattern = $Element.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        if ($valuePattern.Current.Value) { $parts.Add([string]$valuePattern.Current.Value) }
    } catch {}
    try {
        $textPattern = $Element.GetCurrentPattern([System.Windows.Automation.TextPattern]::Pattern)
        $text = $textPattern.DocumentRange.GetText(4096)
        if ($text) { $parts.Add([string]$text) }
    } catch {}
    try {
        $children = $Element.FindAll(
            [System.Windows.Automation.TreeScope]::Descendants,
            [System.Windows.Automation.Condition]::TrueCondition
        )
        foreach ($child in $children) {
            $childName = Get-ElementName $child
            if ($childName) { $parts.Add($childName) }
            try {
                $childValue = $child.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
                if ($childValue.Current.Value) { $parts.Add([string]$childValue.Current.Value) }
            } catch {}
        }
    } catch {}
    return (($parts | Select-Object -Unique) -join ' ')
}

function Get-ScanStatus {
    $element = Find-UiElement -AutomationId 'status-scan' -NameContains 'جارٍ' -ControlTypeName 'Text'
    if ($null -eq $element) {
        $element = Find-UiElement -NameContains 'تم إلغاء الفحص' -ControlTypeName 'Text'
    }
    if ($null -eq $element) {
        $element = Find-UiElement -NameContains 'اكتمل الفحص المحلي' -ControlTypeName 'Text'
    }
    return Get-AccessibleText $element
}

function Bring-AppToFront {
    if (-not $script:NativeTypeLoaded -or $null -eq $script:AppWindow) { return }
    [void][PcCheckerAcceptanceNative.NativeMethods]::ShowWindow($script:AppWindow, 9)
    [void][PcCheckerAcceptanceNative.NativeMethods]::SetForegroundWindow($script:AppWindow)
}

function Invoke-UiControl {
    param(
        [Parameter(Mandatory = $true)][System.Windows.Automation.AutomationElement] $Element,
        [string] $Description = 'control'
    )
    if (-not (Get-ElementIsEnabled $Element)) {
        throw "$Description was disabled when it was expected to be actionable."
    }
    try {
        $invoke = $Element.GetCurrentPattern([System.Windows.Automation.InvokePattern]::Pattern)
        $invoke.Invoke()
        return
    } catch {
        if (-not (Get-ElementIsVisible $Element)) {
            throw "$Description has no usable InvokePattern and is not visible for keyboard fallback."
        }
        Bring-AppToFront
        $Element.SetFocus()
        [System.Windows.Forms.SendKeys]::SendWait('{ENTER}')
    }
}

function Set-UiText {
    param(
        [Parameter(Mandatory = $true)][System.Windows.Automation.AutomationElement] $Element,
        [Parameter(Mandatory = $true)][string] $Value,
        [string] $Description = 'text input'
    )
    try {
        $valuePattern = $Element.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        $valuePattern.SetValue($Value)
    } catch {
        if (-not (Get-ElementIsVisible $Element)) {
            throw "$Description has no ValuePattern and is not visible for keyboard fallback."
        }
        Bring-AppToFront
        $Element.SetFocus()
        [System.Windows.Forms.SendKeys]::SendWait('^a')
        [System.Windows.Forms.SendKeys]::SendWait($Value)
    }
    Start-Sleep -Milliseconds 100
    $actual = ''
    try {
        $readBack = $Element.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern)
        $actual = [string]$readBack.Current.Value
    } catch {
        $actual = Get-ElementName $Element
    }
    if ($actual -cne $Value) {
        throw "$Description did not retain the exact requested value through UI Automation."
    }
}

function Get-CheckboxState {
    param([System.Windows.Automation.AutomationElement] $Element)
    try {
        $toggle = $Element.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern)
        return $toggle.Current.ToggleState
    } catch {
        return $null
    }
}

function Set-UiCheckboxChecked {
    param([System.Windows.Automation.AutomationElement] $Element)
    $state = Get-CheckboxState $Element
    if ($null -eq $state) {
        if (-not (Get-ElementIsVisible $Element)) {
            throw 'The consent checkbox exposes no TogglePattern and is not visible for keyboard fallback.'
        }
        Bring-AppToFront
        $Element.SetFocus()
        [System.Windows.Forms.SendKeys]::SendWait(' ')
    } elseif ($state -ne [System.Windows.Automation.ToggleState]::On) {
        $toggle = $Element.GetCurrentPattern([System.Windows.Automation.TogglePattern]::Pattern)
        $toggle.Toggle()
    }
    Start-Sleep -Milliseconds 100
    if ((Get-CheckboxState $Element) -ne [System.Windows.Automation.ToggleState]::On) {
        throw 'The consent checkbox did not become checked through UI Automation.'
    }
}

function Wait-ForUiElement {
    param(
        [string] $AutomationId,
        [string] $NameContains,
        [string] $ControlTypeName,
        [int] $MaxSeconds = 15,
        [switch] $VisibleOnly
    )
    $until = [DateTime]::UtcNow.AddSeconds([Math]::Min($MaxSeconds, (Get-RemainingSeconds)))
    do {
        Assert-WithinDeadline 'waiting for a real UI Automation control'
        $element = Find-UiElement -AutomationId $AutomationId -NameContains $NameContains -ControlTypeName $ControlTypeName -VisibleOnly:$VisibleOnly
        if ($null -ne $element) { return $element }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $until)
    throw "Timed out waiting for UI Automation control '$AutomationId' / '$NameContains'."
}

function Wait-ForStatus {
    param([string] $Contains, [int] $MaxSeconds = 30)
    $until = [DateTime]::UtcNow.AddSeconds([Math]::Min($MaxSeconds, (Get-RemainingSeconds)))
    do {
        Assert-WithinDeadline "waiting for application status '$Contains'"
        $status = Get-ScanStatus
        if ($status.IndexOf($Contains, [StringComparison]::OrdinalIgnoreCase) -ge 0) { return $status }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $until)
    throw "Timed out waiting for application status '$Contains'."
}

function Capture-AppWindow {
    param([Parameter(Mandatory = $true)][string] $FileName)
    if ($null -eq $script:AppWindow -or -not [PcCheckerAcceptanceNative.NativeMethods]::IsWindowVisible($script:AppWindow)) {
        throw "Cannot capture '$FileName': the actual PC Checker window is not visible."
    }
    Bring-AppToFront
    Start-Sleep -Milliseconds 150
    if ([PcCheckerAcceptanceNative.NativeMethods]::GetForegroundWindow() -ne $script:AppWindow) {
        throw "Cannot capture '$FileName': PC Checker could not be made the foreground window, so a safe app-only screenshot cannot be guaranteed."
    }
    $rect = New-Object PcCheckerAcceptanceNative.RECT
    if (-not [PcCheckerAcceptanceNative.NativeMethods]::GetWindowRect($script:AppWindow, [ref]$rect)) {
        throw "GetWindowRect failed while capturing '$FileName'."
    }
    $width = $rect.Right - $rect.Left
    $height = $rect.Bottom - $rect.Top
    if ($width -lt 100 -or $height -lt 100) {
        throw "The PC Checker window has invalid screenshot dimensions ($width by $height)."
    }
    $path = Join-Path $script:EvidenceDirectory $FileName
    $bitmap = New-Object System.Drawing.Bitmap($width, $height)
    $graphics = [System.Drawing.Graphics]::FromImage($bitmap)
    try {
        $graphics.CopyFromScreen(
            $rect.Left, $rect.Top, 0, 0,
            (New-Object System.Drawing.Size($width, $height)),
            [System.Drawing.CopyPixelOperation]::SourceCopy
        )
        $bitmap.Save($path, [System.Drawing.Imaging.ImageFormat]::Png)
    } finally {
        $graphics.Dispose()
        $bitmap.Dispose()
    }
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        throw "Screenshot '$FileName' was not written."
    }
    [void]$script:Evidence.Add([ordered]@{
        kind = 'isolated-app-window-screenshot'
        file = [IO.Path]::GetFileName($path)
    })
    return $path
}

function Scroll-UiElementIntoView {
    param([System.Windows.Automation.AutomationElement] $Element)
    if ($null -eq $Element) { return $false }
    try {
        $scrollItem = $Element.GetCurrentPattern([System.Windows.Automation.ScrollItemPattern]::Pattern)
        $scrollItem.ScrollIntoView()
        Start-Sleep -Milliseconds 250
    } catch {
        if (-not [PcCheckerAcceptanceNative.NativeMethods]::IsWindowVisible($script:AppWindow)) { return $false }
        Bring-AppToFront
        $script:AppWindowElement.SetFocus()
        [System.Windows.Forms.SendKeys]::SendWait('{END}')
        Start-Sleep -Milliseconds 300
    }
    return (Get-ElementIsVisible $Element)
}

function Find-ResultElement {
    param([string] $AutomationId, [string] $TextContains)
    $element = Find-UiElement -AutomationId $AutomationId
    if ($null -eq $element -and $TextContains) {
        $element = Find-UiElement -NameContains $TextContains
    }
    return $element
}

function Get-ProcessSnapshot {
    $processes = @(Get-CimInstance -ClassName Win32_Process -ErrorAction Stop)
    $byPid = @{}
    foreach ($entry in $processes) {
        $byPid[[int]$entry.ProcessId] = $entry
    }
    return ,$byPid
}

function Get-AppDescendants {
    param([Parameter(Mandatory = $true)][hashtable] $ProcessMap)
    $rootPid = [int]$script:AppProcess.Id
    $found = @{}
    $frontier = @($rootPid)
    while ($frontier.Count -gt 0) {
        $parent = [int]$frontier[0]
        if ($frontier.Count -gt 1) { $frontier = @($frontier[1..($frontier.Count - 1)]) } else { $frontier = @() }
        foreach ($candidate in $ProcessMap.Values) {
            $candidatePid = [int]$candidate.ProcessId
            if ($candidatePid -eq $rootPid -or $found.ContainsKey($candidatePid)) { continue }
            if ([int]$candidate.ParentProcessId -ne $parent) { continue }
            $record = [ordered]@{
                processId       = $candidatePid
                parentProcessId = [int]$candidate.ParentProcessId
                name            = [string]$candidate.Name
                creationDate    = [string]$candidate.CreationDate
            }
            $found[$candidatePid] = $record
            $script:AppDescendantHistory[$candidatePid] = $record
            $frontier += $candidatePid
        }
    }
    return @($found.Values)
}

function Assert-NoExternalBrowserOrListener {
    param([string] $CheckName)
    try {
        if ($null -eq $script:AppProcess) { throw 'The real PC Checker process is not available for process/network verification.' }
        $processMap = Get-ProcessSnapshot
        $descendants = @(Get-AppDescendants -ProcessMap $processMap)
        $blockedNames = @('chrome.exe', 'msedge.exe', 'firefox.exe', 'iexplore.exe', 'brave.exe', 'opera.exe')
        $external = @($descendants | Where-Object { $blockedNames -contains ([string]$_.name).ToLowerInvariant() })
        if ($external.Count -gt 0) {
            Set-Check -Name $CheckName -Status 'failed' -Details 'An external browser executable was found in the actual EXE descendant process tree.'
            throw 'An external browser process was spawned below the PC Checker EXE.'
        }

        $processIds = @([int]$script:AppProcess.Id) + @($descendants | ForEach-Object { [int]$_.processId })
        $listeners = @(Get-NetTCPConnection -State Listen -ErrorAction Stop |
            Where-Object { $processIds -contains [int]$_.OwningProcess })
        if ($listeners.Count -gt 0) {
            Set-Check -Name $CheckName -Status 'failed' -Details 'A TCP listener was owned by the PC Checker EXE or one of its descendants.'
            throw 'The real application process tree owns a TCP listener.'
        }
        return [ordered]@{
            descendantCount = $descendants.Count
            webView2Descendants = @($descendants | Where-Object { ([string]$_.name).ToLowerInvariant() -eq 'msedgewebview2.exe' }).Count
            externalBrowserChildren = 0
            ownedTcpListeners = 0
        }
    } catch {
        if ($script:Checks[$CheckName].status -eq 'blocked') {
            Set-Check -Name $CheckName -Status 'failed' -Details "Could not verify the real process tree/network state: $(Get-SanitizedError $_)"
        }
        throw
    }
}

function Get-ReportFiles {
    if (-not $script:FixtureProfile) { return @() }
    return @(Get-ChildItem -LiteralPath $script:FixtureProfile -File -Filter 'PC-Checker-Report-*.json' -ErrorAction SilentlyContinue)
}

function Save-And-ReadActualReport {
    param(
        [Parameter(Mandatory = $true)][bool] $ExpectedComplete,
        [Parameter(Mandatory = $true)][string] $AutomationId,
        [Parameter(Mandatory = $true)][string] $ButtonName,
        [int] $MaxSeconds = 20
    )
    $button = Wait-ForUiElement -AutomationId $AutomationId -NameContains $ButtonName -ControlTypeName 'Button' -MaxSeconds $MaxSeconds
    if (-not (Get-ElementIsEnabled $button)) {
        throw 'The actual app report-save button is disabled after the scan finished.'
    }
    $before = @(Get-ReportFiles).Count
    Invoke-UiControl -Element $button -Description 'actual app Save report button'
    $until = [DateTime]::UtcNow.AddSeconds([Math]::Min($MaxSeconds, (Get-RemainingSeconds)))
    $savedTextSeen = $false
    do {
        Assert-WithinDeadline 'waiting for the app to save its JSON report'
        $saved = Find-UiElement -AutomationId 'text-saved-path' -NameContains '.json' -ControlTypeName 'Text'
        if ($null -ne $saved -and (Get-AccessibleText $saved).Contains('.json')) { $savedTextSeen = $true }
        $reports = @(Get-ReportFiles)
        if ($reports.Count -gt $before -and $savedTextSeen) { break }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $until)

    $reports = @(Get-ReportFiles | Sort-Object LastWriteTimeUtc -Descending)
    if ($reports.Count -le $before -or -not $savedTextSeen) {
        throw 'The actual UI did not confirm a saved path and a new report was not found under the isolated child USERPROFILE.'
    }
    $reportFile = $reports[0]
    $fullPath = [IO.Path]::GetFullPath($reportFile.FullName)
    $profileFull = [IO.Path]::GetFullPath($script:FixtureProfile).TrimEnd('\') + '\'
    if (-not $fullPath.StartsWith($profileFull, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'The actual UI report was saved outside the isolated child USERPROFILE.'
    }
    $report = Get-Content -LiteralPath $fullPath -Raw -ErrorAction Stop | ConvertFrom-Json -ErrorAction Stop
    if ([bool]$report.complete -ne $ExpectedComplete) {
        throw "The report read from disk has complete=$($report.complete), expected $ExpectedComplete."
    }
    return [pscustomobject]@{
        File   = $reportFile
        Report = $report
        IsolatedPath = $true
    }
}

function Wait-ForFileProgress {
    param([int] $MaxSeconds = 90)
    $until = [DateTime]::UtcNow.AddSeconds([Math]::Min($MaxSeconds, (Get-RemainingSeconds)))
    do {
        Assert-WithinDeadline 'waiting for live file-scan progress before cancellation'
        $status = Get-ScanStatus
        if ($status -match 'جارٍ الفحص:\s*([0-9]+)\s*من\s*([0-9]+)') {
            $done = [int]$Matches[1]
            $total = [int]$Matches[2]
            if ($done -gt 0 -and $total -gt $done) {
                $ring = Find-UiElement -AutomationId 'text-scan-progress' -NameContains '%' -ControlTypeName 'Text'
                if ($null -eq $ring) { $ring = Find-UiElement -NameContains '%' -ControlTypeName 'Text' }
                $ringText = Get-AccessibleText $ring
                if ($ringText -notmatch '([0-9]{1,3})\s*%') {
                    throw 'The UI reported file work but its actual progress-ring text was not available through UI Automation.'
                }
                $ringPercent = [int]$Matches[1]
                if ($ringPercent -lt 0 -or $ringPercent -gt 100) {
                    throw "The actual progress-ring value $ringPercent was outside 0-100."
                }
                return [pscustomobject]@{
                    status = $status
                    filesDone = $done
                    filesTotal = $total
                    ringText = $ringText
                    ringPercent = $ringPercent
                }
            }
        }
        Start-Sleep -Milliseconds 60
    } while ([DateTime]::UtcNow -lt $until)
    throw 'The harness did not observe an actual nonzero file progress update before the cancellation test timed out.'
}

function Wait-ForAppExit {
    param([int] $MaxSeconds = 20)
    if ($null -eq $script:AppProcess) { return $true }
    $until = [DateTime]::UtcNow.AddSeconds([Math]::Min($MaxSeconds, (Get-RemainingSeconds)))
    do {
        $script:AppProcess.Refresh()
        if ($script:AppProcess.HasExited) { return $true }
        Start-Sleep -Milliseconds 100
    } while ([DateTime]::UtcNow -lt $until)
    return $false
}

function New-SafeTextFile {
    param([string] $Path, [string] $Text = 'PC Checker harmless acceptance fixture')
    $parent = Split-Path -Parent $Path
    if (-not (Test-Path -LiteralPath $parent -PathType Container)) {
        [void](New-Item -ItemType Directory -Path $parent -Force)
    }
    [IO.File]::WriteAllText($Path, $Text, [Text.Encoding]::UTF8)
}

function New-LargeSafeStubFile {
    param([string] $Path, [int] $Megabytes = 16)
    $stream = New-Object IO.FileStream(
        $Path,
        [IO.FileMode]::CreateNew,
        [IO.FileAccess]::Write,
        [IO.FileShare]::None,
        1048576,
        [IO.FileOptions]::SequentialScan
    )
    $buffer = New-Object byte[] 1048576
    for ($i = 0; $i -lt $buffer.Length; $i++) { $buffer[$i] = 65 }
    try {
        for ($i = 0; $i -lt $Megabytes; $i++) {
            $stream.Write($buffer, 0, $buffer.Length)
        }
    } finally {
        $stream.Dispose()
    }
}

function Get-WindowAndEntryControl {
    $deadline = [DateTime]::UtcNow.AddSeconds([Math]::Min(30, (Get-RemainingSeconds)))
    do {
        Assert-WithinDeadline 'waiting for the real EXE WebView2 window'
        $script:AppProcess.Refresh()
        if ($script:AppProcess.HasExited) {
            throw 'The launched PC Checker EXE exited before it produced its real WebView2 entry screen (for example, runtime detection or native startup failed).'
        }
        $hwnd = $script:AppProcess.MainWindowHandle
        if ($hwnd -ne [IntPtr]::Zero) {
            try {
                $windowElement = [System.Windows.Automation.AutomationElement]::FromHandle($hwnd)
                $windowName = Get-ElementName $windowElement
                if ($windowName -eq 'PC Checker' -or $windowName -match 'PC Checker') {
                    $script:AppWindow = $hwnd
                    $script:AppWindowElement = $windowElement
                    $entry = Find-UiElement -AutomationId 'button-preview-loading' -NameContains 'الدخول إلى الفحص المحلي' -ControlTypeName 'Button'
                    if ($null -ne $entry) { return $entry }
                }
            } catch {}
        }
        Start-Sleep -Milliseconds 150
    } while ([DateTime]::UtcNow -lt $deadline)
    throw 'The process did not expose the real PC Checker entry control through Windows UI Automation.'
}

$fatalMessage = $null
$overallStatus = 'failed'
$appPidForReport = $null
$exeHash = $null
$osDescription = [Environment]::OSVersion.VersionString
$sessionId = $null
$userInteractive = [Environment]::UserInteractive
$integrityRid = $null
$appIntegrityRid = $null
$outputFull = $null
$script:EvidenceDirectory = $null

try {
    $outputFull = [IO.Path]::GetFullPath($OutputDir)
    [void](New-Item -ItemType Directory -Path $outputFull -Force)
    $script:ResultPath = Join-Path $outputFull 'acceptance-results.json'
    $script:EvidenceDirectory = Join-Path $outputFull 'acceptance-evidence'
    [void](New-Item -ItemType Directory -Path $script:EvidenceDirectory -Force)

    if ([Environment]::OSVersion.Platform -ne [PlatformID]::Win32NT) {
        Set-Check -Name 'windows-platform' -Status 'blocked' -Details 'This real GUI acceptance harness requires Windows 10/11 or Windows Server 2022.'
        throw 'Blocked: the host is not Windows.'
    }
    $windowsVersion = [Environment]::OSVersion.Version
    if ($windowsVersion.Major -lt 10) {
        Set-Check -Name 'windows-platform' -Status 'failed' -Details 'The harness supports Windows 10/11 and Windows Server 2022 or newer only.'
        throw 'Unsupported Windows version for this UI acceptance harness.'
    }
    Set-Check -Name 'windows-platform' -Status 'passed' -Details 'Running on Windows.'

    $sessionId = [Diagnostics.Process]::GetCurrentProcess().SessionId
    if (-not $userInteractive -or $sessionId -eq 0) {
        Set-Check -Name 'interactive-desktop-session' -Status 'blocked' -Details 'No interactive, non-session-0 desktop is available; UI acceptance cannot be claimed.'
        throw 'Blocked: an interactive Windows desktop session is required.'
    }
    Initialize-WindowsLibraries
    $screen = [System.Windows.Forms.Screen]::PrimaryScreen
    if ($null -eq $screen -or $screen.Bounds.Width -lt 640 -or $screen.Bounds.Height -lt 480) {
        Set-Check -Name 'interactive-desktop-session' -Status 'blocked' -Details 'The interactive session has no usable primary display.'
        throw 'Blocked: no usable desktop display is available.'
    }
    Set-Check -Name 'interactive-desktop-session' -Status 'passed' -Details "Interactive desktop is available in session $sessionId."

    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    $script:CallerIsAdmin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
    $integrityRid = [PcCheckerAcceptanceNative.NativeMethods]::GetCurrentIntegrityRid()
    if ($script:CallerIsAdmin -or $integrityRid -ne 0x2000) {
        Set-Check -Name 'non-elevated-medium-integrity' -Status 'blocked' -Details "GUI checks will continue, but this acceptance run cannot pass the non-elevated requirement (administrator=$script:CallerIsAdmin, caller integrity RID 0x$('{0:X}' -f $integrityRid)). The harness does not elevate or change security controls."
    } else {
        Set-Check -Name 'non-elevated-medium-integrity' -Status 'blocked' -Details 'The caller is medium integrity; the launched application token has not yet been verified.'
    }

    $script:ExeFullPath = [IO.Path]::GetFullPath($ExePath)
    if ([IO.Path]::GetExtension($script:ExeFullPath) -ine '.exe' -or
        -not (Test-Path -LiteralPath $script:ExeFullPath -PathType Leaf)) {
        Set-Check -Name 'real-executable-and-sha256' -Status 'failed' -Details 'ExePath must identify an existing Windows EXE; no browser, mock bridge, or build-only substitute is accepted.'
        throw 'ExePath is not an existing Windows executable.'
    }
    $exeHash = (Get-FileHash -LiteralPath $script:ExeFullPath -Algorithm SHA256 -ErrorAction Stop).Hash
    Set-Check -Name 'real-executable-and-sha256' -Status 'passed' -Details "A real EXE was selected and hashed (SHA-256 $exeHash)."

    $guid = [Guid]::NewGuid().ToString('N')
    $script:FixtureRoot = Join-Path ([IO.Path]::GetTempPath()) "pc-checker-acceptance-$guid"
    $script:FixtureProfile = Join-Path $script:FixtureRoot 'isolated-user-profile'
    $localAppData = Join-Path $script:FixtureRoot 'isolated-local-appdata'
    $roamingAppData = Join-Path $script:FixtureProfile 'AppData\Roaming'
    $tempPath = Join-Path $script:FixtureRoot 'isolated-temp'
    $defaultFolder = Join-Path $localAppData 'FiveM\FiveM.app'
    $customFolder = Join-Path $script:FixtureRoot 'custom data اختبار spaces\FiveM.app'
    $partialFolder = Join-Path $script:FixtureRoot 'partial test\FiveM.app'
    foreach ($directory in @(
        $script:FixtureProfile, $localAppData, $roamingAppData, $tempPath,
        $defaultFolder, $customFolder, $partialFolder
    )) {
        [void](New-Item -ItemType Directory -Path $directory -Force)
    }

    New-SafeTextFile -Path (Join-Path $customFolder 'readme.txt')
    New-SafeTextFile -Path (Join-Path $customFolder 'ملف اختبار.txt')
    New-SafeTextFile -Path (Join-Path $customFolder 'plugins\03-not-prioritized.txt')
    New-SafeTextFile -Path (Join-Path $customFolder 'plugins\00-addon.asi') -Text 'Harmless text fixture; not executable.'
    New-SafeTextFile -Path (Join-Path $customFolder 'plugins\01-library.dll') -Text 'Harmless text fixture; not a real library.'
    New-SafeTextFile -Path (Join-Path $customFolder 'plugins\02-helper.exe') -Text 'Harmless text fixture; not an executable.'
    New-SafeTextFile -Path (Join-Path $customFolder 'cache\excluded-cache-entry.txt')
    New-SafeTextFile -Path (Join-Path $customFolder 'Logs\excluded-log-entry.txt')

    for ($i = 0; $i -lt 5001; $i++) {
        $name = '10000-{0:D4}.txt' -f $i
        New-SafeTextFile -Path (Join-Path $partialFolder $name) -Text 'safe test fixture'
    }
    for ($i = 0; $i -lt 4; $i++) {
        $name = '000-heavy-{0:D2}.dll' -f $i
        New-LargeSafeStubFile -Path (Join-Path $partialFolder $name) -Megabytes 16
    }
    Set-Check -Name 'isolated-fixtures-and-child-environment' -Status 'passed' -Details 'Only harmless text/dummy DLL fixture files were created under a unique temporary fixture root; the harness process environment is unchanged.'

    Initialize-WindowsLibraries
    $startInfo = New-Object Diagnostics.ProcessStartInfo
    $startInfo.FileName = $script:ExeFullPath
    $startInfo.WorkingDirectory = Split-Path -Parent $script:ExeFullPath
    $startInfo.UseShellExecute = $false
    $startInfo.CreateNoWindow = $false
    $startInfo.EnvironmentVariables['USERPROFILE'] = $script:FixtureProfile
    $startInfo.EnvironmentVariables['HOME'] = $script:FixtureProfile
    $startInfo.EnvironmentVariables['LOCALAPPDATA'] = $localAppData
    $startInfo.EnvironmentVariables['APPDATA'] = $roamingAppData
    $startInfo.EnvironmentVariables['TEMP'] = $tempPath
    $startInfo.EnvironmentVariables['TMP'] = $tempPath
    $script:AppProcess = [Diagnostics.Process]::Start($startInfo)
    if ($null -eq $script:AppProcess) { throw 'Windows did not start the selected PC Checker EXE.' }
    $appPidForReport = [int]$script:AppProcess.Id
    $appIntegrityRid = [PcCheckerAcceptanceNative.NativeMethods]::GetProcessIntegrityRid($appPidForReport)
    if ($script:CallerIsAdmin -or $integrityRid -ne 0x2000 -or $appIntegrityRid -ne 0x2000) {
        Set-Check -Name 'non-elevated-medium-integrity' -Status 'blocked' -Details "GUI checks continue, but this run is not eligible to pass the non-elevated requirement (administrator=$script:CallerIsAdmin, caller RID 0x$('{0:X}' -f $integrityRid), EXE RID 0x$('{0:X}' -f $appIntegrityRid))."
    } else {
        Set-Check -Name 'non-elevated-medium-integrity' -Status 'passed' -Details 'The caller and actual PC Checker EXE are both non-administrator processes at medium integrity.'
    }

    try {
        $entryButton = Get-WindowAndEntryControl
    } catch {
        Set-Check -Name 'actual-webview2-window' -Status 'failed' -Details (Get-SanitizedError $_)
        throw
    }
    Set-Check -Name 'actual-webview2-window' -Status 'passed' -Details 'The selected native EXE PID exposed its real PC Checker WebView2 entry screen through Windows UI Automation.'
    try {
        $entryShot = Capture-AppWindow -FileName 'entry-default-folder.png'
        Set-Check -Name 'entry-screen-screenshot' -Status 'passed' -Details 'A screen capture was taken from the visible PC Checker top-level window only.' -Evidence @([IO.Path]::GetFileName($entryShot))
    } catch {
        Set-Check -Name 'entry-screen-screenshot' -Status 'failed' -Details (Get-SanitizedError $_)
        throw
    }

    Invoke-UiControl -Element $entryButton -Description 'actual entry-screen button'
    $folderInput = Wait-ForUiElement -AutomationId 'scan-folder' -NameContains 'مجلد الفحص' -ControlTypeName 'Edit' -MaxSeconds 40
    $folderValue = ''
    try {
        $folderValue = [string]$folderInput.GetCurrentPattern([System.Windows.Automation.ValuePattern]::Pattern).Current.Value
    } catch {
        $folderValue = Get-ElementName $folderInput
    }
    if ($folderValue -cne $defaultFolder) {
        Set-Check -Name 'default-folder-from-isolated-localappdata' -Status 'failed' -Details 'The folder shown by the actual UI did not match isolated child LOCALAPPDATA\FiveM\FiveM.app.'
        throw 'The actual UI default folder does not match the isolated child LOCALAPPDATA fixture.'
    }
    Set-Check -Name 'default-folder-from-isolated-localappdata' -Status 'passed' -Details 'The actual UI displayed the exact defaultFiveMpath derived from the child-only isolated LOCALAPPDATA.'

    $consent = Wait-ForUiElement -AutomationId 'checkbox-scan-consent' -NameContains 'أوافق على قراءة أسماء الملفات' -ControlTypeName 'CheckBox' -MaxSeconds 15
    $startButton = Wait-ForUiElement -AutomationId 'button-start-scan' -NameContains 'بدء الفحص المحلي' -ControlTypeName 'Button' -MaxSeconds 15
    if (Get-ElementIsEnabled $startButton) {
        Set-Check -Name 'consent-gates-start' -Status 'failed' -Details 'The real Start button was enabled before consent was checked.'
        throw 'The UI did not gate scan start on consent.'
    }
    Set-UiCheckboxChecked -Element $consent
    Start-Sleep -Milliseconds 150
    $startButton = Wait-ForUiElement -AutomationId 'button-start-scan' -NameContains 'بدء الفحص المحلي' -ControlTypeName 'Button' -MaxSeconds 10
    if (-not (Get-ElementIsEnabled $startButton)) {
        Set-Check -Name 'consent-gates-start' -Status 'failed' -Details 'Checking the actual UI consent checkbox did not enable Start.'
        throw 'The Start button remained disabled after consent was checked.'
    }
    Set-Check -Name 'consent-gates-start' -Status 'passed' -Details 'Start was disabled before consent and enabled only after the real consent checkbox was toggled through UI Automation.'

    $missingFolder = Join-Path $script:FixtureRoot 'does-not-exist\FiveM.app'
    Set-UiText -Element $folderInput -Value $missingFolder -Description 'scan folder input for invalid-path test'
    Invoke-UiControl -Element $startButton -Description 'actual Start button for invalid-folder validation'
    $errorElement = Wait-ForUiElement -AutomationId 'text-run-error' -NameContains 'تعذّر الوصول إلى مجلد FiveM' -ControlTypeName 'Text' -MaxSeconds 12
    if ((Get-AccessibleText $errorElement).IndexOf('تعذّر الوصول إلى مجلد FiveM', [StringComparison]::OrdinalIgnoreCase) -lt 0) {
        Set-Check -Name 'invalid-folder-shows-real-error' -Status 'failed' -Details 'The visible UI error did not describe the invalid FiveM folder.'
        throw 'The real app did not expose its invalid-folder error through UI Automation.'
    }
    try {
        $invalidShot = Capture-AppWindow -FileName 'invalid-folder-error.png'
        Set-Check -Name 'invalid-folder-shows-real-error' -Status 'passed' -Details 'The actual Start action produced a visible validation error for a missing FiveM.app folder.' -Evidence @([IO.Path]::GetFileName($invalidShot))
    } catch {
        Set-Check -Name 'invalid-folder-shows-real-error' -Status 'failed' -Details (Get-SanitizedError $_)
        throw
    }

    Set-UiText -Element $folderInput -Value $customFolder -Description 'scan folder input for the custom fixture test'
    $startButton = Find-UiElement -AutomationId 'button-start-scan' -NameContains 'بدء الفحص المحلي' -ControlTypeName 'Button'
    Invoke-UiControl -Element $startButton -Description 'actual Start button for the custom complete scan'
    $null = Wait-ForStatus -Contains 'اكتمل الفحص المحلي' -MaxSeconds 100
    $null = Assert-NoExternalBrowserOrListener -CheckName 'no-external-browser-child-or-network-listener'

    $completeSection = Find-UiElement -AutomationId 'section-scan-results'
    if ($null -eq $completeSection) {
        $completeSection = Find-UiElement -NameContains 'نتائج الفحص'
    }
    if ($null -eq $completeSection) { throw 'The actual results section was not exposed to UI Automation after completion.' }
    $complete = Save-And-ReadActualReport -ExpectedComplete $true -AutomationId 'button-save-report' -ButtonName 'حفظ التقرير JSON'
    $completeReport = $complete.Report
    if ([string]$completeReport.folder -cne $customFolder) {
        throw 'The complete report on disk does not contain the custom Arabic/space-containing fixture path.'
    }
    if ([int]$completeReport.fileCount -ne 6 -or [int]$completeReport.files.Count -ne 6) {
        throw "The complete fixture scan reported $($completeReport.fileCount) files; the six in-scope fixture files were expected."
    }
    if ([int]$completeReport.hashedCount -ne 3) {
        throw 'The actual complete report did not hash the three harmless .asi/.dll/.exe fixture files.'
    }
    Set-Check -Name 'custom-folder-complete-scan' -Status 'passed' -Details 'The real scanner finished against the custom Arabic/space-containing FiveM.app fixture and returned the expected six in-scope files and three hashes.'

    $completeReportFile = [IO.Path]::GetFullPath($complete.File.FullName)
    $profilePrefix = [IO.Path]::GetFullPath($script:FixtureProfile).TrimEnd('\') + '\'
    if (-not $complete.IsolatedPath -or -not $completeReportFile.StartsWith($profilePrefix, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'The completed report did not remain confined to the isolated child USERPROFILE.'
    }
    Set-Check -Name 'complete-report-saved-and-read-from-disk' -Status 'passed' -Details 'The report created by the actual UI save button was found under the isolated child USERPROFILE, read back from disk, and contained complete=true.'

    $completePaths = @($completeReport.files | ForEach-Object { [string]$_.path })
    if (($completePaths -contains 'cache/excluded-cache-entry.txt') -or
        ($completePaths -contains 'Logs/excluded-log-entry.txt') -or
        $completePaths.Count -ne 6) {
        Set-Check -Name 'cache-and-logs-excluded' -Status 'failed' -Details 'The actual disk report included an excluded cache/log file or had an unexpected file count.'
        throw 'The scanner did not respect cache/log exclusions in the isolated fixture.'
    }
    Set-Check -Name 'cache-and-logs-excluded' -Status 'passed' -Details 'Cache and Logs fixture entries were absent from the actual saved report.'

    $expectedFirst = 'plugins/00-addon.asi'
    $priorityOrderValid = $true
    for ($i = 1; $i -lt $completeReport.files.Count; $i++) {
        if ([int]$completeReport.files[$i - 1].reviewPriority -lt [int]$completeReport.files[$i].reviewPriority) {
            $priorityOrderValid = $false
        }
    }
    if (-not $priorityOrderValid -or [string]$completeReport.files[0].path -cne $expectedFirst) {
        throw 'The real scanner report did not place the expected prioritized .asi fixture first.'
    }
    $renderedFirst = Find-ResultElement -AutomationId 'result-scan-file-0' -TextContains $expectedFirst
    if ($null -eq $renderedFirst) {
        throw 'The expected first file was not available in the rendered results through UI Automation.'
    }
    $renderedFirstText = Get-AccessibleText $renderedFirst
    if (-not $renderedFirstText -or $renderedFirstText.IndexOf($expectedFirst, [StringComparison]::OrdinalIgnoreCase) -lt 0) {
        throw 'The rendered first file item did not match the priority-first report entry.'
    }
    if (-not (Scroll-UiElementIntoView $renderedFirst)) {
        throw 'The priority-first file could not be brought into the visible app window.'
    }
    try {
        $completeShot = Capture-AppWindow -FileName 'complete-priority-results.png'
    } catch {
        Set-Check -Name 'rendered-file-priority-order' -Status 'failed' -Details (Get-SanitizedError $_)
        throw
    }

    $processSummary = Find-UiElement -AutomationId 'toggle-processes' -NameContains 'العمليات' -ControlTypeName 'Button'
    if ($null -eq $processSummary) {
        $processSummary = Find-UiElement -NameContains 'العمليات (' -ControlTypeName 'Group'
    }
    if ($null -eq $processSummary) { throw 'The actual rendered process-details disclosure was not exposed through UI Automation.' }
    if (@($completeReport.processes).Count -lt 1) { throw 'The actual Windows process inventory in the saved report was empty.' }
    if (-not (Scroll-UiElementIntoView $processSummary)) {
        throw 'The actual process-details disclosure could not be brought into the visible app window.'
    }
    Invoke-UiControl -Element $processSummary -Description 'actual rendered process-details disclosure'
    $expectedFirstProcess = [string]$completeReport.processes[0].name
    $processItem = Find-ResultElement -AutomationId 'result-scan-process-0' -TextContains $expectedFirstProcess
    if ($null -eq $processItem) {
        $processItem = Find-UiElement -NameContains $expectedFirstProcess
    }
    $processItemText = Get-AccessibleText $processItem
    if ($null -eq $processItem -or -not $processItemText -or $processItemText.IndexOf($expectedFirstProcess, [StringComparison]::OrdinalIgnoreCase) -lt 0) {
        throw 'The first UI-rendered process detail did not match the actual report order.'
    }
    if (-not (Scroll-UiElementIntoView $processItem)) {
        throw 'The first process detail could not be brought into the visible app window.'
    }
    try {
        $processShot = Capture-AppWindow -FileName 'complete-process-details.png'
        Set-Check -Name 'rendered-process-details-order' -Status 'passed' -Details 'The expanded UI process details rendered the first process in the same order as the actual Windows report.' -Evidence @([IO.Path]::GetFileName($processShot))
    } catch {
        Set-Check -Name 'rendered-process-details-order' -Status 'failed' -Details (Get-SanitizedError $_)
        throw
    }

    $scanStatus = Get-ScanStatus
    if ($scanStatus) {
        [void]$script:Evidence.Add([ordered]@{
            kind = 'uia-observation'
            screen = 'completed'
            observed = 'The actual UI reported completion; only the status category is retained.'
        })
    }

    $partialInput = Find-UiElement -AutomationId 'scan-folder' -NameContains 'مجلد الفحص' -ControlTypeName 'Edit'
    Set-UiText -Element $partialInput -Value $partialFolder -Description 'scan folder input for cancellation test'
    $startButton = Find-UiElement -AutomationId 'button-start-scan' -NameContains 'بدء الفحص المحلي' -ControlTypeName 'Button'
    Invoke-UiControl -Element $startButton -Description 'actual Start button for cancellation test'
    $observedProgress = Wait-ForFileProgress -MaxSeconds 120
    $null = Wait-ForUiElement -AutomationId 'button-cancel-scan' -NameContains 'إلغاء' -ControlTypeName 'Button' -MaxSeconds 10
    $cancelShot = Capture-AppWindow -FileName 'scan-progress-before-cancel.png'
    $cancelButton = Find-UiElement -AutomationId 'button-cancel-scan' -NameContains 'إلغاء' -ControlTypeName 'Button'
    Invoke-UiControl -Element $cancelButton -Description 'actual Cancel scan button'
    $null = Wait-ForStatus -Contains 'تم إلغاء الفحص' -MaxSeconds 30
    $partialResult = Save-And-ReadActualReport -ExpectedComplete $false -AutomationId 'button-save-report' -ButtonName 'حفظ التقرير JSON'
    $partialReport = $partialResult.Report
    if ([bool]$partialReport.complete -or @($partialReport.warnings).Count -lt 1) {
        throw 'The actual disk report after cancel was not explicitly marked partial with a warning.'
    }
    if ([int]$partialReport.fileCount -le 0 -or
        [int]$partialReport.fileCount -ne @($partialReport.files).Count -or
        [int]$partialReport.fileCount -ge 5000) {
        throw 'The partial fixture report did not retain a bounded partial result as expected.'
    }
    $cancellationWarning = @($partialReport.warnings | Where-Object { $_ -match 'الإلغاء|cancel|توقف' })
    if ($cancellationWarning.Count -lt 1) {
        throw 'The actual cancelled report did not contain an explicit cancellation/stop warning.'
    }
    $partialResultElement = Find-UiElement -AutomationId 'section-scan-results' -NameContains 'نتائج جزئية'
    if ($null -eq $partialResultElement) {
        $partialResultElement = Find-UiElement -NameContains 'نتائج جزئية'
    }
    if ($null -eq $partialResultElement) { throw 'The cancelled run did not render its partial-results warning in the actual UI.' }
    if (-not (Scroll-UiElementIntoView $partialResultElement)) {
        throw 'The partial-results section could not be brought into the visible app window.'
    }
    $partialSectionText = Get-AccessibleText $partialResultElement
    if ($partialSectionText.IndexOf('نتائج جزئية', [StringComparison]::OrdinalIgnoreCase) -lt 0) {
        $partialTitle = Find-UiElement -NameContains 'نتائج جزئية'
        if ($null -eq $partialTitle) {
            throw 'The actual rendered results section did not expose its explicit partial-results heading.'
        }
    }
    $partialPriorityValid = $true
    for ($i = 1; $i -lt @($partialReport.files).Count; $i++) {
        if ([int]$partialReport.files[$i - 1].reviewPriority -lt [int]$partialReport.files[$i].reviewPriority) {
            $partialPriorityValid = $false
        }
    }
    if (-not $partialPriorityValid) {
        throw 'The cancelled-run disk report was not ordered by review priority.'
    }
    $partialExpectedFirst = [string]$partialReport.files[0].path
    $partialRenderedFirst = Find-ResultElement -AutomationId 'result-scan-file-0' -TextContains $partialExpectedFirst
    if ($null -eq $partialRenderedFirst) {
        throw 'The cancelled-run UI did not render its first priority-sorted file through UI Automation.'
    }
    $partialRenderedText = Get-AccessibleText $partialRenderedFirst
    if (-not $partialRenderedText -or $partialRenderedText.IndexOf($partialExpectedFirst, [StringComparison]::OrdinalIgnoreCase) -lt 0) {
        throw 'The cancelled-run first rendered file did not match the actual partial report order.'
    }
    if (-not (Scroll-UiElementIntoView $partialRenderedFirst)) {
        throw 'The cancelled-run first file could not be brought into the visible app window.'
    }
    try {
        $partialShot = Capture-AppWindow -FileName 'partial-results-after-cancel.png'
        Set-Check -Name 'rendered-file-priority-order' -Status 'passed' -Details 'Both the complete and cancelled UI result lists rendered their first file in the same review-priority order as the corresponding disk reports.' -Evidence @([IO.Path]::GetFileName($completeShot), [IO.Path]::GetFileName($partialShot))
        Set-Check -Name 'partial-scan-visible-progress-and-cancel' -Status 'passed' -Details "The actual UI exposed live file progress ($($observedProgress.filesDone) of $($observedProgress.filesTotal)) and ring text '$($observedProgress.ringText)', then the real Cancel action reached its cancelled state." -Evidence @([IO.Path]::GetFileName($cancelShot), [IO.Path]::GetFileName($partialShot))
        Set-Check -Name 'partial-scan-screenshot' -Status 'passed' -Details 'Screenshots were captured from the isolated fixture app window while progressing and after cancellation.'
        Set-Check -Name 'partial-report-warning-and-saved-json' -Status 'passed' -Details 'The actual app saved JSON under its isolated child USERPROFILE; disk contents were read back and showed complete=false with a cancellation warning.'
    } catch {
        Set-Check -Name 'partial-scan-screenshot' -Status 'failed' -Details (Get-SanitizedError $_)
        throw
    }

    $null = Assert-NoExternalBrowserOrListener -CheckName 'no-external-browser-child-or-network-listener'
    Set-Check -Name 'no-external-browser-child-or-network-listener' -Status 'passed' -Details 'Across live scans, no external browser child and no app-tree TCP listener were observed; only the embedded WebView2 runtime is allowed.'

    $closeInput = Find-UiElement -AutomationId 'scan-folder' -NameContains 'مجلد الفحص' -ControlTypeName 'Edit'
    Set-UiText -Element $closeInput -Value $partialFolder -Description 'scan folder input for close-while-running test'
    $startButton = Find-UiElement -AutomationId 'button-start-scan' -NameContains 'بدء الفحص المحلي' -ControlTypeName 'Button'
    Invoke-UiControl -Element $startButton -Description 'actual Start button for close-while-running test'
    $closeProgress = Wait-ForFileProgress -MaxSeconds 90
    $null = Assert-NoExternalBrowserOrListener -CheckName 'no-external-browser-child-or-network-listener'
    $closeShot = Capture-AppWindow -FileName 'scan-progress-before-window-close.png'
    $null = $closeProgress
    $closedNaturally = $false
    try {
        $windowPattern = $script:AppWindowElement.GetCurrentPattern([System.Windows.Automation.WindowPattern]::Pattern)
        $windowPattern.Close()
    } catch {
        if (-not [PcCheckerAcceptanceNative.NativeMethods]::IsWindowVisible($script:AppWindow)) {
            throw 'The PC Checker window disappeared before the close action could be verified.'
        }
        Bring-AppToFront
        $script:AppWindowElement.SetFocus()
        [System.Windows.Forms.SendKeys]::SendWait('%{F4}')
    }
    $closedNaturally = Wait-ForAppExit -MaxSeconds 5
    if (-not $closedNaturally -and [PcCheckerAcceptanceNative.NativeMethods]::IsWindowVisible($script:AppWindow)) {
        Bring-AppToFront
        $script:AppWindowElement.SetFocus()
        [System.Windows.Forms.SendKeys]::SendWait('%{F4}')
        $closedNaturally = Wait-ForAppExit -MaxSeconds 15
    }
    if (-not $closedNaturally) {
        Set-Check -Name 'close-during-scan-stops-app-and-associated-processes' -Status 'failed' -Details 'Closing the actual window during a live scan did not stop the launched app process within 20 seconds.'
        throw 'The actual app process did not exit after its window was closed during scanning.'
    }
    $knownDescendants = @($script:AppDescendantHistory.Values)
    $lingering = @()
    $lingerUntil = [DateTime]::UtcNow.AddSeconds([Math]::Min(15, (Get-RemainingSeconds)))
    do {
        $lingering = @()
        foreach ($record in $knownDescendants) {
            try {
                $childProcess = Get-Process -Id ([int]$record.processId) -ErrorAction Stop
                $childProcess.Refresh()
                if (-not $childProcess.HasExited) {
                    $lingering += [int]$record.processId
                }
            } catch {}
        }
        if ($lingering.Count -eq 0) { break }
        Start-Sleep -Milliseconds 150
    } while ([DateTime]::UtcNow -lt $lingerUntil)
    if ($lingering.Count -gt 0) {
        Set-Check -Name 'close-during-scan-stops-app-and-associated-processes' -Status 'failed' -Details 'The app process exited, but a process previously observed as its descendant remained alive after the close-during-scan check.'
        throw 'A launched-app descendant remained alive after closing the actual window.'
    }
    $allDescendantNames = @($knownDescendants | ForEach-Object { ([string]$_.name).ToLowerInvariant() } | Select-Object -Unique)
    if (($allDescendantNames | Where-Object { $_ -eq 'msedgewebview2.exe' }).Count -eq 0) {
        # Some WebView2 runtimes host their renderer in the app process. Process-tree absence is reported, never mistaken for a browser demo.
        $closeDetails = 'The actual app PID exited after closing the UI during a live scan; all observed descendants exited. This runtime exposed no separate WebView2 child PID.'
    } else {
        $closeDetails = 'The actual app PID exited after closing the UI during a live scan; all observed embedded WebView2 and other descendants exited.'
    }
    Set-Check -Name 'close-during-scan-stops-app-and-associated-processes' -Status 'passed' -Details $closeDetails -Evidence @([IO.Path]::GetFileName($closeShot))
    Set-Check -Name 'harness-execution' -Status 'passed' -Details 'All required real-Windows UI acceptance checks completed within the configured timeout.'
}
catch {
    $fatalMessage = Get-SanitizedError $_
    if ($script:Checks['harness-execution'].status -eq 'blocked') {
        $status = 'failed'
        if ($fatalMessage -match '^Blocked:') { $status = 'blocked' }
        Set-Check -Name 'harness-execution' -Status $status -Details $fatalMessage
    }
}
finally {
    if ($null -ne $script:AppProcess) {
        try {
            $script:AppProcess.Refresh()
            if (-not $script:AppProcess.HasExited) {
                if ($script:AppWindowElement) {
                    try {
                        $wp = $script:AppWindowElement.GetCurrentPattern([System.Windows.Automation.WindowPattern]::Pattern)
                        $wp.Close()
                    } catch {
                        try {
                            Bring-AppToFront
                            $script:AppWindowElement.SetFocus()
                            [System.Windows.Forms.SendKeys]::SendWait('%{F4}')
                        } catch {}
                    }
                }
                $null = Wait-ForAppExit -MaxSeconds 5
                $script:AppProcess.Refresh()
                if (-not $script:AppProcess.HasExited) {
                    # Narrow cleanup only: this exact EXE PID was launched by this harness.
                    Stop-Process -Id ([int]$script:AppProcess.Id) -Force -ErrorAction Stop
                    try { $script:AppProcess.WaitForExit(5000) } catch {}
                }
            }
        } catch {
            if ($script:Checks['close-during-scan-stops-app-and-associated-processes'].status -eq 'blocked') {
                Set-Check -Name 'close-during-scan-stops-app-and-associated-processes' -Status 'failed' -Details 'The launched application could not be closed during harness cleanup.'
            }
        }
    }

    if ($script:FixtureRoot -and (Test-Path -LiteralPath $script:FixtureRoot)) {
        try {
            Remove-Item -LiteralPath $script:FixtureRoot -Recurse -Force -ErrorAction Stop
            Set-Check -Name 'fixture-cleanup' -Status 'passed' -Details 'The uniquely named temporary fixture and isolated child profile were removed.'
        } catch {
            Set-Check -Name 'fixture-cleanup' -Status 'failed' -Details 'Temporary fixture cleanup failed; inspect the temporary acceptance root manually.'
        }
    } elseif ($script:FixtureRoot) {
        Set-Check -Name 'fixture-cleanup' -Status 'passed' -Details 'No temporary fixture data remained.'
    }

    $failedCount = @($script:Checks.Values | Where-Object { $_.status -eq 'failed' }).Count
    $blockedCount = @($script:Checks.Values | Where-Object { $_.status -eq 'blocked' }).Count
    $notPassedCount = @($script:Checks.Values | Where-Object { $_.status -ne 'passed' }).Count
    if ($notPassedCount -eq 0 -and $failedCount -eq 0 -and $blockedCount -eq 0) {
        $overallStatus = 'passed'
    } elseif ($failedCount -gt 0) {
        $overallStatus = 'failed'
    } elseif ($blockedCount -gt 0) {
        $overallStatus = 'blocked'
    } else {
        $overallStatus = 'failed'
    }

    if ($script:ResultPath) {
        $result = [ordered]@{
            schemaVersion = 1
            overall = $overallStatus
            result = $overallStatus
            passed = ($overallStatus -eq 'passed')
            source = 'real-windows-pc-checker-webview2-exe'
            startedAtUtc = $script:StartedAt.ToString('o')
            finishedAtUtc = [DateTime]::UtcNow.ToString('o')
            durationSeconds = [Math]::Round(([DateTime]::UtcNow - $script:StartedAt).TotalSeconds, 2)
            timeoutSeconds = $TimeoutSeconds
            executableFileName = if ($script:ExeFullPath) { [IO.Path]::GetFileName($script:ExeFullPath) } else { [IO.Path]::GetFileName($ExePath) }
            executableSha256 = $exeHash
            launchedProcessId = $appPidForReport
            environment = [ordered]@{
                operatingSystem = $osDescription
                userInteractive = $userInteractive
                sessionId = $sessionId
                currentIntegrityRid = $integrityRid
                applicationIntegrityRid = $appIntegrityRid
            }
            failure = $fatalMessage
            checks = @($script:Checks.Values)
            evidence = @($script:Evidence.ToArray())
        }
        try {
            $json = $result | ConvertTo-Json -Depth 12
            [IO.File]::WriteAllText($script:ResultPath, $json, [Text.Encoding]::UTF8)
        } catch {
            Write-Error "Could not write acceptance-results.json: $(Get-SanitizedError $_)"
        }
    }
}

if ($overallStatus -ne 'passed') {
    Write-Error "PC Checker real-Windows UI acceptance result: $overallStatus. See acceptance-results.json in OutputDir. $fatalMessage"
    exit 1
}
Write-Output "PC Checker real-Windows UI acceptance passed. Results: $script:ResultPath"