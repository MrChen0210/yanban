package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"github.com/klauspost/compress/zstd"
)

func main() {
	base, _ := os.ReadFile(os.Args[1])
	patch, _ := os.Open(os.Args[2])
	defer patch.Close()
	dec, err := zstd.NewReader(patch, zstd.WithDecoderDictRaw(0, base), zstd.WithDecoderMaxWindow(1<<27))
	if err != nil { panic(err) }
	h := sha256.New()
	n, err := io.Copy(h, dec)
	fmt.Println(n, hex.EncodeToString(h.Sum(nil)), err)
}
