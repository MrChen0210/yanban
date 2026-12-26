import pathlib
p=pathlib.Path.home()/"workspace/yanban-go/wails_update_online.go"; s=p.read_text()
def rep(a,b):
    global s
    assert a in s, a[:60]
    s=s.replace(a,b)
rep('\t"sync"\n\t"time"\n)', '\t"sync"\n\t"time"\n\n\t"github.com/klauspost/compress/zstd"\n)')
rep('''	h := sha256.New()
	if _, err := io.Copy(h, base); err != nil {
		return "", err
	}
	if hex.EncodeToString(h.Sum(nil)) != strings.ToLower(d.BaseSHA256) {
		return "", errors.New("已装版本与差分基线不一致，回退全量")
	}
	if _, err := base.Seek(0, io.SeekStart); err != nil {
		return "", err
	}''','''	baseBytes, err := io.ReadAll(io.LimitReader(base, updateMaxBytes+1))
	if err != nil || int64(len(baseBytes)) != info.Size() {
		return "", errors.New("已装主程序不可读")
	}
	sum := sha256.Sum256(baseBytes)
	if hex.EncodeToString(sum[:]) != strings.ToLower(d.BaseSHA256) {
		return "", errors.New("已装版本与差分基线不一致，回退全量")
	}''')
rep('''	if err := applyUpdateDelta(base, info.Size(), patch, tmp, d.TargetSize); err != nil {
		tmp.Close()
		return "", err
	}''','''	dec, err := zstd.NewReader(patch, zstd.WithDecoderDictRaw(0, baseBytes), zstd.WithDecoderMaxWindow(1<<27))
	if err != nil {
		tmp.Close()
		return "", err
	}
	written, err := io.Copy(tmp, io.LimitReader(dec, d.TargetSize+1))
	dec.Close()
	if err != nil || written != d.TargetSize {
		tmp.Close()
		return "", errors.New("差分补丁应用失败，回退全量")
	}''')
p.write_text(s); print("zstd ok")
