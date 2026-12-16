package validator

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"

	"data-recovery/internal/imagefile"
)

// ----------------------------------------------------------------------------
// ITU T.81 Annex K 标准 Huffman 表
// ----------------------------------------------------------------------------
//
// BITS 从码长 1 开始，共 16 项。不能写入用于下标对齐的前导占位字节。
//
// 数据来源：T.81 Annex K, K.3.3 / K.3.4
//
// 段格式（DHT segment）：
//   [16 字节 BITS 表]：每个 codeLen (1..16) 的 code 数量
//   [N 字节 HUFFVAL 表]：N = sum(BITS)，按编码顺序的 8-bit symbol 值

// dcLumaBits / dcLumaVals: DC luma table (Tc=0, Th=0)
var dcLumaBits = [16]byte{0, 1, 5, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0, 0, 0}
var dcLumaVals = []byte{
	0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
	0x08, 0x09, 0x0A, 0x0B,
}

// dcChromaBits / dcChromaVals: DC chroma table (Tc=0, Th=1)
var dcChromaBits = [16]byte{0, 3, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0, 0, 0, 0, 0}
var dcChromaVals = []byte{
	0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07,
	0x08, 0x09, 0x0A, 0x0B,
}

// acLumaBits / acLumaVals: AC luma table (Tc=1, Th=0)
var acLumaBits = [16]byte{0, 2, 1, 3, 3, 2, 4, 3, 5, 5, 4, 4, 0, 0, 1, 0x7d}
var acLumaVals = []byte{
	0x01, 0x02, 0x03, 0x00, 0x04, 0x11, 0x05, 0x12,
	0x21, 0x31, 0x41, 0x06, 0x13, 0x51, 0x61, 0x07,
	0x22, 0x71, 0x14, 0x32, 0x81, 0x91, 0xA1, 0x08,
	0x23, 0x42, 0xB1, 0xC1, 0x15, 0x52, 0xD1, 0xF0,
	0x24, 0x33, 0x62, 0x72, 0x82, 0x09, 0x0A, 0x16,
	0x17, 0x18, 0x19, 0x1A, 0x25, 0x26, 0x27, 0x28,
	0x29, 0x2A, 0x34, 0x35, 0x36, 0x37, 0x38, 0x39,
	0x3A, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48, 0x49,
	0x4A, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58, 0x59,
	0x5A, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68, 0x69,
	0x6A, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78, 0x79,
	0x7A, 0x83, 0x84, 0x85, 0x86, 0x87, 0x88, 0x89,
	0x8A, 0x92, 0x93, 0x94, 0x95, 0x96, 0x97, 0x98,
	0x99, 0x9A, 0xA2, 0xA3, 0xA4, 0xA5, 0xA6, 0xA7,
	0xA8, 0xA9, 0xAA, 0xB2, 0xB3, 0xB4, 0xB5, 0xB6,
	0xB7, 0xB8, 0xB9, 0xBA, 0xC2, 0xC3, 0xC4, 0xC5,
	0xC6, 0xC7, 0xC8, 0xC9, 0xCA, 0xD2, 0xD3, 0xD4,
	0xD5, 0xD6, 0xD7, 0xD8, 0xD9, 0xDA, 0xE1, 0xE2,
	0xE3, 0xE4, 0xE5, 0xE6, 0xE7, 0xE8, 0xE9, 0xEA,
	0xF1, 0xF2, 0xF3, 0xF4, 0xF5, 0xF6, 0xF7, 0xF8,
	0xF9, 0xFA,
}

