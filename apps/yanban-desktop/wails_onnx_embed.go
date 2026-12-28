package main

// BGE/GTE ONNX 神经嵌入（Rust crates/yanban-core/src/onnx_embed.rs 的 Go
// 重写）。Rust 用 tract-onnx 纯 Rust 运行时；Go 侧 go.mod 无 ONNX 依赖、
// 也不新增重依赖，这里实现纯 Go 路径：protobuf wire 自解析 ONNX 图 +
// BERT 家族算子解释执行（Gather/MatMul/Gemm/Softmax/LayerNormalization/
// Erf(GELU) 等），tokenizer 与 Rust 一致用模型仓库 vocab.txt（WordPiece，
// CJK 单字）。模型/运行时未就绪时调用方回退 TF-IDF/n-gram 并如实标注。
//
// 明确的缺口（遇到即如实报错、调用方回退，不假装推理）：
//   - 量化算子（DynamicQuantizeLinear/MatMulInteger/QLinear* 等）未实现；
//   - com.microsoft 融合算子（Attention/Gelu 融合版等）未实现；
//   - external data 外部权重文件未实现（单文件 model.onnx 可用）；
//   - 未覆盖的算子按名报错。
// 与 Rust 的一处有意差异：Rust 把序列固定填充到 512 再推理；Go 先按实际
// 长度推理（attention_mask 语义下真实 token 结果等价、 mean pooling 范围
// 与 Rust 一致），图若烘焙了静态 512 形状导致失败，再按 Rust 的 512
// 填充重试。

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"unicode"
)

const onnxEmbedMaxLen = 512

type onnxEmbedder struct {
	graph      *onnxGraph
	vocab      map[string]int64
	maxLen     int
	dim        int
	inputNames []string
}

func loadOnnxEmbedder(modelPath, vocabPath string) (*onnxEmbedder, error) {
	vocabData, err := os.ReadFile(vocabPath)
	if err != nil {
		return nil, errors.New("读取 tokenizer vocab.txt 失败")
	}
	vocab := map[string]int64{}
	for index, line := range strings.Split(string(vocabData), "\n") {
		token := strings.TrimRight(line, " \t\r")
		if index == 0 && token == "" && len(vocabData) == 0 {
			break
		}
		vocab[token] = int64(index)
	}
	// 末尾换行产生的空 token 不算词表项（Rust lines() 同样不产生尾空行）。
	if _, ok := vocab[""]; ok && len(vocab) > 0 {
		// 仅当空行出现在文件中间时 Rust 也会登记；尾行空串删除以对齐 lines()。
		if strings.HasSuffix(string(vocabData), "\n") {
			delete(vocab, "")
		}
	}
	if len(vocab) == 0 {
		return nil, errors.New("tokenizer vocab.txt 为空")
	}
	modelData, err := os.ReadFile(modelPath)
	if err != nil {
		return nil, fmt.Errorf("加载 ONNX 模型失败：%v", err)
	}
	graph, err := parseOnnxModel(modelData)
	if err != nil {
		return nil, fmt.Errorf("加载 ONNX 模型失败：%v", err)
	}
	inputCount := len(graph.inputs)
	if inputCount == 0 || inputCount > 3 {
		return nil, fmt.Errorf("不支持的 ONNX 输入数量：%d", inputCount)
	}
	embedder := &onnxEmbedder{
		graph: graph, vocab: vocab, maxLen: onnxEmbedMaxLen,
		inputNames: graph.inputs,
	}
	// 用一段短文本探测输出维度；失败则拒绝启用，由调用方回退。
	probe, err := embedder.embed("研伴知识库嵌入自检")
	if err != nil {
		return nil, err
	}
	if len(probe) == 0 {
		return nil, errors.New("ONNX 模型没有返回向量")
	}
	embedder.dim = len(probe)
	return embedder, nil
}

func (e *onnxEmbedder) dimension() int { return e.dim }

func (e *onnxEmbedder) special(token string, fallback int64) int64 {
	if id, ok := e.vocab[token]; ok {
		return id
	}
	return fallback
}

func (e *onnxEmbedder) unk() int64 { return e.special("[UNK]", 100) }

func (e *onnxEmbedder) embed(text string) ([]float32, error) {
	tokens := e.tokenize(text)
	if len(tokens) == 0 {
		tokens = append(tokens, e.unk())
	}
	maxBody := e.maxLen - 2
	if maxBody < 1 {
		maxBody = 1
	}
	if len(tokens) > maxBody {
		tokens = tokens[:maxBody]
	}
	ids := make([]int64, 0, len(tokens)+2)
	ids = append(ids, e.special("[CLS]", 101))
	ids = append(ids, tokens...)
	ids = append(ids, e.special("[SEP]", 102))
	actualLen := len(ids)
	if actualLen > e.maxLen {
		actualLen = e.maxLen
		ids = ids[:actualLen]
	}
	pooled, err := e.runPooled(ids, actualLen, actualLen)
	if err != nil && actualLen < e.maxLen {
		// 图烘焙静态形状时按 Rust 的固定 512 填充重试。
		padded := make([]int64, e.maxLen)
		copy(padded, ids)
		pooled, err = e.runPooled(padded, actualLen, e.maxLen)
	}
	return pooled, err
}

// runPooled 以 seqLen 长度喂入（ids 已按 seqLen 备好，mask 前 actualLen
// 为 1），对输出 [1, seq, hidden] 前 actualLen 个 token 做 mean pooling
// 并 L2 单位化，与 Rust 一致。
func (e *onnxEmbedder) runPooled(ids []int64, actualLen, seqLen int) ([]float32, error) {
	inputIDs := make([]int64, seqLen)
	copy(inputIDs, ids)
	mask := make([]int64, seqLen)
	for i := 0; i < actualLen && i < seqLen; i++ {
		mask[i] = 1
	}
	typeIDs := make([]int64, seqLen)
	feeds := map[string]*onnxTensor{}
	// 优先按输入名匹配（input_ids/attention_mask/token_type_ids），
	// 名字不识别时按 Rust 的位置顺序喂入。
	byRole := []*onnxTensor{
		onnxInt64Tensor([]int64{1, int64(seqLen)}, inputIDs),
		onnxInt64Tensor([]int64{1, int64(seqLen)}, mask),
		onnxInt64Tensor([]int64{1, int64(seqLen)}, typeIDs),
	}
	roles := map[string]int{"input_ids": 0, "attention_mask": 1, "token_type_ids": 2}
	used := [3]bool{}
	for _, name := range e.inputNames {
		if role, ok := roles[name]; ok && !used[role] {
			feeds[name] = byRole[role]
			used[role] = true
		}
	}
	next := 0
	for _, name := range e.inputNames {
		if _, ok := feeds[name]; ok {
			continue
		}
		for next < 3 && used[next] {
			next++
		}
		if next >= 3 {
			break
		}
		feeds[name] = byRole[next]
		used[next] = true
	}
	outputs, err := e.graph.run(feeds)
	if err != nil {
		return nil, fmt.Errorf("ONNX 推理失败：%v", err)
	}
	if len(outputs) == 0 {
		return nil, errors.New("ONNX 模型没有输出")
	}
	output := outputs[0]
	if output.dtype != onnxFloat32 {
		return nil, errors.New("ONNX 输出不是 f32 张量")
	}
	if len(output.shape) != 3 {
		return nil, fmt.Errorf("ONNX 输出维度异常：%v", output.shape)
	}
	seq := int(output.shape[1])
	if seq > actualLen {
		seq = actualLen
	}
	hidden := int(output.shape[2])
	if seq == 0 || hidden == 0 {
		return nil, errors.New("ONNX 输出为空")
	}
	pooled := make([]float32, hidden)
	for token := 0; token < seq; token++ {
		base := token * hidden
		for i := 0; i < hidden; i++ {
			pooled[i] += output.f32[base+i]
		}
	}
	var norm float32
	for i := range pooled {
		pooled[i] /= float32(seq)
		norm += pooled[i] * pooled[i]
	}
	norm = float32(math.Sqrt(float64(norm)))
	if norm > 0 {
		for i := range pooled {
			pooled[i] /= norm
		}
	}
	return pooled, nil
}

// tokenize 与 Rust OnnxEmbedder::tokenize 逐分支一致：拉丁/数字词小写后
// 整词查表，查不到走 WordPiece 贪心最长切分（续片 ## 前缀），整词切分
// 失败记一个 [UNK]；CJK（U+3400–U+9FFF）单字查表；其余字符作分隔丢弃。
func (e *onnxEmbedder) tokenize(text string) []int64 {
	var out []int64
	var word []rune
	unk := e.unk()
	flush := func() {
		if len(word) == 0 {
			return
		}
		lower := []rune(strings.ToLower(string(word)))
		if id, ok := e.vocab[string(lower)]; ok {
			out = append(out, id)
		} else {
			var pieces []int64
			ok := true
			start := 0
			for start < len(lower) {
				found := false
				var foundID int64
				foundEnd := start
				for end := len(lower); end > start; end-- {
					piece := string(lower[start:end])
					candidate := piece
					if start > 0 {
						candidate = "##" + piece
					}
					if id, hit := e.vocab[candidate]; hit {
						found, foundID, foundEnd = true, id, end
						break
					}
				}
				if !found {
					ok = false
					break
				}
				pieces = append(pieces, foundID)
				start = foundEnd
			}
			if ok && len(pieces) > 0 {
				out = append(out, pieces...)
			} else {
				out = append(out, unk)
			}
		}
		word = word[:0]
	}
	for _, ch := range text {
		isCJK := ch >= 0x3400 && ch <= 0x9fff
		isASCIIAlnum := ch < 128 && (ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z')
		if isASCIIAlnum || (!unicode.IsSpace(ch) && !isCJK && unicode.IsLetter(ch) || !unicode.IsSpace(ch) && !isCJK && unicode.IsDigit(ch)) {
			word = append(word, ch)
		} else {
			flush()
			if isCJK {
				if id, ok := e.vocab[string(ch)]; ok {
					out = append(out, id)
				} else {
					out = append(out, unk)
				}
			}
		}
	}
	flush()
	return out
}

/* ---------- 知识库接入口 ---------- */

const (
	onnxEmbeddingEndpoint = "onnx://bge-small-zh-v1.5"
	onnxEmbeddingModelID  = "bge-small-zh-v1.5"
)

// onnxEmbeddingModelDirs 模型发现目录（按优先级）：环境变量
// YANBAN_EMBED_MODEL_DIR（Rust 验收同名）→ 知识库同目录
// models/bge-small-zh-v1.5（Rust knowledge_store 下载落点）→ 可执行文件
// 同目录 models/bge-small-zh-v1.5（安装包内置模型落点）。
func onnxEmbeddingModelDirs(knowledgeDir string) []string {
	var dirs []string
	if dir := os.Getenv("YANBAN_EMBED_MODEL_DIR"); dir != "" {
		dirs = append(dirs, dir)
	}
	if knowledgeDir != "" {
		dirs = append(dirs, filepath.Join(knowledgeDir, "models", onnxEmbeddingModelID))
	}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Join(filepath.Dir(exe), "models", onnxEmbeddingModelID))
	}
	return dirs
}

