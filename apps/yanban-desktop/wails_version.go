package main

import (
	_ "embed"
	"strconv"
	"strings"
)

// 版本号单一来源：仓库根 version.txt。发版只改这一处；
// 前端一律经 /migration/update 的 current_version 显示，不再写死。
// 安装器构建时从同一文件注入：
//
//	-ldflags "-X main.setupVersion=$(cat ../version.txt)"
//
// 测试/旧版模拟可用 -X main.yanbanVersionOverride=1.3.18 覆盖。

//go:embed version.txt
var embeddedVersionTxt string

var yanbanVersionOverride string

func currentVersion() string {
	if v := strings.TrimSpace(yanbanVersionOverride); v != "" {
		return v
	}
	return strings.TrimSpace(embeddedVersionTxt)
}

// compareVersions 比较 x.y.z（可带 v 前缀与 -后缀，后缀版小于正式版）。
// 返回 -1/0/1；任一无法解析返回 error。
func compareVersions(a, b string) (int, error) {
	pa, preA, err := parseVersionParts(a)
	if err != nil {
		return 0, err
	}
	pb, preB, err := parseVersionParts(b)
	if err != nil {
		return 0, err
	}
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	switch {
	case preA == preB:
		return 0, nil
	case preA == "":
		return 1, nil
	case preB == "":
		return -1, nil
	case preA < preB:
		return -1, nil
	default:
		return 1, nil
	}
}

func parseVersionParts(v string) ([3]int, string, error) {
	var out [3]int
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(v), "v"))
	core, pre, _ := strings.Cut(v, "-")
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return out, "", errInvalidVersion(v)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || strconv.Itoa(n) != p {
			return out, "", errInvalidVersion(v)
		}
		out[i] = n
	}
	return out, pre, nil
}

type errInvalidVersion string

func (e errInvalidVersion) Error() string { return "版本号无法识别：" + string(e) }
