package main

// Go 重写 crates/yanban-core/src/pairing/wire.rs（B 类：Noise 配对通道）。
// 协议逐字节对齐 Rust 版（snow crate）：
//   - Noise_NNpsk0_25519_ChaChaPoly_SHA256，空 prologue，
//     PSK = HMAC-SHA256(secret, "yanban/noise/v1")，
//     路由标签 tag = HMAC-SHA256(secret, "yanban/routing/v1")[:16]。
//   - 握手消息与传输消息都以 u16 大端长度前缀分帧；握手负载为空。
//   - 应用 JSON 上限 16 MiB，按 60 KiB 分块，每块明文首字节为
//     结束标志（1=最后一块，0=还有后续且本块必须满 60 KiB）。
// ChaCha20-Poly1305 按 RFC 8439 自实现（标准库无此 AEAD，避免新依赖），
// 以 RFC 测试向量与 Noise 握手互通测试锁定字节兼容。

import (
	"crypto/ecdh"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/bits"
)

const pairingWireError = "配对码已过期或无效，或授权已撤销"
const pairingWireLimit = 16 * 1024 * 1024
const pairingWireBlock = 60 * 1024
const pairingNoiseName = "Noise_NNpsk0_25519_ChaChaPoly_SHA256"

var errPairingWire = errors.New(pairingWireError)

// pairingTag 对齐 wire::tag。
func pairingTag(secret [32]byte) [16]byte {
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte("yanban/routing/v1"))
	sum := mac.Sum(nil)
	var tag [16]byte
	copy(tag[:], sum[:16])
	return tag
}

func pairingNoisePSK(secret [32]byte) [32]byte {
	mac := hmac.New(sha256.New, secret[:])
	mac.Write([]byte("yanban/noise/v1"))
	var psk [32]byte
	copy(psk[:], mac.Sum(nil))
	return psk
}

// --- ChaCha20-Poly1305（RFC 8439） ---

func chacha20Block(key [32]byte, counter uint32, nonce [12]byte) [64]byte {
	constants := [4]uint32{0x61707865, 0x3320646e, 0x79622d32, 0x6b206574}
	var state [16]uint32
	copy(state[0:4], constants[:])
	for i := 0; i < 8; i++ {
		state[4+i] = binary.LittleEndian.Uint32(key[i*4:])
	}
	state[12] = counter
	for i := 0; i < 3; i++ {
		state[13+i] = binary.LittleEndian.Uint32(nonce[i*4:])
	}
	work := state
	quarter := func(a, b, c, d int) {
		work[a] += work[b]
		work[d] ^= work[a]
		work[d] = bits.RotateLeft32(work[d], 16)
		work[c] += work[d]
		work[b] ^= work[c]
		work[b] = bits.RotateLeft32(work[b], 12)
		work[a] += work[b]
		work[d] ^= work[a]
		work[d] = bits.RotateLeft32(work[d], 8)
		work[c] += work[d]
		work[b] ^= work[c]
		work[b] = bits.RotateLeft32(work[b], 7)
	}
	for i := 0; i < 10; i++ {
		quarter(0, 4, 8, 12)
		quarter(1, 5, 9, 13)
		quarter(2, 6, 10, 14)
		quarter(3, 7, 11, 15)
		quarter(0, 5, 10, 15)
		quarter(1, 6, 11, 12)
		quarter(2, 7, 8, 13)
		quarter(3, 4, 9, 14)
	}
	var out [64]byte
	for i := 0; i < 16; i++ {
		binary.LittleEndian.PutUint32(out[i*4:], work[i]+state[i])
	}
	return out
}

func chacha20XOR(key [32]byte, counter uint32, nonce [12]byte, dst, src []byte) {
	for len(src) > 0 {
		block := chacha20Block(key, counter, nonce)
		counter++
		n := min(64, len(src))
		for i := 0; i < n; i++ {
			dst[i] = src[i] ^ block[i]
		}
		dst, src = dst[n:], src[n:]
	}
}

