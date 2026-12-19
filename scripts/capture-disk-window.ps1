#requires -Version 7.2
# Bounded capture of one operator-selected HD Tune / Victoria window. No display,
# foreground-window, clipboard or desktop-capture fallback.
[CmdletBinding(DefaultParameterSetName='Capture')]
param(
    [Parameter(Mandatory,ParameterSetName='List')][switch]$ListWindows,
    [Parameter(Mandatory,ParameterSetName='Capture')][Parameter(Mandatory,ParameterSetName='Launch')]
    [ValidateSet('HDTune', 'Victoria')][string]$Tool,
    [Parameter(Mandatory,ParameterSetName='Capture')][ValidateRange(1, 2147483647)][int]$ProcessId,
    [Parameter(Mandatory,ParameterSetName='Capture')][ValidateNotNullOrEmpty()][string]$Output,
    [Parameter(Mandatory,ParameterSetName='Launch')][switch]$LaunchOnly,
    [Parameter(Mandatory,ParameterSetName='Launch')][ValidateNotNullOrEmpty()][string]$Executable,
    [Parameter(Mandatory,ParameterSetName='Launch')][Parameter(ParameterSetName='Capture')]
    [ValidatePattern('^[A-Fa-f0-9]{64}$')][string]$ExpectedExeSHA256,
    [Parameter(ParameterSetName='Capture')][ValidateRange(1, 64)][int]$Count = 1,
    [Parameter(ParameterSetName='Capture')][ValidateRange(1, 3600)][int]$IntervalSeconds = 30,
    [Parameter(ParameterSetName='Capture')][ValidateNotNullOrEmpty()][string]$ImportCLI,
    [Parameter(ParameterSetName='Capture')][ValidatePattern('^[A-Fa-f0-9]{64}$')][string]$ExpectedCliSHA256,
    [Parameter(ParameterSetName='Capture')][ValidateNotNullOrEmpty()][string]$ImportOutput,
    [Parameter(ParameterSetName='Capture')][ValidateNotNullOrEmpty()][string]$Log,
    [Parameter(ParameterSetName='Capture')][ValidateRange(2,86400)][int]$WaitLogSeconds,
    [Parameter(ParameterSetName='Capture')][switch]$FinalFrame,
    # Internal only. The caller owns the disposable export directory and
    # started the approved HD Tune process before invoking the capture helper.
    [Parameter(ParameterSetName='Capture')][switch]$OwnedExport,
    [Parameter(ParameterSetName='Capture')][ValidateNotNullOrEmpty()][string]$ExpectedSerial,
    [Parameter(ParameterSetName='Capture')][switch]$PDF,
    [switch]$PreviewOnly,
    [ValidatePattern('^[A-Fa-f0-9]{64}$')][string]$Approve,
    [switch]$Json
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
trap {
    if ($Json) {
        [Console]::Error.WriteLine($_.Exception.Message)
        exit 1
    }
    break
}
if ($PreviewOnly -and $Approve -or $Json -and -not ($PreviewOnly -or $Approve) -or $Approve -and -not $Json) {
    throw 'Use -Json with either -PreviewOnly or -Approve DIGEST.'
}
if ($PSCmdlet.ParameterSetName -eq 'Launch' -and -not $LaunchOnly) { throw 'Missing launch selection.' }
if ($Json) { [Console]::OutputEncoding = [Text.UTF8Encoding]::new($false) }
if (-not $IsWindows) { throw 'Window capture requires a Windows desktop and PowerShell 7.2+.' }
if (-not [Environment]::UserInteractive) { throw 'Use an interactive desktop session.' }
if (-not $ListWindows) {
    if ($Tool -eq 'HDTune') { $Tool = 'HDTune' } else { $Tool = 'Victoria' }
}

# Only the exact target HWND is ever passed to PrintWindow. WinVerifyTrust is
# restricted to the local cache. Do not replace it with an online revocation check.
$nativeCode = @'
using System;
using System.Runtime.InteropServices;

namespace DiskReport {
    public static class WindowEvidence {
        [StructLayout(LayoutKind.Sequential)]
        private struct Rect { public int Left, Top, Right, Bottom; }

        [DllImport("user32.dll")] private static extern bool IsWindowVisible(IntPtr w);
        [DllImport("user32.dll")] private static extern bool IsWindowEnabled(IntPtr w);
        [DllImport("user32.dll")] private static extern bool IsIconic(IntPtr w);
        [DllImport("user32.dll")] private static extern bool IsHungAppWindow(IntPtr w);
        [DllImport("user32.dll")] private static extern IntPtr GetAncestor(IntPtr w, uint flags);
        [DllImport("user32.dll")] private static extern IntPtr GetWindow(IntPtr w, uint cmd);
        [DllImport("user32.dll")] private static extern uint GetWindowThreadProcessId(IntPtr w, out uint pid);
        [DllImport("user32.dll")] private static extern bool GetWindowRect(IntPtr w, out Rect rect);
        [DllImport("user32.dll")] private static extern bool PrintWindow(IntPtr w, IntPtr dc, uint flags);
        [DllImport("user32.dll")] public static extern IntPtr SetThreadDpiAwarenessContext(IntPtr mode);
        [DllImport("dwmapi.dll")] private static extern int DwmGetWindowAttribute(IntPtr w, uint attr, out int value, uint size);
        [DllImport("kernel32.dll", CharSet=CharSet.Unicode, ExactSpelling=true, SetLastError=true)]
        private static extern bool CreateDirectoryW(string path, IntPtr unused);

        public static void NewDirectory(string path) {
            if (!CreateDirectoryW(path, IntPtr.Zero))
                throw new InvalidOperationException("Cannot exclusively create output directory. Win32 " + Marshal.GetLastWin32Error());
        }

        public static int[] Size(IntPtr w, uint pid) {
            uint owner;
            int cloaked;
            Rect bounds;
            // GA_ROOT, GW_OWNER, DWMWA_CLOAKED.
            if (w==IntPtr.Zero || GetWindowThreadProcessId(w,out owner)==0 || owner!=pid ||
                GetAncestor(w,2)!=w || GetWindow(w,4)!=IntPtr.Zero || !IsWindowVisible(w) ||
                !IsWindowEnabled(w) || IsIconic(w) || IsHungAppWindow(w) ||
                DwmGetWindowAttribute(w,14,out cloaked,4)!=0 || cloaked!=0 ||
                !GetWindowRect(w,out bounds))
                throw new InvalidOperationException("Target window missing, hidden, minimized, blocked or unresponsive.");
            int width=checked(bounds.Right-bounds.Left), height=checked(bounds.Bottom-bounds.Top);
            if(width<160 || height<120 || width>8192 || height>8192 || (long)width*height>16777216)
                throw new InvalidOperationException("Unsupported target window size.");
            return new int[]{width,height};
        }

        public static void Render(IntPtr w, uint pid, IntPtr dc, int width, int height) {
            int[] before=Size(w,pid);
            if(before[0]!=width || before[1]!=height || !PrintWindow(w,dc,0))
                throw new InvalidOperationException("PrintWindow failed or the target was resized.");
            int[] after=Size(w,pid);
            if(after[0]!=width || after[1]!=height)
                throw new InvalidOperationException("Target resized during capture.");
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct FileInfo {
            public uint Size;
            public IntPtr Path, Handle, KnownSubject;
        }
        [StructLayout(LayoutKind.Sequential)]
        private struct TrustData {
            public uint Size;
            public IntPtr Callback, Client;
            public uint UI, Revocation, Choice;
            public IntPtr File;
            public uint StateAction;
            public IntPtr State, Url;
            public uint Flags, Context;
            public IntPtr Settings;
        }
        [DllImport("wintrust.dll", ExactSpelling=true)]
        private static extern int WinVerifyTrust(IntPtr parent, ref Guid policy, ref TrustData data);

        public static string CachedTrust(string path) {
            var policy=new Guid("00AAC56B-CD44-11d0-8CC2-00C04FC295EE");
            var file=new FileInfo {Size=(uint)Marshal.SizeOf<FileInfo>()};
            var data=new TrustData {
                Size=(uint)Marshal.SizeOf<TrustData>(), UI=2, Choice=1,
                Flags=0x00001000 // WTD_CACHE_ONLY_URL_RETRIEVAL
            };
            try {
                file.Path=Marshal.StringToHGlobalUni(path);
                data.File=Marshal.AllocHGlobal((int)file.Size);
                Marshal.StructureToPtr(file,data.File,false);
                return WinVerifyTrust(new IntPtr(-1),ref policy,ref data).ToString("X8");
            } finally {
                Marshal.FreeHGlobal(data.File);
                Marshal.FreeHGlobal(file.Path);
            }
        }
    }
}
'@
Add-Type -TypeDefinition $nativeCode
Add-Type -AssemblyName System.Drawing.Common

function Resolve-LocalEvidencePath([string]$Path, [bool]$New, [switch]$PermitOwnedLeaf) {
    if ($Path -notmatch '^[A-Za-z]:\\' -or $Path.Substring(2).Contains(':') -or
        $Path.Contains('/') -or $Path -match '(^|\\)\.{1,2}(\\|$)' -or $Path -match '[ .](\\|$)') {
        throw 'Use an absolute local drive path without aliases, parent traversal or streams.'
    }
    if ($Path.Substring(2) -match '[<>|?*"\x00-\x1f]' -or
        $Path -match '\\(?:CON|PRN|AUX|NUL|CONIN\$|CONOUT\$|COM[1-9]|LPT[1-9])(?:\.|\\|$)') {
        throw 'Device aliases and invalid local names are not allowed.'
    }
    $full = [IO.Path]::GetFullPath($Path)
    $drive = [IO.DriveInfo]::new([IO.Path]::GetPathRoot($full))
    if ($drive.DriveType -notin @([IO.DriveType]::Fixed, [IO.DriveType]::Removable)) {
        throw 'Network, remote and unsupported drives are not allowed.'
    }
    $check = $full
    if ($New) {
        if ([string]::IsNullOrEmpty([IO.Path]::GetFileName($full))) {
            throw 'Specify a new output directory with an existing parent.'
        }
        $check = [IO.Path]::GetDirectoryName($full)
    }
    $current = [IO.Path]::GetPathRoot($check)
    foreach ($item in $check.Substring($current.Length).Split('\', [StringSplitOptions]::RemoveEmptyEntries)) {
        $current = [IO.Path]::Combine($current,$item)
        # Reparse points, offline files, recall-on-open and recall-on-access.
        if (([int][IO.File]::GetAttributes($current) -band 0x00441400) -ne 0) {
            throw 'Linked paths and cloud placeholders cannot be used.'
        }
    }
    if ($New -and -not $PermitOwnedLeaf -and ([IO.File]::Exists($full) -or [IO.Directory]::Exists($full))) {
        throw 'Specify a new output with an existing parent.'
    }
    return $full
}

function Assert-TargetIdentity([string]$Name, [string]$Title, [string]$Product, [string]$Description, [bool]$Launching = $false, [string]$CandidateTool = $Tool) {
    if ($CandidateTool -eq 'HDTune') {
        $filePattern = '^HDTune(?:Pro)?\.exe$'
        $label = '^HD\s*Tune(?:\s*Pro)?(?:\b|$)'
    } else {
        $filePattern = '^Victoria(?:[_-]?(?:x?64|x?86|32))?\.exe$'
        $label = '^Victoria(?:\b|$)'
    }
    # Some windows prefix the product name with a bracketed percentage.
    # Only remove that exact prefix for name matching, never for identity.
    $productTitle = $Title
    if (-not $Launching -and $Title -match '^([[(])' -and $null -ne (Get-TitleObservation $Title).progress) {
        $productTitle = $Title -replace '^(?:\[[0-9.,]+ ?%\]|\([0-9.,]+ ?%\)) +',''
    }
    if ($Name -notmatch $filePattern -or (-not $Launching -and $productTitle -notmatch $label) -or
        ($Title -match '[\p{Cc}\p{Cf}]') -or
        (($Product -or $Description) -and $Product -notmatch $label -and $Description -notmatch $label)) {
        throw 'Executable name, window title or available product metadata does not match the selected tool.'
    }
}

# Only a single, standalone 0..100 percent field may vary. Keep its
# delimiters, whitespace and every other character byte-for-byte in the key.
# Multiple percentages and labels that can denote identity/health are fixed.
function Get-TitleObservation([string]$Caption) {
    if ([string]::IsNullOrWhiteSpace($Caption) -or $Caption.Length -gt 2048 -or $Caption -match '[\p{Cc}\p{Cf}]') {
        throw 'Missing, excessive or unsafe window title.'
    }
    $result = [ordered]@{ key = "fixed:$Caption"; progress = $null; serial = $null }
    $serials = [regex]::Matches($Caption,'(?i)(?:^|[\s(\[])(?:s/?n|serial(?: number)?|序列号)\s*[:=：]\s*([a-z0-9_.-]+)(?=$|[\s,;\])])')
    foreach ($marker in $serials) {
        $value = $marker.Groups[1].Value
        if ($result.serial -and -not [string]::Equals($result.serial,$value,[StringComparison]::Ordinal)) {
            throw 'Window title lists more than one device serial.'
        }
        $result.serial = $value
    }
    if ($Caption.IndexOf('%') -lt 0 -or $Caption.IndexOf('%') -ne $Caption.LastIndexOf('%')) { return $result }
    $token = [regex]::Match($Caption,'(?:(?<=[ (\[])|(?i:((?<=progress[:=])|(?<=进度[:：=]))))(?:100(?:[.,]0{1,3})?|[0-9]{1,2}(?:[.,][0-9]{1,3})?)(?= ?%(?:$|[ )\]]))')
    if (-not $token.Success) { return $result }
    $before = $Caption.Substring(0,$token.Index)
    $after = $Caption.Substring($token.Index + $token.Length)
    if ($before -match '(?i)(?:^|[^a-z0-9])(?:s/?n|serial(?: number)?|disk|drive|device|volume|port|model|id|health|damage(?:d)?(?: blocks?)?|bad(?: blocks?)?|errors?|smart|wear|life|序列号|设备|磁盘|硬盘|盘符|型号|健康|坏块|损坏)[ #:=：(\[.-]*$' -or
        $after -match '(?i)^ ?%[)\] ]*(?:health|damage|bad|errors?|wear|life|健康|坏块|损坏)') { return $result }
    $result.key = "percent:$before" + [char]31 + $after
    $result.progress = [decimal]::Parse($token.Value.Replace(',','.'),[Globalization.CultureInfo]::InvariantCulture)
    return $result
}

function Assert-SameTitle($Observation,[string]$Actual) {
    $current = Get-TitleObservation $Actual
    if (-not [string]::Equals($Observation.key,$current.key,[StringComparison]::Ordinal)) {
        throw 'Window identity or title changed. Check the device and retry.'
    }
    if ($null -ne $Observation.progress -and $current.progress -lt $Observation.progress) {
        throw 'Window progress decreased. The selected scan may have restarted.'
    }
    $Observation.progress = $current.progress
}

function Assert-CurrentTarget([switch]$ReadTitle) {
    $process.Refresh()
    if ($process.HasExited -or $process.StartTime.ToUniversalTime() -ne $started -or
        $process.MainWindowHandle -ne $hwnd -or
        -not [string]::Equals($process.MainModule.FileName,$exe,[StringComparison]::OrdinalIgnoreCase)) {
        throw 'Target process or main window changed or closed. Check the report and retry.'
    }
    $actual = $process.MainWindowTitle
    Assert-SameTitle $observation $actual
    if ($ReadTitle) { return $actual }
}

function Wait-CaptureGap([int]$Seconds) {
    for ($i = 0; $i -lt $Seconds; $i++) {
        Start-Sleep -Seconds 1
        Assert-CurrentTarget
    }
}

function Assert-ImageContent([System.Drawing.Bitmap]$Image) {
    # Sample the interior only. A visible title bar above a blank client
    # area must not make a failed render appear successful.
    $lo = 255
    $hi = 0
    $different = 0
    $first = -1
    foreach ($row in 0..95) {
        $y = [int](($row + 12) * $Image.Height / 120)
        foreach ($column in 0..127) {
            $x = [int](($column + 16) * $Image.Width / 160)
            $pixel = $Image.GetPixel($x,$y)
            $level = [int]((299 * $pixel.R + 587 * $pixel.G + 114 * $pixel.B) / 1000)
            if ($first -lt 0) { $first = $level }
            if ([Math]::Abs($level - $first) -gt 12) { $different++ }
            $lo = [Math]::Min($lo,$level)
            $hi = [Math]::Max($hi,$level)
        }
    }
    if ($hi - $lo -lt 24 -or $different -lt 16) { throw 'Blank or low-detail window image. No evidence saved.' }
}

function Save-EvidenceFile([string]$Name, [byte[]]$Bytes) {
    $stream = [IO.File]::Open($Name,[IO.FileMode]::CreateNew,[IO.FileAccess]::Write,[IO.FileShare]::None)
    try { $stream.Write($Bytes,0,$Bytes.Length); $stream.Flush($true) }
    finally { $stream.Dispose() }
}

function Read-WindowFrame {
    $beforeTitle = Assert-CurrentTarget -ReadTitle
    $bitmap = $null
    $buffer = $null
    try {
        $prior = [DiskReport.WindowEvidence]::SetThreadDpiAwarenessContext([IntPtr]::new(-4))
        if ($prior -eq [IntPtr]::Zero) { throw 'Cannot opt into per-monitor DPI awareness.' }
        try {
            $size = [DiskReport.WindowEvidence]::Size($hwnd,$ProcessId)
            $bitmap = [Drawing.Bitmap]::new($size[0],$size[1],[Drawing.Imaging.PixelFormat]::Format24bppRgb)
            $graphics = [Drawing.Graphics]::FromImage($bitmap)
            try {
                $graphics.Clear([Drawing.Color]::Black)
                $dc = $graphics.GetHdc()
                try {
                    $captured = [DateTime]::UtcNow
                    [DiskReport.WindowEvidence]::Render($hwnd,$ProcessId,$dc,$size[0],$size[1])
                } finally { $graphics.ReleaseHdc($dc) }
            } finally { $graphics.Dispose() }
        } finally { $null = [DiskReport.WindowEvidence]::SetThreadDpiAwarenessContext($prior) }
        $afterTitle = Assert-CurrentTarget -ReadTitle
        Assert-ImageContent $bitmap
        $buffer = [IO.MemoryStream]::new()
        $bitmap.Save($buffer,[Drawing.Imaging.ImageFormat]::Png)
        if ($buffer.Length -gt 16MB) { throw 'PNG exceeds the 16 MiB import limit.' }
        $png = $buffer.ToArray()
        return [pscustomobject]@{
            capturedUTC = $captured.ToString('O'); width = $bitmap.Width; height = $bitmap.Height; png = $png
            titleBefore = $beforeTitle; titleAfter = $afterTitle
        }
    } finally {
        if ($null -ne $buffer) { $buffer.Dispose() }
        if ($null -ne $bitmap) { $bitmap.Dispose() }
    }
}

function Assert-CaptureOptions {
    if ($WaitLogSeconds -and -not $Log) { throw 'Waiting requires one explicit new log path.' }
    if ($FinalFrame -and -not $WaitLogSeconds) { throw 'FinalFrame requires a reviewed path and log wait.' }
    if ($OwnedExport -and (-not $FinalFrame -or -not $Json -or $Tool -cne 'HDTune' -or -not $ImportCLI -or
        -not $ExpectedExeSHA256 -or -not $ExpectedSerial)) {
        throw 'OwnedExport requires controlled HD Tune export, reviewed serial, executable digest, JSON approval and FinalFrame.'
    }
    if ($ExpectedSerial -and (-not $OwnedExport -or $ExpectedSerial.Length -gt 256 -or
        $ExpectedSerial -match '[\p{Cc}\p{Cf}]' -or $ExpectedSerial.Trim().Length -ne $ExpectedSerial.Length)) {
        throw 'ExpectedSerial requires a valid serial from the controlled export.'
    }
    if (($Count - 1) * $IntervalSeconds -gt 86400) {
        throw 'Total scheduled wait cannot exceed one day.'
    }
    if ($ImportCLI) {
        if (-not $ExpectedCliSHA256 -or -not $ImportOutput -or [IO.Path]::GetExtension($ImportCLI) -ine '.exe') {
            throw 'Supply a local CLI executable, its trusted SHA-256 and a new import output directory.'
        }
    } elseif ($ExpectedCliSHA256 -or $ImportOutput -or $Log -or $PDF) {
        throw 'Log, PDF and import options require an explicitly selected CLI.'
    }
}

function Assert-OwnedExportPaths([string]$Export,[string]$Captures,[string]$Report) {
    $parent = [IO.Path]::GetDirectoryName($Export)
    foreach ($pair in @(
        @{ path = $Export; leaf = 'error-scan.txt' },
        @{ path = $Captures; leaf = 'captures' },
        @{ path = $Report; leaf = 'report' }
    )) {
        if (-not [string]::Equals([IO.Path]::Combine($parent,$pair.leaf),$pair.path,[StringComparison]::Ordinal)) {
            throw 'Controlled HD Tune export requires the approved sibling paths.'
        }
    }
}

function New-EvidenceDirectory([string]$Path) {
    $null = Resolve-LocalEvidencePath $Path $true
    [DiskReport.WindowEvidence]::NewDirectory($Path)
}

function Get-EvidenceDigest([byte[]]$Bytes) {
    return [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($Bytes)).ToLowerInvariant()
}

function Get-EvidenceStreamDigest([IO.Stream]$Stream) {
    $Stream.Position = 0
    return [Convert]::ToHexString([Security.Cryptography.SHA256]::HashData($Stream)).ToLowerInvariant()
}

function Save-EvidenceJson([string]$Path, $Record) {
    $data = [Text.Encoding]::UTF8.GetBytes(($Record | ConvertTo-Json -Depth 10))
    Save-EvidenceFile $Path $data
    return Get-EvidenceDigest $data
}

function Assert-CaptureBudget([int]$Width, [int]$Height, [int]$Frames) {
    if ([long]$Width * $Height * $Frames -gt 96MB) {
        throw 'Selected frames would exceed the import limit of 96 Mi pixels. Reduce Count.'
    }
}

function Invoke-EvidenceCli([string]$Executable, [string[]]$Arguments, [int]$TimeoutMS = 300000, [switch]$PendingLog) {
    # FileName and individual ArgumentList entries bypass the shell entirely.
    $start = [Diagnostics.ProcessStartInfo]::new()
    $start.CreateNoWindow = $true
    $start.FileName = $Executable
    $start.WorkingDirectory = [IO.Path]::GetDirectoryName($Executable)
    $start.UseShellExecute = $false
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $start.RedirectStandardError = $true
    $start.StandardOutputEncoding = [Text.UTF8Encoding]::new($false,$true)
    foreach ($arg in $Arguments) { $start.ArgumentList.Add($arg) }
    $launchPath = Resolve-LocalEvidencePath $Executable $false
    $launchStream = [IO.File]::OpenRead($launchPath)
    try {
        if ((Get-EvidenceStreamDigest $launchStream) -ine $ExpectedCliSHA256) { throw 'Trusted CLI digest changed.' }
        $child = [Diagnostics.Process]::Start($start)
    } finally { $launchStream.Dispose() }
    try {
        $child.StandardInput.Close()
        $stdout = $child.StandardOutput.ReadToEndAsync()
        $stderr = $child.StandardError.ReadToEndAsync()
        $elapsed = [Diagnostics.Stopwatch]::StartNew()
        while (-not $child.WaitForExit([Math]::Min(200,$TimeoutMS))) {
            if ($elapsed.ElapsedMilliseconds -ge $TimeoutMS) {
                throw 'Import or verification timed out. Keep the original captures and inspect the incomplete output.'
            }
        }
        $null = $stderr.GetAwaiter().GetResult()
        $result = $stdout.GetAwaiter().GetResult()
        if ($child.ExitCode -ne 0) {
            if ($PendingLog -and $Arguments[0] -ceq 'surface-log-check') { return $null }
            throw 'Local CLI failed. Keep the original captures and inspect the import output.'
        }
        return ($result | ConvertFrom-Json -Depth 32)
    } finally {
        # Only our import/check child and its renderer, never the operator's
        # disk utility. The native CLI also confines the script to a job.
        try {
            if (-not $child.HasExited) { $child.Kill($true); $null = $child.WaitForExit(2000) }
        } finally { $child.Dispose() }
    }
}

function Invoke-CaptureImport($Entries, [string]$IndexHash) {
    $held = [Collections.Generic.List[IO.Stream]]::new()
    try {
        $null = Resolve-LocalEvidencePath $outputPath $false
        $null = Resolve-LocalEvidencePath $importPath $true
        $null = Resolve-LocalEvidencePath $cliPath $false
        if ((Get-EvidenceStreamDigest $cliStream) -ine $ExpectedCliSHA256) {
            throw 'CLI digest changed since review.'
        }
        $indexFile = Resolve-LocalEvidencePath ([IO.Path]::Combine($outputPath,'capture-index.json')) $false
        $indexStream = [IO.File]::OpenRead($indexFile)
        $held.Add($indexStream)
        if ($indexStream.Length -gt 1MB -or (Get-EvidenceStreamDigest $indexStream) -cne $IndexHash) {
            throw 'Capture index changed before import.'
        }
        $command = @('surface-import','--output',$importPath,'--format',$Tool.ToLowerInvariant())
        if ($PDF) { $command += '--pdf' }
        $inputs = @()
        $digests = @()
        if ($logPath) {
            $null = Resolve-LocalEvidencePath $logPath $false
            if ((Get-EvidenceStreamDigest $logStream) -cne $logHash) { throw 'Original log changed.' }
            $inputs += $logPath
            $digests += $logHash
        }
        foreach ($entry in $Entries) {
            foreach ($pair in @(
                @{ name = $entry.file; hash = $entry.sha256 },
                @{ name = $entry.sidecar; hash = $entry.sidecarSHA256 }
            )) {
                $path = Resolve-LocalEvidencePath ([IO.Path]::Combine($outputPath,$pair.name)) $false
                $stream = [IO.File]::Open($path,[IO.FileMode]::Open,[IO.FileAccess]::Read,[IO.FileShare]::Read)
                $held.Add($stream)
                if ($stream.Length -gt 16MB -or (Get-EvidenceStreamDigest $stream) -cne $pair.hash) {
                    throw 'Capture or sidecar changed before import.'
                }
            }
            if ($logPath) { $command += @('--attach', ('{0}=1' -f ($inputs.Count + 1))) }
            $inputs += [IO.Path]::Combine($outputPath,$entry.file)
            $digests += $entry.sha256
        }
        Assert-CurrentTarget
        $batch = Invoke-EvidenceCli $cliPath ($command + $inputs)
        if ($batch.schema -cne 'data-recovery.external/v1' -or $batch.status -cne 'complete' -or
            $batch.items.Count -ne $inputs.Count -or $batch.indexSHA256 -cnotmatch '^[a-f0-9]{64}$' -or
            $batch.htmlSHA256 -cnotmatch '^[a-f0-9]{64}$' -or ($PDF -and $batch.pdfSHA256 -cnotmatch '^[a-f0-9]{64}$')) {
            throw 'CLI did not return a complete report.'
        }
        for ($i = 0; $i -lt $inputs.Count; $i++) {
            $item = $batch.items[$i]
            if ($item.sha256 -cne $digests[$i]) { throw 'Imported bytes differ from the reviewed input.' }
            if ($logPath -and $i -eq 0) { continue }
            if ($item.screenshot.provenance -cne 'user-supplied-unverified' -or
                ($logPath -and $item.screenshot.relatedRecord -ne 1)) {
                throw 'Unexpected provenance or missing operator association.'
            }
        }
        $check = Invoke-EvidenceCli $cliPath @('surface-verify','--sha256',$batch.indexSHA256,$importPath)
        if ($check.schema -cne 'data-recovery.external-verification/v1' -or $check.intact -ne $true -or
            $check.pinned -ne $true -or $check.importStatus -cne 'complete' -or $check.indexSHA256 -cne $batch.indexSHA256) {
            throw 'Report archive failed independent readback.'
        }
        $record = [ordered]@{
            schema = 'data-recovery.capture-import/v1'; captureIndexSHA256 = $IndexHash
            cliSHA256 = $ExpectedCliSHA256.ToLowerInvariant(); logSHA256 = $logHash
            operatorAssociated = [bool]$logPath; inputSHA256 = $digests
            indexSHA256 = $batch.indexSHA256; htmlSHA256 = $batch.htmlSHA256
            checkedFiles = $check.checkedFiles; verifiedUTC = [DateTime]::UtcNow.ToString('O')
        }
        if ($logPath) { $record.logCoverage = $logCoverage }
        if ($FinalFrame) { $record.finalFrame = $true; $record.logReadyUTC = $waited.readyUTC }
        if ($PDF) { $record.pdfSHA256 = $batch.pdfSHA256 }
        $null = Resolve-LocalEvidencePath $outputPath $false
        $hash = Save-EvidenceJson ([IO.Path]::Combine($outputPath,'capture-import.json')) $record
        return [pscustomobject]@{ receiptSHA256 = $hash; indexSHA256 = $batch.indexSHA256; checkedFiles = $check.checkedFiles }
    } finally {
        foreach ($stream in $held) { $stream.Dispose() }
    }
}

# Do not infer completion from a stable file, absence of errors or a filename.
# Match only an explicit, labelled serial. No OCR or hidden device access.
function Assert-ExpectedSerial([string]$Actual) {
    if ($ExpectedSerial -and $Actual -and -not [string]::Equals($ExpectedSerial,$Actual,[StringComparison]::Ordinal)) {
        throw 'Observed serial differs from the approved device. Refusing automatic association.'
    }
}

function Get-LogCoverage([string]$File, [string]$Digest, [int]$TimeoutMS = 30000, [switch]$Pending, [Collections.IDictionary]$Prior) {
    $check = Invoke-EvidenceCli $cliPath @('surface-log-check','--format',$Tool.ToLowerInvariant(),$File) $TimeoutMS -PendingLog:$Pending
    if ($Pending -and $null -eq $check) { return 'unparsed' }
    if ($check.schema -cne 'data-recovery.log-check/v1' -or $check.status -cne 'checked' -or
        $check.sha256 -cne $Digest -or $check.coverage -cnotin @('unknown','incomplete','reported-end','conflict')) {
        throw 'Log preflight was not bound to the locked export.'
    }
    if ($check.external.PSObject.Properties['serial']) { Assert-ExpectedSerial $check.external.serial }
    if ($observation.serial -and $check.external.PSObject.Properties['serial'] -and
        -not [string]::Equals($observation.serial,$check.external.serial,[StringComparison]::Ordinal)) {
        throw 'Window and log serial numbers disagree. Preserve the original captures without associating them.'
    }
    if ($Pending) {
        # Keep independent observations of each parseable version of this
        # path. A later export must not silently replace the reviewed run.
        foreach ($field in @('serial','startLBA','endLBA','progressPercent','lastLBA')) {
            if (-not $check.external.PSObject.Properties[$field]) {
                if ($Prior.Contains($field)) { throw 'An observed log field disappeared. Verify the selected run.' }
                continue
            }
            $value = $check.external.$field
            if ($Prior.Contains($field)) {
                if ($field -in @('progressPercent','lastLBA')) {
                    if ($value -lt $Prior[$field]) { throw 'Log progress decreased. Verify the selected run.' }
                } elseif (-not [string]::Equals([string]$value,[string]$Prior[$field],[StringComparison]::Ordinal)) {
                    throw 'Log device or requested range changed. Verify the selected run.'
                }
            }
            $Prior[$field] = $value
        }
    }
    return $check.coverage
}

# Only the exact new path in the approved plan can be consumed. Never
# enumerate a directory or guess which log belongs to the selected disk.
function Wait-ApprovedLog([string]$File,[int]$Seconds) {
    $timer = [Diagnostics.Stopwatch]::StartNew()
    $prior = $null
    $logObservations = [ordered]@{}
    $stableSince = 0
    $coverage = $null
    $reason = 'missing or still being written'
    $budget = $Seconds * 1000
    do {
        Assert-CurrentTarget
        $null = Resolve-LocalEvidencePath ([IO.Path]::GetDirectoryName($File)) $false
        $reader = $null
        if ([IO.Directory]::Exists($File)) { throw 'A directory appeared at the approved log path.' }
        if ([IO.File]::Exists($File)) {
            $null = Resolve-LocalEvidencePath $File $false
            try { $reader = [IO.File]::Open($File,[IO.FileMode]::Open,[IO.FileAccess]::Read,[IO.FileShare]::Read) }
            catch [IO.IOException] { $reader = $null }
        }
        try {
            if ($reader -and $reader.Length -gt 16MB) { throw 'Export exceeds 16 MiB.' }
            if (-not $reader -or $reader.Length -eq 0) {
                $prior = $null
                $reason = 'missing, empty or still being written'
            } else {
                $digest = Get-EvidenceStreamDigest $reader
                $modified = [IO.File]::GetLastWriteTimeUtc($File).Ticks
                $identity = "$digest/$modified"
                if ($identity -cne $prior) {
                    $stableSince = $timer.ElapsedMilliseconds
                    $prior = $identity
                    $coverage = $null
                    $reason = 'new or changing export'
                } elseif ($timer.ElapsedMilliseconds - $stableSince -ge 1000) {
                    # Do not repeatedly launch the checker for unchanged bytes.
                    $remaining = [int]($budget - $timer.ElapsedMilliseconds)
                    if ($remaining -le 0) { break }
                    if (-not $coverage) {
                        $coverage = Get-LogCoverage $File $digest ([Math]::Min(30000,$remaining)) -Pending -Prior $logObservations
                    }
                    $reason = $coverage
                    Assert-CurrentTarget
                    $quiet = $timer.ElapsedMilliseconds - $stableSince
                    $ready = $coverage -ceq 'reported-end' -or ($coverage -ceq 'unknown' -and $quiet -ge 5000)
                    if ($null -ne $observation.progress -and $observation.progress -lt 100) {
                        $ready = $false
                        $reason = 'window progress below 100 percent'
                    }
                    if ($ready -and $timer.ElapsedMilliseconds -le $budget) {
                        $held = [pscustomobject]@{
                            stream = $reader; hash = $digest; coverage = $coverage; quietMS = $quiet
                            readyUTC = [DateTime]::UtcNow.ToString('O')
                        }
                        $reader = $null
                        return $held
                    }
                }
            }
        } finally { if ($reader) { $reader.Dispose() } }
        $remaining = [int]($budget - $timer.ElapsedMilliseconds)
        if ($remaining -le 0) { break }
        $pause = if ($prior) { 500 } else { 100 }
        [Threading.Thread]::Sleep([Math]::Min($remaining,$pause))
    } while ($timer.ElapsedMilliseconds -lt $budget)
    throw "No eligible log before timeout ($reason). Keep the original captures and check the export."
}

function Invoke-CaptureSequence {
    $entries = @()
    $firstSize = $null
    $created = $false
    $stage = 'capturing'
    $waited = $null
    $logCoverage = $null
    try {
        for ($n = 1; $n -le $Count; $n++) {
            $afterLog = $FinalFrame -and $n -eq $Count
            if ($afterLog) {
                $stage = 'checking-log'
                $waited = Wait-ApprovedLog $logPath $target.waitLogSeconds
                $logStream = $waited.stream
                $logHash = $waited.hash
                $logCoverage = $waited.coverage
                $stage = 'capturing-final-frame'
            } elseif ($n -gt 1) { Wait-CaptureGap $IntervalSeconds }
            $frame = Read-WindowFrame
            if ($target.Contains('width') -and ($frame.width -ne $target.width -or $frame.height -ne $target.height)) {
                throw 'Window dimensions no longer match the reviewed plan.'
            }
            if ($null -eq $firstSize) {
                $firstSize = @($frame.width,$frame.height)
                if ($cliPath) { Assert-CaptureBudget $frame.width $frame.height $Count }
                New-EvidenceDirectory $outputPath
                $created = $true
            } elseif ($firstSize[0] -ne $frame.width -or $firstSize[1] -ne $frame.height) {
                throw 'Window size changed between captures. Preserve earlier files for review.'
            }
            $null = Resolve-LocalEvidencePath $outputPath $false
            $stem = if ($Count -eq 1) { 'capture' } else { 'capture-{0:D3}' -f $n }
            $receipt = [ordered]@{
                schema = 'data-recovery.capture/v1'; capturedUTC = $frame.capturedUTC
                method = 'PrintWindow'; target = $target; file = "$stem.png"
                titleBefore = $frame.titleBefore; titleAfter = $frame.titleAfter
                width = $frame.width; height = $frame.height; bytes = $frame.png.Length
                sha256 = Get-EvidenceDigest $frame.png
                scope = 'Operator-confirmed window capture. No certification of source or measurements.'
            }
            if ($afterLog) {
                $receipt.finalFrame = $true
                $receipt.logReadyUTC = $waited.readyUTC
                $receipt.logSHA256 = $logHash
                $receipt.logCoverage = $logCoverage
            }
            Save-EvidenceFile ([IO.Path]::Combine($outputPath,$receipt.file)) $frame.png
            $sidecarHash = Save-EvidenceJson ([IO.Path]::Combine($outputPath,"$stem.json")) $receipt
            $entries += [ordered]@{ file = $receipt.file; sha256 = $receipt.sha256; sidecar = "$stem.json"; sidecarSHA256 = $sidecarHash }
        }
        if ($Count -eq 1 -and -not $cliPath) { return [pscustomobject]$receipt }
        $stage = 'checking-log'
        if (-not $waited -and $target.Contains('waitLogSeconds')) {
            $waited = Wait-ApprovedLog $logPath $target.waitLogSeconds
            $logStream = $waited.stream
            $logHash = $waited.hash
            $logCoverage = $waited.coverage
        } elseif (-not $waited -and $logPath) {
            $logCoverage = Get-LogCoverage $logPath $logHash
        }
        Assert-CurrentTarget
        $stage = 'indexing'
        $index = [ordered]@{
            schema = 'data-recovery.capture-set/v1'; count = $Count; intervalSeconds = $IntervalSeconds; entries = $entries
            operatorAssociated = [bool]$logPath; logSHA256 = $logHash
        }
        if ($logPath) { $index.logCoverage = $logCoverage }
        if ($waited) { $index.observedStableMS = $waited.quietMS }
        if ($FinalFrame) { $index.finalFrame = $true; $index.logReadyUTC = $waited.readyUTC }
        $null = Resolve-LocalEvidencePath $outputPath $false
        $indexHash = Save-EvidenceJson ([IO.Path]::Combine($outputPath,'capture-index.json')) $index
        $summary = [ordered]@{ count = $Count; captureIndexSHA256 = $indexHash }
        if ($logPath) { $summary.logCoverage = $logCoverage }
        $stage = 'importing-or-verifying'
        if ($cliPath) { $summary.import = Invoke-CaptureImport $entries $indexHash }
        return [pscustomobject]$summary
    } catch {
        # Preserve the first error even if the volume disappeared. This is
        # only a best-effort partial inventory, never a success receipt.
        if ($created) {
            try {
                $null = Resolve-LocalEvidencePath $outputPath $false
                $partial = [ordered]@{
                    schema = 'data-recovery.capture-interrupted/v1'; status = 'interrupted'
                    stage = $stage; stoppedUTC = [DateTime]::UtcNow.ToString('O')
                    requested = $Count; saved = $entries.Count; entries = $entries
                }
                $null = Save-EvidenceJson ([IO.Path]::Combine($outputPath,'capture-interrupted.json')) $partial
            } catch {}
        }
        throw
    } finally { if ($waited) { $waited.stream.Dispose() } }
}

function Get-CaptureApproval([string]$Action, $Plan) {
    $pinned = $Plan
    if ($Action -ceq 'capture' -and $Plan.Contains('title')) {
        # Never mutate the visible plan or strip identity from the hash.
        $pinned = [ordered]@{}
        foreach ($key in $Plan.Keys) { $pinned[$key] = $Plan[$key] }
        $pinned.title = (Get-TitleObservation $Plan.title).key
    }
    $request = [ordered]@{ schema = 'data-recovery.capture-approval/v1'; action = $Action; plan = $pinned }
    return Get-EvidenceDigest ([Text.Encoding]::UTF8.GetBytes(($request | ConvertTo-Json -Depth 10 -Compress)))
}

function Write-CaptureResponse([string]$Status, [string]$Action, [string]$Approval, $Plan, $Result) {
    if ($Json) {
        $reply = [ordered]@{
            schema = 'data-recovery.capture-operation/v1'; status = $Status
            action = $Action; approval = $Approval; plan = $Plan
        }
        if ($null -ne $Result) { $reply.result = $Result }
        [Console]::Out.WriteLine(($reply | ConvertTo-Json -Depth 12 -Compress))
    } elseif ($Status -eq 'preview') {
        [pscustomobject]$Plan
    } else {
        $Result
    }
}

function Confirm-CapturePlan([string]$Approval, $Plan, [string]$Phrase) {
    if ($Json) {
        if ($Approval -ine $Approve) { throw 'Approval differs from the current plan. Preview again.' }
        return
    }
    if ([Console]::IsInputRedirected) { throw 'An operator must confirm in the interactive console.' }
    Write-Host ($Plan | ConvertTo-Json -Depth 10)
    if ((Read-Host "Check the action, executable and all details, then type $Phrase") -cne $Phrase) {
        throw 'Operation declined.'
    }
}

function Get-CaptureDimensions {
    $prior = [DiskReport.WindowEvidence]::SetThreadDpiAwarenessContext([IntPtr]::new(-4))
    if ($prior -eq [IntPtr]::Zero) { throw 'Cannot opt into per-monitor DPI awareness.' }
    try { [DiskReport.WindowEvidence]::Size($hwnd,$ProcessId) }
    finally { $null = [DiskReport.WindowEvidence]::SetThreadDpiAwarenessContext($prior) }
}

function Start-ReviewedUtility($Plan) {
    # No parameters, shell, automatic drive selection, UI input or elevation.
    $path = Resolve-LocalEvidencePath $Plan.executable $false
    $launch = [IO.File]::OpenRead($path)
    try {
        if ((Get-EvidenceStreamDigest $launch) -cne $Plan.executableSHA256) { throw 'Utility changed since preview.' }
        $start = [Diagnostics.ProcessStartInfo]::new()
        $start.FileName = $path
        $start.WorkingDirectory = [IO.Path]::GetDirectoryName($path)
        $start.UseShellExecute = $false
        $start.RedirectStandardInput = $true
        $start.RedirectStandardOutput = $true
        $start.RedirectStandardError = $true
        $child = [Diagnostics.Process]::Start($start)
        try {
            return [pscustomobject]@{ processId = $child.Id; executableSHA256 = $Plan.executableSHA256 }
        } finally { $child.Dispose() }
    } finally { $launch.Dispose() }
}

if ($ListWindows) {
    if (-not $PreviewOnly -or -not $Json) { throw 'Window discovery is preview-only.' }
    $session = [Diagnostics.Process]::GetCurrentProcess().SessionId
    $items = @(
        foreach ($candidate in (Get-Process -Name 'HDTune*','Victoria*' -ErrorAction SilentlyContinue)) {
            try {
                if ($candidate.SessionId -ne $session -or $candidate.MainWindowHandle -eq [IntPtr]::Zero) { continue }
                $kind = if ($candidate.ProcessName -like 'HDTune*') { 'HDTune' } else { 'Victoria' }
                $caption = $candidate.MainWindowTitle
                $file = Resolve-LocalEvidencePath $candidate.MainModule.FileName $false
                $meta = [Diagnostics.FileVersionInfo]::GetVersionInfo($file)
                Assert-TargetIdentity ([IO.Path]::GetFileName($file)) $caption $meta.ProductName $meta.FileDescription $false $kind
                $null = Get-TitleObservation $caption
                $null = [DiskReport.WindowEvidence]::Size($candidate.MainWindowHandle, $candidate.Id)
                [pscustomobject]@{tool=$kind; processId=$candidate.Id; title=$caption; startedUTC=$candidate.StartTime.ToUniversalTime().ToString('O')}
            } catch {
                # Inaccessible, minimized, closed or unverified windows cannot be selected.
                continue
            } finally { $candidate.Dispose() }
        }
    )
    [Console]::WriteLine((ConvertTo-Json -InputObject $items -Compress))
    return
}

Assert-CaptureOptions
$process = $null
$cliPath = $null
$importPath = $null
$logPath = $null
$logHash = $null
$exeStream = $null
$cliStream = $null
$logStream = $null
try {
    if ($LaunchOnly) {
        $action = 'launch'
        $title = ''
        $exe = Resolve-LocalEvidencePath $Executable $false
    } else {
        $action = 'capture'
        $outputPath = Resolve-LocalEvidencePath $Output $true
        $process = [Diagnostics.Process]::GetProcessById($ProcessId)
        $started = $process.StartTime.ToUniversalTime()
        $hwnd = $process.MainWindowHandle
        $title = $process.MainWindowTitle
        $exe = Resolve-LocalEvidencePath $process.MainModule.FileName $false
    }
    $exeStream = [IO.File]::OpenRead($exe)
    $version = [Diagnostics.FileVersionInfo]::GetVersionInfo($exe)
    Assert-TargetIdentity ([IO.Path]::GetFileName($exe)) $title $version.ProductName $version.FileDescription ([bool]$LaunchOnly)
    $exeHash = Get-EvidenceStreamDigest $exeStream
    if ($ExpectedExeSHA256 -and $ExpectedExeSHA256 -ine $exeHash) { throw 'Executable SHA-256 mismatch.' }
    $trustCode = [DiskReport.WindowEvidence]::CachedTrust($exe)
    $trust = switch ($trustCode) {
        '00000000' { 'passedOfflinePolicy' }
        '800B0100' { 'signatureNotFound' }
        default { 'notVerified' }
    }
    $target = [ordered]@{
        tool = $Tool; executable = $exe; fileVersion = $version.FileVersion; productVersion = $version.ProductVersion
        executableSHA256 = $exeHash; hashPinned = [bool]$ExpectedExeSHA256
        signature = $trust; winVerifyTrust = "0x$trustCode"; cacheOnly = $true
    }
    if ($LaunchOnly) {
        $approval = Get-CaptureApproval $action $target
        if ($PreviewOnly) { Write-CaptureResponse 'preview' $action $approval $target $null; return }
        Confirm-CapturePlan $approval $target "LAUNCH $Tool"
        $result = Start-ReviewedUtility $target
        Write-CaptureResponse 'started' $action $approval $target $result
        return
    }
    $observation = Get-TitleObservation $title
    Assert-ExpectedSerial $observation.serial
    Assert-CurrentTarget
    $dimensions = Get-CaptureDimensions
    $target.processId = $ProcessId
    $target.startedUTC = $started.ToString('O')
    $target.windowHandle = ('0x{0:X}' -f $hwnd.ToInt64())
    $target.title = $title
    $target.titlePolicy = if ($null -eq $observation.progress) { 'exact' } else { 'single-percent-v1' }
    $target.width = $dimensions[0]
    $target.height = $dimensions[1]
    $target.output = $outputPath
    $target.captureCount = $Count
    $target.intervalSeconds = $IntervalSeconds
    if ($ImportCLI) {
        Assert-CaptureBudget $dimensions[0] $dimensions[1] $Count
        $cliPath = Resolve-LocalEvidencePath $ImportCLI $false
        $importPath = Resolve-LocalEvidencePath $ImportOutput $true
        if ($importPath -ieq $outputPath) { throw 'Choose separate new directories for capture and import.' }
        if ($cliPath -ieq $exe -or $ExpectedCliSHA256 -ieq $exeHash) { throw 'The selected utility cannot be used as the import CLI.' }
        $cliStream = [IO.File]::Open($cliPath,[IO.FileMode]::Open,[IO.FileAccess]::Read,[IO.FileShare]::Read)
        if ((Get-EvidenceStreamDigest $cliStream) -ine $ExpectedCliSHA256) { throw 'Trusted CLI SHA-256 mismatch.' }
        $target.importCLI = $cliPath
        $target.importCliSHA256 = $ExpectedCliSHA256.ToLowerInvariant()
        $target.importOutput = $importPath
        $target.pdf = [bool]$PDF
        if ($WaitLogSeconds) {
            $logPath = Resolve-LocalEvidencePath $Log $true -PermitOwnedLeaf:$OwnedExport
            if ($logPath -ieq $outputPath -or $logPath -ieq $importPath -or [IO.Path]::GetExtension($logPath) -notin @('.log','.txt','.csv','.json')) {
                throw 'Choose a separate, new local text log file.'
            }
            if ($OwnedExport) { Assert-OwnedExportPaths $logPath $outputPath $importPath }
            $target.log = $logPath
            $target.waitLogSeconds = $WaitLogSeconds
            $target.finalFrame = [bool]$FinalFrame
            $target.ownedExport = [bool]$OwnedExport
            if ($ExpectedSerial) { $target.expectedSerial = $ExpectedSerial }
            $target.association = 'Operator associates this window with one eligible export at this exact path. Contents and physical coverage are not verified.'
        } elseif ($Log) {
            $logPath = Resolve-LocalEvidencePath $Log $false
            $logStream = [IO.File]::Open($logPath,[IO.FileMode]::Open,[IO.FileAccess]::Read,[IO.FileShare]::Read)
            if ($logStream.Length -lt 1 -or $logStream.Length -gt 16MB) { throw 'Log must be a non-empty export up to 16 MiB.' }
            $logHash = Get-EvidenceStreamDigest $logStream
            $target.log = $logPath
            $target.logSHA256 = $logHash
            $target.association = 'Operator links every selected window image to this one exported log.'
        }
    }
    $approval = Get-CaptureApproval $action $target
    if ($PreviewOnly) { Write-CaptureResponse 'preview' $action $approval $target $null; return }
    $confirm = "CAPTURE $Tool $ProcessId"
    if ($Count -gt 1) { $confirm += " X$Count" }
    if ($cliPath) { $confirm += ' IMPORT' }
    if ($logPath) { $confirm += ' ATTACH' }
    if ($FinalFrame) { $confirm += ' FINAL' }
    Confirm-CapturePlan $approval $target $confirm
    if ($WaitLogSeconds -and -not $OwnedExport) { $null = Resolve-LocalEvidencePath $logPath $true }
    $result = Invoke-CaptureSequence
    Write-CaptureResponse 'captured' $action $approval $target $result
} finally {
    if ($null -ne $logStream) { $logStream.Dispose() }
    if ($null -ne $cliStream) { $cliStream.Dispose() }
    if ($null -ne $exeStream) { $exeStream.Dispose() }
    if ($null -ne $process) { $process.Dispose() }
}
