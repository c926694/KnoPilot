package llm

import (
	"math"
	"slices"
	"testing"
)

func TestDeterministicProviders(t *testing.T) {
	query := "海底光缆 submarine cable"
	related := "海底光缆 submarine cable 例行维护"
	unrelated := "面粉葡萄 fermentation"
	embed := LocalHashEmbedder{}
	vectors, err := embed.Embed(t.Context(), []string{query, related, unrelated, query})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(vectors[0], vectors[3]) {
		t.Fatal("同一输入生成了不同向量")
	}
	dot := func(a, b []float32) float64 {
		var sum float64
		for i, v := range a {
			sum += float64(v) * float64(b[i])
		}
		return sum
	}
	for _, vector := range vectors {
		if len(vector) != StorageEmbeddingDim || math.Abs(dot(vector, vector)-1) > 1e-6 {
			t.Fatal("向量维度或归一化结果无效")
		}
	}
	if dot(vectors[0], vectors[1]) <= dot(vectors[0], vectors[2]) {
		t.Fatal("相关文本应具有更高的余弦相似度")
	}
	projected := AdaptEmbedding(vectors[0], 256)
	if len(projected) != 256 || math.Abs(dot(projected, projected)-1) > 1e-6 ||
		!slices.Equal(projected, AdaptEmbedding(vectors[0], 256)) {
		t.Fatal("随机投影结果不稳定或未归一化")
	}
	scores, err := (LocalFeatureReranker{}).Rerank(t.Context(), query, []string{related, unrelated})
	if err != nil {
		t.Fatal(err)
	}
	if scores[0].Score <= scores[1].Score || scores[0].Score > 1 || scores[1].Score < 0 {
		t.Fatalf("重排得分无效 %+v", scores)
	}
}
