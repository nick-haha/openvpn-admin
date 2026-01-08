package api

import (
	"net/http"
	"openvpn-admin/internal/model"
	"openvpn-admin/internal/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type SystemHandler struct {
	DB          *gorm.DB
	ProcessMgr  *service.OVPNProcessManager
}

func NewSystemHandler(db *gorm.DB) *SystemHandler {
	return &SystemHandler{
		DB:         db,
		ProcessMgr: service.NewOVPNProcessManager(),
	}
}

// GetStatus 获取当前运行状态
func (h *SystemHandler) GetStatus(c *gin.Context) {
	isRunning := h.ProcessMgr.IsRunning()
	c.JSON(http.StatusOK, gin.H{
		"running": isRunning,
	})
}

// StartServer 启动服务
func (h *SystemHandler) StartServer(c *gin.Context) {
	// 1. 从数据库获取配置
	var config model.SystemConfig
	if err := h.DB.First(&config).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "未找到系统配置"})
		return
	}

	// 2. 生成配置文件
	if err := h.ProcessMgr.UpdateConfig(&config); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "生成配置失败: " + err.Error()})
		return
	}

	// 3. 启动进程
	if err := h.ProcessMgr.Start(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "启动失败: " + err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"message": "OpenVPN 服务启动成功"})
}

// StopServer 停止服务
func (h *SystemHandler) StopServer(c *gin.Context) {
	if err := h.ProcessMgr.Stop(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "服务已停止"})
}
