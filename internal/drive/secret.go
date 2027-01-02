package drive

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	p115 "github.com/Alumos/foyer/p115client-go"
)

const keySize = 32

// LoadKey 读取数据目录里的密钥，第一次运行时生成。密钥和数据库分开存放，只拿到数据库解不开凭据。
func LoadKey(dir string) ([]byte, error) {
	path := filepath.Join(dir, "secret.key")
	key, err := os.ReadFile(path)
	if err == nil {
		if len(key) != keySize {
			return nil, fmt.Errorf("密钥文件 %s 已损坏", path)
		}
		return key, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("读取密钥: %w", err)
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("创建数据目录: %w", err)
	}
	key = make([]byte, keySize)
	_, _ = rand.Read(key) // 不会失败
	// 先写临时文件再改名，中途断电不会留下半个密钥。
	tmp, err := os.CreateTemp(dir, "secret-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("数据目录不可写: %w", err)
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(key)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return nil, fmt.Errorf("写入密钥: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return nil, fmt.Errorf("保存密钥: %w", err)
	}
	return key, nil
}

// ServerID 由密钥派生，不用另存；换了密钥，客户端会把 Foyer 当成新的服务器。
func ServerID(key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("foyer-server-id"))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// NewAEAD 用来加密存进数据库的凭据和密钥。
func NewAEAD(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// 把 115 用户 ID 一起认证，密文换到别的账号那一行就解不开。
func (s *Service) seal(userID string, cred p115.Credentials) ([]byte, error) {
	plain, err := json.Marshal(cred)
	if err != nil {
		return nil, err
	}
	return s.aead.Seal(nil, nil, plain, []byte("115:"+userID)), nil
}

func (s *Service) open(userID string, sealed []byte) (cred p115.Credentials, err error) {
	plain, err := s.aead.Open(nil, nil, sealed, []byte("115:"+userID))
	if err != nil {
		return cred, err
	}
	return cred, json.Unmarshal(plain, &cred)
}
