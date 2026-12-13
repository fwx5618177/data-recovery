ObjC.import('PDFKit')

function recognize(data) {
  ObjC.import('Vision')
  const request = $.VNRecognizeTextRequest.alloc.init
  request.recognitionLanguages = $(['zh-Hans', 'en-US'])
  request.usesLanguageCorrection = false
  request.usesCPUOnly = true
  const handler = $.VNImageRequestHandler.alloc.initWithDataOptions(data, $({}))
  if (!handler.performRequestsError($([request]), Ref())) throw Error('OCR unavailable')
  const rows = request.results
  if (rows.count > 4096) throw Error('Too many lines')
  const lines = []
  for (let i = 0; i < rows.count; i++) {
    const candidates = rows.objectAtIndex(i).topCandidates(1)
    if (candidates.count) lines.push(ObjC.unwrap(candidates.objectAtIndex(0).string))
  }
  return lines.join('\n')
}

function run(args) {
  const data = $.NSFileHandle.fileHandleWithStandardInput.readDataToEndOfFile
  if (args[0] === 'image') return JSON.stringify({ text: [recognize(data)], ocr: true })
  const doc = $.PDFDocument.alloc.initWithData(data)
  if (!doc || doc.isEncrypted || doc.isLocked || !doc.pageCount || doc.pageCount > 32)
    throw Error('Unsupported document')
  const text = []
  let count = 0
  let length = 0
  for (let i = 0; i < doc.pageCount; i++) {
    const page = doc.pageAtIndex(i)
    let value = ObjC.unwrap(page.string) || ''
    if (!value.trim() && args[0] === 'pdf-ocr') {
      if (++count > 8) throw Error('OCR page limit')
      const image = page.thumbnailOfSizeForBox($.NSMakeSize(1600, 1600), 0)
      value = recognize(image.TIFFRepresentation)
    }
    length += value.length
    if (length > 1048576) throw Error('Text limit')
    text.push(value)
  }
  return JSON.stringify({ text, ocr: count > 0 })
}
