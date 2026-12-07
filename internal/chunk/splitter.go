package chunk

import (
	"encoding/json"
	"fmt"
)

// SplitBytes 把不透明负载按每片至多 size 字节切成有序分片。
// 最后一片可以短于 size。size<=0 时用 DefaultWantBytes；
// 协议档的 MinChunkBytes/MaxChunkBytes 夹取在协商层 ClampChunk 完成。
func SplitBytes(payload []byte, size int) [][]byte {
	if size <= 0 {
		size = DefaultWantBytes
	}
	if len(payload) == 0 {
		return [][]byte{{}}
	}
	n := (len(payload) + size - 1) / size
	out := make([][]byte, 0, n)
	for start := 0; start < len(payload); start += size {
		end := start + size
		if end > len(payload) {
			end = len(payload)
		}
		chunk := make([]byte, end-start)
		copy(chunk, payload[start:end])
		out = append(out, chunk)
	}
	return out
}

// BatchEncode 把一个 JSON 数组的元素按“批 JSON 字节数 ≤ maxBytes”贪心打包，
// 每批独立 marshal 成一个合法 JSON 数组（即一个 data 分片的原始负载）。
//
// 与“先整包 marshal 再按字节切”不同：这里每个元素单独序列化后再组批，
// 因此主线程每次 JSON 编码只处理一小批元素，序列化阻塞被切片——这正是
// 两万条数组不卡 3s 的关键。maxBytes 是单片原始负载上限（Profile.ChunkBytes）。
func BatchEncode[T any](items []T, maxBytes int) ([][]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultWantBytes
	}
	if len(items) == 0 {
		b, err := json.Marshal([]T{})
		return [][]byte{b}, err
	}

	// 先逐个 marshal，得到每个元素的 JSON 文本与长度，避免反复试编码。
	elems := make([][]byte, len(items))
	elemLen := make([]int, len(items))
	for i, it := range items {
		b, err := json.Marshal(it)
		if err != nil {
			return nil, fmt.Errorf("chunk: 元素 %d 序列化失败: %w", i, err)
		}
		elems[i] = b
		elemLen[i] = len(b)
	}

	var batches [][]byte
	start := 0
	for start < len(items) {
		// 单元素就超过预算：独立成批（协议不拆元素；超大元素由协商上限兜底）。
		if elemLen[start]+2 > maxBytes {
			b, err := json.Marshal(items[start])
			if err != nil {
				return nil, err
			}
			// 注意：单片负载是“含该元素的数组”，这里仍包成 [elem]。
			batch := append([]byte{'['}, b...)
			batch = append(batch, ']')
			batches = append(batches, batch)
			start++
			continue
		}

		end := start
		// 批总长 = 2（首尾方括号）+ Σ元素长 + (k-1) 个逗号。
		bodyLen := 0
		for end < len(items) {
			add := elemLen[end]
			if end > start {
				add++ // 与前一个元素之间的逗号
			}
			if 2+bodyLen+add > maxBytes && end > start {
				break
			}
			bodyLen += add
			end++
		}

		var buf []byte
		buf = append(buf, '[')
		for i := start; i < end; i++ {
			if i > start {
				buf = append(buf, ',')
			}
			buf = append(buf, elems[i]...)
		}
		buf = append(buf, ']')
		batches = append(batches, buf)
		start = end
	}
	return batches, nil
}

// DecodeBatches 把 BatchEncode 产生的各批 JSON 数组依次解码并拼接。
func DecodeBatches[T any](batches [][]byte) ([]T, error) {
	var out []T
	for i, b := range batches {
		var part []T
		if err := json.Unmarshal(b, &part); err != nil {
			return nil, fmt.Errorf("chunk: 第 %d 批解码失败: %w", i, err)
		}
		out = append(out, part...)
	}
	return out, nil
}

// CountRecords 用轻量方式统计一批 JSON 数组里的元素个数（测试/报告用）。
// 这里直接解码到 []json.RawMessage，避免调用方指定类型。
func CountRecords(batch []byte) (int, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal(batch, &raw); err != nil {
		return 0, err
	}
	return len(raw), nil
}
