package tracing

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"

	pkgerrors "github.com/oekit/pkg/errors"
	"google.golang.org/grpc/credentials"
)

// hasTLSConfig 判定是否设置了任一 TLS 字段（Config 的零值缺省 = 全未设置，
// 走既有行为面：系统根证书 / grpc 缺省 creds，零行为漂移）。
func hasTLSConfig(cfg Config) bool {
	return cfg.CAFile != "" || cfg.CA != "" || cfg.ClientCert != "" || cfg.ClientKey != ""
}

// checkTLSInsecureConflict 校验 TLS 字段与明文通道的矛盾面（构造期 fail-fast）：
// insecure 表示「完全不加密」（grpc 明文 creds / http 明文 scheme），此时
// CA/客户端证书没有可用武之地——静默忽略会让「配了 CA 却没生效」零线索，
// 与本仓「不合规配置报错不静默」的纪律（resolveProtocol/validateGRPCEndpoint）
// 同一口径。insecure 由调用方按各协议语义解析后传入（grpc 取 Config.Insecure，
// http 取 endpoint 解析后的明文判定：显式 http:// → true、https:// →
// false（与 Config.Insecure=true 的冲突已在 parseOTLPHTTPEndpoint 构造期
// 报错）、无 scheme → Config.Insecure）。
func checkTLSInsecureConflict(cfg Config, insecure bool) error {
	if insecure && hasTLSConfig(cfg) {
		return errors.New("tracing: CAFile/CA/ClientCert/ClientKey 与明文通道互斥：insecure 表示完全不加密（TLS 字段不生效），请去掉 TLS 字段或改走加密通道")
	}
	return nil
}

// buildTLSConfig 从 Config 的 CA/mTLS 字段构建 *tls.Config（grpc/http 两导出
// 分支共用单源）：
//
//   - 全部字段为零值 ⇒ (nil, nil)——调用方不传任何 TLS option，行为与既有
//     版本完全一致（系统根证书 / grpc 缺省 creds）；
//   - CAFile（PEM 文件路径）与 CA（PEM 内联）二选一，同设报错；
//   - ClientCert/ClientKey（PEM 内联）必须成对设置，单独其一报错；
//   - PEM 解析失败（文件不存在/内容非法/私钥不匹配）构造期报错，不静默
//     回落系统根证书——「配了 CA 却没生效」是安全配置错误，必须启动即暴露。
//
// MinVersion 显式钉在 TLS 1.2（grpc 侧 credentials.NewTLS 有同款下限；http 侧
// WithTLSClientConfig 直收裸 *tls.Config，须自带）。
// 错误文案不回显 PEM 内容；CAFile 的路径不是密钥本体，可点名定位。
func buildTLSConfig(cfg Config) (*tls.Config, error) {
	if !hasTLSConfig(cfg) {
		return nil, nil
	}
	if cfg.CAFile != "" && cfg.CA != "" {
		return nil, errors.New("tracing: CAFile 与 CA 二选一（文件路径与 PEM 内联同时设置无法判定意图）")
	}
	if (cfg.ClientCert == "") != (cfg.ClientKey == "") {
		return nil, errors.New("tracing: ClientCert 与 ClientKey 必须成对设置（mTLS 客户端证书与私钥缺一不可）")
	}

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}

	switch {
	case cfg.CAFile != "":
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, pkgerrors.Wrapf(err, "tracing: read Config.CAFile")
		}
		if err := appendRootCA(tlsCfg, pem, "Config.CAFile"); err != nil {
			return nil, err
		}
	case cfg.CA != "":
		if err := appendRootCA(tlsCfg, []byte(cfg.CA), "Config.CA"); err != nil {
			return nil, err
		}
	}

	if cfg.ClientCert != "" {
		cert, err := tls.X509KeyPair([]byte(cfg.ClientCert), []byte(cfg.ClientKey))
		if err != nil {
			return nil, pkgerrors.Wrapf(err, "tracing: parse Config.ClientCert/ClientKey")
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return tlsCfg, nil
}

// appendRootCA 把 PEM 形态的 CA 证书挂进 RootCAs。AppendCertsFromPEM 对
// 「零有效证书」返回 false（含全注释/二进制垃圾），必须显式报错——静默的空
// 池等价于「不信任任何 CA」，https 握手必败且无从定位。
func appendRootCA(tlsCfg *tls.Config, pem []byte, source string) error {
	if tlsCfg.RootCAs == nil {
		tlsCfg.RootCAs = x509.NewCertPool()
	}
	if !tlsCfg.RootCAs.AppendCertsFromPEM(pem) {
		return pkgerrors.Newf("tracing: %s contains no valid PEM-encoded certificate", source)
	}
	return nil
}

// grpcCredentials 把 *tls.Config 适配为 gRPC 侧凭证（credentials.NewTLS 附带
// TLS 1.2 下限与 HTTP/2 尝试语义）。nil 入参（未配置 TLS）返回 nil，调用方
// 不注入 WithTLSCredentials——grpc 走缺省 creds 面（insecure 显式项之外）。
func grpcCredentials(tlsCfg *tls.Config) credentials.TransportCredentials {
	if tlsCfg == nil {
		return nil
	}
	return credentials.NewTLS(tlsCfg)
}
