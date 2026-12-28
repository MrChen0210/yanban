package main

// Go 重写四个小工具（B 类余部）：
//
//   - crates/yanban-core/src/bin/agency_convert.rs（专家包转换工具）
//     依赖的 expert_catalog::convert_agency_markdown /
//     import_agency_directory 与 experts::Expert::validate / scalar 子集
//     一并移植（agencyConvert* 前缀），JSON 形状与 serde 一致。
//   - crates/yanban-core/src/bin/yanban-device.rs（Noise 配对测试客户端）
//     pair/call 直接走已移植的 pairingDevice* 客户端函数。
//   - apps/yanban-cli/src/main.rs（CLI 原型 status/experts/skills/
//     connectors/demo）命令面与输出格式对齐；数据来源差异见 cliProto*
//     注释（专家用 Go 产品目录、技能只含 Rust 基础表 10 项、
//     builtin_packs 的 pack_skills/research_experts 属另一组未含）。
//   - crates/yanban-core/build.rs（专家数据打包 + version.json 校验）
//     等价路径如实标注：Rust 版构建期把 experts.json gzip(best) 进
//     OUT_DIR 并 include_bytes 懒解压（8 MiB 上限）；Go 产品当前专家走
//     远程下载缓存（wails_expert_remote.go），未把 4.9 MiB 专家包 embed
//     进桌面二进制（避免数据双份漂移与体积膨胀，装配与否待定版）。
//     本文件提供与 build.rs 等价的打包/解包/校验函数与
//     yanban-expert-pack 子命令，embed 装配时可直接 go:embed 其产物。
//     version 部分：Go 侧版本单一来源已是 version.txt embed
//     （wails_version.go），这里补 version.json 解析与一致性校验。
//
// 桌面子命令入口（wails_main.go GUI 启动前分发，与 yanban-patch 同惯例）：
// yanban agency_convert / yanban-device / yanban-cli / yanban-expert-pack。

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// agency_convert（+ expert_catalog / experts 子集）
// ---------------------------------------------------------------------------

const agencyConvertURL = "https://github.com/MrChen0210/agency-agents-zh"
const agencyConvertMaxFileBytes = 64 * 1024

var agencyConvertDepartments = [][2]string{
	{"academic", "学术"}, {"company", "企业"}, {"design", "设计"},
	{"engineering", "工程"}, {"finance", "财务"}, {"game-development", "游戏开发"},
	{"gis", "地理信息"}, {"healthcare", "医疗健康"}, {"hr", "人力资源"},
	{"legal", "法律"}, {"marketing", "营销"}, {"paid-media", "付费媒体"},
	{"product", "产品"}, {"project-management", "项目管理"}, {"research", "研究"},
	{"sales", "销售"}, {"security", "安全"}, {"spatial-computing", "空间计算"},
	{"specialized", "专项"}, {"supply-chain", "供应链"}, {"support", "支持"},
	{"testing", "测试"},
}

func agencyConvertDepartmentName(id string) string {
	if id == "builtin" {
		return "研伴内置"
	}
	if id == "" || id == "custom" {
		return "我的专家"
	}
	for _, dept := range agencyConvertDepartments {
		if dept[0] == id {
			return dept[1]
		}
	}
	return id
}

// agencyExpert 对齐 experts::Expert 的 JSON 形状。
type agencyExpert struct {
	ID                string              `json:"id"`
	Name              string              `json:"name"`
	Description       string              `json:"description"`
	SystemPrompt      string              `json:"system_prompt"`
	DefaultSkills     []string            `json:"default_skills"`
	DefaultConnectors []string            `json:"default_connectors"`
	ExampleQuestions  []string            `json:"example_questions"`
	Tags              []string            `json:"tags"`
	Version           string              `json:"version"`
	Builtin           bool                `json:"builtin"`
	Emoji             string              `json:"emoji"`
	Color             string              `json:"color"`
	Department        string              `json:"department"`
	Source            *agencyExpertSource `json:"source,omitempty"`
}

type agencyExpertSource struct {
	Package       string `json:"package"`
	URL           string `json:"url"`
	Revision      string `json:"revision"`
	Path          string `json:"path"`
	LicenseNotice string `json:"license_notice"`
}

