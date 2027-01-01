package p115

// 115 客户端接口使用的 m115 加密。
// 改写自 SheltonZhu/115driver（MIT），版权声明见 LICENSE-115driver。

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"math/big"
	"slices"
)

var (
	// 测试会换成自己的密钥，以便模拟服务端。
	m115Modulus, _ = new(big.Int).SetString(""+
		"8686980c0f5a24c4b9d43020cd2c22703ff3f450756529058b1cf88f09b86021"+
		"36477198a6e2683149659bd122c33592fdb5ad47944ad1ea4d36c6b172aad633"+
		"8c3bb6ac6227502d010993ac967d1aef00f0c8e038de2e4d3bc2ec368af2e9f1"+
		"0a6f1eda4f7262f136420c07c331b871bf139f74f3010e3c4fe57df3afb71683", 16)
	m115Exponent = big.NewInt(0x10001)
)

type m115Key [16]byte

func newM115Key() (k m115Key) {
	rand.Read(k[:])
	return k
}

func (k m115Key) encode(plain []byte) string {
	buf := append(k[:], plain...)
	body := buf[len(k):]
	xorBytes(body, deriveKey(k[:], 4))
	slices.Reverse(body)
	xorBytes(body, clientKey)

	size := m115BlockSize()
	var out []byte
	for chunk := range slices.Chunk(buf, size-11) {
		block := make([]byte, size)
		block[1] = 2
		pad := block[2 : size-len(chunk)-1]
		rand.Read(pad)
		for i := range pad {
			pad[i] = pad[i]%0xff + 1
		}
		copy(block[size-len(chunk):], chunk)
		out = append(out, m115Exp(block)...)
	}
	return base64.StdEncoding.EncodeToString(out)
}

var errM115 = errors.New("无法解密 115 的响应")

func (k m115Key) decode(text string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(text)
	size := m115BlockSize()
	if err != nil || len(data) == 0 || len(data)%size != 0 {
		return nil, errM115
	}
	var buf []byte
	for chunk := range slices.Chunk(data, size) {
		block := m115Exp(chunk)
		// 明文前是 00 01 ff … 00。
		end := slices.Index(block[1:], 0)
		if end < 1 {
			return nil, errM115
		}
		buf = append(buf, block[end+2:]...)
	}
	if len(buf) < 16 {
		return nil, errM115
	}
	body := buf[16:]
	xorBytes(body, deriveKey(buf[:16], 12))
	slices.Reverse(body)
	xorBytes(body, deriveKey(k[:], 4))
	return body, nil
}

func m115BlockSize() int { return m115Modulus.BitLen() / 8 }

func m115Exp(block []byte) []byte {
	n := new(big.Int).SetBytes(block)
	return n.Exp(n, m115Exponent, m115Modulus).FillBytes(make([]byte, m115BlockSize()))
}

func deriveKey(seed []byte, size int) []byte {
	key := make([]byte, size)
	for i := range key {
		key[i] = (seed[i] + keySeed[size*i]) ^ keySeed[size*(size-i-1)]
	}
	return key
}

func xorBytes(data, key []byte) {
	head := len(data) % 4
	for i := range data {
		if i < head {
			data[i] ^= key[i%len(key)]
		} else {
			data[i] ^= key[(i-head)%len(key)]
		}
	}
}

var keySeed = []byte{
	0xf0, 0xe5, 0x69, 0xae, 0xbf, 0xdc, 0xbf, 0x8a,
	0x1a, 0x45, 0xe8, 0xbe, 0x7d, 0xa6, 0x73, 0xb8,
	0xde, 0x8f, 0xe7, 0xc4, 0x45, 0xda, 0x86, 0xc4,
	0x9b, 0x64, 0x8b, 0x14, 0x6a, 0xb4, 0xf1, 0xaa,
	0x38, 0x01, 0x35, 0x9e, 0x26, 0x69, 0x2c, 0x86,
	0x00, 0x6b, 0x4f, 0xa5, 0x36, 0x34, 0x62, 0xa6,
	0x2a, 0x96, 0x68, 0x18, 0xf2, 0x4a, 0xfd, 0xbd,
	0x6b, 0x97, 0x8f, 0x4d, 0x8f, 0x89, 0x13, 0xb7,
	0x6c, 0x8e, 0x93, 0xed, 0x0e, 0x0d, 0x48, 0x3e,
	0xd7, 0x2f, 0x88, 0xd8, 0xfe, 0xfe, 0x7e, 0x86,
	0x50, 0x95, 0x4f, 0xd1, 0xeb, 0x83, 0x26, 0x34,
	0xdb, 0x66, 0x7b, 0x9c, 0x7e, 0x9d, 0x7a, 0x81,
	0x32, 0xea, 0xb6, 0x33, 0xde, 0x3a, 0xa9, 0x59,
	0x34, 0x66, 0x3b, 0xaa, 0xba, 0x81, 0x60, 0x48,
	0xb9, 0xd5, 0x81, 0x9c, 0xf8, 0x6c, 0x84, 0x77,
	0xff, 0x54, 0x78, 0x26, 0x5f, 0xbe, 0xe8, 0x1e,
	0x36, 0x9f, 0x34, 0x80, 0x5c, 0x45, 0x2c, 0x9b,
	0x76, 0xd5, 0x1b, 0x8f, 0xcc, 0xc3, 0xb8, 0xf5,
}

var clientKey = []byte{
	0x78, 0x06, 0xad, 0x4c, 0x33, 0x86, 0x5d, 0x18,
	0x4c, 0x01, 0x3f, 0x46,
}
