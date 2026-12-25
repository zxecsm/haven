// Package secret 实现敏感字段的 AES-256-GCM v2 密文格式。
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
)

const version = "v2"

var b64 = base64.RawURLEncoding

func deriveKey(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// EncryptWithKey 使用指定 keyId 与密钥加密 JSON 值。
func EncryptWithKey(value any, keyID, secret string) (string, error) {
	plain, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	iv := make([]byte, 12)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	block, err := aes.NewCipher(deriveKey(secret))
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	ciphertext := gcm.Seal(nil, iv, plain, nil)
	tag := ciphertext[len(ciphertext)-gcm.Overhead():]
	data := ciphertext[:len(ciphertext)-gcm.Overhead()]
	return strings.Join([]string{
		version,
		keyID,
		b64.EncodeToString(iv),
		b64.EncodeToString(tag),
		b64.EncodeToString(data),
	}, "."), nil
}

// Encrypt 使用当前密钥加密。
func Encrypt(value any, currentID string, keys map[string]string) (string, error) {
	key, ok := keys[currentID]
	if !ok || key == "" {
		return "", errors.New("当前加密密钥不存在")
	}
	return EncryptWithKey(value, currentID, key)
}

func decryptWith(key []byte, ivPart, tagPart, dataPart string) ([]byte, error) {
	iv, err := b64.DecodeString(ivPart)
	if err != nil || len(iv) != 12 {
		return nil, errors.New("加密数据格式错误")
	}
	tag, err := b64.DecodeString(tagPart)
	if err != nil || len(tag) != 16 {
		return nil, errors.New("加密数据格式错误")
	}
	data, err := b64.DecodeString(dataPart)
	if err != nil {
		return nil, errors.New("加密数据格式错误")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sealed := append(append([]byte{}, data...), tag...)
	plain, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		return nil, errors.New("加密数据格式错误")
	}
	return plain, nil
}

// DecryptWith 解密为 JSON 原始字节。
func DecryptWith(payload string, keys map[string]string) ([]byte, error) {
	parts := strings.Split(payload, ".")
	if len(parts) != 5 || parts[0] != version {
		return nil, errors.New("加密数据格式错误")
	}
	keyID, ivPart, tagPart, dataPart := parts[1], parts[2], parts[3], parts[4]
	if keyID == "" || ivPart == "" || tagPart == "" || dataPart == "" {
		return nil, errors.New("加密数据格式错误")
	}
	keySecret, ok := keys[keyID]
	if !ok || keySecret == "" {
		return nil, errors.New("加密密钥不存在")
	}
	return decryptWith(deriveKey(keySecret), ivPart, tagPart, dataPart)
}

// Decrypt 解密并反序列化到 T。
func Decrypt[T any](payload string, keys map[string]string) (T, error) {
	var out T
	plain, err := DecryptWith(payload, keys)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(plain, &out); err != nil {
		return out, err
	}
	return out, nil
}