// acChromaBits / acChromaVals: AC chroma table (Tc=1, Th=1)
var acChromaBits = [16]byte{0, 2, 1, 2, 4, 4, 3, 4, 7, 5, 4, 4, 0, 1, 2, 0x77}
var acChromaVals = []byte{
	0x00, 0x01, 0x02, 0x03, 0x11, 0x04, 0x05, 0x21,
	0x31, 0x06, 0x12, 0x41, 0x51, 0x07, 0x61, 0x71,
	0x13, 0x22, 0x32, 0x81, 0x08, 0x14, 0x42, 0x91,
	0xA1, 0xB1, 0xC1, 0x09, 0x23, 0x33, 0x52, 0xF0,
	0x15, 0x62, 0x72, 0xD1, 0x0A, 0x16, 0x24, 0x34,
	0xE1, 0x25, 0xF1, 0x17, 0x18, 0x19, 0x1A, 0x26,
	0x27, 0x28, 0x29, 0x2A, 0x35, 0x36, 0x37, 0x38,
	0x39, 0x3A, 0x43, 0x44, 0x45, 0x46, 0x47, 0x48,
	0x49, 0x4A, 0x53, 0x54, 0x55, 0x56, 0x57, 0x58,
	0x59, 0x5A, 0x63, 0x64, 0x65, 0x66, 0x67, 0x68,
	0x69, 0x6A, 0x73, 0x74, 0x75, 0x76, 0x77, 0x78,
	0x79, 0x7A, 0x82, 0x83, 0x84, 0x85, 0x86, 0x87,
	0x88, 0x89, 0x8A, 0x92, 0x93, 0x94, 0x95, 0x96,
	0x97, 0x98, 0x99, 0x9A, 0xA2, 0xA3, 0xA4, 0xA5,
	0xA6, 0xA7, 0xA8, 0xA9, 0xAA, 0xB2, 0xB3, 0xB4,
	0xB5, 0xB6, 0xB7, 0xB8, 0xB9, 0xBA, 0xC2, 0xC3,
	0xC4, 0xC5, 0xC6, 0xC7, 0xC8, 0xC9, 0xCA, 0xD2,
	0xD3, 0xD4, 0xD5, 0xD6, 0xD7, 0xD8, 0xD9, 0xDA,
	0xE2, 0xE3, 0xE4, 0xE5, 0xE6, 0xE7, 0xE8, 0xE9,
	0xEA, 0xF2, 0xF3, 0xF4, 0xF5, 0xF6, 0xF7, 0xF8,
	0xF9, 0xFA,
}

// BuildStandardDHT 拼一个完整的 DHT 段（含 4 张表），可直接插入 JPEG。
//
// DHT 段格式 (T.81 §B.2.4.2)：
//
//	FF C4
//	uint16 段长（含自身 2 字节）
//	for each table:
//	   1 byte (Tc<<4 | Th)          // Tc=0 DC / 1 AC; Th=table index 0..3
//	   16 bytes BITS
//	   N bytes HUFFVAL              // N = sum(BITS)
func BuildStandardDHT() []byte {
	// 4 张表的内容拼接
	tables := [][]byte{
		buildOneTable(0x00, dcLumaBits, dcLumaVals),
		buildOneTable(0x01, dcChromaBits, dcChromaVals),
		buildOneTable(0x10, acLumaBits, acLumaVals),
		buildOneTable(0x11, acChromaBits, acChromaVals),
	}
	totalLen := 2 // 段长字段本身 2 字节
	for _, t := range tables {
		totalLen += len(t)
	}
	out := make([]byte, 0, 2+totalLen)
	out = append(out, 0xFF, 0xC4)
	out = append(out, byte(totalLen>>8), byte(totalLen&0xFF))
	for _, t := range tables {
		out = append(out, t...)
	}
	return out
}

func buildOneTable(tcTh byte, bits [16]byte, vals []byte) []byte {
	out := make([]byte, 0, 1+16+len(vals))
	out = append(out, tcTh)
	out = append(out, bits[:]...)
	out = append(out, vals...)
	return out
}

// HasDHT 判断 JPEG 数据是否含 DHT 段（FF C4）。
// 只查 SOS 段之前的 header 区域；entropy 流里 FFC4 是数据。
func HasDHT(data []byte) bool {
	var d partialDecoder
	d.data = data
	return d.parseSegments() == nil && len(d.dht) > 0
}