func findOnnxEmbeddingModel(knowledgeDir string) (modelPath, vocabPath string, found bool) {
	for _, dir := range onnxEmbeddingModelDirs(knowledgeDir) {
		model := filepath.Join(dir, "model.onnx")
		vocab := filepath.Join(dir, "vocab.txt")
		if localModelIsFile(model) && localModelIsFile(vocab) {
			return model, vocab, true
		}
	}
	return "", "", false
}

// tryOnnxEmbeddingLocked 在知识库未显式配置 HTTP embedding 时尝试内置
// ONNX 模型。加载结果缓存于 store；模型文件变化（路径/大小/mtime）后
// 自动重试，失败原因如实带回给调用方拼进回退说明。
func (s *knowledgeStore) tryOnnxEmbeddingLocked() (endpoint, model string, dim int, reason string, ok bool) {
	if s.onnxEmbedder != nil {
		return onnxEmbeddingEndpoint, onnxEmbeddingModelID, s.onnxEmbedder.dimension(), "", true
	}
	knowledgeDir := ""
	if strings.TrimSpace(s.path) != "" {
		knowledgeDir = filepath.Dir(s.path)
	}
	modelPath, vocabPath, found := findOnnxEmbeddingModel(knowledgeDir)
	if !found {
		return "", "", 0, "", false
	}
	key := modelPath
	if info, err := os.Stat(modelPath); err == nil {
		key = fmt.Sprintf("%s|%d|%d", modelPath, info.Size(), info.ModTime().UnixNano())
	}
	if s.onnxEmbedKey == key && s.onnxEmbedErr != "" {
		return "", "", 0, s.onnxEmbedErr, false
	}
	embedder, err := loadOnnxEmbedder(modelPath, vocabPath)
	if err != nil {
		s.onnxEmbedKey = key
		s.onnxEmbedErr = err.Error()
		return "", "", 0, s.onnxEmbedErr, false
	}
	s.onnxEmbedder = embedder
	s.onnxEmbedKey = key
	s.onnxEmbedErr = ""
	return onnxEmbeddingEndpoint, onnxEmbeddingModelID, embedder.dimension(), "", true
}

func (s *knowledgeStore) onnxEmbedTexts(texts []string) ([][]float32, error) {
	if s.onnxEmbedder == nil {
		if _, _, _, reason, ok := s.tryOnnxEmbeddingLocked(); !ok {
			if reason != "" {
				return nil, errors.New(reason)
			}
			return nil, errors.New("ONNX 嵌入模型未就绪（model.onnx/vocab.txt 缺失）")
		}
	}
	out := make([][]float32, len(texts))
	for i, text := range texts {
		vec, err := s.onnxEmbedder.embed(text)
		if err != nil {
			return nil, err
		}
		out[i] = vec
	}
	return out, nil
}

/* ---------- ONNX 图解析（protobuf wire 自解析，无新依赖） ---------- */

type onnxDType int

const (
	onnxFloat32 onnxDType = 1
	onnxUint8   onnxDType = 2
	onnxInt8    onnxDType = 3
	onnxInt32   onnxDType = 6
	onnxInt64   onnxDType = 7
	onnxBool    onnxDType = 9
	onnxFloat16 onnxDType = 10
	onnxFloat64 onnxDType = 11
	onnxBFloat  onnxDType = 16
)

type onnxTensor struct {
	shape []int64
	dtype onnxDType
	f32   []float32 // float32/float16/bfloat16/float64 统一落 f32
	i64   []int64   // int64/int32/int8/uint8/bool 统一落 i64
}

func (t *onnxTensor) numel() int {
	n := 1
	for _, d := range t.shape {
		n *= int(d)
	}
	return n
}

func onnxFloatTensor(shape []int64, data []float32) *onnxTensor {
	return &onnxTensor{shape: append([]int64{}, shape...), dtype: onnxFloat32, f32: data}
}

func onnxInt64Tensor(shape []int64, data []int64) *onnxTensor {
	return &onnxTensor{shape: append([]int64{}, shape...), dtype: onnxInt64, i64: data}
}

func onnxBoolTensor(shape []int64, data []int64) *onnxTensor {
	return &onnxTensor{shape: append([]int64{}, shape...), dtype: onnxBool, i64: data}
}

func (t *onnxTensor) clone() *onnxTensor {
	out := &onnxTensor{shape: append([]int64{}, t.shape...), dtype: t.dtype}
	out.f32 = append([]float32{}, t.f32...)
	out.i64 = append([]int64{}, t.i64...)
	return out
}

// asFloat 把整数张量转 f32 视图（元素wise 混合类型时用）。
func (t *onnxTensor) asFloat() []float32 {
	if t.dtype == onnxFloat32 {
		return t.f32
	}
	out := make([]float32, len(t.i64))
	for i, v := range t.i64 {
		out[i] = float32(v)
	}
	return out
}

type onnxAttribute struct {
	name   string
	f      float32
	hasF   bool
	i      int64
	hasI   bool
	s      string
	floats []float32
	ints   []int64
	tensor *onnxTensor
}

type onnxNode struct {
	opType  string
	domain  string
	inputs  []string
	outputs []string
	attrs   map[string]*onnxAttribute
}

func (n *onnxNode) attrInt(name string, def int64) int64 {
	if a, ok := n.attrs[name]; ok && a.hasI {
		return a.i
	}
	return def
}

func (n *onnxNode) attrFloat(name string, def float32) float32 {
	if a, ok := n.attrs[name]; ok && a.hasF {
		return a.f
	}
	return def
}

func (n *onnxNode) attrInts(name string) ([]int64, bool) {
	if a, ok := n.attrs[name]; ok && a.ints != nil {
		return a.ints, true
	}
	return nil, false
}

type onnxGraph struct {
	nodes        []*onnxNode
	initializers map[string]*onnxTensor
	inputs       []string
	outputs      []string
	opset        int64
}

// protoFields 迭代 protobuf wire 字段，回调 (fieldNum, wireType, varint, bytes)。
func protoFields(data []byte, fn func(num int, wire int, varint uint64, raw []byte) error) error {
	for len(data) > 0 {
		tag, n := binary.Uvarint(data)
		if n <= 0 {
			return errors.New("protobuf 标签损坏")
		}
		data = data[n:]
		num, wire := int(tag>>3), int(tag&7)
		switch wire {
		case 0: // varint
			value, m := binary.Uvarint(data)
			if m <= 0 {
				return errors.New("protobuf varint 损坏")
			}
			data = data[m:]
			if err := fn(num, wire, value, nil); err != nil {
				return err
			}
		case 1: // 64-bit
			if len(data) < 8 {
				return errors.New("protobuf 64 位字段截断")
			}
			if err := fn(num, wire, 0, data[:8]); err != nil {
				return err
			}
			data = data[8:]
		case 2: // length-delimited
			length, m := binary.Uvarint(data)
			if m <= 0 {
				return errors.New("protobuf 长度损坏")
			}
			data = data[m:]
			if uint64(len(data)) < length {
				return errors.New("protobuf 字段截断")
			}
			if err := fn(num, wire, 0, data[:length]); err != nil {
				return err
			}
			data = data[length:]
		case 5: // 32-bit
			if len(data) < 4 {
				return errors.New("protobuf 32 位字段截断")
			}
			if err := fn(num, wire, 0, data[:4]); err != nil {
				return err
			}
			data = data[4:]
		default:
			return fmt.Errorf("protobuf 不支持的 wire type %d", wire)
		}
	}
	return nil
}

// packedVarints 解析 packed repeated varint（可带符号，int64 负数按
// 10 字节补码出现，uint64 直接转 int64 即得原值）。
func packedVarints(raw []byte) []int64 {
	var out []int64
	for len(raw) > 0 {
		value, n := binary.Uvarint(raw)
		if n <= 0 {
			break
		}
		out = append(out, int64(value))
		raw = raw[n:]
	}
	return out
}

