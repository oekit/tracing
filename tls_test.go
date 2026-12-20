package tracing

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// genTestCA 生成自签 CA（P-256，IsCA），返回证书 PEM 与私钥对象（签发下游
// 叶子证书用）。
func genTestCA(t *testing.T) (caPEM string, caCert *x509.Certificate, caKey *ecdsa.PrivateKey) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "tracing-test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	return pemBlock("CERTIFICATE", der), cert, key
}

// genTestLeaf 用 CA 签发一张客户端叶子证书，返回证书/私钥 PEM 对与解析后的
// 叶子证书（RootCAs 行为断言用）（mTLS ClientCert/ClientKey 形态）。
func genTestLeaf(t *testing.T, caCert *x509.Certificate, caKey *ecdsa.PrivateKey) (certPEM, keyPEM string, leaf *x509.Certificate) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate leaf key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "tracing-test-client"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create leaf cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal leaf key: %v", err)
	}
	leaf, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse leaf cert: %v", err)
	}
	return pemBlock("CERTIFICATE", der), pemBlock("EC PRIVATE KEY", keyDER), leaf
}

// pemBlock 编码 DER 为 PEM 文本（"\n" 结尾，PEM 内联形态与文件内容一致）。
func pemBlock(blockType string, der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}))
}

// TestBuildTLSConfig_NoneKeepsLegacyBehavior 钉住零值面：全零 TLS 字段返回
// (nil, nil)——调用方不注入任何 TLS option，既有行为（系统根证书 / grpc 缺省
// creds）零漂移。
func TestBuildTLSConfig_NoneKeepsLegacyBehavior(t *testing.T) {
	tlsCfg, err := buildTLSConfig(Config{ServiceName: "svc"})
	if err != nil {
		t.Fatalf("buildTLSConfig(zero) error: %v", err)
	}
	if tlsCfg != nil {
		t.Fatalf("buildTLSConfig(zero) = %v, want nil (legacy behavior must stay untouched)", tlsCfg)
	}
}

// TestBuildTLSConfig_CAForms 钉住 CA 两形态：文件路径与 PEM 内联等价——
// RootCAs 挂上自签 CA 且 MinVersion 钉在 TLS 1.2。
func TestBuildTLSConfig_CAForms(t *testing.T) {
	caPEM, _, caKey := genTestCA(t)
	_, _, leaf := genTestLeaf(t, mustParseCert(t, caPEM), caKey)

	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, []byte(caPEM), 0o600); err != nil {
		t.Fatalf("write CAFile: %v", err)
	}

	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"CAFile", Config{CAFile: caFile}},
		{"CA inline", Config{CA: caPEM}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tlsCfg, err := buildTLSConfig(tc.cfg)
			if err != nil {
				t.Fatalf("buildTLSConfig(%s) error: %v", tc.name, err)
			}
			if tlsCfg == nil || tlsCfg.RootCAs == nil {
				t.Fatal("RootCAs must be set from the configured CA")
			}
			// 行为断言：CA 签发的叶子证书必须能对构建出的 RootCAs 完成链验证
			//（CA 真的进了池，而非空池/系统池）。
			if _, err := leaf.Verify(x509.VerifyOptions{Roots: tlsCfg.RootCAs}); err != nil {
				t.Errorf("CA-signed leaf must verify against built RootCAs: %v", err)
			}
			if tlsCfg.MinVersion != tls.VersionTLS12 {
				t.Errorf("MinVersion = %v, want TLS 1.2", tlsCfg.MinVersion)
			}
		})
	}
}

// mustParseCert 把 PEM 文本解析回证书对象（genTestCA 只在测试内成对产出）。
func mustParseCert(t *testing.T, pemText string) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode([]byte(pemText))
	if block == nil {
		t.Fatal("decode CA PEM: empty block")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	return cert
}

// TestBuildTLSConfig_ClientPair 钉住 mTLS 对：证书/私钥成对设置时构造出
// 单元素 Certificates；单独其一报错。
func TestBuildTLSConfig_ClientPair(t *testing.T) {
	caPEM, caCert, caKey := genTestCA(t)
	certPEM, keyPEM, _ := genTestLeaf(t, caCert, caKey)

	tlsCfg, err := buildTLSConfig(Config{CA: caPEM, ClientCert: certPEM, ClientKey: keyPEM})
	if err != nil {
		t.Fatalf("buildTLSConfig(mTLS) error: %v", err)
	}
	if len(tlsCfg.Certificates) != 1 {
		t.Fatalf("Certificates = %d, want 1", len(tlsCfg.Certificates))
	}
	if tlsCfg.RootCAs == nil {
		t.Error("RootCAs must stay set when combined with client pair")
	}

	for _, tc := range []struct {
		name string
		cfg  Config
	}{
		{"cert only", Config{ClientCert: certPEM}},
		{"key only", Config{ClientKey: keyPEM}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := buildTLSConfig(tc.cfg); err == nil {
				t.Fatalf("buildTLSConfig(%s) = nil error, want error (pair is mandatory)", tc.name)
			}
		})
	}
}