// poly1305MAC 按 RFC 8439 §2.5 计算（26 位 limb 实现避免大数依赖）。
func poly1305MAC(msg []byte, key [32]byte) [16]byte {
	var t [16]byte
	copy(t[:], key[:16])
	// clamp r
	t[3] &= 15
	t[7] &= 15
	t[11] &= 15
	t[15] &= 15
	t[4] &= 252
	t[8] &= 252
	t[12] &= 252
	load26 := func(b []byte) [5]uint64 {
		var v [5]uint64
		v[0] = uint64(binary.LittleEndian.Uint32(b[0:])) & 0x3ffffff
		v[1] = (uint64(binary.LittleEndian.Uint32(b[3:])) >> 2) & 0x3ffffff
		v[2] = (uint64(binary.LittleEndian.Uint32(b[6:])) >> 4) & 0x3ffffff
		v[3] = (uint64(binary.LittleEndian.Uint32(b[9:])) >> 6) & 0x3ffffff
		v[4] = (uint64(binary.LittleEndian.Uint32(b[12:])) >> 8) & 0x3ffffff
		return v
	}
	r := load26(t[:])
	s := [5]uint64{0, r[1] * 5, r[2] * 5, r[3] * 5, r[4] * 5} // s[m]=5*r[m]
	var acc [5]uint64
	for len(msg) > 0 {
		n := min(16, len(msg))
		var block [16]byte
		copy(block[:], msg[:n])
		m := load26(block[:])
		// 加 2^(8n) 的 hibit
		if n == 16 {
			m[4] += 1 << 24
		} else {
			// 在第 n 字节置 1，其余清零后按 26 位拆分
			var hb [17]byte
			copy(hb[:], msg[:n])
			hb[n] = 1
			// hb 长 17 字节，load26 只读前 16 字节不够：手动拆
			m = [5]uint64{}
			for i := 0; i < 5; i++ {
				bitPos := i * 26
				bytePos := bitPos / 8
				shift := uint(bitPos % 8)
				var v uint64
				for j := 0; j < 8 && bytePos+j < len(hb); j++ {
					v |= uint64(hb[bytePos+j]) << (8 * uint(j))
				}
				m[i] = (v >> shift) & 0x3ffffff
			}
		}
		for i := 0; i < 5; i++ {
			acc[i] += m[i]
		}
		// acc = acc * r mod 2^130-5
		var d [5]uint64
		for i := 0; i < 5; i++ {
			var sum uint64
			for j := 0; j < 5; j++ {
				if j <= i {
					sum += acc[j] * r[i-j]
				} else {
					sum += acc[j] * s[i-j+5]
				}
			}
			d[i] = sum
		}
		acc = d
		// 部分约简
		var c uint64
		for i := 0; i < 4; i++ {
			c = acc[i] >> 26
			acc[i] &= 0x3ffffff
			acc[i+1] += c
		}
		c = acc[4] >> 26
		acc[4] &= 0x3ffffff
		acc[0] += c * 5
		c = acc[0] >> 26
		acc[0] &= 0x3ffffff
		acc[1] += c
		msg = msg[n:]
	}
	// 全约简：计算 acc + -p，选较小者
	var c uint64
	for i := 0; i < 4; i++ {
		c = acc[i] >> 26
		acc[i] &= 0x3ffffff
		acc[i+1] += c
	}
	c = acc[4] >> 26
	acc[4] &= 0x3ffffff
	acc[0] += c * 5
	c = acc[0] >> 26
	acc[0] &= 0x3ffffff
	acc[1] += c
	// g = acc - p（p = 2^130-5，26 位表示为 [0x3fffffb, 0x3ffffff×4]）
	g := acc
	g[0] += 5
	c = g[0] >> 26
	g[0] &= 0x3ffffff
	for i := 1; i < 5; i++ {
		g[i] += c
		c = g[i] >> 26
		g[i] &= 0x3ffffff
	}
	// 若 acc >= p（c==1），用 g；否则用 acc
	mask := uint64(0)
	if c == 1 {
		mask = ^uint64(0)
	}
	for i := 0; i < 5; i++ {
		acc[i] = (acc[i] &^ mask) | (g[i] & mask)
	}
	// 序列化 acc 为 16 字节小端，再加 s（key 后半）模 2^128
	var f [16]byte
	for i := 0; i < 5; i++ {
		bitPos := i * 26
		bytePos := bitPos / 8
		shift := uint(bitPos % 8)
		v := acc[i] << shift
		for j := 0; j < 8 && bytePos+j < 16; j++ {
			f[bytePos+j] |= byte(v >> (8 * uint(j)))
		}
	}
	var out [16]byte
	var carry uint64
	for i := 0; i < 16; i++ {
		sum := uint64(f[i]) + uint64(key[16+i]) + carry
		out[i] = byte(sum)
		carry = sum >> 8
	}
	return out
}