// agencyPackage 对齐 expert_catalog::AgencyPackage。
type agencyPackage struct {
	SchemaVersion uint32         `json:"schema_version"`
	Revision      string         `json:"revision"`
	Experts       []agencyExpert `json:"experts"`
}

type agencyImportEntry struct {
	Path                    string   `json:"path"`
	ID                      string   `json:"id"`
	Department              string   `json:"department"`
	SourceSHA256            string   `json:"source_sha256"`
	PromptSHA256            string   `json:"prompt_sha256"`
	PromptBytes             int      `json:"prompt_bytes"`
	IgnoredCapabilityFields []string `json:"ignored_capability_fields"`
}

type agencyImportReport struct {
	ScannedMarkdown  int                 `json:"scanned_markdown"`
	CandidateExperts int                 `json:"candidate_experts"`
	Imported         int                 `json:"imported"`
	Duplicates       []string            `json:"duplicates"`
	Rejected         [][2]string         `json:"rejected"`
	Departments      map[string]int      `json:"departments"`
	Entries          []agencyImportEntry `json:"entries"`
}

func agencyConvertSHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// agencyConvertScalar 对齐 experts::scalar。
func agencyConvertScalar(value string) (string, error) {
	if strings.HasPrefix(value, "\"") {
		var decoded string
		if err := json.Unmarshal([]byte(value), &decoded); err != nil {
			return "", errors.New("frontmatter 引号字符串无效")
		}
		return decoded, nil
	}
	if len(value) >= 2 && strings.HasPrefix(value, "'") && strings.HasSuffix(value, "'") {
		return strings.ReplaceAll(value[1:len(value)-1], "''", "'"), nil
	}
	if value == "" || strings.ContainsRune("!&*{[|>", rune(value[0])) {
		return "", errors.New("frontmatter 不支持 YAML 标签、锚点或复杂值")
	}
	return value, nil
}

// agencyExpertValidate 对齐 Expert::validate。默认技能/连接器已知集用
// cliProto 基础表（agency 专家两者皆空，校验恒真；pack_skills 未含，
// 见文件头标注）。
func agencyExpertValidate(e *agencyExpert) error {
	validID := len(e.ID) >= 1 && len(e.ID) <= 80
	for i := 0; i < len(e.ID) && validID; i++ {
		b := e.ID[i]
		validID = b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-'
	}
	if !validID {
		return errors.New("专家 id 需为 1–80 位小写字母、数字或短横线")
	}
	for _, field := range []struct {
		name  string
		value string
		max   int
	}{
		{"名称", e.Name, 160}, {"描述", e.Description, 2048},
		{"系统提示", e.SystemPrompt, 48 * 1024},
	} {
		bad := strings.TrimSpace(field.value) == "" || len(field.value) > field.max
		for _, r := range field.value {
			if unicode.IsControl(r) && r != '\n' && r != '\t' && r != '\r' {
				bad = true
			}
		}
		if bad {
			return fmt.Errorf("专家%s为空、过长或含非法控制字符（上限 %d 字节）", field.name, field.max)
		}
	}
	if _, err := updateProtocolParseVersion(e.Version); err != nil {
		return errors.New("专家版本需为语义化版本，如 1.0.0")
	}
	for _, list := range []struct {
		label  string
		values []string
		maxLen int
	}{
		{"标签", e.Tags, 80}, {"示例问题", e.ExampleQuestions, 1024},
		{"默认技能", e.DefaultSkills, 80}, {"默认连接器", e.DefaultConnectors, 80},
	} {
		seen := map[string]bool{}
		bad := len(list.values) > 12
		for _, value := range list.values {
			if strings.TrimSpace(value) == "" || len(value) > list.maxLen || seen[value] {
				bad = true
			}
			for _, r := range value {
				if unicode.IsControl(r) {
					bad = true
				}
			}
			seen[value] = true
		}
		if bad {
			return fmt.Errorf("%s最多 12 项，不得为空、重复、过长或含控制字符", list.label)
		}
	}
	for _, id := range e.DefaultSkills {
		if !cliProtoKnownSkill(id) {
			return errors.New("专家包含未知默认技能")
		}
	}
	for _, id := range e.DefaultConnectors {
		if id != "github" && id != "filesystem" {
			return errors.New("专家包含未知默认连接器")
		}
	}
	colorOK := true
	for i := 0; i < len(e.Color); i++ {
		b := e.Color[i]
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '#' || b == '-') {
			colorOK = false
		}
	}
	deptOK := true
	for i := 0; i < len(e.Department); i++ {
		b := e.Department[i]
		if !(b >= 'a' && b <= 'z' || b == '-') {
			deptOK = false
		}
	}
	emojiControl := false
	for _, r := range e.Emoji {
		if unicode.IsControl(r) {
			emojiControl = true
		}
	}
	if len(e.Emoji) > 64 || emojiControl || len(e.Color) > 40 || !colorOK ||
		len(e.Department) > 80 || !deptOK {
		return errors.New("专家头像、颜色或部门格式无效")
	}
	if e.Source != nil {
		for _, value := range []string{e.Source.Package, e.Source.URL,
			e.Source.Revision, e.Source.Path, e.Source.LicenseNotice} {
			bad := value == "" || len(value) > 4096
			for _, r := range value {
				if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
					bad = true
				}
			}
			if bad {
				return errors.New("专家来源或许可证无效")
			}
		}
	}
	return nil
}