func parseOnnxModel(data []byte) (*onnxGraph, error) {
	var graphData []byte
	var opset int64
	err := protoFields(data, func(num, wire int, varint uint64, raw []byte) error {
		switch num {
		case 7: // graph
			graphData = raw
		case 8: // opset_import
			var domain string
			var version int64
			_ = protoFields(raw, func(n, w int, v uint64, r []byte) error {
				if n == 1 {
					domain = string(r)
				}
				if n == 2 {
					version = int64(v)
				}
				return nil
			})
			if domain == "" || domain == "ai.onnx" {
				opset = version
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if graphData == nil {
		return nil, errors.New("ONNX 文件缺少 graph")
	}
	graph, err := parseOnnxGraph(graphData)
	if err != nil {
		return nil, err
	}
	graph.opset = opset
	return graph, nil
}

func parseOnnxGraph(data []byte) (*onnxGraph, error) {
	graph := &onnxGraph{initializers: map[string]*onnxTensor{}}
	var inputNames, outputNames []string
	err := protoFields(data, func(num, wire int, varint uint64, raw []byte) error {
		switch num {
		case 1: // node
			node, err := parseOnnxNode(raw)
			if err != nil {
				return err
			}
			graph.nodes = append(graph.nodes, node)
		case 5: // initializer
			name, tensor, err := parseOnnxTensor(raw)
			if err != nil {
				return err
			}
			graph.initializers[name] = tensor
		case 11: // input (ValueInfoProto)
			if name := parseOnnxValueInfoName(raw); name != "" {
				inputNames = append(inputNames, name)
			}
		case 12: // output
			if name := parseOnnxValueInfoName(raw); name != "" {
				outputNames = append(outputNames, name)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// 图输入里混有 initializer 的旧式声明时剔除（与 tract 输入计数一致）。
	for _, name := range inputNames {
		if _, isInit := graph.initializers[name]; !isInit {
			graph.inputs = append(graph.inputs, name)
		}
	}
	graph.outputs = outputNames
	return graph, nil
}

func parseOnnxValueInfoName(data []byte) string {
	name := ""
	_ = protoFields(data, func(num, wire int, varint uint64, raw []byte) error {
		if num == 1 {
			name = string(raw)
		}
		return nil
	})
	return name
}

func parseOnnxNode(data []byte) (*onnxNode, error) {
	node := &onnxNode{attrs: map[string]*onnxAttribute{}}
	err := protoFields(data, func(num, wire int, varint uint64, raw []byte) error {
		switch num {
		case 1:
			node.inputs = append(node.inputs, string(raw))
		case 2:
			node.outputs = append(node.outputs, string(raw))
		case 4:
			node.opType = string(raw)
		case 5:
			attr, err := parseOnnxAttribute(raw)
			if err != nil {
				return err
			}
			node.attrs[attr.name] = attr
		case 7:
			node.domain = string(raw)
		}
		return nil
	})
	return node, err
}

func parseOnnxAttribute(data []byte) (*onnxAttribute, error) {
	attr := &onnxAttribute{}
	err := protoFields(data, func(num, wire int, varint uint64, raw []byte) error {
		switch num {
		case 1:
			attr.name = string(raw)
		case 5: // f
			if len(raw) == 4 {
				attr.f = math.Float32frombits(binary.LittleEndian.Uint32(raw))
				attr.hasF = true
			}
		case 6: // i
			attr.i = int64(varint)
			attr.hasI = true
		case 7: // s
			attr.s = string(raw)
		case 8: // t
			_, tensor, err := parseOnnxTensor(raw)
			if err != nil {
				return err
			}
			attr.tensor = tensor
		case 13: // floats (packed)
			for len(raw) >= 4 {
				attr.floats = append(attr.floats, math.Float32frombits(binary.LittleEndian.Uint32(raw[:4])))
				raw = raw[4:]
			}
		case 14: // ints (packed)
			attr.ints = append(attr.ints, packedVarints(raw)...)
		}
		return nil
	})
	return attr, err
}

func parseOnnxTensor(data []byte) (string, *onnxTensor, error) {
	var dims []int64
	var dtype onnxDType
	var name string
	var rawData []byte
	var floatData []float32
	var int64Data []int64
	var int32Data []int64
	var doubleData []float32
	external := false
	err := protoFields(data, func(num, wire int, varint uint64, raw []byte) error {
		switch num {
		case 1: // dims
			if wire == 2 {
				dims = append(dims, packedVarints(raw)...)
			} else {
				dims = append(dims, int64(varint))
			}
		case 2:
			dtype = onnxDType(varint)
		case 4: // float_data
			if wire == 2 {
				for len(raw) >= 4 {
					floatData = append(floatData, math.Float32frombits(binary.LittleEndian.Uint32(raw[:4])))
					raw = raw[4:]
				}
			} else if len(raw) == 4 {
				floatData = append(floatData, math.Float32frombits(binary.LittleEndian.Uint32(raw)))
			}
		case 5: // int32_data
			if wire == 2 {
				int32Data = append(int32Data, packedVarints(raw)...)
			} else {
				int32Data = append(int32Data, int64(int32(varint)))
			}
		case 7: // int64_data
			if wire == 2 {
				int64Data = append(int64Data, packedVarints(raw)...)
			} else {
				int64Data = append(int64Data, int64(varint))
			}
		case 8:
			name = string(raw)
		case 9:
			rawData = raw
		case 10: // double_data
			if wire == 2 {
				for len(raw) >= 8 {
					doubleData = append(doubleData, float32(math.Float64frombits(binary.LittleEndian.Uint64(raw[:8]))))
					raw = raw[8:]
				}
			} else if len(raw) == 8 {
				doubleData = append(doubleData, float32(math.Float64frombits(binary.LittleEndian.Uint64(raw))))
			}
		case 13, 14: // external_data / data_location=EXTERNAL
			if num == 14 && varint == 1 {
				external = true
			}
			if num == 13 {
				external = true
			}
		}
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	if external {
		return "", nil, fmt.Errorf("ONNX 张量 %s 使用 external data 外部权重，纯 Go 运行时未实现", name)
	}
	tensor := &onnxTensor{shape: dims, dtype: dtype}
	numel := tensor.numel()
	if len(dims) == 0 {
		numel = 1
	}
	switch dtype {
	case onnxFloat32:
		tensor.f32 = floatData
		if rawData != nil {
			tensor.f32 = make([]float32, len(rawData)/4)
			for i := range tensor.f32 {
				tensor.f32[i] = math.Float32frombits(binary.LittleEndian.Uint32(rawData[i*4:]))
			}
		}
	case onnxFloat64:
		tensor.f32 = doubleData
		if rawData != nil {
			tensor.f32 = make([]float32, len(rawData)/8)
			for i := range tensor.f32 {
				tensor.f32[i] = float32(math.Float64frombits(binary.LittleEndian.Uint64(rawData[i*8:])))
			}
		}
		tensor.dtype = onnxFloat32
	case onnxFloat16:
		if rawData != nil {
			tensor.f32 = make([]float32, len(rawData)/2)
			for i := range tensor.f32 {
				tensor.f32[i] = onnxFloat16ToFloat32(binary.LittleEndian.Uint16(rawData[i*2:]))
			}
		} else {
			tensor.f32 = make([]float32, len(int32Data))
			for i, v := range int32Data {
				tensor.f32[i] = onnxFloat16ToFloat32(uint16(v))
			}
		}
		tensor.dtype = onnxFloat32
	case onnxBFloat:
		if rawData != nil {
			tensor.f32 = make([]float32, len(rawData)/2)
			for i := range tensor.f32 {
				tensor.f32[i] = math.Float32frombits(uint32(binary.LittleEndian.Uint16(rawData[i*2:])) << 16)
			}
		} else {
			tensor.f32 = make([]float32, len(int32Data))
			for i, v := range int32Data {
				tensor.f32[i] = math.Float32frombits(uint32(uint16(v)) << 16)
			}
		}
		tensor.dtype = onnxFloat32
	case onnxInt64:
		tensor.i64 = int64Data
		if rawData != nil {
			tensor.i64 = make([]int64, len(rawData)/8)
			for i := range tensor.i64 {
				tensor.i64[i] = int64(binary.LittleEndian.Uint64(rawData[i*8:]))
			}
		}
	case onnxInt32:
		tensor.i64 = int32Data
		if rawData != nil {
			tensor.i64 = make([]int64, len(rawData)/4)
			for i := range tensor.i64 {
				tensor.i64[i] = int64(int32(binary.LittleEndian.Uint32(rawData[i*4:])))
			}
		}
	case onnxInt8, onnxUint8, onnxBool:
		if rawData != nil {
			tensor.i64 = make([]int64, len(rawData))
			for i, b := range rawData {
				if dtype == onnxInt8 {
					tensor.i64[i] = int64(int8(b))
				} else {
					tensor.i64[i] = int64(b)
				}
			}
		} else {
			tensor.i64 = int32Data
		}
	default:
		return "", nil, fmt.Errorf("ONNX 张量 %s 数据类型 %d 未实现", name, int(dtype))
	}
	// 标量（dims 为空）保留 shape=[]，数据长度应为 1；不足时补零。
	if tensor.dtype == onnxFloat32 {
		for len(tensor.f32) < numel {
			tensor.f32 = append(tensor.f32, 0)
		}
	} else {
		for len(tensor.i64) < numel {
			tensor.i64 = append(tensor.i64, 0)
		}
	}
	return name, tensor, nil
}

func onnxFloat16ToFloat32(h uint16) float32 {
	sign := uint32(h>>15) & 1
	exp := int(h>>10) & 0x1f
	frac := uint32(h & 0x3ff)
	switch {
	case exp == 0:
		if frac == 0 {
			return math.Float32frombits(sign << 31)
		}
		// 次正规数
		value := float64(frac) / 1024.0 * math.Pow(2, -14)
		if sign == 1 {
			value = -value
		}
		return float32(value)
	case exp == 31:
		if frac == 0 {
			return float32(math.Inf(int(1 - 2*int(sign))))
		}
		return float32(math.NaN())
	default:
		return math.Float32frombits(sign<<31 | uint32(exp-15+127)<<23 | frac<<13)
	}
}

/* ---------- ONNX 图执行 ---------- */

func (g *onnxGraph) run(feeds map[string]*onnxTensor) ([]*onnxTensor, error) {
	values := make(map[string]*onnxTensor, len(g.initializers)+len(feeds)+len(g.nodes))
	for name, tensor := range g.initializers {
		values[name] = tensor
	}
	for name, tensor := range feeds {
		values[name] = tensor
	}
	for _, node := range g.nodes {
		inputs := make([]*onnxTensor, len(node.inputs))
		for i, name := range node.inputs {
			if name == "" {
				continue
			}
			tensor, ok := values[name]
			if !ok {
				return nil, fmt.Errorf("节点 %s 的输入 %s 未就绪", node.opType, name)
			}
			inputs[i] = tensor
		}
		outputs, err := g.execNode(node, inputs)
		if err != nil {
			return nil, err
		}
		for i, name := range node.outputs {
			if name == "" || i >= len(outputs) {
				continue
			}
			values[name] = outputs[i]
		}
	}
	var out []*onnxTensor
	for _, name := range g.outputs {
		tensor, ok := values[name]
		if !ok {
			return nil, fmt.Errorf("图输出 %s 未产生", name)
		}
		out = append(out, tensor)
	}
	if len(out) == 0 && len(g.nodes) > 0 {
		// 无声明输出时取最后节点首输出（与 tract 首输出语义接近）。
		last := g.nodes[len(g.nodes)-1]
		if len(last.outputs) > 0 {
			if tensor, ok := values[last.outputs[0]]; ok {
				out = append(out, tensor)
			}
		}
	}
	return out, nil
}

func onnxNormalizeAxis(axis int64, rank int) (int, error) {
	if axis < 0 {
		axis += int64(rank)
	}
	if axis < 0 || axis >= int64(rank) {
		return 0, fmt.Errorf("轴 %d 超出维度数 %d", axis, rank)
	}
	return int(axis), nil
}

func onnxStrides(shape []int64) []int64 {
	strides := make([]int64, len(shape))
	acc := int64(1)
	for i := len(shape) - 1; i >= 0; i-- {
		strides[i] = acc
		acc *= shape[i]
	}
	return strides
}

// onnxBroadcastShape numpy 风格广播形状。
func onnxBroadcastShape(a, b []int64) ([]int64, error) {
	rank := len(a)
	if len(b) > rank {
		rank = len(b)
	}
	out := make([]int64, rank)
	for i := 0; i < rank; i++ {
		da, db := int64(1), int64(1)
		if i < len(a) {
			da = a[len(a)-1-i]
		}
		if i < len(b) {
			db = b[len(b)-1-i]
		}
		switch {
		case da == db:
			out[rank-1-i] = da
		case da == 1:
			out[rank-1-i] = db
		case db == 1:
			out[rank-1-i] = da
		default:
			return nil, fmt.Errorf("形状 %v 与 %v 无法广播", a, b)
		}
	}
	return out, nil
}

// onnxBroadcastIndex 把输出线性下标映射到某输入的线性下标（广播维步长 0）。
func onnxBroadcastOffsets(shape, outShape []int64) []int64 {
	// 返回每个输出位置在该输入中的偏移（预计算，元素wise 用）。
	outStrides := onnxStrides(outShape)
	inStrides := make([]int64, len(outShape))
	offset := len(outShape) - len(shape)
	shapeStrides := onnxStrides(shape)
	for i := range outShape {
		if i < offset || shape[i-offset] == 1 {
			inStrides[i] = 0
		} else {
			inStrides[i] = shapeStrides[i-offset]
		}
	}
	total := 1
	for _, d := range outShape {
		total *= int(d)
	}
	offsets := make([]int64, total)
	for idx := 0; idx < total; idx++ {
		rem := int64(idx)
		var pos int64
		for axis := range outShape {
			coord := int64(0)
			if outStrides[axis] > 0 {
				coord = rem / outStrides[axis]
				rem -= coord * outStrides[axis]
			}
			pos += coord * inStrides[axis]
		}
		offsets[idx] = pos
	}
	return offsets
}

func onnxBinaryFloat(a, b *onnxTensor, fn func(x, y float32) float32) (*onnxTensor, error) {
	shape, err := onnxBroadcastShape(a.shape, b.shape)
	if err != nil {
		return nil, err
	}
	af, bf := a.asFloat(), b.asFloat()
	ao := onnxBroadcastOffsets(a.shape, shape)
	bo := onnxBroadcastOffsets(b.shape, shape)
	out := make([]float32, len(ao))
	for i := range out {
		out[i] = fn(af[ao[i]], bf[bo[i]])
	}
	return onnxFloatTensor(shape, out), nil
}

func onnxBinaryInt(a, b *onnxTensor, fn func(x, y int64) int64) (*onnxTensor, error) {
	shape, err := onnxBroadcastShape(a.shape, b.shape)
	if err != nil {
		return nil, err
	}
	ao := onnxBroadcastOffsets(a.shape, shape)
	bo := onnxBroadcastOffsets(b.shape, shape)
	out := make([]int64, len(ao))
	for i := range out {
		out[i] = fn(a.i64[ao[i]], b.i64[bo[i]])
	}
	return onnxInt64Tensor(shape, out), nil
}

func onnxUnaryFloat(a *onnxTensor, fn func(x float32) float32) *onnxTensor {
	af := a.asFloat()
	out := make([]float32, len(af))
	for i, v := range af {
		out[i] = fn(v)
	}
	return onnxFloatTensor(a.shape, out)
}

// onnxMatMul ND 批矩阵乘：[.., M, K] x [.., K, N]，批维广播。
// 大矩阵按行并行（纯 Go 朴素三重循环 i-k-j 顺序保证缓存友好）。
func onnxMatMul(a, b *onnxTensor) (*onnxTensor, error) {
	if len(a.shape) == 0 || len(b.shape) == 0 {
		return nil, errors.New("MatMul 输入不能是标量")
	}
	// ONNX 语义：1D 输入临时升维。
	aShape := append([]int64{}, a.shape...)
	bShape := append([]int64{}, b.shape...)
	aWas1D, bWas1D := len(aShape) == 1, len(bShape) == 1
	if aWas1D {
		aShape = []int64{1, aShape[0]}
	}
	if bWas1D {
		bShape = []int64{bShape[0], 1}
	}
	m, k := aShape[len(aShape)-2], aShape[len(aShape)-1]
	k2, n := bShape[len(bShape)-2], bShape[len(bShape)-1]
	if k != k2 {
		return nil, fmt.Errorf("MatMul 内维不符：%v x %v", a.shape, b.shape)
	}
	batchShape, err := onnxBroadcastShape(aShape[:len(aShape)-2], bShape[:len(bShape)-2])
	if err != nil {
		return nil, err
	}
	batches := 1
	for _, d := range batchShape {
		batches *= int(d)
	}
	af, bf := a.asFloat(), b.asFloat()
	aBatchOffsets := onnxBroadcastOffsets(aShape[:len(aShape)-2], batchShape)
	bBatchOffsets := onnxBroadcastOffsets(bShape[:len(bShape)-2], batchShape)
	out := make([]float32, batches*int(m)*int(n))
	work := func(batch int) {
		aBase := int(aBatchOffsets[batch]) * int(m) * int(k)
		bBase := int(bBatchOffsets[batch]) * int(k) * int(n)
		oBase := batch * int(m) * int(n)
		for i := int64(0); i < m; i++ {
			outRow := out[oBase+int(i)*int(n) : oBase+int(i+1)*int(n)]
			for kk := int64(0); kk < k; kk++ {
				av := af[aBase+int(i)*int(k)+int(kk)]
				if av == 0 {
					continue
				}
				bRow := bf[bBase+int(kk)*int(n) : bBase+int(kk+1)*int(n)]
				for j := int64(0); j < n; j++ {
					outRow[j] += av * bRow[j]
				}
			}
		}
	}
	totalWork := int64(batches) * m * k * n
	if totalWork > 1<<20 && batches*int(m) > 1 {
		// 按 (batch,row) 并行更均衡：这里按 batch 并行，batch=1 时退化为
		// 行并行（BERT 推理 batch 恒为 1，行并行是主路径）。
		if batches == 1 && m > 1 {
			workers := runtime.NumCPU()
			if workers > int(m) {
				workers = int(m)
			}
			var wg sync.WaitGroup
			rowsPer := (int(m) + workers - 1) / workers
			for start := 0; start < int(m); start += rowsPer {
				end := start + rowsPer
				if end > int(m) {
					end = int(m)
				}
				wg.Add(1)
				go func(start, end int) {
					defer wg.Done()
					for i := start; i < end; i++ {
						outRow := out[i*int(n) : (i+1)*int(n)]
						for kk := int64(0); kk < k; kk++ {
							av := af[i*int(k)+int(kk)]
							if av == 0 {
								continue
							}
							bRow := bf[int(kk)*int(n) : (int(kk)+1)*int(n)]
							for j := int64(0); j < n; j++ {
								outRow[j] += av * bRow[j]
							}
						}
					}
				}(start, end)
			}
			wg.Wait()
		} else {
			var wg sync.WaitGroup
			sem := make(chan struct{}, runtime.NumCPU())
			for batch := 0; batch < batches; batch++ {
				wg.Add(1)
				sem <- struct{}{}
				go func(batch int) {
					defer wg.Done()
					defer func() { <-sem }()
					work(batch)
				}(batch)
			}
			wg.Wait()
		}
	} else {
		for batch := 0; batch < batches; batch++ {
			work(batch)
		}
	}
	outShape := append(append([]int64{}, batchShape...), m, n)
	if aWas1D && bWas1D {
		outShape = []int64{}
	} else if aWas1D {
		outShape = append(append([]int64{}, batchShape...), n)
	} else if bWas1D {
		outShape = append(append([]int64{}, batchShape...), m)
	}
	return onnxFloatTensor(outShape, out), nil
}

func onnxTranspose(t *onnxTensor, perm []int64) (*onnxTensor, error) {
	rank := len(t.shape)
	if perm == nil {
		perm = make([]int64, rank)
		for i := range perm {
			perm[i] = int64(rank - 1 - i)
		}
	}
	if len(perm) != rank {
		return nil, fmt.Errorf("Transpose perm 长度 %d 与维度数 %d 不符", len(perm), rank)
	}
	outShape := make([]int64, rank)
	for i, p := range perm {
		axis, err := onnxNormalizeAxis(p, rank)
		if err != nil {
			return nil, err
		}
		outShape[i] = t.shape[axis]
	}
	inStrides := onnxStrides(t.shape)
	outStrides := onnxStrides(outShape)
	total := t.numel()
	if t.dtype == onnxFloat32 {
		out := make([]float32, total)
		for idx := 0; idx < total; idx++ {
			rem := int64(idx)
			var src int64
			for axis := 0; axis < rank; axis++ {
				coord := int64(0)
				if outStrides[axis] > 0 {
					coord = rem / outStrides[axis]
					rem -= coord * outStrides[axis]
				}
				src += coord * inStrides[perm[axis]]
			}
			out[idx] = t.f32[src]
		}
		return onnxFloatTensor(outShape, out), nil
	}
	out := make([]int64, total)
	for idx := 0; idx < total; idx++ {
		rem := int64(idx)
		var src int64
		for axis := 0; axis < rank; axis++ {
			coord := int64(0)
			if outStrides[axis] > 0 {
				coord = rem / outStrides[axis]
				rem -= coord * outStrides[axis]
			}
			src += coord * inStrides[perm[axis]]
		}
		out[idx] = t.i64[src]
	}
	return &onnxTensor{shape: outShape, dtype: t.dtype, i64: out}, nil
}

func onnxGather(data, indices *onnxTensor, axisAttr int64) (*onnxTensor, error) {
	axis, err := onnxNormalizeAxis(axisAttr, len(data.shape))
	if err != nil {
		return nil, err
	}
	outShape := append(append(append([]int64{}, data.shape[:axis]...), indices.shape...), data.shape[axis+1:]...)
	outer := 1
	for _, d := range data.shape[:axis] {
		outer *= int(d)
	}
	inner := 1
	for _, d := range data.shape[axis+1:] {
		inner *= int(d)
	}
	axisSize := data.shape[axis]
	if data.dtype == onnxFloat32 {
		out := make([]float32, outer*len(indices.i64)*inner)
		pos := 0
		for o := 0; o < outer; o++ {
			for _, idx := range indices.i64 {
				if idx < 0 {
					idx += axisSize
				}
				if idx < 0 || idx >= axisSize {
					return nil, fmt.Errorf("Gather 下标 %d 越界（轴大小 %d）", idx, axisSize)
				}
				src := (o*int(axisSize) + int(idx)) * inner
				copy(out[pos:pos+inner], data.f32[src:src+inner])
				pos += inner
			}
		}
		return onnxFloatTensor(outShape, out), nil
	}
	out := make([]int64, outer*len(indices.i64)*inner)
	pos := 0
	for o := 0; o < outer; o++ {
		for _, idx := range indices.i64 {
			if idx < 0 {
				idx += axisSize
			}
			if idx < 0 || idx >= axisSize {
				return nil, fmt.Errorf("Gather 下标 %d 越界（轴大小 %d）", idx, axisSize)
			}
			src := (o*int(axisSize) + int(idx)) * inner
			copy(out[pos:pos+inner], data.i64[src:src+inner])
			pos += inner
		}
	}
	return &onnxTensor{shape: outShape, dtype: data.dtype, i64: out}, nil
}

func onnxNeedInputs(node *onnxNode, inputs []*onnxTensor, count int) error {
	if len(inputs) < count {
		return fmt.Errorf("算子 %s 输入不足（需 %d 个）", node.opType, count)
	}
	for i := 0; i < count; i++ {
		if inputs[i] == nil {
			return fmt.Errorf("算子 %s 第 %d 个输入缺失", node.opType, i+1)
		}
	}
	return nil
}

func (g *onnxGraph) execNode(node *onnxNode, inputs []*onnxTensor) ([]*onnxTensor, error) {
	if node.domain != "" && node.domain != "ai.onnx" {
		return nil, fmt.Errorf("ONNX 算子域 %s 的 %s 未实现（融合算子需用标准算子导出的模型）", node.domain, node.opType)
	}
	switch node.opType {
	case "Identity":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{inputs[0].clone()}, nil
	case "Dropout":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		out := []*onnxTensor{inputs[0].clone()}
		if len(node.outputs) > 1 {
			mask := make([]int64, inputs[0].numel())
			out = append(out, onnxBoolTensor(inputs[0].shape, mask))
		}
		return out, nil
	case "Constant":
		if a, ok := node.attrs["value"]; ok && a.tensor != nil {
			return []*onnxTensor{a.tensor.clone()}, nil
		}
		if a, ok := node.attrs["value_float"]; ok && a.hasF {
			return []*onnxTensor{onnxFloatTensor(nil, []float32{a.f})}, nil
		}
		if a, ok := node.attrs["value_int"]; ok && a.hasI {
			return []*onnxTensor{onnxInt64Tensor(nil, []int64{a.i})}, nil
		}
		if a, ok := node.attrs["value_floats"]; ok && a.floats != nil {
			return []*onnxTensor{onnxFloatTensor([]int64{int64(len(a.floats))}, append([]float32{}, a.floats...))}, nil
		}
		if a, ok := node.attrs["value_ints"]; ok && a.ints != nil {
			return []*onnxTensor{onnxInt64Tensor([]int64{int64(len(a.ints))}, append([]int64{}, a.ints...))}, nil
		}
		return nil, errors.New("Constant 节点缺少 value 属性")
	case "Add", "Sub", "Mul", "Div", "Pow":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		a, b := inputs[0], inputs[1]
		if a.dtype != onnxFloat32 && b.dtype != onnxFloat32 && node.opType != "Pow" {
			var fn func(x, y int64) int64
			switch node.opType {
			case "Add":
				fn = func(x, y int64) int64 { return x + y }
			case "Sub":
				fn = func(x, y int64) int64 { return x - y }
			case "Mul":
				fn = func(x, y int64) int64 { return x * y }
			case "Div":
				fn = func(x, y int64) int64 {
					if y == 0 {
						return 0
					}
					return x / y
				}
			}
			out, err := onnxBinaryInt(a, b, fn)
			return []*onnxTensor{out}, err
		}
		var fn func(x, y float32) float32
		switch node.opType {
		case "Add":
			fn = func(x, y float32) float32 { return x + y }
		case "Sub":
			fn = func(x, y float32) float32 { return x - y }
		case "Mul":
			fn = func(x, y float32) float32 { return x * y }
		case "Div":
			fn = func(x, y float32) float32 { return x / y }
		case "Pow":
			fn = func(x, y float32) float32 { return float32(math.Pow(float64(x), float64(y))) }
		}
		out, err := onnxBinaryFloat(a, b, fn)
		return []*onnxTensor{out}, err
	case "Neg":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		if inputs[0].dtype != onnxFloat32 {
			out := make([]int64, len(inputs[0].i64))
			for i, v := range inputs[0].i64 {
				out[i] = -v
			}
			return []*onnxTensor{onnxInt64Tensor(inputs[0].shape, out)}, nil
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 { return -x })}, nil
	case "Sqrt":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			return float32(math.Sqrt(float64(x)))
		})}, nil
	case "Reciprocal":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 { return 1 / x })}, nil
	case "Exp":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			return float32(math.Exp(float64(x)))
		})}, nil
	case "Erf":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			return float32(math.Erf(float64(x)))
		})}, nil
	case "Tanh":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			return float32(math.Tanh(float64(x)))
		})}, nil
	case "Sigmoid":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			return float32(1 / (1 + math.Exp(-float64(x))))
		})}, nil
	case "Relu":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			if x < 0 {
				return 0
			}
			return x
		})}, nil
	case "Gelu":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		approximate := ""
		if a, ok := node.attrs["approximate"]; ok {
			approximate = a.s
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			if approximate == "tanh" {
				return float32(0.5 * float64(x) * (1 + math.Tanh(math.Sqrt(2/math.Pi)*(float64(x)+0.044715*math.Pow(float64(x), 3)))))
			}
			return float32(0.5 * float64(x) * (1 + math.Erf(float64(x)/math.Sqrt2)))
		})}, nil
	case "MatMul":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		out, err := onnxMatMul(inputs[0], inputs[1])
		return []*onnxTensor{out}, err
	case "Gemm":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		a, b := inputs[0], inputs[1]
		var err error
		if node.attrInt("transA", 0) != 0 {
			if a, err = onnxTranspose(a, nil); err != nil {
				return nil, err
			}
		}
		if node.attrInt("transB", 0) != 0 {
			if b, err = onnxTranspose(b, nil); err != nil {
				return nil, err
			}
		}
		out, err := onnxMatMul(a, b)
		if err != nil {
			return nil, err
		}
		alpha := node.attrFloat("alpha", 1)
		if alpha != 1 {
			for i := range out.f32 {
				out.f32[i] *= alpha
			}
		}
		if len(inputs) > 2 && inputs[2] != nil {
			beta := node.attrFloat("beta", 1)
			c := inputs[2]
			offsets := onnxBroadcastOffsets(c.shape, out.shape)
			cf := c.asFloat()
			for i := range out.f32 {
				out.f32[i] += beta * cf[offsets[i]]
			}
		}
		return []*onnxTensor{out}, nil
	case "Gather":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		out, err := onnxGather(inputs[0], inputs[1], node.attrInt("axis", 0))
		return []*onnxTensor{out}, err
	case "Transpose":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		perm, _ := node.attrInts("perm")
		out, err := onnxTranspose(inputs[0], perm)
		return []*onnxTensor{out}, err
	case "Reshape":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		var target []int64
		if len(inputs) > 1 && inputs[1] != nil {
			target = inputs[1].i64
		} else if shape, ok := node.attrInts("shape"); ok {
			target = shape
		} else {
			return nil, errors.New("Reshape 缺少目标形状")
		}
		out, err := onnxReshape(inputs[0], target, node.attrInt("allowzero", 0) != 0)
		return []*onnxTensor{out}, err
	case "Flatten":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		axis, err := onnxNormalizeAxis(node.attrInt("axis", 1), len(inputs[0].shape)+1)
		if err != nil {
			axis = 1
		}
		d1, d2 := int64(1), int64(1)
		for i, d := range inputs[0].shape {
			if i < axis {
				d1 *= d
			} else {
				d2 *= d
			}
		}
		out := inputs[0].clone()
		out.shape = []int64{d1, d2}
		return []*onnxTensor{out}, nil
	case "Squeeze", "Unsqueeze":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		var axes []int64
		if len(inputs) > 1 && inputs[1] != nil {
			axes = inputs[1].i64
		} else if attrAxes, ok := node.attrInts("axes"); ok {
			axes = attrAxes
		}
		out := inputs[0].clone()
		if node.opType == "Unsqueeze" {
			rank := len(out.shape) + len(axes)
			newShape := make([]int64, rank)
			axisSet := map[int]bool{}
			for _, axis := range axes {
				normalized, err := onnxNormalizeAxis(axis, rank)
				if err != nil {
					return nil, err
				}
				axisSet[normalized] = true
			}
			src := 0
			for i := range newShape {
				if axisSet[i] {
					newShape[i] = 1
				} else {
					newShape[i] = out.shape[src]
					src++
				}
			}
			out.shape = newShape
		} else {
			if len(axes) == 0 {
				var newShape []int64
				for _, d := range out.shape {
					if d != 1 {
						newShape = append(newShape, d)
					}
				}
				out.shape = newShape
			} else {
				remove := map[int]bool{}
				for _, axis := range axes {
					normalized, err := onnxNormalizeAxis(axis, len(out.shape))
					if err != nil {
						return nil, err
					}
					remove[normalized] = true
				}
				var newShape []int64
				for i, d := range out.shape {
					if !remove[i] {
						newShape = append(newShape, d)
					}
				}
				out.shape = newShape
			}
		}
		return []*onnxTensor{out}, nil
	case "Concat":
		axisAttr := node.attrInt("axis", 0)
		var tensors []*onnxTensor
		for _, input := range inputs {
			if input != nil {
				tensors = append(tensors, input)
			}
		}
		if len(tensors) == 0 {
			return nil, errors.New("Concat 无输入")
		}
		out, err := onnxConcat(tensors, axisAttr)
		return []*onnxTensor{out}, err
	case "Slice":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		var starts, ends, axes, steps []int64
		if len(inputs) > 2 && inputs[1] != nil && inputs[2] != nil {
			starts, ends = inputs[1].i64, inputs[2].i64
			if len(inputs) > 3 && inputs[3] != nil {
				axes = inputs[3].i64
			}
			if len(inputs) > 4 && inputs[4] != nil {
				steps = inputs[4].i64
			}
		} else {
			starts, _ = node.attrInts("starts")
			ends, _ = node.attrInts("ends")
			axes, _ = node.attrInts("axes")
		}
		out, err := onnxSlice(inputs[0], starts, ends, axes, steps)
		return []*onnxTensor{out}, err
	case "Split":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		axis, err := onnxNormalizeAxis(node.attrInt("axis", 0), len(inputs[0].shape))
		if err != nil {
			return nil, err
		}
		var sizes []int64
		if len(inputs) > 1 && inputs[1] != nil {
			sizes = inputs[1].i64
		} else {
			count := int(node.attrInt("num_outputs", int64(len(node.outputs))))
			if count <= 0 {
				count = len(node.outputs)
			}
			each := inputs[0].shape[axis] / int64(count)
			for i := 0; i < count; i++ {
				sizes = append(sizes, each)
			}
		}
		var outs []*onnxTensor
		start := int64(0)
		for _, size := range sizes {
			part, err := onnxSlice(inputs[0], []int64{start}, []int64{start + size}, []int64{int64(axis)}, nil)
			if err != nil {
				return nil, err
			}
			outs = append(outs, part)
			start += size
		}
		return outs, nil
	case "Expand":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		target := inputs[1].i64
		shape, err := onnxBroadcastShape(inputs[0].shape, target)
		if err != nil {
			return nil, err
		}
		offsets := onnxBroadcastOffsets(inputs[0].shape, shape)
		if inputs[0].dtype == onnxFloat32 {
			out := make([]float32, len(offsets))
			for i, offset := range offsets {
				out[i] = inputs[0].f32[offset]
			}
			return []*onnxTensor{onnxFloatTensor(shape, out)}, nil
		}
		out := make([]int64, len(offsets))
		for i, offset := range offsets {
			out[i] = inputs[0].i64[offset]
		}
		return []*onnxTensor{{shape: shape, dtype: inputs[0].dtype, i64: out}}, nil
	case "Tile":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		out, err := onnxTile(inputs[0], inputs[1].i64)
		return []*onnxTensor{out}, err
	case "Shape":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		shape := inputs[0].shape
		start := node.attrInt("start", 0)
		end := node.attrInt("end", int64(len(shape)))
		if start < 0 {
			start += int64(len(shape))
		}
		if end < 0 {
			end += int64(len(shape))
		}
		if start < 0 {
			start = 0
		}
		if end > int64(len(shape)) {
			end = int64(len(shape))
		}
		var dims []int64
		if end > start {
			dims = append(dims, shape[start:end]...)
		}
		return []*onnxTensor{onnxInt64Tensor([]int64{int64(len(dims))}, dims)}, nil
	case "Size":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxInt64Tensor(nil, []int64{int64(inputs[0].numel())})}, nil
	case "Cast":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		to := onnxDType(node.attrInt("to", int64(onnxFloat32)))
		return []*onnxTensor{onnxCast(inputs[0], to)}, nil
	case "Softmax":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		axisAttr := int64(-1)
		if g.opset > 0 && g.opset < 13 {
			axisAttr = 1
		}
		axis, err := onnxNormalizeAxis(node.attrInt("axis", axisAttr), len(inputs[0].shape))
		if err != nil {
			return nil, err
		}
		return []*onnxTensor{onnxSoftmax(inputs[0], axis)}, nil
	case "LayerNormalization":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		var bias *onnxTensor
		if len(inputs) > 2 {
			bias = inputs[2]
		}
		outs, err := onnxLayerNorm(inputs[0], inputs[1], bias,
			node.attrInt("axis", -1), node.attrFloat("epsilon", 1e-5), len(node.outputs))
		return outs, err
	case "ReduceMean", "ReduceSum", "ReduceMax", "ReduceMin":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		var axes []int64
		if len(inputs) > 1 && inputs[1] != nil {
			axes = inputs[1].i64
		} else if attrAxes, ok := node.attrInts("axes"); ok {
			axes = attrAxes
		}
		keepDims := node.attrInt("keepdims", 1) != 0
		out, err := onnxReduce(inputs[0], axes, keepDims, node.opType)
		return []*onnxTensor{out}, err
	case "ConstantOfShape":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		shape := inputs[0].i64
		total := 1
		for _, d := range shape {
			total *= int(d)
		}
		if a, ok := node.attrs["value"]; ok && a.tensor != nil {
			if a.tensor.dtype == onnxFloat32 {
				var fill float32
				if len(a.tensor.f32) > 0 {
					fill = a.tensor.f32[0]
				}
				out := make([]float32, total)
				for i := range out {
					out[i] = fill
				}
				return []*onnxTensor{onnxFloatTensor(shape, out)}, nil
			}
			var fill int64
			if len(a.tensor.i64) > 0 {
				fill = a.tensor.i64[0]
			}
			out := make([]int64, total)
			for i := range out {
				out[i] = fill
			}
			return []*onnxTensor{{shape: append([]int64{}, shape...), dtype: a.tensor.dtype, i64: out}}, nil
		}
		return []*onnxTensor{onnxFloatTensor(shape, make([]float32, total))}, nil
	case "Range":
		if err := onnxNeedInputs(node, inputs, 3); err != nil {
			return nil, err
		}
		if inputs[0].dtype == onnxFloat32 {
			start, limit, delta := inputs[0].f32[0], inputs[1].f32[0], inputs[2].f32[0]
			var out []float32
			if delta > 0 {
				for v := start; v < limit; v += delta {
					out = append(out, v)
				}
			} else if delta < 0 {
				for v := start; v > limit; v += delta {
					out = append(out, v)
				}
			}
			return []*onnxTensor{onnxFloatTensor([]int64{int64(len(out))}, out)}, nil
		}
		start, limit, delta := inputs[0].i64[0], inputs[1].i64[0], inputs[2].i64[0]
		var out []int64
		if delta > 0 {
			for v := start; v < limit; v += delta {
				out = append(out, v)
			}
		} else if delta < 0 {
			for v := start; v > limit; v += delta {
				out = append(out, v)
			}
		}
		return []*onnxTensor{onnxInt64Tensor([]int64{int64(len(out))}, out)}, nil
	case "Where":
		if err := onnxNeedInputs(node, inputs, 3); err != nil {
			return nil, err
		}
		shape, err := onnxBroadcastShape(inputs[0].shape, inputs[1].shape)
		if err != nil {
			return nil, err
		}
		shape, err = onnxBroadcastShape(shape, inputs[2].shape)
		if err != nil {
			return nil, err
		}
		co := onnxBroadcastOffsets(inputs[0].shape, shape)
		xo := onnxBroadcastOffsets(inputs[1].shape, shape)
		yo := onnxBroadcastOffsets(inputs[2].shape, shape)
		if inputs[1].dtype == onnxFloat32 || inputs[2].dtype == onnxFloat32 {
			xf, yf := inputs[1].asFloat(), inputs[2].asFloat()
			out := make([]float32, len(co))
			for i := range out {
				if inputs[0].i64[co[i]] != 0 {
					out[i] = xf[xo[i]]
				} else {
					out[i] = yf[yo[i]]
				}
			}
			return []*onnxTensor{onnxFloatTensor(shape, out)}, nil
		}
		out := make([]int64, len(co))
		for i := range out {
			if inputs[0].i64[co[i]] != 0 {
				out[i] = inputs[1].i64[xo[i]]
			} else {
				out[i] = inputs[2].i64[yo[i]]
			}
		}
		return []*onnxTensor{onnxInt64Tensor(shape, out)}, nil
	case "Equal", "Less", "Greater", "LessOrEqual", "GreaterOrEqual":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		a, b := inputs[0], inputs[1]
		shape, err := onnxBroadcastShape(a.shape, b.shape)
		if err != nil {
			return nil, err
		}
		ao := onnxBroadcastOffsets(a.shape, shape)
		bo := onnxBroadcastOffsets(b.shape, shape)
		af, bf := a.asFloat(), b.asFloat()
		out := make([]int64, len(ao))
		for i := range out {
			x, y := af[ao[i]], bf[bo[i]]
			var hit bool
			switch node.opType {
			case "Equal":
				hit = x == y
			case "Less":
				hit = x < y
			case "Greater":
				hit = x > y
			case "LessOrEqual":
				hit = x <= y
			case "GreaterOrEqual":
				hit = x >= y
			}
			if hit {
				out[i] = 1
			}
		}
		return []*onnxTensor{onnxBoolTensor(shape, out)}, nil
	case "And", "Or", "Xor":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		out, err := onnxBinaryInt(inputs[0], inputs[1], func(x, y int64) int64 {
			switch node.opType {
			case "And":
				if x != 0 && y != 0 {
					return 1
				}
			case "Or":
				if x != 0 || y != 0 {
					return 1
				}
			case "Xor":
				if (x != 0) != (y != 0) {
					return 1
				}
			}
			return 0
		})
		if err == nil {
			out.dtype = onnxBool
		}
		return []*onnxTensor{out}, err
	case "Not":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		out := make([]int64, len(inputs[0].i64))
		for i, v := range inputs[0].i64 {
			if v == 0 {
				out[i] = 1
			}
		}
		return []*onnxTensor{onnxBoolTensor(inputs[0].shape, out)}, nil
	case "Clip":
		if err := onnxNeedInputs(node, inputs, 1); err != nil {
			return nil, err
		}
		lo := float32(math.Inf(-1))
		hi := float32(math.Inf(1))
		if a, ok := node.attrs["min"]; ok && a.hasF {
			lo = a.f
		}
		if a, ok := node.attrs["max"]; ok && a.hasF {
			hi = a.f
		}
		if len(inputs) > 1 && inputs[1] != nil && len(inputs[1].asFloat()) > 0 {
			lo = inputs[1].asFloat()[0]
		}
		if len(inputs) > 2 && inputs[2] != nil && len(inputs[2].asFloat()) > 0 {
			hi = inputs[2].asFloat()[0]
		}
		return []*onnxTensor{onnxUnaryFloat(inputs[0], func(x float32) float32 {
			if x < lo {
				return lo
			}
			if x > hi {
				return hi
			}
			return x
		})}, nil
	case "Pad":
		if err := onnxNeedInputs(node, inputs, 2); err != nil {
			return nil, err
		}
		mode := "constant"
		if a, ok := node.attrs["mode"]; ok && a.s != "" {
			mode = a.s
		}
		if mode != "constant" {
			return nil, fmt.Errorf("Pad 模式 %s 未实现", mode)
		}
		var fill float32
		if len(inputs) > 2 && inputs[2] != nil && len(inputs[2].asFloat()) > 0 {
			fill = inputs[2].asFloat()[0]
		}
		out, err := onnxPad(inputs[0], inputs[1].i64, fill)
		return []*onnxTensor{out}, err
	default:
		return nil, fmt.Errorf("ONNX 算子 %s 未实现（纯 Go 运行时覆盖 BERT 家族标准算子；量化/融合算子请换标准导出模型）", node.opType)
	}
}

