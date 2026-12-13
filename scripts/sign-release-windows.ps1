# Run in PowerShell 7 on a trusted Windows signing host before packaging.
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Desktop,
    [Parameter(Mandatory)][string]$Cli
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$required = $env:REQUIRE_PLATFORM_SIGNING
if ($required -and $required -notin @('true', 'false')) {
    throw 'REQUIRE_PLATFORM_SIGNING must be true or false'
}
if ([string]::IsNullOrWhiteSpace($env:WINDOWS_SIGN_THUMBPRINT)) {
    if ($required -eq 'true' -or $env:WINDOWS_SIGN_PFX_BASE64 -or $env:WINDOWS_SIGN_PFX_PASSWORD) {
        throw 'Set WINDOWS_SIGN_THUMBPRINT to the expected signer'
    }
    Write-Warning 'Windows Authenticode signing skipped (not configured)'
    exit 0
}

# /sha1 identifies the certificate. Both signature digests use SHA-256.
$thumbprint = ($env:WINDOWS_SIGN_THUMBPRINT -replace '\s', '').ToUpperInvariant()
if ($thumbprint -notmatch '^[0-9A-F]{40}$') { throw 'Invalid WINDOWS_SIGN_THUMBPRINT' }
$timestamp = $env:WINDOWS_TIMESTAMP_URL
if (-not $timestamp) { $timestamp = 'http://timestamp.digicert.com' }
$endpoint = [uri]$timestamp
if (-not $endpoint.IsAbsoluteUri -or $endpoint.UserInfo -or $endpoint.Query -or $endpoint.Fragment -or
    ($endpoint.Scheme -ne 'https' -and $timestamp -ne 'http://timestamp.digicert.com')) {
    throw 'Use the default RFC 3161 service or a trusted HTTPS timestamp URL without embedded credentials'
}
if ([bool]$env:WINDOWS_SIGN_PFX_BASE64 -ne [bool]$env:WINDOWS_SIGN_PFX_PASSWORD) {
    throw 'Provide both WINDOWS_SIGN_PFX_BASE64 and WINDOWS_SIGN_PFX_PASSWORD'
}
if (-not $IsWindows) { throw 'Windows signing requires a Windows host and Windows SDK' }

$targets = foreach ($file in @($Desktop, $Cli)) {
    $target = Get-Item -LiteralPath $file -Force
    if ($target -isnot [System.IO.FileInfo] -or $target.Extension -ne '.exe' -or
        ($target.Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        throw 'Signing requires two regular .exe files'
    }
    $target.FullName
}
if ($targets[0] -eq $targets[1]) { throw 'Desktop and CLI targets must be different files' }

$tool = $env:WINDOWS_SIGNTOOL
if (-not $tool) {
    $sdk = Join-Path ${env:ProgramFiles(x86)} 'Windows Kits\10\bin'
    $tool = Get-ChildItem -LiteralPath $sdk -Directory |
        Where-Object { $_.Name -match '^10\.0\.\d+\.\d+$' } |
        Sort-Object { [version]$_.Name } -Descending |
        ForEach-Object { Join-Path $_.FullName 'x64\signtool.exe' } |
        Where-Object { Test-Path -LiteralPath $_ -PathType Leaf } |
        Select-Object -First 1
}
if (-not $tool -or -not [IO.Path]::IsPathFullyQualified($tool) -or
    -not (Test-Path -LiteralPath $tool -PathType Leaf)) {
    throw 'Install the Windows SDK or set WINDOWS_SIGNTOOL to an absolute path'
}
$toolSignature = Get-AuthenticodeSignature -LiteralPath $tool
if ($toolSignature.Status -ne 'Valid' -or $toolSignature.SignerCertificate.Subject -notmatch '(^|,\s*)O=Microsoft Corporation(,|$)') {
    throw 'The selected SignTool is not signed by Microsoft'
}
$certPath = "Cert:\CurrentUser\My\$thumbprint"
$imported = $false
$temporary = $null
$password = $null
$bytes = $null
try {
    if ($env:WINDOWS_SIGN_PFX_BASE64) {
        if (Test-Path -LiteralPath $certPath) {
            throw 'Signing certificate already installed. Omit the PFX variables to use it without changing the store.'
        }
        # Only install the designated leaf, never roots from the supplied PFX.
        # UserKeySet without PersistKeySet keeps the temporary container tied to
        # this certificate object. Disposing it releases the key after SignTool.
        $bytes = [Convert]::FromBase64String($env:WINDOWS_SIGN_PFX_BASE64)
        $password = ConvertTo-SecureString $env:WINDOWS_SIGN_PFX_PASSWORD -AsPlainText -Force
        $env:WINDOWS_SIGN_PFX_BASE64 = $null
        $env:WINDOWS_SIGN_PFX_PASSWORD = $null
        $temporary = [System.Security.Cryptography.X509Certificates.X509Certificate2]::new(
            $bytes, $password, [System.Security.Cryptography.X509Certificates.X509KeyStorageFlags]::UserKeySet
        )
        if ($temporary.Thumbprint -ne $thumbprint -or -not $temporary.HasPrivateKey) {
            throw 'The supplied PFX does not contain the expected signing key'
        }
        $store = [System.Security.Cryptography.X509Certificates.X509Store]::new('My', 'CurrentUser')
        try {
            $store.Open([System.Security.Cryptography.X509Certificates.OpenFlags]::ReadWrite)
            $store.Add($temporary)
            $imported = $true
        } finally {
            $store.Dispose()
        }
    }
    $cert = Get-Item -LiteralPath $certPath
    $now = Get-Date
    if (-not $cert.HasPrivateKey -or $cert.NotBefore -gt $now -or $cert.NotAfter -le $now) {
        throw 'The selected code signing certificate has no private key or is outside its validity period'
    }

    foreach ($file in $targets) {
        & $tool sign /s My /sha1 $thumbprint /fd SHA256 /tr $timestamp /td SHA256 $file
        if ($LASTEXITCODE -ne 0) { throw "SignTool could not sign and timestamp $file" }
        & $tool verify /pa /all /tw /v $file
        if ($LASTEXITCODE -ne 0) { throw "SignTool signature verification failed for $file" }
        $signature = Get-AuthenticodeSignature -LiteralPath $file
        if ($signature.Status -ne 'Valid' -or $signature.SignerCertificate.Thumbprint -ne $thumbprint -or
            $null -eq $signature.TimeStamperCertificate) {
            throw "Invalid Authenticode certificate, signature or timestamp for $file"
        }
        Write-Output "Verified Authenticode signer and RFC 3161 timestamp for $file"
    }
} finally {
    if ($null -ne $bytes) { [Array]::Clear($bytes, 0, $bytes.Length) }
    if ($null -ne $password) { $password.Dispose() }
    try {
        if ($imported) {
            Remove-Item -Path $certPath -DeleteKey
        }
    } finally {
        if ($null -ne $temporary) { $temporary.Dispose() }
    }
}