// agencyConvertMarkdown 对齐 convert_agency_markdown。licenseNotice 对应
// Rust 编译期 include_str 的 LICENSE 全文，调用方从源目录读入。
func agencyConvertMarkdown(relative string, data []byte, revision, licenseNotice string) (agencyExpert, error) {
	if len(data) > agencyConvertMaxFileBytes {
		return agencyExpert{}, errors.New("源文件超过64KiB")
	}
	if !utf8.Valid(data) {
		return agencyExpert{}, errors.New("源文件不是UTF-8")
	}
	text := strings.TrimPrefix(string(data), "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return agencyExpert{}, errors.New("源frontmatter不完整")
	}
	header, body, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return agencyExpert{}, errors.New("源frontmatter不完整")
	}
	parts := strings.Split(relative, "/")
	pathOK := len(parts) >= 2 && strings.HasSuffix(relative, ".md")
	for _, part := range parts {
		if part == ".." || part == "" {
			pathOK = false
		}
	}
	if !pathOK {
		return agencyExpert{}, errors.New("源文件相对路径无效")
	}
	department := parts[0]
	knownDept := false
	for _, dept := range agencyConvertDepartments {
		if dept[0] == department {
			knownDept = true
		}
	}
	if !knownDept {
		return agencyExpert{}, errors.New("未知部门")
	}
	fields := map[string]string{}
	nested := false
	for _, line := range strings.Split(header, "\n") {
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(line) > 0 && unicode.IsSpace(rune(line[0])) {
			if nested {
				continue
			}
			return agencyExpert{}, errors.New("非预期嵌套字段")
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			return agencyExpert{}, errors.New("源字段格式错误")
		}
		allowed := false
		for _, name := range []string{"name", "description", "emoji", "color", "tools", "services"} {
			if key == name {
				allowed = true
			}
		}
		if !allowed {
			return agencyExpert{}, fmt.Errorf("未知源字段：%s", key)
		}
		if _, exists := fields[key]; exists {
			return agencyExpert{}, errors.New("重复源字段")
		}
		nested = key == "services"
		fields[key] = strings.TrimSpace(value)
	}
	get := func(key string) (string, error) {
		value, ok := fields[key]
		if !ok {
			return "", fmt.Errorf("缺少源字段：%s", key)
		}
		return agencyConvertScalar(value)
	}
	name, err := get("name")
	if err != nil {
		return agencyExpert{}, err
	}
	description, err := get("description")
	if err != nil {
		return agencyExpert{}, err
	}
	emoji, err := get("emoji")
	if err != nil {
		return agencyExpert{}, err
	}
	color, err := get("color")
	if err != nil {
		return agencyExpert{}, err
	}
	digest := agencyConvertSHA256Hex([]byte(relative))
	expert := agencyExpert{
		ID:                fmt.Sprintf("agency-%s-%s", department, digest[:20]),
		Name:              name,
		Description:       description,
		SystemPrompt:      strings.TrimSpace(body),
		DefaultSkills:     []string{},
		DefaultConnectors: []string{},
		ExampleQuestions: []string{
			fmt.Sprintf("请以%s的职责，先询问完成任务必需的信息，再给出一份简短工作提纲。", name),
		},
		Tags:       []string{agencyConvertDepartmentName(department)},
		Version:    "1.0.0",
		Builtin:    true,
		Emoji:      emoji,
		Color:      color,
		Department: department,
		Source: &agencyExpertSource{
			Package:       "agency-agents-zh",
			URL:           agencyConvertURL,
			Revision:      revision,
			Path:          relative,
			LicenseNotice: licenseNotice,
		},
	}
	if err := agencyExpertValidate(&expert); err != nil {
		return agencyExpert{}, err
	}
	return expert, nil
}

