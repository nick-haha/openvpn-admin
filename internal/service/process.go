package service

import (
	"fmt"
	"io/ioutil"
	"log"
	"openvpn-admin/internal/model"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall" // <--- 新增引入
	"text/template"
)

type OVPNProcessManager struct {
	ConfigPath string
	PidFile    string
}

func NewOVPNProcessManager() *OVPNProcessManager {
	return &OVPNProcessManager{
		ConfigPath: "server.conf", 
		PidFile:    "openvpn.pid",
	}
}

// UpdateConfig 将数据库配置写入 server.conf 文件
func (m *OVPNProcessManager) UpdateConfig(cfg *model.SystemConfig) error {
	tmplPath := "configs/server.tpl"
	t, err := template.ParseFiles(tmplPath)
	if err != nil {
		return fmt.Errorf("无法读取配置模板: %v", err)
	}

	f, err := os.Create(m.ConfigPath)
	if err != nil {
		return fmt.Errorf("无法创建配置文件: %v", err)
	}
	defer f.Close()

	return t.Execute(f, cfg)
}

// Start 启动 OpenVPN 进程
func (m *OVPNProcessManager) Start() error {
	if m.IsRunning() {
		return fmt.Errorf("OpenVPN 已经在运行中")
	}

	if err := m.setupNetwork(); err != nil {
		log.Printf("网络配置警告: %v", err)
	}

	// 使用 sudo 可能是必要的，取决于你的运行用户，但在 root 下不需要
	cmd := exec.Command("openvpn", "--config", m.ConfigPath, "--daemon", "--writepid", m.PidFile)
	
	cwd, _ := os.Getwd()
	cmd.Dir = cwd

	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("启动失败: %s, %v", output, err)
	}

	log.Println("OpenVPN 服务已启动")
	return nil
}

// Stop 停止 OpenVPN 进程
func (m *OVPNProcessManager) Stop() error {
	pid, err := m.getPid()
	if err != nil {
		return nil 
	}

	proc, err := os.FindProcess(pid)
	if err == nil {
		proc.Kill()
	}

	os.Remove(m.PidFile)
	log.Println("OpenVPN 服务已停止")
	return nil
}

// IsRunning 检查状态
func (m *OVPNProcessManager) IsRunning() bool {
	pid, err := m.getPid()
	if err != nil {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	// --- [关键修改点] 使用 syscall.Signal(0) ---
	return process.Signal(syscall.Signal(0)) == nil 
}

func (m *OVPNProcessManager) getPid() (int, error) {
	bytes, err := ioutil.ReadFile(m.PidFile)
	if err != nil {
		return 0, err
	}
	pidStr := strings.TrimSpace(string(bytes))
	return strconv.Atoi(pidStr)
}

func (m *OVPNProcessManager) setupNetwork() error {
	// 开启内核转发
	exec.Command("sysctl", "-w", "net.ipv4.ip_forward=1").Run()
	// 设置 NAT
	cmd := exec.Command("iptables", "-t", "nat", "-A", "POSTROUTING", "-s", "10.8.0.0/24", "-j", "MASQUERADE")
	return cmd.Run()
}