func onnxReshape(t *onnxTensor, target []int64, allowZero bool) (*onnxTensor, error) {
	total := int64(t.numel())
	outShape := make([]int64, len(target))
	inferAt := -1
	known := int64(1)
	for i, d := range target {
		switch {
		case d == -1:
			inferAt = i
			outShape[i] = -1
		case d == 0 && !allowZero:
			if i >= len(t.shape) {
				return nil, errors.New("Reshape 0 维超出原维度数")
			}
			outShape[i] = t.shape[i]
			known *= outShape[i]
		case d < 0:
			return nil, fmt.Errorf("Reshape 目标维 %d 无效", d)
		default:
			outShape[i] = d
			known *= d
		}
	}
	if inferAt >= 0 {
		if known == 0 || total%known != 0 {
			return nil, fmt.Errorf("Reshape 无法推断维度：%v -> %v", t.shape, target)
		}
		outShape[inferAt] = total / known
	} else if known != total {
		return nil, fmt.Errorf("Reshape 元素数不符：%v (%d) -> %v (%d)", t.shape, total, target, known)
	}
	out := t.clone()
	out.shape = outShape
	return out, nil
}

func onnxConcat(tensors []*onnxTensor, axisAttr int64) (*onnxTensor, error) {
	axis, err := onnxNormalizeAxis(axisAttr, len(tensors[0].shape))
	if err != nil {
		return nil, err
	}
	outShape := append([]int64{}, tensors[0].shape...)
	outShape[axis] = 0
	for _, tensor := range tensors {
		if len(tensor.shape) != len(outShape) {
			return nil, errors.New("Concat 输入维度数不一致")
		}
		outShape[axis] += tensor.shape[axis]
	}
	outer := 1
	for _, d := range outShape[:axis] {
		outer *= int(d)
	}
	inner := 1
	for _, d := range outShape[axis+1:] {
		inner *= int(d)
	}
	if tensors[0].dtype == onnxFloat32 {
		out := make([]float32, 0, outer*int(outShape[axis])*inner)
		for o := 0; o < outer; o++ {
			for _, tensor := range tensors {
				src := o * int(tensor.shape[axis]) * inner
				out = append(out, tensor.asFloat()[src:src+int(tensor.shape[axis])*inner]...)
			}
		}
		return onnxFloatTensor(outShape, out), nil
	}
	out := make([]int64, 0, outer*int(outShape[axis])*inner)
	for o := 0; o < outer; o++ {
		for _, tensor := range tensors {
			src := o * int(tensor.shape[axis]) * inner
			out = append(out, tensor.i64[src:src+int(tensor.shape[axis])*inner]...)
		}
	}
	return &onnxTensor{shape: outShape, dtype: tensors[0].dtype, i64: out}, nil
}