func chachaPolyMACData(aad, ciphertext []byte) []byte {
	macData := make([]byte, 0, len(aad)+len(ciphertext)+32)
	macData = append(macData, aad...)
	for len(macData)%16 != 0 {
		macData = append(macData, 0)
	}
	start := len(macData)
	macData = append(macData, ciphertext...)
	for (len(macData)-start)%16 != 0 {
		macData = append(macData, 0)
	}
	var lens [16]byte
	binary.LittleEndian.PutUint64(lens[0:], uint64(len(aad)))
	binary.LittleEndian.PutUint64(lens[8:], uint64(len(ciphertext)))
	return append(macData, lens[:]...)
}

func chachaPolySeal(key [32]byte, nonce [12]byte, plaintext, aad []byte) []byte {
	otkBlock := chacha20Block(key, 0, nonce)
	var otk [32]byte
	copy(otk[:], otkBlock[:32])
	ciphertext := make([]byte, len(plaintext))
	chacha20XOR(key, 1, nonce, ciphertext, plaintext)
	tag := poly1305MAC(chachaPolyMACData(aad, ciphertext), otk)
	return append(ciphertext, tag[:]...)
}

func chachaPolyOpen(key [32]byte, nonce [12]byte, ciphertext, aad []byte) ([]byte, error) {
	if len(ciphertext) < 16 {
		return nil, errPairingWire
	}
	body, tag := ciphertext[:len(ciphertext)-16], ciphertext[len(ciphertext)-16:]
	otkBlock := chacha20Block(key, 0, nonce)
	var otk [32]byte
	copy(otk[:], otkBlock[:32])
	expect := poly1305MAC(chachaPolyMACData(aad, body), otk)
	if subtle.ConstantTimeCompare(expect[:], tag) != 1 {
		return nil, errPairingWire
	}
	plaintext := make([]byte, len(body))
	chacha20XOR(key, 1, nonce, plaintext, body)
	return plaintext, nil
}

// --- Noise 对称状态（仅 NNpsk0 所需子集） ---

type noiseSymmetric struct {
	h    [32]byte
	ck   [32]byte
	k    [32]byte
	hasK bool
	n    uint64
}

func noiseInit() *noiseSymmetric {
	s := &noiseSymmetric{}
	if len(pairingNoiseName) <= 32 {
		copy(s.h[:], pairingNoiseName)
	} else {
		s.h = sha256.Sum256([]byte(pairingNoiseName))
	}
	s.ck = s.h
	s.mixHash(nil) // 空 prologue
	return s
}

func (s *noiseSymmetric) mixHash(data []byte) {
	h := sha256.New()
	h.Write(s.h[:])
	h.Write(data)
	copy(s.h[:], h.Sum(nil))
}

func noiseHKDF(ck, ikm []byte, outputs int) [][32]byte {
	mac := hmac.New(sha256.New, ck)
	mac.Write(ikm)
	temp := mac.Sum(nil)
	out := make([][32]byte, 0, outputs)
	var prev []byte
	for i := 1; i <= outputs; i++ {
		mac = hmac.New(sha256.New, temp)
		mac.Write(prev)
		mac.Write([]byte{byte(i)})
		prev = mac.Sum(nil)
		var v [32]byte
		copy(v[:], prev)
		out = append(out, v)
	}
	return out
}

func (s *noiseSymmetric) mixKey(ikm []byte) {
	outs := noiseHKDF(s.ck[:], ikm, 2)
	s.ck = outs[0]
	s.k = outs[1]
	s.hasK = true
	s.n = 0
}

