package imdex

// FoldByDoc 把同一篇文档的结果压缩到每篇最多 perDoc 条。
//
// 检索按小节打分，热点文档经常连占前 10 条；折叠后结果更分散，
// 更容易看到别的相关文档。输入必须已经按分数排序，输出保持原顺序。
func FoldByDoc(hits []Hit, perDoc int) []Hit {
	if perDoc <= 0 || len(hits) == 0 {
		return hits
	}
	seen := make(map[string]int, len(hits))
	out := make([]Hit, 0, len(hits))
	for _, h := range hits {
		n := seen[h.Chunk.Path]
		if n >= perDoc {
			continue
		}
		seen[h.Chunk.Path] = n + 1
		out = append(out, h)
	}
	return out
}
