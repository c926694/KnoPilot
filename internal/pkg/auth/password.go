package auth

import (
	"crypto/sha256"
	"encoding/base64"

	"golang.org/x/crypto/bcrypt"
)

func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword(passwordDigest(password), bcrypt.DefaultCost)
	return string(hash), err
}

func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), passwordDigest(password)) == nil
}

// passwordDigest 将完整密码转为固定长度文本，保留 bcrypt 输入上限之外的字符。
func passwordDigest(password string) []byte {
	digest := sha256.Sum256([]byte(password))
	encoded := make([]byte, base64.RawStdEncoding.EncodedLen(len(digest)))
	base64.RawStdEncoding.Encode(encoded, digest[:])
	return encoded
}