func (s *noiseSymmetric) mixKeyAndHash(ikm []byte) {
	outs := noiseHKDF(s.ck[:], ikm, 3)
	s.ck = outs[0]
	s.mixHash(outs[1][:])
	s.k = outs[2]
	s.hasK = true
	s.n = 0
}

func noiseNonce(n uint64) [12]byte {
	var nonce [12]byte
	binary.LittleEndian.PutUint64(nonce[4:], n)
	return nonce
}

func (s *noiseSymmetric) encryptAndHash(plaintext []byte) []byte {
	var ciphertext []byte
	if s.hasK {
		ciphertext = chachaPolySeal(s.k, noiseNonce(s.n), plaintext, s.h[:])
		s.n++
	} else {
		ciphertext = append([]byte{}, plaintext...)
	}
	s.mixHash(ciphertext)
	return ciphertext
}

func (s *noiseSymmetric) decryptAndHash(ciphertext []byte) ([]byte, error) {
	var plaintext []byte
	var err error
	if s.hasK {
		plaintext, err = chachaPolyOpen(s.k, noiseNonce(s.n), ciphertext, s.h[:])
		if err != nil {
			return nil, err
		}
		s.n++
	} else {
		plaintext = append([]byte{}, ciphertext...)
	}
	s.mixHash(ciphertext)
	return plaintext, nil
}

func (s *noiseSymmetric) split() (send, recv [32]byte, initiator bool) {
	outs := noiseHKDF(s.ck[:], nil, 2)
	return outs[0], outs[1], true
}

// noiseHandshake 执行 NNpsk0 两消息握手。initiator 先发后收，
// responder 先收后发；每条消息空负载。ephemeral 可注入（测试确定性），
// nil 时随机生成。返回传输方向密钥。
func noiseHandshake(rw io.ReadWriter, secret [32]byte, initiator bool, ephemeral *ecdh.PrivateKey) (sendKey, recvKey [32]byte, err error) {
	psk := pairingNoisePSK(secret)
	sym := noiseInit()
	curve := ecdh.X25519()
	var localEph *ecdh.PrivateKey
	var remoteEphPub []byte

	writeMsg := func() error {
		if initiator {
			sym.mixKeyAndHash(psk[:])
		}
		eph := ephemeral
		if eph == nil {
			var genErr error
			eph, genErr = curve.GenerateKey(rand.Reader)
			if genErr != nil {
				return errPairingWire
			}
		}
		localEph = eph
		pub := eph.PublicKey().Bytes()
		msg := append([]byte{}, pub...)
		sym.mixHash(pub)
		sym.mixKey(pub) // PSK 模式：e 后额外 MixKey(e)
		if !initiator {
			shared, dhErr := eph.ECDH(mustX25519Public(remoteEphPub))
			if dhErr != nil {
				return errPairingWire
			}
			sym.mixKey(shared)
		}
		msg = append(msg, sym.encryptAndHash(nil)...)
		return pairingWireWrite(rw, msg)
	}
	readMsg := func() error {
		if initiator {
			// 对端第二条消息：e, ee
		} else {
			sym.mixKeyAndHash(psk[:])
		}
		msg, readErr := pairingWireRead(rw, 128)
		if readErr != nil {
			return readErr
		}
		if len(msg) < 32 {
			return errPairingWire
		}
		remoteEphPub = msg[:32]
		sym.mixHash(remoteEphPub)
		sym.mixKey(remoteEphPub)
		if initiator {
			shared, dhErr := localEph.ECDH(mustX25519Public(remoteEphPub))
			if dhErr != nil {
				return errPairingWire
			}
			sym.mixKey(shared)
		}
		payload, decErr := sym.decryptAndHash(msg[32:])
		if decErr != nil || len(payload) != 0 {
			return errPairingWire
		}
		return nil
	}
	if initiator {
		if err := writeMsg(); err != nil {
			return sendKey, recvKey, err
		}
		if err := readMsg(); err != nil {
			return sendKey, recvKey, err
		}
	} else {
		if err := readMsg(); err != nil {
			return sendKey, recvKey, err
		}
		if err := writeMsg(); err != nil {
			return sendKey, recvKey, err
		}
	}
	k1, k2, _ := sym.split()
	if initiator {
		return k1, k2, nil
	}
	return k2, k1, nil
}