func onnxSlice(t *onnxTensor, starts, ends, axes, steps []int64) (*onnxTensor, error) {
	rank := len(t.shape)
	if len(axes) == 0 {
		axes = make([]int64, len(starts))
		for i := range axes {
			axes[i] = int64(i)
		}
	}
	type sliceSpec struct{ start, step, count int64 }
	specs := make([]sliceSpec, rank)
	outShape := append([]int64{}, t.shape...)
	for axis := range specs {
		specs[axis] = sliceSpec{start: 0, step: 1, count: t.shape[axis]}
	}
	for i, axisAttr := range axes {
		axis, err := onnxNormalizeAxis(axisAttr, rank)
		if err != nil {
			return nil, err
		}
		dim := t.shape[axis]
		step := int64(1)
		if i < len(steps) && steps[i] != 0 {
			step = steps[i]
		}
		start, end := starts[i], ends[i]
		if start < 0 {
			start += dim
		}
		if end < 0 {
			end += dim
		}
		if step > 0 {
			if start < 0 {
				start = 0
			}
			if start > dim {
				start = dim
			}
			if end < 0 {
				end = 0
			}
			if end > dim {
				end = dim
			}
		} else {
			if start < -1 {
				start = -1
			}
			if start >= dim {
				start = dim - 1
			}
			if end < -1 {
				end = -1
			}
			if end >= dim {
				end = dim - 1
			}
		}
		var count int64
		if step > 0 && end > start {
			count = (end - start + step - 1) / step
		}
		if step < 0 && start > end {
			count = (start - end - step - 1) / (-step)
		}
		specs[axis] = sliceSpec{start: start, step: step, count: count}
		outShape[axis] = count
	}
	total := 1
	for _, d := range outShape {
		total *= int(d)
	}
	inStrides := onnxStrides(t.shape)
	outStrides := onnxStrides(outShape)
	indexOf := func(idx int) int64 {
		rem := int64(idx)
		var src int64
		for axis := 0; axis < rank; axis++ {
			coord := int64(0)
			if outStrides[axis] > 0 {
				coord = rem / outStrides[axis]
				rem -= coord * outStrides[axis]
			}
			src += (specs[axis].start + coord*specs[axis].step) * inStrides[axis]
		}
		return src
	}
	if t.dtype == onnxFloat32 {
		out := make([]float32, total)
		for i := range out {
			out[i] = t.f32[indexOf(i)]
		}
		return onnxFloatTensor(outShape, out), nil
	}
	out := make([]int64, total)
	for i := range out {
		out[i] = t.i64[indexOf(i)]
	}
	return &onnxTensor{shape: outShape, dtype: t.dtype, i64: out}, nil
}

