package retrieval

import (
	"strings"
	"testing"

	"github.com/chenpeng/knopilot/internal/model"
)

func TestContextRangeMergesRuneOverlap(t *testing.T) {
	var merged contextRange
	merged.add(parentMatch{chunk: model.DocumentChunk{
		ID: "left", Content: "检查光缆设备", StartOffset: 0, EndOffset: 6,
	}, rank: 1, score: 0.75})
	merged.add(parentMatch{chunk: model.DocumentChunk{
		ID: "right", Content: "设备切换完成", StartOffset: 4, EndOffset: 10,
	}, rank: 2, score: 0.60})
	merged.add(parentMatch{chunk: model.DocumentChunk{
		ID: "inside", Content: "切换", StartOffset: 6, EndOffset: 8,
	}, rank: 0, score: 0.90})
	if got := strings.Join(merged.parts, ""); got != "检查光缆设备切换完成" {
		t.Fatalf("重叠范围合并结果为 %q", got)
	}
	if merged.start != 0 || merged.end != 10 || merged.rank != 0 || merged.score != 0.90 {
		t.Fatalf("合并范围或排名错误 %+v", merged)
	}
}
