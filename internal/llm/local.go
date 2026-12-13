package llm

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/chenpeng/knopilot/internal/pkg/textutil"
)

type LocalHashEmbedder struct {
	Dimension int
}

func (e LocalHashEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	dim := e.Dimension
	if dim == 0 {
		dim = StorageEmbeddingDim
	}
	vectors := make([][]float32, 0, len(texts))
	for _, text := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		counts := make(map[string]int)
		terms, _ := textutil.SearchTerms(text)
		for _, term := range terms {
			counts["word:"+term]++
		}
		var previous rune
		for _, char := range strings.ToLower(text) {
			if unicode.IsSpace(char) {
				previous = 0
				continue
			}
			counts["one:"+string(char)]++
			if previous != 0 {
				counts["two:"+string([]rune{previous, char})]++
			}
			previous = char
		}

		// 定点累加保证 Go map 的遍历顺序不会改变同一文本的向量。
		buckets := make([]int64, dim)
		for feature, count := range counts {
			weight := int64(math.Round(1024 * (1 + math.Log(float64(count)))))
			if strings.HasPrefix(feature, "word:") {
				weight *= 3
			}
			hasher := fnv.New64a()
			_, _ = hasher.Write([]byte(feature))
			hash := hasher.Sum64()
			if hash>>63 != 0 {
				weight = -weight
			}
			buckets[hash%uint64(dim)] += weight
		}
		vector := make([]float32, dim)
		for i, bucket := range buckets {
			vector[i] = float32(bucket)
		}
		normalize(vector)
		vectors = append(vectors, vector)
	}
	return vectors, nil
}

func normalize(vector []float32) {
	var norm float64
	for _, value := range vector {
		norm += float64(value) * float64(value)
	}
	if norm == 0 {
		return
	}
	norm = math.Sqrt(norm)
	for i := range vector {
		vector[i] = float32(float64(vector[i]) / norm)
	}
}

// AdaptEmbedding 使用固定种子的稀疏随机投影并归一化向量。
func AdaptEmbedding(input []float32, dim int) []float32 {
	if len(input) == dim {
		result := append([]float32(nil), input...)
		normalize(result)
		return result
	}
	result := make([]float32, dim)
	for i, value := range input {
		for seed := range uint64(3) {
			hash := uint64(i)*0x9e3779b97f4a7c15 + (seed+1)*0xd1b54a32d192ed03
			hash = (hash ^ (hash >> 30)) * 0xbf58476d1ce4e5b9
			hash = (hash ^ (hash >> 27)) * 0x94d049bb133111eb
			hash ^= hash >> 31
			bucket := (hash >> 1) % uint64(dim)
			if hash&1 == 0 {
				result[bucket] += value
			} else {
				result[bucket] -= value
			}
		}
	}
	normalize(result)
	return result
}

type LocalFeatureReranker struct{}

func (LocalFeatureReranker) Rerank(ctx context.Context, query string, docs []string) ([]RerankScore, error) {
	query = strings.ToLower(strings.Join(strings.Fields(query), " "))
	terms, chineseBigrams := textutil.SearchTerms(query)
	queryBigrams := characterBigrams(terms, chineseBigrams)
	scores := make([]RerankScore, len(docs))
	for i, doc := range docs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		doc = strings.ToLower(strings.Join(strings.Fields(doc), " "))
		docTerms, docBigrams := textutil.SearchTerms(doc)
		coverage := featureCoverage(terms, docTerms)
		bigrams := featureCoverage(queryBigrams, characterBigrams(docTerms, docBigrams))
		score := 0.56*coverage + 0.24*bigrams
		if position := strings.Index(doc, query); query != "" && position >= 0 {
			score += 0.15 + 0.05/(1+float64(utf8.RuneCountInString(doc[:position]))/100)
		}
		scores[i] = RerankScore{Index: i, Score: min(1, score)}
	}
	return scores, nil
}

func characterBigrams(terms, bigrams []string) []string {
	for _, term := range terms {
		letters := []rune(term)
		for i := 1; i < len(letters); i++ {
			bigrams = append(bigrams, string(letters[i-1:i+1]))
		}
	}
	return bigrams
}

func featureCoverage(query, doc []string) float64 {
	if len(query) == 0 {
		return 0
	}
	present := make(map[string]bool, len(doc))
	for _, value := range doc {
		present[value] = true
	}
	unique := make(map[string]bool, len(query))
	matches := 0
	for _, value := range query {
		if !unique[value] && present[value] {
			matches++
		}
		unique[value] = true
	}
	return float64(matches) / float64(len(unique))
}