func onnxTile(t *onnxTensor, repeats []int64) (*onnxTensor, error) {
	rank := len(t.shape)
	if len(repeats) < rank {
		padded := make([]int64, rank)
		for i := range padded {
			padded[i] = 1
		}
		copy(padded[rank-len(repeats):], repeats)
		repeats = padded
	}
	outShape := make([]int64, rank)
	for i := range outShape {
		outShape[i] = t.shape[i] * repeats[i]
	}
	total := 1
	for _, d := range outShape {
		total *= int(d)
	}
	inStrides := onnxStrides(t.shape)
	outStrides := onnxStrides(outShape)
	indexOf := func(idx int) int64 {
		rem := int64(idx)
		var src int64
		for axis := 0; axis < rank; axis++ {
			coord := int64(0)
			if outStrides[axis] > 0 {
				coord = rem / outStrides[axis]
				rem -= coord * outStrides[axis]
			}
			if t.shape[axis] > 0 {
				src += (coord % t.shape[axis]) * inStrides[axis]
			}
		}
		return src
	}
	if t.dtype == onnxFloat32 {
		out := make([]float32, total)
		for i := range out {
			out[i] = t.f32[indexOf(i)]
		}
		return onnxFloatTensor(outShape, out), nil
	}
	out := make([]int64, total)
	for i := range out {
		out[i] = t.i64[indexOf(i)]
	}
	return &onnxTensor{shape: outShape, dtype: t.dtype, i64: out}, nil
}

