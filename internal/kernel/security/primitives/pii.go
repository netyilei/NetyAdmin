// pii.go：应用层 PII 加密 + 盲索引原语（security.md PII 段）。
// 主密钥 32 字节（NETYADMIN_PII_KEY，env-only）派生两把域分离子钥：
//   - Enc：AES-256-GCM（复用 EncryptAESGCM/DecryptAESGCM）
//   - Idx：HMAC-SHA256 盲索引（复用 SignHMAC——等值查询/唯一约束键）
//
// 空串语义=「未设置」：加密/盲索引恒返回空串（可空列不产生密文，部分唯一
// 索引 WHERE phone_bidx <> ” 不约束空值）。
package primitives

import (
	"crypto/hmac"
	"crypto/sha256"
)

// PIIKeySize 是 PII 主密钥字节数（AES-256）。
const PIIKeySize = 32

// PIIKeys 是派生的 PII 子钥（构造后只读）。
type PIIKeys struct {
	Enc []byte // AES-256-GCM 加密钥
	Idx []byte // 盲索引 HMAC 钥
}

// DerivePIIKeys 由 32 字节主密钥派生两把子钥（域分离：HMAC-SHA256(master, label)）。
func DerivePIIKeys(master []byte) (*PIIKeys, error) {
	if len(master) != PIIKeySize {
		return nil, ErrAESKeySize
	}
	return &PIIKeys{
		Enc: hmacLabel(master, "netyadmin.pii.enc.v1"),
		Idx: hmacLabel(master, "netyadmin.pii.idx.v1"),
	}, nil
}

func hmacLabel(key []byte, label string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(label))
	return m.Sum(nil)
}

// EncryptPII 加密 PII 值（空串=未设置恒返回空串）。
func (k *PIIKeys) EncryptPII(plain string) (string, error) {
	if k == nil || len(k.Enc) != PIIKeySize {
		return "", ErrAESKeySize
	}
	if plain == "" {
		return "", nil
	}
	return EncryptAESGCM(k.Enc, []byte(plain))
}

// DecryptPII 解密 PII 值（空串=未设置；密文损坏返回错误——fail-closed，
// 调用方不得回显密文）。
func (k *PIIKeys) DecryptPII(cipher string) (string, error) {
	if k == nil || len(k.Enc) != PIIKeySize {
		return "", ErrAESKeySize
	}
	if cipher == "" {
		return "", nil
	}
	b, err := DecryptAESGCM(k.Enc, cipher)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// BlindIndex 盲索引（确定性 HMAC-SHA256 hex——等值查询/唯一约束键；空串=空）。
func (k *PIIKeys) BlindIndex(plain string) string {
	if k == nil || len(k.Idx) != PIIKeySize || plain == "" {
		return ""
	}
	return SignHMAC(k.Idx, []byte(plain))
}
