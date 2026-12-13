# Windows PowerShell 5.1, using only local WinRT APIs and the process pipes.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'
Set-StrictMode -Version 2.0
[Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
# Avoid module discovery under the intentionally minimal child environment.
Import-Module ($PSHOME + '\Modules\Microsoft.PowerShell.Utility\Microsoft.PowerShell.Utility.psd1')
$null = [Reflection.Assembly]::Load('System.Runtime.WindowsRuntime, Version=4.0.0.0, Culture=neutral, PublicKeyToken=b77a5c561934e089')
$null = [Windows.Storage.Streams.InMemoryRandomAccessStream, Windows.Storage.Streams, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.SoftwareBitmap, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapTransform, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapPixelFormat, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapAlphaMode, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.ExifOrientationMode, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Graphics.Imaging.ColorManagementMode, Windows.Graphics.Imaging, ContentType=WindowsRuntime]
$null = [Windows.Media.Ocr.OcrEngine, Windows.Media.Ocr, ContentType=WindowsRuntime]
$null = [Windows.Media.Ocr.OcrResult, Windows.Media.Ocr, ContentType=WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Globalization, ContentType=WindowsRuntime]

$asTask = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
  $_.Name -eq 'AsTask' -and $_.IsGenericMethod -and $_.GetParameters().Count -eq 1 -and
    $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation`1'
} | Select-Object -First 1
if ($null -eq $asTask) { throw 'WinRT unavailable' }

function Get-WinRTResult($Operation, [type]$ResultType) {
  $task = $asTask.MakeGenericMethod([type[]]@($ResultType)).Invoke($null, [object[]]@($Operation))
  $value = $task.GetAwaiter().GetResult()
  if ($null -eq $value) { throw 'Missing WinRT result' }
  return ,$value
}

$engine = $null
foreach ($language in @('zh-Hans-CN', 'en-US')) {
  $lang = [Windows.Globalization.Language]::new($language)
  if ([Windows.Media.Ocr.OcrEngine]::IsLanguageSupported($lang)) {
    $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage($lang)
    if ($null -ne $engine) { break }
  }
}
if ($null -eq $engine) { throw 'Offline OCR unavailable' }
$maxSide = [Math]::Min(4096.0, [double][Windows.Media.Ocr.OcrEngine]::MaxImageDimension)
if ($maxSide -lt 1) { throw 'OCR dimensions' }

function Read-BitmapText($Stream) {
  if ($Stream.Size -eq 0 -or $Stream.Size -gt 16777216) { throw 'Empty or excessive image data' }
  $Stream.Seek(0)
  $decoder = Get-WinRTResult ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($Stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
  if ($decoder.FrameCount -ne 1 -or $decoder.PixelWidth -lt 1 -or $decoder.PixelHeight -lt 1 -or
      $decoder.PixelWidth -gt 8192 -or $decoder.PixelHeight -gt 8192 -or
      [long]$decoder.PixelWidth * $decoder.PixelHeight -gt 12000000) { throw 'Dimensions' }
  $transform = [Windows.Graphics.Imaging.BitmapTransform]::new()
  $side = [Math]::Max([double]$decoder.PixelWidth, [double]$decoder.PixelHeight)
  if ($side -gt $maxSide) {
    $transform.ScaledWidth = [uint32][Math]::Max(1.0, [Math]::Floor($decoder.PixelWidth * $maxSide / $side))
    $transform.ScaledHeight = [uint32][Math]::Max(1.0, [Math]::Floor($decoder.PixelHeight * $maxSide / $side))
  }
  $operation = $decoder.GetSoftwareBitmapAsync(
    [Windows.Graphics.Imaging.BitmapPixelFormat]::Bgra8,
    [Windows.Graphics.Imaging.BitmapAlphaMode]::Premultiplied,
    $transform, [Windows.Graphics.Imaging.ExifOrientationMode]::RespectExifOrientation,
    [Windows.Graphics.Imaging.ColorManagementMode]::DoNotColorManage)
  $bitmap = Get-WinRTResult $operation ([Windows.Graphics.Imaging.SoftwareBitmap])
  try {
    $result = Get-WinRTResult ($engine.RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])
    return [string]$result.Text
  } finally {
    $bitmap.Dispose()
  }
}

$inputPipe = [Console]::OpenStandardInput()
$source = [Windows.Storage.Streams.InMemoryRandomAccessStream]::new()
$writer = [System.IO.WindowsRuntimeStreamExtensions]::AsStreamForWrite($source)
# Read the signature directly from stdin. Do not mix a buffered read adapter
# with the write adapter over the same random-access stream.
$header = [byte[]]::new(5)
$offset = 0
while ($offset -lt 5) {
  $read = $inputPipe.Read($header, $offset, (5 - $offset))
  if ($read -le 0) { throw 'Incomplete header' }
  $offset += $read
}
$writer.Write($header, 0, 5)
$inputPipe.CopyTo($writer)
$writer.Flush()
$source.Seek(0)
if ($source.Size -lt 5 -or $source.Size -gt 8388608) { throw 'Size' }
$inputSize = [long]$source.Size
$kind = 'image'
$pageCount = 1
$pages = [System.Collections.Generic.List[string]]::new()
if ([Text.Encoding]::ASCII.GetString($header) -eq '%PDF-') {
  $kind = 'pdf'
  $null = [Windows.Data.Pdf.PdfDocument, Windows.Data.Pdf, ContentType=WindowsRuntime]
  $null = [Windows.Data.Pdf.PdfPageRenderOptions, Windows.Data.Pdf, ContentType=WindowsRuntime]
  # PowerShell 5.1 cannot resolve the non-generic overload from the COM
  # wrapper returned by RenderToStreamAsync. Select IAsyncAction explicitly.
  $asAction = [System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and -not $_.IsGenericMethod -and $_.GetParameters().Count -eq 1 -and
      $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncAction'
  } | Select-Object -First 1
  if ($null -eq $asAction) { throw 'WinRT rendering unavailable' }
  $doc = Get-WinRTResult ([Windows.Data.Pdf.PdfDocument]::LoadFromStreamAsync($source)) ([Windows.Data.Pdf.PdfDocument])
  $pageCount = [int]$doc.PageCount
  if ($doc.IsPasswordProtected -or $pageCount -lt 1 -or $pageCount -gt 8) { throw 'PDF limit' }
  for ($i = 0; $i -lt $pageCount; $i++) {
    $page = $doc.GetPage($i)
    $stream = [Windows.Storage.Streams.InMemoryRandomAccessStream]::new()
    try {
      $options = [Windows.Data.Pdf.PdfPageRenderOptions]::new()
      $width = [double]$page.Size.Width
      $height = [double]$page.Size.Height
      if ($page.Index -ne $i -or $width -le 0 -or $height -le 0) { throw 'Invalid page' }
      $scale = 1600 / [Math]::Max($width, $height)
      $options.DestinationWidth = [uint32][Math]::Max(1.0, [Math]::Round($width * $scale))
      $options.DestinationHeight = [uint32][Math]::Max(1.0, [Math]::Round($height * $scale))
      $action = $page.RenderToStreamAsync($stream, $options)
      $renderTask = $asAction.Invoke($null, [object[]]@($action))
      $null = $renderTask.GetAwaiter().GetResult()
      $pages.Add((Read-BitmapText $stream))
    } finally {
      $stream.Dispose()
      $page.Dispose()
    }
  }
} else {
  $pages.Add((Read-BitmapText $source))
}
if ($pages.Count -ne $pageCount) { throw 'Incomplete page count' }
$json = ConvertTo-Json -InputObject @{
  text = $pages.ToArray()
  ocr = $true
  kind = $kind
  pageCount = $pageCount
  inputBytes = $inputSize
} -Compress
[Console]::Write($json)