// agencyImportDirectory 对齐 import_agency_directory。
func agencyImportDirectory(root, revision, licenseNotice string, known map[string]bool) ([]agencyExpert, agencyImportReport, error) {
	var paths []string
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return errors.New("无法枚举专家源目录")
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			info, err := os.Lstat(path)
			if err != nil {
				return errors.New("源元数据不可读")
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return errors.New("源目录不允许符号链接")
			}
			if info.IsDir() {
				if err := walk(path); err != nil {
					return err
				}
			} else if strings.HasSuffix(entry.Name(), ".md") {
				paths = append(paths, path)
			}
		}
		return nil
	}
	if err := walk(root); err != nil {
		return nil, agencyImportReport{}, err
	}
	sort.Strings(paths)
	report := agencyImportReport{
		Duplicates:  []string{},
		Rejected:    [][2]string{},
		Departments: map[string]int{},
		Entries:     []agencyImportEntry{},
	}
	var experts []agencyExpert
	for _, path := range paths {
		report.ScannedMarkdown++
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return nil, agencyImportReport{}, errors.New("源路径越界")
		}
		rel = filepath.ToSlash(rel)
		inDept := false
		for _, dept := range agencyConvertDepartments {
			if strings.HasPrefix(rel, dept[0]+"/") {
				inDept = true
			}
		}
		if !inDept {
			continue
		}
		report.CandidateExperts++
		expert, data, parseErr := func() (agencyExpert, []byte, error) {
			info, err := os.Stat(path)
			if err != nil {
				return agencyExpert{}, nil, errors.New("读取源元数据失败")
			}
			if info.Size() > agencyConvertMaxFileBytes {
				return agencyExpert{}, nil, errors.New("源文件超过64KiB")
			}
			file, err := os.Open(path)
			if err != nil {
				return agencyExpert{}, nil, errors.New("打开源文件失败")
			}
			defer file.Close()
			data, err := io.ReadAll(io.LimitReader(file, agencyConvertMaxFileBytes+1))
			if err != nil {
				return agencyExpert{}, nil, errors.New("读取源文件失败")
			}
			expert, err := agencyConvertMarkdown(rel, data, revision, licenseNotice)
			return expert, data, err
		}()
		if parseErr != nil {
			report.Rejected = append(report.Rejected, [2]string{rel, parseErr.Error()})
			continue
		}
		if known[expert.ID] {
			report.Duplicates = append(report.Duplicates, rel)
			continue
		}
		known[expert.ID] = true
		report.Departments[expert.Department]++
		header := ""
		if segments := strings.Split(string(data), "---"); len(segments) > 1 {
			header = segments[1]
		}
		ignored := []string{}
		for _, key := range []string{"tools", "services"} {
			for _, line := range strings.Split(header, "\n") {
				if strings.HasPrefix(line, key+":") {
					ignored = append(ignored, key)
					break
				}
			}
		}
		report.Entries = append(report.Entries, agencyImportEntry{
			Path:                    rel,
			ID:                      expert.ID,
			Department:              expert.Department,
			SourceSHA256:            agencyConvertSHA256Hex(data),
			PromptSHA256:            agencyConvertSHA256Hex([]byte(expert.SystemPrompt)),
			PromptBytes:             len(expert.SystemPrompt),
			IgnoredCapabilityFields: ignored,
		})
		experts = append(experts, expert)
	}
	report.Imported = len(experts)
	return experts, report, nil
}

