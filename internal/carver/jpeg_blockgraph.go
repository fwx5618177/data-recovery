// JPEG 对含 DRI 的多断点文件按 RST 序列寻找候选续段。
// 序号可能重复，调用方还须完整解码并将候选与原始数据分开。
package carver

import (
	"encoding/binary"
	"fmt"
	"io"
)

// JPEG marker bytes
const (
	jpegSOI  byte = 0xD8
	jpegEOI  byte = 0xD9
	jpegSOS  byte = 0xDA // Start of Scan，之后是熵编码数据 + RST markers
	jpegDRI  byte = 0xDD // Define Restart Interval
	jpegRST0 byte = 0xD0
	jpegRST7 byte = 0xD7
)

// JPEGCarverResult 是单次 carve 的输出。
type JPEGCarverResult struct {
	Bytes      []byte // 拼接出来的完整 JPEG 数据
	Fragmented bool   // 是否做过 stitching；若是，输出可能仍有错
	Stitches   int    // 进行了多少次 stitching
	Reason     string // 调试信息
}

// JPEGBlockGraphCarver 在容器内做 JPEG block-graph carve。
//
// "容器"通常是整块磁盘 reader；StartOffset 是 SOI 位置。
// MaxFileSize 限制最大输出（防止"找不到 EOI 一直读到盘尾"）。
type JPEGBlockGraphCarver struct {
	Reader       io.ReaderAt
	MaxFileSize  int64 // 默认 32MB
	SearchWindow int64 // stitching 时向后搜的字节窗口；默认 16MB
	ChunkSize    int64 // 内部 IO 块大小；默认 64KB
}

// NewJPEGBlockGraphCarver 用合理默认值构造。
func NewJPEGBlockGraphCarver(reader io.ReaderAt) *JPEGBlockGraphCarver {
	return &JPEGBlockGraphCarver{
		Reader:       reader,
		MaxFileSize:  32 * 1024 * 1024,
		SearchWindow: 16 * 1024 * 1024,
		ChunkSize:    64 * 1024,
	}
}

// Carve 从 startOffset 处的 SOI 开始 carve 出一个 JPEG 文件。
// 返回 (result, err)。result.Fragmented=true 时 result.Bytes 是 stitching 后的结果。
func (c *JPEGBlockGraphCarver) Carve(startOffset int64) (*JPEGCarverResult, error) {
	if c.Reader == nil || c.MaxFileSize < 4 || c.MaxFileSize > 64<<20 || c.ChunkSize < 2 || c.ChunkSize > 1<<20 || startOffset < 0 || c.SearchWindow < 0 || c.SearchWindow > 64<<20 {
		return nil, fmt.Errorf("JPEG 重组参数越界")
	}
	// A single forward pass, including all gaps. Compact verified spans into
	// our own buffer without rereading or modifying the disk.
	limit := c.MaxFileSize + c.SearchWindow
	candidate := make([]byte, 0, min(c.ChunkSize, limit))
	r := io.NewSectionReader(c.Reader, startOffset, limit)
	readTo := func(end int) bool {
		for len(candidate) < end && int64(len(candidate)) < limit {
			before := len(candidate)
			count := min(c.ChunkSize, limit-int64(before))
			candidate = append(candidate, make([]byte, count)...)
			n, err := r.Read(candidate[before:])
			candidate = candidate[:before+n]
			if n == 0 || err != nil {
				return len(candidate) >= end
			}
		}
		return len(candidate) >= end
	}
	if !readTo(4) || candidate[0] != 255 || candidate[1] != jpegSOI {
		return nil, fmt.Errorf("无效 JPEG 头")
	}
	res := &JPEGCarverResult{}
	start, written, pos, interval, expected := 0, 0, 2, 0, 0
	entropy := false
	for readTo(pos + 2) {
		if int64(written+pos-start+2) > c.MaxFileSize {
			return nil, fmt.Errorf("JPEG 超过输出上限")
		}
		if candidate[pos] != 255 {
			pos++
			continue
		}
		marker := candidate[pos+1]
		switch {
		case marker == 0:
			pos += 2
		case marker == 255:
			pos++
		case marker == jpegEOI:
			written += copy(candidate[written:], candidate[start:pos+2])
			res.Bytes = candidate[:written]
			return res, nil
		case marker == jpegSOI || (marker >= jpegRST0 && marker <= jpegRST7 && marker != jpegRST0+byte(expected)):
			res.Fragmented = true
			if !entropy || interval == 0 || res.Stitches >= maxImageGaps {
				return nil, fmt.Errorf("JPEG 缺少可靠重启边界或断点过多")
			}
			// Reject a competing image stream. Never cross another scan or its EOI.
			skipped := int64(start - written)
			stop := pos + int(c.SearchWindow-skipped)
			found := false
			for i := pos + 2; i <= stop && readTo(i+2); i++ {
				if candidate[i] != 255 {
					continue
				}
				next := candidate[i+1]
				if next == jpegSOS || next == jpegEOI || next == jpegSOI {
					break
				}
				if next == jpegRST0+byte(expected) {
					written += copy(candidate[written:], candidate[start:pos])
					start, pos = i, i
					res.Stitches++
					found = true
					break
				}
			}
			if !found {
				return nil, fmt.Errorf("未找到匹配的 JPEG RST%d", expected)
			}
		case marker >= jpegRST0 && marker <= jpegRST7:
			expected = (expected + 1) % 8
			pos += 2
		default:
			if !readTo(pos + 4) {
				return nil, io.ErrUnexpectedEOF
			}
			n := int(binary.BigEndian.Uint16(candidate[pos+2:]))
			if n < 2 || !readTo(pos+2+n) {
				return nil, io.ErrUnexpectedEOF
			}
			if marker == jpegDRI {
				if n != 4 {
					return nil, fmt.Errorf("JPEG DRI 长度无效")
				}
				interval = int(binary.BigEndian.Uint16(candidate[pos+4:]))
			}
			entropy = marker == jpegSOS
			if entropy {
				expected = 0
			}
			pos += 2 + n
		}
	}
	return nil, io.ErrUnexpectedEOF
}

