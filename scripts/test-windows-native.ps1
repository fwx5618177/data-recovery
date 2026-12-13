#requires -Version 7.2
# Run from a Windows checkout. Add -RequireNative on an acceptance host
# where a missing interactive desktop or OCR language must fail the test.
# No screenshots of existing windows, package installation or real disks.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][ValidateSet('Capture','OCR')][string]$Check,
    [string]$Cli,
    [switch]$RequireNative
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'

function Write-NativeOutcome([string]$Message, [switch]$Unavailable) {
    if ($env:GITHUB_STEP_SUMMARY) {
        Add-Content -LiteralPath $env:GITHUB_STEP_SUMMARY -Value "- $Message" -Encoding utf8
    }
    if ($Unavailable) {
        if ($RequireNative) { throw $Message }
        Write-Warning $Message
    } else {
        Write-Output $Message
    }
}

function Test-CaptureDesktop {
    if (-not [Environment]::UserInteractive -or [Diagnostics.Process]::GetCurrentProcess().SessionId -eq 0) {
        return $false
    }
    # Test access only. Never switch desktops or enumerate their windows.
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
public static class NativeCheckDesktop {
    [DllImport("user32.dll")]
    static extern IntPtr OpenInputDesktop(uint flags, bool inherit, uint access);
    [DllImport("user32.dll")]
    static extern bool CloseDesktop(IntPtr handle);
    public static bool Available() {
        IntPtr handle = OpenInputDesktop(0, false, 1); // DESKTOP_READOBJECTS
        if (handle == IntPtr.Zero) return false;
        return CloseDesktop(handle);
    }
}
'@
    return [NativeCheckDesktop]::Available()
}

function Get-WinRTAvailability {
    # The actual OCR backend uses Windows PowerShell 5.1, whose WinRT
    # projection differs from pwsh. Check the syntax there even without OCR.
    $exe = Join-Path ([Environment]::SystemDirectory) 'WindowsPowerShell\v1.0\powershell.exe'
    if (-not (Test-Path -LiteralPath $exe -PathType Leaf)) { return 'no-Windows-PowerShell' }
    $probe = @'
$ErrorActionPreference = 'Stop'
Set-StrictMode -Version 2.0
$errors = $null
$scriptPath = (Resolve-Path -LiteralPath 'internal\targetrecovery\document_windows.ps1').ProviderPath
$null = [System.Management.Automation.Language.Parser]::ParseFile($scriptPath, [ref]$null, [ref]$errors)
if ($errors.Count -ne 0) { throw ($errors -join [Environment]::NewLine) }
$null = [Windows.Foundation.Metadata.ApiInformation, Windows.Foundation, ContentType=WindowsRuntime]
foreach ($type in @('Windows.Media.Ocr.OcrEngine','Windows.Data.Pdf.PdfDocument','Windows.Graphics.Imaging.BitmapDecoder')) {
    if (-not [Windows.Foundation.Metadata.ApiInformation]::IsTypePresent($type)) {
        Write-Output 'missing-WinRT-API'
        exit 0
    }
}
$null = [Windows.Media.Ocr.OcrEngine, Windows.Media.Ocr, ContentType=WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Globalization, ContentType=WindowsRuntime]
foreach ($tag in @('zh-Hans-CN','en-US')) {
    if ([Windows.Media.Ocr.OcrEngine]::IsLanguageSupported([Windows.Globalization.Language]::new($tag))) {
        Write-Output 'ready'
        exit 0
    }
}
Write-Output 'no-supported-OCR-language'
'@
    $result = & $exe -NoLogo -NoProfile -NonInteractive -Command $probe
    if ($LASTEXITCODE -ne 0 -or $result -isnot [string] -or
        $result -cnotin @('ready','missing-WinRT-API','no-supported-OCR-language')) {
        throw 'Windows PowerShell or the WinRT availability check failed.'
    }
    return $result
}

function Invoke-WinRTRegression {
    $availability = Get-WinRTAvailability
    if ($availability -cne 'ready') {
        Write-NativeOutcome "SKIPPED Windows native image and PDF OCR ($availability)." -Unavailable
        return
    }
    $old = $env:DR_TEST_DOCUMENT_OCR
    try {
        $env:DR_TEST_DOCUMENT_OCR = '1'
        $events = & go test -json -count=1 -timeout=2m '-run=^TestNativeOfflineDocuments$' ./internal/targetrecovery
        if ($LASTEXITCODE -ne 0) {
            $events | Write-Output
            throw 'The Windows native OCR regression failed.'
        }
        $passed = 0
        foreach ($line in $events) {
            $ev = $line | ConvertFrom-Json -AsHashtable
            if ($ev['Test'] -ceq 'TestNativeOfflineDocuments' -and $ev['Action'] -ceq 'pass') { $passed++ }
        }
        if ($passed -ne 1) { throw 'Expected exactly one executed native OCR test. A skip is not a pass.' }
        Write-NativeOutcome 'PASS Windows WinRT OCR on synthetic PNG and scanned PDF, plus text-only PDF controls.'
    } finally {
        $env:DR_TEST_DOCUMENT_OCR = $old
    }
}

if (-not $IsWindows) { throw 'This check needs Windows.' }
if ($Check -eq 'Capture') {
    if (-not $Cli) { throw 'Specify the built CLI with -Cli.' }
    $interactive = Test-CaptureDesktop
    & (Join-Path $PSScriptRoot 'test-capture-disk-window.ps1') -Cli $Cli -RequirePDF -Window:$interactive
    Write-NativeOutcome 'PASS synthetic capture sequence, delayed log export, PDF generation and tamper detection.'
    if ($interactive) {
        Write-NativeOutcome 'PASS continuous capture of an owned Windows Forms fixture with a dynamic title, new log and PDF.'
    } else {
        Write-NativeOutcome 'SKIPPED real window capture because the process has no accessible interactive desktop.' -Unavailable
    }
} else {
    Push-Location (Split-Path $PSScriptRoot -Parent)
    try { Invoke-WinRTRegression } finally { Pop-Location }
}