func onnxPad(t *onnxTensor, pads []int64, fill float32) (*onnxTensor, error) {
	rank := len(t.shape)
	if len(pads) != 2*rank {
		return nil, fmt.Errorf("Pad pads 长度 %d 与维度数 %d 不符", len(pads), rank)
	}
	outShape := make([]int64, rank)
	for i := range outShape {
		outShape[i] = t.shape[i] + pads[i] + pads[i+rank]
	}
	total := 1
	for _, d := range outShape {
		total *= int(d)
	}
	inStrides := onnxStrides(t.shape)
	outStrides := onnxStrides(outShape)
	srcIndex := func(idx int) (int64, bool) {
		rem := int64(idx)
		var src int64
		for axis := 0; axis < rank; axis++ {
			coord := int64(0)
			if outStrides[axis] > 0 {
				coord = rem / outStrides[axis]
				rem -= coord * outStrides[axis]
			}
			inner := coord - pads[axis]
			if inner < 0 || inner >= t.shape[axis] {
				return 0, false
			}
			src += inner * inStrides[axis]
		}
		return src, true
	}
	if t.dtype == onnxFloat32 {
		out := make([]float32, total)
		for i := range out {
			if src, ok := srcIndex(i); ok {
				out[i] = t.f32[src]
			} else {
				out[i] = fill
			}
		}
		return onnxFloatTensor(outShape, out), nil
	}
	out := make([]int64, total)
	for i := range out {
		if src, ok := srcIndex(i); ok {
			out[i] = t.i64[src]
		} else {
			out[i] = int64(fill)
		}
	}
	return &onnxTensor{shape: outShape, dtype: t.dtype, i64: out}, nil
}