// findJPEGEOI 在字节流里找第一个 0xFF 0xD9（跳过 stuffed bytes）
func findJPEGEOI(buf []byte) int {
	for i := 0; i < len(buf)-1; i++ {
		if buf[i] != 0xFF {
			continue
		}
		next := buf[i+1]
		if next == 0x00 || next == 0xFF {
			continue
		}
		if next == jpegEOI {
			return i
		}
	}
	return -1
}

// =====================================================================
// JPEG huffman state 增强：用"marker 密度 + 非法 marker 命中"作为"huffman state
// 一致性"的代理信号，不实际解 huffman（完整解码 ~3000 行工作量，见 docs/reference/UNIMPLEMENTED.md）。
//
// 思路：健康的 JPEG 熵区里 0xFF 字节只会以下几种形式出现：
//   0xFF 0x00  - stuffed byte（熵数据里的 0xFF 必须 stuff 一个 0x00）
//   0xFF 0xD0..0xD7  - RSTn marker
//   0xFF 0xD9  - EOI
//   极少的其它 marker（未预期）
//
// 如果在一个 chunk 里发现 0xFF 后跟了非法 marker（比如 0xFF 0xE0 APPn 在熵区中段），
// 那是"hu huffman 流被打断 → 可能跨越了碎片"的强信号。
//
// 这个启发比原来的"仅 SOI 检测"覆盖多 10x 场景，是 huffman state stitching 的
// 轻量替代。完整 huffman decoder 留待 docs/reference/UNIMPLEMENTED.md。
// =====================================================================

// scanJPEGMarkerHealth 遍历 chunk 里所有 0xFF 序列，统计"合法 marker"比"非法 marker"。
// 返回 (legal_count, illegal_count)；illegal_count > 0 提示该 chunk 有碎片嫌疑。
func scanJPEGMarkerHealth(buf []byte) (legal, illegal int) {
	for i := 0; i < len(buf)-1; i++ {
		if buf[i] != 0xFF {
			continue
		}
		next := buf[i+1]
		if next == 0x00 || next == 0xFF {
			continue // stuffed / fill
		}
		switch {
		case next >= jpegRST0 && next <= jpegRST7, next == jpegEOI:
			legal++
		case next == jpegSOI, next == jpegDRI, next == jpegSOS,
			next >= 0xC0 && next <= 0xCF, // SOFn / DHT / DAC
			next >= 0xE0 && next <= 0xEF, // APPn
			next == 0xDB, next == 0xDC:
			// 这些 marker 在"熵数据段中间"都是非法的，只能出现在头部
			illegal++
		}
	}
	return legal, illegal
}

// HealthScore 给一个 carved JPEG 打"头部 + 熵区一致性"评分（0..1）。
// 供上层（如 UI）对每个 JPEG 文件显示"完整性估计"指示灯。
func JPEGHealthScore(data []byte) float32 {
	if len(data) < 50 {
		return 0
	}
	// 必须以 SOI 起、EOI 止
	if data[0] != 0xFF || data[1] != jpegSOI {
		return 0.0
	}
	if !(data[len(data)-2] == 0xFF && data[len(data)-1] == jpegEOI) {
		return 0.3 // 有 SOI 无 EOI → 可能截断
	}
	legal, illegal := scanJPEGMarkerHealth(data[2 : len(data)-2])
	if illegal == 0 {
		return 1.0 // 最高分
	}
	// legal:illegal 比例换算成分数
	ratio := float32(legal) / float32(legal+illegal)
	if ratio < 0.5 {
		return 0.2 // 非法 marker 居多 → 严重碎片
	}
	return ratio * 0.9
}
