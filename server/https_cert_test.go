package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fuzhan/internal/appconfig"
)

// writeSelfSignedCert 生成自签名证书对并写入 dir，返回证书与密钥文件路径
func writeSelfSignedCert(t *testing.T, dir, certName, keyName string) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("生成密钥失败: %v", err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("签发证书失败: %v", err)
	}
	certPath := filepath.Join(dir, certName)
	keyPath := filepath.Join(dir, keyName)
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("写入证书失败: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("序列化密钥失败: %v", err)
	}
	if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("写入密钥失败: %v", err)
	}
	return certPath, keyPath
}

// TestLoadHTTPSCertificate 覆盖显式配置、certs 目录回退与缺失三种情况
func TestLoadHTTPSCertificate(t *testing.T) {
	oldWorkDir := appconfig.WorkDir
	defer func() { appconfig.WorkDir = oldWorkDir }()

	dir := t.TempDir()
	certPath, keyPath := writeSelfSignedCert(t, dir, "custom.pem", "custom.key")

	t.Run("显式配置", func(t *testing.T) {
		cert, err := loadHTTPSCertificate(&appconfig.ServerConfig{
			TLS: appconfig.TLSConfig{CertFile: certPath, KeyFile: keyPath},
		})
		if err != nil {
			t.Fatalf("加载证书失败: %v", err)
		}
		if len(cert.Certificate) == 0 {
			t.Fatal("证书链为空")
		}
	})

	t.Run("回退 certs 目录", func(t *testing.T) {
		appconfig.WorkDir = dir
		certsDir := filepath.Join(dir, "certs")
		if err := os.MkdirAll(certsDir, 0o755); err != nil {
			t.Fatalf("创建 certs 目录失败: %v", err)
		}
		writeSelfSignedCert(t, certsDir, "server.pem", "server.key")
		if _, err := loadHTTPSCertificate(&appconfig.ServerConfig{}); err != nil {
			t.Fatalf("回退加载证书失败: %v", err)
		}
	})

	t.Run("证书缺失返回错误", func(t *testing.T) {
		appconfig.WorkDir = t.TempDir()
		if _, err := loadHTTPSCertificate(&appconfig.ServerConfig{}); err == nil {
			t.Fatal("证书缺失时应当返回错误")
		}
	})
}
