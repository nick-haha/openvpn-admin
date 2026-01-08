package service

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// OVPNBuilder 负责组装 .ovpn 客户端配置文件
type OVPNBuilder struct {
	ScriptDir string
}

func NewOVPNBuilder() *OVPNBuilder {
	cwd, _ := os.Getwd()
	return &OVPNBuilder{
		ScriptDir: filepath.Join(cwd, "scripts"),
	}
}

// BuildConfig 读取各种证书文件，拼接成客户端可用的 ovpn 内容
func (b *OVPNBuilder) BuildConfig(username string, serverIP string, port int) (string, error) {
	pkiDir := filepath.Join(b.ScriptDir, "pki")

	// 1. 读取必要文件
	ca, err := os.ReadFile(filepath.Join(pkiDir, "ca.crt"))
	if err != nil {
		return "", fmt.Errorf("read ca.crt failed: %v", err)
	}
	ta, err := os.ReadFile(filepath.Join(b.ScriptDir, "ta.key"))
	if err != nil {
		return "", fmt.Errorf("read ta.key failed: %v", err)
	}
	cert, err := os.ReadFile(filepath.Join(pkiDir, "issued", username+".crt"))
	if err != nil {
		return "", fmt.Errorf("read user cert failed: %v", err)
	}
	key, err := os.ReadFile(filepath.Join(pkiDir, "private", username+".key"))
	if err != nil {
		return "", fmt.Errorf("read user key failed: %v", err)
	}

	// 2. 拼接配置模版
	tmpl := `client
dev tun
proto udp
remote %s %d
resolv-retry infinite
nobind
persist-key
persist-tun
remote-cert-tls server
cipher AES-256-CBC
verb 3
key-direction 1

<ca>
%s
</ca>

<cert>
%s
</cert>

<key>
%s
</key>

<tls-auth>
%s
</tls-auth>
`
	// 3. 填充内容
	configContent := fmt.Sprintf(tmpl, 
		serverIP, port, 
		string(ca), 
		trimCert(string(cert)), 
		string(key), 
		string(ta),
	)

	return configContent, nil
}

// trimCert 辅助函数：只保留证书正文部分
func trimCert(content string) string {
	start := strings.Index(content, "-----BEGIN")
	if start == -1 {
		return content
	}
	return content[start:]
}