// InjectStandardDHT 在 SOS 段之前插入标准 Annex K Huffman 表。
//
// 适用场景：JPEG 头部被损坏导致 DHT 段缺失（最常见的"jpeg.Decode: missing
// Huffman table" 错），但熵流完整。调用方仍需验证解码结果。
//
// 返回：
//   - patched: 注入后的字节；nil 表示没必要注入或失败
//   - info: 描述
func InjectStandardDHT(data []byte) (patched []byte, info string) {
	if len(data) < 100 {
		return nil, "数据过短"
	}
	if data[0] != 0xFF || data[1] != 0xD8 {
		return nil, "SOI 缺失"
	}
	d := partialDecoder{data: data}
	if err := d.parseSegments(); err != nil || d.sof == nil || d.sof.marker != 0xc0 || d.sos == nil || len(d.dht) != 0 {
		return nil, "仅修复缺 DHT 的基线 JPEG"
	}
	sosPos := d.entropyStart - len(d.sos.data) - 4
	dht := BuildStandardDHT()
	out := make([]byte, 0, len(data)+len(dht))
	out = append(out, data[:sosPos]...)
	out = append(out, dht...)
	out = append(out, data[sosPos:]...)
	return out, "已在 SOS 前注入 Annex K 标准 Huffman 表（4 张：DC/AC × luma/chroma）"
}

// DeepRepairJPEG is the byte-oriented wrapper for existing callers.
func DeepRepairJPEG(data []byte) ([]byte, bool) {
	r := SalvageJPEG(data)
	return r.RepairedBytes, r.Repaired
}

// SalvageJPEG records the actual successful operation. Never infer recovered
// image coverage from the compressed file size or insert arbitrary RST bytes.
func SalvageJPEG(data []byte) RepairOutcome {
	if len(data) > imagefile.MaxPhotoBytes {
		return RepairOutcome{}
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || !imagefile.ValidDimensions(cfg.Width, cfg.Height) {
		return RepairOutcome{}
	}
	verify := func(b []byte, strategy, msg string) RepairOutcome {
		if len(b) == 0 || len(b) > imagefile.MaxPhotoBytes {
			return RepairOutcome{}
		}
		img, err := jpeg.Decode(bytes.NewReader(b))
		if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
			return RepairOutcome{}
		}
		return RepairOutcome{Repaired: true, RepairedBytes: b, Strategy: strategy, HumanReadable: msg}
	}
	if r := verify(data, "original", "原图可解码"); r.Repaired {
		r.Coverage = 1
		return r
	}
	if patched, _ := InjectStandardDHT(data); patched != nil {
		if r := verify(patched, "dht-injection", "已补入标准哈夫曼表，需核对画面"); r.Repaired {
			return r
		}
		data = patched
	}
	if !bytes.HasSuffix(data, []byte{0xff, 0xd9}) {
		if r := verify(append(bytes.Clone(data), 0xff, 0xd9), "end-marker", "已补充 JPEG 结束标记"); r.Repaired {
			return r
		}
	}
	if b, _ := RepairJPEG(data); b != nil {
		if r := verify(b, "boundary-trim", "已保留可解码的 JPEG 数据段"); r.Repaired {
			return r
		}
	}
	if pi, err := PartialDecode(data); err == nil && pi.DecodedMCUs > 0 {
		if b, err := encodePartialAsJPEG(pi.Image); err == nil {
			r := verify(b, "partial-decode", fmt.Sprintf("解出 %d/%d 个图像单元，缺失区域以灰色显示", pi.DecodedMCUs, pi.TotalMCUs))
			r.Coverage = float64(pi.DecodedMCUs) / float64(pi.TotalMCUs)
			return r
		}
	}
	return RepairOutcome{}
}

// encodePartialAsJPEG 把 image.Image 重编码为 JPEG bytes（quality 90）
func encodePartialAsJPEG(src image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 90}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
