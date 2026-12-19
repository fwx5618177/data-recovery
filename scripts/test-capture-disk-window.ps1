#requires -Version 7.2
# Offline checks. Never launch a disk tool or approve an external process.
# -Window creates and captures only the test's own neutral Windows Forms child.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Cli,
    [switch]$RequirePDF,
    [switch]$Window
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$file = Join-Path $PSScriptRoot 'capture-disk-window.ps1'
$tokens = $null
$errors = $null
$ast = [Management.Automation.Language.Parser]::ParseFile($file,[ref]$tokens,[ref]$errors)
if ($errors.Count) { throw ($errors -join [Environment]::NewLine) }
$fixtureCode = [Management.Automation.Language.Parser]::ParseFile($PSCommandPath,[ref]$null,[ref]$null).Find({
    param($node)
    $node -is [Management.Automation.Language.AssignmentStatementAst] -and $node.Left.Extent.Text -ceq '$childCode'
},$true)
$null = [Management.Automation.Language.Parser]::ParseInput($fixtureCode.Right.Expression.Value,[ref]$null,[ref]$errors)
if ($errors.Count) { throw ($errors -join [Environment]::NewLine) }
$native = $ast.Find({
    param($node)
    $node -is [Management.Automation.Language.AssignmentStatementAst] -and $node.Left.Extent.Text -ceq '$nativeCode'
},$false)
if ($native.Right.Expression -isnot [Management.Automation.Language.StringConstantExpressionAst]) {
    throw 'Expected one literal native capture implementation.'
}
# Compile the real P/Invoke declarations even on hosts where they cannot run.
Add-Type -TypeDefinition $native.Right.Expression.Value
$WaitLogSeconds = 0
$FinalFrame = $false
$OwnedExport = $false
$ExpectedSerial = $null
$ExpectedExeSHA256 = $null
$functions = @{}
$allowed = @(
    'Assert-ExpectedSerial','Assert-OwnedExportPaths','Get-TitleObservation','Assert-SameTitle','Wait-CaptureGap','Get-LogCoverage',
    'Wait-ApprovedLog','Get-CaptureApproval','Confirm-CapturePlan','Write-CaptureResponse','Start-ReviewedUtility',
    'Assert-CaptureOptions','Assert-CaptureBudget','Assert-TargetIdentity',
    'Get-EvidenceDigest','Get-EvidenceStreamDigest','Save-EvidenceFile','Save-EvidenceJson',
    'Invoke-EvidenceCli','Invoke-CaptureImport','Invoke-CaptureSequence'
)
foreach ($definition in $ast.FindAll({ param($node) $node -is [Management.Automation.Language.FunctionDefinitionAst] },$false)) {
    $functions[$definition.Name] = $definition.Extent.Text
    if ($definition.Name -in $allowed) { . ([scriptblock]::Create($definition.Extent.Text)) }
}
function Assert-Rejected([scriptblock]$Check, [string]$Reason) {
    try { $null = & $Check } catch {
        if ($_.Exception.Message -notlike "*$Reason*") { throw }
        return
    }
    throw "Expected failure containing $Reason"
}
function Resolve-LocalEvidencePath([string]$Path,[bool]$New) {
    if ((Test-Path -LiteralPath $Path) -eq $New) { throw 'Unexpected path state.' }
    return $Path
}
function New-EvidenceDirectory([string]$Path) {
    $null = Resolve-LocalEvidencePath $Path $true
    $null = [IO.Directory]::CreateDirectory($Path)
}
function Assert-CurrentTarget {
    if ($script:lostTarget) { throw 'Simulated window disconnected.' }
}
function Read-WindowFrame {
    $script:frames++
    if ($script:frames -eq $script:failAt) { throw 'Simulated target changed.' }
    return [pscustomobject]@{
        capturedUTC = [DateTime]::UtcNow.ToString('O')
        width = 2; height = 2
        titleBefore = "Synthetic fixture [$($script:frames)%]"
        titleAfter = "Synthetic fixture [$($script:frames + 1)%]"
        png = [Convert]::FromBase64String('iVBORw0KGgoAAAANSUhEUgAAAAIAAAACCAIAAAD91JpzAAAAE0lEQVR4nGMQdlr0//9/BiAGsgA2SAfpApx8cQAAAABJRU5ErkJggg==')
    }
}
# Intercept only the script's explicit waits, never wait in the fixture.
function Start-Sleep([int]$Seconds) {
    if ($Seconds -ne 1) { throw 'Unexpected interval.' }
    $script:waits++
}
function Assert-PrintedEvidence($Summary,[string]$Capture,[string]$Imported,[int]$Images) {
    $pdfPath = Join-Path $Imported 'summary.pdf'
    $record = Get-Content -LiteralPath (Join-Path $Capture 'capture-import.json') -Raw | ConvertFrom-Json
    $bytes = [IO.File]::ReadAllBytes($pdfPath)
    $pdfContent = [Text.Encoding]::ASCII.GetString($bytes)
    $html = Get-Content -LiteralPath (Join-Path $Imported 'summary.html') -Raw
    if ($pdfContent -cnotmatch '^%PDF-' -or $pdfContent -cnotmatch '%%EOF\s*$' -or
        $pdfContent -cnotmatch '/Subtype\s*/Image' -or
        ([regex]::Matches($html,'<img ')).Count -ne $Images -or
        (Get-FileHash -LiteralPath $pdfPath -Algorithm SHA256).Hash -ine $record.pdfSHA256) {
        throw 'PDF, image embedding, HTML references or PDF hash missing.'
    }
    $check = Invoke-EvidenceCli $cliPath @('surface-verify','--sha256',$Summary.import.indexSHA256,$Imported)
    if (-not $check.intact -or -not $check.pinned -or $check.checkedFiles -ne $record.checkedFiles) {
        throw 'Independent archive verification failed.'
    }
}

