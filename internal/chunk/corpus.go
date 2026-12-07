package chunk

import (
	"encoding/json"
	"fmt"
	"math/rand"
)

// Record 是桥接参数数组里的一条代表性记录（定位/设备上报类），
// 字段宽度与真实桥接参数接近：20k 条序列化后约 3.6MB。
// 报告、测试与 cmd/chunkreport 共用同一份确定性语料，保证数字可复现。
type Record struct {
	ID   string         `json:"id"`
	Type string         `json:"type"`
	Name string         `json:"name"`
	Lat  float64        `json:"lat"`
	Lon  float64        `json:"lon"`
	Acc  float64        `json:"acc"`
	AtMS int64          `json:"at_ms"`
	Tags []string       `json:"tags"`
	Meta map[string]any `json:"meta"`
}

// CorpusSize 是题面的数组条数。
const CorpusSize = 20000

// Corpus 生成确定性的两万条记录（固定种子，不依赖随机源状态）。
func Corpus() []Record {
	rng := rand.New(rand.NewSource(20261208))
	tags := []string{"gps", "wifi", "cell", "ble"}
	recs := make([]Record, CorpusSize)
	for i := range recs {
		recs[i] = Record{
			ID:   fmt.Sprintf("dev-%08d", i),
			Type: "fix",
			Name: fmt.Sprintf("点位-%d", i),
			Lat:  31.0 + rng.Float64()*0.5,
			Lon:  121.0 + rng.Float64()*0.5,
			Acc:  8 + float64(i%40),
			AtMS: int64(1733000000000 + i*1000),
			Tags: []string{tags[i%4], tags[(i+1)%4]},
			Meta: map[string]any{
				"src": "bridge", "seq": i, "ok": i%7 != 0,
				"r": rng.Intn(1000),
			},
		}
	}
	return recs
}

// CorpusJSON 返回整包一次性序列化的语料字节（不分片基线）。
func CorpusJSON() ([]byte, error) { return json.Marshal(Corpus()) }

// AvgRecordBytes 返回每条记录的平均 JSON 字节数（用于片数↔条数换算）。
func AvgRecordBytes() float64 {
	b, err := CorpusJSON()
	if err != nil {
		return 0
	}
	return float64(len(b)) / CorpusSize
}