// TestBuildTLSConfig_Rejections 钉住拒绝面：二选一同设、垃圾 PEM、文件缺失。
func TestBuildTLSConfig_Rejections(t *testing.T) {
	caPEM, _, _ := genTestCA(t)

	if _, err := buildTLSConfig(Config{CAFile: "/tmp/x.pem", CA: caPEM}); err == nil {
		t.Error("CAFile + CA together must error (二选一)")
	}
	if _, err := buildTLSConfig(Config{CA: "not a pem"}); err == nil {
		t.Error("garbage CA PEM must error, not silently fall back to system roots")
	}
	_, err := buildTLSConfig(Config{CAFile: filepath.Join(t.TempDir(), "missing.pem")})
	if err == nil {
		t.Error("missing CAFile must error")
	}
}

// TestCheckTLSInsecureConflict 钉住矛盾面：明文通道配 CA/客户端证书是配置
// 错误，构造期报错（静默忽略会让「配了 CA 却没生效」零线索）。
func TestCheckTLSInsecureConflict(t *testing.T) {
	cfg := Config{CAFile: "/tmp/ca.pem"}
	if err := checkTLSInsecureConflict(cfg, true); err == nil {
		t.Error("TLS fields + insecure must error")
	}
	if err := checkTLSInsecureConflict(cfg, false); err != nil {
		t.Errorf("TLS fields + secure channel must pass, got: %v", err)
	}
	if err := checkTLSInsecureConflict(Config{}, true); err != nil {
		t.Errorf("no TLS fields + insecure stays legal, got: %v", err)
	}
}

// TestInit_TLSWithInsecureRejected 钉住 Init 级矛盾拒绝（两协议分支同步）：
// grpc 走 Config.Insecure；http 走 endpoint scheme 裁决（http:// 明文）。
// 校验先于导出器构造，无网络动作。
func TestInit_TLSWithInsecureRejected(t *testing.T) {
	caPEM, _, _ := genTestCA(t)
	cases := []struct {
		name     string
		endpoint string
		protocol string
		insecure bool
	}{
		{"grpc insecure + CA", "localhost:4317", ProtocolGRPC, true},
		{"http scheme + CA", "http://localhost:4318/v1/traces", ProtocolHTTP, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Init(Config{
				ServiceName: "svc",
				Endpoint:    tc.endpoint,
				Protocol:    tc.protocol,
				Insecure:    tc.insecure,
				CA:          caPEM,
			})
			if err == nil {
				t.Fatalf("Init(%s) with TLS fields on a plaintext channel must error", tc.name)
			}
			if !strings.Contains(err.Error(), "互斥") {
				t.Errorf("error should name the mutual exclusivity, got: %v", err)
			}
		})
	}
}

// TestInit_HTTPSWithTLS_Succeeds 钉住加密通路的 Init 级端到端构造（不发起
// 拨号；Shutdown flush 对不可达 localhost 端点快速失败，与既有 exporter 测试
// 同款 -short 守卫）：https endpoint + CAFile + mTLS 对走 http 分支构造成功。
func TestInit_HTTPSWithTLS_Succeeds(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping exporter test in -short mode: shutdown flush may attempt network")
	}
	caPEM, caCert, caKey := genTestCA(t)
	certPEM, keyPEM, _ := genTestLeaf(t, caCert, caKey)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, []byte(caPEM), 0o600); err != nil {
		t.Fatalf("write CAFile: %v", err)
	}

	p, err := Init(Config{
		ServiceName: "svc-tls",
		Endpoint:    "https://localhost:4318",
		Protocol:    ProtocolHTTP,
		CAFile:      caFile,
		ClientCert:  certPEM,
		ClientKey:   keyPEM,
	})
	if err != nil {
		t.Fatalf("Init() with CAFile + mTLS over https error: %v", err)
	}
	if p == nil {
		t.Fatal("Init() returned nil provider")
	}
	_ = p.Shutdown(context.Background())
}