// runAgencyConvertCLI 是 Rust agency_convert 的 Go 入口：
// agency_convert SOURCE REVISION PACKAGE_DIR EVIDENCE_DIR。
// Rust main 返回 Result：错误打到 stderr 并以 1 退出（Debug 格式差异
// 不对齐，只对齐文案与退出码）。
func runAgencyConvertCLI(args []string) int {
	if err := agencyConvertRun(args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func agencyConvertRun(args []string, stdout io.Writer) error {
	if len(args) != 4 {
		return errors.New("usage: agency_convert SOURCE REVISION PACKAGE_DIR EVIDENCE_DIR")
	}
	source, revision, dest, evidence := args[0], args[1], args[2], args[3]
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(evidence, 0o755); err != nil {
		return err
	}
	licenseRaw, err := os.ReadFile(filepath.Join(source, "LICENSE"))
	if err != nil {
		return err
	}
	licenseNotice := string(licenseRaw)
	known := map[string]bool{}
	experts, report, err := agencyImportDirectory(source, revision, licenseNotice, known)
	if err != nil {
		return err
	}
	writePretty := func(path string, value any) error {
		// serde_json::to_vec_pretty 不转义 <>&，Go 默认转义，故关掉。
		var buf bytes.Buffer
		encoder := json.NewEncoder(&buf)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(value); err != nil {
			return err
		}
		return os.WriteFile(path, bytes.TrimRight(buf.Bytes(), "\n"), 0o644)
	}
	if err := writePretty(filepath.Join(evidence, "import-report.json"), report); err != nil {
		return err
	}
	_, repeat, err := agencyImportDirectory(source, revision, licenseNotice, known)
	if err != nil {
		return err
	}
	if err := writePretty(filepath.Join(evidence, "dedup-report.json"), repeat); err != nil {
		return err
	}
	base := "---\nname: 验证员\ndescription: 数据验证\nemoji: 🧪\ncolor: blue\n---\n固定系统提示"
	invalid := []struct{ name, text string }{
		{"unknown", strings.Replace(base, "name:", "execute:", 1)},
		{"yaml-tag", strings.Replace(base, "name: 验证员", "name: !run bad", 1)},
		{"missing", strings.Replace(base, "emoji: 🧪\n", "", 1)},
		{"oversize", strings.Repeat("x", 65537)},
		{"bad-path", base},
	}
	type invalidCheck struct {
		Case     string  `json:"case"`
		Rejected bool    `json:"rejected"`
		Error    *string `json:"error"`
	}
	checks := []invalidCheck{}
	for _, item := range invalid {
		rel := "engineering/fixture.md"
		if item.name == "bad-path" {
			rel = "../engineering/x.md"
		}
		_, convertErr := agencyConvertMarkdown(rel, []byte(item.text), revision, licenseNotice)
		check := invalidCheck{Case: item.name, Rejected: convertErr != nil}
		if convertErr != nil {
			message := convertErr.Error()
			check.Error = &message
		}
		checks = append(checks, check)
	}
	for _, check := range checks {
		if !check.Rejected {
			return errors.New("非法输入未拒绝")
		}
	}
	if err := writePretty(filepath.Join(evidence, "invalid-report.json"), checks); err != nil {
		return err
	}
	if len(experts) != 328 || len(report.Departments) != 22 ||
		len(report.Rejected) != 0 || len(repeat.Duplicates) != 328 {
		return errors.New("源计数或校验不符合固定包预期；详见报告")
	}
	if err := writePretty(filepath.Join(dest, "experts.json"), agencyPackage{
		SchemaVersion: 1, Revision: revision, Experts: experts,
	}); err != nil {
		return err
	}
	if err := releaseToolCopyFile(filepath.Join(source, "LICENSE"),
		filepath.Join(dest, "LICENSE")); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "%d experts, %d departments; repeat skipped %d, invalid rejected %d\n",
		report.Imported, len(report.Departments), len(repeat.Duplicates), len(checks))
	return nil
}

// ---------------------------------------------------------------------------
// yanban-device（Noise 配对测试客户端）
// ---------------------------------------------------------------------------

func deviceToolArgMap(args []string) map[string]string {
	result := map[string]string{}
	for index := 0; index < len(args); {
		if strings.HasPrefix(args[index], "--") {
			key := strings.TrimLeft(args[index], "-")
			if index+1 < len(args) {
				result[key] = args[index+1]
				index += 2
				continue
			}
		}
		index++
	}
	return result
}

// runDeviceToolCLI 是 Rust yanban-device 的 Go 入口：成功打印一行 JSON，
// 失败 stderr 打印 {"error":...} 并以 1 退出。
func runDeviceToolCLI(args []string) int {
	return deviceToolRun(args, os.Stdout, os.Stderr)
}

func deviceToolRun(args []string, stdout, stderr io.Writer) int {
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	options := deviceToolArgMap(args)
	port := uint16(3475)
	if parsed, err := strconv.ParseUint(options["port"], 10, 16); err == nil {
		port = uint16(parsed)
	}
	relay, hasRelay := options["relay"]
	var result any
	var err error
	switch command {
	case "pair":
		code := options["code"]
		name := options["name"]
		if name == "" {
			name = "测试设备"
		}
		kind := options["kind"]
		if kind == "" {
			kind = "phone"
		}
		platform := options["platform"]
		if hasRelay {
			result, err = pairingDevicePairRelay(relay, code, name, kind, platform)
		} else {
			result, err = pairingDevicePairLocal(port, code, name, kind, platform)
		}
	case "call":
		key := options["key"]
		method := options["method"]
		if method == "" {
			method = "device_status"
		}
		arguments := map[string]any{}
		if raw, ok := options["args"]; ok {
			_ = json.Unmarshal([]byte(raw), &arguments)
			if arguments == nil {
				arguments = map[string]any{}
			}
		}
		if hasRelay {
			result, err = pairingDeviceCallRelay(relay, key, method, arguments)
		} else {
			result, err = pairingDeviceCallLocal(port, key, method, arguments)
		}
	default:
		err = errors.New("用法：yanban-device pair (--port <端口> | --relay <中继>) --code <配对码> --name <名称> --kind <类型> --platform <平台> | call (--port <端口> | --relay <中继>) --key <长期凭据> --method <方法> [--args JSON]")
	}
	if err != nil {
		raw, _ := json.Marshal(map[string]string{"error": err.Error()})
		fmt.Fprintln(stderr, string(raw))
		return 1
	}
	raw, _ := json.Marshal(result)
	fmt.Fprintln(stdout, string(raw))
	return 0
}

// ---------------------------------------------------------------------------
// yanban-cli 原型
// ---------------------------------------------------------------------------

// cliProtoMaxDispatchDepth 对齐 agent::MAX_DISPATCH_DEPTH。
const cliProtoMaxDispatchDepth = 2

// cliProtoChannels 对齐 lib.rs provider_channels（DEFAULT_MODEL=gpt-6.3-astra）。
var cliProtoChannels = []struct{ ID, Name, BaseURL, DefaultModel string }{
	{"xingchi", "星驰 API（直连）", "https://api.xingchiapi.com/v1", "gpt-6.3-astra"},
	{"magpie", "Magpie 网关", "http://127.0.0.1:3425/v1", ""},
}

// cliProtoSkills 是 Rust skills.rs 基础表 10 项（id/name/description，
// version 均为 1.0.0）；builtin_packs::pack_skills 属另一组，未含。
var cliProtoSkills = []struct{ ID, Name, Description string }{
	{"code-review", "代码审查", "交付前自检与审查"},
	{"deep-research", "深度调研", "多来源检索与引用"},
	{"writing", "写作编辑", "结构、表达与文稿修订"},
	{"translation", "翻译校对", "忠实翻译与术语统一"},
	{"data-analysis", "数据分析", "数据清洗、计算与解释"},
	{"literature", "文献整理", "论文阅读、证据表与引用核查"},
	{"document-processing", "文档处理", "文档提取、整理与转换方案"},
	{"meeting-notes", "会议纪要", "结论、行动项与负责人"},
	{"test-design", "测试设计", "正常、异常与边界用例"},
	{"planning", "任务规划", "目标拆解、依赖与验收"},
}

func cliProtoKnownSkill(id string) bool {
	for _, skill := range cliProtoSkills {
		if skill.ID == id {
			return true
		}
	}
	return false
}

// cliProtoConnectors 对齐 lib.rs builtin_connectors（状态如实未配置）。
var cliProtoConnectors = []struct{ ID, Name, Kind, Status string }{
	{"github", "GitHub", "mcp-http", "Unconfigured"},
	{"filesystem", "本地文件", "mcp-stdio", "Unconfigured"},
}

// runCLIProto 是 Rust yanban-cli 原型的 Go 入口。专家列表用 Go 产品目录
// builtinExperts（与 Rust builtin_experts 的 13 项原型表不同，属产品
// 定版目录）；demo 复刻 AgentScheduler 无限并发语义的输出。
func runCLIProto(args []string) int {
	cliProtoRun(args, os.Stdout)
	return 0
}

func cliProtoRun(args []string, stdout io.Writer) {
	version := currentVersion()
	command := ""
	if len(args) > 0 {
		command = args[0]
	}
	switch command {
	case "--version", "-V", "version":
		fmt.Fprintf(stdout, "研伴 %s\n", version)
	case "status":
		fmt.Fprintf(stdout, "研伴 %s（Rust 核心原型）\n", version)
		for _, channel := range cliProtoChannels {
			fmt.Fprintf(stdout, "通道 %s %s %s model=%s\n",
				channel.ID, channel.Name, channel.BaseURL, channel.DefaultModel)
		}
		fmt.Fprintf(stdout, "多Agent并发：不限，不排队；派发深度上限 %d\n", cliProtoMaxDispatchDepth)
	case "experts":
		for _, expert := range builtinExperts {
			fmt.Fprintf(stdout, "%s  %s  %s\n", expert.ID, expert.Name, expert.Description)
		}
	case "skills":
		for _, skill := range cliProtoSkills {
			fmt.Fprintf(stdout, "%s  %s  %s  version=%s\n",
				skill.ID, skill.Name, skill.Description, "1.0.0")
		}
	case "connectors":
		for _, connector := range cliProtoConnectors {
			fmt.Fprintf(stdout, "%s  %s  %s  %s\n",
				connector.ID, connector.Name, connector.Kind, connector.Status)
		}
	case "demo":
		// Mirrors the desktop scheduler: every submission runs immediately.
		type task struct {
			id      uint64
			running bool
		}
		var tasks []task
		for i := uint64(1); i <= 5; i++ {
			tasks = append(tasks, task{id: i, running: true})
		}
		counts := func() (running, queued int) {
			for _, item := range tasks {
				if item.running {
					running++
				}
			}
			return running, 0
		}
		for _, item := range tasks {
			fmt.Fprintf(stdout, "#%d parent=None depth=0 state=运行中 channel=xingchi model=gpt-6.3-astra\n", item.id)
		}
		running, queued := counts()
		fmt.Fprintf(stdout, "running=%d queued=%d (unlimited)\n", running, queued)
		if len(tasks) > 0 {
			tasks[0].running = false
			running, queued = counts()
			fmt.Fprintf(stdout, "after #%d done: running=%d queued=%d\n", tasks[0].id, running, queued)
		}
	default:
		fmt.Fprintf(stdout, "研伴 %s — 简约多Agent工作台（原型）\n", version)
		fmt.Fprintln(stdout, "用法: yanban <version|status|experts|skills|connectors|demo>")
	}
}

// ---------------------------------------------------------------------------
// build.rs 等价：专家包 gzip 打包/懒解包 + version.json 校验
// ---------------------------------------------------------------------------

// expertPackGzip 对齐 build.rs：experts.json 以 gzip best 压缩打包。
func expertPackGzip(expertsJSON []byte) ([]byte, error) {
	var buf bytes.Buffer
	writer, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := writer.Write(expertsJSON); err != nil {
		return nil, err
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// expertPackLoad 对齐 expert_catalog::agency_package 的懒解包：
// gzip 解压、8 MiB 上限、JSON 解析为 AgencyPackage。
func expertPackLoad(gzipped []byte) (agencyPackage, error) {
	reader, err := gzip.NewReader(bytes.NewReader(gzipped))
	if err != nil {
		return agencyPackage{}, errors.New("validated compressed agency package")
	}
	defer reader.Close()
	raw, err := io.ReadAll(io.LimitReader(reader, 8*1024*1024))
	if err != nil {
		return agencyPackage{}, errors.New("validated compressed agency package")
	}
	var pack agencyPackage
	if err := json.Unmarshal(raw, &pack); err != nil {
		return agencyPackage{}, errors.New("validated agency package")
	}
	return pack, nil
}

// expertPackParseVersionJSON 对齐 build.rs 的 version.json 读取校验：
// version 非空字符串、channel 必须存在；expected 非空时须与之一致
// （Rust 版断言 CARGO_PKG_VERSION == version，Go 侧传 version.txt 值）。
func expertPackParseVersionJSON(raw []byte, expected string) (version, channel string, err error) {
	var value struct {
		Version *string `json:"version"`
		Channel *string `json:"channel"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", "", errors.New("version.json must be valid JSON")
	}
	if value.Version == nil {
		return "", "", errors.New("version.json must contain a string version")
	}
	version = strings.TrimSpace(*value.Version)
	if version == "" {
		return "", "", errors.New("version.json version must not be empty")
	}
	if expected != "" && expected != version {
		return "", "", errors.New("run node tools/sync-version.js before building")
	}
	if value.Channel == nil {
		return "", "", errors.New("version.json must contain channel")
	}
	return version, *value.Channel, nil
}

// runExpertPackCLI 是 build.rs 打包步骤的 Go 子命令：
// yanban-expert-pack pack <experts.json> <out.gz>
// yanban-expert-pack check <experts.json.gz>（解包并打印专家数/部门数）
// yanban-expert-pack version <version.json>（与 version.txt embed 值比对）
func runExpertPackCLI(args []string) int {
	if err := expertPackRun(args, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func expertPackRun(args []string, stdout io.Writer) error {
	if len(args) == 3 && args[0] == "pack" {
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return errors.New("expert package")
		}
		var pack agencyPackage
		if err := json.Unmarshal(raw, &pack); err != nil {
			return errors.New("validated agency package")
		}
		gzipped, err := expertPackGzip(raw)
		if err != nil {
			return errors.New("compress expert package")
		}
		if err := os.WriteFile(args[2], gzipped, 0o644); err != nil {
			return errors.New("write compressed package")
		}
		fmt.Fprintf(stdout, "packed %d experts: %d -> %d bytes\n",
			len(pack.Experts), len(raw), len(gzipped))
		return nil
	}
	if len(args) == 2 && args[0] == "check" {
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return errors.New("expert package")
		}
		pack, err := expertPackLoad(raw)
		if err != nil {
			return err
		}
		departments := map[string]bool{}
		for _, expert := range pack.Experts {
			departments[expert.Department] = true
		}
		fmt.Fprintf(stdout, "%d experts, %d departments, revision %s\n",
			len(pack.Experts), len(departments), pack.Revision)
		return nil
	}
	if len(args) == 2 && args[0] == "version" {
		raw, err := os.ReadFile(args[1])
		if err != nil {
			return fmt.Errorf("read %s failed: %w", args[1], err)
		}
		version, channel, err := expertPackParseVersionJSON(raw, currentVersion())
		if err != nil {
			return err
		}
		fmt.Fprintf(stdout, "version=%s channel=%s\n", version, channel)
		return nil
	}
	return errors.New("usage: yanban-expert-pack pack <experts.json> <out.gz> | check <experts.json.gz> | version <version.json>")
}