function Assert-CLIDeniesFixture([int]$ChildId) {
    $capture = Join-Path $dir 'rejected capture'
    $report = Join-Path $dir 'rejected report'
    $psi = [Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = $cliPath
    $psi.UseShellExecute = $false
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.StandardOutputEncoding = [Text.UTF8Encoding]::new($false,$true)
    foreach ($arg in @('surface-capture','--tool','HDTune','--pid',"$ChildId",'--output',$capture,'--import-output',$report)) {
        $psi.ArgumentList.Add($arg)
    }
    $check = [Diagnostics.Process]::Start($psi)
    try {
        $stdout = $check.StandardOutput.ReadToEndAsync()
        $stderr = $check.StandardError.ReadToEndAsync()
        if (-not $check.WaitForExit(45000)) {
            $check.Kill()
            throw 'CLI preview did not terminate.'
        }
        $null = $stderr.GetAwaiter().GetResult()
        $raw = $stdout.GetAwaiter().GetResult().Trim()
        $denied = $raw | ConvertFrom-Json
        if ($check.ExitCode -eq 0 -or $raw.Contains("`n") -or $denied.status -cne 'failed' -or
            $denied.command -cne 'surface-capture' -or $denied.error -notlike '*does not match the selected tool*' -or
            (Test-Path -LiteralPath $capture) -or (Test-Path -LiteralPath $report)) {
            throw 'The CLI failed to reject the neutral fixture cleanly.'
        }
    } finally { $check.Dispose() }
}

function Invoke-NeutralWindowTest {
    if (-not $IsWindows -or -not [Environment]::UserInteractive) {
        throw '-Window requires an interactive Windows desktop. No other window will be used.'
    }
    # Use the actual production rendering and file-handling functions. The
    # CLI must REJECT this fixture, and there is no production test bypass.
    Add-Type -AssemblyName System.Drawing.Common
    foreach ($name in @(
        'Assert-CurrentTarget','Get-CaptureDimensions','Read-WindowFrame',
        'Assert-ImageContent','Resolve-LocalEvidencePath','New-EvidenceDirectory'
    )) {
        . ([scriptblock]::Create($functions[$name]))
    }
    function Start-Sleep([int]$Seconds) { [Threading.Thread]::Sleep($Seconds * 1000) }
    $title = 'Neutral rendering fixture ' + [guid]::NewGuid().ToString('N') + ' [0%]'
    $observation = Get-TitleObservation $title
    $outputPath = Join-Path $dir 'owned window'
    $importPath = Join-Path $dir 'neutral review'
    $logPath = Join-Path $dir 'neutral-test.json'
    $childCode = @'
$ErrorActionPreference = 'Stop'
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing.Common
$form = [Windows.Forms.Form]::new()
$form.Text = $env:DR_TEST_OWN_WINDOW
$form.ClientSize = [Drawing.Size]::new(640,360)
$form.StartPosition = [Windows.Forms.FormStartPosition]::CenterScreen
$form.FormBorderStyle = [Windows.Forms.FormBorderStyle]::FixedSingle
$form.MaximizeBox = $false
$form.MinimizeBox = $false
$form.Add_Paint({
    param($sender,$eventArgs)
    $graphics = $eventArgs.Graphics
    $width = [Math]::Ceiling($sender.ClientSize.Width / 8.0)
    $height = [Math]::Ceiling($sender.ClientSize.Height / 6.0)
    foreach ($row in 0..5) {
        foreach ($column in 0..7) {
            $brush = if (($row + $column) % 2 -eq 0) { [Drawing.Brushes]::DodgerBlue } else { [Drawing.Brushes]::Gold }
            $graphics.FillRectangle($brush,[int]($column*$width),[int]($row*$height),[int]$width,[int]$height)
        }
    }
    $graphics.DrawString('SYNTHETIC RENDER TEST   /   NO DEVICE', $sender.Font, [Drawing.Brushes]::Black, 20.0, 20.0)
})
$form.Add_Shown({
    param($sender,$eventArgs)
    $sender.Refresh()
    [Console]::Out.WriteLine($sender.Handle.ToInt64())
    [Console]::Out.Flush()
})
$timer = [Windows.Forms.Timer]::new()
$timer.Interval = 250
$script:ticks = 0
$timer.Add_Tick({
    $script:ticks++
    if ($script:ticks -ge 720) { $form.Close(); return }
    $p = $script:ticks / 10.0
    if ([IO.File]::Exists($env:DR_TEST_FIRST_SIDECAR)) {
        $p = 100
        if (-not [IO.File]::Exists($env:DR_TEST_LOG)) {
            $content = '{"model":"SYNTHETIC WINDOW TEST - NO DEVICE","progress":100}'
            $f = [IO.File]::Open($env:DR_TEST_LOG,[IO.FileMode]::CreateNew,[IO.FileAccess]::Write,[IO.FileShare]::None)
            try { $bytes = [Text.Encoding]::UTF8.GetBytes($content); $f.Write($bytes,0,$bytes.Length) }
            finally { $f.Dispose() }
        }
    }
    $form.Text = $env:DR_TEST_OWN_WINDOW.Replace('[0%]',"[$p%]")
})
$timer.Start()
try { [Windows.Forms.Application]::Run($form) }
finally { $timer.Dispose(); $form.Dispose() }
'@
    $psi = [Diagnostics.ProcessStartInfo]::new()
    $psi.FileName = [Environment]::ProcessPath
    $psi.UseShellExecute = $false
    $psi.CreateNoWindow = $true
    $psi.RedirectStandardOutput = $true
    $psi.RedirectStandardError = $true
    $psi.Environment['DR_TEST_OWN_WINDOW'] = $title
    $psi.Environment['DR_TEST_FIRST_SIDECAR'] = Join-Path $outputPath 'capture-001.json'
    $psi.Environment['DR_TEST_LOG'] = $logPath
    foreach ($arg in @('-NoLogo','-NoProfile','-NonInteractive','-STA','-Command',$childCode)) {
        $psi.ArgumentList.Add($arg)
    }
    $process = [Diagnostics.Process]::Start($psi)
    try {
        $errors = $process.StandardError.ReadToEndAsync()
        $firstLine = $process.StandardOutput.ReadLineAsync()
        if (-not $firstLine.Wait(20000)) { throw 'The neutral fixture did not present a handle.' }
        $value = $firstLine.GetAwaiter().GetResult()
        if ($value -notmatch '^[1-9][0-9]*$') {
            if ($process.HasExited) { throw ('WinForms failed: ' + $errors.GetAwaiter().GetResult()) }
            throw 'The fixture did not supply a valid handle.'
        }
        $hwnd = [IntPtr]::new([long]$value)
        $ProcessId = $process.Id
        $started = $process.StartTime.ToUniversalTime()
        $exe = [Environment]::ProcessPath
        Assert-CurrentTarget
        $dimensions = Get-CaptureDimensions
        Assert-CLIDeniesFixture $ProcessId
        Assert-CurrentTarget
        $target = [ordered]@{
            tool = 'neutral-render-fixture'; processId = $ProcessId; title = $title
            width = $dimensions[0]; height = $dimensions[1]; fixture = $true
            waitLogSeconds = 15; log = $logPath; finalFrame = $true
        }
        # Select a parser for a synthetic summary. Keep the fixture identity
        # unmodified. The production CLI has already rejected this executable.
        $Tool = 'HDTune'
        $FinalFrame = $true
        if (Test-Path -LiteralPath $logPath) { throw 'Expected a new fixture log.' }
        $logHash = $null
        $Count = 2
        $IntervalSeconds = 1
        $PDF = [bool]$RequirePDF
        $actual = Invoke-CaptureSequence
        $first = Get-Content -LiteralPath (Join-Path $outputPath 'capture-001.json') -Raw | ConvertFrom-Json
        $last = Get-Content -LiteralPath (Join-Path $outputPath 'capture-002.json') -Raw | ConvertFrom-Json
        if (-not $first.titleBefore -or -not $last.titleAfter -or $first.titleBefore -ceq $last.titleAfter -or
            -not $last.finalFrame -or $last.titleBefore -notlike '*100%*' -or $first.PSObject.Properties['finalFrame']) {
            throw 'Missing observed, advancing window titles.'
        }
        $batch = Get-Content -LiteralPath (Join-Path $importPath 'index.json') -Raw | ConvertFrom-Json
        $audit = Invoke-EvidenceCli $cliPath @('surface-verify','--capture',$outputPath,'--receipt-sha256',$actual.import.receiptSHA256,$importPath)
        if ($actual.count -ne 2 -or $actual.logCoverage -cne 'reported-end' -or
            $batch.items.Count -ne 3 -or -not $audit.captureVerified -or $audit.captureLogSHA256 -cne $batch.items[0].sha256 -or
            $batch.items[0].sha256 -ine (Get-FileHash -LiteralPath $logPath).Hash -or
            $batch.items[1].screenshot.relatedRecord -ne 1 -or $batch.items[2].screenshot.relatedRecord -ne 1) {
            throw 'Missing real window frames, delayed log or verified associations.'
        }
        foreach ($i in 1..2) {
            $path = Join-Path $outputPath ('capture-{0:D3}.png' -f $i)
            $image = [Drawing.Bitmap]::new($path)
            try {
                $blue = 0
                $gold = 0
                for ($x = 60; $x -lt $image.Width - 60; $x += 23) {
                    for ($y = 90; $y -lt $image.Height - 45; $y += 19) {
                        $p = $image.GetPixel($x,$y)
                        if ($p.B -gt 190 -and $p.R -lt 100) { $blue++ }
                        if ($p.R -gt 210 -and $p.G -gt 160 -and $p.B -lt 80) { $gold++ }
                    }
                }
                if ($blue -lt 10 -or $gold -lt 10) { throw 'Window image lacks the fixture colors.' }
            } finally { $image.Dispose() }
        }
        if ($RequirePDF) { Assert-PrintedEvidence $actual $outputPath $importPath 2 }
        Write-Output 'PASS owned WinForms window, CLI identity rejection, changing titles, PrintWindow colors, delayed log and verified associations'
    } finally {
        # The process object refers exclusively to the child created above.
        if (-not $process.HasExited) { $process.Kill(); $null = $process.WaitForExit(5000) }
        $process.Dispose()
    }
}

$dir = Join-Path ([IO.Path]::GetTempPath()) ('capture-check-' + [guid]::NewGuid().ToString('N'))
$null = [IO.Directory]::CreateDirectory($dir)
$cliStream = $null
$logStream = $null
try {
    $Count = 1
    $IntervalSeconds = 30
    $Tool = 'HDTune'
    $Log = $null
    $ImportCLI = $null
    $ExpectedCliSHA256 = $null
    $ImportOutput = $null
    $cliPath = $null
    $logPath = $null
    $logHash = $null
    $target = [ordered]@{ tool = $Tool; fixture = $true }
    $script:lostTarget = $false
    $observation = Get-TitleObservation 'Synthetic fixture'
    $progressPlan = [ordered]@{ tool = 'Victoria'; title = 'Victoria D: SN: MOCK-123 [1.5%]' }
    $progressKey = Get-CaptureApproval 'capture' $progressPlan
    $live = Get-TitleObservation $progressPlan.title
    if ($live.serial -cne 'MOCK-123' -or $live.progress -ne 1.5) { throw 'Missing labelled identity or progress.' }
    foreach ($next in @('9,6','10','99.9','100')) {
        $progressPlan.title = "Victoria D: SN: MOCK-123 [$next%]"
        Assert-SameTitle $live $progressPlan.title
        if ((Get-CaptureApproval 'capture' $progressPlan) -cne $progressKey) { throw 'A percent-only advance invalidated approval.' }
    }
    Assert-Rejected { Assert-SameTitle $live 'Victoria D: SN: MOCK-123 [0%]' } 'decreased'
    foreach ($next in @(
        'Victoria E: SN: MOCK-123 [100%]', 'Victoria D: SN: MOCK-888 [100%]',
        'Victoria D: SN: MOCK-123 [101%]', 'Victoria D: SN: MOCK-123 [100%] 20%',
        'Victoria D: SN: MOCK-123 [100%] disconnected', 'Victoria D: SN: mock-123 [100%]',
        'Victoria D: SN: MOCK-123 [0%] (test 2)'
    )) {
        $progressPlan.title = $next
        Assert-Rejected { Assert-SameTitle $live $next } 'title changed'
        if ((Get-CaptureApproval 'capture' $progressPlan) -ceq $progressKey) { throw 'Approval ignored a changed identity.' }
    }
    foreach ($fixed in @('Victoria SN: 9%','Victoria S/N=9%','Victoria Health 9%','Victoria ABC9%', 'Victoria 9% damaged', 'HD Tune 9% 25%')) {
        $locked = Get-TitleObservation $fixed
        Assert-Rejected { Assert-SameTitle $locked $fixed.Replace('9%','8%') } 'title changed'
    }
    Assert-Rejected { Get-TitleObservation 'Victoria SN: ABC SN: XYZ' } 'more than one'
    Assert-Rejected { Get-TitleObservation ("Victoria " + [char]0x200b + 'SN: TEST') } 'unsafe'
    $script:waits = 0
    $script:lostTarget = $true
    Assert-Rejected { Wait-CaptureGap 30 } 'disconnected'
    $script:lostTarget = $false
    $script:frames = 0
    $script:waits = 0
    $script:failAt = -1
    $PDF = $false
    Assert-CaptureOptions
    $Json = $true
    Assert-Rejected { $FinalFrame = $true; Assert-CaptureOptions } 'FinalFrame requires'
    Assert-Rejected { $OwnedExport = $true; Assert-CaptureOptions } 'OwnedExport requires'
    Assert-Rejected { $ExpectedSerial = 'SYN-001'; Assert-CaptureOptions } 'ExpectedSerial requires'
    & {
        $FinalFrame = $true
        $WaitLogSeconds = 20
        $OwnedExport = $true
        $ExpectedSerial = 'SYN-001'
        $ExpectedExeSHA256 = 'a' * 64
        $ExpectedCliSHA256 = 'b' * 64
        $ImportCLI = 'synthetic.exe'
        $ImportOutput = Join-Path $dir 'report'
        $Log = Join-Path $dir 'error-scan.txt'
        $capture = Join-Path $dir 'captures'
        Assert-CaptureOptions
        Assert-OwnedExportPaths $Log $capture $ImportOutput
        Assert-ExpectedSerial 'SYN-001'
        Assert-Rejected { Assert-ExpectedSerial 'SYN-002' } 'approved device'
        Assert-Rejected { $ExpectedExeSHA256 = $null; Assert-CaptureOptions } 'OwnedExport requires'
        Assert-Rejected { $Tool = 'Victoria'; Assert-CaptureOptions } 'OwnedExport requires'
        Assert-Rejected { Assert-OwnedExportPaths (Join-Path $dir 'other.log') $capture $ImportOutput } 'sibling paths'
        Assert-Rejected { Assert-OwnedExportPaths $Log $capture (Join-Path $capture 'report') } 'sibling paths'
    }
    $approval = Get-CaptureApproval 'capture' $target
    $Approve = $approval
    Confirm-CapturePlan $approval $target 'DEMO'
    Assert-Rejected { Confirm-CapturePlan (Get-CaptureApproval 'launch' $target) $target 'DEMO' } 'differs'
    $changed = [ordered]@{ tool = $Tool; fixture = $true; count = 4 }
    Assert-Rejected { Confirm-CapturePlan (Get-CaptureApproval 'capture' $changed) $changed 'DEMO' } 'differs'
    $originalOut = [Console]::Out
    $lines = [IO.StringWriter]::new()
    try {
        [Console]::SetOut($lines)
        Write-CaptureResponse 'preview' 'capture' $approval $target $null
    } finally { [Console]::SetOut($originalOut) }
    $preview = $lines.ToString() | ConvertFrom-Json
    if ($preview.approval -cne $approval -or $preview.action -cne 'capture' -or $preview.status -cne 'preview' -or
        $preview.schema -cne 'data-recovery.capture-operation/v1' -or $preview.PSObject.Properties['result']) {
        throw 'Malformed JSON preview response.'
    }
    $lines.Dispose()
    Assert-TargetIdentity 'Victoria_x64.exe' 'Victoria - SSD' 'Victoria' '' $false 'Victoria'
    Assert-Rejected { Assert-TargetIdentity 'Victoria_x64.exe' 'HD Tune Pro' 'Victoria' '' $false 'Victoria' } 'does not match'
    Assert-TargetIdentity 'HDTunePro.exe' 'HD Tune Pro - Example' 'HD Tune Pro' ''
    Assert-TargetIdentity 'HDTunePro.exe' '[23%] HD Tune Pro - Example' 'HD Tune Pro' ''
    Assert-Rejected { Assert-TargetIdentity 'HDTunePro.exe' '[22%] Other' 'HD Tune Pro' '' } 'does not match'
    Assert-SameTitle (Get-TitleObservation 'Victoria D: Progress:20.5%') 'Victoria D: Progress:26%'
    Assert-SameTitle (Get-TitleObservation 'Victoria 进度=95%') 'Victoria 进度=100%'
    & {
        # Exercise the production process/handle checks without inspecting
        # any actual process. The fixture owns every simulated observation.
        . ([scriptblock]::Create($functions['Assert-CurrentTarget']))
        $started = [DateTime]::UtcNow
        $observation = Get-TitleObservation 'Victoria D: [1%]'
        $hwnd = [IntPtr]::new(42)
        $exe = 'synthetic-only'
        $process = [pscustomobject]@{
            StartTime = $started; HasExited = $false; MainWindowHandle = $hwnd
            MainWindowTitle = 'Victoria D: [2%]'; MainModule = [pscustomobject]@{ FileName = $exe }
        }
        $process | Add-Member ScriptMethod Refresh {}
        if ((Assert-CurrentTarget -ReadTitle) -cne $process.MainWindowTitle) { throw 'Missing raw title.' }
        $process.MainWindowTitle = 'Victoria E: [3%]'
        Assert-Rejected { Assert-CurrentTarget } 'title changed'
        $process.MainWindowTitle = 'Victoria D: [3%]'
        $process.MainWindowHandle = [IntPtr]::new(43)
        Assert-Rejected { Assert-CurrentTarget } 'changed or closed'
        $process.MainWindowHandle = $hwnd
        $process.HasExited = $true
        Assert-Rejected { Assert-CurrentTarget } 'changed or closed'
    }
    Assert-Rejected { Assert-TargetIdentity 'other.exe' 'HD Tune Pro' '' '' } 'does not match'
    Assert-Rejected { Assert-CaptureBudget 4096 4096 7 } 'exceed'
    Assert-Rejected { $Count = 64; $IntervalSeconds = 3600; Assert-CaptureOptions } 'one day'
    Assert-Rejected { $PDF = $true; Assert-CaptureOptions } 'require'
    Assert-Rejected { $ImportCLI = 'x.exe'; Assert-CaptureOptions } 'trusted SHA-256'
    $outputPath = Join-Path $dir 'single'
    $single = Invoke-CaptureSequence
    if ($single.file -cne 'capture.png' -or $script:frames -ne 1 -or $script:waits -ne 0 -or
        (Get-ChildItem -LiteralPath $outputPath).Count -ne 2) { throw 'Single capture regression.' }
    Assert-Rejected { Invoke-CaptureSequence } 'path state'
    $script:frames = 0
    $script:failAt = 2
    $Count = 3
    $outputPath = Join-Path $dir 'interrupted'
    Assert-Rejected { Invoke-CaptureSequence } 'Simulated'
    if (-not (Test-Path -LiteralPath (Join-Path $outputPath 'capture-001.json')) -or
        (Test-Path -LiteralPath (Join-Path $outputPath 'capture-index.json'))) {
        throw 'Interrupted sequence was marked complete or lost evidence.'
    }
    $partial = Get-Content -LiteralPath (Join-Path $outputPath 'capture-interrupted.json') -Raw | ConvertFrom-Json
    if ($partial.stage -cne 'capturing' -or $partial.saved -ne 1 -or $partial.requested -ne 3) {
        throw 'Missing interrupted capture inventory.'
    }

    $cliPath = (Resolve-Path -LiteralPath $Cli).ProviderPath
    $cliStream = [IO.File]::OpenRead($cliPath)
    $ExpectedCliSHA256 = Get-EvidenceStreamDigest $cliStream
    $logPath = Join-Path $dir 'example & raw log.json'
    [IO.File]::WriteAllText($logPath,'{"model":"SYNTHETIC PIPELINE TEST - NO DEVICE","progress":0}')
    $PDF = [bool]$RequirePDF
    $logStream = [IO.File]::OpenRead($logPath)
    $logHash = Get-EvidenceStreamDigest $logStream
    $outputPath = Join-Path $dir 'series & photos'
    $importPath = Join-Path $dir 'review & report'
    $script:frames = 0
    $script:waits = 0
    $script:failAt = -1
    $summary = Invoke-CaptureSequence
    if ($summary.count -ne 3 -or $script:waits -ne 60 -or $script:frames -ne 3) { throw 'Unexpected series length.' }
    $captureIndex = Join-Path $outputPath 'capture-index.json'
    $receipt = Join-Path $outputPath 'capture-import.json'
    if ((Get-FileHash -LiteralPath $receipt).Hash -ine $summary.import.receiptSHA256 -or
        (Get-FileHash -LiteralPath $captureIndex).Hash -ine $summary.captureIndexSHA256 -or
        (Get-FileHash -LiteralPath (Join-Path $importPath 'index.json')).Hash -ine $summary.import.indexSHA256) {
        throw 'Index or receipt hash mismatch.'
    }
    $batch = Get-Content -LiteralPath (Join-Path $importPath 'index.json') -Raw | ConvertFrom-Json
    if ($batch.items.Count -ne 4 -or $batch.items[0].sha256 -cne $logHash) { throw 'Original log missing.' }
    $index = Get-Content -LiteralPath $captureIndex -Raw | ConvertFrom-Json
    if ($index.logCoverage -cne 'incomplete' -or $summary.logCoverage -cne 'incomplete') {
        throw 'An explicitly selected partial log was mistaken for full coverage.'
    }
    foreach ($i in 1..3) {
        $frame = Get-Content -LiteralPath (Join-Path $outputPath $index.entries[$i-1].sidecar) -Raw | ConvertFrom-Json
        if ($frame.titleBefore -cne "Synthetic fixture [$i%]" -or $frame.titleAfter -cne "Synthetic fixture [$($i + 1)%]") {
            throw 'Original per-frame titles missing.'
        }
        if ($batch.items[$i].screenshot.relatedRecord -ne 1 -or
            $batch.items[$i].sha256 -cne $index.entries[$i-1].sha256) { throw 'Incorrect association.' }
    }
    $fullArgs = @('surface-verify','--sha256',$summary.import.indexSHA256,'--capture',$outputPath,'--receipt-sha256',$summary.import.receiptSHA256,$importPath)
    $audit = Invoke-EvidenceCli $cliPath $fullArgs
    if (-not $audit.captureVerified -or $audit.captureLogSHA256 -cne $logHash -or $audit.captureIndexSHA256 -cne $summary.captureIndexSHA256 -or $audit.checkedFiles -ne ($summary.import.checkedFiles + 8)) {
        throw 'Receipt, capture sidecars and archived originals did not verify.'
    }
    $sidecarPath = Join-Path $outputPath 'capture-002.json'
    $originalSidecar = [IO.File]::ReadAllBytes($sidecarPath)
    [IO.File]::AppendAllText($sidecarPath,'SYNTHETIC CHANGE')
    Assert-Rejected { Invoke-EvidenceCli $cliPath $fullArgs } 'Local CLI failed'
    [IO.File]::WriteAllBytes($sidecarPath,$originalSidecar)
    if ($RequirePDF) {
        Assert-PrintedEvidence $summary $outputPath $importPath 3
        # Proof that an independent verifier catches altered PDF bytes.
        [IO.File]::AppendAllText((Join-Path $importPath 'summary.pdf'),'SYNTHETIC TAMPER')
        Assert-Rejected {
            Invoke-EvidenceCli $cliPath @('surface-verify','--sha256',$summary.import.indexSHA256,$importPath)
        } 'Local CLI failed'
    }
    $PDF = $false
    $importPath = Join-Path $dir 'retry'
    Assert-Rejected {
        $ExpectedCliSHA256 = '0' * 64
        Invoke-CaptureImport $index.entries $summary.captureIndexSHA256
    } 'CLI digest'
    [IO.File]::AppendAllText((Join-Path $outputPath 'capture-003.json'),'tampered')
    Assert-Rejected { Invoke-CaptureImport $index.entries $summary.captureIndexSHA256 } 'sidecar changed'
    if (Test-Path -LiteralPath $importPath) { throw 'Unexpected retry output.' }

    $Count = 1
    $outputPath = Join-Path $dir 'waiting'
    $importPath = Join-Path $dir 'waiting report'
    $PDF = [bool]$RequirePDF
    $target.waitLogSeconds = 8
    $target.finalFrame = $false
    $originalOrder = Get-CaptureApproval 'capture' $target
    $FinalFrame = $true
    $target.finalFrame = $true
    if ((Get-CaptureApproval 'capture' $target) -ceq $originalOrder) { throw 'Approval did not bind final frame timing.' }
    $future = Join-Path $dir 'future.log'
    $logContent = [IO.File]::ReadAllBytes($logPath)
    $finalContent = [Text.Encoding]::UTF8.GetBytes('{"model":"SYNTHETIC PIPELINE TEST - NO DEVICE","progress":100,"serial":"SYN-001"}')
    $logPath = $future
    $logHash = $null
    $late = [PowerShell]::Create()
    try {
        # An interim log remains unchanged for longer than the old one-second
        # heuristic. It must not acquire a successful attachment or report.
        $writer = {
            param($path,$data,$final)
            [Threading.Thread]::Sleep(150)
            [IO.File]::WriteAllBytes($path,$data)
            [Threading.Thread]::Sleep(2200)
            for ($try = 0; $try -lt 15; $try++) {
                try { [IO.File]::WriteAllBytes($path,$final); return }
                catch [IO.IOException] { [Threading.Thread]::Sleep(50) }
            }
            throw 'Could not finish test export.'
        }
        $null = $late.AddScript($writer.ToString()).AddArgument($future).AddArgument($logContent).AddArgument($finalContent)
        $task = $late.BeginInvoke()
        $delayed = Invoke-CaptureSequence
        $null = $late.EndInvoke($task)
        $audit = Invoke-EvidenceCli $cliPath @('surface-verify','--capture',$outputPath,'--receipt-sha256',$delayed.import.receiptSHA256,$importPath)
        $done = Get-Content -LiteralPath (Join-Path $outputPath 'capture-index.json') -Raw | ConvertFrom-Json
        $last = Get-Content -LiteralPath (Join-Path $outputPath 'capture.json') -Raw | ConvertFrom-Json
        if (-not $last.finalFrame -or $last.logSHA256 -cne $done.logSHA256 -or
            $last.logReadyUTC -ne $done.logReadyUTC -or [DateTime]$last.capturedUTC -lt [DateTime]$last.logReadyUTC) {
            throw 'The final screenshot preceded the reviewed export.'
        }
        if (-not $audit.captureVerified -or $audit.captureLogSHA256 -cne $done.logSHA256 -or $done.logSHA256 -cne (Get-EvidenceDigest $finalContent) -or
            $done.logCoverage -cne 'reported-end' -or $done.observedStableMS -lt 1000) {
            throw 'Delayed receipt refers to the wrong export.'
        }
        if ($RequirePDF) { Assert-PrintedEvidence $delayed $outputPath $importPath 1 }
    } finally { $late.Dispose() }
    $PDF = $false
    Assert-Rejected {
        $observation = Get-TitleObservation 'Synthetic SN: OTHER'
        Get-LogCoverage $logPath (Get-EvidenceDigest $finalContent)
    } 'serial numbers disagree'
    Assert-Rejected {
        Get-LogCoverage $logPath (Get-EvidenceDigest $finalContent) -Pending -Prior @{ serial = 'CHANGED' }
    } 'device or requested range changed'
    Assert-Rejected {
        $ExpectedSerial = 'SYN-999'
        Get-LogCoverage $logPath (Get-EvidenceDigest $finalContent)
    } 'approved device'
    & {
        # An owned job may finish its export before capture starts. Exercise
        # the regular parser, held digest and final-frame verifier on it.
        $owned = Join-Path $dir 'owned export'
        $null = [IO.Directory]::CreateDirectory($owned)
        $outputPath = Join-Path $owned 'captures'
        $importPath = Join-Path $owned 'report'
        $logPath = Join-Path $owned 'error-scan.txt'
        $Count = 2
        $ExpectedSerial = 'SYN-001'
        $observation = Get-TitleObservation "Synthetic SN: $ExpectedSerial"
        $target = [ordered]@{
            fixture = $true; title = "Synthetic SN: $ExpectedSerial"; expectedSerial = $ExpectedSerial
            log = $logPath; finalFrame = $true; ownedExport = $true; waitLogSeconds = 8
        }
        [IO.File]::WriteAllBytes($logPath,$finalContent)
        Assert-OwnedExportPaths $logPath $outputPath $importPath
        $summary = Invoke-CaptureSequence
        $audit = Invoke-EvidenceCli $cliPath @('surface-verify','--capture',$outputPath,'--receipt-sha256',$summary.import.receiptSHA256,$importPath)
        if (-not $audit.captureVerified -or $audit.captureLogSHA256 -cne (Get-EvidenceDigest $finalContent)) {
            throw 'Owned job digest changed.'
        }
    }
    $logPath = Join-Path $dir 'unfinished.log'
    $outputPath = Join-Path $dir 'stalled'
    $importPath = Join-Path $dir 'stalled report'
    [IO.File]::WriteAllBytes($logPath,$logContent)
    Assert-Rejected {
        Get-LogCoverage $logPath (Get-EvidenceDigest $logContent) -Pending -Prior @{ progressPercent = 10 }
    } 'Log progress decreased'
    $target.waitLogSeconds = 2
    $priorFrames = $script:frames
    Assert-Rejected { Invoke-CaptureSequence } 'incomplete'
    if ($script:frames -ne $priorFrames -or (Test-Path -LiteralPath $outputPath)) {
        throw 'FinalFrame emitted a frame before any export was ready.'
    }
    $FinalFrame = $false
    $target.finalFrame = $false
    Assert-Rejected { Invoke-CaptureSequence } 'incomplete'
    if ((Test-Path -LiteralPath $importPath) -or (Test-Path -LiteralPath (Join-Path $outputPath 'capture-index.json')) -or
        -not (Test-Path -LiteralPath (Join-Path $outputPath 'capture-interrupted.json'))) {
        throw 'A stalled log was treated as a successful capture.'
    }
    $script:lostTarget = $true
    Assert-Rejected { Wait-ApprovedLog $logPath 5 } 'disconnected'
    $script:lostTarget = $false
    $unknown = Join-Path $dir 'unknown.txt'
    [IO.File]::WriteAllLines($unknown,@('HD Tune','Damaged Blocks : 0.0 %'))
    $u = Wait-ApprovedLog $unknown 8
    try {
        if ($u.coverage -cne 'unknown' -or $u.quietMS -lt 5000) { throw 'Unreported coverage was promoted to completed.' }
    } finally { $u.stream.Dispose() }
    $target.Remove('waitLogSeconds')
    $logPath = $null
    $logHash = $null
    $Count = 1
    $outputPath = Join-Path $dir 'no log'
    $importPath = Join-Path $dir 'no log report'
    $null = Invoke-CaptureSequence
    $batch = Get-Content -LiteralPath (Join-Path $importPath 'index.json') -Raw | ConvertFrom-Json
    if ($batch.items.Count -ne 1 -or $batch.items[0].screenshot.PSObject.Properties['relatedRecord']) {
        throw 'Unrequested association.'
    }
    # Verify PDF flag construction without invoking a browser or PDF renderer.
    $PDF = $true
    $outputPath = Join-Path $dir 'pdf mock'
    $importPath = Join-Path $dir 'pdf report'
    Assert-Rejected {
        function Invoke-EvidenceCli([string]$Executable, [string[]]$Arguments) {
            if ($Arguments -contains '--pdf' -and $Arguments[0] -eq 'surface-import') { throw 'Expected PDF request.' }
            throw 'Missing PDF argument.'
        }
        Invoke-CaptureSequence
    } 'Expected PDF request'
    if (Test-Path -LiteralPath (Join-Path $outputPath 'capture-import.json')) { throw 'False success receipt.' }
    Write-Output 'PASS capture syntax, progress-only approval, title/serial mismatch rejection, interruptions, delayed and incomplete logs, CLI import/readback and associations'
    if ($RequirePDF) { Write-Output 'PASS real PDF renderer, image objects, PDF digest, independent readback and tamper rejection' }
    if ($Window) { Invoke-NeutralWindowTest }
} finally {
    if ($null -ne $logStream) { $logStream.Dispose() }
    if ($null -ne $cliStream) { $cliStream.Dispose() }
    [IO.Directory]::Delete($dir,$true)
}
