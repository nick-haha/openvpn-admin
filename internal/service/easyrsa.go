package service

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
)

type EasyRSAManager struct {
	ScriptDir string
}

func NewEasyRSAManager() *EasyRSAManager {
	cwd, _ := os.Getwd()
	return &EasyRSAManager{
		ScriptDir: filepath.Join(cwd, "scripts"),
	}
}

// CreateUser 调用 shell 脚本生成客户端证书
func (m *EasyRSAManager) CreateUser(username string) error {
	// 1. 检查证书是否已存在 (防止覆盖)
	keyPath := filepath.Join(m.ScriptDir, "pki", "private", username+".key")
	if _, err := os.Stat(keyPath); err == nil {
		return fmt.Errorf("用户 %s 的证书已存在", username)
	}

	// 2. 构造命令: ./easyrsa build-client-full <username> nopass
	cmd := exec.Command("./easyrsa", "build-client-full", username, "nopass")
	
	// 3. 切换目录
	cmd.Dir = m.ScriptDir
	
	// 4. [新增] 开启批处理模式，禁止交互询问
	cmd.Env = append(os.Environ(), "EASYRSA_BATCH=1")

	// 捕获输出
	output, err := cmd.CombinedOutput()
	if err != nil {
		log.Printf("EasyRSA 错误输出: %s", string(output))
		return fmt.Errorf("生成证书失败: %v", err) // 此时 output 里会有具体的错误
	}

	log.Printf("成功生成用户证书: %s", username)
	return nil
}

func (m *EasyRSAManager) RevokeUser(username string) error {
	cmd := exec.Command("./easyrsa", "revoke", username)
	cmd.Dir = m.ScriptDir
	cmd.Env = append(os.Environ(), "EASYRSA_BATCH=1") // 吊销同样需要 Batch 模式
	
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("吊销失败: %s, %v", out, err)
	}
	
	cmdGen := exec.Command("./easyrsa", "gen-crl")
	cmdGen.Dir = m.ScriptDir
	cmdGen.Env = append(os.Environ(), "EASYRSA_BATCH=1")
	return cmdGen.Run()
}