func mustX25519Public(b []byte) *ecdh.PublicKey {
	pub, err := ecdh.X25519().NewPublicKey(b)
	if err != nil {
		// 长度已校验为 32；全零等弱点由 ECDH 本身拒绝
		pub, _ = ecdh.X25519().NewPublicKey(make([]byte, 32))
	}
	return pub
}

// --- wire 分帧（对齐 wire.rs write/read 与 Channel） ---

func pairingWireWrite(w io.Writer, buf []byte) error {
	if len(buf) > 0xffff {
		return errPairingWire
	}
	var head [2]byte
	binary.BigEndian.PutUint16(head[:], uint16(len(buf)))
	if _, err := w.Write(head[:]); err != nil {
		return errPairingWire
	}
	if _, err := w.Write(buf); err != nil {
		return errPairingWire
	}
	if f, ok := w.(interface{ Flush() error }); ok {
		if err := f.Flush(); err != nil {
			return errPairingWire
		}
	}
	return nil
}

func pairingWireRead(r io.Reader, limit int) ([]byte, error) {
	var head [2]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, errPairingWire
	}
	n := int(binary.BigEndian.Uint16(head[:]))
	if n == 0 || n > limit {
		return nil, errPairingWire
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, errPairingWire
	}
	return buf, nil
}

// pairingChannel 是握手完成后的 Noise 传输通道，一次操作一条。
type pairingChannel struct {
	rw      io.ReadWriter
	sendKey [32]byte
	recvKey [32]byte
	sendN   uint64
	recvN   uint64
}

// openPairingChannel 对齐 Channel::open：client=true 为发起方。
func openPairingChannel(rw io.ReadWriter, secret [32]byte, client bool) (*pairingChannel, error) {
	sendKey, recvKey, err := noiseHandshake(rw, secret, client, nil)
	if err != nil {
		return nil, err
	}
	return &pairingChannel{rw: rw, sendKey: sendKey, recvKey: recvKey}, nil
}

// Send 对齐 Channel::send：JSON 序列化后 60 KiB 分块加密。
func (c *pairingChannel) Send(v any) error {
	buf, err := json.Marshal(v)
	if err != nil {
		return errPairingWire
	}
	if len(buf) > pairingWireLimit {
		return errors.New("结果超过 16 MiB，请分段读取")
	}
	if len(buf) == 0 {
		buf = []byte("null")
	}
	for offset := 0; ; {
		end := min(offset+pairingWireBlock, len(buf))
		last := end == len(buf)
		plain := make([]byte, 0, end-offset+1)
		if last {
			plain = append(plain, 1)
		} else {
			plain = append(plain, 0)
		}
		plain = append(plain, buf[offset:end]...)
		ciphertext := chachaPolySeal(c.sendKey, noiseNonce(c.sendN), plain, nil)
		c.sendN++
		if err := pairingWireWrite(c.rw, ciphertext); err != nil {
			return err
		}
		if last {
			return nil
		}
		offset = end
	}
}

// Receive 对齐 Channel::receive：逐块解密拼接后 JSON 解析。
func (c *pairingChannel) Receive() (any, error) {
	raw, err := c.ReceiveRaw()
	if err != nil {
		return nil, err
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return nil, errPairingWire
	}
	return v, nil
}

func (c *pairingChannel) ReceiveRaw() ([]byte, error) {
	var full []byte
	for {
		encoded, err := pairingWireRead(c.rw, pairingWireBlock+17)
		if err != nil {
			return nil, err
		}
		plain, err := chachaPolyOpen(c.recvKey, noiseNonce(c.recvN), encoded, nil)
		if err != nil {
			return nil, err
		}
		c.recvN++
		if len(plain) < 2 || plain[0] > 1 || len(full)+len(plain)-1 > pairingWireLimit ||
			(plain[0] == 0 && len(plain) != pairingWireBlock+1) {
			return nil, errPairingWire
		}
		full = append(full, plain[1:]...)
		if plain[0] == 1 {
			return full, nil
		}
	}
}