func onnxCast(t *onnxTensor, to onnxDType) *onnxTensor {
	switch to {
	case onnxFloat32, onnxFloat64, onnxFloat16, onnxBFloat:
		return onnxFloatTensor(t.shape, append([]float32{}, t.asFloat()...))
	case onnxBool:
		out := make([]int64, t.numel())
		if t.dtype == onnxFloat32 {
			for i, v := range t.f32 {
				if v != 0 {
					out[i] = 1
				}
			}
		} else {
			for i, v := range t.i64 {
				if v != 0 {
					out[i] = 1
				}
			}
		}
		return onnxBoolTensor(t.shape, out)
	default:
		out := make([]int64, t.numel())
		if t.dtype == onnxFloat32 {
			for i, v := range t.f32 {
				out[i] = int64(v)
			}
		} else {
			copy(out, t.i64)
		}
		return &onnxTensor{shape: append([]int64{}, t.shape...), dtype: to, i64: out}
	}
}

func onnxSoftmax(t *onnxTensor, axis int) *onnxTensor {
	af := t.asFloat()
	out := make([]float32, len(af))
	outer := 1
	for _, d := range t.shape[:axis] {
		outer *= int(d)
	}
	inner := 1
	for _, d := range t.shape[axis+1:] {
		inner *= int(d)
	}
	size := int(t.shape[axis])
	for o := 0; o < outer; o++ {
		for i := 0; i < inner; i++ {
			base := o*size*inner + i
			maxValue := float32(math.Inf(-1))
			for s := 0; s < size; s++ {
				if v := af[base+s*inner]; v > maxValue {
					maxValue = v
				}
			}
			var sum float32
			for s := 0; s < size; s++ {
				e := float32(math.Exp(float64(af[base+s*inner] - maxValue)))
				out[base+s*inner] = e
				sum += e
			}
			if sum > 0 {
				for s := 0; s < size; s++ {
					out[base+s*inner] /= sum
				}
			}
		}
	}
	return onnxFloatTensor(t.shape, out)
}

func onnxLayerNorm(x, scale, bias *onnxTensor, axisAttr int64, epsilon float32, outputCount int) ([]*onnxTensor, error) {
	axis, err := onnxNormalizeAxis(axisAttr, len(x.shape))
	if err != nil {
		return nil, err
	}
	outer := 1
	for _, d := range x.shape[:axis] {
		outer *= int(d)
	}
	inner := 1
	for _, d := range x.shape[axis:] {
		inner *= int(d)
	}
	xf := x.asFloat()
	scaleF := scale.asFloat()
	var biasF []float32
	if bias != nil {
		biasF = bias.asFloat()
	}
	out := make([]float32, len(xf))
	means := make([]float32, outer)
	invStds := make([]float32, outer)
	for o := 0; o < outer; o++ {
		base := o * inner
		var mean float32
		for i := 0; i < inner; i++ {
			mean += xf[base+i]
		}
		mean /= float32(inner)
		var variance float32
		for i := 0; i < inner; i++ {
			d := xf[base+i] - mean
			variance += d * d
		}
		variance /= float32(inner)
		invStd := float32(1 / math.Sqrt(float64(variance+epsilon)))
		means[o] = mean
		invStds[o] = invStd
		for i := 0; i < inner; i++ {
			normalized := (xf[base+i] - mean) * invStd
			value := normalized * scaleF[i%len(scaleF)]
			if biasF != nil {
				value += biasF[i%len(biasF)]
			}
			out[base+i] = value
		}
	}
	outs := []*onnxTensor{onnxFloatTensor(x.shape, out)}
	if outputCount > 1 {
		meanShape := append(append([]int64{}, x.shape[:axis]...), 1)
		for len(meanShape) < len(x.shape) {
			meanShape = append(meanShape, 1)
		}
		outs = append(outs, onnxFloatTensor(meanShape, means))
	}
	if outputCount > 2 {
		meanShape := append(append([]int64{}, x.shape[:axis]...), 1)
		for len(meanShape) < len(x.shape) {
			meanShape = append(meanShape, 1)
		}
		outs = append(outs, onnxFloatTensor(meanShape, invStds))
	}
	return outs, nil
}

func onnxReduce(t *onnxTensor, axes []int64, keepDims bool, op string) (*onnxTensor, error) {
	rank := len(t.shape)
	reduce := map[int]bool{}
	if len(axes) == 0 {
		for i := 0; i < rank; i++ {
			reduce[i] = true
		}
	} else {
		for _, axisAttr := range axes {
			axis, err := onnxNormalizeAxis(axisAttr, rank)
			if err != nil {
				return nil, err
			}
			reduce[axis] = true
		}
	}
	var outShape []int64
	for i, d := range t.shape {
		if reduce[i] {
			if keepDims {
				outShape = append(outShape, 1)
			}
		} else {
			outShape = append(outShape, d)
		}
	}
	// 输出位置映射：把输入坐标投影到保留轴。
	keptStrides := make([]int64, rank)
	{
		var keptShape []int64
		for i, d := range t.shape {
			if !reduce[i] {
				keptShape = append(keptShape, d)
			}
		}
		strides := onnxStrides(keptShape)
		keptIndex := 0
		for i := 0; i < rank; i++ {
			if !reduce[i] {
				keptStrides[i] = strides[keptIndex]
				keptIndex++
			}
		}
	}
	total := 1
	for _, d := range outShape {
		total *= int(d)
	}
	if len(outShape) == 0 {
		total = 1
	}
	count := 1
	for i, d := range t.shape {
		if reduce[i] {
			count *= int(d)
		}
	}
	inStrides := onnxStrides(t.shape)
	af := t.asFloat()
	out := make([]float32, total)
	if op == "ReduceMax" {
		for i := range out {
			out[i] = float32(math.Inf(-1))
		}
	}
	if op == "ReduceMin" {
		for i := range out {
			out[i] = float32(math.Inf(1))
		}
	}
	for idx, value := range af {
		rem := int64(idx)
		var pos int64
		for axis := 0; axis < rank; axis++ {
			coord := int64(0)
			if inStrides[axis] > 0 {
				coord = rem / inStrides[axis]
				rem -= coord * inStrides[axis]
			}
			pos += coord * keptStrides[axis]
		}
		switch op {
		case "ReduceMax":
			if value > out[pos] {
				out[pos] = value
			}
		case "ReduceMin":
			if value < out[pos] {
				out[pos] = value
			}
		default:
			out[pos] += value
		}
	}
	if op == "ReduceMean" && count > 0 {
		for i := range out {
			out[i] /= float32(count)
		}
	}
	// 整数输入的 ReduceSum 保持整数类型（Shape 计算链常用）。
	if t.dtype != onnxFloat32 && op == "ReduceSum" {
		intOut := make([]int64, total)
		for idx, value := range t.i64 {
			rem := int64(idx)
			var pos int64
			for axis := 0; axis < rank; axis++ {
				coord := int64(0)
				if inStrides[axis] > 0 {
					coord = rem / inStrides[axis]
					rem -= coord * inStrides[axis]
				}
				pos += coord * keptStrides[axis]
			}
			intOut[pos] += value
		}
		return &onnxTensor{shape: outShape, dtype: t.dtype, i64: intOut}, nil
	}
	return onnxFloatTensor(outShape, out), nil
}

// onnxSortedKeys 仅供测试/诊断列出图算子集合。
func onnxSortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
